package gater

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/secp256k1"
	"github.com/gorilla/mux"

	commonhash "github.com/mocachain/moca-common/go/hash"
	commonhttp "github.com/mocachain/moca-common/go/http"
	"github.com/mocachain/moca-storage-provider/pkg/log"
)

// RequestContext generates from http request, it records the common info
// for handler to use.
type RequestContext struct {
	g          *GateModular
	request    *http.Request
	routerName string
	bucketName string
	objectName string
	account    string // account is used to provide authentication to the sp
	vars       map[string]string
	httpCode   int

	// ctx is the runtime context for the request
	ctx context.Context
	// the cancel func of ctx, it should be called at the end of the request
	// to make sure the connection to the back server is released.
	cancel    func()
	err       error
	startTime time.Time
}

var skipAuthRouterNames = []string{
	requestNonceRouterName,
	updateUserPublicKeyRouterName, // this will skip general auth algorithms first and use specific "personal sign" later
	healthCheckRouterName,
	downloadObjectByUniversalEndpointName,
	viewObjectByUniversalEndpointName,
	getObjectMetaRouterName,
	getBucketMetaRouterName,
	listBucketsByIDsRouterName,
	listObjectsByIDsRouterName,
	getBsDBDataInfo,
}

// NewRequestContext returns an instance of RequestContext, and verify the
// request signature, returns the instance regardless of the success or
// failure of the verification.
func NewRequestContext(r *http.Request, g *GateModular) (*RequestContext, error) {
	vars := mux.Vars(r)
	routerName := ""
	if mux.CurrentRoute(r) != nil {
		routerName = mux.CurrentRoute(r).GetName()
	}
	ctx, cancel := context.WithCancel(context.Background())
	reqCtx := &RequestContext{
		g:          g,
		ctx:        ctx,
		cancel:     cancel,
		request:    r,
		routerName: routerName,
		bucketName: vars["bucket"],
		objectName: vars["object"],
		account:    vars["account_id"],
		vars:       vars,
		startTime:  time.Now(),
	}
	if slices.Contains(skipAuthRouterNames, routerName) {
		return reqCtx, nil
	}

	err := reqCtx.CheckIfSigExpiry()
	if err != nil {
		return reqCtx, err
	}

	account, err := reqCtx.VerifySignature()
	if err != nil {
		return reqCtx, err
	}
	reqCtx.account = account
	if err = reqCtx.enforceSingleUse(); err != nil {
		reqCtx.account = "" // the nonce gate refused the request, so it carries no account
		return reqCtx, err
	}
	return reqCtx, nil
}

// isAuthNonceRefusal reports whether err is the nonce gate refusing a request
// whose signature verified.
func isAuthNonceRefusal(err error) bool {
	return errors.Is(err, ErrReusedAuthRequest) || errors.Is(err, ErrMissingAuthNonce) ||
		errors.Is(err, ErrInvalidAuthNonce) || errors.Is(err, ErrAuthNonceStore)
}

// enforceSingleUse honors a signed request carrying a nonce exactly once
// within its expiry; requests without a nonce pass until the gateway is
// configured to require one.
func (r *RequestContext) enforceSingleUse() error {
	nonce := r.request.Header.Get(commonhttp.HTTPHeaderNonce)
	if nonce == "" {
		nonce = r.request.URL.Query().Get(commonhttp.HTTPHeaderNonce)
	}
	expiryStr := r.request.Header.Get(commonhttp.HTTPHeaderExpiryTimestamp)
	if expiryStr == "" {
		expiryStr = r.request.URL.Query().Get(commonhttp.HTTPHeaderExpiryTimestamp)
	}
	return r.claimAuthNonce(nonce, expiryStr)
}

