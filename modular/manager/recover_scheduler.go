package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspapp"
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

	monitorRecoverTimeOut = float64(2) // 2 minute
)

type RecoverVGFScheduler struct {
	manager           *ManageModular
	RecoverSchedulers []*RecoverGVGScheduler
	VerifySchedulers  []*VerifyGVGScheduler
}

func NewRecoverVGFScheduler(m *ManageModular, vgfID uint32) (*RecoverVGFScheduler, error) {
	vgf, err := m.baseApp.Consensus().QueryVirtualGroupFamily(context.Background(), vgfID)
	if err != nil {
		log.Errorw("failed to query virtual group family", "vgf_id", vgfID, "error", err)
		return nil, err
	}
	if vgf == nil {
		log.Errorw("vgf not exist")
		return nil, fmt.Errorf("vgf not exist")
	}
	if len(vgf.GetGlobalVirtualGroupIds()) == 0 {
		_, err = m.baseApp.GfSpClient().CompleteSwapIn(context.Background(), &types2.MsgCompleteSwapIn{
			GlobalVirtualGroupFamilyId: vgfID,
			GlobalVirtualGroupId:       0,
			StorageProvider:            m.baseApp.OperatorAddress(),
		})
		return nil, err
	}
	recoveryGVG := make([]*spdb.RecoverGVGStats, 0, len(vgf.GetGlobalVirtualGroupIds()))
	gvgSchedulers := make([]*RecoverGVGScheduler, 0, len(vgf.GetGlobalVirtualGroupIds()))
	verifySchedulers := make([]*VerifyGVGScheduler, 0, len(vgf.GetGlobalVirtualGroupIds()))

	for _, gvgID := range vgf.GetGlobalVirtualGroupIds() {
		recoveryGVG = append(recoveryGVG, &spdb.RecoverGVGStats{
			VirtualGroupFamilyID: vgfID,
			VirtualGroupID:       gvgID,
			RedundancyIndex:      piecestore.PrimarySPRedundancyIndex,
			StartAfter:           0,
			NextStartAfter:       0,
			Limit:                recoverBatchSize,
			ObjectCount:          0,
		})
		gvgScheduler, err := NewRecoverGVGScheduler(m, vgfID, gvgID, piecestore.PrimarySPRedundancyIndex)
		if err != nil {
			log.Errorw("failed to create RecoverGVGScheduler", "vgf_id", vgfID, "gvg_id", gvgID, "error", err)
			return nil, err
		}
		gvgSchedulers = append(gvgSchedulers, gvgScheduler)

		verifyScheduler, err := NewVerifyGVGScheduler(m, gvgID, piecestore.PrimarySPRedundancyIndex)
		if err != nil {
			log.Errorw("failed to create VerifyGVGScheduler", "vgf_id", vgfID, "gvg_id", gvgID, "error", err)
			return nil, err
		}
		verifySchedulers = append(verifySchedulers, verifyScheduler)
	}
	err = m.baseApp.GfSpDB().SetRecoverGVGStats(recoveryGVG)
	if err != nil {
		log.Errorw("failed to set recover gvg stats", "vgf_id", vgfID, "error", err)
		return nil, err
	}
	return &RecoverVGFScheduler{
		manager:           m,
		RecoverSchedulers: gvgSchedulers,
		VerifySchedulers:  verifySchedulers,
	}, nil
}

