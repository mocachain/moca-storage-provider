package gfspapp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

var uploadTestObject = &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 10}

// uploads are the requests of the real client, one for each kind of upload.
var uploads = map[string]func(ctx context.Context, c *gfspclient.GfSpClient, body io.Reader) error{
	"upload": func(ctx context.Context, c *gfspclient.GfSpClient, body io.Reader) error {
		return c.UploadObject(ctx, &gfsptask.GfSpUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: uploadTestObject}, body)
	},
	"resumable upload": func(ctx context.Context, c *gfspclient.GfSpClient, body io.Reader) error {
		return c.ResumableUploadObject(ctx, &gfsptask.GfSpResumableUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: uploadTestObject}, body)
	},
}

func register(context.Context) error { return nil }

// newUploadServer serves uploads over gRPC. A nil handler means that no upload may reach the uploader.
func newUploadServer(t *testing.T, register func(ctx context.Context) error,
	handler func(ctx context.Context, payload io.Reader) error,
) *gfspclient.GfSpClient {
	ctrl := gomock.NewController(t)
	uploader := coremodule.NewMockUploader(ctrl)
	if handler != nil {
		span := rcmgr.NewMockResourceScopeSpan(ctrl)
		span.EXPECT().Done().AnyTimes()
		uploader.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(span, nil)
		uploader.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ coretask.UploadObjectTask) error { return register(ctx) }).AnyTimes()
		uploader.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ coretask.UploadObjectTask, payload io.Reader) error {
				return handler(ctx, payload)
			}).AnyTimes()
		uploader.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()
		uploader.EXPECT().PreResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ coretask.ResumableUploadObjectTask) error { return register(ctx) }).AnyTimes()
		uploader.EXPECT().HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ coretask.ResumableUploadObjectTask, payload io.Reader) error {
				return handler(ctx, payload)
			}).AnyTimes()
		uploader.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()
	}
	g := setup(t)
	g.uploader = uploader
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	gfspserver.RegisterGfSpUploadServiceServer(server, g)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	addr := lis.Addr().String()
	return gfspclient.NewGfSpClient(addr, addr, addr, addr, addr, addr, addr, addr, addr, insecure.NewCredentials(), false)
}

// zeros reads as zero bytes.
type zeros struct{}

func (zeros) Read(b []byte) (int, error) { return min(len(b), 1024), nil }

func waitFor[T any](t *testing.T, ch <-chan T, failure string) (v T) {
	select {
	case v = <-ch:
	case <-time.After(5 * time.Second):
		require.FailNow(t, failure)
	}
	return v
}

func TestUploadWithoutPayload(t *testing.T) {
	for name, upload := range uploads {
		t.Run(name, func(t *testing.T) {
			client := newUploadServer(t, nil, nil)
			answer := make(chan error, 1)
			go func() { answer <- upload(context.Background(), client, strings.NewReader("")) }()
			require.EqualError(t, waitFor(t, answer, "the upload got no answer"), ErrUploadNoPayload.Error())
		})
	}
}

func TestResumableUploadFinishesWithoutPayload(t *testing.T) {
	client := newUploadServer(t, register, func(_ context.Context, payload io.Reader) error {
		data, err := io.ReadAll(payload)
		require.Empty(t, data)
		return err
	})
	answer := make(chan error, 1)
	go func() {
		answer <- client.ResumableUploadObject(context.Background(), &gfsptask.GfSpResumableUploadObjectTask{
			Task: &gfsptask.GfSpTask{}, ObjectInfo: uploadTestObject, Completed: true, Offset: uploadTestObject.PayloadSize,
		}, strings.NewReader(""))
	}()
	require.NoError(t, waitFor(t, answer, "the upload got no answer"))
}

func TestUploadGetsTheErrorThatEndsIt(t *testing.T) {
	refusal := gfsperrors.Register("uploader", http.StatusBadRequest, 1, "too much")
	for name, upload := range uploads {
		t.Run(name, func(t *testing.T) {
			client := newUploadServer(t, register, func(_ context.Context, payload io.Reader) error {
				_, _ = payload.Read(make([]byte, 1))
				return refusal
			})
			answer := make(chan error, 1)
			go func() { answer <- upload(context.Background(), client, zeros{}) }()
			require.EqualError(t, waitFor(t, answer, "the upload got no answer"), refusal.Error())
		})
	}
}

func TestUploadEndsWithItsClient(t *testing.T) {
	for name, upload := range uploads {
		t.Run(name, func(t *testing.T) {
			received, ended := make(chan string, 1), make(chan struct{})
			client := newUploadServer(t, register, func(ctx context.Context, payload io.Reader) error {
				data, err := io.ReadAll(payload)
				received <- string(data)
				<-ctx.Done()
				close(ended)
				return errors.Join(err, ctx.Err())
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body := io.MultiReader(strings.NewReader("first,"), strings.NewReader("last"))
			go func() { _ = upload(ctx, client, body) }()
			require.Equal(t, "first,last", waitFor(t, received, "the uploader did not get the payload"))
			cancel()
			waitFor(t, ended, "the upload did not end with its client")
		})
	}
}

func TestUploadIsHandledIfItsClientLeavesDuringTheRegistration(t *testing.T) {
	for name, upload := range uploads {
		t.Run(name, func(t *testing.T) {
			ctx, leave := context.WithCancel(context.Background())
			defer leave()
			handled := make(chan struct{})
			client := newUploadServer(t, func(ctx context.Context) error {
				leave()
				select {
				case <-ctx.Done():
				case <-time.After(300 * time.Millisecond):
				}
				return ctx.Err()
			}, func(ctx context.Context, _ io.Reader) error {
				close(handled)
				return ctx.Err()
			})
			go func() { _ = upload(ctx, client, strings.NewReader("payload")) }()
			waitFor(t, handled, "the registered upload was not handled")
		})
	}
}
