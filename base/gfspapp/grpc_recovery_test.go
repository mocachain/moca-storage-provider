package gfspapp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
)

// startPanicServer serves g with an interceptor that panics on every unary request and returns a client connection.
// Every message that a stream sends goes to sent as well, if it is not nil.
func startPanicServer(t *testing.T, g *GfSpBaseApp, sent chan interface{}, streams ...grpc.StreamDesc) *grpc.ClientConn {
	t.Helper()
	g.newRPCServer(insecure.NewCredentials(), false, grpc.ChainUnaryInterceptor(
		func(context.Context, interface{}, *grpc.UnaryServerInfo, grpc.UnaryHandler) (interface{}, error) {
			panic("mock panic")
		}), grpc.ChainStreamInterceptor(
		func(srv interface{}, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			return handler(srv, &recordedStream{ServerStream: stream, sent: sent})
		}))
	g.server.RegisterService(&grpc.ServiceDesc{ServiceName: "test", Streams: streams}, nil)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = g.server.Serve(lis) }()
	t.Cleanup(g.server.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

type recordedStream struct {
	grpc.ServerStream
	sent chan interface{}
}

func (s *recordedStream) SendMsg(m interface{}) error {
	if s.sent != nil {
		s.sent <- m
	}
	return s.ServerStream.SendMsg(m)
}

func TestGfSpBaseApp_PanicFailsOnlyItsRequest(t *testing.T) {
	for _, enableMetrics := range []bool{true, false} {
		t.Run(fmt.Sprintf("metrics %t", enableMetrics), func(t *testing.T) {
			g := setup(t)
			if enableMetrics {
				g.metrics = &module.NilModular{}
			}
			desc := grpc.StreamDesc{StreamName: "Panic", ServerStreams: true, Handler: func(interface{}, grpc.ServerStream) error { panic("mock panic") }}
			conn := startPanicServer(t, g, nil, desc)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			failed := countWithLabel(t, metrics.DefaultGRPCServerMetrics, codes.Internal.String())
			for i := 0; i < 2; i++ {
				_, err := gfspserver.NewGfSpApprovalServiceClient(conn).GfSpAskApproval(ctx, &gfspserver.GfSpAskApprovalRequest{})
				assert.Equal(t, status.Error(codes.Internal, "internal error"), err)
				stream, err := conn.NewStream(ctx, &desc, "/test/Panic")
				require.NoError(t, err)
				assert.Equal(t, status.Error(codes.Internal, "internal error"), stream.RecvMsg(&gfspserver.GfSpAskApprovalResponse{}))
			}
			if enableMetrics {
				assert.Equal(t, failed+4, countWithLabel(t, metrics.DefaultGRPCServerMetrics, codes.Internal.String()))
			}
		})
	}
}

func TestGfSpBaseApp_PanickingUploadFailsAndEnds(t *testing.T) {
	payload := []byte("payload")
	normal := func(ctx context.Context, conn *grpc.ClientConn) error {
		stream, err := gfspserver.NewGfSpUploadServiceClient(conn).GfSpUploadObject(ctx)
		require.NoError(t, err)
		require.NoError(t, stream.Send(&gfspserver.GfSpUploadObjectRequest{UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
			Task: &gfsptask.GfSpTask{}, ObjectInfo: mockObjectInfo, StorageParams: mockStorageParams,
		}, Payload: payload}))
		_, err = stream.CloseAndRecv()
		return err
	}
	resumable := func(ctx context.Context, conn *grpc.ClientConn) error {
		stream, err := gfspserver.NewGfSpUploadServiceClient(conn).GfSpResumableUploadObject(ctx)
		require.NoError(t, err)
		require.NoError(t, stream.Send(&gfspserver.GfSpResumableUploadObjectRequest{ResumableUploadObjectTask: &gfsptask.GfSpResumableUploadObjectTask{
			Task: &gfsptask.GfSpTask{}, ObjectInfo: mockObjectInfo, StorageParams: mockStorageParams,
		}, Payload: payload}))
		_, err = stream.CloseAndRecv()
		return err
	}
	cases := []struct {
		name     string
		upload   func(context.Context, *grpc.ClientConn) error
		uploader func(*module.MockUploaderMockRecorder)
		wantCode codes.Code
	}{
		{
			name: "upload", upload: normal, wantCode: codes.Internal,
			uploader: func(m *module.MockUploaderMockRecorder) {
				m.PreUploadObject(gomock.Any(), gomock.Any()).Return(nil)
				m.HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, task.UploadObjectTask, io.Reader) error { panic("mock panic") })
			},
		},
		{
			name: "upload, before it starts", upload: normal, wantCode: codes.Internal,
			uploader: func(m *module.MockUploaderMockRecorder) {
				m.PreUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, task.UploadObjectTask) error { panic("mock panic") })
			},
		},
		{
			name: "resumable upload", upload: resumable, wantCode: codes.Internal,
			uploader: func(m *module.MockUploaderMockRecorder) {
				m.PreResumableUploadObject(gomock.Any(), gomock.Any()).Return(nil)
				m.HandleResumableUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, task.ResumableUploadObjectTask, io.Reader) error { panic("mock panic") })
			},
		},
		{
			name: "resumable upload, before it starts", upload: resumable, wantCode: codes.Internal,
			uploader: func(m *module.MockUploaderMockRecorder) {
				m.PreResumableUploadObject(gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, task.ResumableUploadObjectTask) error { panic("mock panic") })
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			g := setup(t)
			uploader := module.NewMockUploader(gomock.NewController(t))
			uploader.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(&rcmgr.NullScope{}, nil)
			uploader.EXPECT().PostUploadObject(gomock.Any(), gomock.Any()).AnyTimes()
			uploader.EXPECT().PostResumableUploadObject(gomock.Any(), gomock.Any()).AnyTimes()
			tt.uploader(uploader.EXPECT())
			g.uploader = uploader
			sent := make(chan interface{}, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			succeeded := countWithLabel(t, metrics.ReqCounter, UploaderSuccessPutObject)
			assert.Equal(t, tt.wantCode, status.Code(tt.upload(ctx, startPanicServer(t, g, sent))))
			response, ok := (<-sent).(interface{ GetErr() *gfsperrors.GfSpError })
			require.True(t, ok)
			assert.Equal(t, ErrExceptionsStream, response.GetErr())
			assert.Equal(t, succeeded, countWithLabel(t, metrics.ReqCounter, UploaderSuccessPutObject))
			assert.Eventually(t, func() bool {
				stacks := make([]byte, 1<<20)
				stacks = stacks[:runtime.Stack(stacks, true)]
				return !bytes.Contains(stacks, []byte("GfSpBaseApp).GfSpUploadObject.func")) &&
					!bytes.Contains(stacks, []byte("GfSpBaseApp).GfSpResumableUploadObject.func"))
			}, 5*time.Second, 10*time.Millisecond, "the goroutine that receives the upload is still there")
		})
	}
}

// countWithLabel returns the sum of the collector's counters that have a label with this value.
func countWithLabel(t *testing.T, collector prometheus.Collector, value string) float64 {
	t.Helper()
	registry := prometheus.NewRegistry()
	require.NoError(t, registry.Register(collector))
	families, err := registry.Gather()
	require.NoError(t, err)
	count := float64(0)
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetValue() == value {
					count += metric.GetCounter().GetValue()
				}
			}
		}
	}
	return count
}
