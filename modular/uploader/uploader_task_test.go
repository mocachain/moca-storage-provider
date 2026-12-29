package uploader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	servicetypes "github.com/mocachain/moca-storage-provider/store/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func TestUploadModular_PreUploadObject(t *testing.T) {
	cases := []struct {
		name             string
		uploadObjectTask coretask.UploadObjectTask
		wantedErr        error
	}{
		{
			name:             "1",
			uploadObjectTask: nil,
			wantedErr:        ErrDanglingUploadTask,
		},
		{
			name: "2",
			uploadObjectTask: &gfsptask.GfSpUploadObjectTask{
				ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_DISCONTINUED},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
			},
			wantedErr: ErrNotCreatedState,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			u := setup(t)
			err := u.PreUploadObject(context.TODO(), tt.uploadObjectTask)
			assert.Equal(t, tt.wantedErr, err)
		})
	}
}

func TestUploadModular_PreUploadObjectSuccess(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DOING), "", nil).Times(1)

	m1.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreUploadObject(context.TODO(), uploadObjectTask)
	assert.Nil(t, err)
}

func TestUploadModular_PreUploadObjectFailure1(t *testing.T) {
	t.Log("Failure case description: task repeated")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(true).Times(1)

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrRepeatedTask, err)
}

func TestUploadModular_PreUploadObjectFailure2(t *testing.T) {
	t.Log("Failure case description: failed to begin upload object task")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).Return(mockErr).Times(1)

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, mockErr, err)
}

func TestUploadModular_PreUploadObjectFailure3(t *testing.T) {
	t.Log("Can't proceed for object which had been fully uploaded")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE), "", nil).Times(1)
	m1.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrInvalidUploadRequest, err)
}

func TestUploadModular_PreUploadObjectFailure4(t *testing.T) {
	t.Log("failed to get upload object state")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", mockErr).Times(1)
	m1.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrGetObjectUploadState, err)
}

func TestUploadModular_PreUploadObjectFailure5(t *testing.T) {
	t.Log("Can't proceed for object which had been fully uploaded")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING), "", nil).Times(1)
	m1.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrInvalidUploadRequest, err)
}

func TestUploadModular_HandleUploadObjectTaskSuccess1(t *testing.T) {
	t.Log("Success case description: succeed to upload payload to piece store")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetObjectIntegrity(gomock.Any()).Return(nil).AnyTimes()
	m3.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
			Checksums: [][]byte{{
				227, 176, 196, 66, 152, 252, 28, 20, 154, 251, 244, 200, 153, 111, 185, 36, 39, 174, 65,
				228, 100, 155, 147, 76, 164, 149, 153, 27, 120, 82, 184, 85,
			}},
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Nil(t, err)
}

func TestUploadModular_HandleUploadObjectForUpdateTaskSuccess1(t *testing.T) {
	t.Log("Success case description: succeed to upload payload to piece store")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetShadowObjectIntegrity(gomock.Any()).Return(nil).AnyTimes()
	m3.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
			Checksums: [][]byte{{
				227, 176, 196, 66, 152, 252, 28, 20, 154, 251, 244, 200, 153, 111, 185, 36, 39, 174, 65,
				228, 100, 155, 147, 76, 164, 149, 153, 27, 120, 82, 184, 85,
			}},
			IsUpdating: true,
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Nil(t, err)
}

func TestUploadModular_HandleUploadObjectTaskFailure1(t *testing.T) {
	t.Log("Failure case description: failed to push upload queue")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().Push(gomock.Any()).Return(mockErr).Times(1)
	m.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	err := u.HandleUploadObjectTask(context.TODO(), &gfsptask.GfSpUploadObjectTask{}, nil)
	assert.Equal(t, mockErr, err)
}

func TestUploadModular_HandleUploadObjectTaskFailure2(t *testing.T) {
	t.Log("Failure case description: failed to put segment piece to piece store")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(1, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task:          &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_HandleUploadObjectTaskFailure3(t *testing.T) {
	t.Log("Failure case description: invalid integrity hash")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task:          &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo:    &storagetypes.ObjectInfo{Checksums: [][]byte{[]byte("test")}},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Equal(t, ErrInvalidIntegrity, err)
}

func TestUploadModular_HandleUploadObjectTaskFailure4(t *testing.T) {
	t.Log("Failure case description: failed to write integrity hash to db")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetObjectIntegrity(gomock.Any()).Return(mockErr).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
			Checksums: [][]byte{{
				227, 176, 196, 66, 152, 252, 28, 20, 154, 251, 244, 200, 153, 111, 185, 36, 39, 174, 65,
				228, 100, 155, 147, 76, 164, 149, 153, 27, 120, 82, 184, 85,
			}},
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_HandleUploadObjectTaskFailure5(t *testing.T) {
	t.Log("Failure case description: stream closed abnormally")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, mockErr).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:        sdkmath.NewUint(1),
			Checksums: [][]byte{{227, 176, 196, 66, 152, 252, 28, 20, 154, 251, 244, 200, 153, 111, 185, 36, 39, 174, 65, 228, 100, 155, 147, 76, 164, 149, 153, 27, 120, 82, 184, 85}},
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Equal(t, ErrClosedStream, err)
}

func TestUploadModular_HandleUploadObjectTaskFailure6(t *testing.T) {
	t.Log("Failure case description: failed to put segment piece to piece store")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(1, nil).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleUploadObjectTask(context.TODO(), uploadObjectTask, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_ObjectWithoutChecksums(t *testing.T) {
	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)}
	cases := map[string]func(u *UploadModular) error{
		"upload": func(u *UploadModular) error {
			return u.HandleUploadObjectTask(context.Background(), &gfsptask.GfSpUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: &storagetypes.Params{},
			}, strings.NewReader(""))
		},
		"resumable upload": func(u *UploadModular) error {
			return u.HandleResumableUploadObjectTask(context.Background(), &gfsptask.GfSpResumableUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: &storagetypes.Params{}, Completed: true,
			}, strings.NewReader(""))
		},
	}
	for name, handle := range cases {
		t.Run(name, func(t *testing.T) {
			u := setup(t)
			u.uploadQueue = gfsptqueue.NewGfSpTQueue("upload", 1)
			u.resumeableUploadQueue = gfsptqueue.NewGfSpTQueue("resumable", 1)
			ctrl := gomock.NewController(t)
			pieceOp := piecestore.NewMockPieceOp(ctrl)
			pieceOp.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1))
			u.baseApp.SetPieceOp(pieceOp)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			u.baseApp.SetGfSpClient(client)
			db := corespdb.NewMockSPDB(ctrl)
			db.EXPECT().GetObjectIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{}, nil).AnyTimes()
			u.baseApp.SetGfSpDB(db)

			require.ErrorIs(t, handle(u), ErrInvalidIntegrity)
		})
	}
}

