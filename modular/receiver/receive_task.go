package receiver

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/util"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"
)

var (
	ErrDanglingTask        = gfsperrors.Register(module.ReceiveModularName, http.StatusBadRequest, 80001, "OoooH... request lost, try again later")
	ErrRepeatedTask        = gfsperrors.Register(module.ReceiveModularName, http.StatusNotAcceptable, 80002, "request repeated")
	ErrUnfinishedTask      = gfsperrors.Register(module.ReceiveModularName, http.StatusForbidden, 80003, "replicate piece unfinished")
	ErrInvalidDataChecksum = gfsperrors.Register(module.ReceiveModularName, http.StatusNotAcceptable, 80004, "verify data checksum failed")
)

func ErrPieceStoreWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.ReceiveModularName, http.StatusInternalServerError, 85101, detail)
}

func ErrGfSpDBWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.ReceiveModularName, http.StatusInternalServerError, 85201, detail)
}

func (r *ReceiveModular) HandleReceivePieceTask(ctx context.Context, task task.ReceivePieceTask, data []byte) error {
	var err error
	defer func() {
		task.SetError(err)
		log.CtxDebugw(ctx, task.Info())
	}()

	checkHasTime := time.Now()
	if r.receiveQueue.Has(task.Key()) {
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_check_has_time").Observe(time.Since(checkHasTime).Seconds())
		log.CtxErrorw(ctx, "has repeat receive task", "task", task)
		err = ErrRepeatedTask
		return ErrRepeatedTask
	}
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_check_has_time").Observe(time.Since(checkHasTime).Seconds())

	pushTime := time.Now()
	err = r.receiveQueue.Push(task)
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_push_time").Observe(time.Since(pushTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to push receive task to queue", "task", task, "error", err)
		return err
	}
	defer r.receiveQueue.PopByKey(task.Key())
	checksum := hash.GenerateChecksum(data)
	if !bytes.Equal(checksum, task.GetPieceChecksum()) {
		log.CtxErrorw(ctx, "failed to compare checksum", "task", task, "actual_checksum", checksum, "expected_checksum", task.GetPieceChecksum())
		err = ErrInvalidDataChecksum
		return ErrInvalidDataChecksum
	}
	var pieceKey string
	if task.GetObjectInfo().GetRedundancyType() == storagetypes.REDUNDANCY_EC_TYPE {
		pieceKey = r.baseApp.PieceOp().ECPieceKey(task.GetObjectInfo().Id.Uint64(), task.GetSegmentIdx(), uint32(task.GetRedundancyIdx()), task.GetObjectInfo().GetVersion())
	} else {
		pieceKey = r.baseApp.PieceOp().SegmentPieceKey(task.GetObjectInfo().Id.Uint64(), task.GetSegmentIdx(), task.GetObjectInfo().GetVersion())
	}
	if task.GetObjectInfo().GetRedundancyType() == storagetypes.REDUNDANCY_EC_TYPE {
		defer r.uploads.RLock(uploadOf(task))()
	} else { // two pieces can have the same name
		defer r.uploads.Lock(uploadOf(task))()
	}
	if err = r.checkStoredPiece(ctx, task); err != nil {
		return err
	}
	if err = r.dropOtherCopies(ctx, task); err != nil {
		return err
	}
	setDBTime := time.Now()
	if err = r.baseApp.GfSpDB().SetReplicatePieceChecksum(task.GetObjectInfo().Id.Uint64(), task.GetSegmentIdx(), task.GetRedundancyIdx(), task.GetPieceChecksum(), task.GetObjectInfo().GetVersion()); err != nil {
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_set_mysql_time").Observe(time.Since(setDBTime).Seconds())
		log.CtxErrorw(ctx, "failed to set checksum to db", "task", task, "error", err)
		return ErrGfSpDBWithDetail("failed to set checksum to db, error: " + err.Error())
	}
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_set_mysql_time").Observe(time.Since(setDBTime).Seconds())

	setPieceTime := time.Now()
	if err = r.baseApp.PieceStore().PutPiece(ctx, pieceKey, data); err != nil {
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_set_piece_time").Observe(time.Since(setPieceTime).Seconds())
		log.CtxErrorw(ctx, "failed to put piece into piece store", "task", task, "error", err)
		return ErrPieceStoreWithDetail("failed to put piece into piece store, error: " + err.Error())
	}
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_set_piece_time").Observe(time.Since(setPieceTime).Seconds())
	log.CtxDebugw(ctx, "succeed to receive piece data")
	return nil
}

