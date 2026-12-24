package manager

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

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