func TestUploadModular_PreResumableUploadObject(t *testing.T) {
	cases := []struct {
		name             string
		uploadObjectTask coretask.ResumableUploadObjectTask
		wantedErr        error
	}{
		{
			name:             "1",
			uploadObjectTask: nil,
			wantedErr:        ErrDanglingUploadTask,
		},
		{
			name: "2",
			uploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
				ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_DISCONTINUED},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
			},
			wantedErr: ErrNotCreatedState,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			u := setup(t)
			err := u.PreResumableUploadObject(context.TODO(), tt.uploadObjectTask)
			assert.Equal(t, tt.wantedErr, err)
		})
	}
}

func TestUploadModular_PreResumableUploadObjectSuccess(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DOING), "", nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreResumableUploadObject(context.TODO(), uploadObjectTask)
	assert.Nil(t, err)
}

func TestUploadModular_PreResumableUploadObjectFailure1(t *testing.T) {
	t.Log("Failure case description: task repeated")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(true).Times(1)

	uploadObjectTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreResumableUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrRepeatedTask, err)
}

func TestUploadModular_PreResumableUploadObjectFailure2(t *testing.T) {
	t.Log("Failure case description: failed to begin upload object task")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil)
	m1.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).Return(mockErr).Times(1)

	uploadObjectTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreResumableUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, mockErr, err)
}

func TestUploadModular_PreResumableUploadObjectFailure3(t *testing.T) {
	t.Log("Can't proceed for object which had been fully uploaded")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE), "", nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreResumableUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrInvalidUploadRequest, err)
}

func TestUploadModular_PreResumableUploadObjectFailure4(t *testing.T) {
	t.Log("failed to get upload object state")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", mockErr).Times(1)

	uploadObjectTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreResumableUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrGetObjectUploadState, err)
}

func TestUploadModular_PreResumableUploadObjectFailure5(t *testing.T) {
	t.Log("Can't proceed for object which had been fully uploaded")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Has(gomock.Any()).Return(false).Times(1)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().GetUploadObjectState(gomock.Any(), gomock.Any()).Return(int32(servicetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING), "", nil).Times(1)

	uploadObjectTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{MaxPayloadSize: 1},
	}
	err := u.PreResumableUploadObject(context.TODO(), uploadObjectTask)
	assert.Equal(t, ErrInvalidUploadRequest, err)
}

func TestUploadModular_validateResumableUploadOffset(t *testing.T) {
	tests := []struct {
		name          string
		offset        uint64
		payloadSize   uint64
		segmentSize   uint64
		persistedSize uint64
		queryErr      error
		wantErr       error
	}{
		{
			name:        "first upload starts at zero",
			payloadSize: 32,
			segmentSize: 8,
			queryErr:    gorm.ErrRecordNotFound,
		},
		{
			name:        "first upload rejects a non-zero offset",
			offset:      8,
			payloadSize: 32,
			segmentSize: 8,
			queryErr:    gorm.ErrRecordNotFound,
			wantErr:     ErrInvalidResumeOffset,
		},
		{
			name:          "resume matches persisted progress",
			offset:        16,
			payloadSize:   32,
			segmentSize:   8,
			persistedSize: 16,
		},
		{
			name:          "resume cannot skip persisted progress",
			offset:        24,
			payloadSize:   32,
			segmentSize:   8,
			persistedSize: 16,
			wantErr:       ErrInvalidResumeOffset,
		},
		{
			name:          "resume can replay persisted progress",
			offset:        8,
			payloadSize:   32,
			segmentSize:   8,
			persistedSize: 16,
		},
		{
			name:          "resume offset must be segment aligned",
			offset:        15,
			payloadSize:   32,
			segmentSize:   8,
			persistedSize: 15,
			wantErr:       ErrInvalidResumeOffset,
		},
		{
			name:          "resume offset cannot reach payload end",
			offset:        32,
			payloadSize:   32,
			segmentSize:   8,
			persistedSize: 32,
			wantErr:       ErrInvalidResumeOffset,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := setup(t)
			ctrl := gomock.NewController(t)
			db := corespdb.NewMockSPDB(ctrl)
			u.baseApp.SetGfSpDB(db)

			db.EXPECT().GetObjectIntegrity(uint64(1), int32(piecestore.PrimarySPRedundancyIndex)).
				Return(&corespdb.IntegrityMeta{ObjectSize: tt.persistedSize}, tt.queryErr).AnyTimes()

			task := &gfsptask.GfSpResumableUploadObjectTask{
				ObjectInfo: &storagetypes.ObjectInfo{
					Id:          sdkmath.NewUint(1),
					PayloadSize: tt.payloadSize,
				},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: tt.segmentSize}},
				Offset:        tt.offset,
			}

			err := u.validateResumableUploadOffset(task)
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestUploadModular_validateResumableUploadOffsetUsesShadowProgressForUpdate(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetShadowObjectIntegrity(uint64(1), int32(piecestore.PrimarySPRedundancyIndex)).
		Return(&corespdb.ShadowIntegrityMeta{ObjectSize: 16}, nil)

	task := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:          sdkmath.NewUint(1),
			PayloadSize: 32,
			IsUpdating:  true,
		},
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}},
		Offset:        16,
	}

	assert.NoError(t, u.validateResumableUploadOffset(task))
}

