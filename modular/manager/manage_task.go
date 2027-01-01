package manager

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/mocachain/moca-storage-provider/core/piecestore"

	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/gfspvgmgr"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	"github.com/mocachain/moca-storage-provider/modular/uploader"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

var (
	ErrDanglingTask         = gfsperrors.Register(module.ManageModularName, http.StatusBadRequest, 60001, "OoooH... request lost")
	ErrRepeatedTask         = gfsperrors.Register(module.ManageModularName, http.StatusNotAcceptable, 60002, "request repeated")
	ErrExceedTask           = gfsperrors.Register(module.ManageModularName, http.StatusNotAcceptable, 60003, "OoooH... request exceed, try again later")
	ErrCanceledTask         = gfsperrors.Register(module.ManageModularName, http.StatusBadRequest, 60004, "task canceled")
	ErrFutureSupport        = gfsperrors.Register(module.ManageModularName, http.StatusNotFound, 60005, "future support")
	ErrNotifyMigrateSwapOut = gfsperrors.Register(module.ManageModularName, http.StatusNotAcceptable, 60006, "failed to notify swap out start")
	ErrExceedAccountTask    = gfsperrors.Register(module.ManageModularName, http.StatusNotAcceptable, 60007, "the account has too many unfinished uploads, try again later")
	ErrBucketMigrating      = gfsperrors.Register(module.ManageModularName, http.StatusNotAcceptable, 60008, "the bucket is migrating")
)

const (
	bucketMigrationGCInterval = 10 * time.Second
	// dispatchInterval is the time after which a waiting DispatchTask looks at all tasks again.
	dispatchInterval = time.Second
)

func ErrGfSpDBWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.ManageModularName, http.StatusInternalServerError, 65201, detail)
}

func ErrConsensusWithDetail(detail string) *gfsperrors.GfSpError {
	return gfsperrors.Register(module.ManageModularName, http.StatusInternalServerError, 65202, detail)
}

// DispatchTask hands out a task that fits the limit. It waits for one until the context ends.
func (m *ManageModular) DispatchTask(ctx context.Context, limit rcmgr.Limit) (task.Task, error) {
	ticker := time.NewTicker(dispatchInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if next := m.nextTask(limit, util.GetRPCRemoteAddress(ctx)); next != nil {
			m.notifyTaskAdded() // for the next one that waits, there can be more tasks
			log.CtxDebugw(ctx, "dispatch task to executor", "key_info", next.Info())
			return next, nil
		}
		select {
		case <-ctx.Done():
		case <-m.taskAdded:
		case <-ticker.C:
		}
	}
	log.CtxErrorw(ctx, "dispatch task context is canceled")
	return nil, nil
}

// nextTask picks one of the queues that have a task for the limit, at random and weighted with the priorities of these
// tasks, and hands out its task. The task stays in the queue until it is reported, or until its timeout.
func (m *ManageModular) nextTask(limit rcmgr.Limit, executor string) task.Task {
	m.dispatchMux.Lock()
	defer m.dispatchMux.Unlock()
	var (
		picked        taskqueue.TQueueOnStrategyWithLimit
		totalPriority int
	)
	for _, queue := range []taskqueue.TQueueOnStrategyWithLimit{
		m.replicateQueue, m.sealQueue, m.receiveQueue, m.gcObjectQueue, m.gcZombieQueue, m.gcMetaQueue,
		m.recoveryQueue, m.migrateGVGQueue, m.gcBucketMigrationQueue, m.gcStaleVersionObjectQueue,
	} {
		top := queue.TopByLimit(limit)
		if top == nil || top.GetPriority() == task.UnSchedulingPriority {
			continue
		}
		priority := int(top.GetPriority())
		totalPriority += priority
		if rand.Intn(totalPriority) < priority {
			picked = queue
		}
	}
	if picked == nil {
		return nil
	}
	return picked.MarkByLimit(limit, func(t task.Task) {
		t.IncRetry()
		t.SetError(nil)
		t.SetUpdateTime(time.Now().Unix())
		t.SetAddress(executor)
	})
}

// notifyTaskAdded lets one waiting DispatchTask look for a task without waiting for its next interval.
func (m *ManageModular) notifyTaskAdded() {
	select {
	case m.taskAdded <- struct{}{}:
	default:
	}
}

func (m *ManageModular) HandleCreateUploadObjectTask(ctx context.Context, task task.UploadObjectTask) error {
	if task == nil {
		log.CtxErrorw(ctx, "failed to handle begin upload object due to task pointer dangling")
		return ErrDanglingTask
	}
	return m.beginUpload(ctx, m.uploadQueue, task, task.GetIsAgentUpload())
}

// beginUpload makes the task the only upload of its object until it is reported as done, or until another upload asks for
// the object after the timeout of the task. An upload has an address of its own. It sends its task again to start the
// timeout again, now with an update time.
func (m *ManageModular) beginUpload(ctx context.Context, queue taskqueue.TQueueOnStrategy, task task.ObjectTask, isAgentUpload bool) error {
	begun := task.GetAddress() != "" && task.GetUpdateTime() != 0
	task.SetUpdateTime(time.Now().Unix())
	if err := m.reserveObject(ctx, queue, task, begun); err != nil {
		log.CtxErrorw(ctx, "failed to reserve the object of an upload", "begun", begun, "task_info", task.Info(), "error", err)
		return err
	}
	if begun {
		return nil
	}
	err := m.recordUpload(ctx, task.GetObjectInfo(), isAgentUpload)
	if err == nil {
		err = ctx.Err() // nobody ends an upload whose uploader has given up on this call
	}
	if err != nil {
		log.CtxErrorw(ctx, "failed to record upload", "task_info", task.Info(), "error", err)
		queue.PopTask(task)
		return err
	}
	return nil
}

// reserveObject puts the task in the queue, unless another task has the object. A task that has begun replaces itself.
func (m *ManageModular) reserveObject(ctx context.Context, queue taskqueue.TQueueOnStrategy, task task.ObjectTask, begun bool) error {
	m.uploadMux.Lock()
	defer m.uploadMux.Unlock()
	if begun {
		if !queue.PopTask(ownTask(queue, task)) {
			return ErrRepeatedTask
		}
		return queue.Push(task)
	}
	return m.takeObject(ctx, queue, task, m.maxUploadObjectNumberPerAccount)
}

// pushRetriedReplicate puts the replicate task of an earlier upload in the queue, unless another task has the object or
// there are too many unfinished uploads.
func (m *ManageModular) pushRetriedReplicate(ctx context.Context, task task.ReplicatePieceTask) error {
	m.uploadMux.Lock()
	defer m.uploadMux.Unlock()
	return m.takeObject(ctx, m.replicateQueue, task, m.maxUploadObjectNumber)
}

// takeObject puts the task in the queue if no other task has the object, also not one that is between two queues, and if
// the SP and the account have room for another unfinished upload. An upload of the object whose timeout is over loses the
// object to the task. The caller holds uploadMux.
func (m *ManageModular) takeObject(ctx context.Context, queue interface{ Push(task.Task) error }, task task.ObjectTask, accountLimit int) (err error) {
	putBack, err := m.freeObject(ctx, task)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			putBack()
		}
	}()
	if !m.hasUploadRoom(m.maxUploadObjectNumber, func(string) bool { return true }) {
		return ErrExceedTask
	}
	if !m.hasUploadRoom(accountLimit, func(account string) bool { return account == uploadAccount(task) }) {
		return ErrExceedAccountTask
	}
	err = queue.Push(task)
	if errors.Is(err, gfsptqueue.ErrTaskQueueExceed) {
		return ErrExceedTask
	}
	return err
}

// freeObject returns an error if another task has the object, also one that is between two queues. An upload of the object
// whose timeout is over is taken out of its queue, putBack undoes that. The caller holds uploadMux.
func (m *ManageModular) freeObject(ctx context.Context, t task.Task) (putBack func(), err error) {
	if _, moving := m.movingUploads[t.Key()]; moving {
		return nil, ErrRepeatedTask
	}
	var undo []func()
	putBack = func() {
		for _, f := range undo {
			f()
		}
	}
	for _, uploads := range []taskqueue.TQueueOnStrategy{m.uploadQueue, m.resumableUploadQueue} {
		if earlier := queuedTask(uploads, t.Key()); earlier != nil && earlier.Expired() && uploads.PopTask(earlier) {
			undo = append(undo, func() { _ = uploads.Push(earlier) }) // it had this place before
		}
	}
	if m.TaskUploading(ctx, t) {
		putBack()
		return nil, ErrRepeatedTask
	}
	return putBack, nil
}

