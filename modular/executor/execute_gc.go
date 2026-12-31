package executor

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/modular/manager"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	"github.com/mocachain/moca-storage-provider/util"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

type GCWorker struct {
	e *ExecuteModular
}

// NewGCWorker returns gc worker instance.
func NewGCWorker(e *ExecuteModular) *GCWorker {
	return &GCWorker{
		e: e,
	}
}

// deleteObjectPiecesAndIntegrityMeta used by gcZombiePiece
func (gc *GCWorker) deleteObjectPiecesAndIntegrityMeta(ctx context.Context, integrityMeta *corespdb.IntegrityMeta, objectVersion int64) error {
	objID := integrityMeta.ObjectID
	redundancyIdx := integrityMeta.RedundancyIndex
	maxSegment := len(integrityMeta.PieceChecksumList)

	// delete object pieces
	for segmentIdx := uint32(0); segmentIdx <= uint32(maxSegment); segmentIdx++ {
		gc.deletePiece(ctx, objID, objectVersion, segmentIdx, redundancyIdx)
	}

	// delete integrity meta
	err := gc.e.baseApp.GfSpDB().DeleteObjectIntegrity(objID, redundancyIdx)
	log.CtxDebugw(ctx, "succeed to delete all object segment and integrity meta", "object_id", objID, "integrity_meta", integrityMeta, "error", err)

	return nil
}

func (gc *GCWorker) deleteObjectSegmentsAndIntegrity(ctx context.Context, objectInfo *storagetypes.ObjectInfo) error {
	var (
		storageParams *storagetypes.Params
		err           error
	)
	if storageParams, err = gc.e.baseApp.Consensus().QueryStorageParamsByTimestamp(
		context.Background(), objectInfo.GetLatestUpdatedTime()); err != nil {
		log.Errorw("failed to query storage params", "error", err)
		return errors.New("failed to query storage params")
	}
	segmentCount := gc.e.baseApp.PieceOp().SegmentPieceCount(objectInfo.GetPayloadSize(),
		storageParams.VersionedParams.GetMaxSegmentSize())
	for segIdx := uint32(0); segIdx < segmentCount; segIdx++ {
		pieceKey := gc.e.baseApp.PieceOp().SegmentPieceKey(objectInfo.Id.Uint64(), segIdx, objectInfo.Version)
		deleteErr := gc.e.baseApp.PieceStore().DeletePiece(ctx, pieceKey)
		log.CtxDebugw(ctx, "delete the primary sp segment", "object_info", objectInfo, "piece_key", pieceKey, "error", deleteErr)
		err = errors.Join(err, deleteErr)
	}
	if err != nil {
		return err // the integrity meta stays as long as a segment does
	}
	err = gc.e.baseApp.GfSpDB().DeleteObjectIntegrity(objectInfo.Id.Uint64(), piecestore.PrimarySPRedundancyIndex)
	log.CtxDebugw(ctx, "delete the object and integrity meta", "object_info", objectInfo, "error", err)
	return err
}

// deletePiece delete single piece if meta data or chain has object info
func (gc *GCWorker) deletePiece(ctx context.Context, objID uint64, objectVersion int64, segmentIdx uint32, redundancyIdx int32) {
	var pieceKey string
	if redundancyIdx != piecestore.PrimarySPRedundancyIndex {
		pieceKey = gc.e.baseApp.PieceOp().ECPieceKey(objID, segmentIdx, uint32(redundancyIdx), objectVersion)
	} else {
		pieceKey = gc.e.baseApp.PieceOp().SegmentPieceKey(objID, segmentIdx, objectVersion)
	}
	deleteErr := gc.e.baseApp.PieceStore().DeletePiece(ctx, pieceKey)
	log.CtxDebugw(ctx, "succeed to delete the sp piece", "object_id", objID,
		"piece_key", pieceKey, "error", deleteErr)
}

// deletePieceAndPieceChecksum delete single piece and it's corresponding piece checksum
func (gc *GCWorker) deletePieceAndPieceChecksum(ctx context.Context, piece *spdb.GCPieceMeta) error {
	objID := piece.ObjectID
	segmentIdx := piece.SegmentIndex
	redundancyIdx := piece.RedundancyIndex
	version := piece.Version
	log.CtxInfow(ctx, "start to delete piece and piece checksum", "object_id", objID, "segmentIdx", segmentIdx, "redundancyIdx", redundancyIdx)

	gc.deletePiece(ctx, piece.ObjectID, version, piece.SegmentIndex, piece.RedundancyIndex)
	err := gc.e.baseApp.GfSpDB().DeleteReplicatePieceChecksum(objID, segmentIdx, redundancyIdx)
	if err != nil {
		log.Debugf("failed to delete replicate piece checksum", "object_id", objID)
		return err
	}
	log.CtxDebugw(ctx, "succeed to delete and piece checksum", "object_id", objID, "piece_meta", piece, "error", err)
	return nil
}

