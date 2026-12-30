package gater

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	commonhttp "github.com/mocachain/moca-common/go/http"
	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/pkg/log"
)

// Now used for test
var Now = time.Now

const (
	TestSpAddress           string = "0x1c62EF97a13654A759C7E706Adf9EB3bAb0F807A"
	UnsignedContentTemplate string = `%s wants you to sign in with your Moca account:
%s
Register your identity public key %s

URI: %s
Version: 1
Chain ID: 5600
Issued At: %s
Expiration Time: %s
Resources:
- SP %s (name: SP_001) with nonce: %s`

	SampleDAppDomain  = "https://moca.dapp.sample.io"
	SamplePublicKey   = "9f708a5c45db9800d57bbdfae1202f31a7569290670609b0f38cab4ee62a12a8"
	SampleUserAccount = "0xa64FdC3B4866CD2aC664998C7b180813fB9B06E6"
	SampleNonce       = "123456"
	SampleExpiryDate  = "test_expiry_date"

	UnsignedContentTemplateV2 string = `%s wants you to sign in with your Moca Chain account:
%s
Register your identity public key %s

URI: %s
Version: 1
Chain ID: 5600
Issued At: %s
Expiration Time: %s`
)

func TestAuthHandlerVerifySignedContent(t *testing.T) {
	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetOperatorAddress(TestSpAddress)

	unSignedContent := fmt.Sprintf(UnsignedContentTemplate, SampleDAppDomain, SampleUserAccount, SamplePublicKey, SampleDAppDomain, SampleExpiryDate, SampleExpiryDate, TestSpAddress, SampleNonce)

	// Test case 1: all inputs are correct.
	assert.Nil(t, gateway.verifySignedContent(unSignedContent, SampleDAppDomain, SampleNonce, SamplePublicKey, SampleExpiryDate))

	// Test case 2: when signed content does not match template
	assert.Equal(t, ErrSignedMsgNotMatchTemplate, gateway.verifySignedContent("wrong-signed-content", SampleDAppDomain, SampleNonce, SamplePublicKey, SampleExpiryDate))

	// Test case 3: when nonce does not match.
	assert.NotNil(t, gateway.verifySignedContent(unSignedContent, SampleDAppDomain, "invalid_nonce", SamplePublicKey, SampleExpiryDate))

	// Test case 4: when signed content is not for this SP.
	unSignedContentForOtherSP := fmt.Sprintf(UnsignedContentTemplate, SampleDAppDomain, SampleUserAccount, SamplePublicKey, SampleDAppDomain, SampleExpiryDate, SampleExpiryDate, "Other_SP_Address", SampleNonce)
	assert.NotNil(t, gateway.verifySignedContent(unSignedContentForOtherSP, SampleDAppDomain, SampleNonce, SamplePublicKey, SampleExpiryDate))

	// Test case 5: when dapp domain does not match
	assert.NotNil(t, gateway.verifySignedContent(unSignedContent, "invalid_dapp_domain", SampleNonce, SamplePublicKey, SampleExpiryDate))

	// Test case 6: when public key does not match
	assert.NotNil(t, gateway.verifySignedContent(unSignedContent, SampleDAppDomain, SampleNonce, "invalid_public_key", SampleExpiryDate))

	// Test case 7: when expiry date does not match
	assert.NotNil(t, gateway.verifySignedContent(unSignedContent, SampleDAppDomain, SampleNonce, SamplePublicKey, "invalid_expiry_date"))
}