// holdObject keeps the object of the task for the caller until the returned func is called, unless another task has it. An
// upload of the object whose timeout is over loses the object.
func (m *ManageModular) holdObject(ctx context.Context, task task.ObjectTask) (release func(), err error) {
	m.uploadMux.Lock()
	defer m.uploadMux.Unlock()
	if _, err = m.freeObject(ctx, task); err != nil {
		return nil, err
	}
	return m.keepObject(task), nil
}

// endUpload takes the task out of the queue. A failed task gets its error recorded, unless it has lost its object: it keeps
// the object until its error is recorded.
func (m *ManageModular) endUpload(ctx context.Context, queue taskqueue.TQueueOnStrategy, task task.ObjectTask) error {
	if task.Error() != nil {
		log.CtxErrorw(ctx, "reports failed upload object task", "task_info", task.Info(), "error", task.Error())
		metrics.ManagerCounter.WithLabelValues(ManagerFailureUpload).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerFailureUpload).Observe(
			time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
		task.SetUpdateTime(time.Now().Unix())
		if err := m.reserveObject(ctx, queue, task, true); err != nil {
			log.CtxErrorw(ctx, "failed to keep the object of a failed upload", "task_info", task.Info(), "error", err)
			return nil
		}
		if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID:         task.GetObjectInfo().Id.Uint64(),
			TaskState:        types.TaskState_TASK_STATE_UPLOAD_OBJECT_ERROR,
			ErrorDescription: task.Error().Error(),
		}); err != nil {
			log.CtxErrorw(ctx, "failed to update object task state", "task_info", task.Info(), "error", err)
		}
		queue.PopTask(task)
		return nil
	}

	m.uploadMux.Lock()
	defer m.uploadMux.Unlock()
	queue.PopTask(ownTask(queue, task))
	if m.TaskUploading(ctx, task) {
		log.CtxErrorw(ctx, "uploading object repeated")
		return ErrRepeatedTask
	}
	metrics.ManagerCounter.WithLabelValues(ManagerSuccessUpload).Inc()
	metrics.ManagerTime.WithLabelValues(ManagerSuccessUpload).Observe(
		time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
	return nil
}

// queuedTask returns the task that the queue has under the key, or nil.
func queuedTask(queue taskqueue.TQueueOnStrategy, key task.TKey) (queued task.Task) {
	queue.ScanTask(func(t task.Task) {
		if t.Key() == key {
			queued = t
		}
	})
	return queued
}

// ownTask returns the task that the queue has from the same upload as the given one, or nil.
func ownTask(queue taskqueue.TQueueOnStrategy, sent task.Task) task.Task {
	if queued := queuedTask(queue, sent.Key()); queued != nil && queued.GetAddress() == sent.GetAddress() {
		return queued
	}
	return nil
}

// recordUpload creates the upload record of the object. An object that has one keeps it, if its upload is not complete.
func (m *ManageModular) recordUpload(ctx context.Context, object *storagetypes.ObjectInfo, isAgentUpload bool) error {
	onChain, err := m.baseApp.Consensus().QueryObjectInfoByID(ctx, object.Id.String())
	if err != nil {
		return ErrConsensusWithDetail("failed to query object info, error: " + err.Error())
	}
	if onChain.GetObjectStatus() == storagetypes.OBJECT_STATUS_SEALED && onChain.GetVersion() >= object.GetVersion() {
		return uploader.ErrInvalidUploadRequest
	}
	err = m.baseApp.GfSpDB().InsertUploadProgress(object, isAgentUpload)
	if err == nil {
		return nil
	}
	if !strings.Contains(err.Error(), "Duplicate entry") {
		return ErrGfSpDBWithDetail("failed to create upload object progress, error: " + err.Error())
	}
	state, _, err := m.baseApp.GfSpDB().GetUploadState(object.Id.Uint64())
	if err != nil {
		return ErrGfSpDBWithDetail("failed to get upload object state, error: " + err.Error())
	}
	if !types.CheckAllowUploadStatus(state) {
		return uploader.ErrInvalidUploadRequest
	}
	return nil
}

func (m *ManageModular) HandleDoneUploadObjectTask(ctx context.Context, task task.UploadObjectTask) error {
	if task == nil || task.GetObjectInfo() == nil || task.GetStorageParams() == nil {
		log.CtxErrorw(ctx, "failed to handle done upload object due to pointer dangling")
		return ErrDanglingTask
	}
	defer m.moveUpload(task)()
	if err := m.endUpload(ctx, m.uploadQueue, task); err != nil || task.Error() != nil {
		return err
	}
	log.Debugw("UploadObjectTask info", "task", task)
	return m.pickGVGAndReplicate(ctx, task.GetVirtualGroupFamilyId(), task, task.GetIsAgentUpload())
}

func (m *ManageModular) pickGVGAndReplicate(ctx context.Context, vgfID uint32, task task.ObjectTask, isAgentUpload bool) error {
	startPickGVGTime := time.Now()
	gvgMeta, err := m.pickGlobalVirtualGroup(ctx, vgfID, task.GetStorageParams())
	log.CtxInfow(ctx, "pick global virtual group", "time_cost", time.Since(startPickGVGTime).Seconds(), "gvg_meta", gvgMeta, "error", err)
	if err != nil {
		// If there is no way to create a new GVG, release all sp from freeze Pool, better than not serving requests.
		m.virtualGroupManager.ReleaseAllSP()
		return err
	}
	replicateTask := &gfsptask.GfSpReplicatePieceTask{}
	replicateTask.InitReplicatePieceTask(task.GetObjectInfo(), task.GetStorageParams(),
		m.baseApp.TaskPriority(replicateTask),
		m.baseApp.TaskTimeout(replicateTask, task.GetObjectInfo().GetPayloadSize()),
		m.baseApp.TaskMaxRetry(replicateTask), isAgentUpload)
	replicateTask.GlobalVirtualGroupId = gvgMeta.ID
	replicateTask.SecondaryEndpoints = gvgMeta.SecondarySPEndpoints
	log.Debugw("replicate task info", "task", replicateTask, "gvg_meta", gvgMeta)
	replicateTask.SetCreateTime(task.GetCreateTime())
	replicateTask.SetLogs(task.GetLogs())
	replicateTask.SetRetry(task.GetRetry())
	replicateTask.AppendLog("manager-create-replicate-task")
	err = m.replicateQueue.Push(replicateTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to push replicate piece task to queue", "error", err)
		return err
	}
	m.notifyTaskAdded()
	go func() {
		err = m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID:  task.GetObjectInfo().Id.Uint64(),
			TaskState: types.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING,
		})
		if err != nil {
			log.Errorw("failed to update object task state", "task_info", task.Info(), "error", err)
			return
		}
		log.Debugw("succeed to done upload object and waiting for scheduling to replicate piece", "task_info", task.Info())
	}()
	return nil
}

func (m *ManageModular) HandleCreateResumableUploadObjectTask(ctx context.Context, task task.ResumableUploadObjectTask) error {
	if task == nil {
		log.CtxErrorw(ctx, "failed to handle begin upload object due to task pointer dangling")
		return ErrDanglingTask
	}
	return m.beginUpload(ctx, m.resumableUploadQueue, task, task.GetIsAgentUpload())
}

