package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/util"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

const (
	swapOutFamilyKeyPrefix  = "familyID-"
	swapOutGVGListKeyPrefix = "gvgIDList-"
	printLogPerN            = 100
	confirmRetryNumber      = 3
	backoffSecondInterval   = 10
)

func makeSwapOutKey(swapOut *virtualgrouptypes.MsgSwapOut) string {
	if swapOut.GetGlobalVirtualGroupFamilyId() != 0 {
		return swapOutFamilyKeyPrefix + util.Uint32ToString(swapOut.GetGlobalVirtualGroupFamilyId())
	} else {
		return swapOutGVGListKeyPrefix + util.Uint32SliceToString(swapOut.GetGlobalVirtualGroupIds())
	}
}

func makeEventSwapOutKey(swapOut *virtualgrouptypes.EventCompleteSwapOut) string {
	if swapOut.GetGlobalVirtualGroupFamilyId() != 0 {
		return swapOutFamilyKeyPrefix + util.Uint32ToString(swapOut.GetGlobalVirtualGroupFamilyId())
	} else {
		return swapOutGVGListKeyPrefix + util.Uint32SliceToString(swapOut.GetGlobalVirtualGroupIds())
	}
}

var _ vgmgr.SPPickFilter = &PickDestSPFilter{}

// PickDestSPFilter is used to pick sp id which is not in excluded sp ids,
// which is used by src sp to pick dest sp.
type PickDestSPFilter struct {
	excludedSPIDs []uint32
}

// NewPickDestSPFilterWithSlice returns a PickDestSPFilter instance.
func NewPickDestSPFilterWithSlice(s []uint32) *PickDestSPFilter {
	return &PickDestSPFilter{excludedSPIDs: s}
}

// Check returns true when candidate sp meets the check condition.
func (f *PickDestSPFilter) Check(spID uint32) bool {
	for _, v := range f.excludedSPIDs {
		if v == spID {
			return false
		}
	}
	return true
}

// SPExitScheduler is used to manage and schedule sp exit process.
type SPExitScheduler struct {
	manager *ManageModular
	selfSP  *sptypes.StorageProvider

	// sp exit workflow src sp.
	// manage subscribe progress and swap out plan.
	lastSubscribedSPExitBlockHeight  uint64
	lastSubscribedSwapOutBlockHeight uint64
	isExiting                        bool
	isExited                         bool
	swapOutPlan                      *SrcSPSwapOutPlan // swap out unit

	// sp exit workflow dest sp.
	// manage specific gvg execution tasks and swap out status.
	taskRunner *DestSPTaskRunner // gvg migrate unit
}

// NewSPExitScheduler returns a sp exit scheduler instance.
func NewSPExitScheduler(manager *ManageModular) (*SPExitScheduler, error) {
	var err error
	spExitScheduler := &SPExitScheduler{}
	if err = spExitScheduler.Init(manager); err != nil {
		return nil, err
	}
	if err = spExitScheduler.Start(); err != nil {
		return nil, err
	}
	return spExitScheduler, nil
}

// Init is used to load db subscribe progress and migrate progress.
func (s *SPExitScheduler) Init(m *ManageModular) error {
	var (
		err error
		sp  *sptypes.StorageProvider
	)
	s.manager = m
	if sp, err = s.manager.baseApp.Consensus().QuerySP(context.Background(), s.manager.baseApp.OperatorAddress()); err != nil {
		log.Errorw("failed to init sp exit scheduler due to query sp error",
			"operator_address", s.manager.baseApp.OperatorAddress(), "error", err)
		return err
	}
	s.selfSP = sp
	if s.lastSubscribedSPExitBlockHeight, err = s.manager.baseApp.GfSpDB().QuerySPExitSubscribeProgress(); err != nil {
		log.Errorw("failed to init sp exit scheduler due to init subscribe sp exit progress", "error", err)
		return err
	}
	if s.lastSubscribedSwapOutBlockHeight, err = s.manager.baseApp.GfSpDB().QuerySwapOutSubscribeProgress(); err != nil {
		log.Errorw("failed to init sp exit scheduler due to init subscribe swap out progress", "error", err)
		return err
	}
	s.taskRunner = NewDestSPTaskRunner(s.manager, s.manager.virtualGroupManager)
	if err = s.taskRunner.LoadFromDB(); err != nil {
		log.Errorw("failed to load task runner db", "error", err)
		return err
	}
	log.Infow("succeed to init sp exit scheduler",
		"last_subscribed_sp_exit_block_height", s.lastSubscribedSPExitBlockHeight,
		"last_subscribed_swap_out_block_height", s.lastSubscribedSwapOutBlockHeight,
		"dest_sp_task_runner", s.taskRunner)
	return nil
}

// Start function is used to subscribe sp exit event from metadata and produces a gvg migrate plan.
func (s *SPExitScheduler) Start() error {
	if err := s.taskRunner.Start(); err != nil {
		return err
	}
	go s.subscribeEvents()
	return nil
}

// UpdateMigrateProgress is used to update migrate status from task executor.
func (s *SPExitScheduler) UpdateMigrateProgress(task task.MigrateGVGTask) error {
	var (
		err        error
		migrateKey string
	)
	log.Infow("update migrate gvg progress", "gvg_id", task.GetSrcGvg().GetId(), "family_id", task.GetSrcGvg().GetFamilyId(),
		"finished", task.GetFinished(), "redundancy_idx", task.GetRedundancyIdx(), "last_migrated_object_id", task.GetLastMigratedObjectID())
	migrateKey = MakeGVGMigrateKey(task.GetSrcGvg().GetId(), task.GetSrcGvg().GetFamilyId(), task.GetRedundancyIdx())
	if err = s.taskRunner.UpdateMigrateGVGLastMigratedObjectID(migrateKey, task.GetLastMigratedObjectID()); err != nil {
		return err
	}
	if task.GetFinished() {
		err = s.taskRunner.UpdateMigrateGVGStatus(migrateKey, Migrated)
	}
	return err
}

