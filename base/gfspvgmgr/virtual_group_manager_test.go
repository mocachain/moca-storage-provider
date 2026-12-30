package gfspvgmgr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	corevgmgr "github.com/mocachain/moca-storage-provider/core/vgmgr"
)

func Test_addVirtualGroupFamily(t *testing.T) {
	cases := []struct {
		name string
		vgf  *corevgmgr.VirtualGroupFamilyMeta
	}{
		{
			name: "1",
			vgf:  &corevgmgr.VirtualGroupFamilyMeta{FamilyStakingStorageSize: 0},
		},
		{
			name: "2",
			vgf: &corevgmgr.VirtualGroupFamilyMeta{
				FamilyUsedStorageSize:    1,
				FamilyStakingStorageSize: 100,
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := FreeStorageSizeWeightPicker{freeStorageSizeWeightMap: map[uint32]float64{1: 0.5}}
			f.addVirtualGroupFamily(tt.vgf)
		})
	}
}

func Test_addGlobalVirtualGroup(t *testing.T) {
	cases := []struct {
		name string
		vgf  *corevgmgr.GlobalVirtualGroupMeta
	}{
		{
			name: "1",
			vgf:  &corevgmgr.GlobalVirtualGroupMeta{},
		},
		{
			name: "2",
			vgf: &corevgmgr.GlobalVirtualGroupMeta{
				UsedStorageSize:    1,
				StakingStorageSize: 100,
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := FreeStorageSizeWeightPicker{freeStorageSizeWeightMap: map[uint32]float64{1: 0.5}}
			f.addGlobalVirtualGroup(tt.vgf)
		})
	}
}

func Test_pickIndex(t *testing.T) {
	cases := []struct {
		name         string
		picker       *FreeStorageSizeWeightPicker
		wantedResult uint32
		wantedIsErr  bool
		wantedErr    error
	}{
		{
			name:         "1",
			picker:       &FreeStorageSizeWeightPicker{},
			wantedResult: 0,
			wantedIsErr:  true,
			wantedErr:    errors.New("failed to pick weighted random index"),
		},
		{
			name:         "2",
			picker:       &FreeStorageSizeWeightPicker{freeStorageSizeWeightMap: map[uint32]float64{1: 0.5}},
			wantedResult: 1,
			wantedIsErr:  false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			result, err := tt.picker.pickIndex()
			assert.Equal(t, result, tt.wantedResult)
			if tt.wantedIsErr {
				assert.Equal(t, tt.wantedErr, err)
			} else {
				assert.Nil(t, err)
			}
		})
	}
}

func Test_pickVirtualGroupFamilySuccess(t *testing.T) {
	gvg := make(map[uint32]*corevgmgr.GlobalVirtualGroupMeta)
	gvg[1] = &corevgmgr.GlobalVirtualGroupMeta{
		ID:       1,
		FamilyID: 1,
	}
	vgfm := &virtualGroupFamilyManager{vgfIDToVgf: map[uint32]*corevgmgr.VirtualGroupFamilyMeta{
		1: {FamilyUsedStorageSize: 1, FamilyStakingStorageSize: 100, GVGMap: gvg},
	}}
	filter := corevgmgr.NewPickVGFFilter([]uint32{1, 2})
	result, err := vgfm.pickVirtualGroupFamily(filter, corevgmgr.NewPickVGFByGVGFilter([]uint32{2, 3}), nil)
	assert.Nil(t, err)
	assert.Nil(t, result)
}

func Test_pickVirtualGroupFamilyFailure(t *testing.T) {
	vgfm := &virtualGroupFamilyManager{vgfIDToVgf: map[uint32]*corevgmgr.VirtualGroupFamilyMeta{}}
	filter := &corevgmgr.PickVGFFilter{AvailableVgfIDSet: map[uint32]struct{}{}}
	result, err := vgfm.pickVirtualGroupFamily(filter, corevgmgr.NewPickVGFByGVGFilter([]uint32{1, 2}), nil)
	assert.Equal(t, ErrFailedPickVGF, err)
	assert.Nil(t, result)
}

func TestHealthChecker_CheckAllSPHealth(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		res.Write([]byte("body"))
	}))
	defer func() { testServer.Close() }()

	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	hc := NewHealthChecker(con)
	hc.addAllSP([]*sptypes.StorageProvider{
		{
			Id:       1,
			Status:   sptypes.STATUS_IN_SERVICE,
			Endpoint: testServer.URL,
		},
		{
			Id:       2,
			Status:   sptypes.STATUS_GRACEFUL_EXITING,
			Endpoint: testServer.URL,
		},
	})
	con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{
		VersionedParams: storagetypes.VersionedParams{
			RedundantDataChunkNum:   0,
			RedundantParityChunkNum: 0,
		},
	}, nil).AnyTimes()
	hc.checkAllSPHealth()
}

func TestHealthChecker_CheckAllSPHealth1(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		res.Write([]byte("body"))
	}))
	defer func() { testServer.Close() }()

	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	hc := NewHealthChecker(con)
	hc.checkAllSPHealth()
}