func (s *RecoverVGFScheduler) Start() {
	for _, g := range s.RecoverSchedulers {
		log.Infow("started recover scheduler for %d", "gvg_id", g.gvgID)
		go g.Start()
	}
	for _, v := range s.VerifySchedulers {
		log.Infow("started verify gvg scheduler for %d", "gvg_id", v.gvgID)
		go v.Start()
	}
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

func NewRecoverGVGScheduler(m *ManageModular, vgfID, gvgID uint32, redundancyIndex int32) (*RecoverGVGScheduler, error) {
	if vgfID == 0 {
		err := m.baseApp.GfSpDB().SetRecoverGVGStats([]*spdb.RecoverGVGStats{{
			VirtualGroupFamilyID: vgfID,
			VirtualGroupID:       gvgID,
			RedundancyIndex:      redundancyIndex,
			StartAfter:           0,
			NextStartAfter:       0,
			Limit:                recoverBatchSize,
		}})
		if err != nil {
			return nil, err
		}
	}
	return &RecoverGVGScheduler{
		manager:               m,
		currentBatchObjectIDs: make(map[objectVersion]struct{}),
		gvgID:                 gvgID,
		redundancyIndex:       redundancyIndex,
	}, nil
}

func (s *RecoverGVGScheduler) Start() {
	defer s.manager.recoverProcessCount.Add(-1)
	storageParams, err := s.manager.baseApp.Consensus().QueryStorageParams(context.Background())
	if err != nil {
		log.Errorw("failed to get storage params", "err", err)
		return
	}
	maxSegmentSize := storageParams.GetMaxSegmentSize()

	gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
	if err != nil {
		log.Errorw("failed to get gvg stats", "err", err)
		return
	}
	if gvgStats.Status != spdb.Processing {
		log.Infow("the gvg is already processed")
		return
	}
	recoverTicker := time.NewTicker(recoverInterval)
	defer recoverTicker.Stop()
	limit := gvgStats.Limit

	recoveryCompacity := s.manager.recoveryQueue.Cap()

	for range recoverTicker.C {
		gvgStats, err = s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
		if err != nil {
			log.Errorw("failed to get gvg stats", "err", err)
			continue
		}
		if gvgStats.Status != spdb.Processing {
			log.Infow("the gvg is already processed", "gvg_id", s.gvgID)
			return
		}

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
			segmentCount, err := segmentPieceCount(objectInfo.PayloadSize, maxSegmentSize)
			if err != nil {
				log.Errorw("invalid max segment size from storage params", "object_id", objectID, "max_segment_size", maxSegmentSize, "err", err)
				continue
			}
			_, ok := s.currentBatchObjectIDs[objectVersion{objectID: objectID, version: objectInfo.Version}]
			if ok {
				log.Infow("the object is in processing", "object_id", objectID, "segment_count", segmentCount)
				continue
			}

			log.Infow("starting to recover object", "object_id", objectID, "segment_count", segmentCount)

			curRecoveryTaskNum := s.manager.recoveryQueue.Len()
			if int(segmentCount) >= recoveryCompacity {
				o := &spdb.RecoverFailedObject{
					ObjectID:        objectID,
					VirtualGroupID:  object.Gvg.Id,
					RedundancyIndex: gvgStats.RedundancyIndex,
				}
				err = s.manager.baseApp.GfSpDB().InsertRecoverFailedObject(o)
				if err != nil {
					log.Errorw("failed to insert recover_failed_object", "object_id", objectID, "error", err)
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

			if !s.queueRecoveryObject(objectInfo, storageParams, maxSegmentSize, segmentCount) {
				failedObject := &spdb.RecoverFailedObject{
					ObjectID:        objectID,
					VirtualGroupID:  object.Gvg.Id,
					RedundancyIndex: gvgStats.RedundancyIndex,
				}
				if err = s.manager.baseApp.GfSpDB().InsertRecoverFailedObject(failedObject); err != nil {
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
			if errors.Is(err, ErrRepeatedTask) {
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
				if err := s.manager.baseApp.GfSpDB().InsertRecoverFailedObject(failedObject); err != nil {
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
		gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
		if err != nil {
			continue
		}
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

// RecoverFailedObjectScheduler is used to scan the failed_object table for failed object entries, and retry the object recovery
// the entries are inserted from
// (1) RecoverGVGScheduler: Objects failed to recover.
// (2) VerifyGVGScheduler: Objects are found to be missed when re-verify by calling api ListObjectsInGVG that verifying the object existence by querying integrate
//
// A GVG is marked as completed from Processed only when all objects pass the verification.
type RecoverFailedObjectScheduler struct {
	manager *ManageModular
	vgfID   uint32
	gvgID   uint32
}

func NewRecoverFailedObjectScheduler(m *ManageModular, vgfID, gvgID uint32) *RecoverFailedObjectScheduler {
	return &RecoverFailedObjectScheduler{
		manager: m,
		vgfID:   vgfID,
		gvgID:   gvgID,
	}
}

func (s *RecoverFailedObjectScheduler) Start() {
	storageParams, err := s.manager.baseApp.Consensus().QueryStorageParams(context.Background())
	if err != nil {
		return
	}
	maxSegmentSize := storageParams.GetMaxSegmentSize()

	ticker := time.NewTicker(recoverFailedObjectInterval)
	defer func() {
		ticker.Stop()
	}()

	for range ticker.C {
		if s.manager.verifyTerminationSignal.Load() == 0 {
			log.Infow("all Verify process exited")
			if s.vgfID != 0 {
				_, err = s.manager.baseApp.Consensus().QuerySwapInInfo(context.Background(), s.vgfID, 0)
			} else {
				_, err = s.manager.baseApp.Consensus().QuerySwapInInfo(context.Background(), 0, s.gvgID)
			}
			log.Debugw("query swapIn info", "vgf_id", s.vgfID, "gvg_id", s.gvgID, "error", err)
			if err != nil {
				if strings.Contains(err.Error(), "swap in info not exist") {
					log.Infow("SwapIn is already completed", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
					return
				}
				continue
			}

			var msgCompleteSwapIn *types2.MsgCompleteSwapIn
			// confirmed vgf or gvg are all completed.
			if s.vgfID != 0 {
				vgf, err := s.manager.baseApp.Consensus().QueryVirtualGroupFamily(context.Background(), s.vgfID)
				if err != nil {
					log.Errorw("failed to query virtual group family", "vgf_id", s.vgfID, "error", err)
					continue
				}
				gvgIDs := vgf.GetGlobalVirtualGroupIds()
				if len(gvgIDs) == 0 {
					log.Debugw("there is no gvg in family", "vgf", s.vgfID)
					return
				}
				for _, gvgID := range gvgIDs {
					gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(gvgID)
					if err != nil {
						log.Errorw("failed to get gvg stats", "err", err)
						return
					}
					// if there is gvg not completed yet, should not send the complete swap in tx for vgf
					if gvgStats.Status != spdb.Completed {
						log.Errorw("the gvg is not completed yet", "gvg_id", gvgID)
						return
					}
				}
				msgCompleteSwapIn = &types2.MsgCompleteSwapIn{
					GlobalVirtualGroupFamilyId: s.vgfID,
				}
			} else {
				gvgStats, err := s.manager.baseApp.GfSpDB().GetRecoverGVGStats(s.gvgID)
				if err != nil {
					log.Errorw("failed to get gvg stats", "err", err)
					return
				}
				if gvgStats.Status != spdb.Completed {
					log.Errorw("the gvg is not completed yet", "gvg_id", s.gvgID)
					return
				}
				msgCompleteSwapIn = &types2.MsgCompleteSwapIn{
					GlobalVirtualGroupId: s.gvgID,
				}
			}
			log.Infow("start to send complete swap in tx", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
			err := SendAndConfirmCompleteSwapInTx(s.manager.baseApp, msgCompleteSwapIn)
			if err != nil {
				log.Errorw("failed to send complete swap in", "complete_swap_in_msg", msgCompleteSwapIn, "error", err)
				continue
			}
			log.Infow("succeed to complete swap in tx", "vgf_id", s.vgfID, "gvg_id", s.gvgID)
			return
		}
		recoverFailedObjects, err := s.manager.baseApp.GfSpDB().GetRecoverFailedObjects(maxRecoveryRetry, recoverBatchSize)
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
			if errors.Is(err, errRecoveryObjectDeleted) {
				log.Infow("the object has been deleted from chain", "object_id", o.ObjectID)
				if err = s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(o.ObjectID); err != nil {
					log.Errorw("failed to delete recover failed object entry", "object_id", o.ObjectID, "error", err)
				}
				continue
			}
			if err != nil {
				log.Errorw("failed to get object info", "object_id", o.ObjectID, "err", err)
				continue
			}
			segmentCount, err := segmentPieceCount(objectInfo.PayloadSize, maxSegmentSize)
			if err != nil {
				log.Errorw("invalid max segment size from storage params", "object_id", o.ObjectID, "max_segment_size", maxSegmentSize, "err", err)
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
				err = s.manager.baseApp.GfSpDB().DeleteRecoverFailedObject(o.ObjectID)
				if err != nil {
					log.Errorw("failed to delete recover failed object entry", "object_id", o.ObjectID)
					continue
				}
				continue
			}

			s.seedFailedObjectStats(objectInfo, segmentCount)

			if !s.queueFailedObjectRecovery(objectInfo, storageParams, o, maxSegmentSize, segmentCount) {
				break out
			}
			o.RetryTime++
			err = s.manager.baseApp.GfSpDB().UpdateRecoverFailedObject(o)
			if err != nil {
				log.Errorw("failed to update the recover failed object", "object_id", objectInfo.Id)
				break
			}
		}
	}
}

// queueFailedObjectRecovery re-queues the recovery tasks for a previously failed
// object's segments that have not been recovered yet. It returns false if any
// segment could not be verified or enqueued, so the caller leaves the object's
// retry count untouched and re-attempts the whole object again on the next pass,
// instead of treating a partial, failed attempt as a completed one.
func (s *RecoverFailedObjectScheduler) queueFailedObjectRecovery(objectInfo *types.ObjectInfo, storageParams *types.Params, o *spdb.RecoverFailedObject, maxSegmentSize uint64, segmentCount uint32) bool {
	for segmentIdx := uint32(0); segmentIdx < segmentCount; segmentIdx++ {
		_, err := s.manager.baseApp.GfSpDB().GetReplicatePieceChecksum(objectInfo.Id.Uint64(), segmentIdx, o.RedundancyIndex)
		if err == nil {
			log.Infow("piece is already recovered,", "object_id", objectInfo.Id, "segmentIdx", segmentIdx)
			continue
		}
		if err != gorm.ErrRecordNotFound {
			log.Infow("failed to get piece hash from DB", "object_id", objectInfo.Id, "segmentIdx", segmentIdx, "error", err)
			return false
		}
		task := &gfsptask.GfSpRecoverPieceTask{}
		task.InitRecoverPieceTask(objectInfo, storageParams, coretask.DefaultSmallerPriority, segmentIdx, o.RedundancyIndex, maxSegmentSize, MaxRecoveryTime, maxRecoveryRetry)
		task.SetBySuccessorSP(true)
		task.SetGVGID(o.VirtualGroupID)
		if err := s.manager.recoveryQueue.Push(task); err != nil {
			log.Errorw("failed to push to recovery queue", "object_id", objectInfo.Id, "segmentIdx", segmentIdx, "error", err)
			if errors.Is(err, ErrRepeatedTask) {
				continue
			}
			return false
		}
		log.Infow("pushed piece to recover queue", "object_id", objectInfo.Id, "segmentIdx", segmentIdx)
	}
	return true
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
	verifyFailedObjects  map[uint64]struct{}
	verifySuccessObjects map[uint64]struct{} // cache
}

func NewVerifyGVGScheduler(m *ManageModular, gvgID uint32, redundancyIndex int32) (*VerifyGVGScheduler, error) {
	return &VerifyGVGScheduler{
		manager:              m,
		gvgID:                gvgID,
		redundancyIndex:      redundancyIndex,
		verifyFailedObjects:  make(map[uint64]struct{}),
		verifySuccessObjects: make(map[uint64]struct{}),
	}, nil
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
				if errors.Is(err, errRecoveryObjectDeleted) {
					log.Infow("the object has been deleted from chain", "object_id", objectID)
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
				log.Errorw("remaining objects need to be discontinue", "objects_count", needDiscontinueCount)
				return
			}
		}

		for _, o := range objects {
			objectID := o.Object.ObjectInfo.Id.Uint64()
			if err = s.verifyObject(objectID); err != nil {
				log.Errorw("failed to verify object", "object_id", objectID, "error", err)
				break
			}
			s.curStartAfter = objectID
		}
	}
}

// verifyObject checks one object of the GVG and records it as failed if this SP does not hold it.
// An object that is gone from the chain only loses its failed record.
func (s *VerifyGVGScheduler) verifyObject(objectID uint64) error {
	if _, ok := s.verifySuccessObjects[objectID]; ok {
		log.Debugw("the object has been verified previously", "object_id", objectID)
		return nil
	}
	objectInfo, err := s.manager.queryRecoveryObject(objectID)
	if errors.Is(err, errRecoveryObjectDeleted) {
		log.Infow("the object has been deleted from chain", "object_id", objectID)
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
		s.verifySuccessObjects[objectID] = struct{}{}
		return nil
	}
	log.Errorw("verified object has not been recovered yet", "object", objectInfo)
	s.verifyFailedObjects[objectID] = struct{}{}
	return s.manager.baseApp.GfSpDB().InsertRecoverFailedObject(&spdb.RecoverFailedObject{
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