// ListSPExitPlan is used to query sp exit status.
func (s *SPExitScheduler) ListSPExitPlan() (*gfspserver.GfSpQuerySpExitResponse, error) {
	res := &gfspserver.GfSpQuerySpExitResponse{}
	// src sp swap out plan
	if s.swapOutPlan != nil {
		s.swapOutPlan.swapOutUnitMapMutex.Lock()
		defer s.swapOutPlan.swapOutUnitMapMutex.Unlock()
		swapOutSrcUnitMap := make(map[string]*gfspserver.SwapOutUnit)

		for _, unit := range s.swapOutPlan.swapOutUnitMap {
			swapOutKey := makeSwapOutKey(unit.swapOut)
			swapOutUnit := &gfspserver.SwapOutUnit{
				SwapOutKey:    swapOutKey,
				SuccessorSpId: unit.swapOut.SuccessorSpId,
				Status:        int32(Migrating),
			}
			swapOutSrcUnitMap[swapOutKey] = swapOutUnit
		}
		for _, unit := range s.swapOutPlan.completedSwapOut {
			swapOutKey := makeSwapOutKey(unit.swapOut)
			swapOutSrcUnitMap[swapOutKey].Status = int32(Migrated)
		}

		for _, swapOut := range swapOutSrcUnitMap {
			res.SwapOutSrc = append(res.SwapOutSrc, swapOut)
		}
	}

	// dest sp
	if s.taskRunner != nil {
		s.taskRunner.mutex.Lock()
		defer s.taskRunner.mutex.Unlock()
		swapOutUnitMap := make(map[string]*gfspserver.SwapOutUnit)

		for _, unit := range s.taskRunner.swapOutUnitMap {
			swapOutKey := makeSwapOutKey(unit.swapOut)
			swapOutUnit := &gfspserver.SwapOutUnit{
				SuccessorSpId: unit.swapOut.SuccessorSpId,
				SwapOutKey:    swapOutKey,
			}

			swapOutUnitMap[swapOutKey] = swapOutUnit
		}

		// scan gvg
		for _, gvgUnit := range s.taskRunner.gvgUnits {
			gvg := &gfspserver.GfSpMigrateGVG{
				LastMigratedObjectId: gvgUnit.LastMigratedObjectID,
				Status:               int32(gvgUnit.MigrateStatus),
				SrcGvgId:             gvgUnit.SrcGVG.GetId(),
			}
			swapOutKey := gvgUnit.SwapOutKey
			swapOutUnitMap[swapOutKey].GvgTask = append(swapOutUnitMap[swapOutKey].GvgTask, gvg)
		}

		for _, swapOut := range swapOutUnitMap {
			res.SwapOutDest = append(res.SwapOutDest, swapOut)
		}

		res.SelfSpId = s.selfSP.GetId()
	}

	log.Debugw("succeed to query sp exit", "response", res)
	return res, nil
}

// openSwapOuts returns the swap outs of srcSP that are neither completed nor cancelled, by their keys.
func openSwapOuts(srcSP *sptypes.StorageProvider, events []*metadatatypes.ListSwapOutEvents) map[string]*virtualgrouptypes.MsgSwapOut {
	open := make(map[string]*virtualgrouptypes.MsgSwapOut)
	for _, e := range events {
		if e.GetEvents() == nil || e.GetCompleteEvents() != nil || e.GetCancelEvents() != nil {
			continue
		}
		swapOut := &virtualgrouptypes.MsgSwapOut{
			StorageProvider:            srcSP.GetOperatorAddress(),
			GlobalVirtualGroupFamilyId: e.GetEvents().GetGlobalVirtualGroupFamilyId(),
			GlobalVirtualGroupIds:      e.GetEvents().GetGlobalVirtualGroupIds(),
			SuccessorSpId:              e.GetEvents().GetSuccessorSpId(),
		}
		open[makeSwapOutKey(swapOut)] = swapOut
	}
	return open
}

// getOpenSwapOut returns the swap out with this key that srcSP has sent to the chain for this sp and that is neither
// completed nor cancelled, built from the events in the index of this sp.
func (s *SPExitScheduler) getOpenSwapOut(srcSP *sptypes.StorageProvider, key string) (*virtualgrouptypes.MsgSwapOut, error) {
	events, err := s.manager.baseApp.GfSpClient().ListSwapOutEventsUntilLatest(context.Background(), srcSP.GetId())
	if err != nil {
		return nil, err
	}
	if swapOut := openSwapOuts(srcSP, events)[key]; swapOut.GetSuccessorSpId() == s.selfSP.GetId() {
		return swapOut, nil
	}
	return nil, fmt.Errorf("the index has no open swap out %s from sp %d to this sp", key, srcSP.GetId())
}

// AddSwapOutToTaskRunner adds the swap out that src sp gives notice of to the task runner, as the index of this sp has it.
func (s *SPExitScheduler) AddSwapOutToTaskRunner(notice *virtualgrouptypes.MsgSwapOut) error {
	var (
		err             error
		srcSP           *sptypes.StorageProvider
		swapOut         *virtualgrouptypes.MsgSwapOut
		swapOutFamilyID uint32
		gvgList         []*virtualgrouptypes.GlobalVirtualGroup
	)
	if srcSP, err = s.manager.baseApp.Consensus().QuerySP(context.Background(), notice.GetStorageProvider()); err != nil {
		log.Errorw("failed to add swap out to task runner", "error", err)
		return err
	}
	if swapOut, err = s.getOpenSwapOut(srcSP, makeSwapOutKey(notice)); err != nil {
		log.Errorw("failed to find the swap out of a notice", "swap_out", notice, "error", err)
		return err
	}
	swapOutFamilyID = swapOut.GetGlobalVirtualGroupFamilyId()
	gvgList = make([]*virtualgrouptypes.GlobalVirtualGroup, 0)

	if swapOutFamilyID != 0 {
		if gvgList, err = s.manager.baseApp.Consensus().ListGlobalVirtualGroupsByFamilyID(context.Background(), swapOutFamilyID); err != nil {
			log.Errorw("failed to add swap out to task runner due to list virtual groups by family id",
				"src_sp_id", srcSP.GetId(), "family_id", swapOutFamilyID, "error", err)
			return err
		}
		if len(gvgList) == 0 {
			family, queryErr := s.manager.baseApp.Consensus().QueryVirtualGroupFamily(context.Background(), swapOutFamilyID)
			if queryErr != nil {
				log.Errorw("failed to query the family of a swap out", "family_id", swapOutFamilyID, "error", queryErr)
				return queryErr
			}
			if family.GetPrimarySpId() == s.selfSP.GetId() {
				return nil // the index does not have the completion yet
			}
			msg := &virtualgrouptypes.MsgCompleteSwapOut{
				StorageProvider:            s.manager.baseApp.OperatorAddress(),
				GlobalVirtualGroupFamilyId: swapOutFamilyID,
			}
			if err = SendAndConfirmCompleteSwapOutTx(s.manager.baseApp, msg); err != nil {
				log.Errorw("failed to send complete swap out", "family_id", swapOutFamilyID, "error", err)
				return err
			}
			log.Infow("completed the swap out of a family without gvgs", "swap_out", msg)
			return nil
		}
	} else {
		var gvg *virtualgrouptypes.GlobalVirtualGroup
		for _, gvgID := range swapOut.GetGlobalVirtualGroupIds() {
			if gvg, err = s.manager.baseApp.Consensus().QueryGlobalVirtualGroup(context.Background(), gvgID); err != nil {
				log.Errorw("failed to add swap out to task runner due to query gvg", "gvg_id", gvgID, "error", err)
				return err
			}
			gvgList = append(gvgList, gvg)
		}
	}

	// added before its gvgs, which can finish as soon as they are added
	if err = s.taskRunner.AddNewSwapOut(swapOut); err != nil {
		log.Errorw("failed to add swap out to task runner", "swap_out", swapOut, "error", err)
		return err
	}
	for _, gvg := range gvgList {
		redundancyIndex, _ := util.GetSecondarySPIndexFromGVG(gvg, srcSP.GetId())
		gUnit := &SPExitGVGExecuteUnit{}
		gUnit.SrcGVG = gvg
		gUnit.RedundancyIndex = redundancyIndex
		gUnit.SwapOutKey = makeSwapOutKey(swapOut)
		gUnit.SrcSP = srcSP
		gUnit.DestSP = s.selfSP
		gUnit.MigrateStatus = WaitForMigrate
		if err = s.taskRunner.AddNewMigrateGVGUnit(gUnit); err != nil {
			log.Errorw("failed to add swap out to task runner", "gvg_unit", gUnit, "error", err)
			return err
		}
		log.Infow("succeed to add gvg unit to task runner", "gvg_unit", gUnit)
	}
	return nil
}

