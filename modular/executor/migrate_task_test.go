package executor

import (
	"context"
	"errors"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// The pieces of an updated object have the storage settings of the time of its latest update.
func TestDoObjectMigrationUsesSettingsOfLatestUpdate(t *testing.T) {
	ctrl := gomock.NewController(t)
	e := setup(t)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	chain := consensus.NewMockConsensus(ctrl)
	e.baseApp.SetConsensus(chain)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	e.baseApp.SetGfSpClient(client)
	e.baseApp.SetGfSpDB(spdb.NewMockSPDB(ctrl))

	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 1, CreateAt: 10, UpdatedAt: 20}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, PrimarySpId: 2}
	params := storagetypes.DefaultParams()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), object.UpdatedAt).Return(&params, nil)
	chain.EXPECT().QueryObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, nil).AnyTimes()
	refused := errors.New("no permission")
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
			require.Equal(t, &params, piece.GetStorageParams())
			return nil, refused
		})

	task := &gfsptask.GfSpMigrateGVGTask{}
	task.InitMigrateGVGTask(0, 0, gvg, -1, &sptypes.StorageProvider{Id: 2}, 0, 0)
	task.ExpireTime = time.Now().Add(time.Hour).Unix()
	err := e.doObjectMigration(context.Background(), task, 0, &metadatatypes.ObjectDetails{Object: &metadatatypes.Object{ObjectInfo: object}, Gvg: gvg})
	require.ErrorContains(t, err, refused.Error())
}

// A piece that differs from the stored one is not written when the stored pieces are those of the object on chain.
func TestHandleMigratePieceTaskKeepsTheStoredPieces(t *testing.T) {
	first, second, other := []byte("first"), []byte("second"), []byte("other")
	checksums := [][]byte{hash.GenerateChecksum(first), hash.GenerateChecksum(second)}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 32, Checksums: [][]byte{hash.GenerateIntegrityHash(checksums)}}
	errDB := errors.New("db error")
	cases := []struct {
		name      string
		stored    *spdb.IntegrityMeta
		storedErr error
		pieces    [][]byte
		written   int
		err       error
	}{
		{name: "nothing stored", storedErr: gorm.ErrRecordNotFound, pieces: [][]byte{first, second}, written: 2},
		{name: "same pieces", stored: &spdb.IntegrityMeta{PieceChecksumList: checksums}, pieces: [][]byte{first, second}, written: 2},
		{name: "another piece", stored: &spdb.IntegrityMeta{PieceChecksumList: checksums}, pieces: [][]byte{first, other}, written: 1, err: ErrMigratedPieceChecksum},
		{name: "a piece more", stored: &spdb.IntegrityMeta{PieceChecksumList: checksums[:1]}, pieces: [][]byte{first, second}, written: 1, err: ErrMigratedPieceChecksum},
		{name: "database error", storedErr: errDB, pieces: [][]byte{first}, err: ErrGfSpDBWithDetail("failed to get object integrity from db, object_id: 1,error: db error")},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			e := setup(t)
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			db, store, client := spdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
			e.baseApp.SetGfSpDB(db)
			e.baseApp.SetPieceStore(store)
			e.baseApp.SetGfSpClient(client)
			db.EXPECT().GetSealedIntegrity(object, int32(-1)).Return(tt.stored, tt.storedErr).Times(len(tt.pieces))
			client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
					return tt.pieces[piece.GetSegmentIdx()], nil
				}).Times(len(tt.pieces))
			db.EXPECT().DeleteReplicatePieceChecksum(uint64(1), gomock.Any(), int32(-1)).Return(nil).Times(tt.written)
			store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(tt.written)
			db.EXPECT().SetReplicatePieceChecksum(uint64(1), gomock.Any(), int32(-1), gomock.Any(), int64(0)).Return(nil).Times(tt.written)
			if tt.err == nil {
				db.EXPECT().GetAllReplicatePieceChecksumOptimized(uint64(1), int32(-1), int64(0), uint32(2)).Return(checksums, nil)
				db.EXPECT().SetSealedIntegrity(gomock.Any()).Return(nil)
				db.EXPECT().DeleteAllReplicatePieceChecksum(uint64(1), int32(-1), uint32(2)).Return(nil)
			}

			err := e.HandleMigratePieceTask(t.Context(), signedGVGTask(), &gfsptask.GfSpMigratePieceTask{
				ObjectInfo: object, StorageParams: params, RedundancyIdx: -1,
			})
			require.Equal(t, tt.err, err)
		})
	}
}

