package receiver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"
)

func TestErrPieceStoreWithDetail(t *testing.T) {
	mock := "mockDetail"
	result := ErrPieceStoreWithDetail(mock)
	assert.Equal(t, mock, result.Description)
}

func TestErrGfSpDBWithDetail(t *testing.T) {
	mock := "mockDetail"
	result := ErrGfSpDBWithDetail(mock)
	assert.Equal(t, mock, result.Description)
}

func TestHandleReceivePieceTask_RepeatedTask(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	q.EXPECT().Has(gomock.Any()).Return(true).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
	}
	err := r.HandleReceivePieceTask(context.TODO(), mockTask, nil)
	assert.NotNil(t, err)
}

func TestHandleReceivePieceTask_PushTaskFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	q.EXPECT().Has(gomock.Any()).Return(false).Times(1)
	q.EXPECT().Push(gomock.Any()).Return(fmt.Errorf("failed to push")).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
	}
	err := r.HandleReceivePieceTask(context.TODO(), mockTask, nil)
	assert.NotNil(t, err)
}

func TestHandleReceivePieceTask_CheckChecksumFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	q.EXPECT().Has(gomock.Any()).Return(false).Times(1)
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
	}
	err := r.HandleReceivePieceTask(context.TODO(), mockTask, nil)
	assert.NotNil(t, err)
}

func TestHandleReceivePieceTask_SetPieceChecksumFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	r.receiveQueue = q
	q.EXPECT().Has(gomock.Any()).Return(false).Times(1)
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	data := []byte{'a'}
	checksum := hash.GenerateChecksum(data)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
		PieceChecksum: checksum,
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetPendingIntegrity(mockTask.ObjectInfo, int32(0)).Return(nil, gorm.ErrRecordNotFound)
	mockSPDB.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(fmt.Errorf("failed to set piece checksum")).Times(1)
	err := r.HandleReceivePieceTask(context.TODO(), mockTask, data)
	assert.NotNil(t, err)
}

func TestHandleReceivePieceTask_PutPieceFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	r.receiveQueue = q
	q.EXPECT().Has(gomock.Any()).Return(false).Times(1)
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	data := []byte{'a'}
	checksum := hash.GenerateChecksum(data)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
		PieceChecksum: checksum,
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetPendingIntegrity(mockTask.ObjectInfo, int32(0)).Return(nil, gorm.ErrRecordNotFound)
	mockSPDB.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockPieceStoreAPI := piecestore.NewMockPieceStore(ctrl)
	r.baseApp.SetPieceStore(mockPieceStoreAPI)
	mockPieceStoreAPI.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(fmt.Errorf("failed to put piece")).Times(1)
	err := r.HandleReceivePieceTask(context.TODO(), mockTask, data)
	assert.NotNil(t, err)
}

func TestHandleReceivePieceTask_HandleReceivePieceTaskSucceed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	r.receiveQueue = q
	q.EXPECT().Has(gomock.Any()).Return(false).Times(1)
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	data := []byte{'a'}
	checksum := hash.GenerateChecksum(data)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
		PieceChecksum: checksum,
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetPendingIntegrity(mockTask.ObjectInfo, int32(0)).Return(nil, gorm.ErrRecordNotFound)
	mockSPDB.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockPieceStoreAPI := piecestore.NewMockPieceStore(ctrl)
	r.baseApp.SetPieceStore(mockPieceStoreAPI)
	mockPieceStoreAPI.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	err := r.HandleReceivePieceTask(context.TODO(), mockTask, data)
	assert.Nil(t, err)
}

func TestHandleDoneReceivePieceTask_PushTaskFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	q.EXPECT().Push(gomock.Any()).Return(fmt.Errorf("failed to push")).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
	}
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.NotNil(t, err)
}

func TestHandleDoneReceivePieceTask_GetAllPieceChecksumFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize: 16 * 1024 * 1024,
			},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("failed to get all piece checksum")).Times(1)
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.NotNil(t, err)
}

func TestHandleDoneReceivePieceTask_PieceCountMismatch(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize: 16 * 1024 * 1024,
			},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).Times(1)
	mockSPDB.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.NotNil(t, err)
}

func TestHandleDoneReceivePieceTask_UsesOnlyChecksumsOfTheTaskVersion(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil)
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(100), PayloadSize: 100, Version: 2, IsUpdating: true}
	task := &gfsptask.GfSpReceivePieceTask{
		Task:          &gfsptask.GfSpTask{},
		ObjectInfo:    object,
		RedundancyIdx: 3,
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16 * 1024 * 1024}},
	}
	db := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(db)
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(uint64(100), int32(3), int64(2), uint32(1)).Return(nil, nil)
	db.EXPECT().GetPendingIntegrity(object, int32(3)).Return(nil, gorm.ErrRecordNotFound)

	_, err := r.HandleDoneReceivePieceTask(context.Background(), task)
	assert.ErrorIs(t, err, ErrUnfinishedTask)
}