func (s *SPExitScheduler) subscribeEvents() {
	follow := func(name string, intervalMillisecond uint, handle func(context.Context) error, block *uint64) {
		ticker := time.NewTicker(time.Duration(intervalMillisecond) * time.Millisecond)
		defer ticker.Stop()

		failed := 0
		for range ticker.C {
			if err := handle(context.Background()); err != nil {
				if failed%printLogPerN == 0 {
					log.Errorw("failed to handle sp exit events", "subscriber", name, "last_subscribed_block_height", *block, "error", err)
				}
				failed++
			}
		}
	}
	go follow("sp exit", s.manager.subscribeSPExitEventInterval, s.followSPExit, &s.lastSubscribedSPExitBlockHeight)
	go follow("swap out", s.manager.subscribeSwapOutEventInterval, s.followSwapOuts, &s.lastSubscribedSwapOutBlockHeight)
}

// followSPExit handles the exit events of this sp up to the latest block in the index. After an error the next call
// starts at the same block.
func (s *SPExitScheduler) followSPExit(ctx context.Context) error {
	events, lastBlock, err := s.manager.baseApp.GfSpClient().ListSpExitEventsUntilLatest(ctx, s.lastSubscribedSPExitBlockHeight+1, s.selfSP.GetId())
	if err != nil {
		return err
	}
	if events.GetCompleteEvent() != nil {
		s.isExited = true
	} else if events.GetEvent() != nil && !s.isExiting && !s.isExited {
		log.CtxInfow(ctx, "sp exit has started", "sp_exit_event", events.GetEvent(), "last_block", lastBlock)
		plan, planErr := s.produceSwapOutPlan(ctx, lastBlock)
		if planErr != nil {
			return fmt.Errorf("failed to produce sp exit execute plan: %w", planErr)
		}
		if err = plan.Start(); err != nil {
			return fmt.Errorf("failed to start sp exit execute plan: %w", err)
		}
		s.swapOutPlan = plan
		s.isExiting = true
	}
	s.lastSubscribedSPExitBlockHeight = lastBlock
	return s.manager.baseApp.GfSpDB().UpdateSPExitSubscribeProgress(lastBlock)
}

// followSwapOuts handles the completed swap outs of this sp up to the block that followSPExit has reached. A block before
// the first one of the plan is passed over: the list of a later block has every swap out with its end.
func (s *SPExitScheduler) followSwapOuts(ctx context.Context) error {
	lastBlock := s.lastSubscribedSPExitBlockHeight
	if s.lastSubscribedSwapOutBlockHeight >= lastBlock {
		return nil
	}
	// a swap out of an sp that is not exiting belongs to no plan
	if s.swapOutPlan != nil && !s.isExited && lastBlock >= s.swapOutPlan.firstBlock {
		events, err := s.manager.baseApp.GfSpClient().ListSwapOutEvents(ctx, lastBlock, s.selfSP.GetId())
		if err != nil {
			return err
		}
		for _, event := range events {
			if event.GetCompleteEvents() != nil {
				s.swapOutPlan.addCompleted(event.GetCompleteEvents())
			}
		}
		if err = s.swapOutPlan.completeSPExit(ctx, s.selfSP.GetId()); err != nil {
			log.CtxWarnw(ctx, "failed to complete the sp exit, try again at the next block", "last_block", lastBlock, "error", err)
		}
	}
	s.lastSubscribedSwapOutBlockHeight = lastBlock
	return s.manager.baseApp.GfSpDB().UpdateSwapOutSubscribeProgress(lastBlock)
}

// produceSwapOutPlan plans the exit with the swap outs that the index has as open at lastBlock. It picks a successor for
// each other family and gvg of this sp, and sends these swap outs when each has one.
func (s *SPExitScheduler) produceSwapOutPlan(ctx context.Context, lastBlock uint64) (*SrcSPSwapOutPlan, error) {
	var (
		vgfList          []*virtualgrouptypes.GlobalVirtualGroupFamily
		secondaryGVGList []*virtualgrouptypes.GlobalVirtualGroup
		plan             *SrcSPSwapOutPlan
	)

	events, err := s.manager.baseApp.GfSpClient().ListSwapOutEvents(ctx, lastBlock, s.selfSP.GetId())
	if err != nil {
		return nil, fmt.Errorf("failed to list the swap outs of this sp: %w", err)
	}
	open := openSwapOuts(s.selfSP, events)
	if vgfList, err = s.manager.baseApp.Consensus().ListVirtualGroupFamilies(ctx, s.selfSP.GetId()); err != nil {
		log.Errorw("failed to list virtual group family", "error", err)
		return plan, err
	}
	plan = NewSrcSPSwapOutPlan(s.manager, s, s.manager.virtualGroupManager)
	for _, f := range vgfList {
		log.Infow("list sp vgf", "family_info", f)
		if plan.addOpen(open, &virtualgrouptypes.MsgSwapOut{GlobalVirtualGroupFamilyId: f.GetId()}) {
			continue
		}
		conflictChecker := NewFamilyConflictChecker(f, plan, s.selfSP)
		swapOutUnits, getFamilySwapOutErr := conflictChecker.GenerateSwapOutUnits()
		if getFamilySwapOutErr != nil {
			log.Errorw("failed to produce swap out plan", "error", getFamilySwapOutErr)
			return nil, getFamilySwapOutErr
		}
		for _, sUnit := range swapOutUnits {
			plan.swapOutUnitMap[makeSwapOutKey(sUnit.swapOut)] = sUnit
		}
	}
	if secondaryGVGList, err = s.listSecondaryGVGsFromChain(); err != nil {
		log.Errorw("failed to list secondary virtual group from chain", "error", err)
		return plan, err
	}
	for _, g := range secondaryGVGList {
		log.Infow("list sp secondary gvg", "gvg_info", g)
		if plan.addOpen(open, &virtualgrouptypes.MsgSwapOut{GlobalVirtualGroupIds: []uint32{g.GetId()}}) {
			continue
		}
		var destSecondarySP *sptypes.StorageProvider
		excludedSPList := make([]uint32, 0)
		excludedSPList = append(excludedSPList, g.GetPrimarySpId())
		excludedSPList = append(excludedSPList, g.GetSecondarySpIds()...)
		if destSecondarySP, err = plan.virtualGroupManager.PickSPByFilter(NewPickDestSPFilterWithSlice(excludedSPList)); err != nil {
			log.Errorw("failed to start migrate execute plan due to get secondary dest sp", "gvg_unit", g, "error", err)
			return plan, err
		}

		swapOut := &virtualgrouptypes.MsgSwapOut{
			StorageProvider:            s.selfSP.GetOperatorAddress(),
			GlobalVirtualGroupFamilyId: 0,
			GlobalVirtualGroupIds:      []uint32{g.GetId()},
			SuccessorSpId:              destSecondarySP.GetId(),
		}
		plan.swapOutUnitMap[makeSwapOutKey(swapOut)] = &SwapOutUnit{swapOut: swapOut, destSP: destSecondarySP}
	}
	plan.firstBlock = lastBlock
	// nothing is sent before each swap out has a successor
	sent := false
	for key, unit := range plan.swapOutUnitMap {
		if unit.destSP == nil {
			continue
		}
		if err = s.sendSwapOut(ctx, key, unit); err != nil {
			return nil, err
		}
		sent = true
	}
	if sent {
		height, heightErr := s.manager.baseApp.Consensus().CurrentHeight(ctx)
		if heightErr != nil {
			return nil, heightErr
		}
		plan.firstBlock = max(lastBlock, height+1)
	}

	log.Infow("succeed to produce swap out plan")
	return plan, nil
}

