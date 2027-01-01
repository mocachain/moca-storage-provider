package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca/v2/x/storage/types"
	types2 "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"gorm.io/gorm"
)

const (
	recoverBatchSize = 50
	maxRecoveryRetry = 5
	MaxRecoveryTime  = 50

	recoverInterval     = 10 * time.Second
	verifyInterval      = 3 * time.Second
	verifyGVGQueryLimit = uint32(50)

	recoverFailedObjectInterval = 20 * time.Second

	// maxReserveTries is how often the reservation of an expired swap-in is sent again before its recovery ends
	maxReserveTries = 5

	// maxNotReserved is how many checks in a row find no reservation of the slot before its recovery ends. So the
	// recovery goes on when the reservation is cancelled and sent again.
	maxNotReserved = 3

	monitorRecoverTimeOut = float64(2) // 2 minute

	// swapInNotExist is the error of a swap-in query for a slot without a reservation.
	swapInNotExist = "swap in info not exist"
)

// newRecoverGVGStats returns the recovery progress records a swap-in starts with: one for each GVG of
// the family, or one for the GVG.
func (m *ManageModular) newRecoverGVGStats(vgfID, gvgID uint32, redundancyIndex int32) ([]*spdb.RecoverGVGStats, error) {
	gvgIDs := []uint32{gvgID}
	if vgfID != 0 {
		vgf, err := m.baseApp.Consensus().QueryVirtualGroupFamily(context.Background(), vgfID)
		if err != nil {
			log.Errorw("failed to query virtual group family", "vgf_id", vgfID, "error", err)
			return nil, err
		}
		if vgf == nil {
			log.Errorw("vgf not exist")
			return nil, fmt.Errorf("vgf not exist")
		}
		gvgIDs, redundancyIndex = vgf.GetGlobalVirtualGroupIds(), piecestore.PrimarySPRedundancyIndex
	}
	gvgStats := make([]*spdb.RecoverGVGStats, 0, len(gvgIDs))
	for _, id := range gvgIDs {
		gvgStats = append(gvgStats, &spdb.RecoverGVGStats{
			VirtualGroupFamilyID: vgfID,
			VirtualGroupID:       id,
			RedundancyIndex:      redundancyIndex,
			Limit:                recoverBatchSize,
		})
	}
	return gvgStats, nil
}

// recoverySlot is what a swap-in recovers: the primary slot of a family or, without a family, a
// secondary slot of a GVG.
type recoverySlot struct {
	vgfID uint32
	gvgID uint32
}

// slotOf returns the slot that the recovery progress record belongs to.
func slotOf(g *spdb.RecoverGVGStats) recoverySlot {
	if g.VirtualGroupFamilyID != 0 {
		return recoverySlot{vgfID: g.VirtualGroupFamilyID}
	}
	return recoverySlot{gvgID: g.VirtualGroupID}
}

// checkReservation returns an error unless this SP has reserved the slot, and it is the one with the redundancy index.
func (m *ManageModular) checkReservation(ctx context.Context, slot recoverySlot, redundancyIndex int32) error {
	spID, err := m.getSPID()
	if err != nil {
		return err
	}
	swapIn, err := m.baseApp.Consensus().QuerySwapInInfo(ctx, slot.vgfID, slot.gvgID)
	if err != nil {
		return err
	}
	if swapIn.GetSuccessorSpId() != spID {
		return fmt.Errorf("the slot is reserved by sp %d", swapIn.GetSuccessorSpId())
	}
	named, err := m.namesSlot(ctx, swapIn, slot, redundancyIndex)
	if err != nil {
		return err
	}
	if !named {
		return fmt.Errorf("sp %d, whose slot is reserved, does not have the redundancy index %d", swapIn.GetTargetSpId(), redundancyIndex)
	}
	return nil
}

// namesSlot reports whether the target SP of the swap-in has, on chain, the slot with the redundancy index. A family has
// only its primary slot. No SP has a slot of a GVG that the chain no longer has.
func (m *ManageModular) namesSlot(ctx context.Context, swapIn *types2.SwapInInfo, slot recoverySlot, redundancyIndex int32) (bool, error) {
	if slot.vgfID != types2.NoSpecifiedFamilyID {
		return m.holdsSlot(ctx, slot.vgfID, slot.gvgID, swapIn.GetTargetSpId())
	}
	gvg, err := m.baseApp.Consensus().QueryGlobalVirtualGroup(ctx, slot.gvgID)
	if err != nil && !strings.Contains(err.Error(), "global virtual group not exist") {
		return false, err
	}
	index := slices.Index(gvg.GetSecondarySpIds(), swapIn.GetTargetSpId())
	return index >= 0 && int32(index) == redundancyIndex, nil
}

// listRecoverGVGStats returns the recovery progress records of the slot.
func (m *ManageModular) listRecoverGVGStats(vgfID, gvgID uint32) ([]*spdb.RecoverGVGStats, error) {
	all, err := m.baseApp.GfSpDB().ListRecoverGVGStats()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(g *spdb.RecoverGVGStats) bool {
		return slotOf(g) != recoverySlot{vgfID: vgfID, gvgID: gvgID}
	}), nil
}

// releaseRecovery deletes the recovery progress records of the slot and their failed objects. The
// schedulers of these GVGs stop, and the GC no longer keeps the pieces recovered for them.
func (m *ManageModular) releaseRecovery(vgfID, gvgID uint32) error {
	gvgStats, err := m.listRecoverGVGStats(vgfID, gvgID)
	if err != nil {
		return err
	}
	for _, g := range gvgStats {
		if err = m.releaseGVGRecovery(g.VirtualGroupID); err != nil {
			return err
		}
	}
	return nil
}

func (m *ManageModular) releaseGVGRecovery(gvgID uint32) error {
	m.recoverRecordMux.Lock()
	defer m.recoverRecordMux.Unlock()
	if err := m.baseApp.GfSpDB().DeleteRecoverFailedObjectsByGVG(gvgID); err != nil {
		return err
	}
	if err := m.baseApp.GfSpDB().DeleteRecoverGVGStats(gvgID); err != nil {
		return err
	}
	m.dropRecoveryTasks(gvgID)
	return nil
}

