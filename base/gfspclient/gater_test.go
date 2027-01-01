package gfspclient

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonhttp "github.com/mocachain/moca-common/go/http"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestGfSpClient_GetSecondarySPMigrationBucketApprovalSignsBoundPeerRequest(t *testing.T) {
	s := setup(t, context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, SecondarySPMigrationBucketApprovalPath, r.URL.Path)
		assert.Equal(t, r.Header.Get(GnfdSecondarySPMigrationBucketMsgHeader), r.Header.Get(GnfdUnsignedApprovalMsgHeader))
		assert.Contains(t, r.Header.Get(commonhttp.HTTPHeaderAuthorization), commonhttp.Gnfd1Ecdsa+",Signature=")
		expiry, err := time.Parse(time.RFC3339, r.Header.Get(commonhttp.HTTPHeaderExpiryTimestamp))
		require.NoError(t, err)
		assert.Greater(t, time.Until(expiry), time.Duration(0))
		assert.LessOrEqual(t, time.Until(expiry), peerApprovalExpiry)
		w.Header().Set(GnfdSecondarySPMigrationBucketApprovalHeader, hex.EncodeToString(mockSignature))
	}))
	defer server.Close()

	signature, err := s.GetSecondarySPMigrationBucketApproval(context.Background(), server.URL, &storagetypes.SecondarySpMigrationBucketSignDoc{})

	require.NoError(t, err)
	assert.Equal(t, mockSignature, signature)
}

func TestGfSpClient_GetSecondarySPMigrationBucketApprovalDoesNotDispatchWhenSignerFails(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer server.Close()

	_, err := mockBufClient().GetSecondarySPMigrationBucketApproval(context.Background(), server.URL, &storagetypes.SecondarySpMigrationBucketSignDoc{})

	require.Error(t, err)
	assert.False(t, called)
}

func TestGfSpClient_ReplicatePieceToSecondary(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name:        "success",
			server:      httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\n\r",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     emptyString,
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to replicate piece, status_code",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := mockBufClient()
			if tt.server != nil {
				defer tt.server.Close()
				err := s.ReplicatePieceToSecondary(context.TODO(), tt.server.URL, &gfsptask.GfSpReceivePieceTask{}, mockSignature)
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
				} else {
					assert.Nil(t, err)
				}
			} else {
				err := s.ReplicatePieceToSecondary(context.TODO(), tt.endpoint, &gfsptask.GfSpReceivePieceTask{}, mockSignature)
				assert.Contains(t, err.Error(), tt.wantedErrStr)
			}
		})
	}
}

func TestGfSpClient_GetPieceFromECChunks(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name:        "success",
			server:      httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\n\r",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     emptyString,
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to get recovery piece, status_code",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := mockBufClient()
			if tt.server != nil {
				defer tt.server.Close()
				result, err := s.GetPieceFromECChunks(context.TODO(), tt.server.URL, &gfsptask.GfSpRecoverPieceTask{})
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
					assert.Nil(t, result)
				} else {
					assert.Nil(t, err)
					assert.NotNil(t, result)
				}
			} else {
				result, err := s.GetPieceFromECChunks(context.TODO(), tt.endpoint, &gfsptask.GfSpRecoverPieceTask{})
				assert.Contains(t, err.Error(), tt.wantedErrStr)
				assert.Nil(t, result)
			}
		})
	}
}

func TestGfSpClient_GetPieceFromECChunksHonorsContextCancellation(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseHandler := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		select {
		case <-r.Context().Done():
		case <-releaseHandler:
		}
	}))
	defer func() {
		close(releaseHandler)
		server.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		body, err := mockBufClient().GetPieceFromECChunks(ctx, server.URL, &gfsptask.GfSpRecoverPieceTask{})
		if body != nil {
			body.Close()
		}
		result <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(time.Second):
		t.Fatal("recovery request did not reach the server")
	}
	cancel()

	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("recovery request did not stop after context cancellation")
	}
}