// gvgOnChain returns the gvg that the chain has for the object of the index. It returns nil if a piece of the slot may
// still be needed: the chain doesn't have the object, the object is not sealed, or the slot is a secondary one and the
// object is being updated or has another version. All versions of an object have the same primary SP, the one of the
// bucket's family. It returns manager.ErrBucketMigrating while the bucket is migrating.
func (gc *GCWorker) gvgOnChain(ctx context.Context, indexed *storagetypes.ObjectInfo, redundancyIndex int32) (*virtualgrouptypes.GlobalVirtualGroup, error) {
	// the bucket comes first: a migration that ends between the two queries has moved the object by the second one
	bucketInfo, err := gc.e.baseApp.Consensus().QueryBucketInfo(ctx, indexed.GetBucketName())
	if err != nil {
		return nil, err
	}
	objectInfo, gvg, err := gc.e.baseApp.Consensus().QueryObjectInfoAndGVG(ctx, indexed.GetBucketName(), indexed.GetObjectName())
	if err != nil {
		if strings.Contains(err.Error(), "No such object") { // the gc of deleted objects deletes the pieces
			return nil, nil
		}
		return nil, err
	}
	if bucketInfo.GetBucketStatus() == storagetypes.BUCKET_STATUS_MIGRATING {
		return nil, manager.ErrBucketMigrating
	}
	otherVersion := objectInfo.GetIsUpdating() || objectInfo.GetVersion() != indexed.GetVersion()
	if !objectInfo.Id.Equal(indexed.Id) || (otherVersion && redundancyIndex != piecestore.PrimarySPRedundancyIndex) {
		log.CtxInfow(ctx, "keep the piece, the chain has the object in another state", "indexed", indexed, "on_chain", objectInfo)
		return nil, nil
	}
	return gvg, nil
}

func (gc *GCWorker) getGvgAndSpId(ctx context.Context, objectInfo *storagetypes.ObjectInfo) (*metadatatypes.Bucket, *virtualgrouptypes.GlobalVirtualGroup, uint32, error) {
	bucketInfo, err := gc.e.baseApp.GfSpClient().GetBucketInfoByBucketName(ctx, objectInfo.BucketName)
	if err != nil || bucketInfo == nil {
		log.Errorw("failed to get bucket by bucket name", "bucket", bucketInfo, "bucket_name", objectInfo.BucketName, "error", err)
		return nil, nil, 0, err
	}

	// piece
	gvg, err := gc.e.baseApp.GfSpClient().GetGlobalVirtualGroup(ctx, bucketInfo.BucketInfo.Id.Uint64(), objectInfo.LocalVirtualGroupId)
	if err != nil {
		log.Errorw("failed to get global virtual group", "bucket", bucketInfo, "object", objectInfo, "error", err)
		return bucketInfo, nil, 0, err
	}

	// gvg
	spID, err := gc.e.getSPID()
	if err != nil {
		log.Errorw("failed to get sp id", "error", err)
		return bucketInfo, gvg, 0, err
	}

	return bucketInfo, gvg, spID, nil
}

// checkGVGMatchSP returns ErrInvalidRedundancyIndex if another SP holds the slot that the pieces of the object are
// for, so this SP doesn't need them. The index only selects the objects to look at, the chain decides. Another error
// means that nothing is decided yet.
func (gc *GCWorker) checkGVGMatchSP(ctx context.Context, objectInfo *storagetypes.ObjectInfo, redundancyIndex int32) error {
	bucketInfo, gvg, spID, err := gc.getGvgAndSpId(ctx, objectInfo)
	if err != nil || bucketInfo == nil || gvg == nil {
		log.CtxErrorw(ctx, "failed to get gvg and sp id", "object", objectInfo, "bucket", bucketInfo, "error", err)
		return err
	}

	if objectInfo.GetObjectStatus() != storagetypes.OBJECT_STATUS_SEALED {
		return nil
	}
	if bucketInfo.GetBucketInfo().GetBucketStatus() == storagetypes.BUCKET_STATUS_MIGRATING {
		return manager.ErrBucketMigrating
	}

	if slotHolder(gvg, redundancyIndex) == spID {
		return nil
	}
	chainGVG, err := gc.gvgOnChain(ctx, objectInfo, redundancyIndex)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get the gvg of the object from chain", "object", objectInfo, "error", err)
		return err
	}
	holder := slotHolder(chainGVG, redundancyIndex)
	if holder == 0 || holder == spID {
		log.CtxInfow(ctx, "keep the piece, the chain has no other holder of the slot",
			"redundancy_index", redundancyIndex, "gvg", gvg, "chain_gvg", chainGVG)
		return nil
	}

	familyID, gvgID := virtualgrouptypes.NoSpecifiedFamilyID, chainGVG.GetId()
	if redundancyIndex == piecestore.PrimarySPRedundancyIndex {
		familyID, gvgID = chainGVG.GetFamilyId(), virtualgrouptypes.NoSpecifiedGVGId
	}
	swapInInfo, err := gc.e.baseApp.Consensus().QuerySwapInInfo(ctx, familyID, gvgID)
	if err != nil && !strings.Contains(err.Error(), "swap in info not exist") {
		return err
	}
	if err == nil && swapInInfo.SuccessorSpId == spID && swapInInfo.TargetSpId == holder {
		return nil
	}
	if err != nil && gc.isRecovering(chainGVG.GetId(), redundancyIndex) {
		return nil
	}
	if gc.isTakingOver(chainGVG, redundancyIndex, holder, spID) {
		return nil
	}
	log.CtxInfow(ctx, "the piece isn't in correct location, will be delete",
		"object_info", objectInfo, "redundancy_index", redundancyIndex, "gvg", chainGVG, "sp_id", spID)
	return ErrInvalidRedundancyIndex
}