// sendSwapOut asks the successor of a swap out for its approval and sends the swap out to the chain. When the chain has
// one with this key already, the plan takes it from the index.
func (s *SPExitScheduler) sendSwapOut(ctx context.Context, key string, unit *SwapOutUnit) error {
	swapOut, err := GetSwapOutApprovalAndSendTx(s.manager.baseApp, unit.destSP, unit.swapOut)
	if err == nil {
		unit.swapOut = swapOut
		return nil
	}
	if !errors.Is(err, errSwapOutExists) {
		return err
	}
	height, err := s.manager.baseApp.Consensus().CurrentHeight(ctx)
	if err != nil {
		return err
	}
	events, err := s.listSwapOutsWithRetry(ctx, height+1)
	if err != nil {
		return err
	}
	if sent, found := openSwapOuts(s.selfSP, events)[key]; found {
		unit.swapOut = sent
		return nil
	}
	// the exit goes on with its other swap outs
	log.CtxErrorw(ctx, "the chain has a swap out that this sp has not sent", "swap_out_key", key, "height", height)
	return nil
}

// listSwapOutsWithRetry lists the swap outs of this sp up to a block that the index may not have reached yet.
func (s *SPExitScheduler) listSwapOutsWithRetry(ctx context.Context, height uint64) (events []*metadatatypes.ListSwapOutEvents, err error) {
	for i := 0; i < confirmRetryNumber; i++ {
		time.Sleep(sendAndConfirmBackoff(i))
		if events, err = s.manager.baseApp.GfSpClient().ListSwapOutEvents(ctx, height, s.selfSP.GetId()); err == nil {
			return events, nil
		}
		log.CtxErrorw(ctx, "failed to list the swap outs of this sp", "height", height, "error", err)
	}
	return nil, err
}

func (s *SPExitScheduler) listSecondaryGVGsFromChain() ([]*virtualgrouptypes.GlobalVirtualGroup, error) {
	var (
		err               error
		secondaryGVGMap   = make(map[uint32]*virtualgrouptypes.GlobalVirtualGroup)
		secondaryGVGList  = make([]*virtualgrouptypes.GlobalVirtualGroup, 0)
		primaryFamilyList []*virtualgrouptypes.GlobalVirtualGroupFamily
	)

	if primaryFamilyList, err = s.manager.baseApp.Consensus().ListGlobalVirtualGroupFamilies(context.Background()); err != nil {
		return nil, err
	}

	for _, family := range primaryFamilyList {
		if family == nil || family.GetPrimarySpId() == s.selfSP.GetId() {
			continue
		}

		familyGVGs, listErr := s.manager.baseApp.Consensus().ListGlobalVirtualGroupsByFamilyID(context.Background(), family.GetId())
		if listErr != nil {
			return nil, listErr
		}

		for _, gvg := range familyGVGs {
			if _, getIndexErr := util.GetSecondarySPIndexFromGVG(gvg, s.selfSP.GetId()); getIndexErr == nil {
				secondaryGVGMap[gvg.GetId()] = gvg
			}
		}
	}

	for _, gvg := range secondaryGVGMap {
		secondaryGVGList = append(secondaryGVGList, gvg)
	}
	return secondaryGVGList, nil
}

// SwapOutUnit is used by swap out plan and task runner.
type SwapOutUnit struct {
	swapOut *virtualgrouptypes.MsgSwapOut // is used by srd/dest sp.
	destSP  *sptypes.StorageProvider      // is set for a swap out that the src sp has to send.

	// check completed swap out's gvg, and send tx
	completedGVGMutex sync.RWMutex
	completedGVG      map[uint32]*SPExitGVGExecuteUnit // is used by dest sp.
}

// CheckAndSendCompleteSwapOutTx check whether complete swap out's gvg, if all finish, send tx to chain.
func (s *SwapOutUnit) CheckAndSendCompleteSwapOutTx(gUnit *SPExitGVGExecuteUnit, runner *DestSPTaskRunner) error {
	s.completedGVGMutex.Lock()
	defer s.completedGVGMutex.Unlock()
	s.completedGVG[gUnit.SrcGVG.GetId()] = gUnit

	hasCompletedGVGList := make([]uint32, 0)
	for completedGVGID := range s.completedGVG {
		hasCompletedGVGList = append(hasCompletedGVGList, completedGVGID)
	}

	if err := runner.manager.baseApp.GfSpDB().UpdateSwapOutUnitCompletedGVGList(gUnit.SwapOutKey, hasCompletedGVGList); err != nil {
		log.Errorw("failed to update swap out completed gvg list", "swap_out_key", gUnit.SwapOutKey, "error", err)
		return err
	}

	needCompleted := make([]uint32, 0)
	if s.swapOut.GetGlobalVirtualGroupFamilyId() != virtualgrouptypes.NoSpecifiedFamilyID {
		familyGVGs, err := listFamilyGVGsWithRetry(runner.manager.baseApp.Consensus(), s.swapOut.GetGlobalVirtualGroupFamilyId())
		if err != nil {
			return err
		}
		for _, g := range familyGVGs {
			needCompleted = append(needCompleted, g.GetId())
		}
	} else {
		needCompleted = append(needCompleted, s.swapOut.GetGlobalVirtualGroupIds()...)
	}

	for _, gvgID := range needCompleted {
		if _, found := s.completedGVG[gvgID]; !found { // not completed
			log.Infow("swap out gvgs are not all completed", "swap_out_key", gUnit.SwapOutKey, "not_completed_gvg", gvgID)
			return nil
		}
	}

	// all gvg are completed
	msg := &virtualgrouptypes.MsgCompleteSwapOut{
		StorageProvider:            runner.manager.baseApp.OperatorAddress(),
		GlobalVirtualGroupFamilyId: s.swapOut.GetGlobalVirtualGroupFamilyId(),
		GlobalVirtualGroupIds:      s.swapOut.GetGlobalVirtualGroupIds(),
	}
	err := SendAndConfirmCompleteSwapOutTx(runner.manager.baseApp, msg)
	log.Infow("send complete swap out tx", "complete_swap_out", msg, "error", err)
	return err
}