func TestGfSpClient_DoneReplicatePieceToSecondary(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name:        "success",
			server:      httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\n\r",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     emptyString,
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to done replicate piece, status_code",
		},
		{
			name: "failure 4",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(GnfdIntegrityHashSignatureHeader, mockTxHash)
			})),
			wantedIsErr:  true,
			wantedErrStr: "encoding/hex: invalid byte",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := mockBufClient()
			if tt.server != nil {
				defer tt.server.Close()
				result, err := s.DoneReplicatePieceToSecondary(context.TODO(), tt.server.URL, &gfsptask.GfSpReceivePieceTask{})
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
					assert.Nil(t, result)
				} else {
					assert.Nil(t, err)
					assert.NotNil(t, result)
				}
			} else {
				result, err := s.DoneReplicatePieceToSecondary(context.TODO(), tt.endpoint, &gfsptask.GfSpReceivePieceTask{})
				assert.Contains(t, err.Error(), tt.wantedErrStr)
				assert.Nil(t, result)
			}
		})
	}
}

func TestGfSpClient_MigratePiece(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name: "success",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(mockSignature)
			})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\r\n",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     "",
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to migrate pieces, status_code",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := mockBufClient()
			if tt.server != nil {
				defer tt.server.Close()
				result, err := s.MigratePiece(context.TODO(), &gfsptask.GfSpMigrateGVGTask{}, &gfsptask.GfSpMigratePieceTask{
					ObjectInfo: &storagetypes.ObjectInfo{PayloadSize: uint64(len(mockSignature))}, RedundancyIdx: -1, SrcSpEndpoint: tt.server.URL,
				})
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
					assert.Nil(t, result)
				} else {
					assert.Nil(t, err)
					assert.NotNil(t, result)
				}
			} else {
				result, err := s.MigratePiece(context.TODO(), &gfsptask.GfSpMigrateGVGTask{}, &gfsptask.GfSpMigratePieceTask{SrcSpEndpoint: tt.endpoint})
				assert.Contains(t, err.Error(), tt.wantedErrStr)
				assert.Nil(t, result)
			}
		})
	}
}

func TestGfSpClient_MigratePieceReadsOnePiece(t *testing.T) {
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16, RedundantDataChunkNum: 4}}
	for _, tt := range []struct {
		payloadSize   uint64
		segmentIdx    uint32
		redundancyIdx int32
		pieceSize     int
	}{
		{payloadSize: 40, segmentIdx: 0, redundancyIdx: -1, pieceSize: 16},
		{payloadSize: 40, segmentIdx: 2, redundancyIdx: -1, pieceSize: 8},
		{payloadSize: 40, segmentIdx: 0, redundancyIdx: 0, pieceSize: 4},
		{payloadSize: 40, segmentIdx: 2, redundancyIdx: 5, pieceSize: 2},
		{payloadSize: 5, segmentIdx: 0, redundancyIdx: 1, pieceSize: 2},
	} {
		for _, extra := range []int{0, 1, 1 << 20} {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(make([]byte, tt.pieceSize+extra))
			}))
			data, err := setup(t, context.Background()).MigratePiece(context.Background(), &gfsptask.GfSpMigrateGVGTask{},
				&gfsptask.GfSpMigratePieceTask{
					ObjectInfo: &storagetypes.ObjectInfo{PayloadSize: tt.payloadSize}, StorageParams: params,
					SegmentIdx: tt.segmentIdx, RedundancyIdx: tt.redundancyIdx, SrcSpEndpoint: server.URL,
				})
			server.Close()
			if extra == 0 {
				assert.NoError(t, err)
				assert.Len(t, data, tt.pieceSize)
				continue
			}
			var tooLarge *http.MaxBytesError
			assert.ErrorAs(t, err, &tooLarge, "%+v, %d bytes more", tt, extra)
		}
	}
}

func TestGfSpClient_NotifyDestSPMigrateSwapOut(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name:        "success",
			server:      httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\r\n",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     "",
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to notify migrate swap out, status_code",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := mockBufClient()
			if tt.server != nil {
				defer tt.server.Close()
				err := s.NotifyDestSPMigrateSwapOut(context.TODO(), tt.server.URL, &virtualgrouptypes.MsgSwapOut{})
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
				} else {
					assert.Nil(t, err)
				}
			} else {
				err := s.NotifyDestSPMigrateSwapOut(context.TODO(), tt.endpoint, &virtualgrouptypes.MsgSwapOut{})
				assert.Contains(t, err.Error(), tt.wantedErrStr)
			}
		})
	}
}