// slotHolder returns the id of the SP that holds a slot of the gvg, or 0 if the gvg doesn't have it.
func slotHolder(gvg *virtualgrouptypes.GlobalVirtualGroup, redundancyIndex int32) uint32 {
	if redundancyIndex == piecestore.PrimarySPRedundancyIndex {
		return gvg.GetPrimarySpId()
	}
	if redundancyIndex < 0 || int(redundancyIndex) >= len(gvg.GetSecondarySpIds()) {
		return 0
	}
	return gvg.GetSecondarySpIds()[redundancyIndex]
}

// isRecovering reports whether this SP has a swap-in recovery of the GVG at the redundancy index. It also
// reports true when the recovery progress cannot be read.
func (gc *GCWorker) isRecovering(gvgID uint32, redundancyIndex int32) bool {
	gvgStats, err := gc.e.baseApp.GfSpDB().GetRecoverGVGStats(gvgID)
	if err != nil {
		return !errors.Is(err, gorm.ErrRecordNotFound)
	}
	return gvgStats.RedundancyIndex == redundancyIndex
}

// isTakingOver reports whether this SP has a migrate unit of the slot from the SP that holds it: this SP is the successor
// of a swap-out, and copies the pieces before it completes the swap-out. It also reports true when the unit cannot be
// read.
func (gc *GCWorker) isTakingOver(gvg *virtualgrouptypes.GlobalVirtualGroup, redundancyIndex int32, holder, spID uint32) bool {
	unit, err := gc.e.baseApp.GfSpDB().QueryMigrateGVGUnit(
		manager.MakeGVGMigrateKey(gvg.GetId(), gvg.GetFamilyId(), redundancyIndex))
	if err != nil {
		return !errors.Is(err, gorm.ErrRecordNotFound)
	}
	return unit.SrcSPID == holder && unit.DestSPID == spID
}

// isCanceled reports whether the manager has answered a report with ErrCanceledTask. The error comes with the
// response, so it is another value with the same code.
func isCanceled(err error) bool {
	return gfsperrors.MakeGfSpError(err).GetInnerCode() == manager.ErrCanceledTask.GetInnerCode()
}

func (e *ExecuteModular) HandleGCObjectTask(ctx context.Context, task coretask.GCObjectTask) {
	done, err := e.gcDeletedObjects(ctx, task)
	if done {
		task.SetCurrentBlockNumber(task.GetEndBlockNumber() + 1)
	} else {
		task.SetError(err)
	}
	reportErr := e.ReportTask(ctx, task)
	log.CtxDebugw(ctx, "gc object task", "task_info", task.Info(), "done", done, "error", err, "report_error", reportErr)
}