// uploadOf returns the key of the upload that the task belongs to.
func uploadOf(task task.ReceivePieceTask) uploadKey {
	return uploadKey{objectID: task.GetObjectInfo().Id.Uint64(), redundancyIndex: pieceIndexes(task)[0]}
}

// pieceIndexes returns the redundancy indexes whose pieces have the names of the pieces of the task: all of them, from
// the primary SP on, for an object that is not erasure coded.
func pieceIndexes(task task.ReceivePieceTask) []int32 {
	if task.GetObjectInfo().GetRedundancyType() == storagetypes.REDUNDANCY_EC_TYPE {
		return []int32{task.GetRedundancyIdx()}
	}
	indexes := []int32{piecestore.PrimarySPRedundancyIndex}
	params := task.GetStorageParams()
	for idx := range params.GetRedundantDataChunkNum() + params.GetRedundantParityChunkNum() {
		indexes = append(indexes, int32(idx))
	}
	return indexes
}

// checkStoredPiece compares a piece with the complete pieces that this SP has stored for the object. One that differs is
// refused if the stored pieces make the integrity checksum that the object has on chain. Otherwise it is accepted, and
// the integrity meta of the stored pieces is deleted. A delegated object has no checksums on chain until it is sealed.
func (r *ReceiveModular) checkStoredPiece(ctx context.Context, task task.ReceivePieceTask) error {
	var (
		object    = task.GetObjectInfo()
		differing []*corespdb.IntegrityMeta
	)
	for _, redundancyIdx := range pieceIndexes(task) {
		stored, err := r.storedIntegrity(task, redundancyIdx)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			log.CtxErrorw(ctx, "failed to get the integrity meta of the stored pieces", "task", task, "error", err)
			return ErrGfSpDBWithDetail("failed to get integrity meta from db, error: " + err.Error())
		}
		if idx := int(task.GetSegmentIdx()); idx >= len(stored.PieceChecksumList) || !bytes.Equal(stored.PieceChecksumList[idx], task.GetPieceChecksum()) {
			differing = append(differing, stored)
		}
	}
	if len(differing) == 0 {
		return nil
	}
	chainObjectInfo, err := r.baseApp.Consensus().QueryObjectInfoByID(ctx, util.Uint64ToString(object.Id.Uint64()))
	if err != nil {
		log.CtxErrorw(ctx, "failed to query object info from chain", "task", task, "error", err)
		return err
	}
	chainChecksums, err := r.chainChecksums(ctx, task, chainObjectInfo)
	if err != nil {
		return err
	}
	for _, stored := range differing {
		if bytes.Equal(hash.GenerateIntegrityHash(stored.PieceChecksumList), util.GetExpectedChecksum(chainChecksums, stored.RedundancyIndex)) {
			log.CtxErrorw(ctx, "the piece differs from the stored one of the object on chain", "task", task, "stored_redundancy_idx", stored.RedundancyIndex)
			return ErrInvalidDataChecksum
		}
	}
	for _, stored := range differing {
		if err = r.baseApp.GfSpDB().DropPendingIntegrity(object, stored.RedundancyIndex); err != nil {
			log.CtxErrorw(ctx, "failed to delete the integrity meta of the stored pieces", "task", task, "error", err)
			return ErrGfSpDBWithDetail("failed to delete integrity meta from db, error: " + err.Error())
		}
	}
	return nil
}

// dropOtherCopies deletes the checksums of the received pieces that the piece of the task replaces and differs from: those
// of the same segment and version under the other redundancy indexes, for an object that is not erasure coded.
func (r *ReceiveModular) dropOtherCopies(ctx context.Context, task task.ReceivePieceTask) error {
	objectID := task.GetObjectInfo().Id.Uint64()
	for _, redundancyIdx := range pieceIndexes(task) {
		if redundancyIdx == task.GetRedundancyIdx() {
			continue
		}
		checksum, version, err := r.baseApp.GfSpDB().GetReplicatePieceChecksum(objectID, task.GetSegmentIdx(), redundancyIdx)
		replaced := version == task.GetObjectInfo().GetVersion() && !bytes.Equal(checksum, task.GetPieceChecksum())
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && !replaced {
			continue
		}
		if err == nil {
			err = r.baseApp.GfSpDB().DeleteReplicatePieceChecksum(objectID, task.GetSegmentIdx(), redundancyIdx)
		}
		if err != nil {
			log.CtxErrorw(ctx, "failed to delete the checksum of a replaced piece", "task", task, "redundancy_idx", redundancyIdx, "error", err)
			return ErrGfSpDBWithDetail("failed to delete the checksum of a replaced piece from db, error: " + err.Error())
		}
	}
	return nil
}