func TestGfSpClient_GetSecondarySPMigrationBucketApproval(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name:        "success",
			server:      httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\r\n",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     "",
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to get resp body, status_code",
		},
		{
			name: "failure 4",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(GnfdSecondarySPMigrationBucketApprovalHeader, mockTxHash)
			})),
			wantedIsErr:  true,
			wantedErrStr: "encoding/hex: invalid byte",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := setup(t, context.Background())
			if tt.server != nil {
				defer tt.server.Close()
				result, err := s.GetSecondarySPMigrationBucketApproval(context.TODO(), tt.server.URL, &storagetypes.SecondarySpMigrationBucketSignDoc{})
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
					assert.Nil(t, result)
				} else {
					assert.Nil(t, err)
				}
			} else {
				result, err := s.GetSecondarySPMigrationBucketApproval(context.TODO(), tt.endpoint, &storagetypes.SecondarySpMigrationBucketSignDoc{})
				assert.Contains(t, err.Error(), tt.wantedErrStr)
				assert.Nil(t, result)
			}
		})
	}
}

func TestGfSpClient_GetSwapOutApproval(t *testing.T) {
	cases := []struct {
		name         string
		server       *httptest.Server
		endpoint     string
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name: "success",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(GnfdSignedApprovalMsgHeader, "7b2273746f726167655f70726f7669646572223a226d6f636b547848617368222c22676c6f62616c5f7669727475616c5f67726f75705f66616d696c795f6964223a302c22676c6f62616c5f7669727475616c5f67726f75705f696473223a5b5d2c22737563636573736f725f73705f6964223a302c22737563636573736f725f73705f617070726f76616c223a6e756c6c7d")
			})),
			wantedIsErr: false,
		},
		{
			name:         "failure 1",
			server:       nil,
			endpoint:     "\r\n",
			wantedIsErr:  true,
			wantedErrStr: "net/url: invalid control character in URL",
		},
		{
			name:         "failure 2",
			server:       nil,
			endpoint:     "",
			wantedIsErr:  true,
			wantedErrStr: "unsupported protocol scheme",
		},
		{
			name: "failure 3",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
			})),
			wantedIsErr:  true,
			wantedErrStr: "failed to get resp body, statue_code",
		},
		{
			name: "failure 4",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(GnfdSignedApprovalMsgHeader, mockTxHash)
			})),
			wantedIsErr:  true,
			wantedErrStr: "encoding/hex: invalid byte",
		},
		{
			name: "failure 5",
			server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(GnfdSignedApprovalMsgHeader, "48656c6c6f20476f7068657221")
			})),
			wantedIsErr:  true,
			wantedErrStr: "invalid character 'H'",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := setup(t, context.Background())
			if tt.server != nil {
				defer tt.server.Close()
				result, err := s.GetSwapOutApproval(context.TODO(), tt.server.URL, &virtualgrouptypes.MsgSwapOut{})
				if tt.wantedIsErr {
					assert.Contains(t, err.Error(), tt.wantedErrStr)
					assert.Nil(t, result)
				} else {
					assert.Nil(t, err)
					assert.NotNil(t, result)
				}
			} else {
				result, err := s.GetSwapOutApproval(context.TODO(), tt.endpoint, &virtualgrouptypes.MsgSwapOut{})
				assert.Contains(t, err.Error(), tt.wantedErrStr)
				assert.Nil(t, result)
			}
		})
	}
}

// Only the status for a missing permission is a refusal of the source sp. Every other one is a failure of the request.
func TestGfSpClient_PostMigrateBucketRefused(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusBadRequest, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
			defer server.Close()
			_, err := setup(t, context.Background()).PostMigrateBucket(context.Background(), server.URL, 500, &gfsptask.GfSpBucketMigrationInfo{})
			assert.Error(t, err)
			assert.Equal(t, status == http.StatusUnauthorized, errors.Is(err, ErrNoPermission))
		})
	}
}

// The notices of the start and of the end of a migration name the block in which it started, if it is known.
func TestGfSpClient_MigrationNoticesNameTheStartBlock(t *testing.T) {
	var blocks [][]string
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		blocks = append(blocks, r.Header.Values(GnfdMigrateStartBlockHeader))
	}))
	defer server.Close()
	s := setup(t, context.Background())
	for _, startBlock := range []uint64{500, 0} {
		_, err := s.PreMigrateBucket(context.Background(), server.URL, startBlock, &gfsptask.GfSpBucketMigrationInfo{})
		assert.NoError(t, err)
		_, err = s.PostMigrateBucket(context.Background(), server.URL, startBlock, &gfsptask.GfSpBucketMigrationInfo{})
		assert.NoError(t, err)
	}
	assert.Equal(t, [][]string{{"500"}, {"500"}, nil, nil}, blocks)
}