// gcDeletedObjects deletes what the SP stores of the objects that were deleted in the block range of the task. The
// metadata lists them in parts and returns the block that each part ends with. The current block of the task is the
// block that the list starts with if the task runs again. It returns whether the range is done.
func (e *ExecuteModular) gcDeletedObjects(ctx context.Context, task coretask.GCObjectTask) (bool, error) {
	for start := max(task.GetStartBlockNumber(), task.GetCurrentBlockNumber()); start <= task.GetEndBlockNumber(); {
		objects, listedBlock, err := e.baseApp.GfSpClient().ListDeletedObjectsByBlockNumberRange(ctx,
			e.baseApp.OperatorAddress(), start, task.GetEndBlockNumber(), true)
		if err != nil {
			log.CtxErrorw(ctx, "failed to query deleted object list", "task_info", task.Info(), "error", err)
			return false, err
		}
		if listedBlock < start {
			log.CtxInfow(ctx, "metadata is not latest, try again later", "listed_block", listedBlock, "task_info", task.Info())
			return false, nil
		}
		for _, object := range objects {
			objectInfo := object.GetObjectInfo()
			deleted, err := e.gcDeletedObject(ctx, objectInfo.Id.Uint64())
			if err != nil {
				return false, err
			}
			if !deleted {
				continue
			}
			task.SetCurrentBlockNumber(uint64(object.GetUpdateAt()))
			metrics.GCObjectCounter.WithLabelValues(e.Name()).Inc()
			if isCanceled(e.ReportTask(ctx, task)) {
				log.CtxErrorw(ctx, "gc object task has been canceled", "current_gc_object_info", objectInfo, "task_info", task.Info())
				return false, nil
			}
			log.CtxDebugw(ctx, "succeed to gc an object", "object_info", objectInfo, "deleted_at_block_id", object.GetUpdateAt())
		}
		start = listedBlock + 1
		task.SetCurrentBlockNumber(start)
	}
	return true, nil
}

// gcDeletedObject deletes the pieces and the integrity metas that the SP stores of an object, if the chain no longer
// has the object. It returns whether it deleted them.
func (e *ExecuteModular) gcDeletedObject(ctx context.Context, objectID uint64) (bool, error) {
	if _, err := e.baseApp.Consensus().QueryObjectInfoByID(ctx, util.Uint64ToString(objectID)); err == nil {
		log.CtxInfow(ctx, "skip gc object that still exists on chain", "object_id", objectID)
		return false, nil
	} else if !strings.Contains(err.Error(), "No such object") {
		log.CtxErrorw(ctx, "failed to confirm object deletion on chain", "object_id", objectID, "error", err)
		return false, err
	}
	for _, prefix := range []string{fmt.Sprintf("s%d_", objectID), fmt.Sprintf("e%d_", objectID)} {
		deletedSize, err := e.baseApp.PieceStore().DeletePiecesByPrefix(ctx, prefix)
		log.CtxDebugw(ctx, "delete the pieces of a deleted object", "piece_key_prefix", prefix, "deleted_size", deletedSize, "error", err)
		if err != nil {
			return false, err
		}
	}
	if err := e.baseApp.GfSpDB().DeleteObjectIntegrity(objectID, corespdb.AllRedundancyIndexes); err != nil {
		log.CtxErrorw(ctx, "failed to delete the integrity metas of a deleted object", "object_id", objectID, "error", err)
		return false, err
	}
	return true, nil
}

func (e *ExecuteModular) HandleGCZombiePieceTask(ctx context.Context, task coretask.GCZombiePieceTask) {
	var (
		err                             error
		waitingVerifyGCIntegrityObjects []*corespdb.IntegrityMeta
	)

	reportProgress := func() {
		reportErr := e.ReportTask(ctx, task)
		log.CtxDebugw(ctx, "gc zombie piece task report progress", "task_info", task.Info(), "error", reportErr)
	}

	defer func() {
		if err == nil { // succeed
			reportProgress()
		} else { // failed
			task.SetError(err)
			reportProgress()
		}
		log.CtxDebugw(ctx, "gc zombie piece task", "task_info", task.Info(),
			"waiting_gc_object_number", len(waitingVerifyGCIntegrityObjects), "error", err)
	}()

	// verify zombie piece via IntegrityMetaTable
	if err = e.gcZombiePieceFromIntegrityMeta(ctx, task); err != nil {
		log.CtxErrorw(ctx, "failed to gc zombie piece from integrity meta", "task_info", task.Info(), "error", err)
		return
	}
	// verify and delete zombie piece via piece hash
	if err = e.gcZombiePieceFromPieceHash(ctx, task); err != nil {
		log.CtxErrorw(ctx, "failed to gc zombie piece from piece hash", "task_info", task.Info(), "error", err)
		return
	}
}

func (e *ExecuteModular) HandleGCMetaTask(ctx context.Context, task coretask.GCMetaTask) {
	var err error
	reportProgress := func() {
		reportErr := e.ReportTask(ctx, task)
		log.CtxDebugw(ctx, "gc meta task report progress", "task_info", task.Info(), "error", reportErr)
	}

	defer func() {
		if err == nil { // succeed
			reportProgress()
		} else { // failed
			task.SetError(err)
			reportProgress()
		}
		log.CtxDebugw(ctx, "succeed to run gc meta task", "task_info", task.Info(), "error", err)
	}()

	go e.gcMetaBucketTraffic(ctx, task)
	go e.gcMetaReadRecord(ctx, task)
}

