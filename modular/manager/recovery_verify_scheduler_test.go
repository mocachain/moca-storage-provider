package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/s3"
	st "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	metatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/store/piecestore/storage"
)

// verifyRun drives VerifyGVGScheduler.Start for GVG 7 inside a synctest bubble. The GVG stats read
// reports Completed after verifyRunDeadline, so a scheduler that never completes still returns.
type verifyRun struct {
	stats              spdb.RecoverGVGStats
	completed          bool
	failedAtCompletion int
	failed             map[uint64]bool
	verified           atomic.Uint64
}

const verifyRunDeadline = 30 * time.Minute

func newVerifyRun(t *testing.T, m *ManageModular, db *spdb.MockSPDB, object *st.ObjectInfo) *verifyRun {
	t.Helper()
	run := newVerifyRunOf(t, m, db, func() []*st.ObjectInfo { return []*st.ObjectInfo{object} })
	indexAtChain(m.baseApp.Consensus().(*consensus.MockConsensus), m.baseApp.GfSpClient().(*gfspclient.MockGfSpClientAPI))
	return run
}

// newVerifyRunOf is a run over the objects that list returns at the time.
func newVerifyRunOf(t *testing.T, m *ManageModular, db *spdb.MockSPDB, list func() []*st.ObjectInfo) *verifyRun {
	t.Helper()
	run := &verifyRun{
		stats:  spdb.RecoverGVGStats{VirtualGroupID: 7, RedundancyIndex: -1, Status: spdb.Processed},
		failed: make(map[uint64]bool),
	}
	client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
	m.baseApp.SetGfSpClient(client)
	client.EXPECT().ListObjectsInGVG(gomock.Any(), uint32(7), gomock.Any(), verifyGVGQueryLimit).DoAndReturn(
		func(_ context.Context, _ uint32, startAfter uint64, _ uint32, _ ...grpc.DialOption) ([]*metatypes.ObjectDetails, error) {
			var listed []*metatypes.ObjectDetails
			for _, object := range list() {
				if startAfter < object.Id.Uint64() {
					listed = append(listed, &metatypes.ObjectDetails{Object: &metatypes.Object{ObjectInfo: object}})
				}
			}
			return listed, nil
		}).AnyTimes()
	started := time.Now()
	db.EXPECT().GetRecoverGVGStats(uint32(7)).DoAndReturn(func(uint32) (*spdb.RecoverGVGStats, error) {
		stats := run.stats
		if time.Since(started) > verifyRunDeadline {
			stats.Status = spdb.Completed
		}
		return &stats, nil
	}).AnyTimes()
	db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).DoAndReturn(func(stats *spdb.RecoverGVGStats) error {
		if stats.Status == spdb.Completed {
			run.completed = true
			run.failedAtCompletion = len(run.failed)
		}
		run.stats = *stats
		return nil
	}).AnyTimes()
	db.EXPECT().InsertRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error {
		run.failed[o.ObjectID] = true
		return nil
	}).AnyTimes()
	db.EXPECT().GetRecoverFailedObject(gomock.Any()).DoAndReturn(func(id uint64) (*spdb.RecoverFailedObject, error) {
		if !run.failed[id] {
			return nil, gorm.ErrRecordNotFound
		}
		return &spdb.RecoverFailedObject{ObjectID: id, VirtualGroupID: 7, RedundancyIndex: -1}, nil
	}).AnyTimes()
	return run
}

func (run *verifyRun) start(t *testing.T, m *ManageModular) {
	t.Helper()
	scheduler := NewVerifyGVGScheduler(m, 7, -1, &run.verified)
	m.verifyTerminationSignal.Store(1)
	scheduler.Start()
}

func TestVerifyGVGSchedulerStart_RemovesDeletedObjectRecordBeforeCompleting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, object, _, db, _, _, _ := recoveryFixture(t, -1)
		chain := consensus.NewMockConsensus(gomock.NewController(t))
		chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "91").
			Return(nil, status.Error(codes.Unknown, "rpc error: code = Unknown desc = No such object: key not found")).AnyTimes()
		m.baseApp.SetConsensus(chain)
		run := newVerifyRun(t, m, db, object)
		run.failed[91] = true
		deleteCalls := 0
		db.EXPECT().DeleteRecoverFailedObject(uint64(91)).DoAndReturn(func(id uint64) error {
			deleteCalls++
			if deleteCalls == 1 {
				return errors.New("database unavailable")
			}
			delete(run.failed, id)
			return nil
		}).AnyTimes()

		run.start(t, m)

		require.True(t, run.completed, "the GVG was not completed")
		require.Zero(t, run.failedAtCompletion, "a recover-failed record of a deleted object outlived the completed GVG")
	})
}

