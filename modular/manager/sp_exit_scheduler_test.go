package manager

import (
	"context"
	"errors"
	"fmt"
	"testing"

	sdktypes "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"

	"github.com/mocachain/moca/v2/types/common"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestSPExitSchedulerProduceSwapOutPlanLoadsSecondaryGVGsFromChain(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	manager := setup(t)
	manager.baseApp.SetOperatorAddress("operator-1")

	chain := consensus.NewMockConsensus(ctrl)
	manager.baseApp.SetConsensus(chain)

	metadataClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(metadataClient)

	selfSP := &sptypes.StorageProvider{
		Id:              1,
		OperatorAddress: "operator-1",
	}
	secondaryGVG := &virtualgrouptypes.GlobalVirtualGroup{
		Id:             18,
		FamilyId:       7,
		PrimarySpId:    2,
		SecondarySpIds: []uint32{1, 3},
	}

	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return(nil, nil)
	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{
		{Id: 7},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(7)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		secondaryGVG,
	}, nil)

	expectedSwapOut := &virtualgrouptypes.MsgSwapOut{
		StorageProvider:            selfSP.GetOperatorAddress(),
		GlobalVirtualGroupFamilyId: 0,
		GlobalVirtualGroupIds:      []uint32{secondaryGVG.GetId()},
		SuccessorSpId:              9,
	}
	metadataClient.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(900), uint32(1)).Return([]*metadatatypes.ListSwapOutEvents{{
		Events: &virtualgrouptypes.EventSwapOut{StorageProviderId: 1, GlobalVirtualGroupIds: []uint32{18}, SuccessorSpId: 9},
	}}, nil)

	scheduler := &SPExitScheduler{
		manager: manager,
		selfSP:  selfSP,
	}

	plan, err := scheduler.produceSwapOutPlan(t.Context(), 900)
	require.NoError(t, err)
	require.Len(t, plan.swapOutUnitMap, 1)

	unit, ok := plan.swapOutUnitMap[makeSwapOutKey(expectedSwapOut)]
	require.True(t, ok)
	require.Zero(t, unit.swapOut.GetGlobalVirtualGroupFamilyId())
	require.Equal(t, []uint32{uint32(18)}, unit.swapOut.GetGlobalVirtualGroupIds())
	require.Equal(t, uint32(9), unit.swapOut.GetSuccessorSpId())
}

// A family with no successor outside its secondaries is left out of the plan, without a swap out,
// and the other families and secondary gvgs are still planned.
func TestSPExitSchedulerProduceSwapOutPlanSkipsFamilyWithoutSuccessor(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	manager := setup(t)
	manager.baseApp.SetOperatorAddress("operator-1")
	chain := consensus.NewMockConsensus(ctrl)
	manager.baseApp.SetConsensus(chain)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)
	virtualGroupManager := vgmgr.NewMockVirtualGroupManager(ctrl)
	manager.virtualGroupManager = virtualGroupManager

	selfSP := &sptypes.StorageProvider{Id: 1, OperatorAddress: "operator-1"}
	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{
		{Id: 5, PrimarySpId: 1},
		{Id: 6, PrimarySpId: 1},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(5)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 51, FamilyId: 5, PrimarySpId: 1, SecondarySpIds: []uint32{2, 8}},
		{Id: 52, FamilyId: 5, PrimarySpId: 1, SecondarySpIds: []uint32{3, 9}},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(6)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 61, FamilyId: 6, PrimarySpId: 1, SecondarySpIds: []uint32{2, 3}},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{
		{Id: 5, PrimarySpId: 1},
		{Id: 6, PrimarySpId: 1},
		{Id: 7, PrimarySpId: 2},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(7)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 71, FamilyId: 7, PrimarySpId: 2, SecondarySpIds: []uint32{1, 3}},
	}, nil)

	// sp 8 and sp 9 are the only candidates, and both are secondaries in family 5. The other sps leave, too.
	chain.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Status: sptypes.STATUS_GRACEFUL_EXITING},
		{Id: 2},
		{Id: 3},
		{Id: 8},
		{Id: 9},
		{Id: 10, Status: sptypes.STATUS_GRACEFUL_EXITING},
		{Id: 11, Status: sptypes.STATUS_FORCED_EXITING},
	}, nil)
	virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).DoAndReturn(
		func(filter vgmgr.SPPickFilter) (*sptypes.StorageProvider, error) {
			for _, id := range []uint32{8, 9} {
				if filter.Check(id) {
					return &sptypes.StorageProvider{Id: id}, nil
				}
			}
			return nil, errors.New("no sp to pick")
		}).AnyTimes()

	familySwapOut := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-1", GlobalVirtualGroupFamilyId: 6, SuccessorSpId: 8}
	secondarySwapOut := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-1", GlobalVirtualGroupIds: []uint32{71}, SuccessorSpId: 8}
	client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(900), uint32(1)).Return(nil, nil)
	client.EXPECT().GetSwapOutApproval(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtualgrouptypes.MsgSwapOut{}, nil).Times(2)
	client.EXPECT().SwapOut(gomock.Any(), familySwapOut).Return("", nil)
	client.EXPECT().SwapOut(gomock.Any(), secondarySwapOut).Return("", nil)
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(909), nil)

	scheduler := &SPExitScheduler{manager: manager, selfSP: selfSP}
	plan, err := scheduler.produceSwapOutPlan(t.Context(), 900)
	require.NoError(t, err)
	require.Equal(t, uint64(910), plan.firstBlock)

	keys := make([]string, 0, len(plan.swapOutUnitMap))
	for key := range plan.swapOutUnitMap {
		keys = append(keys, key)
	}
	require.ElementsMatch(t, []string{makeSwapOutKey(familySwapOut), makeSwapOutKey(secondarySwapOut)}, keys)
}