func TestRequestNonceHandler(t *testing.T) {
	type fields struct {
		mockGfSpClient *gfspclient.MockGfSpClientAPI
	}
	type args struct {
		w *httptest.ResponseRecorder
		r *http.Request
	}
	type Body struct {
		fields         fields
		args           args
		wantRespBody   interface{}
		wantRespStatus interface{}
	}
	tm := time.Now().UTC()
	Now = func() time.Time {
		return tm
	}
	tests := []struct {
		name string
		f    func(*testing.T, *gomock.Controller) *Body
	}{
		{
			name: "case 1/requestNonce success",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				// mock data
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), SampleUserAccount, SampleDAppDomain).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				req := httptest.NewRequest(http.MethodGet, "/auth/request_nonce", nil)

				req.Header.Set(GnfdUserAddressHeader, SampleUserAccount)
				req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
				w := httptest.NewRecorder()

				expectedBody := msgToString(currentNonce, nextNonce, currentPublicKey, expiryDate)
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusOK,
				}
			},
		},
		{
			name: "case 2/no nonce returned",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), SampleUserAccount, SampleDAppDomain).Return(int32(0), int32(0), "", int64(0), gorm.ErrInvalidDB).Times(1)
				req := httptest.NewRequest(http.MethodGet, "/auth/request_nonce", nil)
				req.Header.Set(GnfdUserAddressHeader, SampleUserAccount)
				req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
				w := httptest.NewRecorder()
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   nil,
					wantRespStatus: http.StatusInternalServerError,
				}
			},
		},
		{
			name: "case 3/empty domain",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				req := httptest.NewRequest(http.MethodGet, "/auth/request_nonce", nil)
				req.Header.Set(GnfdUserAddressHeader, SampleUserAccount)
				w := httptest.NewRecorder()
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   nil,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case 4/bad account address",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				req := httptest.NewRequest(http.MethodGet, "/auth/request_nonce", nil)
				req.Header.Set(GnfdUserAddressHeader, "bad address")
				req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
				w := httptest.NewRecorder()
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   nil,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
	}
	for _, _tt := range tests {
		t.Run(_tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			tt := _tt.f(t, ctrl)
			gateway := &GateModular{
				env:    gfspapp.EnvLocal,
				domain: testDomain,
			}
			gateway.baseApp = &gfspapp.GfSpBaseApp{}
			gateway.baseApp.SetGfSpClient(tt.fields.mockGfSpClient)
			gateway.requestNonceHandler(tt.args.w, tt.args.r)

			res := tt.args.w.Result()
			defer res.Body.Close()

			data, err := io.ReadAll(res.Body)
			if err != nil {
				t.Errorf("expected error to be nil got %v", err)
			}

			assert.Equal(t, tt.wantRespStatus, res.StatusCode)
			if tt.wantRespStatus == http.StatusOK {
				assert.Equal(t, tt.wantRespBody, string(data))
			}
		})
	}
}

func getSampleRequestWithAuthSig(domain string, nonce string, eddsaPublicKey string, spAddr string, validExpiryDate string) *http.Request {
	// Account information.
	privateKey, _ := crypto.GenerateKey()

	address := crypto.PubkeyToAddress(privateKey.PublicKey)
	log.Infof("address is: " + address.Hex())

	unSignedContent := UnsignedContentTemplate

	unSignedContent = fmt.Sprintf(unSignedContent, domain, address.Hex(), eddsaPublicKey, domain, validExpiryDate, validExpiryDate, spAddr, nonce)

	log.Infof("unSignedContent is: %s", unSignedContent)
	unSignedContentHash := accounts.TextHash([]byte(unSignedContent))

	// Sign data.
	signature, err := crypto.Sign(unSignedContentHash, privateKey)
	if err != nil {
		log.Error(err)
	}
	authString := commonhttp.Gnfd1EthPersonalSign + `,SignedMsg=%s,Signature=%s`
	authString = fmt.Sprintf(authString, unSignedContent, hexutil.Encode(signature))
	log.Infof("authString is: %s", authString)

	// mock request
	req := httptest.NewRequest(http.MethodPost, "/auth/update_key", nil)
	req.Host = "testBucket.gnfd.nodereal.com"

	req.Header.Set(ContentTypeHeader, "application/x-www-form-urlencoded")
	req.Header.Set(GnfdAuthorizationHeader, authString)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, validExpiryDate)
	req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
	req.Header.Set(GnfdUserAddressHeader, address.String())
	return req
}

func getSampleRequestURLWithAuthSigV2(domain string, eddsaPublicKey string, validExpiryDate string) *http.Request {
	return getRegistrationRequestV2(domain, eddsaPublicKey, time.Now().Format(ExpiryDateFormat), validExpiryDate)
}

