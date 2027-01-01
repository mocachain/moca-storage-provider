package manager

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	types0 "github.com/mocachain/moca/v2/x/storage/types"
	types1 "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"gorm.io/gorm"
)

func TestRecoverGVGSchedulerQueueRecoveryObject_DoesNotTrackFailedEnqueue(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategyWithLimit(ctrl)
	m.recoveryQueue = queue
	m.recoverObjectStats = NewObjectsSegmentsStats()
	scheduler := &RecoverGVGScheduler{
		manager:               m,
		currentBatchObjectIDs: make(map[objectVersion]struct{}),
		gvgID:                 1,
		redundancyIndex:       0,
	}
	objectInfo := &types0.ObjectInfo{Id: sdkmath.NewUint(100), PayloadSize: 1}
	storageParams := &types0.Params{VersionedParams: types0.VersionedParams{MaxSegmentSize: 10}}
	queue.EXPECT().Push(gomock.Any()).Return(errors.New("queue unavailable")).Times(1)

	queued := scheduler.queueRecoveryObject(objectInfo, storageParams, 10, 1)

	assert.False(t, queued)
	assert.False(t, m.recoverObjectStats.has(100, objectInfo.Version))
	_, exists := scheduler.currentBatchObjectIDs[objectVersion{objectID: 100, version: objectInfo.Version}]
	assert.False(t, exists)
}

// An object of three segments that failed before, in a queue with room for ten tasks.
func TestRecoverFailedObjectSchedulerRetryFailedObject(t *testing.T) {
	readErr := errors.New("database unavailable")
	for name, tc := range map[string]struct {
		recorded  []uint32 // segments that have a checksum record of the version
		inQueue   []uint32 // segments that are in the queue already
		others    int      // tasks of other objects in the queue
		readErr   error
		lastTry   int // missing segments at the start of the last try, 0 for none
		retry     int
		wantQueue []uint32
		wantRetry int
		wantTry   int
		wantErr   error
	}{
		"first try":                        {wantQueue: []uint32{0, 1, 2}, wantTry: 3},
		"some segments recovered":          {recorded: []uint32{0, 2}, wantQueue: []uint32{1}, wantTry: 1},
		"all segments recovered":           {recorded: []uint32{0, 1, 2}, wantQueue: []uint32{2}, wantTry: 1},
		"last try without a new record":    {lastTry: 3, wantQueue: []uint32{0, 1, 2}, wantRetry: 1, wantTry: 3},
		"last try with a new record":       {recorded: []uint32{1}, lastTry: 3, wantQueue: []uint32{0, 2}, wantTry: 2},
		"last retry without a new record":  {lastTry: 3, retry: maxRecoveryRetry - 1, wantRetry: maxRecoveryRetry},
		"last try is running":              {inQueue: []uint32{1}, lastTry: 3, wantQueue: []uint32{1}, wantTry: 3},
		"recorded segment is still queued": {recorded: []uint32{1}, inQueue: []uint32{1}, lastTry: 3, wantQueue: []uint32{1}, wantTry: 3},
		"last segment is still in queue":   {recorded: []uint32{0, 1, 2}, inQueue: []uint32{2}, lastTry: 1, wantQueue: []uint32{2}, wantTry: 1},
		"records not readable":             {readErr: readErr, lastTry: 3, wantTry: 3, wantErr: readErr},
		"queue full":                       {others: 10, wantErr: gfsptqueue.ErrTaskQueueExceed},
		"room for a part of the object":    {others: 8, wantQueue: []uint32{0, 1}, wantTry: 3},
		"part of the object made progress": {others: 8, recorded: []uint32{0, 1}, lastTry: 3, wantQueue: []uint32{2}, wantTry: 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", 10)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			m.baseApp.SetGfSpDB(db)
			if len(tc.inQueue) == 0 {
				db.EXPECT().ListReplicatePieceSegments(uint64(200), int32(0), int64(2)).Return(tc.recorded, tc.readErr)
			}
			failed := &spdb.RecoverFailedObject{ObjectID: 200, VirtualGroupID: 1, RetryTime: tc.retry}
			tc.wantRetry = max(tc.wantRetry, tc.retry)
			if tc.wantRetry != tc.retry {
				db.EXPECT().UpdateRecoverFailedObject(failed).Return(nil)
			}
			params := &types0.Params{VersionedParams: types0.VersionedParams{MaxSegmentSize: 10}}
			segment := func(objectID uint64, segmentIdx uint32) coretask.Task {
				task := &gfsptask.GfSpRecoverPieceTask{}
				task.InitRecoverPieceTask(&types0.ObjectInfo{Id: sdkmath.NewUint(objectID)}, params, coretask.DefaultSmallerPriority, segmentIdx, 0, 10, MaxRecoveryTime, maxRecoveryRetry)
				return task
			}
			for i := range tc.others {
				assert.NoError(t, m.recoveryQueue.Push(segment(7, uint32(i))))
			}
			for _, segmentIdx := range tc.inQueue {
				assert.NoError(t, m.recoveryQueue.Push(segment(200, segmentIdx)))
			}
			version := objectVersion{objectID: 200, version: 2}
			s := &RecoverFailedObjectScheduler{manager: m, tries: make(map[objectVersion]int)}
			if tc.lastTry != 0 {
				s.tries[version] = tc.lastTry
			}

			err := s.retryFailedObject(&types0.ObjectInfo{Id: sdkmath.NewUint(200), Version: 2, PayloadSize: 25}, params, failed, 3)

			assert.ErrorIs(t, err, tc.wantErr)
			var queued []uint32
			m.recoveryQueue.ScanTask(func(task coretask.Task) {
				if task := task.(coretask.RecoveryPieceTask); task.GetObjectInfo().Id.Uint64() == 200 {
					queued = append(queued, task.GetSegmentIdx())
				}
			})
			slices.Sort(queued)
			assert.Equal(t, tc.wantQueue, queued)
			assert.Equal(t, tc.wantRetry, failed.RetryTime)
			assert.Equal(t, tc.wantTry, s.tries[version])
		})
	}
}