// The exit isn't planned without a family whose only successor is not available for the moment.
func TestSPExitSchedulerWaitsForTheSuccessorOfAFamily(t *testing.T) {
	for name, tc := range map[string]struct {
		others  []*sptypes.StorageProvider
		listErr error
	}{
		"in maintenance": {others: []*sptypes.StorageProvider{{Id: 1}, {Id: 2}, {Id: 3}, {Id: 8, Status: sptypes.STATUS_IN_MAINTENANCE}}},
		"unhealthy":      {others: []*sptypes.StorageProvider{{Id: 1}, {Id: 2}, {Id: 3}, {Id: 8, Status: sptypes.STATUS_IN_SERVICE}}},
		"unknown":        {listErr: mockErr},
	} {
		t.Run(name, func(t *testing.T) {
			s, db, chain, client := newFollowScheduler(t)
			virtualGroupManager := vgmgr.NewMockVirtualGroupManager(gomock.NewController(t))
			virtualGroupManager.EXPECT().QuerySPByID(gomock.Any()).Return(nil, mockErr).AnyTimes()
			s.manager.virtualGroupManager = virtualGroupManager
			client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(900), uint32(1)).Return(nil, nil).Times(2)
			client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), uint64(41), uint32(1)).Return(
				&metadatatypes.ListSpExitEvents{Event: &virtualgrouptypes.EventStorageProviderExit{StorageProviderId: 1}}, uint64(900), nil).Times(2)
			chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).
				Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{{Id: 5, PrimarySpId: 1}}, nil).Times(2)
			chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(5)).
				Return([]*virtualgrouptypes.GlobalVirtualGroup{{Id: 51, FamilyId: 5, PrimarySpId: 1, SecondarySpIds: []uint32{2, 3}}}, nil).Times(2)

			virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).Return(nil, errors.New("no sp to pick"))
			chain.EXPECT().ListSPs(gomock.Any()).Return(tc.others, tc.listErr)
			require.Error(t, s.followSPExit(t.Context()))
			require.False(t, s.isExiting)
			require.Equal(t, uint64(40), s.lastSubscribedSPExitBlockHeight)

			virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).Return(&sptypes.StorageProvider{Id: 8, Endpoint: "endpoint-8"}, nil)
			chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return(nil, nil)
			client.EXPECT().GetSwapOutApproval(gomock.Any(), "endpoint-8", gomock.Any()).Return(&virtualgrouptypes.MsgSwapOut{}, nil)
			client.EXPECT().SwapOut(gomock.Any(), gomock.Any()).Return("", nil)
			chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(909), nil)
			db.EXPECT().UpdateSPExitSubscribeProgress(uint64(900)).Return(nil)
			require.NoError(t, s.followSPExit(t.Context()))
			require.True(t, s.isExiting)
			require.Contains(t, s.swapOutPlan.swapOutUnitMap, makeSwapOutKey(&virtualgrouptypes.MsgSwapOut{GlobalVirtualGroupFamilyId: 5}))
		})
	}
}

// exitBench runs the exit loop of sp 1 against a chain that keeps one swap out per family or gvg. The sp is the primary of
// family 5, which has no gvgs, and a secondary in gvg 71.
type exitBench struct {
	*SPExitScheduler
	candidates  []uint32          // the sps that can be picked
	approvalErr func() error      // is asked for each approval
	chain       map[string]uint32 // the successors of the open swap outs
	index       map[string]uint32 // what the index has at block 900
	latest      func() (map[string]uint32, error)
	asked       int      // how many swap outs the chain got
	sends       []string // the ones that it took
}

const familyKey, gvgKey = "familyID-5", "gvgIDList-71"

func newExitBench(t *testing.T) *exitBench {
	noSendAndConfirmBackoff(t)
	s, db, chain, client := newFollowScheduler(t)
	virtualGroupManager := vgmgr.NewMockVirtualGroupManager(gomock.NewController(t))
	s.manager.virtualGroupManager = virtualGroupManager
	b := &exitBench{
		SPExitScheduler: s, candidates: []uint32{8}, approvalErr: func() error { return nil },
		chain: make(map[string]uint32), index: make(map[string]uint32),
	}
	b.latest = func() (map[string]uint32, error) { return b.chain, nil }

	client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), uint64(41), uint32(1)).Return(
		&metadatatypes.ListSpExitEvents{Event: &virtualgrouptypes.EventStorageProviderExit{StorageProviderId: 1}}, uint64(900), nil).AnyTimes()
	db.EXPECT().UpdateSPExitSubscribeProgress(uint64(900)).Return(nil).AnyTimes()
	family5, family7 := &virtualgrouptypes.GlobalVirtualGroupFamily{Id: 5, PrimarySpId: 1}, &virtualgrouptypes.GlobalVirtualGroupFamily{Id: 7, PrimarySpId: 2}
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(909), nil).AnyTimes()
	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{family5}, nil).AnyTimes()
	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{family5, family7}, nil).AnyTimes()
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(5)).Return(nil, nil).AnyTimes()
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(7)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 71, FamilyId: 7, PrimarySpId: 2, SecondarySpIds: []uint32{1, 3}},
	}, nil).AnyTimes()
	virtualGroupManager.EXPECT().QuerySPByID(gomock.Any()).Return(nil, mockErr).AnyTimes()
	virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).DoAndReturn(func(filter vgmgr.SPPickFilter) (*sptypes.StorageProvider, error) {
		for _, id := range b.candidates {
			if filter.Check(id) {
				return &sptypes.StorageProvider{Id: id, Endpoint: fmt.Sprintf("endpoint-%d", id)}, nil
			}
		}
		return nil, errors.New("no sp to pick")
	}).AnyTimes()
	client.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any(), uint32(1)).DoAndReturn(
		func(_ context.Context, block uint64, _ uint32, _ ...grpc.DialOption) ([]*metadatatypes.ListSwapOutEvents, error) {
			open, err := b.index, error(nil)
			if block != 900 {
				require.Equal(t, uint64(910), block)
				open, err = b.latest()
			}
			// a swap out that isn't open is in the index as cancelled
			events := make([]*metadatatypes.ListSwapOutEvents, 0, 2)
			for _, e := range []*virtualgrouptypes.EventSwapOut{{GlobalVirtualGroupFamilyId: 5}, {GlobalVirtualGroupIds: []uint32{71}}} {
				successor, found := open[makeSwapOutKey(&virtualgrouptypes.MsgSwapOut{
					GlobalVirtualGroupFamilyId: e.GlobalVirtualGroupFamilyId, GlobalVirtualGroupIds: e.GlobalVirtualGroupIds,
				})]
				listed := &metadatatypes.ListSwapOutEvents{Events: e}
				if e.SuccessorSpId = successor; !found {
					e.SuccessorSpId, listed.CancelEvents = 6, &virtualgrouptypes.EventCancelSwapOut{}
				}
				events = append(events, listed)
			}
			return events, err
		}).AnyTimes()
	client.EXPECT().GetSwapOutApproval(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, string, *virtualgrouptypes.MsgSwapOut) (*virtualgrouptypes.MsgSwapOut, error) {
			return &virtualgrouptypes.MsgSwapOut{}, b.approvalErr()
		}).AnyTimes()
	client.EXPECT().SwapOut(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, swapOut *virtualgrouptypes.MsgSwapOut) (string, error) {
		key := makeSwapOutKey(swapOut)
		b.asked++
		if _, found := b.chain[key]; found {
			return "", fmt.Errorf("SwapOutInfo of %s already exist", key)
		}
		b.chain[key] = swapOut.GetSuccessorSpId()
		b.sends = append(b.sends, key)
		return "", nil
	}).AnyTimes()
	return b
}

func (b *exitBench) restart() {
	b.SPExitScheduler = &SPExitScheduler{
		manager: b.manager, selfSP: b.selfSP, lastSubscribedSPExitBlockHeight: 40, lastSubscribedSwapOutBlockHeight: 30,
	}
}

func (b *exitBench) planned() map[string]uint32 {
	planned := make(map[string]uint32)
	for key, unit := range b.swapOutPlan.swapOutUnitMap {
		planned[key] = unit.swapOut.GetSuccessorSpId()
	}
	return planned
}

