package uploader

import (
	"bytes"
	"context"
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
	ErrRepeatedTask         = gfsperrors.Register(module.UploadModularName, http.StatusNotAcceptable, 110003, "put object request repeated")
	ErrInvalidIntegrity     = gfsperrors.Register(module.UploadModularName, http.StatusNotAcceptable, 110004, "invalid payload data integrity hash")
	ErrClosedStream         = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110005, "upload payload data stream exception")
	ErrInvalidUploadRequest = gfsperrors.Register(module.UploadModularName, http.StatusConflict, 110006, "the object had already been fully uploaded and any further uploading attempt is not allowed")
	ErrGetObjectUploadState = gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 110007, "failed to get upload object state")
	ErrPayloadSize          = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110008, "The file payload size is inconsistent with the parameter payload size")
	ErrInvalidResumeOffset  = gfsperrors.Register(module.UploadModularName, http.StatusBadRequest, 110009, "invalid resumable upload offset")
	ErrResumableInFlight    = gfsperrors.Register(module.UploadModularName, http.StatusConflict, 110010, "another resumable upload request for this object is in flight")
	ErrUploadInterrupted    = gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 110011, "the upload was interrupted by an internal error, try again later")
)

var (
	// resumableReserveTTL bounds how long a registered reservation may wait for its
	// HandleResumableUploadObjectTask before another request can take the object.
	resumableReserveTTL = 30 * time.Second
	// resumableManagerTimeout bounds each manager call made while the object is reserved, so a
	// stuck manager cannot hold the reservation.
	resumableManagerTimeout = 30 * time.Second
)

type resumableState uint8

const (
	resumableRegistering resumableState = iota // pre-check in progress, the manager is being told
	resumablePending                           // registered with the manager, waiting for the handler
	resumableAdopted                           // the handler is running
)

// resumableReservation marks an object as taken by one resumable request, from its
// pre-check until its handler returns. Only a pending reservation can go stale: a
// registering one ends with its bounded manager call, and an adopted one is live.
type resumableReservation struct {
	task  coretask.ResumableUploadObjectTask // compared by pointer: the request's own task
	state resumableState
	at    int64 // unix nanoseconds the pending state began
}

func (r resumableReservation) stale(now time.Time) bool {
	return r.state == resumablePending && now.Sub(time.Unix(0, r.at)) > resumableReserveTTL
}

// reserveResumableObject takes the object for task in the given state, unless a live
// reservation by another request holds it. Adopting takes over the request's own pending
// reservation. When a stale reservation is taken over, its task is returned as abandoned:
// it is registered with the manager but its handler never started, and the caller retires it.
func (u *UploadModular) reserveResumableObject(objectID uint64, task coretask.ResumableUploadObjectTask,
	state resumableState,
) (mine resumableReservation, abandoned coretask.ResumableUploadObjectTask, ok bool) {
	now := time.Now()
	mine = resumableReservation{task: task, state: state, at: now.UnixNano()}
	for {
		actual, loaded := u.resumableInflight.LoadOrStore(objectID, mine)
		if !loaded {
			return mine, nil, true
		}
		cur := actual.(resumableReservation)
		abandoned = nil
		switch {
		case state == resumableAdopted && cur.task == task && cur.state == resumablePending:
		case cur.stale(now):
			abandoned = cur.task
		default:
			return resumableReservation{}, nil, false
		}
		if u.resumableInflight.CompareAndSwap(objectID, cur, mine) {
			return mine, abandoned, true
		}
	}
}