func (m *ManageModular) HandleDoneResumableUploadObjectTask(ctx context.Context, task task.ResumableUploadObjectTask) error {
	if task == nil || task.GetObjectInfo() == nil || task.GetStorageParams() == nil {
		log.CtxErrorw(ctx, "failed to handle done upload object, pointer dangling")
		return ErrDanglingTask
	}
	defer m.moveUpload(task)()
	if err := m.endUpload(ctx, m.resumableUploadQueue, task); err != nil || task.Error() != nil {
		return err
	}

	// During a resumable upload, the uploader reports each uploaded segment to the manager.
	// Once all segments are reported as completed, the replication process can begin.
	if !task.GetCompleted() {
		return nil
	}

	startPickGVGTime := time.Now()
	gvgMeta, err := m.pickGlobalVirtualGroup(ctx, task.GetVirtualGroupFamilyId(), task.GetStorageParams())
	log.CtxInfow(ctx, "pick global virtual group", "time_cost", time.Since(startPickGVGTime).Seconds(), "gvg_meta", gvgMeta, "error", err)
	if err != nil {
		log.CtxErrorw(ctx, "failed to pick global virtual group", "time_cost", time.Since(startPickGVGTime).Seconds(), "error", err)
		return err
	}

	replicateTask := &gfsptask.GfSpReplicatePieceTask{}
	replicateTask.InitReplicatePieceTask(task.GetObjectInfo(), task.GetStorageParams(),
		m.baseApp.TaskPriority(replicateTask),
		m.baseApp.TaskTimeout(replicateTask, task.GetObjectInfo().GetPayloadSize()),
		m.baseApp.TaskMaxRetry(replicateTask), task.GetIsAgentUpload())
	replicateTask.GlobalVirtualGroupId = gvgMeta.ID
	replicateTask.SecondaryEndpoints = gvgMeta.SecondarySPEndpoints
	log.Debugw("replicate task info", "task", replicateTask, "gvg_meta", gvgMeta)
	err = m.replicateQueue.Push(replicateTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to push replicate piece task to queue", "error", err)
		return err
	}
	m.notifyTaskAdded()
	go func() error {
		err = m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID:  task.GetObjectInfo().Id.Uint64(),
			TaskState: types.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING,
		})
		if err != nil {
			log.CtxErrorw(ctx, "failed to update object task state", "error", err)
			return ErrGfSpDBWithDetail("failed to update object task state, error: " + err.Error())
		}
		log.CtxDebugw(ctx, "succeed to done upload object and waiting for scheduling to replicate piece")
		return nil
	}()
	return nil
}

func (m *ManageModular) HandleReplicatePieceTask(ctx context.Context, task task.ReplicatePieceTask) error {
	if task == nil || task.GetObjectInfo() == nil || task.GetStorageParams() == nil {
		log.CtxErrorw(ctx, "failed to handle replicate piece due to pointer dangling")
		return ErrDanglingTask
	}
	defer m.moveUpload(task)()
	if task.Error() != nil {
		log.CtxErrorw(ctx, "failed to replicate piece task", "task_info", task.Info(), "error", task.Error())
		_ = m.handleFailedReplicatePieceTask(ctx, task)
		metrics.ManagerCounter.WithLabelValues(ManagerFailureReplicate).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerFailureReplicate).Observe(
			time.Since(time.Unix(task.GetUpdateTime(), 0)).Seconds())
		return nil
	} else {
		metrics.ManagerCounter.WithLabelValues(ManagerSuccessReplicate).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerSuccessReplicate).Observe(
			time.Since(time.Unix(task.GetUpdateTime(), 0)).Seconds())
	}
	m.replicateQueue.PopByKey(task.Key())
	if m.TaskUploading(ctx, task) {
		log.CtxErrorw(ctx, "replicate piece object task repeated")
		return ErrRepeatedTask
	}
	if task.GetSealed() {
		task.AppendLog(fmt.Sprintf("manager-handle-succeed-replicate-task-retry:%d", task.GetRetry()))
		go func() {
			_ = m.baseApp.GfSpDB().InsertPutEvent(task)
			log.Debugw("replicate piece object task has combined seal object task", "task_info", task.Info())
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:  task.GetObjectInfo().Id.Uint64(),
				TaskState: types.TaskState_TASK_STATE_SEAL_OBJECT_DONE,
			}); err != nil {
				log.Errorw("failed to update object task state", "task_info", task.Info(), "error", err)
			}
			log.Errorw("succeed to update object task state", "task_info", task.Info())
			_ = m.baseApp.GfSpDB().DeleteUploadProgress(task.GetObjectInfo().Id.Uint64())

			if task.GetIsAgentUpload() {
				_ = m.baseApp.GfSpDB().DeleteReplicatePieceChecksumsByObjectID(task.GetObjectInfo().Id.Uint64())
			}

			m.gcStaleVersionAfterSeal(ctx, task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex)
		}()
		metrics.ManagerCounter.WithLabelValues(ManagerSuccessReplicateAndSeal).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerSuccessReplicateAndSeal).Observe(
			time.Since(time.Unix(task.GetUpdateTime(), 0)).Seconds())
		return nil
	} else {
		task.AppendLog("manager-handle-succeed-replicate-failed-seal")
		metrics.ManagerCounter.WithLabelValues(ManagerFailureReplicateAndSeal).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerFailureReplicateAndSeal).Observe(
			time.Since(time.Unix(task.GetUpdateTime(), 0)).Seconds())
	}

	log.CtxDebugw(ctx, "replicate piece object task fails to combine seal object task", "task_info", task.Info())
	sealObject := &gfsptask.GfSpSealObjectTask{}
	sealObject.InitSealObjectTask(task.GetGlobalVirtualGroupId(), task.GetObjectInfo(), task.GetStorageParams(),
		m.baseApp.TaskPriority(sealObject), task.GetSecondaryEndpoints(), task.GetSecondarySignatures(),
		m.baseApp.TaskTimeout(sealObject, 0), m.baseApp.TaskMaxRetry(sealObject), task.GetIsAgentUpload())
	sealObject.SetCreateTime(task.GetCreateTime())
	sealObject.SetLogs(task.GetLogs())
	sealObject.AppendLog("manager-create-seal-task")
	err := m.sealQueue.Push(sealObject)
	if err != nil {
		log.CtxErrorw(ctx, "failed to push seal object task to queue", "task_info", task.Info(), "error", err)
		return err
	}
	m.notifyTaskAdded()
	go func() {
		if err = m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID:             task.GetObjectInfo().Id.Uint64(),
			TaskState:            types.TaskState_TASK_STATE_SEAL_OBJECT_DOING,
			GlobalVirtualGroupID: task.GetGlobalVirtualGroupId(),
			SecondaryEndpoints:   task.GetSecondaryEndpoints(),
			SecondarySignatures:  task.GetSecondarySignatures(),
			ErrorDescription:     "",
		}); err != nil {
			log.Errorw("failed to update object task state", "task_info", task.Info(), "task_info", task.Info(), "error", err)
			return
		}
		log.Debugw("succeed to done replicate piece and waiting for scheduling to seal object", "task_info", task.Info())
	}()
	return nil
}

// takeFailedRun takes the task of a failed run out of the queue and returns it, or nil if the queue doesn't have it. Only
// the run that was handed out last decides with an error about the task: the task stays in the queue if it was handed out
// again since.
func (m *ManageModular) takeFailedRun(queue taskqueue.TQueueOnStrategyWithLimit, run task.Task) (queued task.Task, older bool) {
	m.dispatchMux.Lock() // no task is handed out in the meantime
	defer m.dispatchMux.Unlock()
	queue.ScanTask(func(t task.Task) {
		if t.Key() == run.Key() {
			older = run.GetRetry() < t.GetRetry()
		}
	})
	if older {
		return nil, true
	}
	return queue.PopByKey(run.Key()), false
}