// recordFailedObject notes that the recovery of an object failed, while the GVG of the object has a recovery.
func (m *ManageModular) recordFailedObject(object *spdb.RecoverFailedObject) error {
	m.recoverRecordMux.Lock()
	defer m.recoverRecordMux.Unlock()
	_, err := m.baseApp.GfSpDB().GetRecoverGVGStats(object.VirtualGroupID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		log.Infow("the recovery of the gvg is released", "gvg_id", object.VirtualGroupID, "object_id", object.ObjectID)
		return nil
	}
	if err != nil {
		return err
	}
	return m.baseApp.GfSpDB().InsertRecoverFailedObject(object)
}

// holdsSlot reports whether the SP is, on chain, the primary SP of the family or, when no family is
// given, a secondary SP of the GVG. No SP holds a slot of a GVG that the chain no longer has.
func (m *ManageModular) holdsSlot(ctx context.Context, vgfID, gvgID, spID uint32) (bool, error) {
	if vgfID != types2.NoSpecifiedFamilyID {
		vgf, err := m.baseApp.Consensus().QueryVirtualGroupFamily(ctx, vgfID)
		if err != nil {
			return false, err
		}
		return vgf.GetPrimarySpId() == spID, nil
	}
	gvg, err := m.baseApp.Consensus().QueryGlobalVirtualGroup(ctx, gvgID)
	if err != nil && !strings.Contains(err.Error(), "global virtual group not exist") {
		return false, err
	}
	return slices.Contains(gvg.GetSecondarySpIds(), spID), nil
}

// ObjectSegmentsStats is used to record the object's segments piece recovery progress. used by the
// RecoverGVGScheduler
type ObjectSegmentsStats struct {
	SegmentCount    int
	FailedSegments  vgmgr.IDSet
	SucceedSegments vgmgr.IDSet
}

type ObjectsSegmentsStats struct {
	mux   sync.RWMutex
	stats map[objectVersion]*ObjectSegmentsStats
}

type objectVersion struct {
	objectID uint64
	version  int64
}

func NewObjectsSegmentsStats() *ObjectsSegmentsStats {
	return &ObjectsSegmentsStats{
		stats: make(map[objectVersion]*ObjectSegmentsStats, 0),
	}
}

func (s *ObjectsSegmentsStats) put(objectID uint64, version int64, segmentCount uint32) {
	s.mux.Lock()
	defer s.mux.Unlock()
	s.stats[objectVersion{objectID: objectID, version: version}] = &ObjectSegmentsStats{
		SegmentCount:    int(segmentCount),
		FailedSegments:  make(map[uint32]struct{}),
		SucceedSegments: make(map[uint32]struct{}),
	}
}

func (s *ObjectsSegmentsStats) has(objectID uint64, version int64) bool {
	s.mux.RLock()
	defer s.mux.RUnlock()
	_, ok := s.stats[objectVersion{objectID: objectID, version: version}]
	return ok
}

func (s *ObjectsSegmentsStats) remove(objectID uint64, version int64) {
	s.mux.Lock()
	defer s.mux.Unlock()
	delete(s.stats, objectVersion{objectID: objectID, version: version})
}

func (s *ObjectsSegmentsStats) addSegmentRecord(objectID uint64, version int64, success bool, segmentIdx uint32) {
	s.mux.Lock()
	defer s.mux.Unlock()
	stats, ok := s.stats[objectVersion{objectID: objectID, version: version}]
	if !ok {
		return
	}
	if success {
		stats.SucceedSegments[segmentIdx] = struct{}{}
	} else {
		stats.FailedSegments[segmentIdx] = struct{}{}
	}
}

func (s *ObjectsSegmentsStats) isObjectProcessed(objectID uint64, version int64) bool {
	s.mux.RLock()
	defer s.mux.RUnlock()
	stats, ok := s.stats[objectVersion{objectID: objectID, version: version}]
	if !ok {
		return false
	}
	processIDs := make(map[uint32]struct{}, 0)
	for id := range stats.SucceedSegments {
		processIDs[id] = struct{}{}
	}
	for id := range stats.FailedSegments {
		processIDs[id] = struct{}{}
	}
	return len(processIDs) == stats.SegmentCount
}

func (s *ObjectsSegmentsStats) isRecoverFailed(objectID uint64, version int64) bool {
	s.mux.RLock()
	defer s.mux.RUnlock()
	stats, ok := s.stats[objectVersion{objectID: objectID, version: version}]
	if !ok {
		return true
	}
	if len(stats.SucceedSegments) == stats.SegmentCount {
		return false
	}
	processIDs := make(map[uint32]struct{}, 0)
	for id := range stats.SucceedSegments {
		processIDs[id] = struct{}{}
	}
	for id := range stats.FailedSegments {
		processIDs[id] = struct{}{}
	}
	return len(processIDs) == stats.SegmentCount && len(stats.FailedSegments) > 0
}

type RecoverGVGScheduler struct {
	manager               *ManageModular
	currentBatchObjectIDs map[objectVersion]struct{}
	gvgID                 uint32
	redundancyIndex       int32
}

func NewRecoverGVGScheduler(m *ManageModular, gvgID uint32, redundancyIndex int32) *RecoverGVGScheduler {
	return &RecoverGVGScheduler{
		manager:               m,
		currentBatchObjectIDs: make(map[objectVersion]struct{}),
		gvgID:                 gvgID,
		redundancyIndex:       redundancyIndex,
	}
}