// The swap outs of an exit are sent when each of them has a successor. Each one is sent once, also if the plan needs
// several tries after that or the manager starts again, and the plan has the successors of the chain.
func TestSPExitSchedulerSendsEachSwapOutOnce(t *testing.T) {
	// firstSent makes the exit loop send one of the two swap outs, with sp 8 as successor
	firstSent := func(t *testing.T, b *exitBench) string {
		b.approvalErr = func() error {
			if len(b.chain) > 0 {
				return mockErr
			}
			return nil
		}
		require.ErrorIs(t, b.followSPExit(t.Context()), mockErr)
		require.Len(t, b.sends, 1)
		require.False(t, b.isExiting)
		return b.sends[0]
	}
	other := map[string]string{familyKey: gvgKey, gvgKey: familyKey}
	noErr := func() error { return nil }

	t.Run("nothing is sent before each has a successor", func(t *testing.T) {
		b := newExitBench(t)
		b.candidates = []uint32{3} // is a secondary in gvg 71
		for range 2 {
			require.Error(t, b.followSPExit(t.Context()))
		}
		require.Empty(t, b.sends)
	})
	for name, restart := range map[string]bool{"next try": false, "after a restart": true} {
		t.Run(name, func(t *testing.T) {
			b := newExitBench(t)
			first := firstSent(t, b)
			if restart {
				b.restart()
			}
			// the index has the first one, and its successor can't be picked any more
			b.index[first] = 8
			b.candidates = []uint32{9}
			for range 3 {
				require.ErrorIs(t, b.followSPExit(t.Context()), mockErr)
			}
			b.approvalErr = noErr
			require.NoError(t, b.followSPExit(t.Context()))
			require.True(t, b.isExiting)
			require.Equal(t, []string{first, other[first]}, b.sends)
			require.Equal(t, 2, b.asked, "the one that the index has is not sent again")
			require.Equal(t, map[string]uint32{first: 8, other[first]: 9}, b.planned())
		})
	}
	t.Run("the index is behind", func(t *testing.T) {
		b := newExitBench(t)
		first := firstSent(t, b)
		b.approvalErr, b.candidates = noErr, []uint32{9}
		b.latest = func() (map[string]uint32, error) { return nil, mockErr }
		require.ErrorIs(t, b.followSPExit(t.Context()), mockErr)
		require.False(t, b.isExiting)

		asked := 0
		b.latest = func() (map[string]uint32, error) {
			if asked++; asked == 1 {
				return nil, mockErr
			}
			return b.chain, nil
		}
		require.NoError(t, b.followSPExit(t.Context()))
		require.ElementsMatch(t, []string{first, other[first]}, b.sends)
		require.Equal(t, b.chain, b.planned())
		require.Equal(t, uint32(8), b.planned()[first])
	})
	t.Run("cancelled between two tries", func(t *testing.T) {
		b := newExitBench(t)
		first := firstSent(t, b)
		delete(b.chain, first)
		b.approvalErr, b.candidates = noErr, []uint32{9}
		require.NoError(t, b.followSPExit(t.Context()))
		require.Len(t, b.sends, 3)
		require.Equal(t, map[string]uint32{familyKey: 9, gvgKey: 9}, b.chain)
		require.Equal(t, b.chain, b.planned())
	})
	t.Run("another sp holds one of them", func(t *testing.T) {
		b := newExitBench(t)
		b.chain[familyKey] = 4
		b.latest = func() (map[string]uint32, error) { return map[string]uint32{gvgKey: 8}, nil }
		require.NoError(t, b.followSPExit(t.Context()))
		require.Equal(t, []string{gvgKey}, b.sends)
		require.Equal(t, map[string]uint32{familyKey: 8, gvgKey: 8}, b.planned())
	})
}

// The sp swapped family 5 out before, and got it back. The index has the end of that swap out up to block 909, and the one
// of the exit from block 910 on.
func TestSPExitSchedulerFollowsItsPlanFromTheLastSwapOut(t *testing.T) {
	for name, heightErr := range map[string]error{"first try": nil, "the height of the chain can't be read first": mockErr} {
		t.Run(name, func(t *testing.T) { testFollowPlanFromTheLastSwapOut(t, heightErr) })
	}
}

func testFollowPlanFromTheLastSwapOut(t *testing.T, heightErr error) {
	noSendAndConfirmBackoff(t)
	s, db, chain, client := newFollowScheduler(t)
	virtualGroupManager := vgmgr.NewMockVirtualGroupManager(gomock.NewController(t))
	s.manager.virtualGroupManager = virtualGroupManager
	virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).Return(&sptypes.StorageProvider{Id: 8, Endpoint: "endpoint-8"}, nil).AnyTimes()
	block := uint64(900)
	client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), gomock.Any(), uint32(1)).DoAndReturn(
		func(context.Context, uint64, uint32, ...grpc.DialOption) (*metadatatypes.ListSpExitEvents, uint64, error) {
			return &metadatatypes.ListSpExitEvents{Event: &virtualgrouptypes.EventStorageProviderExit{StorageProviderId: 1}}, block, nil
		}).AnyTimes()
	client.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any(), uint32(1)).DoAndReturn(
		func(_ context.Context, height uint64, _ uint32, _ ...grpc.DialOption) ([]*metadatatypes.ListSwapOutEvents, error) {
			listed := &metadatatypes.ListSwapOutEvents{Events: &virtualgrouptypes.EventSwapOut{GlobalVirtualGroupFamilyId: 5, SuccessorSpId: 8}}
			if height < 910 || height >= 920 {
				listed.CompleteEvents = &virtualgrouptypes.EventCompleteSwapOut{GlobalVirtualGroupFamilyId: 5}
			}
			return []*metadatatypes.ListSwapOutEvents{listed}, nil
		}).AnyTimes()
	db.EXPECT().UpdateSPExitSubscribeProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateSwapOutSubscribeProgress(gomock.Any()).Return(nil).AnyTimes()
	family := &virtualgrouptypes.GlobalVirtualGroupFamily{Id: 5, PrimarySpId: 1}
	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).DoAndReturn(
		func(context.Context, uint32) ([]*virtualgrouptypes.GlobalVirtualGroupFamily, error) {
			if block >= 920 {
				return nil, nil
			}
			return []*virtualgrouptypes.GlobalVirtualGroupFamily{family}, nil
		}).AnyTimes()
	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{family}, nil).AnyTimes()
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(5)).Return(nil, nil).AnyTimes()
	client.EXPECT().GetSwapOutApproval(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtualgrouptypes.MsgSwapOut{}, nil).AnyTimes()
	client.EXPECT().SwapOut(gomock.Any(), gomock.Any()).Return("", nil)
	if heightErr != nil { // the plan is made again, with the swap out that is sent
		chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(0), heightErr)
		require.ErrorIs(t, s.followSPExit(t.Context()), heightErr)
		require.Nil(t, s.swapOutPlan)
		client.EXPECT().SwapOut(gomock.Any(), gomock.Any()).Return("", errors.New("SwapOutInfo already exist"))
	}
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(909), nil).AnyTimes()

	for _, block = range []uint64{900, 905, 909, 910, 919} {
		require.NoError(t, s.followSPExit(t.Context()))
		require.NoError(t, s.followSwapOuts(t.Context()))
		require.Equal(t, 1, s.swapOutPlan.openSwapOuts(), "block %d", block)
		require.True(t, NewNotifyDestSPIterator(s.swapOutPlan).Valid(), "the successor still gets the notice")
		require.Equal(t, block, s.lastSubscribedSwapOutBlockHeight)
	}
	block = 920
	client.EXPECT().CompleteSPExit(gomock.Any(), gomock.Any()).Return("", nil)
	require.NoError(t, s.followSPExit(t.Context()))
	require.NoError(t, s.followSwapOuts(t.Context()))
	require.Zero(t, s.swapOutPlan.openSwapOuts())
	require.True(t, s.swapOutPlan.exitCompleted)
}

