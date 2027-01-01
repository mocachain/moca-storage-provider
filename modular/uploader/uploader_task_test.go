package uploader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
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

// expectReservation lets the manager reserve the object whenever the uploader asks for it.
func expectReservation(client *gfspclient.MockGfSpClientAPI) {
	client.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
}

func TestUploadModular_PreUploadReservesTheObject(t *testing.T) {
	busy := gfsperrors.Register("manager", http.StatusNotAcceptable, 1, "request repeated")
	for _, tt := range []struct {
		name    string
		results []error
		wantErr error
	}{
		{"free", []error{nil}, nil},
		{"given back in the meantime", []error{busy, nil}, nil},
		{"taken", []error{busy, busy, busy}, busy},
		{"other error", []error{mockErr}, mockErr},
	} {
		for _, resumable := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, resumable=%t", tt.name, resumable), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					u := setup(t)
					client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
					u.baseApp.SetGfSpClient(client)
					calls := 0
					reserve := func(task coretask.Task) error {
						assert.NotEmpty(t, task.GetAddress())
						assert.Zero(t, task.GetUpdateTime())
						assert.EqualValues(t, uploadReserveTime, task.GetTimeout())
						calls++
						return tt.results[calls-1]
					}
					object := &storagetypes.ObjectInfo{ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Id: sdkmath.NewUint(1)}
					var err error
					if resumable {
						client.EXPECT().CreateResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(
							func(_ context.Context, task coretask.ResumableUploadObjectTask) error { return reserve(task) }).AnyTimes()
						err = u.PreResumableUploadObject(t.Context(), &gfsptask.GfSpResumableUploadObjectTask{
							Task: &gfsptask.GfSpTask{UpdateTime: 1}, ObjectInfo: object, StorageParams: &storagetypes.Params{}})
					} else {
						client.EXPECT().CreateUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(
							func(_ context.Context, task coretask.UploadObjectTask) error { return reserve(task) }).AnyTimes()
						err = u.PreUploadObject(t.Context(), &gfsptask.GfSpUploadObjectTask{
							Task: &gfsptask.GfSpTask{UpdateTime: 1}, ObjectInfo: object, StorageParams: &storagetypes.Params{}})
					}
					assert.Equal(t, tt.wantErr, err)
					assert.Len(t, tt.results, calls)
				})
			})
		}
	}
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	m3.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m3.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	expectReservation(m4)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	m3.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m3.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	expectReservation(m4)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task:          &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 1},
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	db.EXPECT().DropPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	m3.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	expectReservation(m4)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

	uploadObjectTask := &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{TaskPriority: 1},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1), PayloadSize: 1,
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
			expectReservation(client)
			db := corespdb.NewMockSPDB(ctrl)
			db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{}, nil).AnyTimes()
			u.baseApp.SetGfSpDB(db)
			db.EXPECT().DropPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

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

			db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(piecestore.PrimarySPRedundancyIndex)).
				Return(&corespdb.IntegrityMeta{ObjectSize: tt.persistedSize}, tt.queryErr).AnyTimes()

			task := &gfsptask.GfSpResumableUploadObjectTask{
				ObjectInfo: &storagetypes.ObjectInfo{
					Id:          sdkmath.NewUint(1),
					PayloadSize: tt.payloadSize,
				},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: tt.segmentSize}},
				Offset:        tt.offset,
			}

			_, _, err := u.validateResumableUploadOffset(task)
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestUploadModular_validateResumableUploadOffsetUsesShadowProgressForUpdate(t *testing.T) {
	u := setup(t)
	ctrl := gomock.NewController(t)
	db := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(piecestore.PrimarySPRedundancyIndex)).
		Return(&corespdb.IntegrityMeta{ObjectSize: 16}, nil)

	task := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:          sdkmath.NewUint(1),
			PayloadSize: 32,
			IsUpdating:  true,
		},
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}},
		Offset:        16,
	}

	_, _, err := u.validateResumableUploadOffset(task)
	assert.NoError(t, err)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	expectReservation(m4)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m3)
	m3.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m4)
	expectReservation(m4)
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
// the object. No SetPendingIntegrity/UpdateUploadProgress expectation is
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
			m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

			m2 := piecestore.NewMockPieceOp(ctrl)
			u.baseApp.SetPieceOp(m2)
			m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

			m3 := corespdb.NewMockSPDB(ctrl)
			u.baseApp.SetGfSpDB(m3)
			// the stored pieces only total 5 bytes, but the object claims a 100-byte payload
			m3.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
				ObjectSize: 5,
			}, nil).Times(2)
			m3.EXPECT().DropPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)

			m4 := gfspclient.NewMockGfSpClientAPI(ctrl)
			u.baseApp.SetGfSpClient(m4)
			expectReservation(m4)
			m4.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			// the object is rejected on the chain after the request has ended
			ctx, endRequest := context.WithCancel(context.Background())
			rejected := make(chan struct{}, 1)
			m4.EXPECT().RejectUnSealObject(gomock.Any(), gomock.Any()).DoAndReturn(
				func(rejectCtx context.Context, _ *storagetypes.MsgRejectSealObject) (string, error) {
					<-ctx.Done()
					return "", rejectCtx.Err()
				}).Times(1)
			m5 := consensus.NewMockConsensus(ctrl)
			u.baseApp.SetConsensus(m5)
			m5.EXPECT().ListenRejectUnSealObject(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(context.Context, uint64, int) (bool, error) {
					rejected <- struct{}{}
					return true, nil
				}).Times(1)

			task := &gfsptask.GfSpResumableUploadObjectTask{
				Task: &gfsptask.GfSpTask{TaskPriority: 1},
				ObjectInfo: &storagetypes.ObjectInfo{
					Id:          sdkmath.NewUint(1),
					PayloadSize: 100,
					Checksums:   [][]byte{hash.GenerateIntegrityHash(nil)},
				},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 100}},
				Completed:     true,
				IsAgentUpload: isAgent,
			}
			err := u.HandleResumableUploadObjectTask(ctx, task, m)
			assert.ErrorIs(t, err, ErrPayloadSize)
			endRequest()
			select {
			case <-rejected:
			case <-time.After(2 * time.Second):
				t.Fatal("the object is not rejected")
			}
		})
	}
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	u.baseApp.SetPieceStore(m4)

	m5 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m5)
	m5.EXPECT().AppendPendingPieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m4)
	m4.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, mockErr).AnyTimes()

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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m4)
	m4.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{[]byte("test")},
	}, nil).AnyTimes()
	m4.EXPECT().DropPendingIntegrity(gomock.Any(), gomock.Any()).Return(mockErr)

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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m4)
	m4.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{[]byte("test")},
	}, nil).AnyTimes()
	m4.EXPECT().SetPendingIntegrityChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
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
	m1.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()

	m2 := piecestore.NewMockPieceOp(ctrl)
	u.baseApp.SetPieceOp(m2)
	m2.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
	m2.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	u.baseApp.SetGfSpClient(m3)
	expectReservation(m3)
	m3.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m4 := piecestore.NewMockPieceStore(ctrl)
	u.baseApp.SetPieceStore(m4)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	m5 := corespdb.NewMockSPDB(ctrl)
	u.baseApp.SetGfSpDB(m5)
	m5.EXPECT().AppendPendingPieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()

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