func getRegistrationRequestV2(domain string, eddsaPublicKey string, issuedAt string, validExpiryDate string) *http.Request {
	// Account information.
	privateKey, _ := crypto.GenerateKey()

	address := crypto.PubkeyToAddress(privateKey.PublicKey)
	log.Infof("address is: " + address.Hex())

	unSignedContent := UnsignedContentTemplateV2

	unSignedContent = fmt.Sprintf(unSignedContent, domain, address.Hex(), eddsaPublicKey, domain, issuedAt, validExpiryDate)

	log.Infof("unSignedContent is: %s", unSignedContent)
	unSignedContentHash := accounts.TextHash([]byte(unSignedContent))

	// Sign data.
	signature, err := crypto.Sign(unSignedContentHash, privateKey)
	if err != nil {
		log.Error(err)
	}
	authString := commonhttp.Gnfd1EthPersonalSign + `,SignedMsg=%s,Signature=%s`
	authString = fmt.Sprintf(authString, unSignedContent, hexutil.Encode(signature))
	log.Infof("authString is: %s", authString)

	// mock request
	req := httptest.NewRequest(http.MethodPost, "/auth/update_key_v2", nil)
	req.Host = "testBucket.gnfd.nodereal.com"

	req.Header.Set(ContentTypeHeader, "application/x-www-form-urlencoded")
	req.Header.Set(GnfdAuthorizationHeader, authString)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, validExpiryDate)
	req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
	req.Header.Set(GnfdUserAddressHeader, address.String())
	return req
}

func TestUpdateUserPublicKeyHandler(t *testing.T) {
	type fields struct {
		mockGfSpClient *gfspclient.MockGfSpClientAPI
	}
	type args struct {
		w *httptest.ResponseRecorder
		r *http.Request
	}
	type Body struct {
		fields         fields
		args           args
		wantRespBody   interface{}
		wantRespStatus interface{}
	}
	tm := time.Now().UTC()
	Now = func() time.Time {
		return tm
	}
	tests := []struct {
		name string
		f    func(*testing.T, *gomock.Controller) *Body
	}{
		{
			name: "case UpdateUserPublicKey success",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				// mock data
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				// validExpiryDate, _ := time.Parse(ExpiryDateFormat, validExpiryDateStr)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(1)

				w := httptest.NewRecorder()
				expectedBody := msgToStringForUpdateKey(true)
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusOK,
				}
			},
		},
		{
			name: "case wrongAuthString",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(0)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)
				req.Header.Set(GnfdAuthorizationHeader, "wrongAuthString")

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case domain is not set",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(0)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case domain is matching with origin header",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(0)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", "https://another.site.com")
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)
				mockedClient.EXPECT().UpdateUserPublicKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case userPublicKey is not set",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(0)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)
				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, "")

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case GetAuthKey failed",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(int32(0), int32(0), "", int64(0), gorm.ErrInvalidDB).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)
				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusInternalServerError,
				}
			},
		},
		{
			name: "case nonce is not a number",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, "a wrong nonce")
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case nonce is not expected for SP",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, "2") // sp expects 1 as nonce but the header is set to 2
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case the format of expiryDate is wrong",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, "a wrong date")
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case the expiryDate is too far since now",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 24 * 8).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)

				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case the unsigned content doesn't match the info set in headers",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 24 * 7).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, "06a3afc1e4bd4a43aa7801db260f6cd0e7429eb6f0c26790eaf0495b36cd3985") // set another key so that unsigned content becomes inconsistent

				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case error occurs when saving key",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				currentNonce := int32(0)
				nextNonce := int32(1)
				currentPublicKey := ""
				expiryDate := time.Now().UnixMilli()
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				mockedClient.EXPECT().GetAuthNonce(gomock.Any(), gomock.Any(), gomock.Any()).Return(currentNonce, nextNonce, currentPublicKey, expiryDate, nil).Times(1)

				domain := SampleDAppDomain
				nonce := "1"
				eddsaPublicKey := SamplePublicKey
				spAddr := TestSpAddress
				validExpiryDateStr := time.Now().Add(time.Hour * 24 * 7).Format(ExpiryDateFormat)
				req := getSampleRequestWithAuthSig(domain, nonce, eddsaPublicKey, spAddr, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegNonceHeader, nonce)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(false, gorm.ErrInvalidDB).Times(1)
				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusInternalServerError,
				}
			},
		},
	}
	for _, _tt := range tests {
		t.Run(_tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			tt := _tt.f(t, ctrl)

			gateway := &GateModular{
				env:    gfspapp.EnvLocal,
				domain: testDomain,
			}
			gateway.baseApp = &gfspapp.GfSpBaseApp{}
			gateway.baseApp.SetGfSpClient(tt.fields.mockGfSpClient)
			gateway.baseApp.SetOperatorAddress(TestSpAddress)

			gateway.updateUserPublicKeyHandler(tt.args.w, tt.args.r)

			res := tt.args.w.Result()
			defer res.Body.Close()

			data, err := io.ReadAll(res.Body)
			if err != nil {
				t.Errorf("expected error to be nil got %v", err)
			}

			assert.Equal(t, tt.wantRespStatus, res.StatusCode)
			if tt.wantRespStatus == http.StatusOK {
				assert.Equal(t, tt.wantRespBody, string(data))
			}
		})
	}
}