// The scheduler starts without the index: the exit loop makes the plan of an exit that has begun.
func TestSPExitSchedulerInitLeavesThePlanToTheExitLoop(t *testing.T) {
	s, db, chain, _ := newFollowScheduler(t)
	chain.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(s.selfSP, nil)
	db.EXPECT().QuerySPExitSubscribeProgress().Return(uint64(900), nil)
	db.EXPECT().QuerySwapOutSubscribeProgress().Return(uint64(890), nil)
	db.EXPECT().ListDestSPSwapOutUnits().Return(nil, nil)
	started := &SPExitScheduler{}
	require.NoError(t, started.Init(s.manager))
	require.Equal(t, uint64(900), started.lastSubscribedSPExitBlockHeight)
	require.Equal(t, uint64(890), started.lastSubscribedSwapOutBlockHeight)
	require.False(t, started.isExiting)
	require.Nil(t, started.swapOutPlan)
}

// The chain completes the exit of an sp when it is the primary sp of no family. A family without gvgs is handed over too.
func TestSPExitSchedulerProduceSwapOutPlanIncludesFamilyWithoutGVGs(t *testing.T) {
	ctrl := gomock.NewController(t)
	manager := setup(t)
	manager.baseApp.SetOperatorAddress("operator-1")
	chain := consensus.NewMockConsensus(ctrl)
	manager.baseApp.SetConsensus(chain)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)
	virtualGroupManager := vgmgr.NewMockVirtualGroupManager(ctrl)
	manager.virtualGroupManager = virtualGroupManager

	client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(900), uint32(1)).Return(nil, nil)
	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{{Id: 5, PrimarySpId: 1}}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(5)).Return(nil, nil)
	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{{Id: 5, PrimarySpId: 1}}, nil)
	virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).Return(&sptypes.StorageProvider{Id: 8, Endpoint: "endpoint-8"}, nil)
	client.EXPECT().GetSwapOutApproval(gomock.Any(), "endpoint-8", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, swapOut *virtualgrouptypes.MsgSwapOut) (*virtualgrouptypes.MsgSwapOut, error) {
			approved := *swapOut
			approved.SuccessorSpApproval = &common.Approval{Sig: []byte("sig")}
			return &approved, nil
		})
	want := &virtualgrouptypes.MsgSwapOut{
		StorageProvider: "operator-1", GlobalVirtualGroupFamilyId: 5, SuccessorSpId: 8, SuccessorSpApproval: &common.Approval{Sig: []byte("sig")},
	}
	client.EXPECT().SwapOut(gomock.Any(), want).Return("hash", nil)
	chain.EXPECT().ConfirmTransaction(gomock.Any(), "hash").Return(nil, nil).AnyTimes()
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(909), nil)

	plan, err := (&SPExitScheduler{
		manager: manager, selfSP: &sptypes.StorageProvider{Id: 1, OperatorAddress: "operator-1"},
	}).produceSwapOutPlan(t.Context(), 900)
	require.NoError(t, err)
	require.Len(t, plan.swapOutUnitMap, 1)
	require.Equal(t, want, plan.swapOutUnitMap[makeSwapOutKey(want)].swapOut)
}

func TestSPExitSchedulerListSecondaryGVGsFromChainScansFamiliesOnce(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	manager := setup(t)
	chain := consensus.NewMockConsensus(ctrl)
	manager.baseApp.SetConsensus(chain)

	selfSP := &sptypes.StorageProvider{
		Id:              1,
		OperatorAddress: "operator-1",
	}
	scheduler := &SPExitScheduler{
		manager: manager,
		selfSP:  selfSP,
	}

	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return([]*virtualgrouptypes.GlobalVirtualGroupFamily{
		{Id: 7, PrimarySpId: 2},
		{Id: 8, PrimarySpId: 1},
		{Id: 9, PrimarySpId: 3},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(7)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 18, FamilyId: 7, PrimarySpId: 2, SecondarySpIds: []uint32{1, 4}},
	}, nil)
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(9)).Return([]*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 19, FamilyId: 9, PrimarySpId: 3, SecondarySpIds: []uint32{5, 6}},
		{Id: 20, FamilyId: 9, PrimarySpId: 3, SecondarySpIds: []uint32{1, 7}},
	}, nil)

	gvgs, err := scheduler.listSecondaryGVGsFromChain()
	require.NoError(t, err)
	require.Len(t, gvgs, 2)
	require.ElementsMatch(t, []uint32{18, 20}, []uint32{gvgs[0].GetId(), gvgs[1].GetId()})
}

func TestSPExitSchedulerUpdateMigrateProgressPersistsCompletedMigration(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	manager := setup(t)
	db := spdb.NewMockSPDB(ctrl)
	manager.baseApp.SetGfSpDB(db)

	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, FamilyId: 7}
	unit := &SPExitGVGExecuteUnit{
		BasicGVGMigrateExecuteUnit: BasicGVGMigrateExecuteUnit{
			SrcGVG:        gvg,
			MigrateStatus: WaitForMigrate,
		},
		RedundancyIndex: 2,
		SwapOutKey:      "swap-out-18",
	}
	runner := NewDestSPTaskRunner(manager, nil)
	runner.gvgUnits = append(runner.gvgUnits, unit)
	runner.keyIndexMap[unit.Key()] = 0
	runner.swapOutUnitMap[unit.SwapOutKey] = &SwapOutUnit{
		swapOut:      &virtualgrouptypes.MsgSwapOut{GlobalVirtualGroupIds: []uint32{18, 19}},
		completedGVG: make(map[uint32]*SPExitGVGExecuteUnit),
	}

	migrateKey := unit.Key()
	db.EXPECT().UpdateMigrateGVGUnitLastMigrateObjectID(migrateKey, uint64(99)).Return(nil)
	db.EXPECT().UpdateSwapOutUnitCompletedGVGList(unit.SwapOutKey, []uint32{18}).Return(nil)
	db.EXPECT().UpdateMigrateGVGUnitStatus(migrateKey, int(Migrated)).Return(nil)

	task := &gfsptask.GfSpMigrateGVGTask{}
	task.InitMigrateGVGTask(0, 0, gvg, 2, &sptypes.StorageProvider{}, 0, 0)
	task.SetLastMigratedObjectID(99)
	task.SetFinished(true)

	scheduler := &SPExitScheduler{taskRunner: runner}
	require.NoError(t, scheduler.UpdateMigrateProgress(task))
	require.Equal(t, uint64(99), unit.LastMigratedObjectID)
	require.Equal(t, Migrated, unit.MigrateStatus)
}