// storedIntegrity returns the integrity meta of the complete pieces that this SP has for the version of the object.
func (r *ReceiveModular) storedIntegrity(task task.ReceivePieceTask, redundancyIdx int32) (*corespdb.IntegrityMeta, error) {
	object := task.GetObjectInfo()
	if task.GetBucketMigration() {
		// the one of an update can still be the pending one after the seal
		sealed, err := r.baseApp.GfSpDB().GetSealedIntegrity(object, redundancyIdx)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return sealed, err
		}
	}
	stored, err := r.baseApp.GfSpDB().GetPendingIntegrity(object, redundancyIdx)
	if object.GetIsUpdating() && errors.Is(err, gorm.ErrRecordNotFound) {
		// it is the one of the object once the update is sealed
		stored, err = r.baseApp.GfSpDB().GetObjectIntegrity(object.Id.Uint64(), redundancyIdx)
	}
	if err != nil {
		return nil, err
	}
	// one whose version is not recorded counts for a new or sealed object, not for an update
	if stored.Version != object.GetVersion() && (object.GetIsUpdating() || stored.Version != corespdb.UnknownVersion) {
		return nil, gorm.ErrRecordNotFound
	}
	return stored, nil
}

func (r *ReceiveModular) HandleDoneReceivePieceTask(ctx context.Context, task task.ReceivePieceTask) ([]byte, error) {
	var err error
	defer func() {
		task.SetError(err)
		log.CtxDebugw(ctx, task.Info())
	}()

	pushTime := time.Now()
	if err = r.receiveQueue.Push(task); err != nil {
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_push_time").Observe(time.Since(pushTime).Seconds())
		log.CtxErrorw(ctx, "failed to push receive task", "task", task, "error", err)
		return nil, err
	}
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_push_time").Observe(time.Since(pushTime).Seconds())
	defer r.receiveQueue.PopByKey(task.Key())
	defer r.uploads.Lock(uploadOf(task))()
	segmentCount := r.baseApp.PieceOp().SegmentPieceCount(task.GetObjectInfo().GetPayloadSize(),
		task.GetStorageParams().VersionedParams.GetMaxSegmentSize())
	getChecksumsTime := time.Now()
	pieceChecksums, err := r.baseApp.GfSpDB().GetAllReplicatePieceChecksumOptimized(task.GetObjectInfo().Id.Uint64(),
		task.GetRedundancyIdx(), task.GetObjectInfo().GetVersion(), segmentCount)
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_get_checksums_time").Observe(time.Since(getChecksumsTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get checksum from db", "task", task, "error", err)
		return nil, ErrGfSpDBWithDetail("failed to get checksum from db, error: " + err.Error())
	}
	// // If it already have integrity data,Avoid repetitive writing db
	skipInsertIntegrityMeta := false
	if len(pieceChecksums) != int(segmentCount) {
		// Interface idempotent processing. If it already have integrity data, can skip this check
		integrityMeta, integrityErr := r.baseApp.GfSpDB().GetPendingIntegrity(task.GetObjectInfo(), task.GetRedundancyIdx())
		if integrityMeta != nil && integrityErr == nil {
			// The checksum is obtained from integrityMeta
			pieceChecksums = integrityMeta.PieceChecksumList
			skipInsertIntegrityMeta = true
		} else {
			log.CtxErrorw(ctx, "replicate piece unfinished", "task", task)
			err = ErrUnfinishedTask
			return nil, ErrUnfinishedTask
		}
	}

	chainObjectInfo, err := r.baseApp.Consensus().QueryObjectInfoByID(ctx,
		util.Uint64ToString(task.GetObjectInfo().Id.Uint64()))
	if err != nil {
		log.CtxErrorw(ctx, "failed to query object info from chain", "task", task, "error", err)
		return nil, err
	}
	if chainObjectInfo == nil {
		log.CtxErrorw(ctx, "object info not found on chain", "task", task)
		err = ErrInvalidDataChecksum
		return nil, ErrInvalidDataChecksum
	}
	expectedChecksums, err := r.expectedSealChecksums(ctx, task, chainObjectInfo)
	if err != nil {
		return nil, err
	}
	checksumIdx := task.GetRedundancyIdx() + 1
	if checksumIdx < 0 || checksumIdx >= int32(len(expectedChecksums)) {
		log.CtxErrorw(ctx, "invalid checksum index", "task", task, "checksum_index", checksumIdx, "checksum_count", len(expectedChecksums))
		err = ErrInvalidDataChecksum
		return nil, ErrInvalidDataChecksum
	}
	expectedIntegrityHash := expectedChecksums[checksumIdx]
	integrityChecksum := hash.GenerateIntegrityHash(pieceChecksums)
	if !bytes.Equal(expectedIntegrityHash, integrityChecksum) {
		log.CtxErrorw(ctx, "failed to compare checksum", "task", task, "actual_checksum", integrityChecksum, "expected_checksum", expectedIntegrityHash)
		err = ErrInvalidDataChecksum
		return nil, ErrInvalidDataChecksum
	}
	signTime := time.Now()
	signature, err := r.baseApp.GfSpClient().SignSecondarySealBls(ctx, task.GetObjectInfo().Id.Uint64(),
		task.GetGlobalVirtualGroupId(), expectedChecksums)
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_sign_time").Observe(time.Since(signTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to sign the integrity hash", "task", task, "error", err)
		return nil, err
	}

	setIntegrityTime := time.Now()
	if !skipInsertIntegrityMeta {
		err = r.baseApp.GfSpDB().SetPendingIntegrity(task.GetObjectInfo(), &corespdb.IntegrityMeta{
			ObjectID:          task.GetObjectInfo().Id.Uint64(),
			RedundancyIndex:   task.GetRedundancyIdx(),
			IntegrityChecksum: integrityChecksum,
			PieceChecksumList: pieceChecksums,
			ObjectSize:        task.GetObjectInfo().GetPayloadSize(),
		})
	}
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_set_integrity_time").Observe(time.Since(setIntegrityTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to write integrity meta to db", "task", task, "error", err)
		return nil, ErrGfSpDBWithDetail("failed to write integrity meta to db, error: " + err.Error())
	}

	// only in the case when the secondary sp is the primary SP in a GVG and it is delegated upload, it should not delete the piece hash at this moment.(will be deleted when the sealing is success)
	// in all other cases, piece hash should be deleted from DB
	var skipDeleteChecksum bool
	if task.GetIsAgentUploadTask() {
		gvg, queryErr := r.baseApp.Consensus().QueryGlobalVirtualGroup(ctx, task.GetGlobalVirtualGroupId())
		if queryErr != nil {
			log.CtxErrorw(ctx, "failed to QueryGlobalVirtualGroup", "error", queryErr)
			return nil, ErrGfSpDBWithDetail("failed to QueryGlobalVirtualGroup, error: " + queryErr.Error())
		}
		spID, idErr := r.getSPID()
		if idErr != nil {
			log.CtxErrorw(ctx, "failed to getSPID", "error", idErr)
			return nil, ErrGfSpDBWithDetail("failed to getSPID, error: " + idErr.Error())
		}
		if spID == gvg.PrimarySpId {
			skipDeleteChecksum = true
		}
	}
	deletePieceHashTime := time.Now()
	if !skipDeleteChecksum {
		if err = r.baseApp.GfSpDB().DeleteAllReplicatePieceChecksumOptimized(
			task.GetObjectInfo().Id.Uint64(), task.GetRedundancyIdx()); err != nil {
			log.CtxErrorw(ctx, "failed to delete all replicate piece checksum", "task", task, "error", err)
			// ignore the error,let the request go, the background task will gc the meta again later
			metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_delete_piece_hash_time").
				Observe(time.Since(deletePieceHashTime).Seconds())
		}
	}

	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_delete_piece_hash_time").
		Observe(time.Since(deletePieceHashTime).Seconds())
	// the manager dispatch the task to confirm whether seal on chain as secondary sp.
	task.SetError(nil)
	if task.GetBucketMigration() {
		return signature, nil
	}
	go func() {
		reportTime := time.Now()
		if reportErr := r.baseApp.GfSpClient().ReportTask(context.Background(), task); reportErr != nil {
			log.CtxErrorw(ctx, "failed to report receive task for confirming seal", "error", reportErr)
			// ignore the error,let the request go, the background task will gc the unsealed data later
			metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_report_time").
				Observe(time.Since(reportTime).Seconds())
		}
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_server_done_report_time").
			Observe(time.Since(reportTime).Seconds())
	}()
	log.CtxDebugw(ctx, "succeed to done receive piece")
	return signature, nil
}