// claimAuthNonce claims nonce for the request account until expiryStr, using
// only values covered by the verified authentication path. The expiry must lie
// within the next MaxExpiryAgeInSec seconds: a claim stored already expired
// would be freed by the hourly cleanup or replaced by a later claim.
func (r *RequestContext) claimAuthNonce(nonce, expiryStr string) error {
	if nonce == "" {
		if r.g.requireAuthNonce {
			return ErrMissingAuthNonce
		}
		return nil
	}
	if len(nonce) != 32 {
		return ErrInvalidAuthNonce
	}
	decoded, err := hex.DecodeString(nonce)
	if err != nil || len(decoded) != 16 {
		return ErrInvalidAuthNonce
	}
	expiry, err := parseExpiryInWindow(expiryStr)
	if err != nil {
		return err
	}
	if r.g == nil || r.g.baseApp == nil || r.g.baseApp.GfSpDB() == nil {
		return ErrAuthNonceStore
	}
	claimed, claimErr := r.g.baseApp.GfSpDB().ClaimAuthNonce(r.account, nonce, expiry)
	if claimErr != nil {
		log.CtxErrorw(r.ctx, "failed to claim auth nonce", "error", claimErr)
		return ErrAuthNonceStore
	}
	if !claimed {
		return ErrReusedAuthRequest
	}
	return nil
}

// parseExpiryInWindow parses expiryStr and checks that it lies within the next
// MaxExpiryAgeInSec seconds.
func parseExpiryInWindow(expiryStr string) (time.Time, error) {
	expiry, err := time.Parse(ExpiryDateFormat, expiryStr)
	if err != nil {
		return time.Time{}, ErrInvalidExpiryDateHeader
	}
	if untilExpiry := time.Until(expiry); untilExpiry <= 0 || untilExpiry > time.Duration(MaxExpiryAgeInSec)*time.Second {
		return time.Time{}, ErrInvalidExpiryDateHeader
	}
	return expiry, nil
}

// verifyPreSignedURL verifies the GNFD1-EDDSA or GNFD2-EDDSA signature a
// pre-signed URL carries in its query and sets the request account on success.
// Otherwise it returns the verification error, or headerErr, the header
// authentication failure, when the query holds no complete authentication of
// its own. A nonce the URL carries is claimed separately by the caller.
func (r *RequestContext) verifyPreSignedURL(headerErr error) error {
	queryParams := r.request.URL.Query()
	gnfdUserParam := queryParams.Get(GnfdUserAddressHeader)
	gnfdOffChainAuthAppDomainParam := queryParams.Get(GnfdOffChainAuthAppDomainHeader)
	gnfdOffChainAuthAppExpiryTimestampParam := queryParams.Get(commonhttp.HTTPHeaderExpiryTimestamp)
	gnfdOffChainAuthPublicKeyParam := queryParams.Get(GnfdOffChainAuthAppRegPublicKeyHeader)
	gnfdAuthorizationParam := queryParams.Get(GnfdAuthorizationHeader)

	// GNFD1-EDDSA
	gnfd1EddsaSignaturePrefix := commonhttp.Gnfd1Eddsa + ","
	// GNFD2-EDDSA
	gnfd2EddsaSignaturePrefix := commonhttp.Gnfd2Eddsa + ","
	if !strings.HasPrefix(gnfdAuthorizationParam, gnfd1EddsaSignaturePrefix) && !strings.HasPrefix(gnfdAuthorizationParam, gnfd2EddsaSignaturePrefix) {
		return ErrUnsupportedSignType
	}
	// all required off-chain auth headers must be passed in as query params
	if gnfdUserParam == "" || gnfdOffChainAuthAppDomainParam == "" || gnfdOffChainAuthAppExpiryTimestampParam == "" {
		return headerErr
	}
	var (
		account sdk.AccAddress
		err     error
	)
	switch {
	case strings.HasPrefix(gnfdAuthorizationParam, gnfd1EddsaSignaturePrefix):
		account, err = r.verifyGNFD1EddsaSignatureFromPreSignedURL(gnfdAuthorizationParam[len(gnfd1EddsaSignaturePrefix):], gnfdUserParam, gnfdOffChainAuthAppDomainParam)
	case gnfdOffChainAuthPublicKeyParam != "":
		account, err = r.verifyGNFD2EddsaSignatureFromPreSignedURL(gnfdAuthorizationParam[len(gnfd2EddsaSignaturePrefix):], gnfdUserParam, gnfdOffChainAuthAppDomainParam, gnfdOffChainAuthPublicKeyParam)
	default:
		return headerErr
	}
	if err != nil {
		return err
	}
	if account == nil {
		return headerErr
	}
	r.account = account.String()
	return nil
}

