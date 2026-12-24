package manager

import (
	"context"
	"errors"
	"testing"

	sdktypes "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"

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

	db := spdb.NewMockSPDB(ctrl)
	manager.baseApp.SetGfSpDB(db)

	virtualGroupManager := vgmgr.NewMockVirtualGroupManager(ctrl)
	manager.virtualGroupManager = virtualGroupManager

	selfSP := &sptypes.StorageProvider{
		Id:              1,
		OperatorAddress: "operator-1",
	}
	destSP := &sptypes.StorageProvider{Id: 9}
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

	virtualGroupManager.EXPECT().PickSPByFilter(gomock.Any()).Return(destSP, nil)

	expectedSwapOut := &virtualgrouptypes.MsgSwapOut{
		StorageProvider:            selfSP.GetOperatorAddress(),
		GlobalVirtualGroupFamilyId: 0,
		GlobalVirtualGroupIds:      []uint32{secondaryGVG.GetId()},
		SuccessorSpId:              destSP.GetId(),
	}
	db.EXPECT().QuerySwapOutUnitInSrcSP(makeSwapOutKey(expectedSwapOut)).Return(&spdb.SwapOutMeta{
		SwapOutMsg: expectedSwapOut,
	}, nil)
	db.EXPECT().InsertSwapOutUnit(gomock.Any()).Return(nil)

	scheduler := &SPExitScheduler{
		manager: manager,
		selfSP:  selfSP,
	}

	plan, err := scheduler.produceSwapOutPlan(true)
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
	manager.baseApp.SetGfSpClient(gfspclient.NewMockGfSpClientAPI(ctrl))
	db := spdb.NewMockSPDB(ctrl)
	manager.baseApp.SetGfSpDB(db)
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
		{Id: 1, Status: sptypes.STATUS_GRACEFUL_EXITING}, {Id: 2}, {Id: 3}, {Id: 8}, {Id: 9},
		{Id: 10, Status: sptypes.STATUS_GRACEFUL_EXITING}, {Id: 11, Status: sptypes.STATUS_FORCED_EXITING},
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
	sent := map[string]*virtualgrouptypes.MsgSwapOut{
		makeSwapOutKey(familySwapOut):    familySwapOut,
		makeSwapOutKey(secondarySwapOut): secondarySwapOut,
	}
	db.EXPECT().QuerySwapOutUnitInSrcSP(gomock.Any()).DoAndReturn(func(key string) (*spdb.SwapOutMeta, error) {
		if msg, ok := sent[key]; ok {
			return &spdb.SwapOutMeta{SwapOutMsg: msg}, nil
		}
		return nil, nil
	}).AnyTimes()
	db.EXPECT().InsertSwapOutUnit(gomock.Any()).Return(nil).Times(2)

	scheduler := &SPExitScheduler{manager: manager, selfSP: selfSP}
	plan, err := scheduler.produceSwapOutPlan(true)
	require.NoError(t, err)

	keys := make([]string, 0, len(plan.swapOutUnitMap))
	for key := range plan.swapOutUnitMap {
		keys = append(keys, key)
	}
	require.ElementsMatch(t, []string{makeSwapOutKey(familySwapOut), makeSwapOutKey(secondarySwapOut)}, keys)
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