func TestHandleDoneReceivePieceTask_Integarty_Mismatch(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
			Checksums:    [][]byte{{1, 2, 3}, {1, 2, 3}},
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize: 16 * 1024 * 1024,
			},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([][]byte{{1, 2, 3}}, nil).Times(1)
	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(mockTask.GetObjectInfo(), nil).Times(1)
	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.NotNil(t, err)
}

func TestHandleDoneReceivePieceTask_RejectsTaskChecksumThatDiffersFromChain(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
			Checksums:    taskChecksums,
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16 * 1024 * 1024},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)

	chainChecksums := [][]byte{{4, 5, 6}, []byte("different-chain-integrity")}
	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:        sdkmath.NewUint(100),
		Checksums: chainChecksums,
	}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)

	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.ErrorIs(t, err, ErrInvalidDataChecksum)
}

func TestHandleDoneReceivePieceTask_SignSecondarySealBlsFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
			Checksums: [][]byte{
				{3, 144, 88, 198, 242, 192, 203, 73, 44, 83, 59, 10, 77, 20, 239, 119, 204, 15, 120, 171, 204, 206, 213, 40, 125, 132, 161, 162, 1, 28, 251, 129},
				{3, 144, 88, 198, 242, 192, 203, 73, 44, 83, 59, 10, 77, 20, 239, 119, 204, 15, 120, 171, 204, 206, 213, 40, 125, 132, 161, 162, 1, 28, 251, 129},
			},
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize: 16 * 1024 * 1024,
			},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([][]byte{{1, 2, 3}}, nil).Times(1)
	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(mockTask.GetObjectInfo(), nil).Times(1)
	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("failed to sign bls")).Times(1)
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.NotNil(t, err)
}

func TestHandleDoneReceivePieceTask_SetObjectIntegrityFailed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
			Checksums: [][]byte{
				{3, 144, 88, 198, 242, 192, 203, 73, 44, 83, 59, 10, 77, 20, 239, 119, 204, 15, 120, 171, 204, 206, 213, 40, 125, 132, 161, 162, 1, 28, 251, 129},
				{3, 144, 88, 198, 242, 192, 203, 73, 44, 83, 59, 10, 77, 20, 239, 119, 204, 15, 120, 171, 204, 206, 213, 40, 125, 132, 161, 162, 1, 28, 251, 129},
			},
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize: 16 * 1024 * 1024,
			},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([][]byte{{1, 2, 3}}, nil).Times(1)
	mockSPDB.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(fmt.Errorf("failed to set integrity")).Times(1)
	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(mockTask.GetObjectInfo(), nil).Times(1)
	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).Times(1)
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.NotNil(t, err)
}

func TestHandleDoneReceivePieceTask_HandleDoneReceivePieceTaskSucceed(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	mockTask := &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
			PayloadSize:  100,
			Checksums: [][]byte{
				{3, 144, 88, 198, 242, 192, 203, 73, 44, 83, 59, 10, 77, 20, 239, 119, 204, 15, 120, 171, 204, 206, 213, 40, 125, 132, 161, 162, 1, 28, 251, 129},
				{3, 144, 88, 198, 242, 192, 203, 73, 44, 83, 59, 10, 77, 20, 239, 119, 204, 15, 120, 171, 204, 206, 213, 40, 125, 132, 161, 162, 1, 28, 251, 129},
			},
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize: 16 * 1024 * 1024,
			},
		},
	}
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([][]byte{{1, 2, 3}}, nil).Times(1)
	mockSPDB.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockSPDB.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).Return(fmt.Errorf("failed to delete all piece checksum")).Times(1)
	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(mockTask.GetObjectInfo(), nil).Times(1)
	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).Times(1)
	mockGRPCAPI.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.Nil(t, err)
}

// newDoneReceiveTask builds a finished receive task for object 100 in GVG 7 that carries the given checksums.
func newDoneReceiveTask(checksums [][]byte, isAgentUpload, isUpdating bool) *gfsptask.GfSpReceivePieceTask {
	return &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
			PayloadSize:  100,
			Checksums:    checksums,
			IsUpdating:   isUpdating,
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16 * 1024 * 1024},
		},
		GlobalVirtualGroupId: 7,
		IsAgentUploadTask:    isAgentUpload,
	}
}

func TestHandleDoneReceivePieceTask_AgentUploadUsesTaskChecksumsWhenChainHasNone(t *testing.T) {
	r := setup(t)
	r.spID = 2
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(taskChecksums, true, false)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)
	mockSPDB.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockSPDB.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	// a delegated object is created on chain without checksums; SealObjectV2 sets them later.
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
	}, nil).Times(1)
	mockConsensus.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(7)).Return(&virtualgrouptypes.GlobalVirtualGroup{PrimarySpId: 1}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), uint64(100), uint32(7), taskChecksums).Return([]byte("signature"), nil).Times(1)
	mockGRPCAPI.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	signature, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.Nil(t, err)
	assert.Equal(t, []byte("signature"), signature)
}