func (e *ExecuteModular) gcMetaBucketTraffic(ctx context.Context, task coretask.GCMetaTask) error {
	now := time.Now()
	daysAgo := now.Add(-time.Duration(e.bucketTrafficKeepLatestDay) * 24 * time.Hour)
	yearMonth := sqldb.TimeToYearMonth(daysAgo)
	err := e.baseApp.GfSpDB().DeleteExpiredBucketTraffic(yearMonth)
	if err != nil {
		log.CtxErrorw(ctx, "failed to delete expired bucket traffic", "error", err)
		return err
	}

	log.CtxInfow(ctx, "succeed to delete bucket traffic", "task", task, "days_ago", daysAgo, "year_month", yearMonth)
	return nil
}

func (e *ExecuteModular) gcMetaReadRecord(ctx context.Context, task coretask.GCMetaTask) error {
	now := time.Now()
	daysAgo := now.Add(-time.Duration(e.readRecordKeepLatestDay) * time.Hour * 24)

	err := e.baseApp.GfSpDB().DeleteExpiredReadRecord(uint64(daysAgo.UnixMicro()), e.readRecordDeleteLimit)
	if err != nil {
		log.CtxErrorw(ctx, "failed to delete expired read record", "error", err)
		return err
	}
	log.CtxInfow(ctx, "succeed to delete expired read record", "task", task, "daysAgo", daysAgo)
	return nil
}

func (e *ExecuteModular) HandleGCBucketMigrationBucket(ctx context.Context, task coretask.GCBucketMigrationTask) {
	var (
		gvgList         []*virtualgrouptypes.GlobalVirtualGroup
		err             error
		objectErr       error  // the first error of an object, the other objects are still handled
		limit           uint32 = 100
		objectList      []*metadatatypes.ObjectDetails
		gcNum           uint64 = 0
		bucketInfo      *storagetypes.BucketInfo
		gcFinisheGvgNum uint64 = 0
		gvgTotalNum     uint64 = 0
	)
	bucketID := task.GetBucketID()

	reportProgress := func() bool {
		reportErr := e.ReportTask(ctx, task)
		log.CtxDebugw(ctx, "gc object task report progress", "task_info", task.Info(), "error", reportErr)
		return isCanceled(reportErr)
	}
	defer func() {
		task.SetTotalGvgNum(gvgTotalNum)
		task.SetGCFinishedGvgNum(gcFinisheGvgNum)
		if err == nil { // succeed
			task.SetFinished(true)
			reportProgress()
		} else { // failed
			task.SetError(err)
			reportProgress()
		}
		log.CtxDebugw(ctx, "succeed to report gc bucket migration task", "task_info", task.Info(),
			"bucket_id", bucketID, "gc_num", gcNum, "error", err)
	}()

	// list gvg
	if gvgList, err = e.baseApp.GfSpClient().ListGlobalVirtualGroupsByBucket(ctx, bucketID); err != nil {
		log.CtxErrorw(ctx, "failed to list global virtual group by bucket id", "bucket_id", bucketID, "error", err)
		return
	}

	// current chain's gvg info compare metadata info
	if bucketInfo, err = e.baseApp.Consensus().QueryBucketInfoById(ctx, bucketID); err != nil || bucketInfo == nil {
		log.Errorw("failed to get bucket by bucket name", "bucket_id", bucketID, "error", err)
		return
	}
	if bucketInfo.GetBucketStatus() == storagetypes.BUCKET_STATUS_MIGRATING {
		err = manager.ErrBucketMigrating
		return
	}
	vgfID := bucketInfo.GetGlobalVirtualGroupFamilyId()
	log.CtxInfow(ctx, "begin to gc bucket migration by bucket id", "bucket_id", bucketID, "gvgList", gvgList, "vgfID", vgfID, "error", err)

	gvgTotalNum = uint64(len(gvgList))

	for _, gvg := range gvgList {
		if gvg.FamilyId != vgfID {
			log.CtxErrorw(ctx, "failed to check gvg's status with chain's status, the gvg may be old data", "bucket_id", bucketID, "gvg", gvg, "error", err)
			err = errors.New("gvg family id mismatch")
			return
		}
		startAfter := uint64(0)
		for {
			if objectList, err = e.baseApp.GfSpClient().ListObjectsByGVGAndBucketForGC(ctx, gvg.GetId(), bucketID, startAfter, limit); err != nil {
				log.CtxErrorw(ctx, "failed to list objectList by gvg and bucket for gc", "bucket_id", bucketID, "gvg", gvg, "error", err)
				return
			}
			// can delete, verify
			for index, obj := range objectList {
				gcNum++
				objectInfo := obj.GetObject().GetObjectInfo()
				startAfter = obj.GetObject().GetObjectInfo().Id.Uint64()
				err = e.gcWorker.checkGVGMatchSP(ctx, objectInfo, piecestore.PrimarySPRedundancyIndex)
				if err == manager.ErrBucketMigrating { // the other objects can't be decided either
					return
				}
				if err == ErrInvalidRedundancyIndex {
					err = e.gcWorker.deleteObjectSegmentsAndIntegrity(ctx, objectInfo)
					log.CtxInfow(ctx, "delete objects by gvg and bucket for gc", "object", objectInfo, "error", err)
				}
				if objectErr == nil {
					objectErr = err
				}
				if gcNum%reportProgressPerN == 0 || index == len(objectList)-1 {
					log.Infow("bucket migration gc report task", "current_gvg", gvg, "bucket_id", bucketID,
						"last_gc_object_id", obj.GetObject().GetObjectInfo().Id.Uint64())
					task.SetLastGCObjectID(obj.GetObject().GetObjectInfo().Id.Uint64())
					task.SetLastGCGvgID(uint64(gvg.GetId()))
					task.SetTotalGvgNum(gvgTotalNum)
					task.SetGCFinishedGvgNum(gcFinisheGvgNum)
					if err = e.ReportTask(ctx, task); err != nil { // report task is already automatically triggered.
						log.CtxErrorw(ctx, "failed to report bucket migration task gc progress", "task_info", task, "error", err)
						return
					}
				}
			}

			if len(objectList) < int(limit) {
				log.CtxInfow(ctx, "succeed to finish one gvg bucket migration gc", "bucket_id", bucketID, "gvg", gvg)
				gcFinisheGvgNum++
				break
			}
		}
	}

	if err = objectErr; err != nil {
		log.CtxErrorw(ctx, "failed to handle all objects in gc bucket migration, the task has to run again", "bucket_id", bucketID, "error", err)
		return
	}
	log.CtxInfow(ctx, "succeed to gc bucket migration by bucket id", "bucket_id", bucketID, "gvgs", gvgList, "vgfID", vgfID, "gc_num", gcNum)
}

