package gfspapp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/util"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func TestSignerAuthUnaryInterceptor(t *testing.T) {
	const (
		signerMethod = "/base.types.gfspserver.GfSpSignService/GfSpSign"
		allowedURI   = "spiffe://mocachain/sp/manager"
	)
	interceptor := signerAuthUnaryInterceptor(gfspconfig.SignerAuthConfig{AllowedClientURIs: []string{allowedURI}})
	info := &grpc.UnaryServerInfo{FullMethod: signerMethod}
	spExit := &gfspserver.GfSpSignRequest{Request: &gfspserver.GfSpSignRequest_SpExit{}}
	handlerCalled := false
	handler := func(context.Context, interface{}) (interface{}, error) {
		handlerCalled = true
		return "ok", nil
	}

	t.Run("missing client certificate", func(t *testing.T) {
		handlerCalled = false
		_, err := interceptor(context.Background(), nil, info, handler)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
		assert.False(t, handlerCalled)
	})

	t.Run("verified but unauthorized URI SAN", func(t *testing.T) {
		handlerCalled = false
		ctx := verifiedClientContext(t, "spiffe://mocachain/sp/untrusted")
		_, err := interceptor(ctx, nil, info, handler)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, handlerCalled)
	})

	t.Run("allowlisted URI SAN", func(t *testing.T) {
		handlerCalled = false
		ctx := verifiedClientContext(t, allowedURI)
		response, err := interceptor(ctx, spExit, info, handler)
		require.NoError(t, err)
		assert.Equal(t, "ok", response)
		assert.True(t, handlerCalled)
	})

	t.Run("request without a known type", func(t *testing.T) {
		handlerCalled = false
		ctx := verifiedClientContext(t, allowedURI)
		_, err := interceptor(ctx, &gfspserver.GfSpSignRequest{}, info, handler)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, handlerCalled)
	})

	t.Run("other service method", func(t *testing.T) {
		handlerCalled = false
		response, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/other.Service/Call"}, handler)
		require.NoError(t, err)
		assert.Equal(t, "ok", response)
		assert.True(t, handlerCalled)
	})
}

func TestSignerAuthUnaryInterceptorClientModules(t *testing.T) {
	const (
		processURI = "spiffe://mocachain/sp/all-in-one"
		gatewayURI = "spiffe://mocachain/sp/gateway"
		adminURI   = "spiffe://mocachain/sp/admin"
	)
	interceptor := signerAuthUnaryInterceptor(gfspconfig.SignerAuthConfig{
		AllowedClientURIs: []string{processURI, gatewayURI, adminURI},
		ClientModules: map[string][]string{
			gatewayURI: {module.GateModularName},
			adminURI:   {signSenderCommand},
		},
	})
	info := &grpc.UnaryServerInfo{FullMethod: gfSpSignFullMethod}
	spExit := &gfspserver.GfSpSignRequest{Request: &gfspserver.GfSpSignRequest_SpExit{}}
	swapOutApproval := &gfspserver.GfSpSignRequest{Request: &gfspserver.GfSpSignRequest_SignSwapOut{}}
	cases := []struct {
		name    string
		uri     string
		req     *gfspserver.GfSpSignRequest
		allowed bool
	}{
		{name: "gateway sends a gateway request", uri: gatewayURI, req: swapOutApproval, allowed: true},
		{name: "gateway sends a command request", uri: gatewayURI, req: spExit},
		{name: "command sends a command request", uri: adminURI, req: spExit, allowed: true},
		{name: "command sends a gateway request", uri: adminURI, req: swapOutApproval},
		{name: "client without a module list sends any request", uri: processURI, req: spExit, allowed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handlerCalled := false
			handler := func(context.Context, interface{}) (interface{}, error) {
				handlerCalled = true
				return "ok", nil
			}
			refused := signRefusedCount(t)
			_, err := interceptor(verifiedClientContext(t, tc.uri), tc.req, info, handler)
			if tc.allowed {
				require.NoError(t, err)
				assert.True(t, handlerCalled)
				return
			}
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.ErrorContains(t, err, signRequestType(tc.req))
			assert.False(t, handlerCalled)
			assert.Equal(t, refused+1, signRefusedCount(t))
		})
	}
}

func signRefusedCount(t *testing.T) float64 {
	t.Helper()
	metric := &dto.Metric{}
	require.NoError(t, metrics.ReqCounter.WithLabelValues(SignerRefused).Write(metric))
	return metric.GetCounter().GetValue()
}

func TestSignRequestSendersCoverEveryRequestType(t *testing.T) {
	wrappers := (*gfspserver.GfSpSignRequest)(nil).XXX_OneofWrappers()
	for _, wrapper := range wrappers {
		requestType := strings.TrimPrefix(fmt.Sprintf("%T", wrapper), signRequestTypePrefix)
		assert.Contains(t, signRequestSenders, requestType)
	}
	assert.Len(t, signRequestSenders, len(wrappers))
}

func verifiedClientContext(t *testing.T, uri string) context.Context {
	t.Helper()
	parsedURI, err := url.Parse(uri)
	require.NoError(t, err)
	certificate := &x509.Certificate{URIs: []*url.URL{parsedURI}}
	tlsInfo := credentials.TLSInfo{State: tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{certificate},
		VerifiedChains:   [][]*x509.Certificate{{certificate}},
	}}
	return peer.NewContext(context.Background(), &peer.Peer{AuthInfo: tlsInfo})
}

func TestGfSpBaseApp_ReflectionDisabledByDefault(t *testing.T) {
	g := &GfSpBaseApp{}
	g.newRPCServer(insecure.NewCredentials(), false)

	services := g.server.GetServiceInfo()
	_, registered := services[reflectionServiceName]
	assert.False(t, registered, "grpc reflection must not be registered unless explicitly enabled")
	// the gate must only cover reflection, the sp services stay registered
	assert.Contains(t, services, signServiceName)
}

func TestGfSpBaseApp_ReflectionEnabledByConfig(t *testing.T) {
	g := &GfSpBaseApp{}
	g.newRPCServer(insecure.NewCredentials(), true)

	services := g.server.GetServiceInfo()
	_, registered := services[reflectionServiceName]
	assert.True(t, registered)
	assert.Contains(t, services, signServiceName)
}

// signServiceName is one of the sp services, used to assert the reflection gate
// does not skip the service registration.
const signServiceName = "base.types.gfspserver.GfSpSignService"

func TestGfSpBaseApp_StartRPCServerSuccess(t *testing.T) {
	g := &GfSpBaseApp{grpcAddress: "localhost:0"}
	g.server = grpc.NewServer()
	go func() {
		// make sure Serve() is called
		time.Sleep(time.Millisecond * 500)
		err := g.StopRPCServer(context.TODO())
		assert.Nil(t, err)
	}()
	err := g.StartRPCServer(context.TODO())
	assert.Nil(t, err)
}

type addr struct {
	ipAddress string
}

func (addr) Network() string   { return "" }
func (a *addr) String() string { return a.ipAddress }

func TestGetIPFromGRPCContext(t *testing.T) {
	cases := []struct {
		name string
		ctx  context.Context
		addr string
	}{
		{
			"Context without addr",
			context.Background(),
			"",
		},
		{
			"Context with correct IP address",
			peer.NewContext(context.Background(), &peer.Peer{Addr: &addr{ipAddress: "127.0.0.1:9000"}}),
			"127.0.0.1:9000",
		},
		{
			"Context with correct IP address",
			peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0}}),
			"127.0.0.1",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			addr := util.GetRPCRemoteAddress(tt.ctx)
			assert.Equal(t, tt.addr, addr)
		})
	}
}