// The objects are larger than the recovery queue and go to the failed objects. The cursor waits for the record.
func TestRecoverGVGSchedulerStart_LargeObjectWaitsForItsRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := setup(t)
		ctrl := gomock.NewController(t)
		db := spdb.NewMockSPDB(ctrl)
		con := consensus.NewMockConsensus(ctrl)
		client := gfspclient.NewMockGfSpClientAPI(ctrl)
		m.baseApp.SetGfSpDB(db)
		m.baseApp.SetConsensus(con)
		m.baseApp.SetGfSpClient(client)
		m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", 2)
		m.recoverObjectStats = NewObjectsSegmentsStats()
		params := &types0.Params{VersionedParams: types0.VersionedParams{MaxSegmentSize: 10}}
		first := con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), int64(7)).Return(nil, errors.New("chain not reachable"))
		con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), int64(7)).Return(params, nil).After(first).Times(3)
		stats := spdb.RecoverGVGStats{VirtualGroupID: 1, Limit: 10, Status: spdb.Processing}
		db.EXPECT().GetRecoverGVGStats(uint32(1)).DoAndReturn(func(uint32) (*spdb.RecoverGVGStats, error) {
			current := stats
			return &current, nil
		}).AnyTimes()
		db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).DoAndReturn(func(s *spdb.RecoverGVGStats) error { stats = *s; return nil }).AnyTimes()
		client.EXPECT().ListObjectsInGVG(gomock.Any(), uint32(1), gomock.Any(), uint32(10)).DoAndReturn(func(_ context.Context, _ uint32, cursor uint64, _ uint32, _ ...grpc.DialOption) ([]*metadatatypes.ObjectDetails, error) {
			var objects []*metadatatypes.ObjectDetails
			for id := cursor + 1; id <= 2; id++ {
				objects = append(objects, &metadatatypes.ObjectDetails{
					Object: &metadatatypes.Object{ObjectInfo: &types0.ObjectInfo{Id: sdkmath.NewUint(id), PayloadSize: 100, CreateAt: 7}},
					Gvg:    &types1.GlobalVirtualGroup{Id: 1},
				})
			}
			return objects, nil
		}).AnyTimes()
		var recorded []uint64
		failed := false
		db.EXPECT().InsertRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error {
			if !failed {
				failed = true
				return errors.New("database not reachable")
			}
			assert.Zero(t, stats.StartAfter)
			recorded = append(recorded, o.ObjectID)
			return nil
		}).AnyTimes()

		(&RecoverGVGScheduler{manager: m, gvgID: 1, currentBatchObjectIDs: make(map[objectVersion]struct{})}).Start()

		assert.Equal(t, []uint64{1, 2}, recorded)
		assert.Equal(t, uint64(2), stats.StartAfter)
	})
}

