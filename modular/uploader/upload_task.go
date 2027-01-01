package uploader

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/avast/retry-go/v4"
	"gorm.io/gorm"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
	utilgrpc "github.com/mocachain/moca-storage-provider/util/grpc"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

var (
	rtyAttNum = uint(3)
	rtyAttem  = retry.Attempts(rtyAttNum)
	rtyDelay  = retry.Delay(time.Millisecond * 500)
	rtyErr    = retry.LastErrorOnly(true)
)

var (
	ErrDanglingUploadTask   = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110001, "OoooH... request lost, try again later")
	ErrNotCreatedState      = gfsperrors.Register(module.UploadModularName, http.StatusForbidden, 110002, "object not created state")
	ErrInvalidIntegrity     = gfsperrors.Register(module.UploadModularName, http.StatusNotAcceptable, 110004, "invalid payload data integrity hash")
	ErrClosedStream         = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110005, "upload payload data stream exception")
	ErrInvalidUploadRequest = gfsperrors.Register(module.UploadModularName, http.StatusConflict, 110006, "the object had already been fully uploaded and any further uploading attempt is not allowed")
	ErrPayloadSize          = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110008, "The file payload size is inconsistent with the parameter payload size")
	ErrInvalidResumeOffset  = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110009, "invalid resumable upload offset")
	ErrUploadInterrupted    = gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 110011, "the upload was interrupted by an internal error, try again later")
)

const (
	// uploadReserveTime is how many seconds an upload keeps its object without a new piece.
	uploadReserveTime = 60
	// pieceTimeout bounds the renewal of the reservation and the write of one piece after it, so that the write ends
	// before the object can go to another upload.
	pieceTimeout = 45 * time.Second
	// renewInterval is how often the reservation is prolonged while an object is rejected on chain.
	renewInterval = 15 * time.Second
	// managerTimeout bounds one call to the manager.
	managerTimeout = 30 * time.Second
)

func ErrPieceStoreWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 115101, detail)
}

func ErrGfSpDBWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 115001, detail)
}

// beginUpload makes the task the only upload of its object. It waits a moment for an upload that has just ended.
func (u *UploadModular) beginUpload(ctx context.Context, task coretask.ObjectTask) error {
	task.SetAddress(rand.Text())
	task.SetTimeout(uploadReserveTime)
	task.SetUpdateTime(0)
	return retry.Do(func() error { return u.reserveObject(ctx, task) }, rtyAttem, rtyDelay, rtyErr,
		retry.RetryIf(func(err error) bool {
			return gfsperrors.MakeGfSpError(err).GetHttpStatusCode() == http.StatusNotAcceptable
		}))
}

// reserveObject reserves the object for the task at the manager, or prolongs the reservation that the task has. The
// call does not end with the client, so that the manager always gets the report of the task after it. A prolongation is
// sent again, unless the manager refuses it.
func (u *UploadModular) reserveObject(ctx context.Context, task coretask.ObjectTask) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), managerTimeout)
	defer cancel()
	err := retry.Do(func() error {
		if resumableTask, ok := task.(coretask.ResumableUploadObjectTask); ok {
			return u.baseApp.GfSpClient().CreateResumableUploadObject(ctx, resumableTask)
		}
		return u.baseApp.GfSpClient().CreateUploadObject(ctx, task.(coretask.UploadObjectTask))
	}, rtyAttem, rtyDelay, rtyErr, retry.Context(ctx), retry.RetryIf(func(err error) bool {
		return task.GetUpdateTime() != 0 && !isRefused(err)
	}))
	if err == nil {
		task.SetUpdateTime(time.Now().Unix())
	}
	return err
}

// isRefused reports whether the manager has given the object to another upload, or has no place for this one.
func isRefused(err error) bool {
	return err != nil && gfsperrors.MakeGfSpError(err).GetHttpStatusCode() == http.StatusNotAcceptable
}