// reportResumableTask tells the manager the task is done, with whatever error is set on it.
// A positive attemptTimeout bounds each attempt.
func (u *UploadModular) reportResumableTask(ctx context.Context, task coretask.ResumableUploadObjectTask, attemptTimeout time.Duration) error {
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_before_report_manager_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
	if err := retry.Do(func() error {
		reportCtx := context.Background()
		if attemptTimeout > 0 {
			var cancel context.CancelFunc
			reportCtx, cancel = context.WithTimeout(reportCtx, attemptTimeout)
			defer cancel()
		}
		return u.baseApp.GfSpClient().ReportTask(reportCtx, task)
	}, rtyAttem,
		rtyDelay,
		rtyErr,
		retry.OnRetry(func(n uint, err error) {
			log.CtxErrorw(ctx, "failed to report upload object task", "error", err, "attempt", n, "max_attempts", rtyAttNum)
		})); err != nil {
		log.CtxErrorw(ctx, "failed to report upload object task", "error", err)
		return err
	}
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_after_report_manager_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
	return nil
}

// dropResumableTask has the manager drop a registered task that will not run. It is reported
// as an unfinished step with no error: an error would mark the object's upload as failed while
// another request is uploading it, and a completed step would start replication. The caller
// still holds the object, so the drop cannot reach a task registered later at the same offset.
func (u *UploadModular) dropResumableTask(ctx context.Context, task coretask.ResumableUploadObjectTask) error {
	t, ok := task.(*gfsptask.GfSpResumableUploadObjectTask)
	if !ok {
		log.CtxErrorw(ctx, "failed to drop resumable upload task, unexpected task type")
		return ErrDanglingUploadTask
	}
	drop := *t // a copy: the request that owns the task may still be reading it
	drop.Completed = false
	if t.Task != nil {
		inner := *t.Task
		inner.Err = nil
		drop.Task = &inner
	}
	return u.reportResumableTask(ctx, &drop, resumableManagerTimeout)
}

// keepForRetire replaces the caller's reservation with a stale one for task, whose registration
// could not be dropped, so the next request for the object retires it before registering.
func (u *UploadModular) keepForRetire(objectID uint64, held resumableReservation, task coretask.ResumableUploadObjectTask) {
	u.resumableInflight.CompareAndSwap(objectID, held, resumableReservation{task: task, state: resumablePending})
}

func ErrPieceStoreWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 115101, detail)
}

func ErrGfSpDBWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.UploadModularName, http.StatusInternalServerError, 115001, detail)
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
	has := u.uploadQueue.Has(uploadObjectTask.Key())
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_check_repeat_cost").Observe(time.Since(startTime).Seconds())
	if has {
		log.CtxErrorw(ctx, "failed to pre upload object, task repeated")
		return ErrRepeatedTask
	}
	createUploadTime := time.Now()
	err := u.baseApp.GfSpClient().CreateUploadObject(ctx, uploadObjectTask)
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_report_upload_manager_cost").Observe(time.Since(createUploadTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_report_upload_manager_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to begin upload object task")
		return err
	}

	taskState, _, errGetUploadObjectState := u.baseApp.GfSpClient().GetUploadObjectState(ctx, uploadObjectTask.GetObjectInfo().Id.Uint64())
	if errGetUploadObjectState != nil {
		log.CtxErrorw(ctx, "failed to get upload object state")
		return ErrGetObjectUploadState
	}
	if !types.CheckAllowUploadStatus(types.TaskState(taskState)) {
		// It is not allowed to upload piece or object for an object id which had already been fully uploaded.
		log.CtxErrorw(ctx, "failed to put object as the target object had already fully uploaded")
		return ErrInvalidUploadRequest
	}

	return nil
}

