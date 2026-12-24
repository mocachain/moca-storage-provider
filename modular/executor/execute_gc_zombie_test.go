package executor

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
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