// The pieces that the primary SP of an object without erasure coding has are compared with those that this SP has as a
// secondary one: they have the same names.
func TestHandleMigratePieceTaskKeepsTheStoredCopies(t *testing.T) {
	checksums := [][]byte{hash.GenerateChecksum([]byte("first")), hash.GenerateChecksum([]byte("second"))}
	stored := &spdb.IntegrityMeta{PieceChecksumList: checksums}
	object := func(redundancy storagetypes.RedundancyType) *storagetypes.ObjectInfo {
		sealed := hash.GenerateIntegrityHash(checksums)
		return &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 32, RedundancyType: redundancy, Checksums: [][]byte{sealed, sealed, sealed}}
	}
	errDB := errors.New("db error")
	cases := []struct {
		name    string
		object  *storagetypes.ObjectInfo
		idx     int32
		stored  map[int32]*spdb.IntegrityMeta // by the redundancy indexes that are read
		failing int32                         // the redundancy index whose read fails
		written int
		err     error
	}{
		{name: "stored as a secondary", object: object(storagetypes.REDUNDANCY_REPLICA_TYPE), idx: -1, stored: map[int32]*spdb.IntegrityMeta{-1: nil, 0: nil, 1: stored}, failing: 9, err: ErrMigratedPieceChecksum},
		{name: "nothing stored", object: object(storagetypes.REDUNDANCY_REPLICA_TYPE), idx: -1, stored: map[int32]*spdb.IntegrityMeta{-1: nil, 0: nil, 1: nil}, failing: 9, written: 1},
		{name: "database error", object: object(storagetypes.REDUNDANCY_REPLICA_TYPE), idx: -1, stored: map[int32]*spdb.IntegrityMeta{-1: nil, 0: nil}, failing: 0, err: ErrGfSpDBWithDetail("failed to get object integrity from db, object_id: 1,error: db error")},
		{name: "pieces of a secondary", object: object(storagetypes.REDUNDANCY_REPLICA_TYPE), idx: 0, stored: map[int32]*spdb.IntegrityMeta{0: nil}, failing: 9, written: 1},
		{name: "erasure coded", object: object(storagetypes.REDUNDANCY_EC_TYPE), idx: -1, stored: map[int32]*spdb.IntegrityMeta{-1: nil}, failing: 9, written: 1},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			e := setup(t)
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			db, store, client := spdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
			e.baseApp.SetGfSpDB(db)
			e.baseApp.SetPieceStore(store)
			e.baseApp.SetGfSpClient(client)
			for idx, meta := range tt.stored {
				err := gorm.ErrRecordNotFound
				if idx == tt.failing {
					err = errDB
				} else if meta != nil {
					err = nil
				}
				db.EXPECT().GetSealedIntegrity(tt.object, idx).Return(meta, err)
			}
			refused := errors.New("no more pieces")
			client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("other"), nil).MaxTimes(1)
			client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, refused).MaxTimes(1)
			db.EXPECT().DeleteReplicatePieceChecksum(uint64(1), uint32(0), tt.idx).Return(nil).Times(tt.written)
			store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(tt.written)
			db.EXPECT().SetReplicatePieceChecksum(uint64(1), uint32(0), tt.idx, gomock.Any(), int64(0)).Return(nil).Times(tt.written)

			err := e.HandleMigratePieceTask(t.Context(), signedGVGTask(), &gfsptask.GfSpMigratePieceTask{
				ObjectInfo: tt.object, StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}, RedundancyIdx: tt.idx,
			})
			if tt.written == 1 {
				tt.err = refused
			}
			require.Equal(t, tt.err, err)
		})
	}
}

func signedGVGTask() *gfsptask.GfSpMigrateGVGTask {
	return &gfsptask.GfSpMigrateGVGTask{ExpireTime: time.Now().Add(time.Hour).Unix()}
}