// putPiece stores a piece while the object is reserved for the task. After a store that took longer than its time, it
// returns without an error only if the object is still reserved.
func (u *UploadModular) putPiece(ctx context.Context, task coretask.ObjectTask, pieceKey string, data []byte) error {
	deadline := time.Now().Add(pieceTimeout)
	if err := u.reserveObject(ctx, task); err != nil {
		log.CtxErrorw(ctx, "failed to keep the object reserved", "piece_key", pieceKey, "error", err)
		return err
	}
	putCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := u.baseApp.PieceStore().PutPiece(putCtx, pieceKey, data); err != nil {
		log.CtxErrorw(ctx, "failed to put segment piece to piece store", "piece_key", pieceKey, "error", err)
		return ErrPieceStoreWithDetail("failed to put segment piece to piece store, piece_key: " + pieceKey + ", error: " + err.Error())
	}
	if time.Now().After(deadline) {
		return u.reserveObject(ctx, task)
	}
	return nil
}

// dropOtherChecksums deletes the checksums that the object has from an earlier upload, if the piece is not the one that
// they have at its place. It returns the checksums that the object still has. The checksums of the whole object stay, and
// another piece is an error.
func (u *UploadModular) dropOtherChecksums(ctx context.Context, task coretask.UploadObjectTask, stored *corespdb.IntegrityMeta, segIdx uint32, checksum []byte) (*corespdb.IntegrityMeta, error) {
	if stored == nil || int(segIdx) >= len(stored.PieceChecksumList) || bytes.Equal(stored.PieceChecksumList[segIdx], checksum) {
		return stored, nil
	}
	if isWholeObject(task.GetObjectInfo(), stored) {
		log.CtxErrorw(ctx, "failed to upload object, a piece differs from the stored object", "segment_idx", segIdx)
		return stored, ErrInvalidIntegrity
	}
	if err := u.reserveObject(ctx, task); err != nil {
		log.CtxErrorw(ctx, "failed to keep the object reserved", "error", err)
		return stored, err
	}
	if err := u.baseApp.GfSpDB().DropPendingIntegrity(task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex); err != nil {
		log.CtxErrorw(ctx, "failed to drop the checksums of an earlier upload", "error", err)
		return stored, ErrGfSpDBWithDetail("failed to drop the checksums of an earlier upload, error: " + err.Error())
	}
	return nil, nil
}

// isWholeObject reports whether the checksums are the ones that the chain has for the object. The chain has none for a
// delegated object before its seal: then those of a complete upload count, they can be on their way to the chain.
func isWholeObject(object *storagetypes.ObjectInfo, stored *corespdb.IntegrityMeta) bool {
	if stored == nil || len(stored.PieceChecksumList) == 0 {
		return false
	}
	if len(object.GetChecksums()) == 0 {
		return len(stored.IntegrityChecksum) != 0
	}
	return bytes.Equal(hash.GenerateIntegrityHash(stored.PieceChecksumList),
		util.GetExpectedChecksum(object.GetChecksums(), piecestore.PrimarySPRedundancyIndex))
}

// matchesChain reports whether the integrity checksum is the one that the chain has for the object of the task. For a
// delegated upload the chain can have none.
func matchesChain(object *storagetypes.ObjectInfo, isAgentUpload bool, integrity []byte) bool {
	return (isAgentUpload && len(object.GetChecksums()) == 0) ||
		bytes.Equal(integrity, util.GetExpectedChecksum(object.GetChecksums(), piecestore.PrimarySPRedundancyIndex))
}

// discardPieces deletes the first pieces of the object and their checksums while the object is reserved for the task.
func (u *UploadModular) discardPieces(ctx context.Context, task coretask.ObjectTask, count int) {
	ctx = context.WithoutCancel(ctx)
	object := task.GetObjectInfo()
	err := u.reserveObject(ctx, task)
	if err == nil {
		err = u.baseApp.GfSpDB().DropPendingIntegrity(object, piecestore.PrimarySPRedundancyIndex)
	}
	for segIdx := 0; err == nil && segIdx < count; segIdx++ {
		deadline := time.Now().Add(pieceTimeout)
		if err = u.reserveObject(ctx, task); err != nil {
			break
		}
		deleteCtx, cancel := context.WithDeadline(ctx, deadline)
		err = u.baseApp.PieceStore().DeletePiece(deleteCtx, u.baseApp.PieceOp().SegmentPieceKey(object.Id.Uint64(), uint32(segIdx), object.GetVersion()))
		cancel()
	}
	if err != nil {
		log.CtxErrorw(ctx, "failed to delete the pieces of a refused upload", "error", err)
	}
}

