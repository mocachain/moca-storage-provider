package gater

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/core/consensus"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func TestSPCachePool_QuerySP(t *testing.T) {
	ctrl := gomock.NewController(t)
	chainMock := consensus.NewMockConsensus(ctrl)
	chainMock.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{OperatorAddress: "abc"}, nil).Times(1)
	pool := NewSPCachePool(chainMock)
	_, err := pool.QuerySPByAddress("abc") // query chain.
	assert.Nil(t, err)
	_, err = pool.QuerySPByAddress("abc") // cached.
	assert.Nil(t, err)
}

func Test_checkSPAndBucketStatus(t *testing.T) {
	cases := []struct {
		name        string
		fn          func() *GateModular
		bucketName  string
		creatorAddr string
		wantedIsErr bool
		wantedErr   error
	}{
		{
			name: "success",
			fn: func() *GateModular {
				g := setup(t)
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				g.baseApp.SetConsensus(m)
				m.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
					Status: sptypes.STATUS_IN_SERVICE,
				}, nil).Times(1)
				m.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&storagetypes.BucketInfo{
					BucketStatus: storagetypes.BUCKET_STATUS_CREATED,
				}, nil).Times(1)
				return g
			},
			bucketName:  mockBucketName,
			creatorAddr: "",
			wantedIsErr: false,
			wantedErr:   nil,
		},
		{
			name: "failed to query sp by operator address",
			fn: func() *GateModular {
				g := setup(t)
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				g.baseApp.SetConsensus(m)
				m.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				return g
			},
			bucketName:  mockBucketName,
			creatorAddr: "",
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "sp is not in service status",
			fn: func() *GateModular {
				g := setup(t)
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				g.baseApp.SetConsensus(m)
				m.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
					Status: sptypes.STATUS_IN_JAILED,
				}, nil).Times(1)
				return g
			},
			bucketName:  mockBucketName,
			creatorAddr: "",
			wantedIsErr: true,
			wantedErr:   ErrSPUnavailable,
		},
		{
			name: "failed to query bucket info by bucket name",
			fn: func() *GateModular {
				g := setup(t)
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				g.baseApp.SetConsensus(m)
				m.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
					Status: sptypes.STATUS_IN_SERVICE,
				}, nil).Times(1)
				m.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				return g
			},
			bucketName:  mockBucketName,
			creatorAddr: "",
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "bucket is not in created status",
			fn: func() *GateModular {
				g := setup(t)
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				g.baseApp.SetConsensus(m)
				m.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
					Status: sptypes.STATUS_IN_SERVICE,
				}, nil).Times(1)
				m.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&storagetypes.BucketInfo{
					BucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
				}, nil).Times(1)
				return g
			},
			bucketName:  mockBucketName,
			creatorAddr: "",
			wantedIsErr: true,
			wantedErr:   ErrBucketUnavailable,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.fn().checkSPAndBucketStatus(context.TODO(), tt.bucketName, tt.creatorAddr)
			if tt.wantedIsErr {
				assert.Contains(t, err.Error(), tt.wantedErr.Error())
			} else {
				assert.Nil(t, err)
			}
		})
	}
}

func Test_fromSpMaintenanceAcct(t *testing.T) {
	result := fromSpMaintenanceAcct(sptypes.STATUS_IN_SERVICE, "test", "mock")
	assert.Equal(t, false, result)
}