func TestHandleMigratePieceTaskWithoutItsChecksum(t *testing.T) {
	testPieceWithoutItsChecksum(t, func(t *testing.T, e *ExecuteModular, s *successorStore) error {
		client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
		e.baseApp.SetGfSpClient(client)
		client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("other"), nil)
		return e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source"))
	})
}

// A signer that hangs holds up the pieces of an object for a limited time. The signature is valid for some minutes more.
func TestHandleMigratePieceTaskSignerHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
		e.baseApp.SetGfSpClient(client)
		client.EXPECT().SignMigrateGVG(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ *gfsptask.GfSpMigrateGVGTask) ([]byte, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			})
		start := time.Now()
		gvgTask := &gfsptask.GfSpMigrateGVGTask{ExpireTime: start.Add(time.Minute).Unix()}
		require.NoError(t, e.checkAndTryRenewSig(gvgTask))
		require.Equal(t, signMigrateGVGTimeout, time.Since(start))
		require.Equal(t, start.Add(time.Minute).Unix(), gvgTask.GetExpireTime())
	})
}

// The signature for the source SP is renewed between two pieces of an object too.
func TestHandleMigratePieceTaskRenewsTheSignature(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		s := newSuccessorStore(t, e, func(string) {})
		client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
		e.baseApp.SetGfSpClient(client)
		client.EXPECT().SignMigrateGVG(gomock.Any(), gomock.Any()).Return([]byte("renewed"), nil)
		var signatures []string
		client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, gvgTask *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
				signatures = append(signatures, string(gvgTask.GetSignature()))
				assert.Less(t, time.Now().Unix(), gvgTask.GetExpireTime())
				time.Sleep(61 * time.Minute)
				return []byte(s.good[piece.GetSegmentIdx()]), nil
			}).Times(2)
		gvgTask := signedGVGTask()
		gvgTask.Task = &gfsptask.GfSpTask{}
		gvgTask.SetSignature([]byte("first"))
		require.NoError(t, e.HandleMigratePieceTask(t.Context(), gvgTask, migratedPiece(s, "source")))
		require.Equal(t, []string{"first", "renewed"}, signatures)
		require.True(t, s.isComplete())
	})
}

// A signature that is over and can't be renewed ends the copy of an object.
func TestHandleMigratePieceTaskWithoutASignature(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		s := newSuccessorStore(t, e, func(string) {})
		client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
		e.baseApp.SetGfSpClient(client)
		refused := errors.New("the signer refuses")
		client.EXPECT().SignMigrateGVG(gomock.Any(), gomock.Any()).Return(nil, refused)
		client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(context.Context, *gfsptask.GfSpMigrateGVGTask, *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
				time.Sleep(61 * time.Minute)
				return []byte(s.good[0]), nil
			})
		require.Equal(t, refused, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")))
		require.False(t, s.isComplete())
	})
}

func TestHandleMigratePieceTaskStoreHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		s := newSuccessorStore(t, e, func(string) {})
		ctrl := gomock.NewController(t)
		client, store := gfspclient.NewMockGfSpClientAPI(ctrl), piecestore.NewMockPieceStore(ctrl)
		e.baseApp.SetGfSpClient(client)
		e.baseApp.SetPieceStore(store)
		client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(s.good[0]), nil)
		store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ string, _ []byte) error {
			<-ctx.Done()
			return ctx.Err()
		})
		start := time.Now()
		err := e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source"))
		require.ErrorContains(t, err, context.DeadlineExceeded.Error())
		require.Equal(t, putPieceTimeout, time.Since(start))
	})
}

func TestHandleMigratePieceTaskKeepsThePieceWithItsChecksum(t *testing.T) {
	e := setup(t)
	s := newSuccessorStore(t, e, func(string) {})
	client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
	e.baseApp.SetGfSpClient(client)
	require.NoError(t, recoverPiece(e, 0, s.good[0]))
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("other"), nil)
	s.deleteErr = mockErr
	require.ErrorContains(t, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")), mockErr.Error())
	require.Equal(t, s.good[0], s.pieces[0])
}

func TestHandleMigratePieceTaskOfAnotherSlot(t *testing.T) {
	testPiecesOfAnotherSlot(t, func(e *ExecuteModular) error {
		setSources(t, e, func(string, uint32) string { return "piece" })
		pieceTask := migratedPiece(&successorStore{}, "source")
		pieceTask.RedundancyIdx = 1
		return e.HandleMigratePieceTask(t.Context(), signedGVGTask(), pieceTask)
	})
}