// A gvg unit is scheduled when it is in the db. A notice that couldn't store it is followed by another one.
func TestDestSPTaskRunnerStoresAUnitBeforeItIsScheduled(t *testing.T) {
	manager := setup(t)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	manager.baseApp.SetGfSpDB(db)
	runner := NewDestSPTaskRunner(manager, nil)
	unit := &SPExitGVGExecuteUnit{BasicGVGMigrateExecuteUnit: BasicGVGMigrateExecuteUnit{SrcGVG: &virtualgrouptypes.GlobalVirtualGroup{Id: 18, FamilyId: 7}}}
	failed := db.EXPECT().InsertMigrateGVGUnit(gomock.Any()).Return(mockErr)
	db.EXPECT().InsertMigrateGVGUnit(gomock.Any()).Return(nil).After(failed)

	require.ErrorIs(t, runner.AddNewMigrateGVGUnit(unit), mockErr)
	require.Empty(t, runner.gvgUnits)
	require.NoError(t, runner.AddNewMigrateGVGUnit(unit))
	require.NoError(t, runner.AddNewMigrateGVGUnit(unit))
	require.Len(t, runner.gvgUnits, 1)
}

// A family swap out is completed once, after every gvg that the family has on chain is copied.
func TestDestSPTaskRunnerCompletesFamilySwapOutAfterLastGVG(t *testing.T) {
	const familyID = uint32(7)
	swapOut := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-2", GlobalVirtualGroupFamilyId: familyID, SuccessorSpId: 1}
	swapOutKey := makeSwapOutKey(swapOut)

	for name, addSwapOut := range map[string]func(*DestSPTaskRunner, *spdb.MockSPDB, *consensus.MockConsensus) error{
		"new swap out": func(runner *DestSPTaskRunner, db *spdb.MockSPDB, _ *consensus.MockConsensus) error {
			db.EXPECT().InsertSwapOutUnit(gomock.Any()).Return(nil)
			return runner.AddNewSwapOut(swapOut)
		},
		"swap out loaded after a restart, gvgs come with the next notice": func(runner *DestSPTaskRunner, db *spdb.MockSPDB, chain *consensus.MockConsensus) error {
			db.EXPECT().ListDestSPSwapOutUnits().Return([]*spdb.SwapOutMeta{{SwapOutKey: swapOutKey, SwapOutMsg: swapOut}}, nil)
			chain.EXPECT().QuerySP(gomock.Any(), "operator-2").Return(&sptypes.StorageProvider{Id: 2}, nil)
			return runner.LoadFromDB()
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			manager := setup(t)
			db := spdb.NewMockSPDB(ctrl)
			manager.baseApp.SetGfSpDB(db)
			chain := consensus.NewMockConsensus(ctrl)
			manager.baseApp.SetConsensus(chain)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			manager.baseApp.SetGfSpClient(client)

			runner := NewDestSPTaskRunner(manager, nil)
			require.NoError(t, addSwapOut(runner, db, chain))

			gvgs := []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: familyID}, {Id: 19, FamilyId: familyID}}
			chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), familyID).Return(gvgs, nil).AnyTimes()
			db.EXPECT().InsertMigrateGVGUnit(gomock.Any()).Return(nil).Times(len(gvgs))
			db.EXPECT().UpdateSwapOutUnitCompletedGVGList(swapOutKey, gomock.Any()).Return(nil).Times(len(gvgs))
			db.EXPECT().UpdateMigrateGVGUnitStatus(gomock.Any(), int(Migrated)).Return(nil).Times(len(gvgs))

			completed := 0
			client.EXPECT().CompleteSwapOut(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, msg *virtualgrouptypes.MsgCompleteSwapOut) (string, error) {
					require.Equal(t, familyID, msg.GetGlobalVirtualGroupFamilyId())
					completed++
					return "", nil
				}).AnyTimes()

			for i, gvg := range gvgs {
				unit := &SPExitGVGExecuteUnit{
					BasicGVGMigrateExecuteUnit: BasicGVGMigrateExecuteUnit{SrcGVG: gvg},
					RedundancyIndex:            piecestore.PrimarySPRedundancyIndex,
					SwapOutKey:                 swapOutKey,
				}
				require.NoError(t, runner.AddNewMigrateGVGUnit(unit))
				require.Zero(t, completed, "completed after %d of %d gvgs", i, len(gvgs))
				require.NoError(t, runner.UpdateMigrateGVGStatus(unit.Key(), Migrated))
			}
			require.Equal(t, 1, completed)
		})
	}
}