// endUpload tells the manager how the upload ended, which frees the object. With wait, it returns when the manager knows.
func (u *UploadModular) endUpload(ctx context.Context, task coretask.ObjectTask, wait bool) {
	ctx = context.WithoutCancel(ctx)
	if !wait {
		go u.reportUpload(ctx, task)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, managerTimeout)
	defer cancel()
	u.reportUpload(ctx, task)
}

func (u *UploadModular) reportUpload(ctx context.Context, task coretask.ObjectTask) {
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_before_report_manager_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
	if err := retry.Do(func() error {
		return u.baseApp.GfSpClient().ReportTask(ctx, task)
	}, rtyAttem,
		rtyDelay,
		rtyErr,
		retry.OnRetry(func(n uint, err error) {
			log.CtxErrorw(ctx, "failed to report upload object task", "error", err, "attempt", n, "max_attempts", rtyAttNum)
		})); err != nil {
		log.CtxErrorw(ctx, "failed to report upload object task", "error", err)
	}
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_after_report_manager_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
}

func (u *UploadModular) PreUploadObject(ctx context.Context, uploadObjectTask coretask.UploadObjectTask) error {
	if uploadObjectTask == nil || uploadObjectTask.GetObjectInfo() == nil || uploadObjectTask.GetStorageParams() == nil {
		log.CtxErrorw(ctx, "failed to pre upload object, task pointer dangling")
		return ErrDanglingUploadTask
	}
	if uploadObjectTask.GetObjectInfo().GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED && !uploadObjectTask.GetObjectInfo().GetIsUpdating() {
		log.CtxErrorw(ctx, "failed to pre upload object, object not created nor being updated")
		return ErrNotCreatedState
	}

	startTime := time.Now()
	err := u.beginUpload(ctx, uploadObjectTask)
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_report_upload_manager_cost").Observe(time.Since(startTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_report_upload_manager_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to begin upload object task", "error", err)
	}
	return err
}