// A run that waited for another one compares its pieces with those that the other one has completed.
func TestHandleMigratePieceTaskAfterACompletedRun(t *testing.T) {
	e := setup(t)
	writing, goOn := make(chan struct{}), make(chan struct{})
	var reached atomic.Bool
	s := newSuccessorStore(t, e, func(step string) {
		if step == "write good-1" && reached.CompareAndSwap(false, true) {
			close(writing)
			<-goOn
		}
	})
	client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
	e.baseApp.SetGfSpClient(client)
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
			if piece.GetSrcSpEndpoint() == "other" {
				return []byte("other"), nil
			}
			return []byte(s.good[piece.GetSegmentIdx()]), nil
		}).AnyTimes()

	var wg sync.WaitGroup
	wg.Go(func() {
		assert.NoError(t, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")))
	})
	<-writing
	wg.Go(func() {
		assert.Equal(t, ErrMigratedPieceChecksum, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "other")))
	})
	time.Sleep(50 * time.Millisecond)
	close(goOn)
	wg.Wait()
	require.True(t, s.isComplete())
	require.Equal(t, s.good, s.pieces)
}

func migratedPiece(s *successorStore, endpoint string) *gfsptask.GfSpMigratePieceTask {
	checksums := [][]byte{hash.GenerateChecksum([]byte(s.good[0])), hash.GenerateChecksum([]byte(s.good[1]))}
	return &gfsptask.GfSpMigratePieceTask{
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 2, Checksums: [][]byte{nil, hash.GenerateIntegrityHash(checksums)}},
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 1}},
		SrcSpEndpoint: endpoint,
	}
}

// Two runs get the pieces of the same object. One gets another piece, and writes it last.
func TestHandleMigratePieceTaskRunsTakeTurns(t *testing.T) {
	t.Run("migration", func(t *testing.T) {
		testMigrationAndAnotherRun(t, func(e *ExecuteModular, s *successorStore) error {
			return e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source"))
		}, ErrMigratedPieceChecksum)
	})
	t.Run("recovery", func(t *testing.T) {
		// the recovery can have replaced the other piece before the migration compares the checksums
		testMigrationAndAnotherRun(t, func(e *ExecuteModular, s *successorStore) error {
			s.recoverAll(e)
			return nil
		}, ErrMigratedPieceChecksum, nil)
	})
}

func testMigrationAndAnotherRun(t *testing.T, second func(e *ExecuteModular, s *successorStore) error, results ...error) {
	e := setup(t)
	writing, goOn := make(chan struct{}), make(chan struct{})
	s := newSuccessorStore(t, e, func(step string) {
		if step == "write late" {
			close(writing)
			<-goOn
		}
	})
	setSources(t, e, func(endpoint string, segment uint32) string {
		if endpoint == "other" && segment == 1 {
			return "late"
		}
		return s.good[segment]
	})

	var wg sync.WaitGroup
	wg.Go(func() {
		assert.Contains(t, results, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "other")))
	})
	<-writing
	wg.Go(func() { assert.NoError(t, second(e, s)) })
	time.Sleep(50 * time.Millisecond)
	s.Lock()
	assert.Empty(t, s.pieces[1], "two runs write the same piece")
	s.Unlock()
	assert.False(t, s.isComplete(), "the object is complete while a piece is being written")
	close(goOn)
	wg.Wait()
	require.True(t, s.isComplete())
	require.Equal(t, s.good, s.pieces)
}

// setSources lets the SPs send the pieces that piece returns.
func setSources(t *testing.T, e *ExecuteModular, piece func(endpoint string, segment uint32) string) {
	client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
	e.baseApp.SetGfSpClient(client)
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, pieceTask *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
			return []byte(piece(pieceTask.GetSrcSpEndpoint(), pieceTask.GetSegmentIdx())), nil
		}).AnyTimes()
}