// Context returns the RequestContext runtime context.
func (r *RequestContext) Context() context.Context {
	return r.ctx
}

// Account returns the account who send the request.
func (r *RequestContext) Account() string {
	return r.account
}

// Cancel releases the runtime context.
func (r *RequestContext) Cancel() {
	r.cancel()
}

// SetHTTPCode sets the http status code for logging and debugging.
func (r *RequestContext) SetHTTPCode(code int) {
	r.httpCode = code
}

// SetError sets the request err to RequestContext for logging and debugging.
func (r *RequestContext) SetError(err error) {
	r.err = err
}

// String shows the detail result of the request for logging and debugging.
func (r *RequestContext) String() string {
	headerToString := func(header http.Header) string {
		sb := strings.Builder{}
		for k := range header {
			if k == GnfdUnsignedApprovalMsgHeader || k == GnfdReplicatePieceApprovalHeader || k == GnfdReceiveMsgHeader ||
				k == GnfdRecoveryMsgHeader || k == GnfdMigratePieceMsgHeader || k == commonhttp.HTTPHeaderAuthorization {
				continue
			}
			if sb.Len() != 0 {
				sb.WriteString(",")
			}
			sb.WriteString(fmt.Sprintf("%v:[%v]", k, header.Get(k)))
		}
		return "{" + sb.String() + "}"
	}
	getRequestIP := func(r *http.Request) string {
		IPAddress := r.Header.Get("X-Real-Ip")
		if IPAddress == "" {
			IPAddress = r.Header.Get("X-Forwarded-For")
		}
		if IPAddress == "" {
			IPAddress = r.RemoteAddr
		}
		if ok := strings.Contains(IPAddress, ":"); ok {
			IPAddress = strings.Split(IPAddress, ":")[0]
		}
		return IPAddress
	}
	return fmt.Sprintf("HttpStatusCode[%d] action[%s] host[%v] method[%v] url[%v] header[%v] remote[%v] cost[%v] error[%v]",
		r.httpCode, r.routerName, r.request.Host, r.request.Method, r.request.URL.String(), headerToString(r.request.Header),
		getRequestIP(r.request), time.Since(r.startTime), r.err)
}

func (r *RequestContext) VerifySignature() (string, error) {
	// check sig
	requestSignature := r.request.Header.Get(GnfdAuthorizationHeader)

	// GNFD1-ECDSA
	gnfd1EcdsaSignaturePrefix := commonhttp.Gnfd1Ecdsa + ","
	if strings.HasPrefix(requestSignature, gnfd1EcdsaSignaturePrefix) {
		accAddress, err := r.verifySignatureForGNFD1Ecdsa(requestSignature[len(gnfd1EcdsaSignaturePrefix):])
		if err != nil {
			return "", err
		}
		return accAddress.String(), nil
	}

	// GNFD1-EDDSA
	gnfd1EddsaSignaturePrefix := commonhttp.Gnfd1Eddsa + ","
	if strings.HasPrefix(requestSignature, gnfd1EddsaSignaturePrefix) {
		accAddress, err := r.verifySignatureForGNFD1Eddsa(requestSignature[len(gnfd1EddsaSignaturePrefix):])
		if err != nil {
			return "", err
		}
		return accAddress.String(), nil
	}

	// GNFD2-EDDSA
	gnfd2EddsaSignaturePrefix := commonhttp.Gnfd2Eddsa + ","
	if strings.HasPrefix(requestSignature, gnfd2EddsaSignaturePrefix) {
		accAddress, err := r.verifySignatureForGNFD2Eddsa(requestSignature[len(gnfd1EddsaSignaturePrefix):])
		if err != nil {
			return "", err
		}
		return accAddress.String(), nil
	}

	return "", ErrUnsupportedSignType
}