func TestUploadModular_HandleResumableUploadObjectTaskSuccess(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetObjectIntegrity(gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Nil(t, err)
}

func TestUploadModular_HandleResumableUploadObjectForUpdateTaskSuccess(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetShadowObjectIntegrity(gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			IsUpdating: true,
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Nil(t, err)
}

// TestUploadModular_HandleResumableUploadObjectTaskRejectsPayloadSizeMismatch
// covers agent and non-agent uploads whose stored pieces don't add up to the object's
// declared payload size: the handler must reject synchronously (matching how
// HandleUploadObjectTask's identical check already behaves), not fall through
// to mark the upload done while a separate goroutine asks the chain to reject
// the object. No SetObjectIntegrity/UpdateUploadProgress expectation is
// registered below, so gomock fails loudly if the handler still reaches them.
func TestUploadModular_HandleResumableUploadObjectTaskRejectsPayloadSizeMismatch(t *testing.T) {
	for _, isAgent := range []bool{true, false} {
		t.Run(fmt.Sprintf("agent=%t", isAgent), func(t *testing.T) {
			u := setup(t)
			ctrl := gomock.NewController(t)

			m := gfspclient.NewMockstdLib(ctrl)
			m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

			m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
			u.resumeableUploadQueue = m1
			m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
			m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

			m2 := piecestore.NewMockPieceOp(ctrl)
			u.baseApp.SetPieceOp(m2)
			m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

			m3 := corespdb.NewMockSPDB(ctrl)
			u.baseApp.SetGfSpDB(m3)
			// the stored pieces only total 5 bytes, but the object claims a 100-byte payload
			m3.EXPECT().GetObjectIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
				ObjectSize: 5,
			}, nil).Times(2)

			m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
			u.baseApp.SetGfSpClient(m4)
			m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			// the async on-chain reject (unchanged by this fix) - let it succeed
			// immediately so the background goroutine it runs in exits cleanly.
			m4.EXPECT().RejectUnSealObject(gomock.Any(), gomock.Any()).Return("", nil).AnyTimes()
			m5 := consensus.NewMockConsensus(ctrl)
			u.baseApp.SetConsensus(m5)
			m5.EXPECT().ListenRejectUnSealObject(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()

			task := &gfsptask.GfSpResumableUploadObjectTask{
				Task: &gfsptask.GfSpTask{TaskPriority: 1},
				ObjectInfo: &storagetypes.ObjectInfo{
					Id:          sdkmath.NewUint(1),
					PayloadSize: 100,
					Checksums:   [][]byte{hash.GenerateIntegrityHash(nil)},
				},
				StorageParams: &storagetypes.Params{},
				Completed:     true,
				IsAgentUpload: isAgent,
			}
			err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
			assert.ErrorIs(t, err, ErrPayloadSize)

		})
	}
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure1(t *testing.T) {
	t.Log("Failure case description: failed to push upload queue")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m
	m.EXPECT().Push(gomock.Any()).Return(mockErr).Times(1)
	m.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()
	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m1)
	m1.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)}}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, nil)
	assert.Equal(t, mockErr, err)
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure2(t *testing.T) {
	t.Log("Failure case description: failed to put segment piece to piece store")
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(1, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()
	u.baseApp.SetPieceStore(m4)

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure3(t *testing.T) {
	t.Log("Failure case description: failed to append integrity checksum to db")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(1, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	u.baseApp.SetPieceStore(m4)

	m5 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m5)
	m5.EXPECT().UpdatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure4(t *testing.T) {
	t.Log("Failure case description: failed to get object integrity hash")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m4)
	m4.EXPECT().GetObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil, mockErr).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
		Completed:     true,
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Equal(t, err, mockErr)
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure5(t *testing.T) {
	t.Log("Failure case description: invalid integrity hash")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m4)
	m4.EXPECT().GetObjectIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{[]byte("test")},
	}, nil).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:        sdkmath.NewUint(1),
			Checksums: [][]byte{[]byte("mock")},
		},
		StorageParams: &storagetypes.Params{},
		Completed:     true,
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Equal(t, ErrInvalidIntegrity, err)
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure6(t *testing.T) {
	t.Log("Failure case description: failed to write integrity hash to db")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, io.EOF).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m4)
	m4.EXPECT().GetObjectIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{[]byte("test")},
	}, nil).AnyTimes()
	m4.EXPECT().UpdateIntegrityChecksum(gomock.Any()).Return(mockErr).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
			Checksums: [][]byte{{
				159, 134, 208, 129, 136, 76, 125, 101, 154, 47, 234, 160, 197, 90, 208, 21, 163, 191,
				79, 27, 43, 11, 130, 44, 209, 93, 108, 21, 176, 240, 10, 8,
			}},
		},
		StorageParams: &storagetypes.Params{},
		Completed:     true,
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure7(t *testing.T) {
	t.Log("Failure case description: stream closed abnormally")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(0, mockErr).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Equal(t, ErrClosedStream, err)
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure8(t *testing.T) {
	t.Log("Failure case description: failed to put segment piece to piece store")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(1, nil).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_HandleResumableUploadObjectTaskFailure9(t *testing.T) {
	t.Log("Failure case description: failed to append integrity checksum to db")
	u := setup(t)
	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockstdLib(ctrl)
	m.EXPECT().Read(gomock.Any()).Return(1, nil).AnyTimes()

	m1 := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = m1
	m1.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	m1.EXPECT().PopByKey(gomock.Any()).Return(&gfsptask.GfSpResumableUploadObjectTask{}).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m5 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m5)
	m5.EXPECT().UpdatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	task := &gfsptask.GfSpResumableUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1),
		},
		StorageParams: &storagetypes.Params{},
	}
	err := u.HandleResumableUploadObjectTask(context.TODO(), task, m)
	assert.Contains(t, err.Error(), mockErr.Error())
}

