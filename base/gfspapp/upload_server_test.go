package gfspapp

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
)

func TestGfSpBaseApp_GfSpUploadObjectSuccess(t *testing.T) {
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpUploadObjectRequest{
		UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
	}, nil)

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Nil(t, err)
}

func TestGfSpBaseApp_GfSpUploadObjectFailure1(t *testing.T) {
	t.Log("Failure case description: failed to close upload object stream")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(mockErr).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpUploadObjectRequest{
		UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil)

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Nil(t, err)
}

func TestGfSpBaseApp_GfSpUploadObjectFailure2(t *testing.T) {
	t.Log("Failure case description: failed to receive object")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(nil, mockErr).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Equal(t, ErrExceptionsStream, err)
}

func TestGfSpBaseApp_GfSpUploadObjectFailure3(t *testing.T) {
	t.Log("Failure case description: upload object task pointer dangling")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(nil, nil)

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Equal(t, ErrUploadObjectDangling, err)
}

func TestGfSpBaseApp_GfSpUploadObjectFailure4(t *testing.T) {
	t.Log("Failure case description: failed to reserve resource")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpUploadObjectRequest{
		UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(nil, mockErr).AnyTimes()
	m2.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Equal(t, ErrUploadExhaustResource, err)
}

func TestGfSpBaseApp_GfSpUploadObjectFailure5(t *testing.T) {
	t.Log("Failure case description: failed to pre upload object")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpUploadObjectRequest{
		UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()
	m2.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Equal(t, mockErr, err)
}

func TestGfSpBaseApp_GfSpUploadObjectFailure6(t *testing.T) {
	t.Log("Failure case description: failed to upload object data")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpUploadObjectRequest{
		UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()
	m2.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpUploadObject(m)
	assert.Equal(t, mockErr, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObjectSuccess(t *testing.T) {
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpResumableUploadObjectRequest{
		ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
	}, nil)

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Nil(t, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObjectFailure1(t *testing.T) {
	t.Log("Failure case description: failed to close resumable upload object stream")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(mockErr).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpResumableUploadObjectRequest{
		ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil)

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Nil(t, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObjectFailure2(t *testing.T) {
	t.Log("Failure case description: failed to receive resumable object")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(nil, mockErr).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Equal(t, ErrExceptionsStream, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObjectFailure3(t *testing.T) {
	t.Log("Failure case description: resumable upload object task pointer dangling")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(nil, nil)

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Equal(t, ErrUploadObjectDangling, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObjectFailure4(t *testing.T) {
	t.Log("Failure case description: failed to reserve resource")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpResumableUploadObjectRequest{
		ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(nil, mockErr).AnyTimes()
	m2.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Equal(t, ErrUploadExhaustResource, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObject5(t *testing.T) {
	t.Log("Failure case description: failed to pre resumable upload object")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpResumableUploadObjectRequest{
		ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()
	m2.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Equal(t, mockErr, err)
}

func TestGfSpBaseApp_GfSpResumableUploadObjectFailure6(t *testing.T) {
	t.Log("Failure case description: failed to resumable upload object data")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := NewMockgRPCResumableUploadStream(ctrl)
	m.EXPECT().Context().Return(context.Background()).AnyTimes()
	m.EXPECT().SendAndClose(gomock.Any()).Return(nil).AnyTimes()
	m.EXPECT().Recv().Return(&gfspserver.GfSpResumableUploadObjectRequest{
		ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
			Task:       &gfsptask.GfSpTask{},
			ObjectInfo: mockObjectInfo,
		},
		Payload: mockSig,
	}, nil).AnyTimes()

	m1 := rcmgr.NewMockResourceScopeSpan(ctrl)
	m1.EXPECT().Done().AnyTimes()

	m2 := coremodule.NewMockUploader(ctrl)
	g.uploader = m2
	m2.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(m1, nil).AnyTimes()
	m2.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(mockErr).AnyTimes()
	m2.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()

	err := g.GfSpResumableUploadObject(m)
	assert.Equal(t, mockErr, err)
}

// A failed upload answers with its own error.
func TestGfSpBaseApp_FailedUploadKeepsItsError(t *testing.T) {
	uploadErr := gfsperrors.Register("test", http.StatusBadRequest, 990001, "mock upload error")
	objectTask := &gfsptask.GfSpTask{}

	t.Run("upload", func(t *testing.T) {
		g, uploader := setupFailedUpload(t)
		uploader.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil)
		uploader.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(uploadErr)
		uploader.EXPECT().PostUploadObject(gomock.Any(), gomock.Any())
		stream := NewMockgRPCUploadStream(gomock.NewController(t))
		stream.EXPECT().Context().Return(context.Background())
		stream.EXPECT().Recv().Return(&gfspserver.GfSpUploadObjectRequest{
			UploadObjectTask: &gfsptask.GfSpUploadObjectTask{Task: objectTask, ObjectInfo: mockObjectInfo},
		}, nil)
		stream.EXPECT().SendAndClose(gomock.Any()).DoAndReturn(func(resp *gfspserver.GfSpUploadObjectResponse) error {
			assert.Equal(t, uploadErr, resp.GetErr())
			return nil
		})
		assert.Equal(t, uploadErr, g.GfSpUploadObject(stream))
	})

	t.Run("resumable upload", func(t *testing.T) {
		g, uploader := setupFailedUpload(t)
		uploader.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil)
		uploader.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(uploadErr)
		uploader.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any())
		stream := NewMockgRPCResumableUploadStream(gomock.NewController(t))
		stream.EXPECT().Context().Return(context.Background())
		stream.EXPECT().Recv().Return(&gfspserver.GfSpResumableUploadObjectRequest{
			ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{Task: objectTask, ObjectInfo: mockObjectInfo},
		}, nil)
		stream.EXPECT().SendAndClose(gomock.Any()).DoAndReturn(func(resp *gfspserver.GfSpResumableUploadObjectResponse) error {
			assert.Equal(t, uploadErr, resp.GetErr())
			return nil
		})
		assert.Equal(t, uploadErr, g.GfSpResumableUploadObject(stream))
	})
}

func setupFailedUpload(t *testing.T) (*GfSpBaseApp, *coremodule.MockUploader) {
	t.Helper()
	g := setup(t)
	uploader := coremodule.NewMockUploader(gomock.NewController(t))
	uploader.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(&rcmgr.NullScope{}, nil)
	g.uploader = uploader
	return g, uploader
}