func (u *UploadModular) HandleUploadObjectTask(ctx context.Context, uploadObjectTask coretask.UploadObjectTask, stream io.Reader) error {
	payloadSize := int64(uploadObjectTask.GetObjectInfo().GetPayloadSize())
	var (
		err       error
		segIdx    uint32 = 0
		pieceKey  string
		integrity []byte
		checksums [][]byte
		stored    *corespdb.IntegrityMeta // the checksums of an earlier upload
		reject    bool
		readN     int
		readSize  int
	)
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_begin_from_task_create").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
	defer func() {
		if err != nil {
			uploadObjectTask.SetError(err)
		}
		log.CtxDebugw(ctx, "finished to read data from stream", "info", uploadObjectTask.Info(),
			"read_size", readSize, "error", err)
		if (errors.Is(err, ErrPayloadSize) || errors.Is(err, ErrInvalidIntegrity)) && !isWholeObject(uploadObjectTask.GetObjectInfo(), stored) {
			u.discardPieces(ctx, uploadObjectTask, len(checksums))
		}
		uploadObjectTask.AppendLog("uploader-report-upload-task")
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_end_from_task_create").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		if reject && u.beginReject(ctx, uploadObjectTask) {
			go u.rejectCreateObject(ctx, copyTask(uploadObjectTask))
			return
		}
		u.endUpload(ctx, uploadObjectTask, err != nil)
	}()
	defer utilgrpc.FailOnPanic(&err, ErrUploadInterrupted)
	segmentSize := u.baseApp.PieceOp().MaxSegmentPieceSize(uploadObjectTask.GetObjectInfo().GetPayloadSize(),
		uploadObjectTask.GetStorageParams().GetMaxSegmentSize())
	data := make([]byte, segmentSize)
	// an earlier upload that is still in the queue has lost the object
	u.uploadQueue.PopByKey(uploadObjectTask.Key())
	if err = u.uploadQueue.Push(uploadObjectTask); err != nil {
		log.CtxErrorw(ctx, "failed to push upload queue", "error", err)
		return err
	}
	defer u.uploadQueue.PopTask(uploadObjectTask)
	stored, err = u.baseApp.GfSpDB().GetPendingIntegrity(uploadObjectTask.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.CtxErrorw(ctx, "failed to get the checksums of an earlier upload", "error", err)
		return ErrGfSpDBWithDetail("failed to get the checksums of an earlier upload, error: " + err.Error())
	}
	err = nil
	startTime := time.Now()
	for {
		if err != nil {
			return err
		}
		data = data[0:min(segmentSize, payloadSize-int64(readSize)+1)]
		startReadFromGateway := time.Now()
		readN, err = StreamReadAt(stream, data)
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_read_data_cost").Observe(time.Since(startReadFromGateway).Seconds())
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_read_data_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		readSize += readN
		data = data[0:readN]
		if int64(readSize) > payloadSize {
			log.CtxErrorw(ctx, "failed to upload object, more data than the payload size", "payload_size", payloadSize)
			err = ErrPayloadSize
			return err
		}

		if err == io.EOF {
			err = nil
			if readN != 0 { // the last segment piece
				pieceKey = u.baseApp.PieceOp().SegmentPieceKey(uploadObjectTask.GetObjectInfo().Id.Uint64(), segIdx, uploadObjectTask.GetObjectInfo().Version)
				checksums = append(checksums, hash.GenerateChecksum(data))
				if stored, err = u.dropOtherChecksums(ctx, uploadObjectTask, stored, segIdx, checksums[segIdx]); err != nil {
					return err
				}
				startPutPiece := time.Now()
				err = u.putPiece(ctx, uploadObjectTask, pieceKey, data)
				metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_cost").Observe(time.Since(startPutPiece).Seconds())
				metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_end").Observe(time.Since(startTime).Seconds())
				if err != nil {
					return err
				}
			}
			integrity = hash.GenerateIntegrityHash(checksums)
			if !matchesChain(uploadObjectTask.GetObjectInfo(), uploadObjectTask.GetIsAgentUpload(), integrity) {
				log.CtxErrorw(ctx, "failed to put object due to check integrity hash not consistent",
					"object_info", uploadObjectTask.GetObjectInfo(), "actual_integrity", hex.EncodeToString(integrity))
				err = ErrInvalidIntegrity
				return ErrInvalidIntegrity
			}
			if uint64(readSize) != uploadObjectTask.GetObjectInfo().GetPayloadSize() {
				log.CtxErrorw(ctx, "readSize is not equal payloadSize", "objectID", uploadObjectTask.GetObjectInfo().Id.Uint64(), "readSize", readSize, "payloadSize", uploadObjectTask.GetObjectInfo().GetPayloadSize())
				if isWholeObject(uploadObjectTask.GetObjectInfo(), stored) {
					err = ErrInvalidIntegrity
					return err
				}
				reject = true
				err = ErrPayloadSize
				return err
			}
			if err = u.reserveObject(ctx, uploadObjectTask); err != nil {
				log.CtxErrorw(ctx, "failed to keep the object reserved", "error", err)
				return err
			}
			startUpdateSignature := time.Now()
			err = u.baseApp.GfSpDB().SetPendingIntegrity(uploadObjectTask.GetObjectInfo(), &corespdb.IntegrityMeta{
				ObjectID:          uploadObjectTask.GetObjectInfo().Id.Uint64(),
				RedundancyIndex:   piecestore.PrimarySPRedundancyIndex,
				PieceChecksumList: checksums,
				IntegrityChecksum: integrity,
				ObjectSize:        uint64(readSize),
			})
			metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_set_integrity_cost").Observe(time.Since(startUpdateSignature).Seconds())
			metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_set_integrity_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
			if err != nil {
				log.CtxErrorw(ctx, "failed to write integrity hash to db", "error", err)
				return ErrGfSpDBWithDetail("failed to write integrity hash to db, error: " + err.Error())
			}
			err = u.baseApp.GfSpDB().UpdateUploadProgress(&corespdb.UploadObjectMeta{
				ObjectID:  uploadObjectTask.GetObjectInfo().Id.Uint64(),
				TaskState: types.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE,
			})
			if err != nil {
				log.CtxErrorw(ctx, "failed to update upload progress", "error", err)
				return ErrGfSpDBWithDetail("failed to update upload progress, error: " + err.Error())
			}
			log.CtxDebugw(ctx, "succeed to upload payload to piece store")
			return nil
		}
		if err != nil {
			log.CtxErrorw(ctx, "stream closed abnormally", "piece_key", pieceKey, "error", err)
			return ErrClosedStream
		}
		checksums = append(checksums, hash.GenerateChecksum(data))
		if stored, err = u.dropOtherChecksums(ctx, uploadObjectTask, stored, segIdx, checksums[segIdx]); err != nil {
			return err
		}
		startPutPiece := time.Now()
		pieceKey = u.baseApp.PieceOp().SegmentPieceKey(uploadObjectTask.GetObjectInfo().Id.Uint64(), segIdx, uploadObjectTask.GetObjectInfo().Version)
		err = u.putPiece(ctx, uploadObjectTask, pieceKey, data)
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_cost").Observe(time.Since(startPutPiece).Seconds())
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		if err != nil {
			return err
		}
		segIdx++
	}
}