// A finished recovery leaves the queue, also when no swap-in asked for it.
func TestManageModular_HandleRecoverPieceTask_Finished(t *testing.T) {
	for name, bySuccessor := range map[string]bool{"swap in": true, "single piece": false} {
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", 10)
			m.recoverObjectStats = NewObjectsSegmentsStats()
			m.recoveryTaskMap = make(map[string]string)
			task := &gfsptask.GfSpRecoverPieceTask{}
			task.InitRecoverPieceTask(&types0.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 1}, &types0.Params{}, coretask.DefaultSmallerPriority, 0, 0, 10, MaxRecoveryTime, maxRecoveryRetry)
			task.SetBySuccessorSP(bySuccessor)
			assert.NoError(t, m.HandleRecoverPieceTask(context.Background(), task))
			assert.Equal(t, 1, m.recoveryQueue.Len())

			task.SetRecoverDone()
			assert.NoError(t, m.HandleRecoverPieceTask(context.Background(), task))

			assert.Zero(t, m.recoveryQueue.Len())
			assert.Empty(t, m.recoveryTaskMap)
		})
	}
}

func TestRecoverFailedObjectSchedulerSeedFailedObjectStats_RegistersCurrentVersion(t *testing.T) {
	m := setup(t)
	m.recoverObjectStats = NewObjectsSegmentsStats()
	scheduler := &RecoverFailedObjectScheduler{manager: m}
	objectInfo := &types0.ObjectInfo{Id: sdkmath.NewUint(300), Version: 2, PayloadSize: 1}

	scheduler.seedFailedObjectStats(objectInfo, 3)

	// Without seeding, isRecoverFailed's absent-key branch always reports true
	// regardless of what actually happened. A real entry starts as "not
	// failed" until a segment actually fails.
	assert.True(t, m.recoverObjectStats.has(300, 2))
	assert.False(t, m.recoverObjectStats.isRecoverFailed(300, 2))

	// A failure reported for this object now resolves against its own version
	// instead of being invisible to it.
	m.recoverObjectStats.addSegmentRecord(300, 2, false, 0)
	m.recoverObjectStats.addSegmentRecord(300, 2, true, 1)
	m.recoverObjectStats.addSegmentRecord(300, 2, true, 2)
	assert.True(t, m.recoverObjectStats.isRecoverFailed(300, 2))

	// A report for a different version of the same object must not resolve
	// against this entry.
	assert.False(t, m.recoverObjectStats.has(300, 3))
}