func (e *ExecuteModular) gcZombiePieceFromIntegrityMeta(ctx context.Context, task coretask.GCZombiePieceTask) error {
	var (
		err                            error
		waitingVerifyGCIntegrityPieces []*corespdb.IntegrityMeta
		objInfoFromMetaData            *storagetypes.ObjectInfo
		objInfoFromChain               *storagetypes.ObjectInfo
	)

	// the list ends before its end object id, and the task includes it
	if waitingVerifyGCIntegrityPieces, err = e.baseApp.GfSpDB().ListIntegrityMetaByObjectIDRange(int64(task.GetStartObjectId()), int64(task.GetEndObjectId())+1, true); err != nil {
		log.CtxErrorw(ctx, "failed to query gc integrity pieces list", "task_info", task.Info(), "error", err)
		return err
	}

	if len(waitingVerifyGCIntegrityPieces) == 0 {
		log.CtxInfow(ctx, "no waiting gc integrity pieces", "task_info", task.Info())
		return nil
	}

	for _, integrityObject := range waitingVerifyGCIntegrityPieces {
		log.CtxDebugw(ctx, "gc zombie current waiting verify gc integrity meta piece", "integrity_meta", integrityObject)
		objID := integrityObject.ObjectID
		// If metadata service has object info, use objInfoFromMetaData, otherwise query from chain
		if objInfoFromMetaData, err = e.baseApp.GfSpClient().GetObjectByID(ctx, objID); err != nil {
			log.Errorf("failed to get object meta from meta data service, will check from chain", "error", err)
			if strings.Contains(err.Error(), "no such object from metadata") {
				// If deletion is possible, has integrity hash, lacks object info, perform a chain check, and verify against the chain.
				if objInfoFromChain, err = e.baseApp.Consensus().QueryObjectInfoByID(ctx, strconv.FormatUint(objID, 10)); err != nil {
					log.Errorf("failed to get object info from chain", "error", err)
					continue
				} else {
					// 2) query metadata error, but chain has the object info, gvg  primary sp should have integrity meta
					if e.gcWorker.checkGVGMatchSP(ctx, objInfoFromChain, integrityObject.RedundancyIndex) == ErrInvalidRedundancyIndex {
						e.gcWorker.deleteObjectPiecesAndIntegrityMeta(ctx, integrityObject, objInfoFromChain.Version)
					}
					continue
				}
			}
		} else {
			// 3) check integrity meta & object info
			if e.gcWorker.checkGVGMatchSP(ctx, objInfoFromMetaData, integrityObject.RedundancyIndex) == ErrInvalidRedundancyIndex {
				e.gcWorker.deleteObjectPiecesAndIntegrityMeta(ctx, integrityObject, objInfoFromMetaData.Version)
			}
		}
	}
	return nil
}