func (u *UploadModular) PostUploadObject(ctx context.Context, uploadObjectTask coretask.UploadObjectTask) {
}

func (u *UploadModular) QueryTasks(ctx context.Context, subKey coretask.TKey) ([]coretask.Task, error) {
	uploadTasks, _ := taskqueue.ScanTQueueBySubKey(u.uploadQueue, subKey)
	return uploadTasks, nil
}

func (u *UploadModular) PreResumableUploadObject(ctx context.Context, task coretask.ResumableUploadObjectTask) error {
	if task == nil || task.GetObjectInfo() == nil || task.GetStorageParams() == nil {
		log.CtxErrorw(ctx, "failed to pre upload object, task pointer dangling")
		return ErrDanglingUploadTask
	}
	if task.GetObjectInfo().GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED && !task.GetObjectInfo().GetIsUpdating() {
		log.CtxErrorw(ctx, "failed to pre upload object, object not created or under updating")
		return ErrNotCreatedState
	}
	if err := u.beginUpload(ctx, task); err != nil {
		log.CtxErrorw(ctx, "failed to begin upload object task", "error", err)
		return err
	}
	return nil
}

func (u *UploadModular) HandleResumableUploadObjectTask(ctx context.Context, task coretask.ResumableUploadObjectTask,
	stream io.Reader,
) error {
	var (
		err       error
		pieceKey  string
		readN     int
		readSize  int
		pieceSize uint64
		reject    bool
	)
	defer func() {
		if err != nil {
			task.SetError(err)
		}
		log.CtxDebugw(ctx, "finished to read data from stream", "info", task.Info(),
			"read_size", readSize, "error", err)
		if reject && u.beginReject(ctx, task) {
			go u.rejectCreateObject(ctx, copyTask(task))
			return
		}
		// the next request of the client comes right after the reply
		u.endUpload(ctx, task, err != nil || !task.GetCompleted())
	}()
	defer utilgrpc.FailOnPanic(&err, ErrUploadInterrupted)
	segmentSize := u.baseApp.PieceOp().MaxSegmentPieceSize(task.GetObjectInfo().GetPayloadSize(), task.GetStorageParams().GetMaxSegmentSize())
	offset := task.GetResumeOffset()
	segIdx := uint32(int64(offset) / segmentSize)
	data := make([]byte, segmentSize)
	// an earlier upload that is still in the queue has lost the object
	u.resumeableUploadQueue.PopByKey(task.Key())
	if err = u.resumeableUploadQueue.Push(task); err != nil {
		log.CtxErrorw(ctx, "failed to push upload queue", "error", err)
		return err
	}
	defer u.resumeableUploadQueue.PopTask(task)

	// Snapshot the committed pieces so a retry can verify and skip them.
	var persistedChecksums [][]byte
	var persistedSize uint64
	if task.GetObjectInfo().GetPayloadSize() > 0 {
		persistedChecksums, persistedSize, err = u.validateResumableUploadOffset(task)
		if err != nil {
			log.CtxErrorw(ctx, "failed to upload object, invalid resume offset", "error", err)
			return err
		}
	}

	for {
		if err != nil {
			return err
		}
		data = data[0:segmentSize]
		readN, err = StreamReadAt(stream, data)
		readSize += readN
		data = data[0:readN]

		if task.GetObjectInfo().GetPayloadSize() > 0 && (err == nil || err == io.EOF) && readN > 0 {
			if uint64(readSize) > task.GetObjectInfo().GetPayloadSize()-offset {
				err = ErrPayloadSize
				return err
			}
			if uint64(segIdx)*uint64(segmentSize) < persistedSize {
				if int(segIdx) >= len(persistedChecksums) || !bytes.Equal(hash.GenerateChecksum(data), persistedChecksums[segIdx]) {
					err = ErrInvalidIntegrity
					return err
				}
				// A matching replay must not append bytes or checksums twice.
				if err == nil {
					segIdx++
					continue
				}
				readN = 0
			}
		}

		if err == io.EOF {
			// Keep resumable progress on a segment boundary until the final request.
			if readN > 0 && int64(readN) < segmentSize && !task.GetCompleted() {
				err = ErrClosedStream
				return err
			}
			err = nil
			if readN != 0 {
				pieceKey = u.baseApp.PieceOp().SegmentPieceKey(task.GetObjectInfo().Id.Uint64(), segIdx, task.GetObjectInfo().Version)
				err = u.putPiece(ctx, task, pieceKey, data)
				if err != nil {
					return err
				}
				err = u.baseApp.GfSpDB().AppendPendingPieceChecksum(task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex, hash.GenerateChecksum(data), uint64(readN))
				if err != nil {
					log.CtxErrorw(ctx, "failed to append integrity checksum to db", "error", err)
					return ErrGfSpDBWithDetail("failed to append integrity checksum to db, error: " + err.Error())
				}
			}
			if task.GetCompleted() {
				var pieceChecksumList [][]byte
				pieceChecksumList, pieceSize, err = u.getPieceCheckSumListAndPieceSize(task)
				if err != nil {
					log.CtxErrorw(ctx, "failed to get object integrity hash", "error", err)
					return err
				}
				if task.GetObjectInfo().GetPayloadSize() > 0 && pieceSize != task.GetObjectInfo().GetPayloadSize() {
					log.CtxErrorw(ctx, "payload size error", "expected", pieceSize, "actual", task.GetObjectInfo().GetPayloadSize())
					u.discardPieces(ctx, task, len(pieceChecksumList))
					reject = true
					err = ErrPayloadSize
					return ErrPayloadSize
				}
				integrityHash := hash.GenerateIntegrityHash(pieceChecksumList)
				if !matchesChain(task.GetObjectInfo(), task.GetIsAgentUpload(), integrityHash) {
					log.CtxErrorw(ctx, "invalid integrity hash", "object_info", task.GetObjectInfo(),
						"actual", hex.EncodeToString(integrityHash))
					u.discardPieces(ctx, task, len(pieceChecksumList))
					err = ErrInvalidIntegrity
					return ErrInvalidIntegrity
				}
				if err = u.reserveObject(ctx, task); err != nil {
					log.CtxErrorw(ctx, "failed to keep the object reserved", "error", err)
					return err
				}
				err = u.baseApp.GfSpDB().SetPendingIntegrityChecksum(task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex, integrityHash)
				if err != nil {
					log.CtxErrorw(ctx, "failed to write integrity hash to db", "error", err)
					return ErrGfSpDBWithDetail("failed to write integrity hash to db, error: " + err.Error())
				}
				err = u.baseApp.GfSpDB().UpdateUploadProgress(&corespdb.UploadObjectMeta{
					ObjectID:  task.GetObjectInfo().Id.Uint64(),
					TaskState: types.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE,
				})
				if err != nil {
					log.CtxErrorw(ctx, "failed to update upload progress", "error", err)
					return ErrGfSpDBWithDetail("failed to update upload progress, error: " + err.Error())
				}
			}

			log.CtxDebug(ctx, "succeed to upload payload to piece store")
			return nil
		}
		if err != nil {
			log.CtxErrorw(ctx, "stream closed abnormally", "piece_key", pieceKey, "error", err)
			return ErrClosedStream
		}
		pieceKey = u.baseApp.PieceOp().SegmentPieceKey(task.GetObjectInfo().Id.Uint64(), segIdx, task.GetObjectInfo().GetVersion())
		err = u.putPiece(ctx, task, pieceKey, data)
		if err != nil {
			return err
		}
		err = u.baseApp.GfSpDB().AppendPendingPieceChecksum(task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex, hash.GenerateChecksum(data), uint64(readN))
		if err != nil {
			log.CtxErrorw(ctx, "failed to append integrity checksum to db", "error", err)
			return ErrGfSpDBWithDetail("failed to append integrity checksum to db, error: " + err.Error())
		}
		segIdx++
	}
}