// msgToString a util method to convert msg from getAuthNonce API to string
func msgToString(currentNonce int32, nextNonce int32, currentPublicKey string, expiryDate int64) string {
	resp := &RequestNonceResp{
		CurrentNonce:     currentNonce,
		NextNonce:        nextNonce,
		CurrentPublicKey: currentPublicKey,
		ExpiryDate:       expiryDate,
	}
	b, _ := xml.Marshal(resp)
	return string(b)
}

// msgToStringForUpdateKey a util method to convert msg from UpdateUserPublicKey API to string
func msgToStringForUpdateKey(updateUserPublicKeyResult bool) string {
	resp := &UpdateUserPublicKeyResp{
		Result: updateUserPublicKeyResult,
	}
	b, _ := xml.Marshal(resp)
	return string(b)
}

// msgToStringForListUserPublicKeyV2 a util method to convert msg from ListUserPublicKeyV2Resp to string
func msgToStringForListUserPublicKeyV2(keys []string) string {
	resp := &ListUserPublicKeyV2Resp{
		PublicKeys: keys,
	}
	b, _ := xml.Marshal(resp)
	return string(b)
}

// off-chain-auth v2 ut

func TestUpdateUserPublicKeyV2Handler(t *testing.T) {
	type fields struct {
		mockGfSpClient *gfspclient.MockGfSpClientAPI
	}
	type args struct {
		w *httptest.ResponseRecorder
		r *http.Request
	}
	type Body struct {
		fields         fields
		args           args
		wantRespBody   interface{}
		wantRespStatus interface{}
	}
	tm := time.Now().UTC()
	Now = func() time.Time {
		return tm
	}
	tests := []struct {
		name string
		f    func(*testing.T, *gomock.Controller) *Body
	}{
		{
			name: "case UpdateUserPublicKeyV2 success",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				domain := SampleDAppDomain
				// Generate a new private key
				ed25519PublicKey, _, _ := ed25519.GenerateKey(nil)
				eddsaPublicKey := hex.EncodeToString(ed25519PublicKey)

				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestURLWithAuthSigV2(domain, eddsaPublicKey, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(1)

				w := httptest.NewRecorder()
				expectedBody := msgToStringForUpdateKey(true)
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusOK,
				}
			},
		},
		{
			name: "case wrongAuthString",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				domain := SampleDAppDomain
				// Generate a new private key
				ed25519PublicKey, _, _ := ed25519.GenerateKey(nil)
				eddsaPublicKey := hex.EncodeToString(ed25519PublicKey)

				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestURLWithAuthSigV2(domain, eddsaPublicKey, validExpiryDateStr)
				req.Header.Set(GnfdAuthorizationHeader, "wrongAuthString")

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case bad domain",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				domain := SampleDAppDomain
				// Generate a new private key
				ed25519PublicKey, _, _ := ed25519.GenerateKey(nil)
				eddsaPublicKey := hex.EncodeToString(ed25519PublicKey)

				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestURLWithAuthSigV2(domain, eddsaPublicKey, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", "")
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case bad userPublicKey",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				domain := SampleDAppDomain
				// Generate a new private key
				ed25519PublicKey, _, _ := ed25519.GenerateKey(nil)
				eddsaPublicKey := hex.EncodeToString(ed25519PublicKey)

				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestURLWithAuthSigV2(domain, eddsaPublicKey, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey+"badKey")
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case bad ExpiryDate",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				domain := SampleDAppDomain
				// Generate a new private key
				ed25519PublicKey, _, _ := ed25519.GenerateKey(nil)
				eddsaPublicKey := hex.EncodeToString(ed25519PublicKey)

				validExpiryDateStr := time.Now().Add(time.Hour * 60).Format(ExpiryDateFormat)
				req := getSampleRequestURLWithAuthSigV2(domain, eddsaPublicKey, validExpiryDateStr)

				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr+"badExpiryDate")

				mockedClient.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
		{
			name: "case bad ExpiryDate 2",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				domain := SampleDAppDomain
				// Generate a new private key
				ed25519PublicKey, _, _ := ed25519.GenerateKey(nil)
				eddsaPublicKey := hex.EncodeToString(ed25519PublicKey)

				validExpiryDateStr := time.Now().Add(time.Hour * 24 * 8).Format(ExpiryDateFormat)
				req := getSampleRequestURLWithAuthSigV2(domain, eddsaPublicKey, validExpiryDateStr)
				req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
				req.Header.Set("Origin", domain)
				req.Header.Set(GnfdOffChainAuthAppRegPublicKeyHeader, eddsaPublicKey)
				req.Header.Set(GnfdOffChainAuthAppRegExpiryDateHeader, validExpiryDateStr)

				mockedClient.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
	}

	for _, _tt := range tests {
		t.Run(_tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			tt := _tt.f(t, ctrl)

			gateway := &GateModular{
				env:    gfspapp.EnvLocal,
				domain: testDomain,
			}
			gateway.baseApp = &gfspapp.GfSpBaseApp{}
			gateway.baseApp.SetGfSpClient(tt.fields.mockGfSpClient)
			gateway.baseApp.SetOperatorAddress(TestSpAddress)

			gateway.updateUserPublicKeyV2Handler(tt.args.w, tt.args.r)

			res := tt.args.w.Result()
			defer res.Body.Close()

			data, err := io.ReadAll(res.Body)
			if err != nil {
				t.Errorf("expected error to be nil got %v", err)
			}

			assert.Equal(t, tt.wantRespStatus, res.StatusCode)
			if tt.wantRespStatus == http.StatusOK {
				assert.Equal(t, tt.wantRespBody, string(data))
			}
		})
	}
}