func (e *ExecuteModular) gcZombiePieceFromPieceHash(ctx context.Context, task coretask.GCZombiePieceTask) error {
	var (
		err                    error
		waitingVerifyGCPieces  []*spdb.GCPieceMeta
		objectInfoFromMetadata *storagetypes.ObjectInfo
		objInfoFromChain       *storagetypes.ObjectInfo
	)
	log.CtxDebugw(ctx, "start to gc zombie piece from piece hash", "task_info", task.Info())

	// replicate piece checksum must on secondary sp
	if waitingVerifyGCPieces, err = e.baseApp.GfSpDB().ListReplicatePieceChecksumByObjectIDRange(
		int64(task.GetStartObjectId()), int64(task.GetEndObjectId())); err != nil {
		log.CtxErrorw(ctx, "failed to query replicate piece checksum", "task_info", task.Info(), "error", err)
		return err
	}

	if len(waitingVerifyGCPieces) == 0 {
		log.CtxInfow(ctx, "no waiting gc pieces", "task_info", task.Info())
		return nil
	}

	for _, piece := range waitingVerifyGCPieces {
		log.CtxDebugw(ctx, "gc zombie current waiting verify gc meta piece", "piece", piece)
		objID := piece.ObjectID

		// Get object information from metadata
		// Note:Currently, waitingVerifyGCPieces is returned at the granularity of a piece. We may need a cache to
		// store already queried information if there are performance issues:
		//
		// 1) objectInfoFromMetadata, objInfoFromChain;
		// 2) bucketInfo, gvgInfo, and so on.
		if objectInfoFromMetadata, err = e.baseApp.GfSpClient().GetObjectByID(ctx, objID); err != nil {
			// If the object doesn't exist in metadata, recheck from the chain before proceeding with the deletion.
			if strings.Contains(err.Error(), "no such object from metadata") {
				if objInfoFromChain, err = e.baseApp.Consensus().QueryObjectInfoByID(ctx, strconv.FormatUint(objID, 10)); err != nil {
					if strings.Contains(err.Error(), "No such object") {
						// 1) This object does not exist on the chain
						log.Infof("the object doesn't exist in metadata and chain, the zombie piece should be deleted", "piece", piece)
						e.gcWorker.deletePieceAndPieceChecksum(ctx, piece)
					}
				} else {
					// an object under Updating might have records in piece hash table(during replication); since the SP can also be picked as
					// a secondary SP(in another GVG) for the updated object, the redundancyIndex would be different
					// from the prev one(onchain or metadata still have it until the object is sealed).
					// Need to make sure these updated pieces will not be GC.
					if objInfoFromChain.IsUpdating {
						continue
					}
					// 2) If there is an error querying metadata but the chain contains object information, recheck the meta.
					if e.gcWorker.checkGVGMatchSP(ctx, objInfoFromChain, piece.RedundancyIndex) == ErrInvalidRedundancyIndex {
						e.gcWorker.deletePieceAndPieceChecksum(ctx, piece)
					}
				}
			}
		} else {
			// an object under Updating might have records in piece hash table(during replication); since the SP can also be picked as
			// a secondary SP(in another GVG) for the updated object, the redundancyIndex would be different
			// from the prev one(onchain or metadata still have it until the object is sealed).
			// Need to make sure these updated pieces will not be GC.
			if objectInfoFromMetadata.IsUpdating {
				continue
			}
			// 3) Validate using Metadata information.
			if e.gcWorker.checkGVGMatchSP(ctx, objectInfoFromMetadata, piece.RedundancyIndex) == ErrInvalidRedundancyIndex {
				e.gcWorker.deletePieceAndPieceChecksum(ctx, piece)
			}
		}
	}
	return nil
}

func (e *ExecuteModular) HandleGCStaleVersionObjectTask(ctx context.Context, task coretask.GCStaleVersionObjectTask) {
	var err error
	reportProgress := func() {
		reportErr := e.ReportTask(ctx, task)
		log.CtxDebugw(ctx, "gc stale version object task report progress", "task_info", task.Info(), "error", reportErr)
	}

	defer func() {
		if err == nil { // succeed
			reportProgress()
		} else { // failed
			task.SetError(err)
			reportProgress()
		}
	}()
	log.CtxDebugw(ctx, "HandleGCStaleVersionObjectTask", "task_info", task.Info())

	if err = e.gcStaleVersionObjectFromShadowIntegrityMeta(ctx, task); err != nil {
		log.CtxErrorw(ctx, "failed to gc zombie piece from integrity meta", "task_info", task.Info(), "error", err)
		return
	}
}