// validateResumableUploadOffset checks that the resume offset fits the stored pieces, and returns their checksums and size.
func (u *UploadModular) validateResumableUploadOffset(task coretask.ResumableUploadObjectTask) ([][]byte, uint64, error) {
	objectInfo := task.GetObjectInfo()
	payloadSize := objectInfo.GetPayloadSize()
	offset := task.GetResumeOffset()
	maxSegmentSize := task.GetStorageParams().GetMaxSegmentSize()
	if maxSegmentSize == 0 {
		return nil, 0, ErrInvalidResumeOffset
	}
	segmentSize := payloadSize
	if payloadSize > maxSegmentSize {
		segmentSize = maxSegmentSize
	}
	if offset > payloadSize || (offset == payloadSize && !task.GetCompleted()) ||
		(offset < payloadSize && offset%segmentSize != 0) {
		return nil, 0, ErrInvalidResumeOffset
	}

	persistedChecksums, persistedSize, err := u.getPieceCheckSumListAndPieceSize(task)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, 0, ErrGfSpDBWithDetail("failed to get resumable upload progress, error: " + err.Error())
	}
	if offset > persistedSize {
		return nil, 0, ErrInvalidResumeOffset
	}
	return persistedChecksums, persistedSize, nil
}

func (*UploadModular) PostResumableUploadObject(ctx context.Context, task coretask.ResumableUploadObjectTask) {
}