// expectedSealChecksums returns the checksum list the received pieces are verified against and
// that the secondary seal signature attests to. The chain record is authoritative whenever it
// carries checksums: the shadow object for an object under update, the object itself otherwise. The
// pieces of a bucket migration belong to the sealed object, also while an update is pending.
// A delegated (agent upload) object is created on chain without checksums and only gets them at
// SealObjectV2, so while it is still unsealed the checksums the primary SP computed and put on
// the task are used instead; the integrity hash of the pieces actually received must still match.
func (r *ReceiveModular) expectedSealChecksums(ctx context.Context, task task.ReceivePieceTask, chainObjectInfo *storagetypes.ObjectInfo) ([][]byte, error) {
	chainChecksums, err := r.chainChecksums(ctx, task, chainObjectInfo)
	if err != nil {
		return nil, err
	}
	isUpdating := chainObjectInfo.GetIsUpdating() && !task.GetBucketMigration()
	if len(chainChecksums) > 0 {
		log.CtxDebugw(ctx, "verify received pieces against chain checksums", "task", task, "is_updating", isUpdating)
		return chainChecksums, nil
	}
	unsealed := chainObjectInfo.GetObjectStatus() == storagetypes.OBJECT_STATUS_CREATED || isUpdating
	if !task.GetIsAgentUploadTask() || !unsealed {
		log.CtxErrorw(ctx, "no checksums on chain for object", "task", task, "is_agent_upload", task.GetIsAgentUploadTask(),
			"object_status", chainObjectInfo.GetObjectStatus(), "is_updating", isUpdating)
		return nil, ErrInvalidDataChecksum
	}
	log.CtxInfow(ctx, "no checksums on chain for delegated object yet, verify received pieces against task checksums", "task", task)
	return task.GetObjectInfo().GetChecksums(), nil
}