func TestRecoverFailedObjectSchedulerSeedFailedObjectStats_DoesNotResetInProgressEntry(t *testing.T) {
	m := setup(t)
	m.recoverObjectStats = NewObjectsSegmentsStats()
	scheduler := &RecoverFailedObjectScheduler{manager: m}
	objectInfo := &types0.ObjectInfo{Id: sdkmath.NewUint(301), Version: 1, PayloadSize: 1}

	scheduler.seedFailedObjectStats(objectInfo, 2)
	m.recoverObjectStats.addSegmentRecord(301, 1, true, 0)

	// A later pass over the same still-pending row (e.g. the next scheduler
	// tick, before this object's segments have all reported back) must not
	// wipe out progress already recorded for it.
	scheduler.seedFailedObjectStats(objectInfo, 2)

	assert.False(t, m.recoverObjectStats.isObjectProcessed(301, 1))
	m.recoverObjectStats.addSegmentRecord(301, 1, true, 1)
	assert.True(t, m.recoverObjectStats.isObjectProcessed(301, 1))
	assert.False(t, m.recoverObjectStats.isRecoverFailed(301, 1))
}

func TestVerifyIntegrityAcceptsMatchingChainChecksum(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	piece := []byte("piece")
	pieceChecksums := [][]byte{hash.GenerateChecksum(piece)}

	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(0)).Return(&spdb.IntegrityMeta{
		PieceChecksumList: pieceChecksums,
	}, nil).Times(1)
	m.baseApp.SetGfSpDB(db)
	m.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	m.baseApp.SetPieceStore(&recoveryMemoryStore{pieces: map[string][]byte{"e1_s0_p0": piece}})

	verified, err := verifyIntegrity(m, &types0.ObjectInfo{
		Id:        sdkmath.NewUint(1),
		Checksums: [][]byte{nil, hash.GenerateIntegrityHash(pieceChecksums)},
	}, 0)

	assert.NoError(t, err)
	assert.True(t, verified)
}

func TestVerifyIntegrityRejectsMismatchedChainChecksum(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	pieceChecksums := [][]byte{[]byte("piece-checksum")}

	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(0)).Return(&spdb.IntegrityMeta{
		PieceChecksumList: pieceChecksums,
	}, nil).Times(1)
	m.baseApp.SetGfSpDB(db)

	verified, err := verifyIntegrity(m, &types0.ObjectInfo{
		Id:        sdkmath.NewUint(1),
		Checksums: [][]byte{nil, hash.GenerateIntegrityHash([][]byte{[]byte("different-checksum")})},
	}, 0)

	assert.NoError(t, err)
	assert.False(t, verified)
}

func TestVerifyIntegrityRejectsMissingIntegrityMetadata(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)

	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(0)).Return(nil, gorm.ErrRecordNotFound).Times(1)
	m.baseApp.SetGfSpDB(db)

	verified, err := verifyIntegrity(m, &types0.ObjectInfo{Id: sdkmath.NewUint(1)}, 0)

	assert.NoError(t, err)
	assert.False(t, verified)
}

func TestVerifyIntegrityPropagatesDatabaseErrors(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	dbErr := errors.New("database unavailable")

	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(0)).Return(nil, dbErr).Times(1)
	m.baseApp.SetGfSpDB(db)

	verified, err := verifyIntegrity(m, &types0.ObjectInfo{Id: sdkmath.NewUint(1)}, 0)

	assert.ErrorIs(t, err, dbErr)
	assert.False(t, verified)
}

func TestVerifyIntegrityRejectsInvalidChecksumIndex(t *testing.T) {
	for _, tc := range []struct {
		name            string
		redundancyIndex int32
		checksums       [][]byte
	}{
		{
			name:            "lower bound",
			redundancyIndex: -2,
			checksums:       [][]byte{hash.GenerateIntegrityHash([][]byte{[]byte("piece-checksum")})},
		},
		{
			name:            "upper bound",
			redundancyIndex: 0,
			checksums:       [][]byte{hash.GenerateIntegrityHash([][]byte{[]byte("piece-checksum")})},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			ctrl := gomock.NewController(t)

			db := spdb.NewMockSPDB(ctrl)
			db.EXPECT().GetObjectIntegrity(uint64(1), tc.redundancyIndex).Return(&spdb.IntegrityMeta{
				PieceChecksumList: [][]byte{[]byte("piece-checksum")},
			}, nil).Times(1)
			m.baseApp.SetGfSpDB(db)

			verified, err := verifyIntegrity(m, &types0.ObjectInfo{
				Id:        sdkmath.NewUint(1),
				Checksums: tc.checksums,
			}, tc.redundancyIndex)

			assert.NoError(t, err)
			assert.False(t, verified)
		})
	}
}