func (s *RecoverGVGScheduler) Start() {
	defer s.manager.recoverProcessCount.Add(-1)
	recoverTicker := time.NewTicker(recoverInterval)
	defer recoverTicker.Stop()

	recoveryCompacity := s.manager.recoveryQueue.Cap()

	for range recoverTicker.C {
		gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Infow("the gvg recovery is released", "gvg_id", s.gvgID)
			s.manager.dropRecoveryTasks(s.gvgID) // those of a batch that was being queued during the release
			return
		}
		if err != nil {
			log.Errorw("failed to get gvg stats", "err", err)
			continue
		}
		if gvgStats.Status != spdb.Processing {
			log.Infow("the gvg is already processed", "gvg_id", s.gvgID)
			return
		}

		limit := gvgStats.Limit
		objects, err := s.manager.baseApp.GfSpClient().ListObjectsInGVG(context.Background(), gvgStats.VirtualGroupID, gvgStats.StartAfter, uint32(limit))
		if err != nil {
			log.Errorw("failed to list objects in gvg", "start_after_object_id", gvgStats.StartAfter, "limit", limit)
			continue
		}

		log.Infow("list objects in GVG", "gvg_id", gvgStats.VirtualGroupID, "start_after", gvgStats.StartAfter, "limit", limit, "object_num", len(objects))

		if len(objects) == 0 {
			log.Infow("all objects in gvg have been processed", "start_after_object_id", gvgStats.StartAfter, "limit", limit)
			gvgStats.Status = spdb.Processed
			log.Infow("updating GVG stats status to processed", "gvgStats", gvgStats)
			err = s.manager.baseApp.GfSpDB().UpdateRecoverGVGStats(gvgStats)
			if err != nil {
				log.Error("failed to update GVG stats to processed status", "gvgStats", gvgStats)
				continue
			}
			break
		}

		lastObjectID := objects[len(objects)-1].Object.ObjectInfo.Id.Uint64()
		if lastObjectID != gvgStats.NextStartAfter {
			gvgStats.NextStartAfter = lastObjectID
			err = s.manager.baseApp.GfSpDB().UpdateRecoverGVGStats(gvgStats)
			if err != nil {
				log.Error("failed to update GVG stats", "lastObjectID", lastObjectID)
				continue
			}
		}

		exceedLimit := false
	out:
		for _, object := range objects {
			objectInfo := object.Object.ObjectInfo
			objectID := objectInfo.Id.Uint64()
			_, ok := s.currentBatchObjectIDs[objectVersion{objectID: objectID, version: objectInfo.Version}]
			if ok {
				log.Infow("the object is in processing", "object_id", objectID)
				continue
			}
			storageParams, segmentCount, err := s.manager.recoveryParams(objectInfo)
			if err != nil {
				log.Errorw("failed to get the storage params of the object", "object_id", objectID, "err", err)
				exceedLimit = true
				break
			}

			log.Infow("starting to recover object", "object_id", objectID, "segment_count", segmentCount)

			curRecoveryTaskNum := s.manager.recoveryQueue.Len()
			if int(segmentCount) >= recoveryCompacity {
				o := &spdb.RecoverFailedObject{
					ObjectID:        objectID,
					VirtualGroupID:  object.Gvg.Id,
					RedundancyIndex: gvgStats.RedundancyIndex,
				}
				err = s.manager.recordFailedObject(o)
				if err != nil {
					log.Errorw("failed to insert recover_failed_object", "object_id", objectID, "error", err)
					exceedLimit = true
					break
				}
				log.Infow("inserted recover failed object record to DB", "object_id", o.ObjectID)
				continue
			}

			if curRecoveryTaskNum+int(segmentCount) >= recoveryCompacity {
				log.Errorw("exceeding recovery limit", "object_id", objectID, "cur_task_num", curRecoveryTaskNum, "segment_num", segmentCount, "max", recoveryCompacity)
				exceedLimit = true
				break
			}

			if !s.queueRecoveryObject(objectInfo, storageParams, storageParams.GetMaxSegmentSize(), segmentCount) {
				failedObject := &spdb.RecoverFailedObject{
					ObjectID:        objectID,
					VirtualGroupID:  object.Gvg.Id,
					RedundancyIndex: gvgStats.RedundancyIndex,
				}
				if err = s.manager.recordFailedObject(failedObject); err != nil {
					log.Errorw("failed to record recovery enqueue failure", "object_id", objectID, "error", err)
				}
				exceedLimit = true
				break out
			}
			if !s.manager.recoverObjectStats.has(objectID, objectInfo.Version) {
				s.manager.recoverObjectStats.put(objectID, objectInfo.Version, segmentCount)
			}
			s.currentBatchObjectIDs[objectVersion{objectID: objectID, version: objectInfo.Version}] = struct{}{}
		}

		// if exceed the queue limit, wait for a while
		if exceedLimit {
			continue
		}

		// once monitoring all objects related recovered piece tasks got response from executor, regardless success or failed,
		// the scheduler will update the StartAfter in recover gvg stats and jump to the next batch of objects to recover
		s.monitorBatch()
	}
}

func (s *RecoverGVGScheduler) queueRecoveryObject(objectInfo *types.ObjectInfo, storageParams *types.Params, maxSegmentSize uint64, segmentCount uint32) bool {
	for segmentIdx := uint32(0); segmentIdx < segmentCount; segmentIdx++ {
		task := &gfsptask.GfSpRecoverPieceTask{}
		task.InitRecoverPieceTask(objectInfo, storageParams, coretask.DefaultSmallerPriority, segmentIdx, s.redundancyIndex, maxSegmentSize, MaxRecoveryTime, maxRecoveryRetry)
		task.SetBySuccessorSP(true)
		task.SetGVGID(s.gvgID)
		if err := s.manager.recoveryQueue.Push(task); err != nil {
			log.Errorw("failed to push to recovery queue", "object_id", objectInfo.Id, "segmentIdx", segmentIdx, "error", err)
			if errors.Is(err, gfsptqueue.ErrTaskRepeated) {
				continue
			}
			return false
		}
		log.Infow("pushed piece to recover queue", "object_id", objectInfo.Id, "segmentIdx", segmentIdx)
	}
	if !s.manager.recoverObjectStats.has(objectInfo.Id.Uint64(), objectInfo.Version) {
		s.manager.recoverObjectStats.put(objectInfo.Id.Uint64(), objectInfo.Version, segmentCount)
	}
	s.currentBatchObjectIDs[objectVersion{objectID: objectInfo.Id.Uint64(), version: objectInfo.Version}] = struct{}{}
	return true
}