func TestHandleDoneReceivePieceTask_AgentUploadRejectsTaskChecksumThatDoesNotMatchData(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, []byte("does-not-match-received-data")}
	mockTask := newDoneReceiveTask(taskChecksums, true, false)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
	}, nil).Times(1)

	// no SignSecondarySealBls expectation: signing a mismatching list fails the test.
	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)

	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.ErrorIs(t, err, ErrInvalidDataChecksum)
}

func TestHandleDoneReceivePieceTask_RejectsClientUploadWhenChainHasNoChecksums(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(taskChecksums, false, false)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
	}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)

	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.ErrorIs(t, err, ErrInvalidDataChecksum)
}

func TestHandleDoneReceivePieceTask_RejectsAgentUploadWhenSealedObjectHasNoChecksums(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(taskChecksums, true, false)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
	}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)

	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.ErrorIs(t, err, ErrInvalidDataChecksum)
}

func TestHandleDoneReceivePieceTask_ChainChecksumsWinOverTaskChecksumsForAgentUpload(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(taskChecksums, true, false)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
		Checksums:    [][]byte{{4, 5, 6}, []byte("different-chain-integrity")},
	}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)

	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.ErrorIs(t, err, ErrInvalidDataChecksum)
}

func TestHandleDoneReceivePieceTask_UpdatingObjectUsesShadowChecksums(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	shadowChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(shadowChecksums, false, true)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)
	mockSPDB.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockSPDB.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	// the sealed object keeps the previous content's checksums while the update is in flight;
	// the new content's checksums live in the shadow object.
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		BucketName:   "bucket",
		ObjectName:   "object",
		ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
		IsUpdating:   true,
		Checksums:    [][]byte{{7, 8, 9}, []byte("previous-content-integrity")},
	}, nil).Times(1)
	mockConsensus.EXPECT().QueryShadowObjectInfo(gomock.Any(), "bucket", "object").Return(&storagetypes.ShadowObjectInfo{
		Id:        sdkmath.NewUint(100),
		Checksums: shadowChecksums,
	}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), uint64(100), uint32(7), shadowChecksums).Return([]byte("signature"), nil).Times(1)
	mockGRPCAPI.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	signature, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.Nil(t, err)
	assert.Equal(t, []byte("signature"), signature)
}

func TestHandleDoneReceivePieceTask_DelegatedUpdateUsesTaskChecksumsWhenShadowHasNone(t *testing.T) {
	r := setup(t)
	r.spID = 2
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(taskChecksums, true, true)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)
	mockSPDB.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockSPDB.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		BucketName:   "bucket",
		ObjectName:   "object",
		ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
		IsUpdating:   true,
		Checksums:    [][]byte{{7, 8, 9}, []byte("previous-content-integrity")},
	}, nil).Times(1)
	// a delegated update registers a shadow object without checksums; SealObjectV2 sets them later.
	mockConsensus.EXPECT().QueryShadowObjectInfo(gomock.Any(), "bucket", "object").Return(&storagetypes.ShadowObjectInfo{
		Id: sdkmath.NewUint(100),
	}, nil).Times(1)
	mockConsensus.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(7)).Return(&virtualgrouptypes.GlobalVirtualGroup{PrimarySpId: 1}, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), uint64(100), uint32(7), taskChecksums).Return([]byte("signature"), nil).Times(1)
	mockGRPCAPI.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	signature, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.Nil(t, err)
	assert.Equal(t, []byte("signature"), signature)
}

func TestQueryTasks(t *testing.T) {
	r := setup(t)
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	q.EXPECT().ScanTask(gomock.Any()).Times(1)
	r.QueryTasks(context.TODO(), "")
}

func TestHandleDoneReceivePieceTask_RejectsUpdatingObjectWhenShadowRecordMissing(t *testing.T) {
	r := setup(t)
	r.spID = 2
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)

	pieceChecksums := [][]byte{{1, 2, 3}}
	taskChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	// an agent-upload task for an object under update: without a shadow record the task
	// checksums must not be trusted, even though the object is unsealed for update purposes.
	mockTask := newDoneReceiveTask(taskChecksums, true, true)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil).Times(1)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		BucketName:   "bucket",
		ObjectName:   "object",
		ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
		IsUpdating:   true,
		Checksums:    [][]byte{{7, 8, 9}, []byte("previous-content-integrity")},
	}, nil).Times(1)
	// the consensus interface reports a missing shadow record as (nil, nil)
	mockConsensus.EXPECT().QueryShadowObjectInfo(gomock.Any(), "bucket", "object").Return(nil, nil).Times(1)

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)

	_, err := r.HandleDoneReceivePieceTask(context.TODO(), mockTask)
	assert.ErrorIs(t, err, ErrInvalidDataChecksum)
}

