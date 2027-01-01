package executor

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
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
	db := spdb.NewMockSPDB(ctrl)
	e.baseApp.SetGfSpDB(db)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound)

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
		{name: "database error", storedErr: errDB, err: ErrGfSpDBWithDetail("failed to get object integrity from db, object_id: 1,error: db error")},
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
			db.EXPECT().GetSealedIntegrity(object, int32(-1)).Return(tt.stored, tt.storedErr)
			client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
					return tt.pieces[piece.GetSegmentIdx()], nil
				}).Times(len(tt.pieces))
			store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(tt.written)
			db.EXPECT().SetReplicatePieceChecksum(uint64(1), gomock.Any(), int32(-1), gomock.Any(), int64(0)).Return(nil).Times(tt.written)
			if tt.err == nil {
				db.EXPECT().GetAllReplicatePieceChecksumOptimized(uint64(1), int32(-1), int64(0), uint32(2)).Return(checksums, nil)
				db.EXPECT().SetSealedIntegrity(gomock.Any()).Return(nil)
				db.EXPECT().DeleteAllReplicatePieceChecksum(uint64(1), int32(-1), uint32(2)).Return(nil)
			}

			err := e.HandleMigratePieceTask(t.Context(), &gfsptask.GfSpMigrateGVGTask{}, &gfsptask.GfSpMigratePieceTask{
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
			store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(tt.written)
			db.EXPECT().SetReplicatePieceChecksum(uint64(1), uint32(0), tt.idx, gomock.Any(), int64(0)).Return(nil).Times(tt.written)

			err := e.HandleMigratePieceTask(t.Context(), &gfsptask.GfSpMigrateGVGTask{}, &gfsptask.GfSpMigratePieceTask{
				ObjectInfo: tt.object, StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}, RedundancyIdx: tt.idx,
			})
			if tt.written == 1 {
				tt.err = refused
			}
			require.Equal(t, tt.err, err)
		})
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
	db := spdb.NewMockSPDB(ctrl)
	e.baseApp.SetGfSpDB(db)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound)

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
	db.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).Times(5)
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