func StreamReadAt(stream io.Reader, b []byte) (int, error) {
	if len(b) == 0 {
		return 0, fmt.Errorf("failed to read due to invalid args")
	}

	var (
		totalReadLen int
		curReadLen   int
		err          error
	)

	for {
		curReadLen, err = stream.Read(b[totalReadLen:])
		totalReadLen += curReadLen
		if err != nil || totalReadLen == len(b) {
			return totalReadLen, err
		}
	}
}

func (u *UploadModular) getPieceCheckSumListAndPieceSize(task coretask.ObjectTask) ([][]byte, uint64, error) {
	integrityMeta, err := u.baseApp.GfSpDB().GetPendingIntegrity(task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex)
	if err != nil {
		return nil, 0, err
	}
	return integrityMeta.PieceChecksumList, integrityMeta.ObjectSize, nil
}

// copyTask returns a copy of the task that can be changed while the request still reads its own.
func copyTask(task coretask.ObjectTask) coretask.ObjectTask {
	switch t := task.(type) {
	case *gfsptask.GfSpUploadObjectTask:
		copied, base := *t, *t.Task
		copied.Task = &base
		return &copied
	case *gfsptask.GfSpResumableUploadObjectTask:
		copied, base := *t, *t.Task
		copied.Task = &base
		return &copied
	}
	return task
}