// listFamilyGVGsWithRetry returns the gvgs that a family has on chain. A failed query is tried as often as a tx.
func listFamilyGVGsWithRetry(chainClient consensus.Consensus, familyID uint32) (gvgs []*virtualgrouptypes.GlobalVirtualGroup, err error) {
	for i := 0; i < confirmRetryNumber; i++ {
		time.Sleep(sendAndConfirmBackoff(i))
		if gvgs, err = chainClient.ListGlobalVirtualGroupsByFamilyID(context.Background(), familyID); err == nil {
			return gvgs, nil
		}
		log.Errorw("failed to query family gvg", "family_id", familyID, "error", err)
	}
	return nil, err
}

// SrcSPSwapOutPlan is used to record the execution of swap out.
type SrcSPSwapOutPlan struct {
	manager             *ManageModular
	scheduler           *SPExitScheduler
	virtualGroupManager vgmgr.VirtualGroupManager

	// src sp swap unit plan.
	swapOutUnitMapMutex sync.RWMutex
	swapOutUnitMap      map[string]*SwapOutUnit
	completedSwapOut    map[string]*SwapOutUnit
	// firstBlock is the first block that has all swap outs of the plan. The end of a swap out in a block before it can
	// belong to an earlier swap out of the same family or gvg.
	firstBlock uint64

	exitCompleted bool // is used by the swap out loop only.
}

// NewSrcSPSwapOutPlan returns a src sp swap out plan.
func NewSrcSPSwapOutPlan(m *ManageModular, s *SPExitScheduler, v vgmgr.VirtualGroupManager) *SrcSPSwapOutPlan {
	return &SrcSPSwapOutPlan{
		manager:             m,
		scheduler:           s,
		virtualGroupManager: v,
		swapOutUnitMap:      make(map[string]*SwapOutUnit),
		completedSwapOut:    make(map[string]*SwapOutUnit),
	}
}

// addCompleted records the end of a swap out. A swap out that isn't in the plan ended before the plan was built.
func (plan *SrcSPSwapOutPlan) addCompleted(event *virtualgrouptypes.EventCompleteSwapOut) {
	plan.swapOutUnitMapMutex.Lock()
	defer plan.swapOutUnitMapMutex.Unlock()

	key := makeEventSwapOutKey(event)
	if unit, found := plan.swapOutUnitMap[key]; found {
		plan.completedSwapOut[key] = unit
	}
}

// openSwapOuts returns the number of swap outs of the plan that have not ended.
func (plan *SrcSPSwapOutPlan) openSwapOuts() int {
	plan.swapOutUnitMapMutex.RLock()
	defer plan.swapOutUnitMapMutex.RUnlock()
	return len(plan.swapOutUnitMap) - len(plan.completedSwapOut)
}

// completeSPExit ends the exit when all swap outs of the plan have ended and this sp is the primary of no family: another
// sp takes over a family that the plan leaves out with a swap in.
func (plan *SrcSPSwapOutPlan) completeSPExit(ctx context.Context, selfSPID uint32) error {
	if plan.exitCompleted {
		return nil
	}
	if open := plan.openSwapOuts(); open > 0 {
		log.CtxInfow(ctx, "the exit waits for its swap outs", "open_swap_outs", open)
		return nil
	}
	families, err := plan.manager.baseApp.Consensus().ListVirtualGroupFamilies(ctx, selfSPID)
	if err != nil {
		return err
	}
	if len(families) > 0 {
		log.CtxInfow(ctx, "the exit waits for the swap in of its families", "families", len(families))
		return nil
	}
	msg := &virtualgrouptypes.MsgCompleteStorageProviderExit{StorageProvider: plan.manager.baseApp.OperatorAddress()}
	if err = SendAndConfirmCompleteSPExitTx(plan.manager.baseApp, msg); err != nil {
		return err
	}
	plan.exitCompleted = true
	log.CtxInfow(ctx, "succeed to complete the sp exit", "complete_sp_exit_msg", msg)
	return nil
}

// addOpen adds the open swap out with the key of swapOut to the plan. It returns false when there is none.
func (plan *SrcSPSwapOutPlan) addOpen(open map[string]*virtualgrouptypes.MsgSwapOut, swapOut *virtualgrouptypes.MsgSwapOut) bool {
	key := makeSwapOutKey(swapOut)
	sent, found := open[key]
	if found {
		plan.swapOutUnitMap[key] = &SwapOutUnit{swapOut: sent}
	}
	return found
}

// NotifyDestSPIterator is used to notify/check migrate units to dest sp.
type NotifyDestSPIterator struct {
	plan        *SrcSPSwapOutPlan
	notifyIndex int
	swapOuts    []*virtualgrouptypes.MsgSwapOut
}

// NewNotifyDestSPIterator returns notify dest sp iterator.
func NewNotifyDestSPIterator(plan *SrcSPSwapOutPlan) *NotifyDestSPIterator {
	plan.swapOutUnitMapMutex.Lock()
	defer plan.swapOutUnitMapMutex.Unlock()

	iter := &NotifyDestSPIterator{
		plan:        plan,
		notifyIndex: 0,
		swapOuts:    make([]*virtualgrouptypes.MsgSwapOut, 0),
	}

	for key, s := range plan.swapOutUnitMap {
		if _, found := plan.completedSwapOut[key]; !found {
			iter.swapOuts = append(iter.swapOuts, s.swapOut)
		}
	}

	return iter
}

func (iter *NotifyDestSPIterator) Valid() bool {
	return iter.notifyIndex < len(iter.swapOuts)
}

func (iter *NotifyDestSPIterator) Next() {
	iter.notifyIndex++
}

func (iter *NotifyDestSPIterator) Value() *virtualgrouptypes.MsgSwapOut {
	return iter.swapOuts[iter.notifyIndex]
}

func (plan *SrcSPSwapOutPlan) startSrcSPSchedule() {
	// notify dest sp start migrate swap out and check them migrate status.
	go plan.notifyDestSPSwapOut()
}