func TestTriggerRecoverForSuccessorSP_CompletesFamilyWithoutGVGs(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)

	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	m.recoveriesResumed = true
	con.EXPECT().QuerySwapInInfo(gomock.Any(), uint32(1), uint32(0)).Return(&types1.SwapInInfo{SuccessorSpId: 1, TargetSpId: 3}, nil)
	con.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&types1.GlobalVirtualGroupFamily{
		Id:                    1,
		PrimarySpId:           3,
		GlobalVirtualGroupIds: []uint32{},
	}, nil).AnyTimes()

	spClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetGfSpClient(spClient)
	spClient.EXPECT().CompleteSwapIn(gomock.Any(), &types1.MsgCompleteSwapIn{GlobalVirtualGroupFamilyId: 1}).Return("", nil)

	assert.NoError(t, m.TriggerRecoverForSuccessorSP(context.Background(), 1, 0, -1))
}

func TestManageModular_ObjectsSegmentsStats(t *testing.T) {
	stats := NewObjectsSegmentsStats()
	stats.put(1, 1, 1)
	has := stats.has(1, 1)
	assert.Equal(t, true, has)
	stats.addSegmentRecord(1, 1, true, 1)
	stats.addSegmentRecord(1, 1, false, 1)
	l := stats.isObjectProcessed(1, 1)
	assert.Equal(t, true, l)
	isFailed := stats.isRecoverFailed(1, 1)
	assert.Equal(t, false, isFailed)
	stats.remove(1, 1)
}

func TestObjectsSegmentsStats_IgnoresLateReportFromEarlierVersion(t *testing.T) {
	stats := NewObjectsSegmentsStats()
	stats.put(1, 1, 1)
	stats.put(1, 2, 1)

	stats.addSegmentRecord(1, 1, true, 0)

	assert.False(t, stats.isObjectProcessed(1, 2))
}