func (m *ManageModular) handleFailedReplicatePieceTask(ctx context.Context, handleTask task.ReplicatePieceTask) error {
	shadowTask := handleTask
	oldTask, older := m.takeFailedRun(m.replicateQueue, handleTask)
	if older {
		log.CtxErrorw(ctx, "an older run of the replicate piece task failed", "report_info", handleTask.Info())
		return ErrCanceledTask
	}
	if m.TaskUploading(ctx, handleTask) {
		log.CtxErrorw(ctx, "replicate piece task repeated", "task_info", handleTask.Info())
		return ErrRepeatedTask
	}
	if oldTask == nil {
		log.CtxErrorw(ctx, "task has been canceled", "task_info", handleTask.Info())
		return ErrCanceledTask
	}
	handleTask = oldTask.(task.ReplicatePieceTask)
	if !handleTask.ExceedRetry() {
		handleTask.AppendLog(fmt.Sprintf("manager-handle-failed-replicate-task-repush:%d", shadowTask.GetRetry()))
		handleTask.AppendLog(shadowTask.GetLogs())
		handleTask.SetUpdateTime(time.Now().Unix())
		if shadowTask.GetNotAvailableSpIdx() != -1 {
			done, err := m.replicateWithoutSP(ctx, handleTask, int(shadowTask.GetNotAvailableSpIdx()))
			if done {
				return nil
			}
			log.CtxErrorw(ctx, "failed to pick another gvg, falling back to a plain retry", "task_info", handleTask.Info(), "error", err)
		}
		pushErr := m.replicateQueue.Push(handleTask)
		log.CtxDebugw(ctx, "push task again to retry", "task_info", handleTask.Info(), "error", pushErr)
		return pushErr
	} else {
		shadowTask.AppendLog(fmt.Sprintf("manager-handle-failed-replicate-task-error:%s-retry:%d", shadowTask.Error().Error(), shadowTask.GetRetry()))
		metrics.ManagerCounter.WithLabelValues(ManagerCancelReplicate).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerCancelReplicate).Observe(
			time.Since(time.Unix(handleTask.GetCreateTime(), 0)).Seconds())
		go func() {
			_ = m.baseApp.GfSpDB().InsertPutEvent(shadowTask)
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:         handleTask.GetObjectInfo().Id.Uint64(),
				TaskState:        types.TaskState_TASK_STATE_REPLICATE_OBJECT_ERROR,
				ErrorDescription: "exceed_replicate_retry",
			}); err != nil {
				log.Errorw("failed to update object task state", "task_info", handleTask.Info(), "error", err)
				return
			}
			log.Errorw("succeed to update object task state", "task_info", handleTask.Info())
		}()
		log.CtxWarnw(ctx, "delete expired replicate piece task", "task_info", handleTask.Info())
	}
	return nil
}

// replicateWithoutSP freezes the secondary SP that did not take the pieces of the task and replicates them to another gvg.
// The SP stays available if the object does not wait for these pieces.
// It returns true if the task needs no retry.
func (m *ManageModular) replicateWithoutSP(ctx context.Context, failed task.ReplicatePieceTask, spIdx int) (bool, error) {
	objectInfo, err := m.baseApp.Consensus().QueryObjectInfoByID(ctx, util.Uint64ToString(failed.GetObjectInfo().Id.Uint64()))
	if err != nil {
		return false, fmt.Errorf("query object info: %w", err)
	}
	if objectInfo.GetObjectStatus() == storagetypes.OBJECT_STATUS_SEALED && !objectInfo.GetIsUpdating() {
		log.CtxInfow(ctx, "object already sealed, abort replicate task", "object_info", objectInfo)
		return true, nil
	}
	waits, err := m.waitsForPieces(ctx, objectInfo, failed.GetObjectInfo().GetVersion())
	if err != nil {
		return false, fmt.Errorf("query shadow object info: %w", err)
	}
	if !waits {
		return false, fmt.Errorf("the object does not wait for the pieces of version %d", failed.GetObjectInfo().GetVersion())
	}
	gvgID := failed.GetGlobalVirtualGroupId()
	gvg, err := m.baseApp.Consensus().QueryGlobalVirtualGroup(context.Background(), gvgID)
	if err != nil {
		return false, fmt.Errorf("query gvg %d: %w", gvgID, err)
	}
	bucketInfo, err := m.baseApp.Consensus().QueryBucketInfo(ctx, objectInfo.GetBucketName())
	if err != nil {
		return false, fmt.Errorf("query bucket info: %w", err)
	}
	if bucketInfo.GetGlobalVirtualGroupFamilyId() != gvg.GetFamilyId() {
		return false, fmt.Errorf("the bucket has moved from family %d to %d", gvg.GetFamilyId(), bucketInfo.GetGlobalVirtualGroupFamilyId())
	}
	// gvg is freshly re-queried and may have drifted since the index was recorded (e.g. a secondary SP swap-out
	// changed the membership), so the index is not guaranteed to still be in range.
	if spIdx >= len(gvg.GetSecondarySpIds()) {
		return false, fmt.Errorf("gvg %d has %d secondary sps, none with index %d", gvgID, len(gvg.GetSecondarySpIds()), spIdx)
	}
	sspID := gvg.GetSecondarySpIds()[spIdx]
	sspJoinGVGs, err := m.baseApp.GfSpClient().ListGlobalVirtualGroupsBySecondarySP(ctx, sspID)
	if err != nil {
		return false, fmt.Errorf("list the gvgs of secondary sp %d: %w", sspID, err)
	}
	selfSPID, err := m.getSPID()
	if err != nil {
		return false, fmt.Errorf("get self sp id: %w", err)
	}
	shouldFreezeGVGs := make([]*virtualgrouptypes.GlobalVirtualGroup, 0)
	for _, g := range sspJoinGVGs {
		if g.GetPrimarySpId() == selfSPID {
			shouldFreezeGVGs = append(shouldFreezeGVGs, g)
		}
	}
	m.virtualGroupManager.FreezeSPAndGVGs(sspID, shouldFreezeGVGs)
	err = m.pickGVGAndReplicate(ctx, gvg.FamilyId, failed, failed.GetIsAgentUpload())
	log.CtxDebugw(ctx, "add failed sp to freeze pool, re-pick and push task again", "failed_sp_id", sspID,
		"task_info", failed.Info(), "excludedGVGs", shouldFreezeGVGs, "error", err)
	return err == nil, err
}

// waitsForPieces reports whether the object waits for the pieces of the version, for its first seal or for an update.
func (m *ManageModular) waitsForPieces(ctx context.Context, objectInfo *storagetypes.ObjectInfo, version int64) (bool, error) {
	if objectInfo.GetIsUpdating() {
		shadowObject, err := m.baseApp.Consensus().QueryShadowObjectInfo(ctx, objectInfo.GetBucketName(), objectInfo.GetObjectName())
		if err != nil {
			return false, err
		}
		return shadowObject.GetVersion() == version, nil
	}
	return objectInfo.GetObjectStatus() == storagetypes.OBJECT_STATUS_CREATED && objectInfo.GetVersion() == version, nil
}

func (m *ManageModular) HandleSealObjectTask(ctx context.Context, task task.SealObjectTask) error {
	if task == nil {
		log.CtxErrorw(ctx, "failed to handle seal object due to task pointer dangling")
		return ErrDanglingTask
	}
	defer m.moveUpload(task)()
	if task.Error() != nil {
		log.CtxErrorw(ctx, "handler error seal object task", "task_info", task.Info(), "error", task.Error())
		_ = m.handleFailedSealObjectTask(ctx, task)
		metrics.ManagerCounter.WithLabelValues(ManagerFailureSeal).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerFailureSeal).Observe(
			time.Since(time.Unix(task.GetUpdateTime(), 0)).Seconds())
		return nil
	} else {
		metrics.ManagerCounter.WithLabelValues(ManagerSuccessSeal).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerSuccessSeal).Observe(
			time.Since(time.Unix(task.GetUpdateTime(), 0)).Seconds())
	}
	go func() {
		m.sealQueue.PopByKey(task.Key())
		task.AppendLog(fmt.Sprintf("manager-handle-succeed-seal-task-retry:%d", task.GetRetry()))
		_ = m.baseApp.GfSpDB().InsertPutEvent(task)
		go m.gcStaleVersionAfterSeal(ctx, task.GetObjectInfo(), piecestore.PrimarySPRedundancyIndex)
		if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID:  task.GetObjectInfo().Id.Uint64(),
			TaskState: types.TaskState_TASK_STATE_SEAL_OBJECT_DONE,
		}); err != nil {
			log.Errorw("failed to update object task state", "task_info", task.Info(), "error", err)
			return
		}
		// delete this upload db record
		_ = m.baseApp.GfSpDB().DeleteUploadProgress(task.GetObjectInfo().Id.Uint64())
		log.Debugw("succeed to seal object on chain", "task_info", task.Info())
	}()
	return nil
}