// dispatch swap out to corresponding dest sp.
func (plan *SrcSPSwapOutPlan) notifyDestSPSwapOut() {
	var (
		err              error
		notifyLoopNumber uint64
		notifyUnitNumber uint64
	)
	for {
		time.Sleep(10 * time.Second)
		notifyLoopNumber++
		notifyUnitNumber = 0
		iter := NewNotifyDestSPIterator(plan)
		for ; iter.Valid(); iter.Next() {
			notifyUnitNumber++
			swapOut := iter.Value()

			sp, querySPError := iter.plan.virtualGroupManager.QuerySPByID(swapOut.GetSuccessorSpId())
			if querySPError != nil {
				log.Infow("failed to notify swap out due to query successor sp id", "error", querySPError)
				continue
			}

			err = plan.manager.baseApp.GfSpClient().NotifyDestSPMigrateSwapOut(context.Background(), sp.GetEndpoint(), swapOut)
			log.Infow("notify dest sp swap out", "dest_sp_endpoint", sp.GetEndpoint(), "swap_out", swapOut, "error", err)

		}
		log.Infow("notify swap out to dest sp", "loop_number", notifyLoopNumber, "notify_number", notifyUnitNumber)
	}
}

// Start persist plan and task to db and task dispatcher
func (plan *SrcSPSwapOutPlan) Start() error {
	go plan.startSrcSPSchedule()
	return nil
}

// DestSPTaskRunner is used to manage task migrate progress/status in dest sp.
type DestSPTaskRunner struct {
	manager             *ManageModular
	virtualGroupManager vgmgr.VirtualGroupManager
	mutex               sync.RWMutex
	keyIndexMap         map[string]int
	gvgUnits            []*SPExitGVGExecuteUnit
	swapOutUnitMap      map[string]*SwapOutUnit
}

// NewDestSPTaskRunner returns a dest sp task runner instance.
func NewDestSPTaskRunner(m *ManageModular, v vgmgr.VirtualGroupManager) *DestSPTaskRunner {
	return &DestSPTaskRunner{
		manager:             m,
		virtualGroupManager: v,
		keyIndexMap:         make(map[string]int),
		gvgUnits:            make([]*SPExitGVGExecuteUnit, 0),
		swapOutUnitMap:      make(map[string]*SwapOutUnit),
	}
}

// LoadFromDB is used to rebuild swap out status at start up.
func (runner *DestSPTaskRunner) LoadFromDB() error {
	var (
		err         error
		swapOutList []*spdb.SwapOutMeta
	)
	if swapOutList, err = runner.manager.baseApp.GfSpDB().ListDestSPSwapOutUnits(); err != nil {
		log.Errorw("failed to list dest sp swap out unit", "error", err)
		return err
	}

	for _, swapOut := range swapOutList {
		completedMap := make(map[uint32]*SPExitGVGExecuteUnit)
		for _, completedID := range swapOut.CompletedGVGs {
			completedMap[completedID] = nil
		}
		runner.swapOutUnitMap[swapOut.SwapOutKey] = &SwapOutUnit{
			swapOut:      swapOut.SwapOutMsg,
			completedGVG: completedMap,
		}
		srcSP, querySPError := runner.manager.baseApp.Consensus().QuerySP(context.Background(), swapOut.SwapOutMsg.GetStorageProvider())
		if srcSP != nil {
			log.Errorw("failed to add swap out to task runner", "error", querySPError)
			return querySPError
		}

		if swapOut.SwapOutMsg.GetGlobalVirtualGroupFamilyId() != 0 {
			allGVGList, queryGVGError := runner.manager.baseApp.Consensus().ListGlobalVirtualGroupsByFamilyID(context.Background(),
				swapOut.SwapOutMsg.GetGlobalVirtualGroupFamilyId())
			if queryGVGError != nil {
				log.Errorw("failed to add swap out to task runner due to list virtual groups by family id", "error", queryGVGError)
				return queryGVGError
			}
			for _, gvg := range allGVGList {
				if _, found := completedMap[gvg.GetId()]; !found {
					migrateKey := MakeGVGMigrateKey(gvg.GetId(), gvg.GetFamilyId(), piecestore.PrimarySPRedundancyIndex)
					gvgMeta, queryErr := runner.manager.baseApp.GfSpDB().QueryMigrateGVGUnit(migrateKey)
					if queryErr != nil {
						log.Errorw("failed to query migrate gvg unit", "error", queryErr)
						return queryErr
					}
					gUnit := &SPExitGVGExecuteUnit{}
					gUnit.SrcGVG = gvg
					gUnit.RedundancyIndex = gvgMeta.RedundancyIndex
					gUnit.SwapOutKey = gvgMeta.SwapOutKey
					gUnit.LastMigratedObjectID = gvgMeta.LastMigratedObjectID
					runner.gvgUnits = append(runner.gvgUnits, gUnit)
					runner.keyIndexMap[gUnit.Key()] = len(runner.gvgUnits) - 1
				}
			}
		} else {
			notFinishedGVGList := make([]*virtualgrouptypes.GlobalVirtualGroup, 0)
			for _, gvgID := range swapOut.SwapOutMsg.GetGlobalVirtualGroupIds() {
				if _, found := completedMap[gvgID]; !found {
					gvg, queryGVGError := runner.manager.baseApp.Consensus().QueryGlobalVirtualGroup(context.Background(), gvgID)
					if queryGVGError != nil {
						log.Errorw("failed to add swap out to task runner due to query gvg", "error", queryGVGError)
						return queryGVGError
					}
					notFinishedGVGList = append(notFinishedGVGList, gvg)
				}
			}
			for _, gvg := range notFinishedGVGList {
				redundancyIndex, getIndexErr := util.GetSecondarySPIndexFromGVG(gvg, srcSP.GetId())
				if getIndexErr != nil {
					log.Errorw("failed to add swap out to task runner due to get redundancy index", "error", getIndexErr)
					return getIndexErr
				}
				migrateKey := MakeGVGMigrateKey(gvg.GetId(), gvg.GetFamilyId(), redundancyIndex)
				gvgMeta, queryErr := runner.manager.baseApp.GfSpDB().QueryMigrateGVGUnit(migrateKey)
				if queryErr != nil {
					log.Errorw("failed to query migrate gvg unit", "error", queryErr)
					return queryErr
				}
				gUnit := &SPExitGVGExecuteUnit{}
				gUnit.SrcGVG = gvg
				gUnit.RedundancyIndex = gvgMeta.RedundancyIndex
				gUnit.SwapOutKey = gvgMeta.SwapOutKey
				gUnit.LastMigratedObjectID = gvgMeta.LastMigratedObjectID
				runner.gvgUnits = append(runner.gvgUnits, gUnit)
				runner.keyIndexMap[gUnit.Key()] = len(runner.gvgUnits) - 1
			}
		}
	}
	log.Info("runner is succeed to load from db")
	return nil
}

// Start is used to push task runner's gvg migrate to manager task dispatcher.
func (runner *DestSPTaskRunner) Start() error {
	go runner.startDestSPSchedule()
	return nil
}