func (s *RecoverGVGScheduler) monitorBatch() {
	ticker := time.NewTicker(recoverInterval)
	defer ticker.Stop()

	startTime := time.Now()
	for range ticker.C {
		gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return
		}
		if err != nil {
			continue
		}
		log.Infow("monitoring for current batch objects", "object_ids", s.currentBatchObjectIDs)
		exceedTimeOut := time.Since(startTime).Minutes() > monitorRecoverTimeOut
		processed := true
		for object := range s.currentBatchObjectIDs {
			if !s.manager.recoverObjectStats.isObjectProcessed(object.objectID, object.version) {
				if !exceedTimeOut {
					processed = false
					break
				}
				log.Errorw("object has not been processed, exceeding the timeout.", "start_time", startTime.Unix(), "object_id", object.objectID)
				failedObject := &spdb.RecoverFailedObject{
					ObjectID:        object.objectID,
					VirtualGroupID:  s.gvgID,
					RedundancyIndex: s.redundancyIndex,
				}
				if err := s.manager.recordFailedObject(failedObject); err != nil {
					log.Errorw("failed to insert recover_failed_object", "object_id", object.objectID, "error", err)
					processed = false
					break
				}
			} else {
				log.Debugw("removing object stats", "object_id", object.objectID)
				s.manager.recoverObjectStats.remove(object.objectID, object.version)
				delete(s.currentBatchObjectIDs, object)
			}
		}
		if !processed {
			continue
		}
		// all objects in the batch are processed.
		gvgStats.StartAfter = gvgStats.NextStartAfter
		err = s.manager.baseApp.GfSpDB().UpdateRecoverGVGStats(gvgStats)
		if err != nil {
			log.Errorw("failed to update recover gvg status")
			continue
		}
		s.currentBatchObjectIDs = make(map[objectVersion]struct{})
		return
	}
}

// RecoverFailedObjectScheduler is used to scan the failed_object table for failed object entries of its slot, and retry the
// object recovery
// the entries are inserted from
// (1) RecoverGVGScheduler: Objects failed to recover.
// (2) VerifyGVGScheduler: Objects are found to be missed when re-verify by calling api ListObjectsInGVG that verifying the object existence by querying integrate
//
// A GVG is marked as completed from Processed only when all objects pass the verification.
type RecoverFailedObjectScheduler struct {
	manager         *ManageModular
	vgfID           uint32
	gvgID           uint32
	redundancyIndex int32
	// reservation is this SP's swap-in record of the slot as last read from the chain. It is dropped once
	// its expiration time is more than one check behind.
	reservation *types2.SwapInInfo
	// reserveTries counts the tries to reserve the slot again since the chain last had a reservation of this SP.
	reserveTries int
	// notReserved counts the checks that found no reservation of the slot since the chain last had one of this SP.
	notReserved int
	// verified counts the objects that the verify schedulers of the slot have verified.
	verified *atomic.Uint64
	// reservedAt and verifiedAt are the recovery progress of the slot when this scheduler started or last
	// reserved the slot again.
	reservedAt []*spdb.RecoverGVGStats
	verifiedAt uint64
	// tries has the last try of each failed object: the number of segments that it was to recover.
	tries map[objectVersion]int
}

func NewRecoverFailedObjectScheduler(m *ManageModular, vgfID, gvgID uint32, redundancyIndex int32, verified *atomic.Uint64) *RecoverFailedObjectScheduler {
	return &RecoverFailedObjectScheduler{
		manager:         m,
		vgfID:           vgfID,
		gvgID:           gvgID,
		redundancyIndex: redundancyIndex,
		verified:        verified,
	}
}

