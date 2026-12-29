package gfspapp

import (
	"context"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/reflection"

	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	utilgrpc "github.com/mocachain/moca-storage-provider/util/grpc"
)

const (
	// MaxServerCallMsgSize defines the max message size for grpc server
	MaxServerCallMsgSize = 3 * 1024 * 1024 * 1024
	// reflectionServiceName defines the grpc server reflection service name
	reflectionServiceName = "grpc.reflection.v1.ServerReflection"
)

func DefaultGrpcServerOptions() []grpc.ServerOption {
	var options []grpc.ServerOption
	options = append(options, grpc.MaxRecvMsgSize(MaxServerCallMsgSize))
	options = append(options, grpc.MaxSendMsgSize(MaxServerCallMsgSize))
	return options
}

func (g *GfSpBaseApp) newRPCServer(transportCredentials credentials.TransportCredentials, enableReflection bool, options ...grpc.ServerOption) {
	serverOptions := append(DefaultGrpcServerOptions(), grpc.Creds(transportCredentials))
	// interceptors run in this order: the metrics see a recovered panic as a failed request
	if g.EnableMetrics() {
		serverOptions = append(serverOptions, utilgrpc.GetDefaultServerInterceptor()...)
	}
	serverOptions = append(serverOptions, utilgrpc.GetRecoveryServerInterceptor()...)
	serverOptions = append(serverOptions, options...)
	g.server = grpc.NewServer(serverOptions...)
	gfspserver.RegisterGfSpApprovalServiceServer(g.server, g)
	gfspserver.RegisterGfSpAuthenticationServiceServer(g.server, g)
	gfspserver.RegisterGfSpDownloadServiceServer(g.server, g)
	gfspserver.RegisterGfSpManageServiceServer(g.server, g)
	gfspserver.RegisterGfSpP2PServiceServer(g.server, g)
	gfspserver.RegisterGfSpResourceServiceServer(g.server, g)
	gfspserver.RegisterGfSpReceiveServiceServer(g.server, g)
	gfspserver.RegisterGfSpSignServiceServer(g.server, g)
	gfspserver.RegisterGfSpUploadServiceServer(g.server, g)
	gfspserver.RegisterGfSpQueryTaskServiceServer(g.server, g)
	// reflection exposes the full service schema to every caller that reaches
	// the port, so it stays off unless an operator explicitly enables it.
	if enableReflection {
		log.Warnw("grpc server reflection is enabled", "address", g.grpcAddress)
		reflection.Register(g.server)
	}
}

func (g *GfSpBaseApp) StartRPCServer(ctx context.Context) error {
	lis, err := net.Listen("tcp", g.grpcAddress)
	if err != nil {
		log.Errorw("failed to listen tcp address", "address", g.grpcAddress, "error", err)
		return err
	}
	go func() {
		if err = g.server.Serve(lis); err != nil {
			log.Errorw("failed to start gfsp app grpc server", "error", err)
		}
	}()
	return nil
}

var (
	// grpcGracefulStopTimeout bounds how long StopRPCServer waits for in-flight
	// RPCs and open streams before it closes every connection.
	grpcGracefulStopTimeout = 10 * time.Second
	// grpcForceStopTimeout bounds how long StopRPCServer then waits for the
	// method handlers to return. A handler that ignores the cancellation of its
	// context (for example one blocked on a backend call without a deadline)
	// keeps GracefulStop, and can keep Stop, from returning.
	grpcForceStopTimeout = 2 * time.Second
)

// StopRPCServer stops the gRPC server gracefully, and closes every connection if
// in-flight RPCs or open streams (peers and clients keep some open) have not
// finished within grpcGracefulStopTimeout or ctx is done. Handlers still running
// grpcForceStopTimeout after that are left behind.
func (g *GfSpBaseApp) StopRPCServer(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		g.server.GracefulStop()
		close(done)
	}()
	timer := time.NewTimer(grpcGracefulStopTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}
	log.Warnw("grpc server did not stop gracefully in time, closing all connections", "timeout", grpcGracefulStopTimeout)
	go g.server.Stop()
	forceTimer := time.NewTimer(grpcForceStopTimeout)
	defer forceTimer.Stop()
	select {
	case <-done:
	case <-forceTimer.C:
		log.Errorw("grpc handlers still running after closing all connections, leaving them", "timeout", grpcForceStopTimeout)
	}
	return nil
}