// A family swap out is completed although queries for the gvgs of the family fail, as long as one of the tries works.
func TestDestSPTaskRunnerRetriesFamilyQueryBeforeCompletion(t *testing.T) {
	const familyID = uint32(7)
	queryErr := errors.New("chain query failed")
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, FamilyId: familyID}

	for name, tc := range map[string]struct {
		failedQueries int
		completed     int
	}{
		"first query fails":            {failedQueries: 1, completed: 1},
		"only the last query works":    {failedQueries: confirmRetryNumber - 1, completed: 1},
		"all queries fail, no message": {failedQueries: confirmRetryNumber, completed: 0},
	} {
		t.Run(name, func(t *testing.T) {
			noSendAndConfirmBackoff(t)
			ctrl := gomock.NewController(t)
			manager := setup(t)
			db := spdb.NewMockSPDB(ctrl)
			manager.baseApp.SetGfSpDB(db)
			chain := consensus.NewMockConsensus(ctrl)
			manager.baseApp.SetConsensus(chain)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			manager.baseApp.SetGfSpClient(client)

			swapOut := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-2", GlobalVirtualGroupFamilyId: familyID, SuccessorSpId: 1}
			unit := &SPExitGVGExecuteUnit{
				BasicGVGMigrateExecuteUnit: BasicGVGMigrateExecuteUnit{SrcGVG: gvg},
				RedundancyIndex:            piecestore.PrimarySPRedundancyIndex,
				SwapOutKey:                 makeSwapOutKey(swapOut),
			}
			db.EXPECT().InsertSwapOutUnit(gomock.Any()).Return(nil)
			db.EXPECT().InsertMigrateGVGUnit(gomock.Any()).Return(nil)
			db.EXPECT().UpdateSwapOutUnitCompletedGVGList(unit.SwapOutKey, []uint32{gvg.GetId()}).Return(nil)
			db.EXPECT().UpdateMigrateGVGUnitStatus(unit.Key(), int(Migrated)).Return(nil).Times(tc.completed)
			failed := chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), familyID).Return(nil, queryErr).Times(tc.failedQueries)
			chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), familyID).
				Return([]*virtualgrouptypes.GlobalVirtualGroup{gvg}, nil).Times(tc.completed).After(failed)
			client.EXPECT().CompleteSwapOut(gomock.Any(), gomock.Any()).Return("", nil).Times(tc.completed)

			runner := NewDestSPTaskRunner(manager, nil)
			require.NoError(t, runner.AddNewSwapOut(swapOut))
			require.NoError(t, runner.AddNewMigrateGVGUnit(unit))
			err := runner.UpdateMigrateGVGStatus(unit.Key(), Migrated)
			if tc.completed == 0 {
				require.ErrorIs(t, err, queryErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// A gvg that finishes while the other gvgs of its swap out are still being added counts for the completion.
func TestSPExitSchedulerCountsGVGsThatFinishEarly(t *testing.T) {
	const familyID = uint32(7)
	insertErr := errors.New("db insert failed")

	for name, failedInserts := range map[string]int{
		"every gvg finishes as soon as it is added":            0,
		"adding the second gvg fails, the next notice adds it": 1,
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			manager := setup(t)
			db := spdb.NewMockSPDB(ctrl)
			manager.baseApp.SetGfSpDB(db)
			chain := consensus.NewMockConsensus(ctrl)
			manager.baseApp.SetConsensus(chain)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			manager.baseApp.SetGfSpClient(client)

			gvgs := []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: familyID}, {Id: 19, FamilyId: familyID}}
			swapOut := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-2", GlobalVirtualGroupFamilyId: familyID, SuccessorSpId: 1}
			chain.EXPECT().QuerySP(gomock.Any(), "operator-2").Return(&sptypes.StorageProvider{Id: 2}, nil).AnyTimes()
			chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), familyID).Return(gvgs, nil).AnyTimes()

			runner := NewDestSPTaskRunner(manager, nil)
			scheduler := &SPExitScheduler{manager: manager, selfSP: &sptypes.StorageProvider{Id: 1}, taskRunner: runner}
			finish := func(gvgID uint32) error {
				return runner.UpdateMigrateGVGStatus(MakeGVGMigrateKey(gvgID, familyID, piecestore.PrimarySPRedundancyIndex), Migrated)
			}

			db.EXPECT().InsertSwapOutUnit(gomock.Any()).Return(nil)
			db.EXPECT().UpdateSwapOutUnitCompletedGVGList(makeSwapOutKey(swapOut), gomock.Any()).Return(nil).AnyTimes()
			db.EXPECT().UpdateMigrateGVGUnitStatus(gomock.Any(), int(Migrated)).Return(nil).AnyTimes()
			db.EXPECT().InsertMigrateGVGUnit(gomock.Any()).DoAndReturn(func(meta *spdb.MigrateGVGUnitMeta) error {
				if meta.GlobalVirtualGroupID == gvgs[0].GetId() {
					return nil
				}
				if failedInserts > 0 {
					failedInserts--
					return insertErr
				}
				// the first gvg finishes before the second one is added
				return finish(gvgs[0].GetId())
			}).Times(len(gvgs) + failedInserts)
			client.EXPECT().CompleteSwapOut(gomock.Any(), gomock.Any()).Return("", nil).Times(1)
			client.EXPECT().ListSwapOutEventsUntilLatest(gomock.Any(), uint32(2)).Return([]*metadatatypes.ListSwapOutEvents{{
				Events: &virtualgrouptypes.EventSwapOut{StorageProviderId: 2, GlobalVirtualGroupFamilyId: familyID, SuccessorSpId: 1},
			}}, nil).AnyTimes()

			if failedInserts > 0 {
				require.ErrorIs(t, scheduler.AddSwapOutToTaskRunner(swapOut), insertErr)
			}
			require.NoError(t, scheduler.AddSwapOutToTaskRunner(swapOut))
			require.NoError(t, finish(gvgs[1].GetId()))
		})
	}
}

// A swap-out whose send keeps failing is reported, not treated as already on chain.
func TestGetSwapOutApprovalAndSendTxReturnsSendError(t *testing.T) {
	noSendAndConfirmBackoff(t)
	ctrl := gomock.NewController(t)
	manager := setup(t)
	manager.baseApp.SetConsensus(consensus.NewMockConsensus(ctrl))
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)

	destSP := &sptypes.StorageProvider{Endpoint: "https://dest-sp.example"}
	msg := &virtualgrouptypes.MsgSwapOut{StorageProvider: "0xoperator", SuccessorSpId: 2}
	approval := &virtualgrouptypes.MsgSwapOut{StorageProvider: "0xoperator", SuccessorSpId: 2, GlobalVirtualGroupFamilyId: 1}
	client.EXPECT().GetSwapOutApproval(gomock.Any(), destSP.GetEndpoint(), msg).Return(approval, nil)
	sendErr := errors.New("failed to broadcast swap out tx")
	client.EXPECT().SwapOut(gomock.Any(), msg).Return("", sendErr).Times(confirmRetryNumber)

	got, err := GetSwapOutApprovalAndSendTx(manager.baseApp, destSP, msg)

	require.ErrorIs(t, err, sendErr)
	require.Nil(t, got)
}