func TestUploadModular_PostUploadObject(t *testing.T) {
	u := setup(t)
	u.PostUploadObject(context.TODO(), &gfsptask.GfSpUploadObjectTask{})
}

func TestUploadModular_QueryTasks(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)

	m := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.uploadQueue = m
	m.EXPECT().ScanTask(gomock.Any()).AnyTimes()

	result, err := u.QueryTasks(context.TODO(), "111")
	assert.Nil(t, err)
	assert.Equal(t, 0, len(result))
}

func TestUploadModular_PostResumableUploadObject(t *testing.T) {
	u := setup(t)
	u.PostResumableUploadObject(context.TODO(), &gfsptask.GfSpResumableUploadObjectTask{})
}

func TestStreamReadAt(t *testing.T) {
	cases := []struct {
		name         string
		stream       io.Reader
		b            []byte
		wantedResult int
		wantedErr    error
	}{
		{
			name:         "1",
			stream:       nil,
			b:            nil,
			wantedResult: 0,
			wantedErr:    errors.New(("failed to read due to invalid args")),
		},
		{
			name:         "2",
			stream:       strings.NewReader("mock"),
			b:            []byte("test"),
			wantedResult: 4,
			wantedErr:    nil,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			result, err := StreamReadAt(tt.stream, tt.b)
			assert.Equal(t, tt.wantedResult, result)
			assert.Equal(t, tt.wantedErr, err)
		})
	}
}

func TestPreResumableUploadChecksFinishedStateBeforeOffset(t *testing.T) {
	for _, state := range []servicetypes.TaskState{servicetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE, servicetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING} {
		t.Run(state.String(), func(t *testing.T) {
			u := setup(t)
			ctrl := gomock.NewController(t)
			queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
			u.resumeableUploadQueue = queue
			queue.EXPECT().Has(gomock.Any()).Return(false)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			u.baseApp.SetGfSpClient(client)
			client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(state), "", nil)
			// Neither integrity lookup nor manager notification is allowed for finished uploads.
			u.baseApp.SetGfSpDB(corespdb.NewMockSPDB(ctrl))
			task := &gfsptask.GfSpResumableUploadObjectTask{
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}, Offset: 16,
			}
			require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), task), ErrInvalidUploadRequest)
		})
	}
}

func TestResumableUploadDiscardsPartialSegmentAndCanResume(t *testing.T) {
	for _, updating := range []bool{false, true} {
		t.Run(fmt.Sprintf("updating=%t", updating), func(t *testing.T) {
			u := setup(t)
			ctrl := gomock.NewController(t)
			queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
			u.resumeableUploadQueue = queue
			queue.EXPECT().Push(gomock.Any()).Return(nil).Times(3)
			queue.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(3)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			u.baseApp.SetGfSpClient(client)
			reported := make(chan struct{}, 3)
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, coretask.Task) error { reported <- struct{}{}; return nil }).Times(3)
			op := piecestore.NewMockPieceOp(ctrl)
			u.baseApp.SetPieceOp(op)
			op.EXPECT().MaxSegmentPieceSize(uint64(19), uint64(8)).Return(int64(8)).Times(3)
			op.EXPECT().SegmentPieceKey(uint64(1), uint32(0), int64(0)).Return("segment0")
			op.EXPECT().SegmentPieceKey(uint64(1), uint32(1), int64(0)).Return("segment1")
			op.EXPECT().SegmentPieceKey(uint64(1), uint32(2), int64(0)).Return("segment2")
			pieces := piecestore.NewMockPieceStore(ctrl)
			u.baseApp.SetPieceStore(pieces)
			pieces.EXPECT().PutPiece(gomock.Any(), "segment0", []byte("abcdefgh")).Return(nil)
			pieces.EXPECT().PutPiece(gomock.Any(), "segment1", []byte("ijklmnop")).Return(nil)
			pieces.EXPECT().PutPiece(gomock.Any(), "segment2", []byte("qrs")).Return(nil)
			db := corespdb.NewMockSPDB(ctrl)
			u.baseApp.SetGfSpDB(db)
			gomock.InOrder(
				db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(mockErr),
				db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil),
			)
			if updating {
				db.EXPECT().GetShadowObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound)
				db.EXPECT().UpdateShadowPieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("abcdefgh")), int64(0), uint64(8)).Return(nil)
				db.EXPECT().UpdateShadowPieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("ijklmnop")), int64(0), uint64(8)).Return(nil)
				db.EXPECT().GetShadowObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.ShadowIntegrityMeta{ObjectSize: 8, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh"))}}, nil).Times(2)
				db.EXPECT().UpdateShadowPieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("qrs")), int64(0), uint64(3)).Return(nil)
				db.EXPECT().GetShadowObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.ShadowIntegrityMeta{ObjectSize: 19, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh")), hash.GenerateChecksum([]byte("ijklmnop")), hash.GenerateChecksum([]byte("qrs"))}}, nil).Times(3)
				db.EXPECT().UpdateShadowIntegrityChecksum(gomock.Any()).Return(nil).Times(2)
			} else {
				db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound)
				db.EXPECT().UpdatePieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("abcdefgh")), uint64(8)).Return(nil)
				db.EXPECT().UpdatePieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("ijklmnop")), uint64(8)).Return(nil)
				db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 8, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh"))}}, nil).Times(2)
				db.EXPECT().UpdatePieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("qrs")), uint64(3)).Return(nil)
				db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 19, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh")), hash.GenerateChecksum([]byte("ijklmnop")), hash.GenerateChecksum([]byte("qrs"))}}, nil).Times(3)
				db.EXPECT().UpdateIntegrityChecksum(gomock.Any()).Return(nil).Times(2)
			}
			task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 19, IsUpdating: updating}, StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}}
			require.ErrorIs(t, u.HandleResumableUploadObjectTask(context.Background(), task, strings.NewReader("abcdefghijk")), ErrClosedStream)
			<-reported
			resumed := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: task.ObjectInfo, StorageParams: task.StorageParams, Offset: 0, Completed: true, IsAgentUpload: true}
			require.NoError(t, u.validateResumableUploadOffset(resumed))
			require.Error(t, u.HandleResumableUploadObjectTask(context.Background(), resumed, strings.NewReader("abcdefghijklmnopqrs")))
			<-reported
			// The final pieces exist, but writing DONE failed. Replay must not append them again.
			retryTask := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: task.ObjectInfo, StorageParams: task.StorageParams, Offset: 0, Completed: true, IsAgentUpload: true}
			require.NoError(t, u.HandleResumableUploadObjectTask(context.Background(), retryTask, strings.NewReader("abcdefghijklmnopqrs")))
			<-reported
		})
	}
}