func TestGfSpClient_PeerRequestsStopWhenContextEnds(t *testing.T) {
	cases := []struct {
		name string
		call func(ctx context.Context, s *GfSpClient, endpoint string) error
	}{
		{"ReplicatePieceToSecondary", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			return s.ReplicatePieceToSecondary(ctx, endpoint, &gfsptask.GfSpReceivePieceTask{}, []byte("piece"))
		}},
		{"GetPieceFromECChunks", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			body, err := s.GetPieceFromECChunks(ctx, endpoint, &gfsptask.GfSpRecoverPieceTask{})
			if body != nil {
				body.Close()
			}
			return err
		}},
		{"DoneReplicatePieceToSecondary", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.DoneReplicatePieceToSecondary(ctx, endpoint, &gfsptask.GfSpReceivePieceTask{})
			return err
		}},
		{"MigratePiece", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.MigratePiece(ctx, &gfsptask.GfSpMigrateGVGTask{}, &gfsptask.GfSpMigratePieceTask{SrcSpEndpoint: endpoint})
			return err
		}},
		{"NotifyDestSPMigrateSwapOut", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			return s.NotifyDestSPMigrateSwapOut(ctx, endpoint, &virtualgrouptypes.MsgSwapOut{})
		}},
		{"QueryLatestBucketQuota", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.QueryLatestBucketQuota(ctx, endpoint, &gfsptask.GfSpBucketMigrationInfo{})
			return err
		}},
		{"PreMigrateBucket", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.PreMigrateBucket(ctx, endpoint, 500, &gfsptask.GfSpBucketMigrationInfo{})
			return err
		}},
		{"PostMigrateBucket", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.PostMigrateBucket(ctx, endpoint, 500, &gfsptask.GfSpBucketMigrationInfo{})
			return err
		}},
		{"QuerySPHasEnoughQuotaForMigrateBucket", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			return s.QuerySPHasEnoughQuotaForMigrateBucket(ctx, endpoint, &gfsptask.GfSpBucketMigrationInfo{})
		}},
		{"GetSecondarySPMigrationBucketApproval", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.GetSecondarySPMigrationBucketApproval(ctx, endpoint, &storagetypes.SecondarySpMigrationBucketSignDoc{})
			return err
		}},
		{"GetSwapOutApproval", func(ctx context.Context, s *GfSpClient, endpoint string) error {
			_, err := s.GetSwapOutApproval(ctx, endpoint, &virtualgrouptypes.MsgSwapOut{})
			return err
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			defer server.Close()
			defer close(release)

			s := setup(t, context.Background())
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- tt.call(ctx, s, server.URL) }()

			select {
			case err := <-result:
				require.ErrorIs(t, err, context.DeadlineExceeded)
			case <-time.After(5 * time.Second):
				t.Fatal("peer request did not stop when its context ended")
			}
		})
	}
}

// TestGfSpClient_PeerRequestEndsWithoutCallerLimit checks that a request on a context with no end
// stops after the peer request timeout when the other SP gives no answer.
func TestGfSpClient_PeerRequestEndsWithoutCallerLimit(t *testing.T) {
	for name, tc := range map[string]struct{ set, want time.Duration }{
		"default":    {want: time.Minute},
		"configured": {set: 90 * time.Second, want: 90 * time.Second},
	} {
		t.Run(name, func(t *testing.T) { checkPeerRequestEnds(t, tc.set, tc.want) })
	}
}

func checkPeerRequestEnds(t *testing.T, set, want time.Duration) {
	synctest.Test(t, func(t *testing.T) {
		local, peer := net.Pipe()
		go io.Copy(io.Discard, peer)
		time.AfterFunc(2*want, func() { peer.Close() })
		s := &GfSpClient{}
		s.SetPeerRequestTimeout(set)
		s.HTTPClient(t.Context()).Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
			return local, nil
		}

		start := time.Now()
		_, err := s.MigratePiece(context.Background(), &gfsptask.GfSpMigrateGVGTask{}, &gfsptask.GfSpMigratePieceTask{SrcSpEndpoint: "http://peer"})

		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, want, time.Since(start))
	})
}