// beginReject reports whether the object may be rejected now: the SP rejects a limited number of objects of one owner at a
// time. An object that is not rejected can be uploaded again. endReject follows when it is rejected.
func (u *UploadModular) beginReject(ctx context.Context, task coretask.ObjectTask) bool {
	u.rejectsMux.Lock()
	defer u.rejectsMux.Unlock()
	owner := task.GetObjectInfo().GetOwner()
	if u.rejects[owner] >= u.maxRejectsPerAccount {
		log.CtxWarnw(ctx, "the object is not rejected, too many objects of its owner are being rejected", "object_id", task.GetObjectInfo().Id,
			"owner", owner, "limit", u.maxRejectsPerAccount)
		return false
	}
	if u.rejects == nil {
		u.rejects = make(map[string]int)
	}
	u.rejects[owner]++
	return true
}

func (u *UploadModular) endReject(task coretask.ObjectTask) {
	u.rejectsMux.Lock()
	defer u.rejectsMux.Unlock()
	owner := task.GetObjectInfo().GetOwner()
	if u.rejects[owner]--; u.rejects[owner] == 0 {
		delete(u.rejects, owner)
	}
}

// rejectCreateObject reject create object when the upload task go wrong such as failed to verify the object payload.
// It goes on after the request has ended, and keeps the object reserved until the chain has rejected it.
func (u *UploadModular) rejectCreateObject(ctx context.Context, task coretask.ObjectTask) {
	ctx = context.WithoutCancel(ctx)
	defer u.endReject(task)
	defer u.endUpload(ctx, task, true)
	objectInfo := task.GetObjectInfo()
	var err error
	for range RejectUnSealObjectRetry {
		start := time.Now()
		if err = u.reserveObject(ctx, task); isRefused(err) {
			break
		} else if err != nil {
			continue
		}
		if err = u.rejectOnChain(ctx, task, start); err == nil {
			log.CtxDebugw(ctx, "succeed to reject unseal object", "objectID", objectInfo.Id.Uint64())
			return
		}
		log.CtxErrorw(ctx, "failed to reject unseal object", "error", err, "objectID", objectInfo.Id.Uint64())
		time.Sleep(RejectUnSealObjectTimeout * time.Second)
	}
	log.CtxErrorw(ctx, "the object is not rejected", "error", err, "objectID", objectInfo.Id.Uint64())
}

// rejectOnChain rejects the object of the task, which was reserved at start, and returns when the chain has done so. The
// object stays reserved for the task in the meantime.
func (u *UploadModular) rejectOnChain(ctx context.Context, task coretask.ObjectTask, start time.Time) error {
	objectInfo := task.GetObjectInfo()
	ctx, stop := u.keepReserved(ctx, task, start)
	defer stop()
	if _, err := u.baseApp.GfSpClient().RejectUnSealObject(ctx, &storagetypes.MsgRejectSealObject{
		BucketName: objectInfo.GetBucketName(),
		ObjectName: objectInfo.GetObjectName(),
	}); err != nil {
		return err
	}
	rejected, err := u.baseApp.Consensus().ListenRejectUnSealObject(ctx, objectInfo.Id.Uint64(), DefaultListenRejectUnSealTimeoutHeight)
	if err != nil {
		return err
	}
	if !rejected {
		return errors.New("the chain still has the object")
	}
	return nil
}

// keepReserved prolongs the reservation that the task got at start until stop is called. The returned context ends when
// the object is given to another task, or shortly before the reservation does if the manager has not prolonged it. The
// caller does not use the task before stop has returned.
func (u *UploadModular) keepReserved(ctx context.Context, task coretask.ObjectTask, start time.Time) (reserved context.Context, stop func()) {
	const keepTime = uploadReserveTime*time.Second - 5*time.Second
	reserved, cancel := context.WithCancel(ctx)
	expiry := time.AfterFunc(keepTime-time.Since(start), cancel)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		ticker := time.NewTicker(renewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-reserved.Done():
				return
			case <-ticker.C:
			}
			start := time.Now()
			err := u.reserveObject(ctx, task)
			if err == nil {
				expiry.Reset(keepTime - time.Since(start))
				continue
			}
			log.CtxErrorw(ctx, "failed to keep the object reserved", "error", err)
			if isRefused(err) {
				cancel()
			}
		}
	}()
	return reserved, func() {
		cancel()
		<-ended
		expiry.Stop()
	}
}