func TestResumableUploadRetriesPersistedFinalRequest(t *testing.T) {
	for _, updating := range []bool{false, true} {
		for _, tc := range []struct {
			name, payload, resent string
			offset                uint64
			wantErr               error
		}{
			{"short final", "abcdefghijk", "ijk", 8, nil},
			{"full final", "abcdefghijklmnop", "ijklmnop", 8, nil},
			{"multiple segments", "abcdefghijklmnopqrs", "abcdefghijklmnopqrs", 0, nil},
			{"completion only", "abcdefghijk", "", 11, nil},
			{"different bytes", "abcdefghijk", "xyz", 8, ErrInvalidIntegrity},
			{"truncated replay", "abcdefghijklmnop", "ijk", 8, ErrInvalidIntegrity},
			{"extra bytes", "abcdefghijk", "ijkl", 8, ErrPayloadSize},
		} {
			t.Run(fmt.Sprintf("%s/update=%t", tc.name, updating), func(t *testing.T) {
				u := setup(t)
				ctrl := gomock.NewController(t)
				queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
				u.resumeableUploadQueue = queue
				queue.EXPECT().Push(gomock.Any()).Return(nil)
				queue.EXPECT().PopByKey(gomock.Any()).Return(nil)
				client := gfspclient.NewMockGfSpClientAPI(ctrl)
				u.baseApp.SetGfSpClient(client)
				reported := make(chan struct{}, 1)
				client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, coretask.Task) error { reported <- struct{}{}; return nil })
				op := piecestore.NewMockPieceOp(ctrl)
				u.baseApp.SetPieceOp(op)
				op.EXPECT().MaxSegmentPieceSize(uint64(len(tc.payload)), uint64(8)).Return(int64(8))
				// Persisted pieces must never be written or appended again.
				u.baseApp.SetPieceStore(piecestore.NewMockPieceStore(ctrl))
				var checksums [][]byte
				for start := 0; start < len(tc.payload); start += 8 {
					end := start + 8
					if end > len(tc.payload) {
						end = len(tc.payload)
					}
					checksums = append(checksums, hash.GenerateChecksum([]byte(tc.payload[start:end])))
				}
				db := corespdb.NewMockSPDB(ctrl)
				u.baseApp.SetGfSpDB(db)
				if updating {
					db.EXPECT().GetShadowObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.ShadowIntegrityMeta{ObjectSize: uint64(len(tc.payload)), PieceChecksumList: checksums}, nil).AnyTimes()
				} else {
					db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: uint64(len(tc.payload)), PieceChecksumList: checksums}, nil).AnyTimes()
				}
				if tc.wantErr == nil {
					if updating {
						db.EXPECT().UpdateShadowIntegrityChecksum(gomock.Any()).Return(nil)
					} else {
						db.EXPECT().UpdateIntegrityChecksum(gomock.Any()).Return(nil)
					}
					db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil)
				}
				task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: uint64(len(tc.payload)), IsUpdating: updating, Checksums: [][]byte{hash.GenerateIntegrityHash(checksums)}}, StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}, Offset: tc.offset, Completed: true}
				assert.NoError(t, u.validateResumableUploadOffset(task))
				require.ErrorIs(t, u.HandleResumableUploadObjectTask(context.Background(), task, strings.NewReader(tc.resent)), tc.wantErr)
				<-reported
			})
		}
	}
}

// awaitReport returns the next task reported to the manager, failing instead of blocking
// forever if no report arrives.
func awaitReport(t *testing.T, reported <-chan coretask.ResumableUploadObjectTask) coretask.ResumableUploadObjectTask {
	t.Helper()
	select {
	case task := <-reported:
		return task
	case <-time.After(5 * time.Second):
		require.FailNow(t, "no task report reached the manager")
		return nil
	}
}

// requireDropReport checks a report that only has the manager drop the task: no error, which
// would mark the object's upload failed, and not completed, which would start replication.
func requireDropReport(t *testing.T, task coretask.ResumableUploadObjectTask) {
	t.Helper()
	require.NoError(t, task.Error(), "a conflict must not be reported as an upload failure")
	require.False(t, task.GetCompleted(), "a dropped task must not be reported as completed")
}