func TestVerifyGVGSchedulerStart_RetriesObjectAfterVerifyError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, object, _, db, _, _, meta := recoveryFixture(t, -1)
		run := newVerifyRun(t, m, db, object)
		reads, verifiedBeforeCompletion := 0, false
		db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).DoAndReturn(func(uint64, int32) (*spdb.IntegrityMeta, error) {
			reads++
			if reads == 1 {
				return nil, errors.New("database unavailable")
			}
			if !run.completed {
				verifiedBeforeCompletion = true
			}
			return meta, nil
		}).AnyTimes()

		run.start(t, m)

		require.True(t, run.completed, "the GVG was not completed")
		require.True(t, verifiedBeforeCompletion, "the GVG was completed without verifying the object")
		require.Equal(t, uint64(1), run.verified.Load(), "verified objects")
	})
}

// An object is updated between two passes over the GVG: the second pass checks its new version, and skips a version that
// an earlier pass has checked.
func TestVerifyObjectAfterUpdate(t *testing.T) {
	m, object, _, db, _, _, meta := recoveryFixture(t, -1)
	scheduler := NewVerifyGVGScheduler(m, 7, -1, new(atomic.Uint64))
	db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).Return(meta, nil).Times(2)
	require.NoError(t, scheduler.verifyObject(object))
	require.NoError(t, scheduler.verifyObject(object))
	earlier := *object
	earlier.Version = 1
	require.NoError(t, scheduler.verifyObject(&earlier))
	require.Equal(t, uint64(1), scheduler.verified.Load(), "verified versions")

	object.Version, object.Checksums = 3, [][]byte{[]byte("checksum of version 3")}
	db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).Return(meta, nil)
	db.EXPECT().GetRecoverGVGStats(uint32(7)).Return(&spdb.RecoverGVGStats{VirtualGroupID: 7, RedundancyIndex: -1}, nil)
	db.EXPECT().InsertRecoverFailedObject(&spdb.RecoverFailedObject{ObjectID: 91, VirtualGroupID: 7, RedundancyIndex: -1}).Return(nil)
	require.NoError(t, scheduler.verifyObject(object))
	require.Contains(t, scheduler.verifyFailedObjects, uint64(91))
	require.Equal(t, uint64(1), scheduler.verified.Load(), "verified versions")
}

func TestRecoverFailedObjectSchedulerStart_RemovesDeletedObjectRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _, db, _, _, _ := recoveryFixture(t, 0)
		chain := consensus.NewMockConsensus(gomock.NewController(t))
		m.baseApp.SetConsensus(chain)
		chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "91").Return(nil, status.Error(codes.Unknown, "No such object"))
		completeSwapIn := reservedSwapIn(chain, db, 7)
		db.EXPECT().GetRecoverFailedObjects([]uint32{7}, gomock.Any(), gomock.Any()).
			Return([]*spdb.RecoverFailedObject{{ObjectID: 91, VirtualGroupID: 7, RedundancyIndex: 0}}, nil)
		db.EXPECT().DeleteRecoverFailedObject(uint64(91)).DoAndReturn(func(uint64) error {
			completeSwapIn()
			return nil
		})

		NewRecoverFailedObjectScheduler(m, 0, 7, 0, new(atomic.Uint64)).Start()
	})
}

type recoveryErrorStore struct {
	*recoveryMemoryStore
	errs map[string]error
}

func (s *recoveryErrorStore) GetPiece(ctx context.Context, key string, offset, limit int64) ([]byte, error) {
	if err := s.errs[key]; err != nil {
		return nil, err
	}
	return s.recoveryMemoryStore.GetPiece(ctx, key, offset, limit)
}

func TestVerifyIntegrityPieceStoreErrors(t *testing.T) {
	unavailable := errors.New("access denied")
	for name, tc := range map[string]struct {
		err     error
		wantErr error
	}{
		"s3 missing key":              {err: awserr.New(s3.ErrCodeNoSuchKey, "The specified key does not exist.", nil)},
		"oss missing key":             {err: oss.ServiceError{StatusCode: 404, Code: "NoSuchKey", Message: "The specified key does not exist."}},
		"missing file":                {err: &os.PathError{Op: "open", Path: "s91_s1_v2", Err: os.ErrNotExist}},
		"memory store missing key":    {err: storage.ErrNoSuchObject},
		"store checksum mismatch":     {err: fmt.Errorf("%w: 1 != 2", storage.ErrChecksumMismatch)},
		"unparseable store checksum":  {err: fmt.Errorf("%w: %q", storage.ErrInvalidChecksum, "x")},
		"store unavailable":           {err: unavailable, wantErr: unavailable},
		"store unavailable, wrapped":  {err: fmt.Errorf("get piece: %w", unavailable), wantErr: unavailable},
		"read deadline":               {err: context.DeadlineExceeded, wantErr: context.DeadlineExceeded},
		"read cancelled by the store": {err: context.Canceled, wantErr: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			m, object, _, db, _, store, meta := recoveryFixture(t, -1)
			key := m.baseApp.PieceOp().ChallengePieceKey(91, 1, -1, 2)
			m.baseApp.SetPieceStore(&recoveryErrorStore{recoveryMemoryStore: store, errs: map[string]error{key: tc.err}})
			db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).Return(meta, nil)
			ok, err := verifyIntegrity(m, object, -1)
			require.False(t, ok)
			if tc.wantErr == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}