func TestUpdateUserPublicKeyV2HandlerIssueTime(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Now()
	tests := []struct {
		name     string
		issuedAt string
		expiry   time.Time
		status   int
	}{
		{"seven days from now", now.Format(ExpiryDateFormat), now.Add(7 * day), http.StatusOK},
		{"seven days, the clock read twice", now.Add(-time.Hour).Format(ExpiryDateFormat), now.Add(7*day - time.Hour + time.Second), http.StatusOK},
		{"seven days, with milliseconds", now.Add(-3 * day).UTC().Format("2006-01-02T15:04:05.000Z07:00"), now.Add(4 * day), http.StatusOK},
		{"a clock that is 23 hours ahead", now.Add(23 * time.Hour).Format(ExpiryDateFormat), now.Add(2 * day), http.StatusOK},
		{"nine days", now.Add(-3 * day).Format(ExpiryDateFormat), now.Add(6 * day), http.StatusBadRequest},
		{"in 25 hours", now.Add(25 * time.Hour).Format(ExpiryDateFormat), now.Add(6 * day), http.StatusBadRequest},
		{"in the year 9999", "9999-12-31T23:59:59Z", now.Add(6 * day), http.StatusBadRequest},
		{"in the year 1", "0001-01-01T00:00:00Z", now.Add(6 * day), http.StatusBadRequest},
		{"another format", now.Format(time.RFC1123), now.Add(6 * day), http.StatusBadRequest},
		{"no time", "now", now.Add(6 * day), http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
			if tt.status == http.StatusOK {
				client.EXPECT().UpdateUserPublicKeyV2(gomock.Any(), gomock.Any(), SampleDAppDomain, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(true, nil)
			}
			gateway := &GateModular{env: gfspapp.EnvLocal, domain: testDomain, baseApp: &gfspapp.GfSpBaseApp{}}
			gateway.baseApp.SetGfSpClient(client)

			key, expiry := strings.Repeat("ab", ExpectedEddsaPubKeyLength/2), tt.expiry.Format(ExpiryDateFormat)
			req := getRegistrationRequestV2(SampleDAppDomain, key, tt.issuedAt, expiry)
			req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
			req.Header.Set("Origin", SampleDAppDomain)
			w := httptest.NewRecorder()
			gateway.updateUserPublicKeyV2Handler(w, req)
			assert.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.status != http.StatusOK {
				assert.Contains(t, w.Body.String(), "50053")
			}
		})
	}
}