// gcStaleVersionAfterSeal compares the shadow integrity meta that the SP stores for the redundancy index of an updated
// object with the version on the chain. The one of the version on the chain becomes the integrity meta of the object, and
// an earlier one is pushed as a gc stale version object task. A later one stays: the update is canceled, or the chain
// node is behind.
func (m *ManageModular) gcStaleVersionAfterSeal(ctx context.Context, objectInfo *storagetypes.ObjectInfo, redundancyIndex int32) {
	if !objectInfo.GetIsUpdating() {
		return
	}
	shadowIntegrityMeta, err := m.baseApp.GfSpDB().GetShadowObjectIntegrity(objectInfo.Id.Uint64(), redundancyIndex)
	if err != nil {
		log.CtxDebugw(ctx, "get object integrity meta", "object_id", objectInfo.Id, "error", err)
		return
	}
	// the request of the task might be done already
	ctx = context.WithoutCancel(ctx)
	chainObject, err := m.baseApp.Consensus().QueryObjectInfoByID(ctx, objectInfo.Id.String())
	if err != nil {
		log.CtxErrorw(ctx, "failed to query object info", "object_id", objectInfo.Id, "error", err)
		return
	}
	switch version := shadowIntegrityMeta.Version; {
	case version == chainObject.GetVersion():
		err = m.baseApp.GfSpDB().PromoteShadowObjectIntegrity(shadowIntegrityMeta.ObjectID, redundancyIndex, version)
	case version < chainObject.GetVersion():
		err = m.pushGCStaleVersionObjectTask(shadowIntegrityMeta)
	}
	if err != nil {
		log.CtxErrorw(ctx, "failed to handle shadow integrity meta after seal", "object_id", objectInfo.Id, "error", err)
	}
}

func (m *ManageModular) pushGCStaleVersionObjectTask(meta *spdb.ShadowIntegrityMeta) error {
	task := &gfsptask.GfSpGCStaleVersionObjectTask{}
	task.InitGCStaleVersionObjectTask(m.baseApp.TaskPriority(task),
		meta.ObjectID,
		meta.RedundancyIndex,
		meta.IntegrityChecksum,
		meta.PieceChecksumList,
		meta.Version,
		meta.ObjectSize,
		m.baseApp.TaskTimeout(task, 0))
	return m.gcStaleVersionObjectQueue.Push(task)
}

func (m *ManageModular) handleFailedSealObjectTask(ctx context.Context, handleTask task.SealObjectTask) error {
	shadowTask := handleTask
	oldTask := m.sealQueue.PopByKey(handleTask.Key())
	if m.TaskUploading(ctx, handleTask) {
		log.CtxErrorw(ctx, "seal object task repeated", "task_info", handleTask.Info())
		return ErrRepeatedTask
	}
	if oldTask == nil {
		log.CtxErrorw(ctx, "task has been canceled", "task_info", handleTask.Info())
		return ErrCanceledTask
	}
	handleTask = oldTask.(task.SealObjectTask)
	if !handleTask.ExceedRetry() {
		handleTask.AppendLog(fmt.Sprintf("manager-handle-failed-seal-task-error:%s-repush:%d", shadowTask.Error().Error(), shadowTask.GetRetry()))
		handleTask.AppendLog(shadowTask.GetLogs())
		handleTask.SetUpdateTime(time.Now().Unix())
		err := m.sealQueue.Push(handleTask)
		log.CtxDebugw(ctx, "push task again to retry", "task_info", handleTask.Info(), "error", err)
		return nil
	} else {
		shadowTask.AppendLog(fmt.Sprintf("manager-handle-failed-seal-task-error:%s-retry:%d", shadowTask.Error().Error(), handleTask.GetRetry()))
		_ = m.baseApp.GfSpDB().InsertPutEvent(shadowTask)
		metrics.ManagerCounter.WithLabelValues(ManagerCancelSeal).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerCancelSeal).Observe(
			time.Since(time.Unix(handleTask.GetCreateTime(), 0)).Seconds())
		go func() {
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:         handleTask.GetObjectInfo().Id.Uint64(),
				TaskState:        types.TaskState_TASK_STATE_SEAL_OBJECT_ERROR,
				ErrorDescription: "exceed_seal_retry",
			}); err != nil {
				log.Errorw("failed to update object task state", "task_info", handleTask.Info(), "error", err)
				return
			}
			log.Errorw("succeed to update object task state", "task_info", handleTask.Info())
		}()
		log.CtxWarnw(ctx, "delete expired seal object task", "task_info", handleTask.Info())
	}
	return nil
}