func (u *UploadModular) HandleUploadObjectTask(ctx context.Context, uploadObjectTask coretask.UploadObjectTask, stream io.Reader) error {
	if err := u.uploadQueue.Push(uploadObjectTask); err != nil {
		log.CtxErrorw(ctx, "failed to push upload queue", "error", err)
		return err
	}
	defer u.uploadQueue.PopByKey(uploadObjectTask.Key())
	segmentSize := u.baseApp.PieceOp().MaxSegmentPieceSize(uploadObjectTask.GetObjectInfo().GetPayloadSize(),
		uploadObjectTask.GetStorageParams().GetMaxSegmentSize())
	var (
		err       error
		segIdx    uint32 = 0
		pieceKey  string
		integrity []byte
		checksums [][]byte
		readN     int
		readSize  int
		data      = make([]byte, segmentSize)
	)
	metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_begin_from_task_create").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
	defer func() {
		if err != nil {
			uploadObjectTask.SetError(err)
		}
		log.CtxDebugw(ctx, "finished to read data from stream", "info", uploadObjectTask.Info(),
			"read_size", readSize, "error", err)
		uploadObjectTask.AppendLog("uploader-report-upload-task")
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_end_from_task_create").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		go func() {
			metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_before_report_manager_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
			if err = retry.Do(func() error {
				return u.baseApp.GfSpClient().ReportTask(context.Background(), uploadObjectTask)
			}, rtyAttem,
				rtyDelay,
				rtyErr,
				retry.OnRetry(func(n uint, err error) {
					log.CtxErrorw(ctx, "failed to report upload object task", "error", err, "attempt", n, "max_attempts", rtyAttNum)
				})); err != nil {
				log.CtxErrorw(ctx, "failed to report upload object task", "error", err)
			}
			metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_after_report_manager_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		}()
	}()
	defer failOnPanic(&err)
	startTime := time.Now()
	for {
		if err != nil {
			return err
		}
		data = data[0:segmentSize]
		startReadFromGateway := time.Now()
		readN, err = StreamReadAt(stream, data)
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_read_data_cost").Observe(time.Since(startReadFromGateway).Seconds())
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_read_data_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		readSize += readN
		data = data[0:readN]

		if err == io.EOF {
			err = nil
			if readN != 0 { // the last segment piece
				pieceKey = u.baseApp.PieceOp().SegmentPieceKey(uploadObjectTask.GetObjectInfo().Id.Uint64(), segIdx, uploadObjectTask.GetObjectInfo().Version)
				checksums = append(checksums, hash.GenerateChecksum(data))
				startPutPiece := time.Now()
				err = u.baseApp.PieceStore().PutPiece(ctx, pieceKey, data)
				metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_cost").Observe(time.Since(startPutPiece).Seconds())
				metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_end").Observe(time.Since(startTime).Seconds())
				if err != nil {
					log.CtxErrorw(ctx, "failed to put segment piece to piece store", "piece_key", pieceKey, "error", err)
					return ErrPieceStoreWithDetail("failed to put segment piece to piece store, piece_key: " + pieceKey + ", error: " + err.Error())
				}
			}
			integrity = hash.GenerateIntegrityHash(checksums)
			if !uploadObjectTask.GetIsAgentUpload() {
				expectedChecksum := util.GetExpectedChecksum(uploadObjectTask.GetObjectInfo().GetChecksums(), piecestore.PrimarySPRedundancyIndex)
				if !bytes.Equal(integrity, expectedChecksum) {
					log.CtxErrorw(ctx, "failed to put object due to check integrity hash not consistent",
						"object_info", uploadObjectTask.GetObjectInfo(), "actual_integrity", hex.EncodeToString(integrity),
						"expected_integrity", hex.EncodeToString(expectedChecksum))
					err = ErrInvalidIntegrity
					return ErrInvalidIntegrity
				}
			}
			if uint64(readSize) != uploadObjectTask.GetObjectInfo().GetPayloadSize() {
				log.CtxErrorw(ctx, "readSize is not equal payloadSize", "objectID", uploadObjectTask.GetObjectInfo().Id.Uint64(), "readSize", readSize, "payloadSize", uploadObjectTask.GetObjectInfo().GetPayloadSize())
				go u.rejectCreateObject(ctx, uploadObjectTask.GetObjectInfo())
				return ErrPayloadSize
			}
			startUpdateSignature := time.Now()
			if uploadObjectTask.GetObjectInfo().GetIsUpdating() {
				integrityMeta := &corespdb.ShadowIntegrityMeta{
					ObjectID:          uploadObjectTask.GetObjectInfo().Id.Uint64(),
					RedundancyIndex:   piecestore.PrimarySPRedundancyIndex,
					PieceChecksumList: checksums,
					IntegrityChecksum: integrity,
					Version:           uploadObjectTask.GetObjectInfo().GetVersion(),
					ObjectSize:        uint64(readSize),
				}
				err = u.baseApp.GfSpDB().SetShadowObjectIntegrity(integrityMeta)
			} else {
				integrityMeta := &corespdb.IntegrityMeta{
					ObjectID:          uploadObjectTask.GetObjectInfo().Id.Uint64(),
					RedundancyIndex:   piecestore.PrimarySPRedundancyIndex,
					PieceChecksumList: checksums,
					IntegrityChecksum: integrity,
					ObjectSize:        uint64(readSize),
				}
				err = u.baseApp.GfSpDB().SetObjectIntegrity(integrityMeta)
			}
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
		startPutPiece := time.Now()
		pieceKey = u.baseApp.PieceOp().SegmentPieceKey(uploadObjectTask.GetObjectInfo().Id.Uint64(), segIdx, uploadObjectTask.GetObjectInfo().Version)
		err = u.baseApp.PieceStore().PutPiece(ctx, pieceKey, data)
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_cost").Observe(time.Since(startPutPiece).Seconds())
		metrics.PerfPutObjectTime.WithLabelValues("uploader_put_object_server_put_piece_end").Observe(time.Since(time.Unix(uploadObjectTask.GetCreateTime(), 0)).Seconds())
		if err != nil {
			log.CtxErrorw(ctx, "failed to put segment piece to piece store", "error", err)
			return ErrPieceStoreWithDetail("failed to put segment piece to piece store, error: " + err.Error())
		}
		segIdx++
	}
}