// An object can't be recovered. The GVG waits for it for an hour, until the object is not in the GVG any more.
func TestVerifyGVGSchedulerStart_WaitsForObjectsToBeDiscontinued(t *testing.T) {
	sealed := &types0.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 9, ObjectStatus: types0.OBJECT_STATUS_SEALED}
	discontinued := &types0.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 9, ObjectStatus: types0.OBJECT_STATUS_DISCONTINUED}
	empty := &types0.ObjectInfo{Id: sdkmath.NewUint(1), Version: 1, ObjectStatus: types0.OBJECT_STATUS_SEALED}
	for name, tc := range map[string]struct {
		object *types0.ObjectInfo
		err    error
		listed bool
	}{
		"deleted":                          {err: status.Error(codes.Unknown, "No such object")},
		"deleted, still in the index":      {err: status.Error(codes.Unknown, "No such object"), listed: true},
		"discontinued":                     {object: discontinued},
		"discontinued, still in the index": {object: discontinued, listed: true},
		"updated into another gvg":         {object: sealed},
		"updated to an empty one":          {object: empty, listed: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				ctrl := gomock.NewController(t)
				db, con, spClient := spdb.NewMockSPDB(ctrl), consensus.NewMockConsensus(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
				m.baseApp.SetGfSpDB(db)
				m.baseApp.SetConsensus(con)
				m.baseApp.SetGfSpClient(spClient)
				indexAtChain(con, spClient)
				start := time.Now()
				left := func() bool { return time.Since(start) > time.Hour }
				progress, completed := spdb.RecoverGVGStats{Status: spdb.Processed}, time.Duration(0)
				db.EXPECT().GetRecoverGVGStats(gomock.Any()).DoAndReturn(func(uint32) (*spdb.RecoverGVGStats, error) {
					stats := progress
					if time.Since(start) > 2*time.Hour {
						stats.Status = spdb.Completed
					}
					return &stats, nil
				}).AnyTimes()
				db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).DoAndReturn(func(g *spdb.RecoverGVGStats) error {
					progress, completed = *g, time.Since(start)
					return nil
				}).AnyTimes()
				spClient.EXPECT().ListObjectsInGVG(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ uint32, startAfter uint64, _ uint32, _ ...grpc.DialOption) ([]*metadatatypes.ObjectDetails, error) {
						if startAfter > 0 || left() && !tc.listed {
							return nil, nil
						}
						return []*metadatatypes.ObjectDetails{{Object: &metadatatypes.Object{ObjectInfo: sealed}}}, nil
					}).AnyTimes()
				con.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) (*types0.ObjectInfo, error) {
					if left() {
						return tc.object, tc.err
					}
					return sealed, nil
				}).AnyTimes()
				db.EXPECT().GetObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
				db.EXPECT().InsertRecoverFailedObject(gomock.Any()).Return(nil).AnyTimes()
				db.EXPECT().GetRecoverFailedObject(gomock.Any()).Return(&spdb.RecoverFailedObject{ObjectID: 1, RetryTime: maxRecoveryRetry}, nil).AnyTimes()
				db.EXPECT().DeleteRecoverFailedObject(gomock.Any()).Return(nil).AnyTimes()

				NewVerifyGVGScheduler(m, 1, 1, new(atomic.Uint64)).Start()

				assert.NotZero(t, completed, "the GVG was not completed")
				assert.False(t, completed > 0 && completed < time.Hour, "the GVG was completed without the object")
				assert.Less(t, completed, time.Hour+time.Minute, "the GVG was not completed after the object left it")
			})
		})
	}
}

// indexAtChain makes the block index as high as the chain.
func indexAtChain(con *consensus.MockConsensus, client *gfspclient.MockGfSpClientAPI) {
	con.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(100), nil).AnyTimes()
	client.EXPECT().ListSpExitEvents(gomock.Any(), uint64(100), uint32(1)).Return(nil, nil).AnyTimes()
}

// The block index is behind the chain and does not have the object of the GVG yet.
func TestVerifyGVGSchedulerStart_WaitsForTheIndex(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, object, _, db, chain, _, _ := recoveryFixture(t, -1)
		start, held := time.Now(), false
		behind := func() bool { return time.Since(start) < 10*time.Minute }
		run := newVerifyRunOf(t, m, db, func() []*types0.ObjectInfo {
			if behind() {
				return nil
			}
			return []*types0.ObjectInfo{object}
		})
		first := chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(0), errors.New("chain not reachable"))
		chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(500), nil).After(first).MinTimes(1)
		m.baseApp.GfSpClient().(*gfspclient.MockGfSpClientAPI).EXPECT().ListSpExitEvents(gomock.Any(), uint64(500), uint32(1)).DoAndReturn(
			func(context.Context, uint64, uint32, ...grpc.DialOption) (*metadatatypes.ListSpExitEvents, error) {
				if behind() {
					return nil, errors.New("request block height exceed latest height")
				}
				return nil, nil
			}).AnyTimes()
		db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).DoAndReturn(func(uint64, int32) (*spdb.IntegrityMeta, error) {
			held = !behind()
			return nil, gorm.ErrRecordNotFound
		}).AnyTimes()

		run.start(t, m)

		assert.False(t, run.completed, "the GVG was completed without its object")
		assert.True(t, held && run.failed[91], "the object was not checked")
	})
}