func (m *ManageModular) HandleReceivePieceTask(ctx context.Context, task task.ReceivePieceTask) error {
	if task.GetSealed() {
		go m.receiveQueue.PopByKey(task.Key())
		go m.gcStaleVersionAfterSeal(ctx, task.GetObjectInfo(), task.GetRedundancyIdx())
		metrics.ManagerCounter.WithLabelValues(ManagerSuccessConfirmReceive).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerSuccessConfirmReceive).Observe(
			time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
		log.CtxDebugw(ctx, "succeed to confirm receive piece seal on chain")
	} else if task.Error() != nil {
		_ = m.handleFailedReceivePieceTask(ctx, task)
		metrics.ManagerCounter.WithLabelValues(ManagerFailureConfirmReceive).Inc()
		metrics.ManagerTime.WithLabelValues(ManagerFailureConfirmReceive).Observe(
			time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
		return nil
	} else {
		go func() {
			task.SetRetry(0)
			task.SetMaxRetry(m.baseApp.TaskMaxRetry(task))
			task.SetTimeout(m.baseApp.TaskTimeout(task, 0))
			task.SetPriority(m.baseApp.TaskPriority(task))
			task.SetUpdateTime(time.Now().Unix())
			err := m.receiveQueue.Push(task)
			log.CtxErrorw(ctx, "push receive task to queue", "error", err)
			if err == nil {
				m.notifyTaskAdded()
			}
		}()
	}
	return nil
}

func (m *ManageModular) handleFailedReceivePieceTask(ctx context.Context, handleTask task.ReceivePieceTask) error {
	oldTask := m.receiveQueue.PopByKey(handleTask.Key())
	if oldTask == nil {
		log.CtxErrorw(ctx, "task has been canceled", "task_info", handleTask.Info())
		return ErrCanceledTask
	}
	handleTask = oldTask.(task.ReceivePieceTask)
	if !handleTask.ExceedRetry() {
		handleTask.SetUpdateTime(time.Now().Unix())
		err := m.receiveQueue.Push(handleTask)
		log.CtxDebugw(ctx, "push task again to retry", "task_info", handleTask.Info(), "error", err)
	} else {
		log.CtxErrorw(ctx, "delete expired confirm receive piece task", "task_info", handleTask.Info())
		// TODO: confirm it
	}
	return nil
}

func (m *ManageModular) HandleGCObjectTask(ctx context.Context, gcTask task.GCObjectTask) error {
	if gcTask == nil {
		log.CtxErrorw(ctx, "failed to handle gc object due to task pointer dangling")
		return ErrDanglingTask
	}
	m.gcObjectQueueMux.Lock()
	defer m.gcObjectQueueMux.Unlock()
	if !m.gcObjectQueue.Has(gcTask.Key()) {
		log.CtxErrorw(ctx, "task is not in the gc queue", "task_info", gcTask.Info())
		return ErrCanceledTask
	}
	if gcTask.GetCurrentBlockNumber() > gcTask.GetEndBlockNumber() {
		// a range that keeps its row would be handed out again after a start, with every range after it
		if err := m.baseApp.GfSpDB().DeleteGCObjectProgress(gcTask.Key().String()); err != nil {
			log.CtxErrorw(ctx, "failed to delete the progress of a finished gc object task, it stays in the queue",
				"task_info", gcTask.Info(), "error", err)
			return err
		}
		m.gcObjectQueue.PopByKey(gcTask.Key())
		log.CtxInfow(ctx, "succeed to finish the gc object task", "task_info", gcTask.Info())
		return nil
	}
	gcTask.SetUpdateTime(time.Now().Unix())
	oldTask := m.gcObjectQueue.PopByKey(gcTask.Key())
	if oldTask != nil {
		if oldTask.(task.GCObjectTask).GetCurrentBlockNumber() > gcTask.GetCurrentBlockNumber() ||
			(oldTask.(task.GCObjectTask).GetCurrentBlockNumber() == gcTask.GetCurrentBlockNumber() &&
				oldTask.(task.GCObjectTask).GetLastDeletedObjectId() > gcTask.GetLastDeletedObjectId()) {
			err := m.gcObjectQueue.Push(oldTask) // another run of the task is ahead
			log.CtxErrorw(ctx, "the reported gc object task is expired", "report_info", gcTask.Info(),
				"current_info", oldTask.Info(), "push_error", err)
			return ErrCanceledTask
		}
	} else {
		log.CtxErrorw(ctx, "the reported gc object task is canceled", "report_info", gcTask.Info())
		return ErrCanceledTask
	}
	err := m.gcObjectQueue.Push(gcTask)
	log.CtxInfow(ctx, "push gc object task to queue again", "from", oldTask, "to", gcTask, "error", err)
	currentGCBlockID, deletedObjectID := gcTask.GetGCObjectProgress()
	err = m.baseApp.GfSpDB().UpdateGCObjectProgress(&spdb.GCObjectMeta{
		TaskKey:             gcTask.Key().String(),
		CurrentBlockHeight:  currentGCBlockID,
		LastDeletedObjectID: deletedObjectID,
	})
	log.CtxInfow(ctx, "update the gc object task progress", "from", oldTask, "to", gcTask, "error", err)
	return nil
}

func (m *ManageModular) HandleGCZombiePieceTask(ctx context.Context, gcZombiePieceTask task.GCZombiePieceTask) error {
	if gcZombiePieceTask == nil {
		log.CtxErrorw(ctx, "failed to handle gc zombie due to task pointer dangling")
		return ErrDanglingTask
	}
	if !m.gcZombieQueue.Has(gcZombiePieceTask.Key()) {
		log.CtxErrorw(ctx, "failed to handle due to task is not in the gc zombie queue", "task_info", gcZombiePieceTask.Info())
		return ErrCanceledTask
	}
	if gcZombiePieceTask.Error() == nil {
		log.CtxInfow(ctx, "succeed to finish the gc zombie task", "task_info", gcZombiePieceTask.Info())
		m.gcZombieQueue.PopByKey(gcZombiePieceTask.Key())
		return nil
	}
	gcZombiePieceTask.SetUpdateTime(time.Now().Unix())
	oldTask := m.gcZombieQueue.PopByKey(gcZombiePieceTask.Key())
	if oldTask != nil {
		if oldTask.ExceedRetry() {
			log.CtxErrorw(ctx, "the reported gc zombie task is expired", "task_info", gcZombiePieceTask.Info(),
				"current_info", oldTask.Info())
			return ErrCanceledTask
		}
	} else {
		log.CtxErrorw(ctx, "the reported gc zombie task is canceled", "task_info", gcZombiePieceTask.Info())
		return ErrCanceledTask
	}
	err := m.gcZombieQueue.Push(gcZombiePieceTask)
	log.CtxInfow(ctx, "succeed to push gc object task to queue again", "from", oldTask, "to", gcZombiePieceTask, "error", err)
	// Note: The persistence of GC zombie progress in the database is not implemented at the moment.
	// However, this lack of persistence does not impact correctness since GC zombie periodically scans all objects.
	return nil
}

func (m *ManageModular) HandleGCStaleVersionObjectTask(ctx context.Context, gcStaleVersionObjectTask task.GCStaleVersionObjectTask) error {
	if gcStaleVersionObjectTask == nil {
		log.CtxErrorw(ctx, "failed to handle gc stale version due to task pointer dangling")
		return ErrDanglingTask
	}
	if !m.gcStaleVersionObjectQueue.Has(gcStaleVersionObjectTask.Key()) {
		log.CtxErrorw(ctx, "failed to handle due to task is not in the gc stale version objet queue", "task_info", gcStaleVersionObjectTask.Info())
		return ErrCanceledTask
	}
	if gcStaleVersionObjectTask.Error() == nil {
		log.CtxInfow(ctx, "succeed to finish the gc stale version objet task", "task_info", gcStaleVersionObjectTask.Info())
		m.gcStaleVersionObjectQueue.PopByKey(gcStaleVersionObjectTask.Key())
		return nil
	}
	gcStaleVersionObjectTask.SetUpdateTime(time.Now().Unix())
	oldTask := m.gcStaleVersionObjectQueue.PopByKey(gcStaleVersionObjectTask.Key())
	if oldTask != nil {
		if oldTask.ExceedRetry() {
			log.CtxErrorw(ctx, "the reported gc stale version objet task is expired", "task_info", gcStaleVersionObjectTask.Info(),
				"current_info", oldTask.Info())
			return ErrCanceledTask
		}
	} else {
		log.CtxErrorw(ctx, "the reported gc stale version objet task is canceled", "task_info", gcStaleVersionObjectTask.Info())
		return ErrCanceledTask
	}
	err := m.gcStaleVersionObjectQueue.Push(gcStaleVersionObjectTask)
	log.CtxInfow(ctx, "succeed to push gc object task to queue again", "from", oldTask, "to", gcStaleVersionObjectTask, "error", err)
	return nil
}

func (m *ManageModular) HandleGCMetaTask(ctx context.Context, gcMetaTask task.GCMetaTask) error {
	if gcMetaTask == nil {
		log.CtxError(ctx, "failed to handle gc meta task due to gc meta task pointer dangling")
		return ErrDanglingTask
	}
	if !m.gcMetaQueue.Has(gcMetaTask.Key()) {
		log.CtxErrorw(ctx, "failed to handle gc meta task due to task is not in the gc meta queue", "task_info", gcMetaTask.Info())
		return ErrCanceledTask
	}
	if gcMetaTask.Error() == nil {
		log.CtxInfow(ctx, "succeed to finish the gc meta task", "task_info", gcMetaTask.Info())
		m.gcMetaQueue.PopByKey(gcMetaTask.Key())
		return nil
	}
	gcMetaTask.SetUpdateTime(time.Now().Unix())
	gcMetaTask.SetError(nil)
	oldTask := m.gcMetaQueue.PopByKey(gcMetaTask.Key())
	if oldTask != nil {
		if oldTask.ExceedRetry() {
			log.CtxErrorw(ctx, "the reported gc meta task is expired", "report_info", gcMetaTask.Info(),
				"current_info", oldTask.Info())
			return ErrCanceledTask
		}
	} else {
		log.CtxErrorw(ctx, "the reported gc meta task is canceled", "report_info", gcMetaTask.Info())
		return ErrCanceledTask
	}
	err := m.gcMetaQueue.Push(gcMetaTask)
	log.CtxInfow(ctx, "succeed to push gc meta task to queue again", "from", oldTask, "to", gcMetaTask, "error", err)
	return nil
}

func (m *ManageModular) pushGCBucketMigrationTask(ctx context.Context, bucketID uint64) error {
	var (
		bucketSize uint64
		err        error
	)
	// get bucket quota and check, lock quota
	if bucketSize, err = m.getBucketTotalSize(ctx, bucketID); err != nil {
		log.Errorw("failed to get bucket total size", "bucket_id", bucketID)
		return err
	}

	// success generate gc task, gc for bucket migration src sp
	gcBucketMigrationTask := &gfsptask.GfSpGCBucketMigrationTask{}
	gcBucketMigrationTask.InitGCBucketMigrationTask(m.baseApp.TaskPriority(gcBucketMigrationTask), bucketID,
		m.baseApp.TaskTimeout(gcBucketMigrationTask, bucketSize), m.baseApp.TaskMaxRetry(gcBucketMigrationTask))
	if err = m.HandleCreateGCBucketMigrationTask(ctx, gcBucketMigrationTask); err != nil {
		log.CtxErrorw(ctx, "failed to begin gc bucket migration task", "info", gcBucketMigrationTask.Info(), "error", err)
		return err
	}
	log.CtxInfow(ctx, "succeed to generate bucket migration gc task and push to queue", "bucket_id", bucketID, "timeout", gcBucketMigrationTask.GetTimeout())
	return nil
}

func (m *ManageModular) HandleCreateGCBucketMigrationTask(ctx context.Context, task task.GCBucketMigrationTask) error {
	if task == nil {
		log.CtxErrorw(ctx, "failed to handle begin gc bucket migration due to task pointer dangling")
		return ErrDanglingTask
	}
	if m.gcBucketMigrationQueue.Has(task.Key()) {
		log.CtxErrorw(ctx, "uploading object repeated", "task_info", task.Info())
		return ErrRepeatedTask
	}
	if err := m.gcBucketMigrationQueue.Push(task); err != nil {
		log.CtxErrorw(ctx, "failed to push upload object task to queue", "task_info", task.Info(), "error", err)
		return err
	}
	return nil
}

// dropGCBucketMigrationTask takes the gc task of a bucket out of the queue. It leaves the task and returns false while an
// executor is at work on it.
func (m *ManageModular) dropGCBucketMigrationTask(bucketID uint64) bool {
	m.dispatchMux.Lock() // no task is handed out in the meantime
	defer m.dispatchMux.Unlock()
	key, atWork := gfsptask.GfSpGCBucketMigrationTaskKey(bucketID), false
	m.gcBucketMigrationQueue.ScanTask(func(qTask task.Task) {
		if qTask.Key() == key {
			atWork = qTask.GetAddress() != "" && !qTask.ExceedTimeout()
		}
	})
	if !atWork {
		m.gcBucketMigrationQueue.PopByKey(key)
	}
	return !atWork
}

func (m *ManageModular) HandleGCBucketMigrationTask(ctx context.Context, gcBucketMigrationTask task.GCBucketMigrationTask) error {
	var err error
	if gcBucketMigrationTask == nil {
		log.CtxError(ctx, "failed to handle gc bucket migration due to gc bucket migration task pointer dangling")
		return ErrDanglingTask
	}
	if !m.gcBucketMigrationQueue.Has(gcBucketMigrationTask.Key()) {
		log.CtxErrorw(ctx, "failed to handle gc bucket migration task due to task is not in the gc bucket migration queue", "task_info", gcBucketMigrationTask.Info())
		return ErrCanceledTask
	}
	if err = m.bucketMigrateScheduler.UpdateBucketMigrationGCProgress(ctx, gcBucketMigrationTask); err != nil {
		return err
	}
	if gcBucketMigrationTask.Error() == nil {
		// success
		if gcBucketMigrationTask.GetFinished() {
			log.CtxInfow(ctx, "succeed to finish the gc bucket migration task", "task_info", gcBucketMigrationTask.Info())
			m.gcBucketMigrationQueue.PopByKey(gcBucketMigrationTask.Key())
			m.bucketMigrateScheduler.endGC(gcBucketMigrationTask.GetBucketID())
			return nil
		}
		// a run that still reports isn't handed out again
		m.gcBucketMigrationQueue.MarkByKey(gcBucketMigrationTask.Key(), func(t task.Task) { t.SetUpdateTime(time.Now().Unix()) })
		return nil
	}
	queued, older := m.takeFailedRun(m.gcBucketMigrationQueue, gcBucketMigrationTask)
	if older {
		log.CtxErrorw(ctx, "an older run of the gc bucket migration task failed", "report_info", gcBucketMigrationTask.Info())
		return ErrCanceledTask
	}
	if queued == nil {
		log.CtxErrorw(ctx, "the reported gc bucket migration task is canceled", "report_info", gcBucketMigrationTask.Info())
		return ErrCanceledTask
	}
	if gfsperrors.MakeGfSpError(gcBucketMigrationTask.Error()).GetInnerCode() == ErrBucketMigrating.GetInnerCode() {
		log.CtxInfow(ctx, "the gc of a bucket waits for the end of its migration", "task_info", gcBucketMigrationTask.Info())
		return nil
	}
	// the scheduler pushes the task of the bucket again after a wait; until then the queue is free for other buckets
	m.bucketMigrateScheduler.postponeGC(gcBucketMigrationTask.GetBucketID(), time.Duration(gcBucketMigrationTask.GetTimeout())*time.Second)
	log.CtxErrorw(ctx, "a run of the gc bucket migration task failed", "task_info", gcBucketMigrationTask.Info(), "error", gcBucketMigrationTask.Error())
	return nil
}

func (m *ManageModular) HandleDownloadObjectTask(ctx context.Context, task task.DownloadObjectTask) error {
	if err := m.downloadQueue.Push(task); err != nil {
		return err
	}
	log.CtxDebugw(ctx, "add download object task to queue")
	return nil
}

func (m *ManageModular) HandleChallengePieceTask(ctx context.Context, task task.ChallengePieceTask) error {
	if err := m.challengeQueue.Push(task); err != nil {
		return err
	}
	log.CtxDebugw(ctx, "add challenge piece task to queue")
	return nil
}

func (m *ManageModular) HandleRecoverPieceTask(ctx context.Context, task task.RecoveryPieceTask) error {
	if task == nil || task.GetObjectInfo() == nil || task.GetStorageParams() == nil {
		log.CtxErrorw(ctx, "failed to handle recovery piece due to pointer dangling")
		return ErrDanglingTask
	}

	if task.GetRecovered() {
		m.recoveryQueue.PopByKey(task.Key())
		m.recoverMtx.Lock()
		delete(m.recoveryTaskMap, task.Key().String())
		m.recoverMtx.Unlock()
		log.CtxInfow(ctx, "finished recovery", "task_info", task.Info())

		if task.BySuccessorSP() {
			objectID := task.GetObjectInfo().Id.Uint64()
			m.recoverObjectStats.addSegmentRecord(objectID, task.GetObjectInfo().Version, true, task.GetSegmentIdx())
		}
		return nil
	}

	if task.Error() != nil {
		log.CtxErrorw(ctx, "handler error recovery piece task", "task_info", task.Info(), "error", task.Error())
		return m.handleFailedRecoverPieceTask(ctx, task)
	}

	if m.TaskRecovering(ctx, task) {
		log.CtxErrorw(ctx, "recovering object repeated", "task_info", task.Info())
		return ErrRepeatedTask
	}

	task.SetUpdateTime(time.Now().Unix())
	if err := m.recoveryQueue.Push(task); err != nil {
		log.CtxErrorw(ctx, "failed to push recovery object task to queue", "task_info", task.Info(), "error", err)
		return err
	}
	m.recoverMtx.Lock()
	m.recoveryTaskMap[task.Key().String()] = task.Key().String()
	m.recoverMtx.Unlock()
	return nil
}

func (m *ManageModular) handleFailedRecoverPieceTask(ctx context.Context, handleTask task.RecoveryPieceTask) error {
	oldTask := m.recoveryQueueRetry(handleTask.Key())
	if oldTask == nil {
		log.CtxErrorw(ctx, "task has been canceled", "task_info", handleTask.Info())
		return ErrCanceledTask
	}
	handleTask = oldTask.(task.RecoveryPieceTask)
	if !handleTask.ExceedRetry() {
		log.CtxDebugw(ctx, "the task waits for its next run", "task_info", handleTask.Info())
	} else {
		m.endFailedRecovery(handleTask)

		if handleTask.BySuccessorSP() {
			objectID := handleTask.GetObjectInfo().Id.Uint64()
			m.recoverObjectStats.addSegmentRecord(objectID, handleTask.GetObjectInfo().Version, false, handleTask.GetSegmentIdx())
			if m.recoverObjectStats.isRecoverFailed(objectID, handleTask.GetObjectInfo().Version) {
				object := &spdb.RecoverFailedObject{
					ObjectID:        handleTask.GetObjectInfo().Id.Uint64(),
					VirtualGroupID:  handleTask.GetGVGID(),
					RedundancyIndex: handleTask.GetEcIdx(),
				}
				err := m.recordFailedObject(object)
				if err != nil {
					log.CtxErrorw(ctx, "failed to insert recover failed object entry", "task_info", handleTask.Info(), "error", err)
					return ErrGfSpDBWithDetail("failed to insert recover failed object entry, task_info: " + handleTask.Info() + ", error: " + err.Error())
				}
			}
			return nil
		}
	}
	return nil
}

func (m *ManageModular) HandleMigrateGVGTask(ctx context.Context, task task.MigrateGVGTask) error {
	if task == nil {
		log.CtxErrorw(ctx, "failed to handle migrate gvg due to pointer dangling")
		return ErrDanglingTask
	}
	var err error

	if task.GetBucketID() == 0 {
		if err = m.migrateGVGQueuePopByLimitAndPushAgain(task, true); err != nil {
			log.CtxErrorw(ctx, "failed to push task to migrate gvg queue", "task", task, "error", err)
			return err
		}
		err = m.spExitScheduler.UpdateMigrateProgress(task)
	} else {
		err = m.bucketMigrateScheduler.UpdateMigrateProgress(task)
	}

	log.CtxInfow(ctx, "succeed to handle migrate gvg task", "task_key", task.Key().String(), "error", err)
	return err
}

func (m *ManageModular) QueryTasks(ctx context.Context, subKey task.TKey) ([]task.Task, error) {
	uploadTasks, _ := taskqueue.ScanTQueueBySubKey(m.uploadQueue, subKey)
	replicateTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.replicateQueue, subKey)
	sealTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.sealQueue, subKey)
	receiveTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.receiveQueue, subKey)
	gcObjectTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.gcObjectQueue, subKey)
	gcZombieTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.gcZombieQueue, subKey)
	gcMetaTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.gcMetaQueue, subKey)
	downloadTasks, _ := taskqueue.ScanTQueueBySubKey(m.downloadQueue, subKey)
	challengeTasks, _ := taskqueue.ScanTQueueBySubKey(m.challengeQueue, subKey)
	recoveryTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.recoveryQueue, subKey)
	migrateGVGTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.migrateGVGQueue, subKey)
	gcBucketMigrationTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.gcBucketMigrationQueue, subKey)
	gcStaleVersionObjectTasks, _ := taskqueue.ScanTQueueWithLimitBySubKey(m.gcStaleVersionObjectQueue, subKey)

	var tasks []task.Task
	tasks = append(tasks, uploadTasks...)
	tasks = append(tasks, replicateTasks...)
	tasks = append(tasks, receiveTasks...)
	tasks = append(tasks, sealTasks...)
	tasks = append(tasks, gcObjectTasks...)
	tasks = append(tasks, gcZombieTasks...)
	tasks = append(tasks, gcMetaTasks...)
	tasks = append(tasks, downloadTasks...)
	tasks = append(tasks, challengeTasks...)
	tasks = append(tasks, recoveryTasks...)
	tasks = append(tasks, migrateGVGTasks...)
	tasks = append(tasks, gcBucketMigrationTasks...)
	tasks = append(tasks, gcStaleVersionObjectTasks...)
	return tasks, nil
}