func TestHandleDoneReceivePieceTask_MigrationUsesTheChecksumsOfTheSealedObject(t *testing.T) {
	r := setup(t)
	r.spID = 2
	ctrl := gomock.NewController(t)
	q := taskqueue.NewMockTQueueOnStrategy(ctrl)
	r.receiveQueue = q
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	q.EXPECT().Push(gomock.Any()).Return(nil)
	q.EXPECT().PopByKey(gomock.Any()).Return(nil)

	pieceChecksums := [][]byte{{1, 2, 3}}
	sealedChecksums := [][]byte{{4, 5, 6}, hash.GenerateIntegrityHash(pieceChecksums)}
	mockTask := newDoneReceiveTask(sealedChecksums, false, false)
	mockTask.ObjectInfo.ObjectStatus = storagetypes.OBJECT_STATUS_SEALED
	mockTask.SetBucketMigration(true)
	mockSPDB := spdb.NewMockSPDB(ctrl)
	r.baseApp.SetGfSpDB(mockSPDB)
	mockSPDB.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(pieceChecksums, nil)
	mockSPDB.EXPECT().SetPendingIntegrity(mockTask.ObjectInfo, gomock.Any()).Return(nil)
	mockSPDB.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).Return(nil)

	mockConsensus := consensus.NewMockConsensus(ctrl)
	r.baseApp.SetConsensus(mockConsensus)
	mockConsensus.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{
		Id:           sdkmath.NewUint(100),
		ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
		Checksums:    sealedChecksums,
		IsUpdating:   true,
	}, nil)
	mockConsensus.EXPECT().QueryShadowObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(&storagetypes.ShadowObjectInfo{
		Version: 1, Checksums: [][]byte{{7}, {8}},
	}, nil).AnyTimes()

	mockGRPCAPI := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpClient(mockGRPCAPI)
	mockGRPCAPI.EXPECT().SignSecondarySealBls(gomock.Any(), uint64(100), uint32(7), sealedChecksums).Return([]byte("signature"), nil)

	signature, err := r.HandleDoneReceivePieceTask(t.Context(), mockTask)
	assert.NoError(t, err)
	assert.Equal(t, []byte("signature"), signature)
}

// newStoredPieceTask returns a task with the second piece of an object that has two, and the piece checksums of the
// object on chain.
func newStoredPieceTask(data []byte) (*gfsptask.GfSpReceivePieceTask, [][]byte) {
	pieceChecksums := [][]byte{hash.GenerateChecksum([]byte("first")), hash.GenerateChecksum([]byte("second"))}
	return &gfsptask.GfSpReceivePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:           sdkmath.NewUint(100),
			ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
			Checksums:    [][]byte{{1}, {2}, hash.GenerateIntegrityHash(pieceChecksums), {4}},
		},
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
			MaxSegmentSize: 16, RedundantDataChunkNum: 2, RedundantParityChunkNum: 1,
		}},
		SegmentIdx:    1,
		RedundancyIdx: 1,
		PieceChecksum: hash.GenerateChecksum(data),
	}, pieceChecksums
}