// waitForStreamRead writes data to the handler's stream and returns once the handler has
// consumed it, failing instead of blocking forever if the handler returns without reading.
func waitForStreamRead(t *testing.T, pw *io.PipeWriter, data []byte, done <-chan error) {
	t.Helper()
	written := make(chan error, 1)
	go func() { _, err := pw.Write(data); written <- err }()
	select {
	case err := <-written:
		require.NoError(t, err)
	case err := <-done:
		require.FailNow(t, "handler returned before reading the stream", "%v", err)
	}
}

// TestResumableUploadRejectsOverlappingRequests holds one request open mid-stream and checks
// that a second request for the same object is refused before the manager is notified or any
// data is read or persisted, and is accepted again once the first request has finished.
func TestResumableUploadRejectsOverlappingRequests(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	// The overlapping request is refused before it enters the queue or anything is read.
	queue.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	queue.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	// Only the first request reports: the refused handler has no registration of its own to retire.
	reported := make(chan coretask.ResumableUploadObjectTask, 2)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
		reported <- task.(coretask.ResumableUploadObjectTask)
		return nil
	}).Times(1)
	op := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(op)
	op.EXPECT().MaxSegmentPieceSize(uint64(16), uint64(8)).Return(int64(8)).Times(1)
	op.EXPECT().SegmentPieceKey(uint64(1), uint32(0), int64(0)).Return("segment0")
	pieces := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(pieces)
	pieces.EXPECT().PutPiece(gomock.Any(), "segment0", []byte("abcdefgh")).Return(nil)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	db.EXPECT().UpdatePieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("abcdefgh")), uint64(8)).Return(nil)

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	first := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}
	overlapping := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}

	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- u.HandleResumableUploadObjectTask(context.Background(), first, pr) }()
	// The write returns once the handler has consumed the segment, so the first request is in flight.
	waitForStreamRead(t, pw, []byte("abcdefgh"), done)

	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), overlapping), ErrResumableInFlight)
	require.ErrorIs(t, u.HandleResumableUploadObjectTask(context.Background(), overlapping, strings.NewReader("")), ErrResumableInFlight)

	require.NoError(t, pw.Close())
	require.NoError(t, <-done)
	require.NoError(t, awaitReport(t, reported).Error())
	require.Empty(t, reported, "a refused handler must not drop the holder's manager entry")
	require.NoError(t, u.PreResumableUploadObject(context.Background(), overlapping))
}

// TestPreResumableUploadReservesObjectBeforeNotifyingManager runs the interleaving where two
// requests at different offsets pass the pre-check before either handler starts: the second
// pre-check must lose without the manager ever learning of its task, and the first request's
// handler must take over the reservation its own pre-check made.
func TestPreResumableUploadReservesObjectBeforeNotifyingManager(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	queue.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	queue.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	var created []uint64
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.ResumableUploadObjectTask) error {
		created = append(created, task.GetResumeOffset())
		return nil
	}).AnyTimes()
	reported := make(chan struct{}, 1)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, coretask.Task) error { reported <- struct{}{}; return nil }).Times(1)
	op := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(op)
	op.EXPECT().MaxSegmentPieceSize(uint64(16), uint64(8)).Return(int64(8)).Times(1)
	op.EXPECT().SegmentPieceKey(uint64(1), uint32(1), int64(0)).Return("segment1")
	pieces := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(pieces)
	pieces.EXPECT().PutPiece(gomock.Any(), "segment1", []byte("ijklmnop")).Return(nil)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	// Segment 0 is already persisted, so offset 8 continues and offset 0 is a replay: both valid.
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 8, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh"))}}, nil).AnyTimes()
	db.EXPECT().UpdatePieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("ijklmnop")), uint64(8)).Return(nil)

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	first := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Offset: 8}
	second := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Offset: 0}

	require.NoError(t, u.PreResumableUploadObject(context.Background(), first))
	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), second), ErrResumableInFlight)
	require.Equal(t, []uint64{8}, created, "the losing pre-check must not notify the manager")

	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- u.HandleResumableUploadObjectTask(context.Background(), first, pr) }()
	waitForStreamRead(t, pw, []byte("ijklmnop"), done)
	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), second), ErrResumableInFlight)
	require.NoError(t, pw.Close())
	require.NoError(t, <-done)
	<-reported

	require.NoError(t, u.PreResumableUploadObject(context.Background(), second))
	require.Equal(t, []uint64{8, 0}, created)
}

// TestResumableUploadReservationExpires lets a pre-check reservation whose handler never
// started go stale, so the object is not locked for good.
func TestResumableUploadReservationExpires(t *testing.T) {
	previous := resumableReserveTTL
	resumableReserveTTL = 200 * time.Millisecond
	t.Cleanup(func() { resumableReserveTTL = previous })
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	reported := make(chan coretask.ResumableUploadObjectTask, 1)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
		reported <- task.(coretask.ResumableUploadObjectTask)
		return nil
	}).Times(1)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}

	require.NoError(t, u.PreResumableUploadObject(context.Background(), task))
	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), task), ErrResumableInFlight)
	time.Sleep(2 * resumableReserveTTL)
	require.NoError(t, u.PreResumableUploadObject(context.Background(), task))
	requireDropReport(t, awaitReport(t, reported)) // the stale registration is retired
}