func (m *ManageModular) QueryBucketMigrate(ctx context.Context) (res *gfspserver.GfSpQueryBucketMigrateResponse, err error) {
	if m.bucketMigrateScheduler != nil {
		res, err = m.bucketMigrateScheduler.listExecutePlan()
	} else {
		res, err = nil, errors.New("bucketMigrateScheduler not exit")
	}

	return res, err
}

func (m *ManageModular) QuerySpExit(ctx context.Context) (res *gfspserver.GfSpQuerySpExitResponse, err error) {
	if m.spExitScheduler != nil {
		res, err = m.spExitScheduler.ListSPExitPlan()
	} else {
		res, err = nil, errors.New("spExitScheduler not exit")
	}

	return res, err
}

// PickVirtualGroupFamily is used to pick a suitable vgf for creating bucket.
func (m *ManageModular) PickVirtualGroupFamily(ctx context.Context, task task.ApprovalCreateBucketTask) (uint32, error) {
	var (
		err error
		vgf *vgmgr.VirtualGroupFamilyMeta
	)
	if vgf, err = m.virtualGroupManager.PickVirtualGroupFamily(vgmgr.NewPickVGFByGVGFilter(m.spBlackList)); err != nil {
		log.CtxErrorw(ctx, "failed to pick virtual group family", "task_info", task.Info(), "error", err)
		// create a new gvg, and retry pick.
		if err = m.createGlobalVirtualGroup(0, nil); err != nil {
			log.CtxErrorw(ctx, "failed to create global virtual group", "task_info", task.Info(), "error", err)
			return 0, err
		}
		m.virtualGroupManager.ForceRefreshMeta()
		if vgf, err = m.virtualGroupManager.PickVirtualGroupFamily(vgmgr.NewPickVGFByGVGFilter(m.spBlackList)); err != nil {
			log.CtxErrorw(ctx, "failed to pick vgf", "task_info", task.Info(), "error", err)
			return 0, err
		}
		return vgf.ID, nil
	}
	return vgf.ID, nil
}