func TestHealthChecker_IsVGFHealthy(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		res.Write([]byte("body"))
	}))
	defer func() { testServer.Close() }()

	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	hc := NewHealthChecker(con)
	hc.addAllSP([]*sptypes.StorageProvider{
		{
			Id:       1,
			Status:   sptypes.STATUS_IN_SERVICE,
			Endpoint: testServer.URL,
		},
		{
			Id:       2,
			Status:   sptypes.STATUS_GRACEFUL_EXITING,
			Endpoint: testServer.URL,
		},
	})

	res := hc.isVGFHealthy(&vgmgr.VirtualGroupFamilyMeta{
		GVGMap: map[uint32]*corevgmgr.GlobalVirtualGroupMeta{
			1: {
				SecondarySPIDs: []uint32{1, 2},
			},
		},
	})
	assert.Equal(t, res, true)
}

func TestHealthChecker_IsVGFHealthy1(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		res.Write([]byte("body"))
	}))
	defer func() { testServer.Close() }()

	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	hc := NewHealthChecker(con)
	hc.addAllSP([]*sptypes.StorageProvider{
		{
			Id:       1,
			Status:   sptypes.STATUS_IN_SERVICE,
			Endpoint: testServer.URL,
		},
		{
			Id:       2,
			Status:   sptypes.STATUS_GRACEFUL_EXITING,
			Endpoint: testServer.URL,
		},
	})
	hc.unhealthySPs[1] = &sptypes.StorageProvider{
		Id:       1,
		Status:   sptypes.STATUS_IN_SERVICE,
		Endpoint: testServer.URL,
	}

	hc.unhealthySPs[2] = &sptypes.StorageProvider{
		Id:       2,
		Status:   sptypes.STATUS_IN_SERVICE,
		Endpoint: testServer.URL,
	}

	res := hc.isVGFHealthy(&vgmgr.VirtualGroupFamilyMeta{
		GVGMap: map[uint32]*corevgmgr.GlobalVirtualGroupMeta{
			1: {
				SecondarySPIDs: []uint32{1, 2},
			},
		},
	})
	assert.Equal(t, res, false)
}

func TestRefreshGVGMeta_FailedDepositOrRemovalKeepsRefreshing(t *testing.T) {
	const operator = "0x1000000000000000000000000000000000000001"
	cases := []struct {
		name       string
		storedSize uint64
		fail       func(*gfspclient.MockGfSpClientAPI)
	}{
		{"deposit", 99, func(c *gfspclient.MockGfSpClientAPI) {
			c.EXPECT().Deposit(gomock.Any(), gomock.Any()).Return("", errors.New("insufficient funds"))
		}},
		{"removal of an empty group", 0, func(c *gfspclient.MockGfSpClientAPI) {
			c.EXPECT().DeleteGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return("", errors.New("insufficient funds"))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			chain := consensus.NewMockConsensus(ctrl)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			chain.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{{Id: 1, OperatorAddress: operator}}, nil)
			chain.EXPECT().QueryVirtualGroupParams(gomock.Any()).Return(
				&virtualgrouptypes.Params{DepositDenom: "amoca", GvgStakingPerBytes: sdkmath.OneInt()}, nil)
			chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return(
				[]*virtualgrouptypes.GlobalVirtualGroupFamily{{Id: 5, GlobalVirtualGroupIds: []uint32{10, 11}}}, nil)
			for id, storedSize := range map[uint32]uint64{10: tc.storedSize, 11: 20} {
				chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), id).Return(
					&virtualgrouptypes.GlobalVirtualGroup{Id: id, StoredSize: storedSize, TotalDeposit: sdkmath.NewInt(100)}, nil).AnyTimes()
			}
			tc.fail(client)

			vgm := &virtualGroupManager{
				selfOperatorAddress: operator,
				chainClient:         chain,
				gfspClient:          client,
				freezeSPPool:        NewFreezeSPPool(),
				vgfManager:          &virtualGroupFamilyManager{},
			}
			vgm.gvgGCMap.Store(uint32(10), time.Now().Unix()-1)
			vgm.refreshGVGMeta(true)

			family := vgm.vgfManager.vgfIDToVgf[5]
			if !assert.NotNil(t, family, "the refreshed list was not saved") || !assert.Len(t, family.GVGMap, 2) {
				return
			}
			assert.Equal(t, tc.storedSize, family.GVGMap[10].UsedStorageSize)
			assert.Equal(t, uint64(20), family.GVGMap[11].UsedStorageSize)
			if tc.storedSize > 0 {
				gvg, err := vgm.PickGlobalVirtualGroup(5, nil)
				if assert.NoError(t, err) {
					assert.Equal(t, uint32(11), gvg.ID, "the full group must not be picked")
				}
			}
		})
	}
}