// TestPreResumableUploadKeepsObjectWhileRegistering: a pre-check whose manager call outlasts
// the reservation TTL keeps the object, so a request at another offset cannot register a
// second task meanwhile, and the handler still adopts the reservation afterwards.
func TestPreResumableUploadKeepsObjectWhileRegistering(t *testing.T) {
	previous := resumableReserveTTL
	resumableReserveTTL = 20 * time.Millisecond
	t.Cleanup(func() { resumableReserveTTL = previous })
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	queue.EXPECT().Push(gomock.Any()).Return(nil).Times(1)
	queue.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(1)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	registering, release := make(chan struct{}), make(chan struct{})
	var created []uint64
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.ResumableUploadObjectTask) error {
		if task.GetResumeOffset() == 8 {
			close(registering)
			<-release // the first registration outlasts the TTL
		}
		created = append(created, task.GetResumeOffset())
		return nil
	}).AnyTimes()
	reported := make(chan error, 1)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error { reported <- task.Error(); return nil }).Times(1)
	op := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(op)
	op.EXPECT().MaxSegmentPieceSize(uint64(16), uint64(8)).Return(int64(8)).Times(1)
	op.EXPECT().SegmentPieceKey(uint64(1), uint32(1), int64(0)).Return("segment1")
	pieces := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(pieces)
	pieces.EXPECT().PutPiece(gomock.Any(), "segment1", []byte("ijklmnop")).Return(nil)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 8, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh"))}}, nil).AnyTimes()
	db.EXPECT().UpdatePieceChecksum(uint64(1), int32(-1), hash.GenerateChecksum([]byte("ijklmnop")), uint64(8)).Return(nil)

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	first := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Offset: 8}
	second := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Offset: 0}

	preDone := make(chan error, 1)
	go func() { preDone <- u.PreResumableUploadObject(context.Background(), first) }()
	<-registering
	time.Sleep(3 * resumableReserveTTL) // the first registration is still in progress, well past the TTL
	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), second), ErrResumableInFlight)
	require.Empty(t, created, "nothing may register while the first registration is in progress")
	close(release)
	require.NoError(t, <-preDone)
	require.Equal(t, []uint64{8}, created)

	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- u.HandleResumableUploadObjectTask(context.Background(), first, pr) }()
	waitForStreamRead(t, pw, []byte("ijklmnop"), done)
	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), second), ErrResumableInFlight)
	require.NoError(t, pw.Close())
	require.NoError(t, <-done)
	require.NoError(t, <-reported)
	require.NoError(t, u.PreResumableUploadObject(context.Background(), second))
	require.Equal(t, []uint64{8, 0}, created)
}

// TestPreResumableUploadRetiresAbandonedRegistration: a request that takes over the stale
// reservation of a registered task whose handler never started retires that task in the
// manager before registering its own, and the late handler is refused without touching it.
func TestPreResumableUploadRetiresAbandonedRegistration(t *testing.T) {
	previous := resumableReserveTTL
	resumableReserveTTL = 20 * time.Millisecond
	t.Cleanup(func() { resumableReserveTTL = previous })
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	var calls []string
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.ResumableUploadObjectTask) error {
		calls = append(calls, fmt.Sprintf("create %d", task.GetResumeOffset()))
		return nil
	}).Times(2)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
		requireDropReport(t, task.(coretask.ResumableUploadObjectTask))
		calls = append(calls, fmt.Sprintf("drop %d", task.(coretask.ResumableUploadObjectTask).GetResumeOffset()))
		return nil
	}).Times(1)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 8, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh"))}}, nil).AnyTimes()

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	first := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Offset: 8, Completed: true}
	second := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Offset: 0}

	require.NoError(t, u.PreResumableUploadObject(context.Background(), first)) // registered, handler never comes in time
	time.Sleep(2 * resumableReserveTTL)
	require.NoError(t, u.PreResumableUploadObject(context.Background(), second)) // takes the stale reservation
	require.Equal(t, []string{"create 8", "drop 8", "create 0"}, calls, "the abandoned task must be retired before the new one registers")
	require.True(t, first.GetCompleted(), "retiring must not change the abandoned request's own task")
	require.ErrorIs(t, u.HandleResumableUploadObjectTask(context.Background(), first, strings.NewReader("")), ErrResumableInFlight)
	require.Len(t, calls, 3, "the late handler must not touch the manager")
}

// fakeResumableManager registers and retires resumable tasks in a real task queue, which
// refuses a key that is already registered just as the manager does.
type fakeResumableManager struct {
	queue       taskqueue.TQueueOnStrategy
	failReports bool // reports do not reach the manager
}

func (m *fakeResumableManager) create(_ context.Context, task coretask.ResumableUploadObjectTask) error {
	return m.queue.Push(task)
}

func (m *fakeResumableManager) report(_ context.Context, task coretask.Task) error {
	if m.failReports {
		return errors.New("manager unavailable")
	}
	m.queue.PopByKey(task.Key())
	return nil
}

// TestPreResumableUploadRetriesAbandonedRegistrationAtSameOffset: a retry at the offset of a
// registered task whose handler never started is accepted by a manager that refuses repeated
// keys, once the abandoned reservation has gone stale.
func TestPreResumableUploadRetriesAbandonedRegistrationAtSameOffset(t *testing.T) {
	previous := resumableReserveTTL
	resumableReserveTTL = 20 * time.Millisecond
	t.Cleanup(func() { resumableReserveTTL = previous })
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	manager := &fakeResumableManager{queue: gfsptqueue.NewGfSpTQueue("manager-resumable", 10)}
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(manager.create).AnyTimes()
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(manager.report).AnyTimes()
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	abandoned := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}
	retry := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}

	require.NoError(t, u.PreResumableUploadObject(context.Background(), abandoned)) // its handler never runs
	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), retry), ErrResumableInFlight)
	time.Sleep(2 * resumableReserveTTL)
	require.NoError(t, u.PreResumableUploadObject(context.Background(), retry))
	require.True(t, manager.queue.Has(retry.Key()), "the retry must be registered with the manager")
	require.Equal(t, 1, manager.queue.Len())
}