// chainChecksums returns the checksums that the chain has for the received pieces: those of the shadow object for an
// object under update, those of the object itself otherwise and for a bucket migration. It returns an error if the chain
// has another version than the task.
func (r *ReceiveModular) chainChecksums(ctx context.Context, task task.ReceivePieceTask, chainObjectInfo *storagetypes.ObjectInfo) ([][]byte, error) {
	if !chainObjectInfo.GetIsUpdating() || task.GetBucketMigration() {
		if chainObjectInfo.GetVersion() != task.GetObjectInfo().GetVersion() {
			log.CtxErrorw(ctx, "the chain has another version of the object", "task", task, "version", chainObjectInfo.GetVersion())
			return nil, ErrInvalidDataChecksum
		}
		return chainObjectInfo.GetChecksums(), nil
	}
	shadowObjectInfo, err := r.baseApp.Consensus().QueryShadowObjectInfo(ctx, chainObjectInfo.GetBucketName(), chainObjectInfo.GetObjectName())
	if err != nil {
		log.CtxErrorw(ctx, "failed to query shadow object info from chain", "task", task, "error", err)
		return nil, err
	}
	if shadowObjectInfo == nil {
		log.CtxErrorw(ctx, "shadow object info not found on chain for object under update", "task", task)
		return nil, ErrInvalidDataChecksum
	}
	if shadowObjectInfo.GetVersion() != task.GetObjectInfo().GetVersion() {
		log.CtxErrorw(ctx, "the chain has another version of the update", "task", task, "version", shadowObjectInfo.GetVersion())
		return nil, ErrInvalidDataChecksum
	}
	return shadowObjectInfo.GetChecksums(), nil
}

func (r *ReceiveModular) QueryTasks(ctx context.Context, subKey task.TKey) ([]task.Task, error) {
	receiveTasks, _ := taskqueue.ScanTQueueBySubKey(r.receiveQueue, subKey)
	return receiveTasks, nil
}