func (r *RequestContext) CheckIfSigExpiry() error {
	// check expiry header
	requestExpiredTimestamp := r.request.Header.Get(commonhttp.HTTPHeaderExpiryTimestamp)
	if requestExpiredTimestamp == "" {
		requestExpiredTimestamp = r.request.URL.Query().Get(commonhttp.HTTPHeaderExpiryTimestamp)
	}
	expiryDate, parseErr := time.Parse(ExpiryDateFormat, requestExpiredTimestamp)
	if parseErr != nil {
		return ErrInvalidExpiryDateHeader
	}
	expiryAge := int32(time.Until(expiryDate).Seconds())
	if MaxExpiryAgeInSec < expiryAge || expiryAge < 0 {
		return ErrInvalidExpiryDateHeader
	}
	return nil
}

// verifySignatureForGNFD1Ecdsa used to verify request type GNFD1_ECDSA, return (address, nil) if check succeed
func (r *RequestContext) verifySignatureForGNFD1Ecdsa(requestSignature string) (sdk.AccAddress, error) {
	var (
		signature []byte
		err       error
	)
	sigStr, err := parseSignatureFromRequest(requestSignature)
	if err != nil {
		return nil, err
	}
	if signature, err = hex.DecodeString(sigStr); err != nil {
		return nil, err
	}
	// check request integrity
	realMsgToSign := commonhttp.GetMsgToSignInGNFD1Auth(r.request)

	// check signature consistent
	addr, _, err := commonhash.RecoverAddr(realMsgToSign, signature)
	if err != nil {
		log.CtxError(r.ctx, "failed to recover address")
		return nil, ErrRequestConsistent
	}
	return addr, nil
}

// verifyTaskSignature verify the task signature and return the sender address
func (r *RequestContext) verifyTaskSignature(taskMsgBytes []byte, taskSignature []byte) (sdk.AccAddress, error) {
	if len(taskMsgBytes) != 32 {
		taskMsgBytes = crypto.Keccak256(taskMsgBytes)
	}

	addr, pk, err := commonhash.RecoverAddr(taskMsgBytes, taskSignature)
	if err != nil {
		log.CtxErrorw(r.Context(), "failed to recover address", "error", err)
		return nil, err
	}
	if !secp256k1.VerifySignature(pk.Bytes(), taskMsgBytes, taskSignature[:len(taskSignature)-1]) {
		log.CtxError(r.ctx, "failed to verify task signature")
		return nil, err
	}
	return addr, nil
}

// verifySignatureForGNFD1Eddsa used to verify off-chain-auth signature, return (address, nil) if check succeed
func (r *RequestContext) verifySignatureForGNFD1Eddsa(requestSignature string) (sdk.AccAddress, error) {
	var err error
	offChainSig, err := parseSignatureFromRequest(requestSignature)
	if err != nil {
		return nil, err
	}

	// check request integrity
	realMsgToSign := commonhttp.GetMsgToSignInGNFD1Auth(r.request)
	account := r.request.Header.Get(GnfdUserAddressHeader)
	domain := r.request.Header.Get(GnfdOffChainAuthAppDomainHeader)

	_, err = r.g.baseApp.GfSpClient().VerifyGNFD1EddsaSignature(r.Context(), account, domain, offChainSig, realMsgToSign)
	if err != nil {
		log.Errorw("failed to verify signature for GNFD1-Eddsa", "error", err)
		return nil, err
	} else {
		userAddress, _ := parseAccAddressFromHexUnsafe(r.request.Header.Get(GnfdUserAddressHeader))
		return userAddress, nil
	}
}

