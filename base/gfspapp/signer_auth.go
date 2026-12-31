package gfspapp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
)

const (
	gfSpSignFullMethod    = "/base.types.gfspserver.GfSpSignService/GfSpSign"
	signRequestTypePrefix = "*gfspserver.GfSpSignRequest_"

	// signSenderCommand stands for the moca-sp operator commands, which send sign requests
	// without being a module.
	signSenderCommand = "command"
)

// signRequestSenders lists, for every sign request type, the modules that send it.
// A request type without an entry is refused.
var signRequestSenders = map[string][]string{
	"CreateBucketInfo":               {coremodule.ApprovalModularName},
	"MigrateBucketInfo":              {coremodule.ApprovalModularName},
	"CreateObjectInfo":               {coremodule.ApprovalModularName},
	"GfspBucketMigrateInfo":          {coremodule.ApprovalModularName, coremodule.ManageModularName},
	"SealObjectInfo":                 {coremodule.ExecuteModularName, coremodule.ManageModularName},
	"SealObjectInfoV2":               {coremodule.ExecuteModularName, coremodule.ManageModularName},
	"GfspReceivePieceTask":           {coremodule.ExecuteModularName},
	"GfspRecoverPieceTask":           {coremodule.ExecuteModularName},
	"GfspMigrateGvgTask":             {coremodule.ExecuteModularName},
	"GfspMigratePieceTask":           {}, // no module sends it
	"RejectObjectInfo":               {coremodule.ManageModularName, coremodule.UploadModularName},
	"SignSecondarySealBls":           {coremodule.ReceiveModularName},
	"PingMsg":                        {coremodule.P2PModularName},
	"PongMsg":                        {coremodule.P2PModularName},
	"GfspReplicatePieceApprovalTask": {coremodule.P2PModularName},
	"SignSecondarySpMigrationBucket": {coremodule.GateModularName},
	"SignSwapOut":                    {coremodule.GateModularName},
	"DelegateCreateObject":           {coremodule.GateModularName},
	"DelegateUpdateObjectContent":    {coremodule.GateModularName},
	"DiscontinueBucketInfo":          {coremodule.ManageModularName},
	"CreateGlobalVirtualGroup":       {coremodule.ManageModularName},
	"Deposit":                        {coremodule.ManageModularName},
	"DeleteGlobalVirtualGroup":       {coremodule.ManageModularName},
	"CompleteMigrateBucket":          {coremodule.ManageModularName},
	"RejectMigrateBucket":            {coremodule.ManageModularName},
	"PeerApprovalRequest":            {coremodule.ManageModularName},
	"SwapOut":                        {coremodule.ManageModularName},
	"CompleteSwapOut":                {coremodule.ManageModularName, signSenderCommand},
	"CompleteSwapIn":                 {coremodule.ManageModularName, signSenderCommand},
	"CompleteSpExit":                 {coremodule.ManageModularName, signSenderCommand},
	"SpExit":                         {signSenderCommand},
	"SpStoragePrice":                 {signSenderCommand},
	"ReserveSwapIn":                  {coremodule.ManageModularName, signSenderCommand},
	"CancelSwapIn":                   {signSenderCommand},
}

// signerAuthUnaryInterceptor lets a GfSpSign call through when the client certificate carries
// a URI SAN from cfg.AllowedClientURIs that may send the request type.
func signerAuthUnaryInterceptor(cfg gfspconfig.SignerAuthConfig) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if info.FullMethod != gfSpSignFullMethod {
			return handler(ctx, req)
		}

		clientURIs, ok := verifiedClientURIs(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "verified client certificate required")
		}
		clientURIs = slices.DeleteFunc(clientURIs, func(uri string) bool {
			return !slices.Contains(cfg.AllowedClientURIs, uri)
		})
		if len(clientURIs) == 0 {
			return nil, status.Error(codes.PermissionDenied, "client certificate identity is not authorized for signer")
		}
		requestType := signRequestType(req)
		for _, uri := range clientURIs {
			if maySend(cfg.ClientModules, uri, requestType) {
				return handler(ctx, req)
			}
		}
		metrics.ReqCounter.WithLabelValues(SignerRefused).Inc()
		log.CtxErrorw(ctx, "refused sign request", "request_type", requestType, "client_uris", clientURIs)
		return nil, status.Errorf(codes.PermissionDenied,
			"client certificate identity is not authorized for %s sign requests", requestType)
	}
}

// maySend reports whether the client with the URI SAN uri may send the sign request type.
// A client listed in clientModules has to run one of the modules that send the type.
func maySend(clientModules map[string][]string, uri, requestType string) bool {
	senders, known := signRequestSenders[requestType]
	if !known {
		return false
	}
	modules, limited := clientModules[uri]
	if !limited {
		return true
	}
	return slices.ContainsFunc(modules, func(module string) bool {
		return slices.Contains(senders, module)
	})
}

// signRequestType returns the name of the request a GfSpSign call carries, such as SpExit.
func signRequestType(req interface{}) string {
	signReq, _ := req.(*gfspserver.GfSpSignRequest)
	return strings.TrimPrefix(fmt.Sprintf("%T", signReq.GetRequest()), signRequestTypePrefix)
}

// signSenders returns every name that signRequestSenders lists as a sender.
func signSenders() []string {
	var names []string
	for _, senders := range signRequestSenders {
		names = append(names, senders...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func verifiedClientURIs(ctx context.Context) ([]string, bool) {
	clientPeer, ok := peer.FromContext(ctx)
	if !ok {
		return nil, false
	}
	tlsInfo, ok := clientPeer.AuthInfo.(credentials.TLSInfo)
	if !ok || len(tlsInfo.State.VerifiedChains) == 0 || len(tlsInfo.State.VerifiedChains[0]) == 0 {
		return nil, false
	}

	leaf := tlsInfo.State.VerifiedChains[0][0]
	clientURIs := make([]string, 0, len(leaf.URIs))
	for _, uri := range leaf.URIs {
		clientURIs = append(clientURIs, uri.String())
	}
	return clientURIs, true
}
