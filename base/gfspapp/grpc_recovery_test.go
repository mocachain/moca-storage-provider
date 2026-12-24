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

	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
)

// startPanicServer serves g with an interceptor that panics on every unary request and returns a client connection.
func startPanicServer(t *testing.T, g *GfSpBaseApp, streams ...grpc.StreamDesc) *grpc.ClientConn {
	t.Helper()
	g.newRPCServer(insecure.NewCredentials(), false, grpc.ChainUnaryInterceptor(
		func(context.Context, interface{}, *grpc.UnaryServerInfo, grpc.UnaryHandler) (interface{}, error) {
			panic("mock panic")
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

func TestGfSpBaseApp_PanicFailsOnlyItsRequest(t *testing.T) {
	for _, enableMetrics := range []bool{true, false} {
		t.Run(fmt.Sprintf("metrics %t", enableMetrics), func(t *testing.T) {
			g := setup(t)
			if enableMetrics {
				g.metrics = &module.NilModular{}
			}
			desc := grpc.StreamDesc{StreamName: "Panic", ServerStreams: true, Handler: func(interface{}, grpc.ServerStream) error { panic("mock panic") }}
			conn := startPanicServer(t, g, desc)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			failed := internalErrorCount(t)
			for i := 0; i < 2; i++ {
				_, err := gfspserver.NewGfSpApprovalServiceClient(conn).GfSpAskApproval(ctx, &gfspserver.GfSpAskApprovalRequest{})
				assert.Equal(t, status.Error(codes.Internal, "internal error"), err)
				stream, err := conn.NewStream(ctx, &desc, "/test/Panic")
				require.NoError(t, err)
				assert.Equal(t, status.Error(codes.Internal, "internal error"), stream.RecvMsg(&gfspserver.GfSpAskApprovalResponse{}))
			}
			if enableMetrics {
				assert.Equal(t, failed+4, internalErrorCount(t))
			}
		})
	}
}

func TestGfSpBaseApp_PanickingUploadFailsAndEnds(t *testing.T) {
	g := setup(t)
	uploader := module.NewMockUploader(gomock.NewController(t))
	uploader.EXPECT().ReserveResource(gomock.Any(), gomock.Any()).Return(&rcmgr.NullScope{}, nil)
	uploader.EXPECT().PreUploadObject(gomock.Any(), gomock.Any()).Return(nil)
	uploader.EXPECT().PostUploadObject(gomock.Any(), gomock.Any())
	uploader.EXPECT().HandleUploadObjectTask(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, task.UploadObjectTask, io.Reader) error { panic("mock panic") })
	g.uploader = uploader
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	stream, err := gfspserver.NewGfSpUploadServiceClient(startPanicServer(t, g)).GfSpUploadObject(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.Send(&gfspserver.GfSpUploadObjectRequest{UploadObjectTask: &gfsptask.GfSpUploadObjectTask{
		Task: &gfsptask.GfSpTask{}, ObjectInfo: mockObjectInfo, StorageParams: mockStorageParams,
	}, Payload: []byte("payload")}))
	_, err = stream.CloseAndRecv()
	assert.Equal(t, status.Error(codes.Internal, "internal error"), err)
	assert.Eventually(t, func() bool {
		stacks := make([]byte, 1<<20)
		return !bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("GfSpBaseApp).GfSpUploadObject.func"))
	}, 5*time.Second, 10*time.Millisecond, "the goroutine that receives the upload is still there")
}

// internalErrorCount returns how many gRPC requests the metrics count as failed with an internal error.
func internalErrorCount(t *testing.T) float64 {
	t.Helper()
	registry := prometheus.NewRegistry()
	require.NoError(t, registry.Register(metrics.DefaultGRPCServerMetrics))
	families, err := registry.Gather()
	require.NoError(t, err)
	count := float64(0)
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if family.GetName() == "grpc_server_handled_total" && label.GetValue() == codes.Internal.String() {
					count += metric.GetCounter().GetValue()
				}
			}
		}
	}
	return count
}