// verifyGNFD1EddsaSignatureFromPreSignedURL used to verify off-chain-auth signature, return (address, nil) if check succeed. The auth information will be parsed from URL.
func (r *RequestContext) verifyGNFD1EddsaSignatureFromPreSignedURL(authenticationStr string, account string, domain string) (sdk.AccAddress, error) {
	var err error
	offChainSig, err := parseSignatureFromRequest(authenticationStr)
	if err != nil {
		return nil, err
	}

	// check request integrity
	realMsgToSign := commonhttp.GetMsgToSignInGNFD1AuthForPreSignedURL(r.request)
	_, err = r.g.baseApp.GfSpClient().VerifyGNFD1EddsaSignature(r.Context(), account, domain, offChainSig, realMsgToSign)
	if err != nil {
		log.Errorw("failed to verify off chain signature", "error", err)
		return nil, err
	} else {
		userAddress, _ := parseAccAddressFromHexUnsafe(account)
		return userAddress, nil
	}
}

// verifyGNFD2EddsaSignatureFromPreSignedURL used to verify off-chain-auth-v2 signature, return (address, nil) if check succeed. The auth information will be parsed from URL.
func (r *RequestContext) verifyGNFD2EddsaSignatureFromPreSignedURL(authenticationStr string, account string, domain string, userPublicKey string) (sdk.AccAddress, error) {
	var err error
	offChainSig, err := parseSignatureFromRequest(authenticationStr)
	if err != nil {
		return nil, err
	}

	// check request integrity
	realMsgToSign := commonhttp.GetMsgToSignInGNFD1AuthForPreSignedURL(r.request)
	_, err = r.g.baseApp.GfSpClient().VerifyGNFD2EddsaSignature(r.Context(), account, domain, userPublicKey, offChainSig, realMsgToSign)
	if err != nil {
		log.Errorw("failed to verify off chain signature", "error", err)
		return nil, err
	} else {
		userAddress, _ := parseAccAddressFromHexUnsafe(account)
		return userAddress, nil
	}
}

// verifySignatureForGNFD2Eddsa used to verify off-chain-auth signature, return (address, nil) if check succeed
func (r *RequestContext) verifySignatureForGNFD2Eddsa(requestSignature string) (sdk.AccAddress, error) {
	var err error
	offChainSig, err := parseSignatureFromRequest(requestSignature)
	if err != nil {
		return nil, err
	}

	// check request integrity
	realMsgToSign := commonhttp.GetMsgToSignInGNFD1Auth(r.request) // realMsgToSign is the same between GNFD1Eddsa and GNFD2Eddsa
	account := r.request.Header.Get(GnfdUserAddressHeader)
	domain := r.request.Header.Get(GnfdOffChainAuthAppDomainHeader)
	publicKey := r.request.Header.Get(GnfdOffChainAuthAppRegPublicKeyHeader)

	_, err = r.g.baseApp.GfSpClient().VerifyGNFD2EddsaSignature(r.Context(), account, domain, publicKey, offChainSig, realMsgToSign)
	if err != nil {
		log.Errorw("failed to verify signature for GNFD2-Eddsa", "error", err)
		return nil, err
	} else {
		userAddress, _ := parseAccAddressFromHexUnsafe(r.request.Header.Get(GnfdUserAddressHeader))
		return userAddress, nil
	}
}

func parseAccAddressFromHexUnsafe(address string) (sdk.AccAddress, error) {
	address = strings.TrimPrefix(address, "0x")
	address = strings.TrimPrefix(address, "0X")
	return sdk.AccAddressFromHexUnsafe(address)
}

// parseSignatureFromRequest get sig for both ECDSA and EDDSA auth, it expects the auth string should look like "Signature=xxxxx".
func parseSignatureFromRequest(requestSignature string) (string, error) {
	var signature string
	requestSignature = strings.ReplaceAll(requestSignature, " ", "")
	pair := strings.Split(requestSignature, "=")
	if len(pair) != 2 {
		return "", ErrAuthorizationHeaderFormat
	}
	switch pair[0] {
	case Signature:
		signature = pair[1]
		return signature, nil
	default:
		return "", ErrAuthorizationHeaderFormat
	}
}