// A recovery does not wait for the pieces that a migration of the object still has to get.
func TestHandleMigratePieceTaskRecoveryGoesOn(t *testing.T) {
	for last, result := range map[string]error{"good-1": nil, "other": ErrMigratedPieceChecksum} {
		t.Run(last, func(t *testing.T) {
			e := setup(t)
			s := newSuccessorStore(t, e, func(string) {})
			asked, send := make(chan struct{}), make(chan struct{})
			setSources(t, e, func(_ string, segment uint32) string {
				if segment == 1 {
					close(asked)
					<-send
					return last
				}
				return s.good[segment]
			})
			migrated := make(chan error, 1)
			go func() { migrated <- e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")) }()
			<-asked

			recovered := make(chan error, 1)
			go func() { recovered <- recoverPiece(e, 1, s.good[1]) }()
			select {
			case err := <-recovered:
				assert.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Error("the recovery waits for the migration")
			}
			assert.True(t, s.isComplete(), "the pieces of both runs complete the object")
			close(send)
			require.Equal(t, result, <-migrated)
			require.Equal(t, s.good, s.pieces)
			require.Empty(t, s.rows[0]+s.rows[1])
		})
	}
}

// Another run completes the object after the migration has compared its last piece.
func TestHandleMigratePieceTaskOfACompletedObject(t *testing.T) {
	for last, result := range map[string]error{"good-1": nil, "other": ErrInvalidPieceChecksumLength} {
		t.Run(last, func(t *testing.T) {
			e, writes := setup(t), 0
			var s *successorStore
			s = newSuccessorStore(t, e, func(step string) {
				if step == "save the checksum" {
					if writes++; writes == 2 {
						s.record = &spdb.IntegrityMeta{PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte(s.good[0])), hash.GenerateChecksum([]byte(s.good[1]))}}
						s.rows = [2]string{}
					}
				}
			})
			setSources(t, e, func(_ string, segment uint32) string { return [2]string{s.good[0], last}[segment] })
			require.Equal(t, result, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")))
			require.Equal(t, 2, writes)
		})
	}
}

// An object is not completed between the check of a migrated piece and its write.
func TestHandleMigratePieceTaskAfterItsCheck(t *testing.T) {
	testPieceAfterItsCheck(t, func(e *ExecuteModular, s *successorStore) {
		setSources(t, e, func(string, uint32) string { return "other" })
		_ = e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")) // its pieces don't match the chain
	})
}

func TestHandleMigratePieceTaskWhileTheObjectIsCompleted(t *testing.T) {
	testPieceWhileTheObjectIsCompleted(t, func(e *ExecuteModular, s *successorStore) {
		setSources(t, e, func(_ string, segment uint32) string { return s.good[segment] })
		assert.NoError(t, e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, "source")))
	})
}

func TestHandleMigratePieceTaskRunsTogether(t *testing.T) {
	for range 30 {
		e := setup(t)
		s := newSuccessorStore(t, e, func(string) { time.Sleep(time.Duration(rand.Intn(2000)) * time.Microsecond) })
		setSources(t, e, func(endpoint string, segment uint32) string {
			if endpoint == "other" {
				return "other"
			}
			return s.good[segment]
		})
		var wg sync.WaitGroup
		for run := range 12 {
			endpoint, data := "source", s.good[run%2]
			if run%3 == 0 {
				endpoint, data = "other", "other"
			}
			wg.Go(func() { _ = recoverPiece(e, run%2, data) })
			if run < 4 {
				wg.Go(func() { _ = e.HandleMigratePieceTask(t.Context(), signedGVGTask(), migratedPiece(s, endpoint)) })
			}
		}
		wg.Wait()
		if s.isComplete() {
			require.Equal(t, s.good, s.pieces)
		}
		s.recoverAll(e)
		require.True(t, s.isComplete())
		require.Equal(t, s.good, s.pieces)
	}
}