// The exiting SP sends the swap out that it asked for with the approval of the successor's reply.
func TestGetSwapOutApprovalAndSendTxSendsOwnMessage(t *testing.T) {
	ctrl := gomock.NewController(t)
	manager := setup(t)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)
	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().ConfirmTransaction(gomock.Any(), "hash").Return(&sdktypes.TxResponse{}, nil)
	manager.baseApp.SetConsensus(chain)

	approval := &common.Approval{ExpiredHeight: 100, Sig: []byte("signature")}
	client.EXPECT().GetSwapOutApproval(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtualgrouptypes.MsgSwapOut{
		StorageProvider: "operator-2", GlobalVirtualGroupIds: []uint32{19}, SuccessorSpId: 3, SuccessorSpApproval: approval,
	}, nil)
	want := &virtualgrouptypes.MsgSwapOut{
		StorageProvider: "operator-1", GlobalVirtualGroupIds: []uint32{18}, SuccessorSpId: 2, SuccessorSpApproval: approval,
	}
	client.EXPECT().SwapOut(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, sent *virtualgrouptypes.MsgSwapOut) (string, error) {
			require.Equal(t, want, sent)
			return "hash", nil
		})

	got, err := GetSwapOutApprovalAndSendTx(manager.baseApp, &sptypes.StorageProvider{Id: 2},
		&virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-1", GlobalVirtualGroupIds: []uint32{18}, SuccessorSpId: 2})
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// The successor takes over what its index says that the exiting sp swaps out to it, whatever else the notice contains.
func TestAddSwapOutToTaskRunnerUsesIndex(t *testing.T) {
	const family, srcID, selfID = uint32(7), uint32(1), uint32(2)
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, FamilyId: family, PrimarySpId: srcID, SecondarySpIds: []uint32{3, 4}}
	event := func(successor uint32) *metadatatypes.ListSwapOutEvents {
		return &metadatatypes.ListSwapOutEvents{Events: &virtualgrouptypes.EventSwapOut{
			StorageProviderId: srcID, GlobalVirtualGroupFamilyId: family, SuccessorSpId: successor,
		}}
	}
	completed, cancelled := event(selfID), event(selfID)
	completed.CompleteEvents = &virtualgrouptypes.EventCompleteSwapOut{GlobalVirtualGroupFamilyId: family}
	cancelled.CancelEvents = &virtualgrouptypes.EventCancelSwapOut{GlobalVirtualGroupFamilyId: family}

	for _, tc := range []struct {
		name   string
		events []*metadatatypes.ListSwapOutEvents
		err    error
		added  bool
	}{
		{name: "open", events: []*metadatatypes.ListSwapOutEvents{event(selfID)}, added: true},
		{name: "not in the index yet"},
		{name: "to another sp", events: []*metadatatypes.ListSwapOutEvents{event(5)}},
		{name: "completed", events: []*metadatatypes.ListSwapOutEvents{completed}},
		{name: "cancelled", events: []*metadatatypes.ListSwapOutEvents{cancelled}},
		{name: "failed query", err: errors.New("no index")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			manager := setup(t)
			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().QuerySP(gomock.Any(), "operator-1").Return(&sptypes.StorageProvider{Id: srcID, OperatorAddress: "operator-1"}, nil)
			chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), family).
				Return([]*virtualgrouptypes.GlobalVirtualGroup{gvg}, nil).AnyTimes()
			manager.baseApp.SetConsensus(chain)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().ListSwapOutEventsUntilLatest(gomock.Any(), srcID).Return(tc.events, tc.err).AnyTimes()
			manager.baseApp.SetGfSpClient(client)
			db := spdb.NewMockSPDB(ctrl)
			db.EXPECT().InsertMigrateGVGUnit(gomock.Any()).Return(nil).AnyTimes()
			db.EXPECT().InsertSwapOutUnit(gomock.Any()).Return(nil).AnyTimes()
			manager.baseApp.SetGfSpDB(db)
			scheduler := &SPExitScheduler{
				manager: manager, selfSP: &sptypes.StorageProvider{Id: selfID}, taskRunner: NewDestSPTaskRunner(manager, nil),
			}

			notice := &virtualgrouptypes.MsgSwapOut{
				StorageProvider: "operator-1", GlobalVirtualGroupFamilyId: family, GlobalVirtualGroupIds: []uint32{99}, SuccessorSpId: selfID,
			}
			err := scheduler.AddSwapOutToTaskRunner(notice)
			if !tc.added {
				require.Error(t, err)
				require.Empty(t, scheduler.taskRunner.gvgUnits)
				require.Empty(t, scheduler.taskRunner.swapOutUnitMap)
				return
			}
			require.NoError(t, err)
			require.Len(t, scheduler.taskRunner.gvgUnits, 1)
			require.Equal(t, gvg, scheduler.taskRunner.gvgUnits[0].SrcGVG)
			require.Equal(t, &virtualgrouptypes.MsgSwapOut{
				StorageProvider: "operator-1", GlobalVirtualGroupFamilyId: family, SuccessorSpId: selfID,
			}, scheduler.taskRunner.swapOutUnitMap[makeSwapOutKey(notice)].swapOut)
		})
	}
}

// The swap out of a family without gvgs is completed at the first notice. The index has the completion later.
func TestAddSwapOutToTaskRunnerCompletesAFamilyWithoutGVGs(t *testing.T) {
	noSendAndConfirmBackoff(t)
	s, _, chain, client := newFollowScheduler(t)
	s.taskRunner = NewDestSPTaskRunner(s.manager, nil)
	chain.EXPECT().QuerySP(gomock.Any(), "operator-3").Return(&sptypes.StorageProvider{Id: 3, OperatorAddress: "operator-3"}, nil).AnyTimes()
	chain.EXPECT().ListGlobalVirtualGroupsByFamilyID(gomock.Any(), uint32(7)).Return(nil, nil).AnyTimes()
	client.EXPECT().ListSwapOutEventsUntilLatest(gomock.Any(), uint32(3)).Return([]*metadatatypes.ListSwapOutEvents{
		{Events: &virtualgrouptypes.EventSwapOut{StorageProviderId: 3, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 1}},
	}, nil).AnyTimes()
	family := &virtualgrouptypes.GlobalVirtualGroupFamily{Id: 7, PrimarySpId: 3}
	chain.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(7)).Return(nil, mockErr)
	chain.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(7)).Return(family, nil).AnyTimes()
	notice := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-3", GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 1}

	require.ErrorIs(t, s.AddSwapOutToTaskRunner(notice), mockErr)
	complete := &virtualgrouptypes.MsgCompleteSwapOut{StorageProvider: s.manager.baseApp.OperatorAddress(), GlobalVirtualGroupFamilyId: 7}
	client.EXPECT().CompleteSwapOut(gomock.Any(), complete).Return("", mockErr).Times(confirmRetryNumber)
	require.ErrorIs(t, s.AddSwapOutToTaskRunner(notice), mockErr)
	client.EXPECT().CompleteSwapOut(gomock.Any(), complete).DoAndReturn(
		func(context.Context, *virtualgrouptypes.MsgCompleteSwapOut) (string, error) {
			family.PrimarySpId = 1
			return "", nil
		})
	require.NoError(t, s.AddSwapOutToTaskRunner(notice))
	require.NoError(t, s.AddSwapOutToTaskRunner(notice))
	require.Empty(t, s.taskRunner.swapOutUnitMap)
}

// newFollowScheduler returns the scheduler of sp 1, whose exit loop has reached block 40 and whose swap out loop has
// reached block 30.
func newFollowScheduler(t *testing.T) (*SPExitScheduler, *spdb.MockSPDB, *consensus.MockConsensus, *gfspclient.MockGfSpClientAPI) {
	ctrl := gomock.NewController(t)
	db, chain, client := spdb.NewMockSPDB(ctrl), consensus.NewMockConsensus(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
	manager := setup(t)
	manager.baseApp.SetGfSpDB(db)
	manager.baseApp.SetConsensus(chain)
	manager.baseApp.SetGfSpClient(client)
	return &SPExitScheduler{
		manager: manager, selfSP: &sptypes.StorageProvider{Id: 1, OperatorAddress: "operator-1"},
		lastSubscribedSPExitBlockHeight: 40, lastSubscribedSwapOutBlockHeight: 30,
	}, db, chain, client
}

// The exit of this sp is followed up to the latest block in the index. A block whose exit cannot be planned is asked
// for again.
func TestSPExitSchedulerFollowSPExit(t *testing.T) {
	s, db, chain, client := newFollowScheduler(t)
	started := &metadatatypes.ListSpExitEvents{Event: &virtualgrouptypes.EventStorageProviderExit{StorageProviderId: 1}}
	completed := &metadatatypes.ListSpExitEvents{
		Event: started.Event, CompleteEvent: &virtualgrouptypes.EventCompleteStorageProviderExit{StorageProviderId: 1},
	}

	client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), uint64(41), uint32(1)).Return(nil, uint64(41), mockErr)
	require.ErrorIs(t, s.followSPExit(t.Context()), mockErr)

	client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), uint64(41), uint32(1)).Return(started, uint64(900), nil).Times(3)
	client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(900), uint32(1)).Return(nil, mockErr)
	require.ErrorIs(t, s.followSPExit(t.Context()), mockErr)

	client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(900), uint32(1)).Return(nil, nil).Times(2)
	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return(nil, mockErr)
	require.ErrorIs(t, s.followSPExit(t.Context()), mockErr)
	require.False(t, s.isExiting)
	require.Equal(t, uint64(40), s.lastSubscribedSPExitBlockHeight)

	chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return(nil, nil)
	chain.EXPECT().ListGlobalVirtualGroupFamilies(gomock.Any()).Return(nil, nil)
	db.EXPECT().UpdateSPExitSubscribeProgress(uint64(900)).Return(nil)
	require.NoError(t, s.followSPExit(t.Context()))
	require.True(t, s.isExiting)
	plan := s.swapOutPlan
	require.NotNil(t, plan)

	// the exit is planned once
	client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), uint64(901), uint32(1)).Return(started, uint64(905), nil)
	db.EXPECT().UpdateSPExitSubscribeProgress(uint64(905)).Return(nil)
	require.NoError(t, s.followSPExit(t.Context()))
	require.Same(t, plan, s.swapOutPlan)

	client.EXPECT().ListSpExitEventsUntilLatest(gomock.Any(), uint64(906), uint32(1)).Return(completed, uint64(910), nil)
	db.EXPECT().UpdateSPExitSubscribeProgress(uint64(910)).Return(nil)
	require.NoError(t, s.followSPExit(t.Context()))
	require.True(t, s.isExited)
}