// UpdateMigrateGVGLastMigratedObjectID is used to update gvg task progress.
func (runner *DestSPTaskRunner) UpdateMigrateGVGLastMigratedObjectID(migrateKey string, lastMigratedObjectID uint64) error {
	runner.mutex.Lock()

	if _, found := runner.keyIndexMap[migrateKey]; !found {
		runner.mutex.Unlock()
		return fmt.Errorf("gvg unit is not found")
	}
	index := runner.keyIndexMap[migrateKey]
	if index >= len(runner.gvgUnits) {
		runner.mutex.Unlock()
		return fmt.Errorf("gvg unit index is invalid")
	}
	unit := runner.gvgUnits[index]
	unit.LastMigratedObjectID = lastMigratedObjectID
	runner.mutex.Unlock()

	return runner.manager.baseApp.GfSpDB().UpdateMigrateGVGUnitLastMigrateObjectID(migrateKey, lastMigratedObjectID)
}

// UpdateMigrateGVGStatus is used to update gvg task status.
func (runner *DestSPTaskRunner) UpdateMigrateGVGStatus(migrateKey string, st MigrateStatus) error {
	runner.mutex.Lock()
	defer runner.mutex.Unlock()

	if _, found := runner.keyIndexMap[migrateKey]; !found {
		return fmt.Errorf("gvg unit is not found")
	}
	index := runner.keyIndexMap[migrateKey]
	if index >= len(runner.gvgUnits) {
		return fmt.Errorf("gvg unit index is invalid")
	}
	unit := runner.gvgUnits[index]
	unit.MigrateStatus = st

	if _, found := runner.swapOutUnitMap[unit.SwapOutKey]; !found {
		return nil
	}
	if err := runner.swapOutUnitMap[unit.SwapOutKey].CheckAndSendCompleteSwapOutTx(unit, runner); err != nil {
		log.Errorw("failed to check and send complete swap out", "error", err)
		return err
	}

	return runner.manager.baseApp.GfSpDB().UpdateMigrateGVGUnitStatus(migrateKey, int(st))
}

// AddNewMigrateGVGUnit is used to add new gvg task to task runner. The unit is in the db before it is scheduled,
// because the gc keeps the pieces that a unit in the db copies.
func (runner *DestSPTaskRunner) AddNewMigrateGVGUnit(remotedGVGUnit *SPExitGVGExecuteUnit) error {
	runner.mutex.RLock()
	_, found := runner.keyIndexMap[remotedGVGUnit.Key()]
	runner.mutex.RUnlock()
	if found {
		return nil
	}

	// add to db
	if err := runner.manager.baseApp.GfSpDB().InsertMigrateGVGUnit(&spdb.MigrateGVGUnitMeta{
		MigrateGVGKey:        remotedGVGUnit.Key(),
		SwapOutKey:           remotedGVGUnit.SwapOutKey,
		GlobalVirtualGroupID: remotedGVGUnit.SrcGVG.GetId(),
		VirtualGroupFamilyID: remotedGVGUnit.SrcGVG.GetFamilyId(),
		RedundancyIndex:      remotedGVGUnit.RedundancyIndex,
		BucketID:             0,
		SrcSPID:              remotedGVGUnit.SrcSP.GetId(),
		DestSPID:             remotedGVGUnit.DestSP.GetId(),
		LastMigratedObjectID: 0,
		MigrateStatus:        int(remotedGVGUnit.MigrateStatus),
	}); err != nil {
		log.Errorw("failed to add gvg unit to db", "gvg_unit", remotedGVGUnit, "error", err)
		return err
	}

	runner.mutex.Lock()
	defer runner.mutex.Unlock()
	if _, found = runner.keyIndexMap[remotedGVGUnit.Key()]; !found {
		runner.gvgUnits = append(runner.gvgUnits, remotedGVGUnit)
		runner.keyIndexMap[remotedGVGUnit.Key()] = len(runner.gvgUnits) - 1
	}
	return nil
}

// AddNewSwapOut is used to add new swap out to the task runner.
func (runner *DestSPTaskRunner) AddNewSwapOut(swapOut *virtualgrouptypes.MsgSwapOut) error {
	var err error
	runner.mutex.Lock()
	if _, found := runner.swapOutUnitMap[makeSwapOutKey(swapOut)]; found {
		runner.mutex.Unlock()
		return nil
	}
	runner.swapOutUnitMap[makeSwapOutKey(swapOut)] = &SwapOutUnit{
		swapOut:      swapOut,
		completedGVG: make(map[uint32]*SPExitGVGExecuteUnit),
	}
	runner.mutex.Unlock()

	// add to db
	if err = runner.manager.baseApp.GfSpDB().InsertSwapOutUnit(&spdb.SwapOutMeta{
		SwapOutKey: makeSwapOutKey(swapOut),
		IsDestSP:   true,
		SwapOutMsg: swapOut,
	}); err != nil {
		log.Infow("failed to add new swap out to db", "swap_unit", swapOut, "error", err)
		return err
	}
	return nil
}

func (runner *DestSPTaskRunner) startDestSPSchedule() {
	// loop try push
	for {
		time.Sleep(1 * time.Second)
		runner.mutex.RLock()
		for _, unit := range runner.gvgUnits {
			if unit.MigrateStatus == WaitForMigrate {
				var err error
				migrateGVGTask := &gfsptask.GfSpMigrateGVGTask{}
				migrateGVGTask.InitMigrateGVGTask(runner.manager.baseApp.TaskPriority(migrateGVGTask),
					0, unit.SrcGVG, unit.RedundancyIndex,
					unit.SrcSP,
					runner.manager.baseApp.TaskTimeout(migrateGVGTask, 0),
					runner.manager.baseApp.TaskMaxRetry(migrateGVGTask))
				if err = runner.manager.migrateGVGQueuePush(migrateGVGTask); err != nil {
					log.Errorw("failed to push migrate gvg task to queue", "error", err)
					time.Sleep(5 * time.Second) // Sleep for 5 seconds before retrying
					continue
				}
				if err = runner.manager.baseApp.GfSpDB().UpdateMigrateGVGUnitStatus(unit.Key(), int(Migrating)); err != nil {
					log.Errorw("failed to update task status", "error", err)
					time.Sleep(5 * time.Second) // Sleep for 5 seconds before retrying
				}
				unit.MigrateStatus = Migrating
				log.Infow("succeed to push migrate gvg task into task dispatcher", "migrate_gvg_task", migrateGVGTask)
				break
			}
		}
		runner.mutex.RUnlock()
	}
}

/*
FamilyConflictChecker

	sp_list=[sp1,sp2,sp3,sp4,sp5,sp6,sp7,sp8]
	family1 = {primary=sp1, gvg1=(sp1,sp2,sp3,sp4,sp5,sp6,sp7), gvg2=(sp1,sp2,sp3,sp4,sp5,sp6,sp8))}

	sp1 exits. Every other sp is a secondary of a gvg in family1, so no sp can replace sp1 as its primary:
	family1 is left out of the swap out plan, and another sp takes it over with a family swap in.
*/
type FamilyConflictChecker struct {
	vgf    *virtualgrouptypes.GlobalVirtualGroupFamily
	plan   *SrcSPSwapOutPlan
	selfSP *sptypes.StorageProvider
}