func TestResumableUploadDiscardsPartialSegmentAndCanResume(t *testing.T) {
	for _, updating := range []bool{false, true} {
		t.Run(fmt.Sprintf("updating=%t", updating), func(t *testing.T) {
			u := setup(t)
			ctrl := gomock.NewController(t)
			queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
			u.resumeableUploadQueue = queue
			queue.EXPECT().Push(gomock.Any()).Return(nil).Times(3)
			queue.EXPECT().PopByKey(gomock.Any()).Return(nil).Times(3)
			queue.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			u.baseApp.SetGfSpClient(client)
			expectReservation(client)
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
			db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(-1)).Return(nil, gorm.ErrRecordNotFound)
			db.EXPECT().AppendPendingPieceChecksum(gomock.Any(), int32(-1), hash.GenerateChecksum([]byte("abcdefgh")), uint64(8)).Return(nil)
			db.EXPECT().AppendPendingPieceChecksum(gomock.Any(), int32(-1), hash.GenerateChecksum([]byte("ijklmnop")), uint64(8)).Return(nil)
			db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 8, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh"))}}, nil)
			db.EXPECT().AppendPendingPieceChecksum(gomock.Any(), int32(-1), hash.GenerateChecksum([]byte("qrs")), uint64(3)).Return(nil)
			db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: 19, PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("abcdefgh")), hash.GenerateChecksum([]byte("ijklmnop")), hash.GenerateChecksum([]byte("qrs"))}}, nil).Times(3)
			db.EXPECT().SetPendingIntegrityChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 19, IsUpdating: updating}, StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}}
			require.ErrorIs(t, u.HandleResumableUploadObjectTask(context.Background(), task, strings.NewReader("abcdefghijk")), ErrClosedStream)
			<-reported
			resumed := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: task.ObjectInfo, StorageParams: task.StorageParams, Offset: 0, Completed: true, IsAgentUpload: true}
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
				queue.EXPECT().PopTask(gomock.Any()).Return(true).AnyTimes()
				client := gfspclient.NewMockGfSpClientAPI(ctrl)
				u.baseApp.SetGfSpClient(client)
				expectReservation(client)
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
				db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(-1)).Return(&corespdb.IntegrityMeta{ObjectSize: uint64(len(tc.payload)), PieceChecksumList: checksums}, nil).AnyTimes()
				if tc.wantErr == nil {
					db.EXPECT().SetPendingIntegrityChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
					db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil)
				}
				task := &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: uint64(len(tc.payload)), IsUpdating: updating, Checksums: [][]byte{hash.GenerateIntegrityHash(checksums)}}, StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}, Offset: tc.offset, Completed: true}
				_, _, err := u.validateResumableUploadOffset(task)
				assert.NoError(t, err)
				require.ErrorIs(t, u.HandleResumableUploadObjectTask(context.Background(), task, strings.NewReader(tc.resent)), tc.wantErr)
				<-reported
			})
		}
	}
}

