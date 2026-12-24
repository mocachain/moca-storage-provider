package gater

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/modular/metadata"
	"github.com/mocachain/moca-storage-provider/util"
	"github.com/mocachain/moca/v2/sdk/keys"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
)

func TestHasSufficientMigrationQuotaDoesNotUnderflow(t *testing.T) {
	assert.False(t, hasSufficientMigrationQuota(1, 1, 3, 0, 1))
}

func TestHasSufficientMigrationQuotaSaturatesAddition(t *testing.T) {
	assert.True(t, hasSufficientMigrationQuota(math.MaxUint64, 1, 0, 0, math.MaxUint64-1))
}

func makeBucketMigrationInfoHeader(t *testing.T, bucketID uint64, finished bool) string {
	t.Helper()
	info := &gfsptask.GfSpBucketMigrationInfo{BucketId: bucketID, Finished: finished, ExpireTime: time.Now().Unix() + 5*60}
	km, err := keys.NewPrivateKeyManager(util.RandHexKey())
	require.NoError(t, err)
	signature, err := km.Sign(info.GetSignBytes())
	require.NoError(t, err)
	info.SetSignature(signature)
	msg, err := json.Marshal(info)
	require.NoError(t, err)
	return hex.EncodeToString(msg)
}

// TestGateModular_migrateBucketQuotaHandlers checks which answers of the metadata
// destination check let the pre and post migrate handlers change a bucket's read quota.
func TestGateModular_migrateBucketQuotaHandlers(t *testing.T) {
	const (
		bucketID = uint64(7)
		callerID = uint32(3)
	)
	ended := gfspclient.ErrRPCUnknownWithDetail("failed to verify, error: ", status.Error(codes.Unknown, metadata.ErrMigrationEnded.Error()))
	metadataDown := errors.New("metadata unavailable")
	allow, deny := permissiontypes.EFFECT_ALLOW, permissiontypes.EFFECT_DENY
	cases := []struct {
		name      string
		post      bool
		effect    *permissiontypes.Effect
		verifyErr error
		wantQuota bool   // the quota deduct or refund runs
		wantErr   string // empty means success
	}{
		{name: "pre: active migration to the caller deducts", effect: &allow, wantQuota: true},
		{name: "pre: migration to another SP is refused", effect: &deny, wantErr: "no permission"},
		{name: "pre: ended migration is refused", verifyErr: ended, wantErr: "no permission"},
		{name: "pre: metadata error is refused", verifyErr: metadataDown, wantErr: "metadata unavailable"},
		{name: "post: active migration to the caller settles", post: true, effect: &allow, wantQuota: true},
		{name: "post: migration to another SP is refused", post: true, effect: &deny, wantErr: "no permission"},
		{name: "post: ended migration to the caller settles", post: true, verifyErr: ended, wantQuota: true},
		{name: "post: metadata error is refused", post: true, verifyErr: metadataDown, wantErr: "metadata unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := setup(t)
			ctrl := gomock.NewController(t)
			consensusMock := consensus.NewMockConsensus(ctrl)
			consensusMock.EXPECT().QuerySP(gomock.Any(), gomock.Any()).
				Return(&sptypes.StorageProvider{Id: callerID}, nil).Times(1)
			g.spCachePool = NewSPCachePool(consensusMock)

			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().VerifyMigrateGVGPermission(gomock.Any(), bucketID, uint32(0), callerID, false).
				Return(tc.effect, tc.verifyErr).Times(1)
			quotaCalls := 0
			quota := &gfsptask.GfSpBucketQuotaInfo{BucketId: bucketID}
			client.EXPECT().NotifyPreMigrateBucketAndDeductQuota(gomock.Any(), bucketID).
				DoAndReturn(func(_ any, _ uint64) (*gfsptask.GfSpBucketQuotaInfo, error) {
					quotaCalls++
					return quota, nil
				}).AnyTimes()
			client.EXPECT().NotifyPostMigrateBucketAndRecoupQuota(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, info *gfsptask.GfSpBucketMigrationInfo) (*gfsptask.GfSpBucketQuotaInfo, error) {
					quotaCalls++
					assert.Equal(t, bucketID, info.GetBucketId())
					return quota, nil
				}).AnyTimes()
			g.baseApp.SetGfSpClient(client)

			path, handler := PreMigrateBucketPath, g.preMigrateBucketHandler
			if tc.post {
				path, handler = PostMigrateBucketPath, g.postMigrateBucketHandler
			}
			req := httptest.NewRequest(http.MethodGet, scheme+testDomain+path, nil)
			req.Header.Set(GnfdMigrateBucketMsgHeader, makeBucketMigrationInfoHeader(t, bucketID, false))
			w := httptest.NewRecorder()
			handler(w, req)

			if tc.wantQuota {
				assert.Equal(t, 1, quotaCalls)
			} else {
				assert.Equal(t, 0, quotaCalls)
			}
			if tc.wantErr == "" {
				assert.Equal(t, http.StatusOK, w.Code)
				assert.NotEmpty(t, w.Header().Get(GnfdQuotaInfoHeader))
				return
			}
			assert.NotEqual(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), tc.wantErr)
		})
	}
}