// NewFamilyConflictChecker returns a family conflicted checker instance.
func NewFamilyConflictChecker(f *virtualgrouptypes.GlobalVirtualGroupFamily, p *SrcSPSwapOutPlan, s *sptypes.StorageProvider) *FamilyConflictChecker {
	return &FamilyConflictChecker{
		vgf:    f,
		plan:   p,
		selfSP: s,
	}
}

// GenerateSwapOutUnits generate the family swap out units. A family without gvgs is swapped out too: the sp can only exit
// when it is not the primary sp of any family.
func (checker *FamilyConflictChecker) GenerateSwapOutUnits() ([]*SwapOutUnit, error) {
	var (
		err                  error
		familyGVGs           []*virtualgrouptypes.GlobalVirtualGroup
		familySecondarySPIDs []uint32
		destFamilySP         *sptypes.StorageProvider
	)
	if familyGVGs, err = checker.plan.manager.baseApp.Consensus().ListGlobalVirtualGroupsByFamilyID(context.Background(), checker.vgf.GetId()); err != nil {
		log.Errorw("failed to generate swap out units due to list virtual groups by family id", "error", err)
		return nil, err
	}
	for _, gvg := range familyGVGs {
		familySecondarySPIDs = append(familySecondarySPIDs, gvg.GetSecondarySpIds()...)
	}
	// check conflicts.
	if destFamilySP, err = checker.plan.virtualGroupManager.PickSPByFilter(NewPickDestSPFilterWithSlice(familySecondarySPIDs)); err != nil {
		exists, listErr := checker.successorExists(familySecondarySPIDs)
		if listErr != nil {
			return nil, fmt.Errorf("failed to list the sps that can take over family %d: %w", checker.vgf.GetId(), listErr)
		}
		if exists {
			return nil, fmt.Errorf("the successor of family %d is not available: %w", checker.vgf.GetId(), err)
		}
		log.Warnw("leave a family without a free successor out of the swap out plan",
			"family_id", checker.vgf.GetId(), "error", err)
		return nil, nil
	}
	// has no conflicts
	swapOut := &virtualgrouptypes.MsgSwapOut{
		StorageProvider:            checker.selfSP.GetOperatorAddress(),
		GlobalVirtualGroupFamilyId: checker.vgf.GetId(),
		SuccessorSpId:              destFamilySP.GetId(),
	}
	return []*SwapOutUnit{{swapOut: swapOut, destSP: destFamilySP}}, nil
}

// successorExists reports whether the chain has an sp that can replace the exiting sp as the primary of the family, now or
// after its maintenance.
func (checker *FamilyConflictChecker) successorExists(secondarySPIDs []uint32) (bool, error) {
	sps, err := checker.plan.manager.baseApp.Consensus().ListSPs(context.Background())
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(sps, func(sp *sptypes.StorageProvider) bool {
		return sp.GetId() != checker.selfSP.GetId() && !slices.Contains(secondarySPIDs, sp.GetId()) &&
			(sp.IsInService() || sp.GetStatus() == sptypes.STATUS_IN_MAINTENANCE)
	}), nil
}

// errSwapOutExists says that the chain has a swap out of the same family or gvg, which can have another successor.
var errSwapOutExists = errors.New("the chain has a swap out of this family or gvg")

// GetSwapOutApprovalAndSendTx adds the approval of the dest sp to the swap out and sends it to the chain. It returns
// errSwapOutExists when the chain has one already.
func GetSwapOutApprovalAndSendTx(baseApp *gfspapp.GfSpBaseApp, destSP *sptypes.StorageProvider, swapOut *virtualgrouptypes.MsgSwapOut) (*virtualgrouptypes.MsgSwapOut, error) {
	ctx := context.Background()
	approved, err := baseApp.GfSpClient().GetSwapOutApproval(ctx, destSP.GetEndpoint(), swapOut)
	if err != nil {
		log.Errorw("failed to get swap out approval from dest sp", "dest_sp", destSP.GetEndpoint(), "swap_out_msg", swapOut, "error", err)
		return nil, err
	}
	// the approval comes from the reply
	swapOut.SuccessorSpApproval = approved.GetSuccessorSpApproval()
	exists := false
	if err = SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			txHash, txErr := baseApp.GfSpClient().SwapOut(ctx, swapOut)
			if txErr != nil && isAlreadyExists(txErr) {
				exists = true
				return "", nil
			}
			if txErr != nil {
				log.Errorw("failed to send swap out tx to chain", "swap_out_msg", swapOut, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		}); err != nil {
		log.Errorw("failed to send swap out tx and confirm", "swap_out_msg", swapOut, "error", err)
		return nil, err
	}
	if exists {
		return nil, errSwapOutExists
	}

	log.Infow("succeed to get approval and send swap out tx", "dest_sp", destSP.GetEndpoint(), "swap_out_msg", swapOut)
	return swapOut, nil
}

func SendAndConfirmCompleteSwapOutTx(baseApp *gfspapp.GfSpBaseApp, msg *virtualgrouptypes.MsgCompleteSwapOut) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().CompleteSwapOut(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send complete swap out", "complete_swap_out_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}

func SendAndConfirmCompleteSPExitTx(baseApp *gfspapp.GfSpBaseApp, msg *virtualgrouptypes.MsgCompleteStorageProviderExit) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().CompleteSPExit(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send complete sp exit", "complete_sp_exit_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}

func isAlreadyExists(err error) bool {
	return strings.Contains(err.Error(), "already exist")
}

type SendTxFunc func() (string, error)

// sendAndConfirmBackoff is the delay before the i-th attempt in SendAndConfirmTx.
// It is a variable so tests can skip the wait.
var sendAndConfirmBackoff = func(i int) time.Duration {
	return time.Duration(i*backoffSecondInterval) * time.Second
}

// SendAndConfirmTx sends a tx and waits until it is confirmed on chain.
//
// Send errors are retried by calling sendTxFunc again. Once sendTxFunc has
// returned a hash, only that hash is confirmed again; the tx is never sent a
// second time. A tx that is on chain but failed is returned at once.
func SendAndConfirmTx(chainClient consensus.Consensus, sendTxFunc SendTxFunc) error {
	var (
		txHash string
		err    error
		ctx    = context.Background()
	)
	for i := 0; i < confirmRetryNumber; i++ {
		time.Sleep(sendAndConfirmBackoff(i))
		txHash, err = sendTxFunc()
		if err == nil {
			break
		}
		log.Errorw("failed to send tx", "txHash", txHash, "error", err)
	}
	if err != nil {
		return err
	}
	if txHash == "" { // No need to confirm due to tx has already on chain
		return nil
	}
	for i := 0; i < confirmRetryNumber; i++ {
		time.Sleep(sendAndConfirmBackoff(i))
		_, err = chainClient.ConfirmTransaction(ctx, txHash)
		if err == nil {
			return nil // succeed
		}
		log.Errorw("failed to confirm tx", "txHash", txHash, "error", err)
		if errors.Is(err, consensus.ErrTxExecutionFailed) {
			return err
		}
	}
	return err
}