func TestHandleReceivePieceTask_StoredPiece(t *testing.T) {
	const same, other = "second", "other"
	errDB := errors.New("db error")
	incomplete := [][]byte{hash.GenerateChecksum([]byte("first"))}
	notErasureCoded := func(task *gfsptask.GfSpReceivePieceTask) {
		task.ObjectInfo.RedundancyType = storagetypes.REDUNDANCY_REPLICA_TYPE
		task.ObjectInfo.Checksums = [][]byte{{1}, {2}, {3}, task.ObjectInfo.Checksums[2]}
	}
	cases := []struct {
		name   string
		data   string
		change func(task *gfsptask.GfSpReceivePieceTask)
		mock   func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta)
		err    error
	}{
		{
			name: "same piece", data: same,
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
			},
		},
		{
			name: "another piece", data: other, err: ErrInvalidDataChecksum,
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
			},
		},
		{
			name: "another piece past the stored ones", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.SegmentIdx = 2 },
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
			},
		},
		{
			name: "the stored pieces are not those of the object on chain", data: other,
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.PieceChecksumList = incomplete
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
				db.EXPECT().DropPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil)
			},
		},
		{
			name: "the stored pieces are those of another version", data: other,
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.ObjectInfo.Version = 3 },
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.Version = 2
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
			},
		},
		{
			name: "the version of the stored pieces is not recorded", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.ObjectInfo.Version = 3 },
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.Version = spdb.UnknownVersion
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
			},
		},
		{
			name: "bucket migration while an update is pending", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.BucketMigration = true },
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{IsUpdating: true, Checksums: task.ObjectInfo.Checksums}, nil)
			},
		},
		{
			name: "bucket migration, same piece", data: same,
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.BucketMigration = true },
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
			},
		},
		{
			name: "bucket migration, the stored pieces are not those of the object on chain", data: other,
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.BucketMigration = true },
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.PieceChecksumList = incomplete
				db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(1)).Return(nil, gorm.ErrRecordNotFound)
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
				db.EXPECT().DropPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil)
			},
		},
		{
			name: "bucket migration, database error", data: same, err: ErrGfSpDBWithDetail("failed to get integrity meta from db, error: db error"),
			change: func(task *gfsptask.GfSpReceivePieceTask) { task.BucketMigration = true },
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, _ *spdb.IntegrityMeta) {
				db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(1)).Return(nil, errDB)
			},
		},
		{
			name: "bucket migration, object that is not erasure coded, stored under another redundancy index", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				notErasureCoded(task)
				task.BucketMigration = true
			},
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.RedundancyIndex = 2
				for _, idx := range []int32{-1, 0, 1} {
					db.EXPECT().GetSealedIntegrity(task.ObjectInfo, idx).Return(nil, gorm.ErrRecordNotFound)
					db.EXPECT().GetPendingIntegrity(task.ObjectInfo, idx).Return(nil, gorm.ErrRecordNotFound)
				}
				db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(2)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
			},
		},
		{
			name: "update", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				task.ObjectInfo.IsUpdating, task.ObjectInfo.Version = true, 3
			},
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.Version = 3
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{IsUpdating: true, Checksums: [][]byte{{1}, {2}, {3}}}, nil)
				chain.EXPECT().QueryShadowObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&storagetypes.ShadowObjectInfo{Version: 3, Checksums: task.ObjectInfo.Checksums}, nil)
			},
		},
		{
			name: "update that is sealed by now", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				task.ObjectInfo.IsUpdating, task.ObjectInfo.Version = true, 3
			},
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.Version = 3
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil, gorm.ErrRecordNotFound)
				db.EXPECT().GetObjectIntegrity(uint64(100), int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{Version: 3, Checksums: task.ObjectInfo.Checksums}, nil)
			},
		},
		{
			name: "first piece of an update", data: other,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				task.ObjectInfo.IsUpdating, task.ObjectInfo.Version = true, 3
			},
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.Version = 2
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil, gorm.ErrRecordNotFound)
				db.EXPECT().GetObjectIntegrity(uint64(100), int32(1)).Return(stored, nil)
			},
		},
		{
			name: "first piece of an update, the version of the object's pieces is not recorded", data: other,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				task.ObjectInfo.IsUpdating, task.ObjectInfo.Version = true, 3
			},
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.Version = spdb.UnknownVersion
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil, gorm.ErrRecordNotFound)
				db.EXPECT().GetObjectIntegrity(uint64(100), int32(1)).Return(stored, nil)
			},
		},
		{
			name: "delegated object that is not sealed", data: other,
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{}, nil)
				db.EXPECT().DropPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil)
			},
		},
		{
			name: "delegated object whose integrity meta stays", data: other, err: ErrGfSpDBWithDetail("failed to delete integrity meta from db, error: db error"),
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{}, nil)
				db.EXPECT().DropPendingIntegrity(task.ObjectInfo, int32(1)).Return(errDB)
			},
		},
		{
			name: "object that is not erasure coded, stored under another redundancy index", data: other, err: ErrInvalidDataChecksum,
			change: notErasureCoded,
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.RedundancyIndex = 2
				for _, idx := range []int32{-1, 0, 1} {
					db.EXPECT().GetPendingIntegrity(task.ObjectInfo, idx).Return(nil, gorm.ErrRecordNotFound)
				}
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(2)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(task.ObjectInfo, nil)
			},
		},
		{
			name: "object that is not erasure coded, without checksums", data: other,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				notErasureCoded(task)
				task.ObjectInfo.Checksums = nil
			},
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				for _, idx := range []int32{-1, 0, 1, 2} {
					meta := *stored
					meta.RedundancyIndex = idx
					db.EXPECT().GetPendingIntegrity(task.ObjectInfo, idx).Return(&meta, nil)
					db.EXPECT().DropPendingIntegrity(task.ObjectInfo, idx).Return(nil)
				}
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{}, nil)
				db.EXPECT().GetReplicatePieceChecksum(uint64(100), uint32(1), int32(-1)).Return(nil, int64(0), gorm.ErrRecordNotFound)
				db.EXPECT().GetReplicatePieceChecksum(uint64(100), uint32(1), int32(0)).Return(task.PieceChecksum, int64(0), nil)
				db.EXPECT().GetReplicatePieceChecksum(uint64(100), uint32(1), int32(2)).Return(hash.GenerateChecksum([]byte(same)), int64(0), nil)
				db.EXPECT().DeleteReplicatePieceChecksum(uint64(100), uint32(1), int32(2)).Return(nil)
			},
		},
		{
			name: "object that is not erasure coded, a piece of another version", data: other,
			change: notErasureCoded,
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, _ *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, gomock.Any()).Return(nil, gorm.ErrRecordNotFound).Times(4)
				db.EXPECT().GetReplicatePieceChecksum(uint64(100), uint32(1), gomock.Any()).Return(hash.GenerateChecksum([]byte(same)), int64(1), nil).Times(3)
			},
		},
		{
			name: "object that is not erasure coded, a checksum stays", data: other,
			err:    ErrGfSpDBWithDetail("failed to delete the checksum of a replaced piece from db, error: db error"),
			change: notErasureCoded,
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, _ *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, gomock.Any()).Return(nil, gorm.ErrRecordNotFound).Times(4)
				db.EXPECT().GetReplicatePieceChecksum(uint64(100), uint32(1), int32(-1)).Return(hash.GenerateChecksum([]byte(same)), int64(0), nil)
				db.EXPECT().DeleteReplicatePieceChecksum(uint64(100), uint32(1), int32(-1)).Return(errDB)
			},
		},
		{
			name: "database error", data: same, err: ErrGfSpDBWithDetail("failed to get integrity meta from db, error: db error"),
			mock: func(db *spdb.MockSPDB, _ *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, _ *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(nil, errDB)
			},
		},
		{
			name: "the chain has another version of the object", data: other, err: ErrInvalidDataChecksum,
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.PieceChecksumList = incomplete
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{Version: 1, Checksums: task.ObjectInfo.Checksums}, nil)
			},
		},
		{
			name: "the chain has another version of the update", data: other, err: ErrInvalidDataChecksum,
			change: func(task *gfsptask.GfSpReceivePieceTask) {
				task.ObjectInfo.IsUpdating, task.ObjectInfo.Version = true, 3
			},
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				stored.PieceChecksumList, stored.Version = incomplete, 3
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{IsUpdating: true, Version: 2}, nil)
				chain.EXPECT().QueryShadowObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&storagetypes.ShadowObjectInfo{Version: 4, Checksums: task.ObjectInfo.Checksums}, nil)
			},
		},
		{
			name: "chain error", data: other, err: errDB,
			mock: func(db *spdb.MockSPDB, chain *consensus.MockConsensus, task *gfsptask.GfSpReceivePieceTask, stored *spdb.IntegrityMeta) {
				db.EXPECT().GetPendingIntegrity(task.ObjectInfo, int32(1)).Return(stored, nil)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(nil, errDB)
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			r := setup(t)
			r.receiveQueue = gfsptqueue.NewGfSpTQueue("receive", 10)
			r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			ctrl := gomock.NewController(t)
			db, chain, store := spdb.NewMockSPDB(ctrl), consensus.NewMockConsensus(ctrl), piecestore.NewMockPieceStore(ctrl)
			r.baseApp.SetGfSpDB(db)
			r.baseApp.SetConsensus(chain)
			r.baseApp.SetPieceStore(store)
			task, pieceChecksums := newStoredPieceTask([]byte(tt.data))
			if tt.change != nil {
				tt.change(task)
			}
			tt.mock(db, chain, task, &spdb.IntegrityMeta{ObjectID: 100, RedundancyIndex: 1, PieceChecksumList: pieceChecksums})
			if tt.err == nil {
				db.EXPECT().SetReplicatePieceChecksum(uint64(100), uint32(1), int32(1), task.PieceChecksum, task.ObjectInfo.Version).Return(nil)
				store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), []byte(tt.data)).Return(nil)
			}
			err := r.HandleReceivePieceTask(t.Context(), task, []byte(tt.data))
			assert.Equal(t, tt.err, err)
		})
	}
}