func TestListUserPublicKeyV2Handler(t *testing.T) {
	type fields struct {
		mockGfSpClient *gfspclient.MockGfSpClientAPI
	}
	type args struct {
		w *httptest.ResponseRecorder
		r *http.Request
	}
	type Body struct {
		fields         fields
		args           args
		wantRespBody   interface{}
		wantRespStatus interface{}
	}
	tm := time.Now().UTC()
	Now = func() time.Time {
		return tm
	}
	tests := []struct {
		name string
		f    func(*testing.T, *gomock.Controller) *Body
	}{
		{
			name: "case ListUserPublicKeyV2 success",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				req := httptest.NewRequest(http.MethodGet, "/auth/keys_v2", nil)

				// the endpoint only lists the caller's own keys, so the request has
				// to be signed by the account named in the address header
				signAuthKeyListRequest(t, req, SampleDAppDomain)

				mockedClient.EXPECT().ListAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]string{"testKey"}, nil).Times(1)

				w := httptest.NewRecorder()
				expectedBody := msgToStringForListUserPublicKeyV2([]string{"testKey"})
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusOK,
				}
			},
		},
		{
			name: "case bad domain",
			f: func(t *testing.T, c *gomock.Controller) *Body {
				mockedClient := gfspclient.NewMockGfSpClientAPI(c)
				req := httptest.NewRequest(http.MethodGet, "/auth/keys_v2", nil)

				signAuthKeyListRequest(t, req, "")

				mockedClient.EXPECT().ListAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]string{"testKey"}, nil).Times(0)

				w := httptest.NewRecorder()
				expectedBody := ""
				return &Body{
					fields: fields{
						mockGfSpClient: mockedClient,
					},
					args:           args{w: w, r: req},
					wantRespBody:   expectedBody,
					wantRespStatus: http.StatusBadRequest,
				}
			},
		},
	}

	for _, _tt := range tests {
		t.Run(_tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			tt := _tt.f(t, ctrl)

			gateway := &GateModular{
				env:    gfspapp.EnvLocal,
				domain: testDomain,
			}
			gateway.baseApp = &gfspapp.GfSpBaseApp{}
			gateway.baseApp.SetGfSpClient(tt.fields.mockGfSpClient)
			gateway.baseApp.SetOperatorAddress(TestSpAddress)

			gateway.listUserPublicKeyV2Handler(tt.args.w, tt.args.r)

			res := tt.args.w.Result()
			defer res.Body.Close()

			data, err := io.ReadAll(res.Body)
			if err != nil {
				t.Errorf("expected error to be nil got %v", err)
			}

			assert.Equal(t, tt.wantRespStatus, res.StatusCode)
			if tt.wantRespStatus == http.StatusOK {
				assert.Equal(t, tt.wantRespBody, string(data))
			}
		})
	}
}

func TestDeleteUserPublicKeyV2HandlerRejectsCrossAccountRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().DeleteAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	attackerKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	victimKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	victimAddress := crypto.PubkeyToAddress(victimKey.PublicKey).Hex()

	req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(SamplePublicKey))
	req.Header.Set(GnfdUserAddressHeader, victimAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), attackerKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.deleteUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestDeleteUserPublicKeyV2HandlerAllowsSameAccountRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().DeleteAuthKeysV2(gomock.Any(), gomock.Any(), SampleDAppDomain, []string{SamplePublicKey}).
		Return(true, nil).Times(1)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	accountKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	accountAddress := crypto.PubkeyToAddress(accountKey.PublicKey).Hex()

	req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(SamplePublicKey))
	req.Header.Set(GnfdUserAddressHeader, accountAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.deleteUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusOK, recorder.Code)
}

func TestDeleteUserPublicKeyV2HandlerAllowsLowercaseSameAccountRequest(t *testing.T) {
	accountKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	registeredAddress := crypto.PubkeyToAddress(accountKey.PublicKey).Hex()
	accountAddress := strings.ToLower(registeredAddress)

	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().DeleteAuthKeysV2(gomock.Any(), registeredAddress, SampleDAppDomain, []string{SamplePublicKey}).
		Return(true, nil).Times(1)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(SamplePublicKey))
	req.Header.Set(GnfdUserAddressHeader, accountAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.deleteUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusOK, recorder.Code)
}