// The completed swap outs are handled up to the block that the exit loop has reached. The last one completes the exit.
func TestSPExitSchedulerFollowSwapOuts(t *testing.T) {
	swapOut := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-1", GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 2}
	events := []*metadatatypes.ListSwapOutEvents{
		{Events: &virtualgrouptypes.EventSwapOut{GlobalVirtualGroupFamilyId: 8}},
		{CompleteEvents: &virtualgrouptypes.EventCompleteSwapOut{GlobalVirtualGroupFamilyId: 9}},
		{CompleteEvents: &virtualgrouptypes.EventCompleteSwapOut{GlobalVirtualGroupFamilyId: 7}},
	}

	t.Run("exiting", func(t *testing.T) {
		noSendAndConfirmBackoff(t)
		s, db, chain, client := newFollowScheduler(t)
		s.isExiting = true
		s.swapOutPlan = NewSrcSPSwapOutPlan(s.manager, s, nil)
		last := &virtualgrouptypes.MsgSwapOut{StorageProvider: "operator-1", GlobalVirtualGroupIds: []uint32{71}, SuccessorSpId: 3}
		for _, planned := range []*virtualgrouptypes.MsgSwapOut{swapOut, last} {
			s.swapOutPlan.swapOutUnitMap[makeSwapOutKey(planned)] = &SwapOutUnit{swapOut: planned}
		}

		client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(40), uint32(1)).Return(nil, mockErr)
		require.ErrorIs(t, s.followSwapOuts(t.Context()), mockErr)

		// one of the two swap outs is open
		client.EXPECT().ListSwapOutEvents(gomock.Any(), uint64(40), uint32(1)).Return(events, nil)
		db.EXPECT().UpdateSwapOutSubscribeProgress(uint64(40)).Return(nil)
		require.NoError(t, s.followSwapOuts(t.Context()))
		require.Equal(t, uint64(40), s.lastSubscribedSwapOutBlockHeight)

		// nothing new
		require.NoError(t, s.followSwapOuts(t.Context()))

		// the transaction that completes the exit is not confirmed at block 41, and is at block 42
		chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).Return(nil, nil).Times(2)
		client.EXPECT().CompleteSPExit(gomock.Any(), &virtualgrouptypes.MsgCompleteStorageProviderExit{
			StorageProvider: s.manager.baseApp.OperatorAddress(),
		}).Return("hash", nil).Times(2)
		confirmed := false
		chain.EXPECT().ConfirmTransaction(gomock.Any(), "hash").DoAndReturn(func(context.Context, string) (*sdktypes.TxResponse, error) {
			if !confirmed {
				return nil, consensus.ErrTxExecutionFailed
			}
			return nil, nil
		}).Times(2)
		// the exit is completed once
		for height := uint64(41); height < 44; height++ {
			confirmed = height > 41
			s.lastSubscribedSPExitBlockHeight = height
			client.EXPECT().ListSwapOutEvents(gomock.Any(), height, uint32(1)).Return([]*metadatatypes.ListSwapOutEvents{{
				Events:         &virtualgrouptypes.EventSwapOut{GlobalVirtualGroupIds: []uint32{71}},
				CompleteEvents: &virtualgrouptypes.EventCompleteSwapOut{GlobalVirtualGroupIds: []uint32{71}},
			}}, nil)
			db.EXPECT().UpdateSwapOutSubscribeProgress(height).Return(nil)
			require.NoError(t, s.followSwapOuts(t.Context()))
			require.Equal(t, confirmed, s.swapOutPlan.exitCompleted)
		}
	})
	t.Run("a family is left out of the plan", func(t *testing.T) {
		noSendAndConfirmBackoff(t)
		s, db, chain, client := newFollowScheduler(t)
		s.isExiting = true
		s.swapOutPlan = NewSrcSPSwapOutPlan(s.manager, s, nil)
		client.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any(), uint32(1)).Return(nil, nil).AnyTimes()
		db.EXPECT().UpdateSwapOutSubscribeProgress(gomock.Any()).Return(nil).AnyTimes()
		var families []*virtualgrouptypes.GlobalVirtualGroupFamily
		var queryErr error
		chain.EXPECT().ListVirtualGroupFamilies(gomock.Any(), uint32(1)).DoAndReturn(
			func(context.Context, uint32) ([]*virtualgrouptypes.GlobalVirtualGroupFamily, error) {
				return families, queryErr
			}).AnyTimes()
		nextBlock := func() {
			s.lastSubscribedSPExitBlockHeight++
			require.NoError(t, s.followSwapOuts(t.Context()))
		}

		families = []*virtualgrouptypes.GlobalVirtualGroupFamily{{Id: 5, PrimarySpId: 1}}
		nextBlock()
		families, queryErr = nil, mockErr
		nextBlock()

		// another sp has taken the family over
		queryErr = nil
		client.EXPECT().CompleteSPExit(gomock.Any(), gomock.Any()).Return("", mockErr).Times(confirmRetryNumber)
		nextBlock()
		client.EXPECT().CompleteSPExit(gomock.Any(), gomock.Any()).Return("", nil)
		nextBlock()
		nextBlock()
	})
	t.Run("not exiting", func(t *testing.T) {
		s, db, _, client := newFollowScheduler(t)
		client.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any(), gomock.Any()).Return(events, nil).AnyTimes()
		db.EXPECT().UpdateSwapOutSubscribeProgress(uint64(40)).Return(nil)
		require.NoError(t, s.followSwapOuts(t.Context()))
	})
}