// An upload is not completed while a piece of it is checked and written, and no piece is while it is completed.
func TestReceivePieceTasks_PiecesAndCompletionTakeTurns(t *testing.T) {
	r := setup(t)
	r.receiveQueue = gfsptqueue.NewGfSpTQueue("receive", 100)
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	ctrl := gomock.NewController(t)
	db, store, chain := spdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl), consensus.NewMockConsensus(ctrl)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	r.baseApp.SetGfSpDB(db)
	r.baseApp.SetPieceStore(store)
	r.baseApp.SetConsensus(chain)
	r.baseApp.SetGfSpClient(client)
	object, pieceChecksums := newStoredPieceTask([]byte("second"))

	var writing, completing atomic.Int32
	// from the first step of a piece to its last one
	db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(1)).DoAndReturn(func(*storagetypes.ObjectInfo, int32) (*spdb.IntegrityMeta, error) {
		writing.Add(1)
		assert.Zero(t, completing.Load(), "a piece is checked while the upload is completed")
		time.Sleep(10 * time.Millisecond)
		return nil, gorm.ErrRecordNotFound
	}).Times(10)
	db.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(10)
	store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string, []byte) error {
		time.Sleep(10 * time.Millisecond)
		assert.Zero(t, completing.Load(), "a piece is written while the upload is completed")
		writing.Add(-1)
		return nil
	}).Times(10)
	// from the first step of the completion to its last one
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(uint64, int32, int64, uint32) ([][]byte, error) {
			assert.Equal(t, int32(1), completing.Add(1), "the upload is completed twice at the same time")
			assert.Zero(t, writing.Load(), "the upload is completed while a piece is written")
			time.Sleep(10 * time.Millisecond)
			return pieceChecksums, nil
		}).Times(5)
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).Return(object.ObjectInfo, nil).Times(5)
	client.EXPECT().SignSecondarySealBls(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(5)
	db.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(5)
	db.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).DoAndReturn(func(uint64, int32) error {
		time.Sleep(10 * time.Millisecond)
		assert.Zero(t, writing.Load(), "a piece is written while the upload is completed")
		completing.Add(-1)
		return nil
	}).Times(5)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	var wg sync.WaitGroup
	for i := range 15 {
		task, _ := newStoredPieceTask([]byte("second"))
		task.ObjectInfo.PayloadSize = 32
		task.SegmentIdx = uint32(i)
		wg.Go(func() {
			if i%3 != 0 {
				assert.NoError(t, r.HandleReceivePieceTask(t.Context(), task, []byte("second")))
				return
			}
			_, err := r.HandleDoneReceivePieceTask(t.Context(), task)
			assert.NoError(t, err)
		})
	}
	wg.Wait()
}

