package grpc

import (
	"context"
	"runtime/debug"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/recovery"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mocachain/moca-storage-provider/pkg/log"
)

// GetRecoveryServerInterceptor returns the gRPC server interceptors that turn a panic in a request into an
// error for that request.
func GetRecoveryServerInterceptor() []grpc.ServerOption {
	handler := recovery.WithRecoveryHandlerContext(logPanic)
	return []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(recovery.UnaryServerInterceptor(handler)),
		grpc.ChainStreamInterceptor(recovery.StreamServerInterceptor(handler)),
	}
}

// logPanic logs the panic with its stack and returns the error for the caller, which carries no details.
func logPanic(ctx context.Context, p interface{}) error {
	method, _ := grpc.Method(ctx)
	log.CtxErrorw(ctx, "grpc request panicked", "method", method, "panic", p, "stack", string(debug.Stack()))
	return status.Error(codes.Internal, "internal error")
}