// TestUploadIsReportedWhenTheQueueIsFull: an upload that finds no place in the uploader queue is reported as failed,
// which gives the object back.
func TestUploadIsReportedWhenTheQueueIsFull(t *testing.T) {
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 16}
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	for name, handle := range map[string]func(u *UploadModular) error{
		"upload": func(u *UploadModular) error {
			return u.HandleUploadObjectTask(context.Background(), &gfsptask.GfSpUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: object, StorageParams: params,
			}, strings.NewReader(""))
		},
		"resumable upload": func(u *UploadModular) error {
			return u.HandleResumableUploadObjectTask(context.Background(), &gfsptask.GfSpResumableUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: object, StorageParams: params, Completed: true,
			}, strings.NewReader(""))
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := setup(t)
			u.uploadQueue = gfsptqueue.NewGfSpTQueue("upload", 0)
			u.resumeableUploadQueue = gfsptqueue.NewGfSpTQueue("resumable", 0)
			u.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
			u.baseApp.SetGfSpClient(client)
			var reported error
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
				reported = task.Error()
				return nil
			})
			require.ErrorIs(t, handle(u), gfsptqueue.ErrTaskQueueExceed)
			require.ErrorIs(t, reported, gfsptqueue.ErrTaskQueueExceed)
		})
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
				expectReservation(client)
				db := corespdb.NewMockSPDB(ctrl)
				u.baseApp.SetGfSpDB(db)
				db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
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