var _ vgmgr.GenerateGVGSecondarySPsPolicy = &GenerateGVGSecondarySPsPolicyByPrefer{}

type GenerateGVGSecondarySPsPolicyByPrefer struct {
	expectedSecondarySPNumber int
	preferSPIDMap             map[uint32]bool
	preferSPIDList            []uint32
	backupSPIDList            []uint32
}

func NewGenerateGVGSecondarySPsPolicyByPrefer(p *storagetypes.Params, preferSPIDList []uint32) *GenerateGVGSecondarySPsPolicyByPrefer {
	policy := &GenerateGVGSecondarySPsPolicyByPrefer{
		expectedSecondarySPNumber: int(p.GetRedundantDataChunkNum() + p.GetRedundantParityChunkNum()),
		preferSPIDMap:             make(map[uint32]bool),
		preferSPIDList:            make([]uint32, 0),
		backupSPIDList:            make([]uint32, 0),
	}
	for _, spID := range preferSPIDList {
		policy.preferSPIDMap[spID] = true
	}
	return policy
}

func (p *GenerateGVGSecondarySPsPolicyByPrefer) AddCandidateSP(spID uint32) {
	if _, found := p.preferSPIDMap[spID]; found {
		p.preferSPIDList = append(p.preferSPIDList, spID)
	} else {
		p.backupSPIDList = append(p.backupSPIDList, spID)
	}
}

func (p *GenerateGVGSecondarySPsPolicyByPrefer) GenerateGVGSecondarySPs() ([]uint32, error) {
	if p.expectedSecondarySPNumber > len(p.preferSPIDList)+len(p.backupSPIDList) {
		return nil, fmt.Errorf("no enough sp")
	}
	resultSPList := make([]uint32, 0)
	resultSPList = append(resultSPList, p.preferSPIDList...)
	resultSPList = append(resultSPList, p.backupSPIDList...)
	return resultSPList[0:p.expectedSecondarySPNumber], nil
}

func (m *ManageModular) createGlobalVirtualGroup(vgfID uint32, params *storagetypes.Params) error {
	var err error
	if params == nil {
		if params, err = m.baseApp.Consensus().QueryStorageParamsByTimestamp(context.Background(), time.Now().Unix()); err != nil {
			return err
		}
	}
	gvgMeta, err := m.virtualGroupManager.GenerateGlobalVirtualGroupMeta(NewGenerateGVGSecondarySPsPolicyByPrefer(params, m.gvgPreferSPList), vgmgr.NewExcludeIDFilter(gfspvgmgr.NewIDSetFromList(m.spBlackList)))
	if err != nil {
		return err
	}
	log.Infow("begin to create a gvg", "gvg_meta", gvgMeta)
	virtualGroupParams, err := m.baseApp.Consensus().QueryVirtualGroupParams(context.Background())
	if err != nil {
		return err
	}
	return m.baseApp.GfSpClient().CreateGlobalVirtualGroup(context.Background(), &gfspserver.GfSpCreateGlobalVirtualGroup{
		VirtualGroupFamilyId: vgfID,
		PrimarySpAddress:     m.baseApp.OperatorAddress(), // it is useless
		SecondarySpIds:       gvgMeta.SecondarySPIDs,
		Deposit: &sdk.Coin{
			Denom:  virtualGroupParams.GetDepositDenom(),
			Amount: virtualGroupParams.GvgStakingPerBytes.Mul(math.NewIntFromUint64(gvgMeta.StakingStorageSize)),
		},
	})
}

// pickGlobalVirtualGroup is used to pick a suitable gvg for replicating object.
func (m *ManageModular) pickGlobalVirtualGroup(ctx context.Context, vgfID uint32, param *storagetypes.Params) (*vgmgr.GlobalVirtualGroupMeta, error) {
	var (
		err error
		gvg *vgmgr.GlobalVirtualGroupMeta
	)

	if gvg, err = m.virtualGroupManager.PickGlobalVirtualGroup(vgfID, vgmgr.NewExcludeIDFilter(m.gvgBlackList)); err != nil {
		// create a new gvg, and retry pick.
		if err = m.createGlobalVirtualGroup(vgfID, param); err != nil {
			log.CtxErrorw(ctx, "failed to create global virtual group", "vgf_id", vgfID, "error", err)
			return gvg, err
		}
		m.virtualGroupManager.ForceRefreshMeta()
		if gvg, err = m.virtualGroupManager.PickGlobalVirtualGroup(vgfID, vgmgr.NewExcludeIDFilter(m.gvgBlackList)); err != nil {
			log.CtxErrorw(ctx, "failed to pick gvg", "vgf_id", vgfID, "error", err)
			return gvg, err
		}
		return gvg, nil
	}
	log.CtxDebugw(ctx, "succeed to pick gvg", "gvg", gvg)
	return gvg, nil
}