func (s *RecoverFailedObjectScheduler) Start() {
	defer s.manager.recoverProcessCount.Add(-1)
	var err error
	if s.reservedAt, err = s.manager.listRecoverGVGStats(s.vgfID, s.gvgID); err != nil {
		log.Errorw("failed to list recover gvg stats", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
	}

	s.tries = make(map[objectVersion]int)
	ticker := time.NewTicker(recoverFailedObjectInterval)
	defer func() {
		ticker.Stop()
	}()

	for range ticker.C {
		reserved, ended := s.checkSwapIn()
		if ended {
			return
		}
		if !reserved {
			continue
		}
		progress, err := s.manager.listRecoverGVGStats(s.vgfID, s.gvgID)
		if err != nil {
			log.Errorw("failed to list recover gvg stats", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
			continue
		}
		if s.reservedAt == nil { // it could not be read at the start
			s.reservedAt = progress
		}
		if s.recovered() {
			msgCompleteSwapIn := &types2.MsgCompleteSwapIn{GlobalVirtualGroupFamilyId: s.vgfID, GlobalVirtualGroupId: s.gvgID}
			log.Infow("start to send complete swap in tx", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
			if err = SendAndConfirmCompleteSwapInTx(s.manager.baseApp, msgCompleteSwapIn); err != nil {
				log.Errorw("failed to send complete swap in", "complete_swap_in_msg", msgCompleteSwapIn, "error", err)
			}
			continue
		}
		gvgIDs := make([]uint32, 0, len(progress))
		for _, g := range progress {
			gvgIDs = append(gvgIDs, g.VirtualGroupID)
		}
		recoverFailedObjects, err := s.manager.baseApp.GfSpDB().GetRecoverFailedObjects(gvgIDs, maxRecoveryRetry-1, recoverBatchSize)
		if err != nil {
			log.Errorw("failed to get recover failed object from DB")
			continue
		}
		if len(recoverFailedObjects) == 0 {
			log.Debug("no failed object to be recovered")
			continue
		}
		log.Debugw("retrieved recover failed object", "recoverFailedObjects", recoverFailedObjects)
	out:
		for _, o := range recoverFailedObjects {
			objectInfo, err := s.manager.queryRecoveryObject(o.ObjectID)
			if errors.Is(err, errNothingToRecover) {
				log.Infow("the object is deleted, discontinued or empty on chain", "object_id", o.ObjectID)
				if err = s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(o.ObjectID); err != nil {
					log.Errorw("failed to delete recover failed object entry", "object_id", o.ObjectID, "error", err)
				}
				continue
			}
			if err != nil {
				log.Errorw("failed to get object info", "object_id", o.ObjectID, "err", err)
				continue
			}
			storageParams, segmentCount, err := s.manager.recoveryParams(objectInfo)
			if err != nil {
				log.Errorw("failed to get the storage params of the object", "object_id", o.ObjectID, "err", err)
				continue
			}

			verified, err := verifyIntegrity(s.manager, objectInfo, o.RedundancyIndex)
			if err != nil {
				log.Errorw("failed to verify Integrity for object", "object_id", o.ObjectID, "err", err)
				continue
			}
			if verified {
				log.Infow("object has been recovered", "object", objectInfo)
				s.manager.recoverObjectStats.remove(objectInfo.Id.Uint64(), objectInfo.Version)
				delete(s.tries, objectVersion{objectID: o.ObjectID, version: objectInfo.GetVersion()})
				err = s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(o.ObjectID)
				if err != nil {
					log.Errorw("failed to delete recover failed object entry", "object_id", o.ObjectID)
					continue
				}
				continue
			}

			s.seedFailedObjectStats(objectInfo, segmentCount)

			if err = s.retryFailedObject(objectInfo, storageParams, o, segmentCount); err != nil {
				log.Errorw("failed to queue the recovery of the object", "object_id", o.ObjectID, "error", err)
				break out
			}
		}
	}
}

// checkSwapIn reads the swap-in of the slot from the chain. reserved reports that this SP's reservation
// of the slot is there. ended reports that the swap-in is over, completed or not, and its recovery progress is deleted.
func (s *RecoverFailedObjectScheduler) checkSwapIn() (reserved, ended bool) {
	ctx := context.Background()
	spID, err := s.manager.getSPID()
	if err != nil {
		log.Errorw("failed to get self sp id", "error", err)
		return false, false
	}
	swapIn, err := s.manager.baseApp.Consensus().QuerySwapInInfo(ctx, s.vgfID, s.gvgID)
	if err == nil && swapIn.GetSuccessorSpId() == spID {
		named, err := s.manager.namesSlot(ctx, swapIn, recoverySlot{vgfID: s.vgfID, gvgID: s.gvgID}, s.redundancyIndex)
		if err != nil {
			log.Errorw("failed to query the slot of the swap in", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
			return false, false
		}
		if !named {
			log.Errorw("the target of the reservation does not have the recovered slot, stop the recovery", "vgf_id", s.vgfID,
				"gvg_id", s.gvgID, "redundancy_index", s.redundancyIndex, "swap_in", swapIn)
			return false, s.release()
		}
		s.reservation, s.reserveTries, s.notReserved = swapIn, 0, 0
		if time.Now().Add(-recoverFailedObjectInterval).Unix() >= int64(swapIn.GetExpirationTime()) {
			s.reservation = nil
		}
		return true, false
	}
	if err == nil {
		log.Errorw("the slot is reserved by another sp, stop the recovery", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "swap_in", swapIn)
		return false, s.release()
	}
	if !strings.Contains(err.Error(), swapInNotExist) {
		log.Errorw("failed to query swap in info", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
		return false, false
	}
	holds, err := s.manager.holdsSlot(ctx, s.vgfID, s.gvgID, spID)
	if err != nil {
		log.Errorw("failed to query the swap in slot", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
		return false, false
	}
	if holds {
		log.Infow("swap in is completed", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
		return false, s.release()
	}
	reserved, err = s.reserveAgain()
	if err != nil {
		log.Errorw("failed to reserve the swap in slot again", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
		return false, false
	}
	if reserved {
		return true, false
	}
	if s.notReserved++; s.notReserved < maxNotReserved {
		log.Warnw("this sp neither reserves nor holds the slot, check again", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
		return false, false
	}
	log.Errorw("this sp neither reserves nor holds the slot, stop the recovery", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
	return false, s.release()
}

// reserveAgain sends a new reservation of the slot if the one of this SP ran its full time and the
// recovery made progress since the last one. It reports whether the slot is reserved. After an error
// it is not known whether it is, and the next check reads the chain and tries again, up to
// maxReserveTries times.
func (s *RecoverFailedObjectScheduler) reserveAgain() (bool, error) {
	expired := s.reservation
	s.reservation = nil
	if expired == nil || time.Now().Add(recoverFailedObjectInterval).Unix() < int64(expired.GetExpirationTime()) {
		return false, nil
	}
	if s.reserveTries >= maxReserveTries {
		log.Errorw("the swap in slot could not be reserved again", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "tries", s.reserveTries)
		return false, nil
	}
	progress, err := s.manager.listRecoverGVGStats(s.vgfID, s.gvgID)
	if err != nil {
		s.reservation = expired
		return false, err
	}
	verified := s.verified.Load()
	if s.reserveTries == 0 && verified == s.verifiedAt && slices.EqualFunc(progress, s.reservedAt, func(a, b *spdb.RecoverGVGStats) bool { return *a == *b }) {
		log.Errorw("the swap in reservation expired and the recovery made no progress during it", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
		return false, nil
	}
	msgReserveSwapIn := &types2.MsgReserveSwapIn{
		StorageProvider:            s.manager.baseApp.OperatorAddress(),
		TargetSpId:                 expired.GetTargetSpId(),
		GlobalVirtualGroupFamilyId: s.vgfID,
		GlobalVirtualGroupId:       s.gvgID,
	}
	err = SendAndConfirmTx(s.manager.baseApp.Consensus(), func() (string, error) {
		return s.manager.baseApp.GfSpClient().ReserveSwapIn(context.Background(), msgReserveSwapIn)
	})
	s.reservedAt, s.verifiedAt = progress, verified
	if err != nil {
		s.reservation = expired
		s.reserveTries++
		return false, err
	}
	log.Warnw("the swap in reservation expired, reserved the slot again", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
	s.reserveTries = 0
	return true, nil
}

// release deletes the recovery progress of the slot. It reports whether that is done.
func (s *RecoverFailedObjectScheduler) release() bool {
	if err := s.manager.releaseRecovery(s.vgfID, s.gvgID); err != nil {
		log.Errorw("failed to release the recovery", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
		return false
	}
	return true
}

// recovered reports whether the recovery of every GVG of the slot, as the chain lists them now, is completed.
func (s *RecoverFailedObjectScheduler) recovered() bool {
	gvgIDs := []uint32{s.gvgID}
	if s.vgfID != 0 {
		vgf, err := s.manager.baseApp.Consensus().QueryVirtualGroupFamily(context.Background(), s.vgfID)
		if err != nil {
			log.Errorw("failed to query virtual group family", "vgf_id", s.vgfID, "error", err)
			return false
		}
		gvgIDs = vgf.GetGlobalVirtualGroupIds()
	}
	for _, gvgID := range gvgIDs {
		gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(gvgID)
		if err != nil || gvgStats.Status != spdb.Completed {
			log.Debugw("the gvg is not completed yet", "gvg_id", gvgID, "error", err)
			return false
		}
	}
	return true
}

// retryFailedObject starts the next try of a previously failed object once no segment of its last try is in the queue.
// The checksum records are read after that, so that they include those of the last try.
// A try that ended without a new checksum record counts as a retry, and the last retry is not followed by another try.
// After an error the object is tried again on the next pass.
func (s *RecoverFailedObjectScheduler) retryFailedObject(objectInfo *types.ObjectInfo, storageParams *types.Params, o *spdb.RecoverFailedObject, segmentCount uint32) error {
	for segmentIdx := uint32(0); segmentIdx < segmentCount; segmentIdx++ {
		if s.manager.recoveryQueue.Has(gfsptask.GfSpRecoverPieceTaskKey(objectInfo.GetBucketName(), objectInfo.GetObjectName(),
			objectInfo.Id.String(), segmentIdx, o.RedundancyIndex)) {
			log.Debugw("the last try of the object is still running", "object_id", o.ObjectID, "segment_idx", segmentIdx)
			return nil
		}
	}
	missing, err := s.missingSegments(objectInfo, o.RedundancyIndex, segmentCount)
	if err != nil {
		return err
	}
	tasks := make([]*gfsptask.GfSpRecoverPieceTask, 0, len(missing))
	for _, segmentIdx := range missing {
		task := &gfsptask.GfSpRecoverPieceTask{}
		task.InitRecoverPieceTask(objectInfo, storageParams, coretask.DefaultSmallerPriority, segmentIdx, o.RedundancyIndex, storageParams.GetMaxSegmentSize(), MaxRecoveryTime, maxRecoveryRetry)
		task.SetBySuccessorSP(true)
		task.SetGVGID(o.VirtualGroupID)
		tasks = append(tasks, task)
	}

	version := objectVersion{objectID: o.ObjectID, version: objectInfo.GetVersion()}
	if last, ok := s.tries[version]; ok && len(missing) >= last {
		o.RetryTime++
		if err = s.manager.baseApp.GfSpDB().UpdateRecoverFailedObject(o); err != nil {
			return err
		}
		delete(s.tries, version)
		if o.RetryTime >= maxRecoveryRetry {
			log.Errorw("the object could not be recovered", "object_id", o.ObjectID, "missing_segments", len(missing))
			return nil
		}
	}

	for i, task := range tasks {
		if err = s.manager.recoveryQueue.Push(task); err != nil {
			if i == 0 {
				return err
			}
			log.Infow("the rest of the object waits for the next try", "object_id", o.ObjectID, "queued", i, "missing_segments", len(missing), "error", err)
			break
		}
	}
	s.tries[version] = len(missing)
	log.Infow("started a try of the object", "object_id", o.ObjectID, "retry", o.RetryTime, "missing_segments", len(missing))
	return nil
}

// missingSegments returns the segments of the object that have no checksum record of its version yet. If every segment
// has one, it returns the last segment, whose task writes the integrity record of the object.
func (s *RecoverFailedObjectScheduler) missingSegments(objectInfo *types.ObjectInfo, redundancyIndex int32, segmentCount uint32) ([]uint32, error) {
	recorded, err := s.manager.baseApp.GfSpDB().ListReplicatePieceSegments(objectInfo.Id.Uint64(), redundancyIndex, objectInfo.GetVersion())
	if err != nil {
		return nil, err
	}
	missing := make([]uint32, 0, segmentCount)
	for segmentIdx := uint32(0); segmentIdx < segmentCount; segmentIdx++ {
		if _, ok := slices.BinarySearch(recorded, segmentIdx); !ok {
			missing = append(missing, segmentIdx)
		}
	}
	if len(missing) == 0 && segmentCount > 0 {
		missing = append(missing, segmentCount-1)
	}
	return missing, nil
}

// seedFailedObjectStats registers stats for objectInfo's current version if it
// isn't already tracked. Without this, a segment failure reported through
// handleFailedRecoverPieceTask for an object driven by this scheduler always
// lands on isRecoverFailed's absent-key branch - which unconditionally reports
// failure, and is blind to which version the failure actually belongs to,
// since RecoverFailedObjectTable itself carries no version. Seeding here at
// least makes the in-memory report resolve against the version this pass is
// actually recovering.
func (s *RecoverFailedObjectScheduler) seedFailedObjectStats(objectInfo *types.ObjectInfo, segmentCount uint32) {
	objectID := objectInfo.Id.Uint64()
	if !s.manager.recoverObjectStats.has(objectID, objectInfo.Version) {
		s.manager.recoverObjectStats.put(objectID, objectInfo.Version, segmentCount)
	}
}

// VerifyGVGScheduler Verify that objects in GVG are recovered successfully or not.
//
// verifying the object existence by querying integrate and piece_hash.
// a recover GVG unit is marked as completed from Processed only when all objects pass the verification.
type VerifyGVGScheduler struct {
	manager              *ManageModular
	gvgID                uint32
	redundancyIndex      int32
	curStartAfter        uint64
	chainHeight          uint64                     // of the current pass, 0 before its start
	verifyFailedObjects  map[uint64]struct{}        // of the current pass
	verifySuccessObjects map[objectVersion]struct{} // cache
	verified             *atomic.Uint64             // counts verifySuccessObjects over all GVGs of the slot
}

func NewVerifyGVGScheduler(m *ManageModular, gvgID uint32, redundancyIndex int32, verified *atomic.Uint64) *VerifyGVGScheduler {
	return &VerifyGVGScheduler{
		manager:              m,
		gvgID:                gvgID,
		redundancyIndex:      redundancyIndex,
		verifyFailedObjects:  make(map[uint64]struct{}),
		verifySuccessObjects: make(map[objectVersion]struct{}),
		verified:             verified,
	}
}

func (s *VerifyGVGScheduler) Start() {
	verifyTicker := time.NewTicker(verifyInterval)
	defer func() {
		s.manager.verifyTerminationSignal.Add(-1)
		log.Infow("finished verify GVG")
		verifyTicker.Stop()
	}()

	for range verifyTicker.C {
		log.Infow("verify gvg scheduler")
		gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Infow("the gvg recovery is released", "gvg_id", s.gvgID)
			return
		}
		if err != nil {
			log.Errorw("failed to get recover gvg stats", "err", err)
			continue
		}
		if gvgStats.Status == spdb.Completed {
			log.Infow("this gvg has been verified", "gvg_id", s.gvgID)
			return
		}
		if gvgStats.Status != spdb.Processed {
			log.Infow("Wait for all objects in GVG to be processed")
			continue
		}
		if s.curStartAfter == 0 && !s.indexCaughtUp() {
			continue
		}
		objects, err := s.manager.baseApp.GfSpClient().ListObjectsInGVG(context.Background(), gvgStats.VirtualGroupID, s.curStartAfter, verifyGVGQueryLimit)
		if err != nil {
			log.Errorw("failed to list object in GVG", "err", err)
			continue
		}

		log.Infow("list objects in GVG", "gvg_id", gvgStats.VirtualGroupID, "start_after", s.curStartAfter, "limit", verifyGVGQueryLimit, "object_num", len(objects))

		// Once iterate all objects in GVG, check all recorded recover-failed objects have been recovered.
		// If there is any object that does not exceed the max retry, will re-start from the beginning object in GVG.
		if len(objects) == 0 {
			s.curStartAfter = 0
			recoverFailedObjectsCount := len(s.verifyFailedObjects)
			needDiscontinueCount := 0
			for objectID := range s.verifyFailedObjects {
				// the object might have been recovered.
				recoverFailedObject, err := s.manager.baseApp.GfSpDB().GetRecoverFailedObject(objectID)
				if err != nil {
					log.Errorw("failed to get recover failed object", "object_id", objectID, "error", err)
					if errors.Is(err, gorm.ErrRecordNotFound) {
						log.Infow("the object is already recovered, record has been removed", "object_id", objectID)
						delete(s.verifyFailedObjects, objectID)
						recoverFailedObjectsCount--
					}
					continue
				}
				// the object might have been deleted or discontinued
				objectInfo, err := s.manager.queryRecoveryObject(objectID)
				if errors.Is(err, errNothingToRecover) {
					log.Infow("the object is deleted, discontinued or empty on chain", "object_id", objectID)
					if err = s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(objectID); err != nil {
						log.Errorw("failed to delete recover failed object record from DB", "object_id", objectID, "error", err)
						continue
					}
					delete(s.verifyFailedObjects, objectID)
					recoverFailedObjectsCount--
					continue
				}
				if err != nil {
					log.Errorw("failed to get object info from chain", "object_id", objectID, "error", err)
					continue
				}

				if recoverFailedObject.RetryTime < maxRecoveryRetry {
					log.Infow("object is sill being recovered", "object_id", objectID, "retry", recoverFailedObject.RetryTime, "max_recovery_retry", maxRecoveryRetry)
					continue
				}
				// if an object exceeds the max recover retry, will not process further, the SP should manually trigger the discontinue object tx.
				// confirm the object is not recovered.
				verified, err := verifyIntegrity(s.manager, objectInfo, s.redundancyIndex)
				if err != nil {
					log.Errorw("failed to verify integrity and piece hash", "object", objectInfo, "error", err)
					continue
				}
				if verified {
					log.Infow("object has been recovered", "object_id", objectID)
					err = s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(objectID)
					if err != nil {
						log.Errorw("failed to delete recover failed object entry", "object_id", objectID)
					}
					recoverFailedObjectsCount--
					delete(s.verifyFailedObjects, objectID)
				} else {
					needDiscontinueCount++
				}
			}

			if recoverFailedObjectsCount == 0 {
				gvgStats.Status = spdb.Completed
				err = s.manager.baseApp.GfSpDB().UpdateRecoverGVGStats(gvgStats)
				if err != nil {
					log.Error("failed to update GVG stats to complete status", "gvgStats", gvgStats)
					continue
				}
				return
			} else if recoverFailedObjectsCount == needDiscontinueCount {
				log.Errorw("remaining objects need to be discontinue", "gvg_id", s.gvgID, "objects_count", needDiscontinueCount)
			}
			// the next pass lists the objects that the GVG has by then
			s.chainHeight = 0
			clear(s.verifyFailedObjects)
		}

		for _, o := range objects {
			objectID := o.Object.ObjectInfo.Id.Uint64()
			if err = s.verifyObject(o.Object.ObjectInfo); err != nil {
				log.Errorw("failed to verify object", "object_id", objectID, "error", err)
				break
			}
			s.curStartAfter = objectID
		}
	}
}

// indexCaughtUp reports whether the block index has reached the height that the chain had at the start of the pass, so
// that the pass sees every object that was sealed before it.
func (s *VerifyGVGScheduler) indexCaughtUp() bool {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryObjectQueryTimeout)
	defer cancel()
	if s.chainHeight == 0 {
		height, err := s.manager.baseApp.Consensus().CurrentHeight(ctx)
		if err != nil {
			log.Errorw("failed to get the chain height", "gvg_id", s.gvgID, "error", err)
			return false
		}
		s.chainHeight = height
	}
	spID, err := s.manager.getSPID()
	if err != nil {
		log.Errorw("failed to get self sp id", "error", err)
		return false
	}
	// the index refuses a height that it has not reached
	if _, err = s.manager.baseApp.GfSpClient().ListSpExitEvents(ctx, s.chainHeight, spID); err != nil {
		log.Infow("wait for the block index to reach the chain", "gvg_id", s.gvgID, "chain_height", s.chainHeight, "error", err)
		return false
	}
	return true
}

// verifyObject checks one object of the GVG and records it as failed if this SP does not hold it.
// An object that is gone from the chain, discontinued or empty only loses its failed record. A version that was held
// before is not checked again.
func (s *VerifyGVGScheduler) verifyObject(listed *types.ObjectInfo) error {
	objectID := listed.Id.Uint64()
	if _, ok := s.verifySuccessObjects[objectVersion{objectID: objectID, version: listed.GetVersion()}]; ok {
		log.Debugw("the object has been verified previously", "object_id", objectID)
		return nil
	}
	objectInfo, err := s.manager.queryRecoveryObject(objectID)
	if errors.Is(err, errNothingToRecover) {
		log.Infow("the object is deleted, discontinued or empty on chain", "object_id", objectID)
		return s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(objectID)
	}
	if err != nil {
		return err
	}
	verified, err := verifyIntegrity(s.manager, objectInfo, s.redundancyIndex)
	if err != nil {
		return err
	}
	if verified {
		version := objectVersion{objectID: objectID, version: objectInfo.GetVersion()}
		if _, ok := s.verifySuccessObjects[version]; !ok {
			s.verifySuccessObjects[version] = struct{}{}
			s.verified.Add(1)
		}
		return nil
	}
	log.Errorw("verified object has not been recovered yet", "object", objectInfo)
	s.verifyFailedObjects[objectID] = struct{}{}
	return s.manager.recordFailedObject(&spdb.RecoverFailedObject{
		ObjectID:        objectID,
		VirtualGroupID:  s.gvgID,
		RedundancyIndex: s.redundancyIndex,
	})
}

// verifyIntegrity reports whether this SP holds the object, as read from the chain: the integrity
// record matches the chain checksum and every stored piece matches the record.
func verifyIntegrity(m *ManageModular, object *types.ObjectInfo, redundancyIndex int32) (bool, error) {
	integrityMeta, err := m.baseApp.GfSpDB().GetObjectIntegrity(object.Id.Uint64(), redundancyIndex)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			log.Errorw("failed to verify the integrity, record not exist", "object_id", object.Id)
			return false, nil
		}
		log.Errorw("failed to get object integrity hash", "objectName:", object.ObjectName, "error", err)
		return false, err
	}
	checksumIndex := redundancyIndex + 1
	if checksumIndex < 0 || int(checksumIndex) >= len(object.GetChecksums()) {
		log.Errorw("failed to verify the integrity, checksum index out of bounds", "object_id", object.Id, "redundancy_index", redundancyIndex)
		return false, nil
	}
	actualChecksum := hash.GenerateIntegrityHash(integrityMeta.PieceChecksumList)
	if !bytes.Equal(actualChecksum, object.GetChecksums()[checksumIndex]) {
		log.Errorw("failed to verify the integrity, checksum mismatch", "object_id", object.Id, "redundancy_index", redundancyIndex)
		return false, nil
	}
	for segmentIdx, checksum := range integrityMeta.PieceChecksumList {
		key := m.baseApp.PieceOp().ChallengePieceKey(object.Id.Uint64(), uint32(segmentIdx), redundancyIndex, object.GetVersion())
		held, err := m.holdsPiece(key, checksum)
		if err != nil {
			log.Errorw("failed to read the stored piece", "object_id", object.Id, "piece_key", key, "error", err)
			return false, err
		}
		if !held {
			log.Errorw("failed to verify the integrity, stored piece missing or damaged", "object_id", object.Id, "piece_key", key)
			return false, nil
		}
	}
	return true, nil
}

// recoveryParams returns the storage params that the object was stored with and its number of segments.
func (m *ManageModular) recoveryParams(object *types.ObjectInfo) (*types.Params, uint32, error) {
	params, err := m.baseApp.Consensus().QueryStorageParamsByTimestamp(context.Background(), object.GetLatestUpdatedTime())
	if err != nil {
		return nil, 0, err
	}
	segmentCount, err := segmentPieceCount(object.GetPayloadSize(), params.GetMaxSegmentSize())
	return params, segmentCount, err
}

func segmentPieceCount(payloadSize uint64, maxSegmentSize uint64) (uint32, error) {
	if maxSegmentSize == 0 {
		return 0, fmt.Errorf("maxSegmentSize cannot be zero")
	}
	count := payloadSize / maxSegmentSize
	if payloadSize%maxSegmentSize > 0 {
		count++
	}
	return uint32(count), nil
}

func SendAndConfirmCompleteSwapInTx(baseApp *gfspapp.GfSpBaseApp, msg *types2.MsgCompleteSwapIn) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().CompleteSwapIn(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send complete swap in", "complete_swap_in_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}