// Two pieces of an object that is not erasure coded have the same name under two redundancy indexes. Their checksum and
// their data are stored together.
func TestReceivePieceTasks_PiecesOfOneNameTakeTurns(t *testing.T) {
	r := setup(t)
	r.receiveQueue = gfsptqueue.NewGfSpTQueue("receive", 100)
	r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	ctrl := gomock.NewController(t)
	db, store := spdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl)
	r.baseApp.SetGfSpDB(db)
	r.baseApp.SetPieceStore(store)

	var writing atomic.Int32
	db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(-1)).DoAndReturn(func(*storagetypes.ObjectInfo, int32) (*spdb.IntegrityMeta, error) {
		assert.Equal(t, int32(1), writing.Add(1), "two pieces are stored at the same time")
		time.Sleep(10 * time.Millisecond)
		return nil, gorm.ErrRecordNotFound
	}).Times(4)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Not(int32(-1))).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	db.EXPECT().GetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, int64(0), gorm.ErrRecordNotFound).AnyTimes()
	db.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(4)
	store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string, []byte) error {
		time.Sleep(10 * time.Millisecond)
		writing.Add(-1)
		return nil
	}).Times(4)

	var wg sync.WaitGroup
	for i := range 4 {
		data := []byte{byte(i % 2)}
		task, _ := newStoredPieceTask(data)
		task.ObjectInfo.RedundancyType = storagetypes.REDUNDANCY_REPLICA_TYPE
		task.RedundancyIdx, task.SegmentIdx = int32(i%2), uint32(i/2)
		wg.Go(func() { assert.NoError(t, r.HandleReceivePieceTask(t.Context(), task, data)) })
	}
	wg.Wait()
}

// receivedPieces is what the database of a receiver has of an object.
type receivedPieces struct {
	metas map[int32]*spdb.IntegrityMeta
	rows  map[int32]map[uint32][]byte
}

func newReceivedPieces(db *spdb.MockSPDB) *receivedPieces {
	p := &receivedPieces{metas: map[int32]*spdb.IntegrityMeta{}, rows: map[int32]map[uint32][]byte{-1: {}, 0: {}, 1: {}, 2: {}}}
	db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).DoAndReturn(func(_ *storagetypes.ObjectInfo, idx int32) (*spdb.IntegrityMeta, error) {
		if meta, ok := p.metas[idx]; ok {
			return meta, nil
		}
		return nil, gorm.ErrRecordNotFound
	}).AnyTimes()
	db.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).DoAndReturn(func(object *storagetypes.ObjectInfo, meta *spdb.IntegrityMeta) error {
		meta.Version = object.Version
		p.metas[meta.RedundancyIndex] = meta
		return nil
	}).AnyTimes()
	db.EXPECT().DropPendingIntegrity(gomock.Any(), gomock.Any()).DoAndReturn(func(_ *storagetypes.ObjectInfo, idx int32) error {
		delete(p.metas, idx)
		return nil
	}).AnyTimes()
	db.EXPECT().SetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ uint64, segment uint32, idx int32, checksum []byte, _ int64) error {
			p.rows[idx][segment] = checksum
			return nil
		}).AnyTimes()
	db.EXPECT().GetReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, segment uint32, idx int32) ([]byte, int64, error) {
		if checksum, ok := p.rows[idx][segment]; ok {
			return checksum, 0, nil
		}
		return nil, 0, gorm.ErrRecordNotFound
	}).AnyTimes()
	db.EXPECT().DeleteReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, segment uint32, idx int32) error {
		delete(p.rows[idx], segment)
		return nil
	}).AnyTimes()
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ uint64, idx int32, _ int64, count uint32) (checksums [][]byte, _ error) {
			for segment := range count {
				if checksum, ok := p.rows[idx][segment]; ok {
					checksums = append(checksums, checksum)
				}
			}
			return checksums, nil
		}).AnyTimes()
	db.EXPECT().DeleteAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, idx int32) error {
		clear(p.rows[idx])
		return nil
	}).AnyTimes()
	return p
}