// The deletion names the account and the keys as a registration stores them.
func TestDeleteUserPublicKeyV2HandlerNamesTheRegisteredKeys(t *testing.T) {
	otherKey := strings.Repeat("ab", ExpectedEddsaPubKeyLength/2)
	tests := []struct {
		name   string
		body   string
		keys   []string
		status int
	}{
		{"blanks around the keys", SamplePublicKey + ", " + otherKey + "\n", []string{SamplePublicKey, otherKey}, http.StatusOK},
		{"empty keys", "," + SamplePublicKey + ",,", []string{SamplePublicKey}, http.StatusOK},
		{"no key", "", nil, http.StatusOK},
		{"with a prefix", SamplePublicKey + ",0x" + otherKey, nil, http.StatusBadRequest},
		{"too short", SamplePublicKey[1:], nil, http.StatusBadRequest},
		{"another character", SamplePublicKey[1:] + "g", nil, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			accountKey, err := crypto.GenerateKey()
			require.NoError(t, err)
			address := crypto.PubkeyToAddress(accountKey.PublicKey).Hex()

			client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
			if tt.status == http.StatusOK {
				client.EXPECT().DeleteAuthKeysV2(gomock.Any(), address, SampleDAppDomain, tt.keys).Return(true, nil)
			}
			gateway := &GateModular{env: gfspapp.EnvLocal, domain: testDomain, baseApp: &gfspapp.GfSpBaseApp{}}
			gateway.baseApp.SetGfSpClient(client)

			req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(tt.body))
			req.Header.Set(GnfdUserAddressHeader, strings.TrimPrefix(address, "0x"))
			req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
			req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))
			signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
			require.NoError(t, err)
			req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

			w := httptest.NewRecorder()
			gateway.deleteUserPublicKeyV2Handler(w, req)
			assert.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.status != http.StatusOK {
				assert.Contains(t, w.Body.String(), "50052")
			}
		})
	}
}

func TestDeleteUserPublicKeyV2HandlerRejectsAnOversizedBody(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().DeleteAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	accountKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	accountAddress := crypto.PubkeyToAddress(accountKey.PublicKey).Hex()

	oversized := strings.Repeat("a", MaxAuthKeyListBodySize+1)
	req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(oversized))
	req.Header.Set(GnfdUserAddressHeader, accountAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.deleteUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code,
		"an authenticated caller must not be able to make the gateway buffer an arbitrary body")
}

func TestDeleteUserPublicKeyV2HandlerAcceptsABodyAtTheLimit(t *testing.T) {
	keys := strings.Split(strings.Repeat(SamplePublicKey+",", 4), ",")
	keys = keys[:len(keys)-1]
	body := strings.Join(keys, ",")
	assert.LessOrEqual(t, len(body), MaxAuthKeyListBodySize)

	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().DeleteAuthKeysV2(gomock.Any(), gomock.Any(), SampleDAppDomain, keys).
		Return(true, nil).Times(1)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	accountKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	accountAddress := crypto.PubkeyToAddress(accountKey.PublicKey).Hex()

	req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(body))
	req.Header.Set(GnfdUserAddressHeader, accountAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.deleteUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusOK, recorder.Code)
}

func TestListUserPublicKeyV2HandlerRejectsUnsignedRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().ListAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	victimKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	victimAddress := crypto.PubkeyToAddress(victimKey.PublicKey).Hex()

	req := httptest.NewRequest(http.MethodGet, ListAuthKeyV2Path, nil)
	req.Header.Set(GnfdUserAddressHeader, victimAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)

	recorder := httptest.NewRecorder()
	gateway.listUserPublicKeyV2Handler(recorder, req)

	assert.NotEqual(t, http.StatusOK, recorder.Code,
		"anyone must not be able to enumerate another account's registered keys")
}