// An empty group that is in use stays. When it is no longer in use, the time until it is deleted starts anew.
func TestMonitorGVGUsage_KeepsAnEmptyGVGInUse(t *testing.T) {
	client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
	vgm := &virtualGroupManager{gfspClient: client}
	inUse := true
	vgm.KeepEmptyGVGs(func(gvgID uint32) bool { return inUse && gvgID == 10 })
	check := func(gvgID uint32) bool {
		_, deleted, err := vgm.monitorGVGUsage(&virtualgrouptypes.GlobalVirtualGroup{Id: gvgID}, nil, true)
		assert.NoError(t, err)
		return deleted
	}
	due := func(gvgID uint32) { vgm.gvgGCMap.Store(gvgID, time.Now().Unix()-1) }

	due(10)
	due(11)
	client.EXPECT().DeleteGlobalVirtualGroup(gomock.Any(), &virtualgrouptypes.MsgDeleteGlobalVirtualGroup{GlobalVirtualGroupId: 11}).Return("tx", nil)
	assert.False(t, check(10))
	assert.True(t, check(11), "another one is deleted")
	inUse = false
	assert.False(t, check(10), "the time starts anew")
	left, found := vgm.gvgGCMap.Load(uint32(10))
	if assert.True(t, found) {
		assert.Greater(t, left.(int64), time.Now().Unix()+emptyGVGSafeDeletePeriod-60)
	}
	due(10)
	client.EXPECT().DeleteGlobalVirtualGroup(gomock.Any(), &virtualgrouptypes.MsgDeleteGlobalVirtualGroup{GlobalVirtualGroupId: 10}).Return("tx", nil)
	assert.True(t, check(10))
}

func TestVirtualGroupManager_FailedFirstRefresh(t *testing.T) {
	ctrl := gomock.NewController(t)
	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().ListSPs(gomock.Any()).Return(nil, errors.New("node is down")).AnyTimes()
	chain.EXPECT().QuerySPByID(gomock.Any(), uint32(2)).Return(&sptypes.StorageProvider{Id: 2}, nil)
	chain.EXPECT().QuerySPByID(gomock.Any(), uint32(0)).Return(nil, errors.New("no such sp"))
	vgm, err := NewVirtualGroupManager("operator", chain, gfspclient.NewMockGfSpClientAPI(ctrl), false)
	assert.NoError(t, err)

	_, err = vgm.PickVirtualGroupFamily(corevgmgr.NewPickVGFByGVGFilter(nil))
	assert.ErrorIs(t, err, ErrFailedPickVGF)
	_, err = vgm.PickGlobalVirtualGroup(5, nil)
	assert.ErrorIs(t, err, ErrStaledMetadata)
	_, err = vgm.PickGlobalVirtualGroupForBucketMigrate(nil)
	assert.ErrorIs(t, err, ErrFailedPickVGF)
	_, err = vgm.PickSPByFilter(nil)
	assert.ErrorIs(t, err, ErrFailedPickDestSP)
	sp, err := vgm.QuerySPByID(2)
	assert.NoError(t, err)
	assert.Equal(t, uint32(2), sp.GetId())
	_, err = vgm.QuerySPByID(0)
	assert.Error(t, err, "an unknown id must not return the missing own SP")
}

type anyGVGFilter struct{}

func (anyGVGFilter) CheckFamily(uint32) bool                         { return true }
func (anyGVGFilter) CheckGVG(*corevgmgr.GlobalVirtualGroupMeta) bool { return true }

func TestVirtualGroupManager_PickForBucketMigrate(t *testing.T) {
	cases := []struct {
		name      string
		available []uint32
		queryErr  error
		wantErr   error
	}{
		{"family available", []uint32{5}, nil, nil},
		{"family not available", nil, nil, ErrFailedPickGVG},
		{"failed query allows every family", nil, errors.New("node is down"), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := consensus.NewMockConsensus(gomock.NewController(t))
			vgm := &virtualGroupManager{
				chainClient: chain,
				vgfManager: &virtualGroupFamilyManager{vgfIDToVgf: map[uint32]*corevgmgr.VirtualGroupFamilyMeta{
					5: {ID: 5, GVGMap: map[uint32]*corevgmgr.GlobalVirtualGroupMeta{10: {ID: 10, FamilyID: 5, StakingStorageSize: 100}}},
				}},
			}
			chain.EXPECT().AvailableGlobalVirtualGroupFamilies(gomock.Any(), []uint32{5}).DoAndReturn(
				func(context.Context, []uint32) ([]uint32, error) {
					if assert.True(t, vgm.mutex.TryLock(), "the lock is held during the chain query") {
						vgm.mutex.Unlock()
					}
					return tc.available, tc.queryErr
				})
			vgm.gvgGCMap.Store(uint32(10), time.Now().Unix()-1)
			gvg, err := vgm.PickGlobalVirtualGroupForBucketMigrate(anyGVGFilter{})
			assert.ErrorIs(t, err, tc.wantErr)
			_, due := vgm.gvgGCMap.Load(uint32(10))
			assert.Equal(t, tc.wantErr != nil, due, "the time until an empty group is deleted starts anew with its pick")
			if tc.wantErr == nil {
				assert.Equal(t, uint32(10), gvg.ID)
			}
		})
	}
}