// Objects whose uploads are smaller than their payload size are rejected on chain, a limited number of each owner at a time.
// Beyond it the upload only ends with its error.
func TestUploadModular_LimitsTheRejectsOfAnOwner(t *testing.T) {
	for name, upload := range map[string]func(u *UploadModular, object *storagetypes.ObjectInfo, data string) error{
		"upload": func(u *UploadModular, object *storagetypes.ObjectInfo, data string) error {
			return u.HandleUploadObjectTask(context.Background(), &gfsptask.GfSpUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: object, StorageParams: &storagetypes.Params{}, IsAgentUpload: true,
			}, strings.NewReader(data))
		},
		"resumable upload": func(u *UploadModular, object *storagetypes.ObjectInfo, data string) error {
			return u.HandleResumableUploadObjectTask(context.Background(), &gfsptask.GfSpResumableUploadObjectTask{
				Task: &gfsptask.GfSpTask{}, ObjectInfo: object, IsAgentUpload: true, Completed: true,
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 100}},
			}, strings.NewReader(data))
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := setup(t)
				u.maxRejectsPerAccount = 2
				u.uploadQueue, u.resumeableUploadQueue = gfsptqueue.NewGfSpTQueue("upload", 10), gfsptqueue.NewGfSpTQueue("resumable", 10)
				ctrl := gomock.NewController(t)
				ops, db, store := piecestore.NewMockPieceOp(ctrl), corespdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl)
				u.baseApp.SetPieceOp(ops)
				u.baseApp.SetGfSpDB(db)
				u.baseApp.SetPieceStore(store)
				ops.EXPECT().MaxSegmentPieceSize(gomock.Any(), gomock.Any()).Return(int64(100)).AnyTimes()
				ops.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("piece").AnyTimes()
				store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				store.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				pending := map[string]*corespdb.IntegrityMeta{} // by object name
				db.EXPECT().GetPendingIntegrity(gomock.Any(), gomock.Any()).DoAndReturn(func(object *storagetypes.ObjectInfo, _ int32) (*corespdb.IntegrityMeta, error) {
					if meta := pending[object.GetObjectName()]; meta != nil {
						return meta, nil
					}
					return nil, gorm.ErrRecordNotFound
				}).AnyTimes()
				db.EXPECT().AppendPendingPieceChecksum(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(object *storagetypes.ObjectInfo, _ int32, checksum []byte, size uint64) error {
						pending[object.GetObjectName()] = &corespdb.IntegrityMeta{PieceChecksumList: [][]byte{checksum}, ObjectSize: size}
						return nil
					}).AnyTimes()
				db.EXPECT().DropPendingIntegrity(gomock.Any(), gomock.Any()).DoAndReturn(func(object *storagetypes.ObjectInfo, _ int32) error {
					delete(pending, object.GetObjectName())
					return nil
				}).AnyTimes()
				db.EXPECT().SetPendingIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				db.EXPECT().SetPendingIntegrityChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

				client, chain := gfspclient.NewMockGfSpClientAPI(ctrl), consensus.NewMockConsensus(ctrl)
				u.baseApp.SetGfSpClient(client)
				u.baseApp.SetConsensus(chain)
				expectReservation(client)
				var mux sync.Mutex
				var ended, rejected []string // the objects whose upload has ended, and the ones that are rejected
				client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
					mux.Lock()
					defer mux.Unlock()
					if task.Error() != nil {
						ended = append(ended, task.(coretask.ObjectTask).GetObjectInfo().GetObjectName())
					}
					return nil
				}).AnyTimes()
				sent := make(chan struct{})
				client.EXPECT().RejectUnSealObject(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *storagetypes.MsgRejectSealObject) (string, error) {
					mux.Lock()
					rejected = append(rejected, msg.GetObjectName())
					mux.Unlock()
					<-sent
					return "hash", nil
				}).AnyTimes()
				chain.EXPECT().ListenRejectUnSealObject(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()

				short := func(id uint64, owner, object string) {
					err := upload(u, &storagetypes.ObjectInfo{Id: sdkmath.NewUint(id), Owner: owner, ObjectName: object, PayloadSize: 50}, "short")
					require.ErrorIs(t, err, ErrPayloadSize)
					synctest.Wait()
				}
				short(1, "a", "a1")
				short(2, "a", "a2")
				short(3, "a", "a3")
				short(4, "b", "b1")
				require.Equal(t, []string{"a1", "a2", "b1"}, rejected)
				require.Equal(t, []string{"a3"}, ended)

				close(sent)
				synctest.Wait()
				require.ElementsMatch(t, []string{"a3", "a1", "a2", "b1"}, ended)
				require.Empty(t, u.rejects)
				short(3, "a", "a3")
				require.Equal(t, []string{"a1", "a2", "b1", "a3"}, rejected)
				require.NoError(t, upload(u, &storagetypes.ObjectInfo{Id: sdkmath.NewUint(3), Owner: "a", ObjectName: "a3", PayloadSize: 50}, strings.Repeat("x", 50)))
			})
		})
	}
}