func TestListUserPublicKeyV2HandlerRejectsCrossAccountRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().ListAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	attackerKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	victimKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	victimAddress := crypto.PubkeyToAddress(victimKey.PublicKey).Hex()

	req := httptest.NewRequest(http.MethodGet, ListAuthKeyV2Path, nil)
	req.Header.Set(GnfdUserAddressHeader, victimAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), attackerKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.listUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestListUserPublicKeyV2HandlerAllowsSameAccountRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().ListAuthKeysV2(gomock.Any(), gomock.Any(), SampleDAppDomain).
		Return([]string{SamplePublicKey}, nil).Times(1)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	accountKey, err := crypto.GenerateKey()
	assert.NoError(t, err)
	accountAddress := crypto.PubkeyToAddress(accountKey.PublicKey).Hex()

	req := httptest.NewRequest(http.MethodGet, ListAuthKeyV2Path, nil)
	req.Header.Set(GnfdUserAddressHeader, accountAddress)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
	assert.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))

	recorder := httptest.NewRecorder()
	gateway.listUserPublicKeyV2Handler(recorder, req)

	assert.Equal(t, http.StatusOK, recorder.Code)
}

// signAuthKeyListRequest fills in the address, domain, expiry and GNFD1-ECDSA
// signature of a freshly generated account, so the request authenticates as the
// account whose keys it is asking for.
func signAuthKeyListRequest(t *testing.T, req *http.Request, domain string) {
	t.Helper()
	accountKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	req.Header.Set(GnfdUserAddressHeader, crypto.PubkeyToAddress(accountKey.PublicKey).Hex())
	if domain != "" {
		req.Header.Set(GnfdOffChainAuthAppDomainHeader, domain)
	}
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))
	signature, err := crypto.Sign(commonhttp.GetMsgToSignInGNFD1Auth(req), accountKey)
	require.NoError(t, err)
	req.Header.Set(GnfdAuthorizationHeader, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))
}

// zeroAddressHex is what common.HexToAddress returns for an empty string, which is
// what reqCtx.account holds when NewRequestContext returned an error.
const zeroAddressHex = "0x0000000000000000000000000000000000000000"

// TestListUserPublicKeyV2HandlerRejectsUnsignedZeroAddress pins that the handler
// refuses an unsigned request before the account comparison, not because of it.
//
// The comparison is common.HexToAddress(account) != common.HexToAddress(reqCtx.account).
// On a failed NewRequestContext, reqCtx.account is empty, and common.HexToAddress("")
// is the zero address — the same value a caller gets by putting the zero address in
// the header. The two sides are then equal and the comparison passes. Only the error
// return from NewRequestContext stops the request, so that is what this pins: the
// existing unsigned test uses a random victim address, which the comparison rejects
// on its own and which therefore keeps passing if the error return is removed.
// The expiry header is valid so the refusal comes from signature verification, not
// from the attacker-satisfiable expiry parse that runs before it.
func TestListUserPublicKeyV2HandlerRejectsUnsignedZeroAddress(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().ListAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	req := httptest.NewRequest(http.MethodGet, ListAuthKeyV2Path, nil)
	req.Header.Set(GnfdUserAddressHeader, zeroAddressHex)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	recorder := httptest.NewRecorder()
	gateway.listUserPublicKeyV2Handler(recorder, req)

	assert.NotEqual(t, http.StatusOK, recorder.Code,
		"an unsigned request must be refused even when the address header is the zero address")
}

// TestDeleteUserPublicKeyV2HandlerRejectsUnsignedZeroAddress pins the same invariant
// for the sibling delete handler, which has the identical shape.
func TestDeleteUserPublicKeyV2HandlerRejectsUnsignedZeroAddress(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockedClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	mockedClient.EXPECT().DeleteAuthKeysV2(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	gateway := &GateModular{
		env:    gfspapp.EnvLocal,
		domain: testDomain,
	}
	gateway.baseApp = &gfspapp.GfSpBaseApp{}
	gateway.baseApp.SetGfSpClient(mockedClient)

	req := httptest.NewRequest(http.MethodPost, AuthDeleteKeysV2Path, strings.NewReader(SamplePublicKey))
	req.Header.Set(GnfdUserAddressHeader, zeroAddressHex)
	req.Header.Set(GnfdOffChainAuthAppDomainHeader, SampleDAppDomain)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, time.Now().Add(time.Minute).UTC().Format(ExpiryDateFormat))

	recorder := httptest.NewRecorder()
	gateway.deleteUserPublicKeyV2Handler(recorder, req)

	assert.NotEqual(t, http.StatusOK, recorder.Code,
		"an unsigned request must be refused even when the address header is the zero address")
}