func (e *ExecuteModular) gcStaleVersionObjectFromShadowIntegrityMeta(ctx context.Context, task coretask.GCStaleVersionObjectTask) error {
	objectInfo, err := e.baseApp.Consensus().QueryObjectInfoByID(context.Background(), util.Uint64ToString(task.GetObjectId()))
	if err != nil {
		log.Errorw("failed to query object info", "object_id", task.GetObjectId(), "error", err)
		// if the object is deleted, can gc the piece according to the shadow integrity meta
		if strings.Contains(err.Error(), "No such object") {
			return e.gcStaleVersion(ctx, task)
		}
		return err
	}

	switch {
	case task.GetVersion() < objectInfo.Version:
		isStale, staleErr := e.isStaleVersion(task)
		if staleErr != nil {
			log.CtxErrorw(ctx, "failed to look for the version of the task", "task_info", task.Info(), "error", staleErr)
			return staleErr
		}
		if !isStale {
			return nil
		}
		return e.gcStaleVersion(ctx, task)
	case task.GetVersion() > objectInfo.Version:
		// user cancels the update
		if !objectInfo.IsUpdating {
			return e.gcStaleVersion(ctx, task)
		}
		return nil
	default:
		// the pieces of the version before are deleted by the task of the old version
		return e.baseApp.GfSpDB().PromoteShadowObjectIntegrity(task.GetObjectId(), task.GetRedundancyIndex(), task.GetVersion())
	}
}

// isStaleVersion returns whether the pieces of the version of the task, which is before the sealed one, can be deleted.
// That is so for an update that was not sealed on this SP, which still has its shadow integrity meta, and for an old
// version whose keep time was over when the task was created: the task is newer than the record of the old version then.
// The task of a shadow integrity meta might run after its version was sealed and replaced. The old version gets a task
// of its own.
func (e *ExecuteModular) isStaleVersion(task coretask.GCStaleVersionObjectTask) (bool, error) {
	shadow, err := e.baseApp.GfSpDB().GetShadowObjectIntegrity(task.GetObjectId(), task.GetRedundancyIndex())
	if err == nil && shadow.Version == task.GetVersion() {
		return true, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	oldVersion, err := e.baseApp.GfSpDB().GetOldVersion(task.GetObjectId(), task.GetRedundancyIndex(), task.GetVersion())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil && oldVersion.ReplacedAt < task.GetCreateTime(), err
}

// gcStaleVersion deletes the pieces of the version of the task, and what the SP recorded of that version: its
// shadow integrity meta or its old version.
func (e *ExecuteModular) gcStaleVersion(ctx context.Context, task coretask.GCStaleVersionObjectTask) error {
	err := e.deleteVersionPieces(ctx, task.GetObjectId(), uint32(len(task.GetPieceChecksumList())), task.GetRedundancyIndex(), task.GetVersion())
	if err != nil {
		log.Errorw("failed to gc stale pieces", "object_id", task.GetObjectId(), "version", task.GetVersion(),
			"redundancy_index", task.GetRedundancyIndex(), "error", err)
		return err
	}
	err = e.baseApp.GfSpDB().DeleteOldVersion(task.GetObjectId(), task.GetRedundancyIndex(), task.GetVersion())
	if err != nil {
		log.CtxErrorw(ctx, "failed to delete old version", "object_id", task.GetObjectId(), "error", err)
		return err
	}
	return e.deleteShadowIntegrityMeta(ctx, task)
}

// deleteVersionPieces deletes the pieces of a version of the object that the SP stores for the redundancy index.
func (e *ExecuteModular) deleteVersionPieces(ctx context.Context, objectID uint64, segmentCount uint32, redundancyIndex int32, version int64) error {
	for segIdx := uint32(0); segIdx < segmentCount; segIdx++ {
		var pieceKey string
		if redundancyIndex == piecestore.PrimarySPRedundancyIndex {
			pieceKey = e.baseApp.PieceOp().SegmentPieceKey(objectID, segIdx, version)
		} else {
			pieceKey = e.baseApp.PieceOp().ECPieceKey(objectID, segIdx, uint32(redundancyIndex), version)
		}
		err := e.baseApp.PieceStore().DeletePiece(ctx, pieceKey)
		if err != nil {
			log.CtxErrorw(ctx, "failed to delete the stale sp pieces", "object_id", objectID, "piece_key", pieceKey, "error", err)
			return err
		}
	}
	return nil
}

func (e *ExecuteModular) deleteShadowIntegrityMeta(ctx context.Context, task coretask.GCStaleVersionObjectTask) error {
	err := e.baseApp.GfSpDB().DeleteShadowObjectIntegrity(task.GetObjectId(), task.GetRedundancyIndex(), task.GetVersion())
	if err != nil {
		log.CtxErrorw(ctx, "failed to delete shadow object integrity meta", "object_id", task.GetObjectId(), "error", err)
	}
	return err
}