// TestPreResumableUploadKeepsAbandonedRegistrationWhenDropFails: when retiring an abandoned
// registration fails, the request stops before registering its own task and the abandoned one
// stays on record, so a later retry at the same offset retires it and goes through.
func TestPreResumableUploadKeepsAbandonedRegistrationWhenDropFails(t *testing.T) {
	previous := resumableReserveTTL
	resumableReserveTTL = 20 * time.Millisecond
	t.Cleanup(func() { resumableReserveTTL = previous })
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	manager := &fakeResumableManager{queue: gfsptqueue.NewGfSpTQueue("manager-resumable", 10)}
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(manager.create).AnyTimes()
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(manager.report).AnyTimes()
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	abandoned := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}
	retry := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params}

	require.NoError(t, u.PreResumableUploadObject(context.Background(), abandoned)) // its handler never runs
	time.Sleep(2 * resumableReserveTTL)
	manager.failReports = true
	require.Error(t, u.PreResumableUploadObject(context.Background(), retry))
	require.True(t, manager.queue.Has(abandoned.Key()), "the abandoned registration is still in the manager")
	manager.failReports = false
	require.NoError(t, u.PreResumableUploadObject(context.Background(), retry))
	require.True(t, manager.queue.Has(retry.Key()))
	require.Equal(t, 1, manager.queue.Len(), "the abandoned registration must have been retired")
}

// TestHandleResumableUploadReleasesObjectWhenQueueIsFull: a handler that cannot enter the
// uploader queue releases the object at once and has the manager drop its registered task,
// so a retry is not locked out by the reservation or refused as a repeated task.
func TestHandleResumableUploadReleasesObjectWhenQueueIsFull(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	queue.EXPECT().Push(gomock.Any()).Return(errors.New("queue exceeded")).Times(1)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	reported := make(chan coretask.ResumableUploadObjectTask, 1)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
		reported <- task.(coretask.ResumableUploadObjectTask)
		return nil
	}).Times(1)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Completed: true}

	require.NoError(t, u.PreResumableUploadObject(context.Background(), task))
	require.Error(t, u.HandleResumableUploadObjectTask(context.Background(), task, strings.NewReader("")))
	requireDropReport(t, awaitReport(t, reported))
	require.NoError(t, u.PreResumableUploadObject(context.Background(), task))
}

// TestPreResumableUploadBoundsManagerRegistration: a manager call that never answers is cut
// short, the object is released, and the task the manager may have registered is dropped,
// with every drop attempt bounded as well.
func TestPreResumableUploadBoundsManagerRegistration(t *testing.T) {
	previous := resumableManagerTimeout
	resumableManagerTimeout = 50 * time.Millisecond
	t.Cleanup(func() { resumableManagerTimeout = previous })
	u := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	u.resumeableUploadQueue = queue
	queue.EXPECT().Has(gomock.Any()).Return(false).AnyTimes()
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(client)
	client.EXPECT().GetUploadObjectState(gomock.Any(), uint64(1)).Return(int32(servicetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED), "", nil).AnyTimes()
	stuck := true
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ coretask.ResumableUploadObjectTask) error {
		if stuck {
			<-ctx.Done() // the manager never answers
			return ctx.Err()
		}
		return nil
	}).Times(2)
	// The drop goes to the same stuck manager: each attempt is cut short too, so it gives up;
	// once the manager answers again, the next request retires the task it could not drop.
	reported := make(chan coretask.ResumableUploadObjectTask, 4)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, task coretask.Task) error {
		reported <- task.(coretask.ResumableUploadObjectTask)
		if stuck {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}).Times(4)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), int32(-1)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: params, Completed: true}

	require.ErrorIs(t, u.PreResumableUploadObject(context.Background(), task), context.DeadlineExceeded)
	require.Len(t, reported, 3)
	stuck = false
	require.NoError(t, u.PreResumableUploadObject(context.Background(), task))
	require.Len(t, reported, 4, "the next request must retire the task the stuck manager could not drop")
	for len(reported) > 0 {
		requireDropReport(t, <-reported)
	}
}

type panicReader struct{}

func (panicReader) Read([]byte) (int, error) { panic("mock panic") }

func TestUploadModular_PanicIsReportedAsFailure(t *testing.T) {
	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)}
	segmentSizes := map[string]func(uint64, uint64) int64{
		"during the setup":   func(uint64, uint64) int64 { panic("mock panic") },
		"while data is read": func(uint64, uint64) int64 { return 1 },
	}
	cases := map[string]func(u *UploadModular){
		"upload": func(u *UploadModular) {
			_ = u.HandleUploadObjectTask(context.Background(), &gfsptask.GfSpUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: &storagetypes.Params{},
			}, panicReader{})
		},
		"resumable upload": func(u *UploadModular) {
			_ = u.HandleResumableUploadObjectTask(context.Background(), &gfsptask.GfSpResumableUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo, StorageParams: &storagetypes.Params{}, Completed: true,
			}, panicReader{})
		},
	}
	for name, handle := range cases {
		for when, segmentSize := range segmentSizes {
			t.Run(name+" "+when, func(t *testing.T) {
				u := setup(t)
				u.uploadQueue = gfsptqueue.NewGfSpTQueue("upload", 1)
				u.resumeableUploadQueue = gfsptqueue.NewGfSpTQueue("resumable", 1)
				ctrl := gomock.NewController(t)
				pieceOp := piecestore.NewMockPieceOp(ctrl)
				pieceOp.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).DoAndReturn(segmentSize)
				u.baseApp.SetPieceOp(pieceOp)
				client := gfspclient.NewMockGfSpClientAPI(ctrl)
				u.baseApp.SetGfSpClient(client)
				reported := make(chan error, 1)
				client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
					reported <- task.Error()
					return nil
				})

				require.PanicsWithValue(t, "mock panic", func() { handle(u) })
				select {
				case err := <-reported:
					require.ErrorIs(t, err, ErrUploadInterrupted)
				case <-time.After(5 * time.Second):
					require.FailNow(t, "no task report reached the manager")
				}
			})
		}
	}
}
