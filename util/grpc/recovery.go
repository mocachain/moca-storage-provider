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

// FailOnPanic sets err to failure when the request panics, and passes the panic on. Call it with defer.
func FailOnPanic(err *error, failure error) {
	if p := recover(); p != nil {
		*err = failure
		panic(p)
	}
}

// RecoverGoroutine logs a panic of a goroutine that a request has started, and calls fail. Call it with defer.
func RecoverGoroutine(ctx context.Context, fail func()) {
	if p := recover(); p != nil {
		_ = logPanic(ctx, p)
		fail()
	}
}

// logPanic logs the panic with its stack and returns the error for the caller, which carries no details.
func logPanic(ctx context.Context, p interface{}) error {
	method, _ := grpc.Method(ctx)
	log.CtxErrorw(ctx, "grpc request panicked", "method", method, "panic", p, "stack", string(debug.Stack()))
	return status.Error(codes.Internal, "internal error")
}
