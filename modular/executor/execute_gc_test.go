package executor

import (
	"context"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestGCWorker_checkGVGMatchSP(t *testing.T) {
	const self, other = uint32(1), uint32(9)
	group := func(primary uint32, secondaries ...uint32) *virtualgrouptypes.GlobalVirtualGroup {
		return &virtualgrouptypes.GlobalVirtualGroup{Id: 3, FamilyId: 2, PrimarySpId: primary, SecondarySpIds: secondaries}
	}
	noSwapIn := errors.New("swap in info not exist")
	cases := []struct {
		name       string
		index      int32
		local      *virtualgrouptypes.GlobalVirtualGroup
		chain      *virtualgrouptypes.GlobalVirtualGroup // nil if the chain must not be asked
		chainErr   error
		swapIn     *virtualgrouptypes.SwapInInfo
		swapInErr  error
		wantDelete bool
	}{
		{name: "primary, held here", index: -1, local: group(self, other)},
		{name: "secondary, held here", index: 1, local: group(other, 8, self)},
		{name: "primary, blank in the index", index: -1, local: group(0), chain: group(self, other)},
		{name: "secondary, blank in the index", index: 1, local: group(0), chain: group(other, 8, self)},
		{name: "secondary, short list in the index", index: 1, local: group(other, 8), chain: group(other, 8, self)},
		{name: "secondary, short list on the chain", index: 1, local: group(other, 8, 7), chain: group(other, 8)},
		{name: "secondary, index below the primary", index: -2, local: group(other, 8), chain: group(other, 8)},
		{name: "chain not reachable", index: -1, local: group(other), chain: group(other), chainErr: mockErr},
		{name: "swap in not readable", index: -1, local: group(other), chain: group(other), swapInErr: mockErr},
		{name: "primary, swap in pending", index: -1, local: group(other), chain: group(other), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: self, TargetSpId: other}},
		{name: "secondary, swap in pending", index: 0, local: group(8, other), chain: group(8, other), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: self, TargetSpId: other}},
		{name: "swap in of another sp", index: 0, local: group(8, other), chain: group(8, other), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: 7, TargetSpId: other}, wantDelete: true},
		{name: "primary, held by another sp", index: -1, local: group(other), chain: group(other), swapInErr: noSwapIn, wantDelete: true},
		{name: "secondary, held by another sp", index: 0, local: group(0), chain: group(self, other), swapInErr: noSwapIn, wantDelete: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			e := setup(t)
			e.spID = self
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(
				&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil)
			client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(tt.local, nil)
			e.baseApp.SetGfSpClient(client)
			chain := consensus.NewMockConsensus(ctrl)
			if tt.chain != nil {
				chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(3)).Return(tt.chain, tt.chainErr)
			}
			if tt.swapIn != nil || tt.swapInErr != nil {
				familyID, gvgID := uint32(0), uint32(3)
				if tt.index == -1 {
					familyID, gvgID = 2, 0
				}
				chain.EXPECT().QuerySwapInInfo(gomock.Any(), familyID, gvgID).Return(tt.swapIn, tt.swapInErr)
			}
			e.baseApp.SetConsensus(chain)

			err := NewGCWorker(e).checkGVGMatchSP(context.Background(),
				&storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_SEALED}, tt.index)
			assert.Equal(t, tt.wantDelete, err == ErrInvalidRedundancyIndex)
		})
	}
}
