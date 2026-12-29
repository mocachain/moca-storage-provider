package executor

import (
	"context"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// The piece checksums of an object that is being updated are kept. The scan goes on with the piece checksums after
// them: here those of object 6, which is gone from the index and the chain.
func TestGCZombiePieceTaskGoesOnAfterAnUpdatingObject(t *testing.T) {
	updating := gcObject(5, storagetypes.OBJECT_STATUS_SEALED, true)
	for name, inIndex := range map[string]bool{"index has the updating object": true, "only the chain has the updating object": false} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.gcWorker = NewGCWorker(e)
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			ctrl := gomock.NewController(t)

			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			client.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, objectID uint64, _ ...interface{}) (*storagetypes.ObjectInfo, error) {
					if objectID == 5 && inIndex {
						return updating, nil
					}
					return nil, gfspclient.ErrNoSuchObject
				}).AnyTimes()
			e.baseApp.SetGfSpClient(client)

			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "5").Return(updating, nil).AnyTimes()
			chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "6").Return(nil, errors.New("No such object")).AnyTimes()
			e.baseApp.SetConsensus(chain)

			var deleted []string
			pieceStore := piecestore.NewMockPieceStore(ctrl)
			pieceStore.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
				deleted = append(deleted, key)
				return nil
			}).AnyTimes()
			e.baseApp.SetPieceStore(pieceStore)

			db := corespdb.NewMockSPDB(ctrl)
			db.EXPECT().ListIntegrityMetaByObjectIDRange(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
			db.EXPECT().ListReplicatePieceChecksumByObjectIDRange(gomock.Any(), gomock.Any()).Return([]*corespdb.GCPieceMeta{
				{ObjectID: 5, SegmentIndex: 0, RedundancyIndex: 4},
				{ObjectID: 6, SegmentIndex: 0, RedundancyIndex: 2},
			}, nil)
			db.EXPECT().DeleteReplicatePieceChecksum(uint64(6), uint32(0), int32(2)).Return(nil)
			e.baseApp.SetGfSpDB(db)

			e.HandleGCZombiePieceTask(context.Background(), &gfsptask.GfSpGCZombiePieceTask{Task: &gfsptask.GfSpTask{}, EndObjectId: 100})

			assert.Equal(t, []string{"e6_s0_p2"}, deleted)
		})
	}
}

// A task is for the object ids from its start to its end, and the next task starts after that end. The list of the
// integrity metas ends before the id that it is given, so it is given the id after the end of the task.
func TestGCZombiePieceTaskChecksItsLastObjectID(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	e.baseApp.SetGfSpClient(client)
	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().ListIntegrityMetaByObjectIDRange(int64(101), int64(202), true).Return(nil, nil)
	db.EXPECT().ListReplicatePieceChecksumByObjectIDRange(int64(101), int64(201)).Return(nil, nil)
	e.baseApp.SetGfSpDB(db)

	e.HandleGCZombiePieceTask(context.Background(), &gfsptask.GfSpGCZombiePieceTask{
		Task: &gfsptask.GfSpTask{}, StartObjectId: 101, EndObjectId: 201,
	})
}

// The index has object 5 as sealed and not as being updated. Another SP holds slot 4 of its gvg, and this SP holds
// slot 2. Before the scan deletes the piece checksum of slot 4, it asks the chain for the object. It does not ask for
// the piece checksum of slot 2, which it keeps.
func TestGCZombiePieceTaskAsksTheChainBeforeItDeletes(t *testing.T) {
	cases := []struct {
		name     string
		slot     int32
		chain    *storagetypes.ObjectInfo
		chainErr error
		asks     int
		want     []string
	}{
		{name: "chain has the object as being updated", slot: 4, chain: gcObject(5, storagetypes.OBJECT_STATUS_SEALED, true), asks: 1},
		{name: "chain doesn't answer", slot: 4, chainErr: errors.New("connection refused"), asks: 1},
		{
			name: "chain has the object as sealed", slot: 4, chain: gcObject(5, storagetypes.OBJECT_STATUS_SEALED, false), asks: 1,
			want: []string{"e5_s0_p4"},
		},
		{name: "chain has no such object, the gc of deleted objects follows", slot: 4, chainErr: errors.New("No such object"), asks: 1},
		{name: "this SP holds the slot", slot: 2, asks: 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			e.spID = gcSelf
			e.gcWorker = NewGCWorker(e)
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			ctrl := gomock.NewController(t)
			gvg := gcGVG(gcOtherSP, gcSelf)

			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			client.EXPECT().GetObjectByID(gomock.Any(), uint64(5)).Return(gcObject(5, storagetypes.OBJECT_STATUS_SEALED, false), nil)
			client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), mockBucketName).Return(&metadatatypes.Bucket{
				BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(gcBucketID)},
			}, nil)
			client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gcBucketID, gomock.Any()).Return(gvg, nil)
			e.baseApp.SetGfSpClient(client)

			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(&storagetypes.BucketInfo{}, nil).AnyTimes()
			chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), mockBucketName, mockObjectName).Return(c.chain, gvg, c.chainErr).Times(c.asks)
			chain.EXPECT().QuerySwapInInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("swap in info not exist")).AnyTimes()
			e.baseApp.SetConsensus(chain)

			var deleted []string
			pieceStore := piecestore.NewMockPieceStore(ctrl)
			pieceStore.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
				deleted = append(deleted, key)
				return nil
			}).AnyTimes()
			e.baseApp.SetPieceStore(pieceStore)

			db := corespdb.NewMockSPDB(ctrl)
			db.EXPECT().ListIntegrityMetaByObjectIDRange(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
			db.EXPECT().ListReplicatePieceChecksumByObjectIDRange(gomock.Any(), gomock.Any()).Return([]*corespdb.GCPieceMeta{
				{ObjectID: 5, SegmentIndex: 0, RedundancyIndex: c.slot},
			}, nil)
			db.EXPECT().GetRecoverGVGStats(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
			db.EXPECT().QueryMigrateGVGUnit(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
			db.EXPECT().DeleteReplicatePieceChecksum(uint64(5), uint32(0), c.slot).Return(nil).Times(len(c.want))
			e.baseApp.SetGfSpDB(db)

			e.HandleGCZombiePieceTask(context.Background(), &gfsptask.GfSpGCZombiePieceTask{Task: &gfsptask.GfSpTask{}, EndObjectId: 100})

			assert.Equal(t, c.want, deleted)
		})
	}
}
