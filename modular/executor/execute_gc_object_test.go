package executor

import (
	"context"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// gcObjectRun records what a gc object task does. The chain has none of the listed objects.
type gcObjectRun struct {
	e      *ExecuteModular
	client *gfspclient.MockGfSpClientAPI
	// noAnswer is the id of an object for which the chain doesn't answer.
	noAnswer string
	// deleted has the prefixes of the deleted pieces.
	deleted []string
	// reported has the current block and the last deleted object id of each report of the task.
	reported [][2]uint64
}

func newGCObjectRun(t *testing.T) *gcObjectRun {
	r := &gcObjectRun{e: setup(t)}
	r.e.spID = 1
	ctrl := gomock.NewController(t)

	r.client = gfspclient.NewMockGfSpClientAPI(ctrl)
	r.client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
		gcTask := task.(coretask.GCObjectTask)
		r.reported = append(r.reported, [2]uint64{gcTask.GetCurrentBlockNumber(), gcTask.GetLastDeletedObjectId()})
		return nil
	}).AnyTimes()
	r.client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
		BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
	}, nil).AnyTimes()
	r.client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&virtualgrouptypes.GlobalVirtualGroup{}, nil).AnyTimes()
	r.e.baseApp.SetGfSpClient(r.client)

	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, objectID string) (*storagetypes.ObjectInfo, error) {
			if objectID == r.noAnswer {
				return nil, errors.New("connection refused")
			}
			return nil, errors.New("No such object")
		}).AnyTimes()
	r.e.baseApp.SetConsensus(chain)

	pieceStore := piecestore.NewMockPieceStore(ctrl)
	pieceStore.EXPECT().DeletePiecesByPrefix(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, prefix string) (uint64, error) {
			r.deleted = append(r.deleted, prefix)
			return 0, nil
		}).AnyTimes()
	r.e.baseApp.SetPieceStore(pieceStore)
	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	r.e.baseApp.SetGfSpDB(db)
	return r
}

// list makes the metadata answer a request for the deleted objects of the blocks from start to end.
func (r *gcObjectRun) list(start, end uint64, objects []*metadatatypes.Object, listedBlock uint64) {
	r.client.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), start, end, true).
		Return(objects, listedBlock, nil)
}

// deletedObject returns an object that was deleted in a block. For an object that was discontinued before, the index
// has in DeleteAt the time at which the chain was to delete it.
func deletedObject(id uint64, block int64, discontinuedUntil int64) *metadatatypes.Object {
	return &metadatatypes.Object{
		ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(id), BucketName: mockBucketName},
		Removed:    true, UpdateAt: block, DeleteAt: discontinuedUntil,
	}
}

// The metadata lists the deleted objects of a block range in parts. The task asks for the rest of the range after each
// part, and is done when a part reaches the end of the range.
func TestGCObjectTaskListsUntilTheEndOfItsRange(t *testing.T) {
	r := newGCObjectRun(t)
	r.list(1, 2000, []*metadatatypes.Object{deletedObject(1, 300, 0)}, 700)
	r.list(701, 2000, []*metadatatypes.Object{deletedObject(2, 1500, 0)}, 2000)

	task := &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{}, StartBlockNumber: 1, EndBlockNumber: 2000}
	r.e.HandleGCObjectTask(context.Background(), task)

	assert.Equal(t, []string{"s1_", "s2_"}, r.deleted)
	assert.Equal(t, [][2]uint64{{300, 0}, {1500, 0}, {2001, 0}}, r.reported)
	assert.NoError(t, task.Error())
}

// The current block of the task is the block in which an object was deleted. For an object that was discontinued
// before, it is not the time that the index has as DeleteAt, which is past the end of every range.
func TestGCObjectTaskGoesOnAfterADiscontinuedObject(t *testing.T) {
	r := newGCObjectRun(t)
	r.list(1, 2000, []*metadatatypes.Object{deletedObject(1, 300, 1790000000), deletedObject(2, 400, 0)}, 2000)

	task := &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{}, StartBlockNumber: 1, EndBlockNumber: 2000}
	r.e.HandleGCObjectTask(context.Background(), task)

	assert.Equal(t, []string{"s1_", "s2_"}, r.deleted)
	assert.Equal(t, [][2]uint64{{300, 0}, {400, 0}, {2001, 0}}, r.reported)
}

// The range stays open while the metadata has not reached its end. The next run asks for the blocks that are missing.
func TestGCObjectTaskWaitsForTheMetadata(t *testing.T) {
	r := newGCObjectRun(t)
	r.list(1, 2000, nil, 700)
	r.list(701, 2000, nil, 700)
	r.list(701, 2000, nil, 2000)

	task := &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{}, StartBlockNumber: 1, EndBlockNumber: 2000}
	r.e.HandleGCObjectTask(context.Background(), task)
	assert.Equal(t, [][2]uint64{{701, 0}}, r.reported)

	r.e.HandleGCObjectTask(context.Background(), task)
	assert.Equal(t, [][2]uint64{{701, 0}, {2001, 0}}, r.reported)
}

// A task that failed runs again from its current block. The manager drops a task whose report is behind an earlier
// report, so the reports of the second run must not be.
func TestGCObjectTaskRunsAgainAfterAnError(t *testing.T) {
	r := newGCObjectRun(t)
	objects := []*metadatatypes.Object{deletedObject(9, 5, 0), deletedObject(12, 5, 0), deletedObject(3, 6, 0)}
	r.list(1, 2000, objects, 2000)
	r.list(5, 2000, objects, 2000)

	task := &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{}, StartBlockNumber: 1, EndBlockNumber: 2000}
	r.noAnswer = "3"
	r.e.HandleGCObjectTask(context.Background(), task)
	assert.Error(t, task.Error())
	assert.Equal(t, []string{"s9_", "s12_"}, r.deleted)

	r.noAnswer = ""
	r.e.HandleGCObjectTask(context.Background(), task)
	assert.Equal(t, []string{"s9_", "s12_", "s9_", "s12_", "s3_"}, r.deleted)
	assert.Equal(t, uint64(2001), task.GetCurrentBlockNumber())
	for i := 1; i < len(r.reported); i++ {
		before, now := r.reported[i-1], r.reported[i]
		assert.False(t, now[0] < before[0] || (now[0] == before[0] && now[1] < before[1]),
			"report %v is behind report %v", now, before)
	}
}
