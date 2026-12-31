package manager

import (
	"context"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// When no gvg of this SP fits, one is created whose deposit covers what the pick asks for. It is created once, also if
// it is not seen at the first pick after that.
func TestPickGVGForBucketMigrateCreatesItOnce(t *testing.T) {
	const gib = uint64(1) << 30
	cases := []struct {
		name        string
		stored      uint64 // the size of the gvg that the bucket is in at the source sp
		wantStaking uint64
	}{
		{name: "small gvg", stored: gib, wantStaking: 256 * gib},
		{name: "gvg that needs more than the usual deposit", stored: 200 * gib, wantStaking: 600 * gib},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			m := setup(t)
			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{}, nil).AnyTimes()
			chain.EXPECT().QueryVirtualGroupParams(gomock.Any()).Return(&virtualgrouptypes.Params{GvgStakingPerBytes: sdkmath.NewInt(16000)}, nil).AnyTimes()
			m.baseApp.SetConsensus(chain)

			var created []*vgmgr.GlobalVirtualGroupMeta
			seen := false
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().CreateGlobalVirtualGroup(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, group *gfspserver.GfSpCreateGlobalVirtualGroup) error {
					created = append(created, &vgmgr.GlobalVirtualGroupMeta{
						ID: uint32(len(created) + 1), SecondarySPIDs: group.SecondarySpIds,
						StakingStorageSize: group.Deposit.Amount.QuoRaw(16000).Uint64(),
					})
					return nil
				}).AnyTimes()
			m.baseApp.SetGfSpClient(client)
			groups := vgmgr.NewMockVirtualGroupManager(ctrl)
			groups.EXPECT().GenerateGlobalVirtualGroupMeta(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
			groups.EXPECT().ForceRefreshMeta().Return(nil).AnyTimes()
			groups.EXPECT().PickGlobalVirtualGroupForBucketMigrate(gomock.Any()).DoAndReturn(
				func(filter vgmgr.GVGPickFilter) (*vgmgr.GlobalVirtualGroupMeta, error) {
					for _, group := range created {
						if seen && filter.CheckGVG(group) {
							return group, nil
						}
					}
					return nil, mockErr
				}).AnyTimes()
			m.virtualGroupManager = groups

			s := &BucketMigrateScheduler{manager: m, createdGVGs: make(map[string]createdGVG)}
			pickSize := func(secondary uint32, stored uint64) error {
				_, err := s.pickGlobalVirtualGroupForBucketMigrate(NewPickDestGVGFilter(0, []uint32{3, secondary}, stored))
				return err
			}
			pick := func(secondary uint32) error { return pickSize(secondary, tt.stored) }
			for range 3 {
				require.ErrorIs(t, pick(4), mockErr)
			}
			require.Len(t, created, 1)
			seen = true
			require.NoError(t, pick(4))
			require.Len(t, created, 1)
			require.Equal(t, tt.wantStaking, created[0].StakingStorageSize)

			// other secondary sps need another gvg, and one that is full is followed by a new one
			require.NoError(t, pick(5))
			require.Len(t, created, 2)
			created[0].UsedStorageSize = created[0].StakingStorageSize
			require.NoError(t, pick(4))
			require.Len(t, created, 3)

			// one that is not seen is not waited for by a gvg with more data, and not for longer than createdGVGMaxWait
			seen = false
			require.ErrorIs(t, pick(6), mockErr)
			require.ErrorIs(t, pickSize(6, 300*gib), mockErr)
			require.ErrorIs(t, pickSize(6, 300*gib), mockErr)
			require.ErrorIs(t, pick(6), mockErr)
			require.Len(t, created, 5)
			require.Equal(t, 900*gib, created[4].StakingStorageSize)
			for key, group := range s.createdGVGs {
				group.createdAt = group.createdAt.Add(-createdGVGMaxWait)
				s.createdGVGs[key] = group
			}
			require.ErrorIs(t, pick(6), mockErr)
			require.Len(t, created, 6)
		})
	}
}

// The saved units of a migration are used again if they cover the gvgs of the bucket and their dest gvgs are gvgs of
// this SP.
func TestSavedUnitsUsable(t *testing.T) {
	cases := []struct {
		name     string
		destGVG  uint32
		owner    uint32 // the primary sp of the dest gvg, 0 if the chain is not asked
		chainErr error
		srcGVG   uint32
		want     bool
	}{
		{name: "gvg of this sp", destGVG: 77, srcGVG: 18, want: true},
		{name: "gvg of this sp with the number of the sp", destGVG: 1, owner: 1, srcGVG: 18, want: true},
		{name: "number of the sp in place of the gvg", destGVG: 1, owner: 2, srcGVG: 18},
		{name: "no answer from the chain", destGVG: 1, chainErr: mockErr, srcGVG: 18},
		{name: "the bucket has another gvg", destGVG: 77, srcGVG: 19},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			chain := consensus.NewMockConsensus(gomock.NewController(t))
			if tt.owner != 0 || tt.chainErr != nil {
				chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), tt.destGVG).Return(&virtualgrouptypes.GlobalVirtualGroup{PrimarySpId: tt.owner}, tt.chainErr)
			}
			m.baseApp.SetConsensus(chain)
			s := &BucketMigrateScheduler{manager: m}
			usable, err := s.savedUnitsUsable([]*virtualgrouptypes.GlobalVirtualGroup{{Id: 18}},
				[]*spdb.MigrateGVGUnitMeta{{GlobalVirtualGroupID: tt.srcGVG, DestGlobalVirtualGroupID: tt.destGVG, DestSPID: 1}})
			require.ErrorIs(t, err, tt.chainErr)
			require.Equal(t, tt.want, usable)
		})
	}
}

// A migration goes on after a restart from the object it had reached, also if the gvg that was picked for it has the
// same number as this SP.
func TestBucketMigrationGoesOnIntoAGVGWithTheNumberOfTheSP(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, firstDestGVG: migrateTestDestSP,
		gvgs: []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
	}
	process := world.start(t, store)
	process.poll(world)
	half := process.task(t, 18)
	require.Equal(t, migrateTestDestSP, half.GetDestGvg().GetId())
	half.SetLastMigratedObjectID(40)
	require.NoError(t, process.manager.HandleMigrateGVGTask(context.Background(), half))
	process.kill()

	process = world.start(t, store)
	process.poll(world)
	half = process.task(t, 18)
	require.Equal(t, uint64(40), half.GetLastMigratedObjectID())
	require.Equal(t, migrateTestDestSP, half.GetDestGvg().GetId())
	require.Len(t, world.destGVGs, 1)
}