// A gvg task is not finished while a piece of the source SP is still missing.
func TestHandleMigrateGVGTaskUnfinishedWithoutAllPieces(t *testing.T) {
	ctrl := gomock.NewController(t)
	e := setup(t)
	e.maxObjectMigrationRetry = 1
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	chain := consensus.NewMockConsensus(ctrl)
	e.baseApp.SetConsensus(chain)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	e.baseApp.SetGfSpClient(client)

	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 1}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, PrimarySpId: 2}
	params := storagetypes.DefaultParams()
	client.EXPECT().ListObjectsInGVGAndBucket(gomock.Any(), gvg.Id, uint64(7), uint64(0), gomock.Any()).
		Return([]*metadatatypes.ObjectDetails{{Object: &metadatatypes.Object{ObjectInfo: object}, Gvg: gvg}}, nil)
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&params, nil)
	chain.EXPECT().QueryObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, nil)
	refused := errors.New("no permission")
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, refused)

	task := &gfsptask.GfSpMigrateGVGTask{}
	task.InitMigrateGVGTask(0, 7, gvg, -1, &sptypes.StorageProvider{Id: 2}, 0, 0)
	task.SetDestGvg(gvg)
	task.ExpireTime = time.Now().Add(time.Hour).Unix()
	e.HandleMigrateGVGTask(context.Background(), task)

	require.False(t, task.GetFinished())
	require.ErrorContains(t, task.Error(), refused.Error())
}

// The report of a run that fails has the objects that were copied before, and the next run goes on after them.
func TestHandleMigrateGVGTaskGoesOnAfterTheCopiedObjects(t *testing.T) {
	ctrl := gomock.NewController(t)
	e := setup(t)
	e.maxObjectMigrationRetry = 1
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	chain := consensus.NewMockConsensus(ctrl)
	e.baseApp.SetConsensus(chain)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	e.baseApp.SetGfSpClient(client)
	db := spdb.NewMockSPDB(ctrl)
	e.baseApp.SetGfSpDB(db)
	store := piecestore.NewMockPieceStore(ctrl)
	e.baseApp.SetPieceStore(store)

	data := []byte("data")
	checksums := [][]byte{hash.GenerateChecksum(data)}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, PrimarySpId: 2}
	var objects []*metadatatypes.ObjectDetails
	for id := uint64(1); id <= 3; id++ {
		objects = append(objects, &metadatatypes.ObjectDetails{Gvg: gvg, Object: &metadatatypes.Object{ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(id), PayloadSize: uint64(len(data)), Checksums: [][]byte{hash.GenerateIntegrityHash(checksums)},
		}}})
	}
	params := storagetypes.DefaultParams()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&params, nil).AnyTimes()
	chain.EXPECT().QueryObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(objects[2].GetObject().GetObjectInfo(), nil).AnyTimes()
	client.EXPECT().ListObjectsInGVGAndBucket(gomock.Any(), gvg.Id, uint64(7), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ uint32, _, after uint64, _ uint32, _ ...any) ([]*metadatatypes.ObjectDetails, error) {
			return objects[after:], nil
		}).Times(3)
	var asked []uint64
	refused := errors.New("no permission")
	missing := true
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
			id := piece.GetObjectInfo().Id.Uint64()
			asked = append(asked, id)
			if id == 3 && missing {
				return nil, refused
			}
			return data, nil
		}).AnyTimes()
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), data).Return(nil).Times(3)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).Times(3)
	db.EXPECT().DeleteReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(3)
	db.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(3)
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(checksums, nil).Times(3)
	db.EXPECT().SetSealedIntegrity(gomock.Any()).Return(nil).Times(3)
	db.EXPECT().DeleteAllReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(3)

	task := &gfsptask.GfSpMigrateGVGTask{}
	task.InitMigrateGVGTask(0, 7, gvg, piecestore.PrimarySPRedundancyIndex, &sptypes.StorageProvider{Id: 2}, 0, 0)
	task.SetDestGvg(gvg)
	task.ExpireTime = time.Now().Add(time.Hour).Unix()
	for range 2 {
		e.HandleMigrateGVGTask(context.Background(), task)
		require.ErrorContains(t, task.Error(), refused.Error())
		require.False(t, task.GetFinished())
		require.Equal(t, uint64(2), task.GetLastMigratedObjectID())
		require.Equal(t, uint64(2*len(data)), task.GetMigratedBytesSize())
	}
	missing = false
	e.HandleMigrateGVGTask(context.Background(), task)
	require.NoError(t, task.Error())
	require.True(t, task.GetFinished())
	require.Equal(t, uint64(3), task.GetLastMigratedObjectID())
	require.Equal(t, uint64(3*len(data)), task.GetMigratedBytesSize())
	require.Equal(t, []uint64{1, 2, 3, 3, 3}, asked)
}