// An upload is completed only when the pieces that are stored are those of the object.
func TestReceivePieceTasks_CompletionNeedsTheStoredPieces(t *testing.T) {
	checksumOf := func(pieces ...string) []byte {
		var checksums [][]byte
		for _, piece := range pieces {
			checksums = append(checksums, hash.GenerateChecksum([]byte(piece)))
		}
		return hash.GenerateIntegrityHash(checksums)
	}
	for _, tt := range []struct {
		name       string
		redundancy storagetypes.RedundancyType
		delegated  bool
		update     bool
	}{
		{name: "erasure coded"},
		{name: "erasure coded update", update: true},
		{name: "erasure coded, delegated", delegated: true},
		{name: "not erasure coded", redundancy: storagetypes.REDUNDANCY_REPLICA_TYPE},
		{name: "not erasure coded, delegated", redundancy: storagetypes.REDUNDANCY_REPLICA_TYPE, delegated: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := setup(t)
			r.spID = 9
			r.receiveQueue = gfsptqueue.NewGfSpTQueue("receive", 10)
			r.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			ctrl := gomock.NewController(t)
			db, chain, client := spdb.NewMockSPDB(ctrl), consensus.NewMockConsensus(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
			store := piecestore.NewMockPieceStore(ctrl)
			r.baseApp.SetGfSpDB(db)
			r.baseApp.SetConsensus(chain)
			r.baseApp.SetGfSpClient(client)
			r.baseApp.SetPieceStore(store)
			received := newReceivedPieces(db)
			if tt.update {
				db.EXPECT().GetObjectIntegrity(uint64(100), int32(1)).Return(&spdb.IntegrityMeta{}, nil).AnyTimes()
			}
			stored := map[string]string{}
			store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string, data []byte) error {
				stored[key] = string(data)
				return nil
			}).AnyTimes()
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			client.EXPECT().SignSecondarySealBls(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).AnyTimes()
			chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&virtualgrouptypes.GlobalVirtualGroup{PrimarySpId: 1}, nil).AnyTimes()

			var content []string // of the object on chain
			object := func() *storagetypes.ObjectInfo {
				object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(100), RedundancyType: tt.redundancy, PayloadSize: 32}
				if tt.update {
					object.IsUpdating, object.Version = true, 1
				}
				if !tt.delegated {
					object.Checksums = [][]byte{{1}, checksumOf(content...), checksumOf(content...), {4}}
				}
				return object
			}
			chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").DoAndReturn(func(context.Context, string) (*storagetypes.ObjectInfo, error) {
				return object(), nil
			}).AnyTimes()
			chain.EXPECT().QueryShadowObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, string, string) (*storagetypes.ShadowObjectInfo, error) {
					return &storagetypes.ShadowObjectInfo{Version: 1, Checksums: object().Checksums}, nil
				}).AnyTimes()
			task := func(idx int32) *gfsptask.GfSpReceivePieceTask {
				task, _ := newStoredPieceTask(nil)
				task.ObjectInfo, task.RedundancyIdx, task.IsAgentUploadTask = object(), idx, tt.delegated
				return task
			}
			send := func(idx int32, segment uint32, piece string) error {
				task := task(idx)
				task.SegmentIdx, task.PieceChecksum = segment, hash.GenerateChecksum([]byte(piece))
				return r.HandleReceivePieceTask(t.Context(), task, []byte(piece))
			}
			complete := func(idx int32) error {
				task := task(idx)
				task.Finished = true
				task.ObjectInfo.Checksums = [][]byte{{1}, checksumOf(content...), checksumOf(content...), {4}}
				_, err := r.HandleDoneReceivePieceTask(t.Context(), task)
				return err
			}

			// all pieces, twice
			content = []string{"first", "second"}
			for range 2 {
				assert.NoError(t, send(1, 0, "first"))
				assert.NoError(t, send(1, 1, "second"))
				assert.NoError(t, complete(1))
			}
			// one of other content, and the first content again
			content = []string{"other", "second"}
			assert.NoError(t, send(1, 0, "other"))
			content = []string{"first", "second"}
			assert.ErrorIs(t, complete(1), ErrUnfinishedTask)
			assert.NoError(t, send(1, 0, "first"))
			assert.ErrorIs(t, complete(1), ErrUnfinishedTask)
			assert.NoError(t, send(1, 1, "second"))
			assert.NoError(t, complete(1))
			assert.NotNil(t, received.metas[1])

			if tt.redundancy != storagetypes.REDUNDANCY_REPLICA_TYPE {
				return
			}
			// the pieces of two redundancy indexes have the same names
			clear(received.metas)
			assert.NoError(t, send(1, 0, "first"))
			assert.NoError(t, send(1, 1, "second"))
			assert.NoError(t, send(0, 0, "other"))
			assert.ErrorIs(t, complete(1), ErrUnfinishedTask)
			assert.NoError(t, send(1, 0, "first"))
			assert.NoError(t, complete(1))
			for key, piece := range stored {
				assert.Contains(t, []string{"first", "second"}, piece, key)
			}
		})
	}
}