// failOnPanic sets err when the upload panics, so that the task is reported as failed, and passes the panic on.
func failOnPanic(err *error) {
	if p := recover(); p != nil {
		*err = ErrUploadInterrupted
		panic(p)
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
	if u.resumeableUploadQueue.Has(task.Key()) {
		log.CtxErrorw(ctx, "failed to pre upload object, task repeated")
		return ErrRepeatedTask
	}
	taskState, _, errGetUploadObjectState := u.baseApp.GfSpClient().GetUploadObjectState(ctx, task.GetObjectInfo().Id.Uint64())
	if errGetUploadObjectState != nil {
		log.CtxErrorw(ctx, "failed to get upload object state")
		return ErrGetObjectUploadState
	}
	log.CtxInfo(ctx, "taskState is ", taskState, "task is ", task)
	if !types.CheckAllowUploadStatus(types.TaskState(taskState)) {
		// It is not allowed to upload piece or object for an object id which had already been fully uploaded.
		log.CtxErrorw(ctx, "failed to put object as the target object had already fully uploaded")
		return ErrInvalidUploadRequest
	}
	if task.GetObjectInfo().GetPayloadSize() > 0 {
		if err := u.validateResumableUploadOffset(task); err != nil {
			log.CtxErrorw(ctx, "failed to pre upload object, invalid resume offset", "error", err)
			return err
		}
	}
	// Reserve the object before the manager learns of the task, so a request that loses to
	// another one leaves no task behind in the manager. The reservation cannot go stale while
	// the manager call is in progress; its deadline starts once the task is registered.
	objectID := task.GetObjectInfo().Id.Uint64()
	reservation, abandoned, ok := u.reserveResumableObject(objectID, task, resumableRegistering)
	if !ok {
		log.CtxErrorw(ctx, "failed to pre upload object, another resumable request for the object is in flight")
		return ErrResumableInFlight
	}
	if abandoned != nil {
		// Retire the abandoned registration first, or a retry at its offset is refused as repeated.
		if err := u.dropResumableTask(ctx, abandoned); err != nil {
			u.keepForRetire(objectID, reservation, abandoned)
			return err
		}
	}
	registerCtx, cancel := context.WithTimeout(ctx, resumableManagerTimeout)
	err := u.baseApp.GfSpClient().CreateResumableUploadObject(registerCtx, task)
	cutShort := registerCtx.Err() != nil
	cancel()
	if err != nil {
		log.CtxErrorw(ctx, "failed to begin upload object task", "error", err)
		// The manager may have registered the task before the call was cut short.
		if cutShort && u.dropResumableTask(ctx, task) != nil {
			u.keepForRetire(objectID, reservation, task)
			return err
		}
		u.resumableInflight.CompareAndDelete(objectID, reservation)
		return err
	}
	// Nothing else replaces a registering reservation, so the object is still this request's.
	u.resumableInflight.Store(objectID, resumableReservation{task: task, state: resumablePending, at: time.Now().UnixNano()})

	return nil
}

func (u *UploadModular) HandleResumableUploadObjectTask(ctx context.Context, task coretask.ResumableUploadObjectTask,
	stream io.Reader,
) error {
	// Handle one resumable request per object at a time, so the persisted progress a request
	// reads cannot be moved by another request appending to the same object.
	objectID := task.GetObjectInfo().Id.Uint64()
	reservation, abandoned, ok := u.reserveResumableObject(objectID, task, resumableAdopted)
	if !ok {
		// The request that took this task's stale reservation already retired its registration.
		log.CtxErrorw(ctx, "failed to handle resumable upload, another request for the object is in flight")
		return ErrResumableInFlight
	}
	defer u.resumableInflight.CompareAndDelete(objectID, reservation)
	if abandoned != nil {
		if err := u.dropResumableTask(ctx, abandoned); err != nil {
			u.keepForRetire(objectID, reservation, abandoned)
			return err
		}
	}
	if err := u.resumeableUploadQueue.Push(task); err != nil {
		log.CtxErrorw(ctx, "failed to push upload queue", "error", err)
		if u.dropResumableTask(ctx, task) != nil {
			u.keepForRetire(objectID, reservation, task)
		}
		return err
	}
	defer u.resumeableUploadQueue.PopByKey(task.Key())
	segmentSize := u.baseApp.PieceOp().MaxSegmentPieceSize(task.GetObjectInfo().GetPayloadSize(), task.GetStorageParams().GetMaxSegmentSize())
	offset := task.GetResumeOffset()
	isUpdate := task.GetObjectInfo().GetIsUpdating()

	var (
		err       error
		segIdx    = uint32(int64(offset) / segmentSize)
		pieceKey  string
		readN     int
		readSize  int
		data      = make([]byte, segmentSize)
		pieceSize uint64
	)
	defer func() {
		if err != nil {
			task.SetError(err)
		}
		log.CtxDebugw(ctx, "finished to read data from stream", "info", task.Info(),
			"read_size", readSize, "error", err)
		go u.reportResumableTask(ctx, task, 0)
	}()
	defer failOnPanic(&err)

	// Snapshot the committed pieces so a retry can verify and skip them.
	var persistedChecksums [][]byte
	var persistedSize uint64
	if task.GetObjectInfo().GetPayloadSize() > 0 {
		persistedChecksums, persistedSize, err = u.getPieceCheckSumListAndPieceSize(task, isUpdate)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = nil
		} else if err != nil {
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
				err = u.baseApp.PieceStore().PutPiece(ctx, pieceKey, data)
				if err != nil {
					log.CtxErrorw(ctx, "failed to put segment piece to piece store", "piece_key", pieceKey, "error", err)
					return ErrPieceStoreWithDetail(fmt.Sprintf("failed to put segment piece to piece store, piece_key: %s, error: %s",
						pieceKey, err.Error()))
				}
				err = u.updatePieceCheckSum(task, data, isUpdate, uint64(readN))
				if err != nil {
					log.CtxErrorw(ctx, "failed to append integrity checksum to db", "error", err)
					return ErrGfSpDBWithDetail("failed to append integrity checksum to db, error: " + err.Error())
				}
			}
			if task.GetCompleted() {
				var pieceChecksumList [][]byte
				pieceChecksumList, pieceSize, err = u.getPieceCheckSumListAndPieceSize(task, isUpdate)
				if err != nil {
					log.CtxErrorw(ctx, "failed to get object integrity hash", "error", err)
					return err
				}
				if task.GetObjectInfo().GetPayloadSize() > 0 && pieceSize != task.GetObjectInfo().GetPayloadSize() {
					log.CtxErrorw(ctx, "payload size error", "expected", pieceSize, "actual", task.GetObjectInfo().GetPayloadSize())
					go u.rejectCreateObject(ctx, task.GetObjectInfo())
					err = ErrPayloadSize
					return ErrPayloadSize
				}
				integrityHash := hash.GenerateIntegrityHash(pieceChecksumList)
				expectedChecksum := util.GetExpectedChecksum(task.GetObjectInfo().GetChecksums(), piecestore.PrimarySPRedundancyIndex)
				if !task.GetIsAgentUpload() && !bytes.Equal(integrityHash, expectedChecksum) {
					log.CtxErrorw(ctx, "invalid integrity hash", "object_info", task.GetObjectInfo(),
						"actual", hex.EncodeToString(integrityHash), "expected", hex.EncodeToString(expectedChecksum))
					err = ErrInvalidIntegrity
					return ErrInvalidIntegrity
				}
				err = u.updateIntegrityChecksum(task.GetObjectInfo().Id.Uint64(), integrityHash, isUpdate)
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
		err = u.baseApp.PieceStore().PutPiece(ctx, pieceKey, data)
		if err != nil {
			log.CtxErrorw(ctx, "failed to put segment piece to piece store", "error", err)
			return ErrPieceStoreWithDetail("failed to put segment piece to piece store, error: " + err.Error())
		}
		err = u.updatePieceCheckSum(task, data, isUpdate, uint64(readN))
		if err != nil {
			log.CtxErrorw(ctx, "failed to append integrity checksum to db", "error", err)
			return ErrGfSpDBWithDetail("failed to append integrity checksum to db, error: " + err.Error())
		}
		segIdx++
	}
}

func (u *UploadModular) validateResumableUploadOffset(task coretask.ResumableUploadObjectTask) error {
	objectInfo := task.GetObjectInfo()
	payloadSize := objectInfo.GetPayloadSize()
	offset := task.GetResumeOffset()
	maxSegmentSize := task.GetStorageParams().GetMaxSegmentSize()
	if maxSegmentSize == 0 {
		return ErrInvalidResumeOffset
	}
	segmentSize := payloadSize
	if payloadSize > maxSegmentSize {
		segmentSize = maxSegmentSize
	}
	if offset > payloadSize || (offset == payloadSize && !task.GetCompleted()) ||
		(offset < payloadSize && offset%segmentSize != 0) {
		return ErrInvalidResumeOffset
	}

	var (
		persistedSize uint64
		err           error
	)
	if objectInfo.GetIsUpdating() {
		var meta *corespdb.ShadowIntegrityMeta
		meta, err = u.baseApp.GfSpDB().GetShadowObjectIntegrity(objectInfo.Id.Uint64(), piecestore.PrimarySPRedundancyIndex)
		if err == nil {
			persistedSize = meta.ObjectSize
		}
	} else {
		var meta *corespdb.IntegrityMeta
		meta, err = u.baseApp.GfSpDB().GetObjectIntegrity(objectInfo.Id.Uint64(), piecestore.PrimarySPRedundancyIndex)
		if err == nil {
			persistedSize = meta.ObjectSize
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if offset != 0 {
			return ErrInvalidResumeOffset
		}
		return nil
	}
	if err != nil {
		return ErrGfSpDBWithDetail("failed to get resumable upload progress, error: " + err.Error())
	}
	if offset > persistedSize {
		return ErrInvalidResumeOffset
	}
	return nil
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

func (u *UploadModular) updatePieceCheckSum(task coretask.ResumableUploadObjectTask, data []byte, isUpdate bool, dataLength uint64) error {
	var err error
	if isUpdate {
		err = u.baseApp.GfSpDB().UpdateShadowPieceChecksum(task.GetObjectInfo().Id.Uint64(), piecestore.PrimarySPRedundancyIndex, hash.GenerateChecksum(data), task.GetObjectInfo().GetVersion(), dataLength)
	} else {
		err = u.baseApp.GfSpDB().UpdatePieceChecksum(task.GetObjectInfo().Id.Uint64(), piecestore.PrimarySPRedundancyIndex, hash.GenerateChecksum(data), dataLength)
	}
	return err
}

func (u *UploadModular) getPieceCheckSumListAndPieceSize(task coretask.ResumableUploadObjectTask, isUpdate bool) ([][]byte, uint64, error) {
	if isUpdate {
		shadowIntegrityMeta, err := u.baseApp.GfSpDB().GetShadowObjectIntegrity(task.GetObjectInfo().Id.Uint64(), piecestore.PrimarySPRedundancyIndex)
		if err != nil {
			return nil, 0, err
		}
		return shadowIntegrityMeta.PieceChecksumList, shadowIntegrityMeta.ObjectSize, nil
	}
	integrityMeta, err := u.baseApp.GfSpDB().GetObjectIntegrity(task.GetObjectInfo().Id.Uint64(), piecestore.PrimarySPRedundancyIndex)
	if err != nil {
		return nil, 0, err
	}
	return integrityMeta.PieceChecksumList, integrityMeta.ObjectSize, nil
}

func (u *UploadModular) updateIntegrityChecksum(objectID uint64, integrityHash []byte, isUpdate bool) error {
	var err error
	if isUpdate {
		shadowIntegrityMeta := &corespdb.ShadowIntegrityMeta{
			ObjectID:          objectID,
			RedundancyIndex:   piecestore.PrimarySPRedundancyIndex,
			IntegrityChecksum: integrityHash,
		}
		err = u.baseApp.GfSpDB().UpdateShadowIntegrityChecksum(shadowIntegrityMeta)
	} else {
		integrityMeta := &corespdb.IntegrityMeta{
			ObjectID:          objectID,
			RedundancyIndex:   piecestore.PrimarySPRedundancyIndex,
			IntegrityChecksum: integrityHash,
		}
		err = u.baseApp.GfSpDB().UpdateIntegrityChecksum(integrityMeta)
	}
	return err
}

// rejectCreateObject reject create object when the upload task go wrong such as failed to verify the object payload
func (u *UploadModular) rejectCreateObject(ctx context.Context, objectInfo *storagetypes.ObjectInfo) {
	rejectUnSealObjectMsg := &storagetypes.MsgRejectSealObject{
		BucketName: objectInfo.GetBucketName(),
		ObjectName: objectInfo.GetObjectName(),
	}

	var err error

	for i := 0; i < RejectUnSealObjectRetry; i++ {
		_, err = u.baseApp.GfSpClient().RejectUnSealObject(ctx, rejectUnSealObjectMsg)
		if err != nil {
			time.Sleep(RejectUnSealObjectTimeout * time.Second)
		} else {
			log.CtxDebugw(ctx, "succeed to reject unseal object", "objectID", objectInfo.Id.Uint64())
			reject, err := u.baseApp.Consensus().ListenRejectUnSealObject(ctx, objectInfo.Id.Uint64(), DefaultListenRejectUnSealTimeoutHeight)
			if err != nil {
				log.CtxErrorw(ctx, "failed to reject unseal object", "error", err, "objectID", objectInfo.Id.Uint64())
				continue
			}
			if !reject {
				log.CtxErrorw(ctx, "failed to reject unseal object", "objectID", objectInfo.Id.Uint64())
				continue
			}
			break
		}
	}
	if err != nil {
		log.CtxErrorw(ctx, "failed to reject unseal object", "error", err, "objectID", objectInfo.Id.Uint64())
		return
	}
}
