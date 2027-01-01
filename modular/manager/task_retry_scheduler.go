package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/0xPolygon/polygon-edge/bls"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	"github.com/mocachain/moca-storage-provider/util"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"gorm.io/gorm"
)

const (
	// if the failed task in threshold to retry this task, or reject this task.
	defaultRejectUnsealThresholdSecond = 1 * 24 * 60 * 60 // last 1 days

	// prefetchLimit is used to prefetch load task from db.
	prefetchLimit = 100

	// backoffIntervalSecond is used to backoff when something is wrong.
	backoffIntervalSecond = 3 * time.Second

	// retryIntervalSecond is used to control rate limit which avoid too big pressure
	// on other modules, such as db, chain, or other keypoint workflows.
	retryIntervalSecond = 1 * time.Second

	// maxLengthOfNextExecutionBackOffMap is used to define the max length of NextExecutionBackOffMap.
	// When the length is exceeded, the map should be cleared in case the memory is leaked.
	maxLengthOfNextExecutionBackOffMap = 100000
)

// errStaleUpload is the result of a retry of an upload whose update has ended. Its record stays until the object is
// uploaded again or is past the seal window.
var errStaleUpload = errors.New("the upload is not of the latest update of the object")

// errNotRejected is the result of a reject that the chain has confirmed while the object is still there.
var errNotRejected = errors.New("the object is not rejected")

// maxRetryBackoffDuration is the longest a failed task waits before its next retry.
const maxRetryBackoffDuration = time.Hour

func retryBackoffDuration(triedTimes int64) time.Duration {
	if triedTimes < 0 {
		triedTimes = 0
	}
	if triedTimes >= 62 {
		return maxRetryBackoffDuration
	}
	multiplier := uint64(2) << uint(triedTimes)
	interval := uint64(retryIntervalSecond)
	if multiplier > uint64(maxRetryBackoffDuration)/interval {
		return maxRetryBackoffDuration
	}
	return time.Duration(multiplier * interval)
}

type RetryTaskType string

const (
	retryReplicate    RetryTaskType = "replicate"
	retrySeal         RetryTaskType = "seal"
	retryRejectUnseal RetryTaskType = "reject unseal"
)

// TaskRetryInfo is the backoff of an upload whose last retry failed.
type TaskRetryInfo struct {
	TriedTimes        int64
	NextExecutionTime time.Time
}

// TaskRetryScheduler is used to schedule background task retry.
type TaskRetryScheduler struct {
	manager                     *ManageModular
	rejectUnsealThresholdSecond int64
}

// NewTaskRetryScheduler returns a task retry scheduler instance.
func NewTaskRetryScheduler(m *ManageModular) *TaskRetryScheduler {
	rejectUnsealThresholdSecond := int64(m.rejectUnsealThresholdSecond)
	if rejectUnsealThresholdSecond == 0 {
		rejectUnsealThresholdSecond = defaultRejectUnsealThresholdSecond
	}
	return &TaskRetryScheduler{
		manager:                     m,
		rejectUnsealThresholdSecond: rejectUnsealThresholdSecond,
	}
}

// Start is used to start the task retry scheduler.
func (s *TaskRetryScheduler) Start() {
	go s.startTaskRetry(retryReplicate, s.retryReplicateTask)
	go s.startTaskRetry(retrySeal, s.holdingObject(s.retrySealTask))
	go s.startTaskRetry(retryRejectUnseal, s.holdingObject(s.retryRejectUnsealTask))
	log.Info("task retry scheduler startup")
}

// startTaskRetry runs a retry pass over the uploads of taskType, pauses, and starts over.
func (s *TaskRetryScheduler) startTaskRetry(taskType RetryTaskType, retry func(*spdb.UploadObjectMeta) error) {
	backoffs := make(map[uint64]TaskRetryInfo)
	for loopNumber := uint64(0); ; loopNumber++ {
		time.Sleep(retryIntervalSecond * 100)
		if len(backoffs) > maxLengthOfNextExecutionBackOffMap {
			clear(backoffs)
		}
		iter := NewTaskIterator(s.manager.baseApp.GfSpDB(), taskType, s.rejectUnsealThresholdSecond)
		log.Infow("start a new loop to retry tasks", "task_type", taskType, "iterator", iter, "loop_number", loopNumber)
		retryPass(iter, backoffs, retry)
	}
}

// retryPass walks iter once and calls retry on each upload whose backoff is over. backoffs holds
// the uploads whose last retry failed, by object id.
func retryPass(iter *TaskIterator, backoffs map[uint64]TaskRetryInfo, retry func(*spdb.UploadObjectMeta) error) {
	for ; iter.Valid(); iter.Next() {
		task := iter.Value()
		info := backoffs[task.ObjectID]
		if info.NextExecutionTime.After(time.Now()) {
			log.Infow("skip retry task in backoff", "task_type", iter.taskType, "task", task, "TaskRetryInfo", info)
			continue
		}
		time.Sleep(retryIntervalSecond)
		err := retry(task)
		info.TriedTimes++
		if err != nil {
			info.NextExecutionTime = time.Now().Add(retryBackoffDuration(info.TriedTimes))
			backoffs[task.ObjectID] = info
		} else {
			delete(backoffs, task.ObjectID)
		}
		log.Infow("retry task", "task_type", iter.taskType, "task", task, "TaskRetryInfo", info, "error", err)
	}
}

func isNotFound(err error) bool {
	return strings.Contains(err.Error(), "No such object")
}

// isUploadOf reports whether the upload is of the content that the object waits for: its first one, or that of its latest
// update. The time of the update is zero for the first one, and in the records of an SP before 1.6: there the upload is of
// the latest update if it began after it.
func isUploadOf(meta *spdb.UploadObjectMeta, objectInfo *storagetypes.ObjectInfo) bool {
	if meta.ObjectUpdatedAt == 0 && objectInfo.GetIsUpdating() {
		return meta.CreateTimeStampSecond >= objectInfo.GetUpdatedAt()
	}
	return meta.ObjectUpdatedAt == objectInfo.GetUpdatedAt()
}

// isDelegated reports whether the chain gets the checksums of the uploaded content with the seal.
func isDelegated(meta *spdb.UploadObjectMeta, objectInfo *storagetypes.ObjectInfo) bool {
	return meta.IsAgentUpload && len(objectInfo.GetChecksums()) == 0
}

// holdingObject returns a func that calls retry while the object has no other task and no upload can begin. retry gets
// the upload as it is recorded then. It is not called if another upload has replaced the listed one in the meantime, or
// if that one has ended.
func (s *TaskRetryScheduler) holdingObject(retry func(*spdb.UploadObjectMeta) error) func(*spdb.UploadObjectMeta) error {
	return func(listed *spdb.UploadObjectMeta) error {
		ctx := context.Background()
		objectInfo, err := s.manager.baseApp.Consensus().QueryObjectInfoByID(ctx, util.Uint64ToString(listed.ObjectID))
		if err != nil {
			if isNotFound(err) {
				return retry(listed) // nobody uploads an object that is not on chain
			}
			log.Errorw("failed to query object info", "object_id", listed.ObjectID, "error", err)
			time.Sleep(backoffIntervalSecond)
			return err
		}
		release, err := s.manager.holdObject(ctx, &gfsptask.GfSpSealObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: objectInfo})
		if err != nil {
			log.Infow("the object has another task", "object_id", listed.ObjectID, "error", err)
			return err
		}
		defer release()
		current, err := s.manager.baseApp.GfSpDB().GetUploadProgress(listed.ObjectID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Errorw("failed to query the upload progress", "object_id", listed.ObjectID, "error", err)
			return err
		}
		if err != nil || current.CreateTimeStampSecond != listed.CreateTimeStampSecond || current.ObjectUpdatedAt != listed.ObjectUpdatedAt {
			log.Infow("the listed upload has ended", "object_id", listed.ObjectID)
			return nil
		}
		return retry(current)
	}
}

// retryReplicateTask is used to push the failed replicate task to task dispatcher,
// and the task will be executed by executor.
func (s *TaskRetryScheduler) retryReplicateTask(meta *spdb.UploadObjectMeta) error {
	var (
		err           error
		objectInfo    *storagetypes.ObjectInfo
		storageParams *storagetypes.Params
		replicateTask *gfsptask.GfSpReplicatePieceTask
	)

	objectInfo, err = s.manager.baseApp.Consensus().QueryObjectInfoByID(context.Background(), util.Uint64ToString(meta.ObjectID))
	if err != nil {
		log.Errorw("failed to query object info", "object_id", meta.ObjectID, "error", err)
		if !isNotFound(err) { // the object maybe deleted.
			time.Sleep(backoffIntervalSecond)
		}
		return err
	}
	if objectInfo.GetIsUpdating() {
		err = s.assignShadowObjectInfo(objectInfo)
		if err != nil {
			return err
		}
	} else if objectInfo.GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED {
		log.Infow("object is not in create status", "object_info", objectInfo)
		return fmt.Errorf("object is not in create status")
	}
	if !isUploadOf(meta, objectInfo) {
		return errStaleUpload
	}

	storageParams, err = s.manager.baseApp.Consensus().QueryStorageParamsByTimestamp(context.Background(), objectInfo.GetLatestUpdatedTime())
	if err != nil {
		log.Errorw("failed to query storage param", "object_id", meta.ObjectID, "error", err)
		time.Sleep(backoffIntervalSecond)
		return err
	}

	replicateTask = &gfsptask.GfSpReplicatePieceTask{}
	replicateTask.InitReplicatePieceTask(objectInfo, storageParams, s.manager.baseApp.TaskPriority(replicateTask),
		s.manager.baseApp.TaskTimeout(replicateTask, objectInfo.GetPayloadSize()), s.manager.baseApp.TaskMaxRetry(replicateTask), isDelegated(meta, objectInfo))

	// retrieve objects from the database that have not completed the replicate piece, reselect gvg, and then add them to the replicate queue
	bucketInfo, err := s.manager.baseApp.GfSpClient().GetBucketByBucketName(context.Background(), objectInfo.BucketName, true)
	if err != nil || bucketInfo == nil {
		log.Errorw("failed to get bucket by bucket name", "bucket", bucketInfo, "error", err)
		return err
	}
	gvgMeta, err := s.manager.pickGlobalVirtualGroup(context.Background(), bucketInfo.BucketInfo.GlobalVirtualGroupFamilyId, storageParams)
	log.Infow("pick global virtual group", "gvg_meta", gvgMeta, "error", err)
	if err != nil {
		return err
	}
	replicateTask.GlobalVirtualGroupId = gvgMeta.ID
	replicateTask.SecondaryEndpoints = gvgMeta.SecondarySPEndpoints
	err = s.manager.pushRetriedReplicate(context.Background(), replicateTask)
	if err != nil {
		if errors.Is(err, ErrExceedTask) {
			time.Sleep(backoffIntervalSecond)
		}
		log.Errorw("failed to push replicate piece task to queue", "object_info", objectInfo, "error", err)
		return err
	}
	return nil
}

// retrySealTask is used to send seal tx to chain.
// This task is very lightweight and therefore executed directly inside the scheduler.
func (s *TaskRetryScheduler) retrySealTask(meta *spdb.UploadObjectMeta) error {
	var (
		err        error
		objectInfo *storagetypes.ObjectInfo
		blsSig     bls.Signatures
		sealMsg    *storagetypes.MsgSealObject
	)

	objectInfo, err = s.manager.baseApp.Consensus().QueryObjectInfoByID(context.Background(), util.Uint64ToString(meta.ObjectID))
	if err != nil {
		log.Errorw("failed to query object info", "object_id", meta.ObjectID, "error", err)
		if !isNotFound(err) { // the object maybe deleted.
			time.Sleep(backoffIntervalSecond)
		}
		return err
	}

	if objectInfo.GetIsUpdating() {
		err = s.assignShadowObjectInfo(objectInfo)
		if err != nil {
			return err
		}
	} else if objectInfo.GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED {
		log.Infow("object is not in create status", "object_info", objectInfo)
		return fmt.Errorf("object is not in create status")
	}
	if !isUploadOf(meta, objectInfo) {
		return errStaleUpload
	}

	for _, sigBts := range meta.SecondarySignatures {
		signature, err := bls.UnmarshalSignature(sigBts)
		if err != nil {
			log.Errorw("failed to get multiple signature", "object_id", meta.ObjectID, "error", err)
			return err
		}
		blsSig = append(blsSig, signature)
	}
	blsAggSigs, _ := blsSig.Aggregate().Marshal()
	if !isDelegated(meta, objectInfo) {
		sealMsg = &storagetypes.MsgSealObject{
			Operator:                    s.manager.baseApp.OperatorAddress(),
			BucketName:                  objectInfo.GetBucketName(),
			ObjectName:                  objectInfo.GetObjectName(),
			GlobalVirtualGroupId:        meta.GlobalVirtualGroupID,
			SecondarySpBlsAggSignatures: blsAggSigs,
		}
		err = sendAndConfirmSealObjectTx(s.manager.baseApp, sealMsg)
		if err == nil {
			_ = s.manager.baseApp.GfSpDB().DeleteUploadProgress(objectInfo.Id.Uint64())
		}
		return err
	} else {
		var checksums [][]byte
		checksums, err = s.makeCheckSumsForAgentUpload(context.Background(), objectInfo, meta.SecondaryEndpoints)
		if err != nil {
			return err
		}
		sealMsgV2 := &storagetypes.MsgSealObjectV2{
			Operator:                    s.manager.baseApp.OperatorAddress(),
			BucketName:                  objectInfo.GetBucketName(),
			ObjectName:                  objectInfo.GetObjectName(),
			GlobalVirtualGroupId:        meta.GlobalVirtualGroupID,
			SecondarySpBlsAggSignatures: blsAggSigs,
			ExpectChecksums:             checksums,
		}
		err = sendAndConfirmSealObjectTxV2(s.manager.baseApp, sealMsgV2)
		if err == nil {
			_ = s.manager.baseApp.GfSpDB().DeleteUploadProgress(objectInfo.Id.Uint64())
		}
		return err
	}
}

// retryRejectUnsealTask finishes an upload that missed the seal window: it seals the upload if the
// chain still accepts the stored secondary signatures, and sends a reject unseal tx otherwise.
// The progress of an upload that this SP can no longer seal or reject is deleted.
// This task is very lightweight and therefore executed directly inside the scheduler.
func (s *TaskRetryScheduler) retryRejectUnsealTask(meta *spdb.UploadObjectMeta) error {
	ctx := context.Background()
	chain := s.manager.baseApp.Consensus()
	objectInfo, err := chain.QueryObjectInfoByID(ctx, util.Uint64ToString(meta.ObjectID))
	if err != nil {
		log.Errorw("failed to query object info", "object_id", meta.ObjectID, "error", err)
		if isNotFound(err) {
			return s.manager.baseApp.GfSpDB().DeleteUploadProgress(meta.ObjectID)
		}
		time.Sleep(backoffIntervalSecond)
		return err
	}
	if objectInfo.GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED && !objectInfo.GetIsUpdating() {
		log.Infow("object is not in create status nor being updated", "object_info", objectInfo)
		return s.manager.baseApp.GfSpDB().DeleteUploadProgress(meta.ObjectID)
	}

	if objectInfo.GetIsUpdating() {
		if err = s.assignShadowObjectInfo(objectInfo); err != nil {
			log.Errorw("failed to query shadow object info", "object_id", meta.ObjectID, "error", err)
			return err
		}
		if objectInfo.GetUpdatedAt() > sqldb.GetCurrentUnixTime()-s.rejectUnsealThresholdSecond {
			log.Infow("the update began in the seal window", "object_id", meta.ObjectID, "updated_at", objectInfo.GetUpdatedAt())
			return nil
		}
	}
	bucketInfo, err := chain.QueryBucketInfo(ctx, objectInfo.GetBucketName())
	if err != nil {
		log.Errorw("failed to query bucket info", "bucket", objectInfo.GetBucketName(), "error", err)
		return err
	}
	family, err := chain.QueryVirtualGroupFamily(ctx, bucketInfo.GetGlobalVirtualGroupFamilyId())
	if err != nil {
		log.Errorw("failed to query virtual group family", "bucket_info", bucketInfo, "error", err)
		return err
	}
	selfSPID, err := s.manager.getSPID()
	if err != nil {
		log.Errorw("failed to get self sp id", "error", err)
		return err
	}
	if family.GetPrimarySpId() != selfSPID {
		log.Infow("another sp serves the bucket now", "object_id", meta.ObjectID, "family", family)
		return s.manager.baseApp.GfSpDB().DeleteUploadProgress(meta.ObjectID)
	}

	sealable, err := s.isSealable(ctx, meta, objectInfo, family)
	if err != nil {
		log.Errorw("failed to check the secondary signatures", "object_id", meta.ObjectID, "error", err)
		return err
	}
	if sealable {
		return s.retrySealTask(meta)
	}
	err = sendAndConfirmRejectUnsealObjectTx(s.manager.baseApp, &storagetypes.MsgRejectSealObject{
		Operator:   s.manager.baseApp.OperatorAddress(),
		BucketName: objectInfo.GetBucketName(),
		ObjectName: objectInfo.GetObjectName(),
	})
	if err != nil {
		return err
	}
	if err = s.checkRejected(ctx, objectInfo); err != nil {
		log.Errorw("the object still waits for an upload after its reject", "object_id", meta.ObjectID, "error", err)
		return err
	}
	return s.manager.baseApp.GfSpDB().DeleteUploadProgress(meta.ObjectID)
}

// checkRejected returns an error unless the chain has given up the content that the object waited for: a reject names the
// object without its id or version, and its transaction can be an earlier one.
func (s *TaskRetryScheduler) checkRejected(ctx context.Context, rejected *storagetypes.ObjectInfo) error {
	current, err := s.manager.baseApp.Consensus().QueryObjectInfoByID(ctx, rejected.Id.String())
	if err != nil {
		if isNotFound(err) {
			return nil
		}
		return err
	}
	if rejected.GetIsUpdating() {
		if !current.GetIsUpdating() {
			return nil
		}
		if err = s.assignShadowObjectInfo(current); err != nil {
			return err
		}
		if current.GetUpdatedAt() != rejected.GetUpdatedAt() {
			return nil
		}
	}
	return errNotRejected
}

// isSealable reports whether the chain accepts a seal with the gvg and secondary signatures in
// meta: the upload is of the latest update, the gvg is in the bucket's family, and each signature
// verifies for its secondary SP.
func (s *TaskRetryScheduler) isSealable(ctx context.Context, meta *spdb.UploadObjectMeta,
	objectInfo *storagetypes.ObjectInfo, family *virtualgrouptypes.GlobalVirtualGroupFamily,
) (bool, error) {
	chain := s.manager.baseApp.Consensus()
	if !isUploadOf(meta, objectInfo) || len(meta.SecondarySignatures) == 0 || !slices.Contains(family.GetGlobalVirtualGroupIds(), meta.GlobalVirtualGroupID) {
		return false, nil
	}
	gvg, err := chain.QueryGlobalVirtualGroup(ctx, meta.GlobalVirtualGroupID)
	if err != nil {
		return false, err
	}
	if len(gvg.GetSecondarySpIds()) != len(meta.SecondarySignatures) {
		return false, nil
	}

	checksums := objectInfo.GetChecksums()
	if isDelegated(meta, objectInfo) {
		checksums, err = s.makeCheckSumsForAgentUpload(ctx, objectInfo, meta.SecondaryEndpoints)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	signHash := storagetypes.NewSecondarySpSealObjectSignDoc(s.manager.baseApp.ChainID(), gvg.GetId(),
		objectInfo.Id, storagetypes.GenerateHash(checksums)).GetBlsSignHash()
	for i, spID := range gvg.GetSecondarySpIds() {
		sp, queryErr := chain.QuerySPByID(ctx, spID)
		if queryErr != nil {
			return false, queryErr
		}
		if verifySecondarySpBlsSignature(sp.GetBlsKey(), meta.SecondarySignatures[i], signHash[:], spID) != nil {
			return false, nil
		}
	}
	return true, nil
}

func sendAndConfirmSealObjectTx(baseApp *gfspapp.GfSpBaseApp, msg *storagetypes.MsgSealObject) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().SealObject(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send seal object", "seal_object_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}

func sendAndConfirmSealObjectTxV2(baseApp *gfspapp.GfSpBaseApp, msg *storagetypes.MsgSealObjectV2) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().SealObjectV2(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send seal object", "seal_object_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}

func sendAndConfirmRejectUnsealObjectTx(baseApp *gfspapp.GfSpBaseApp, msg *storagetypes.MsgRejectSealObject) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().RejectUnSealObject(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send reject unseal object", "reject_unseal_object_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}

type PrefetchFunc func(iter *TaskIterator) ([]*spdb.UploadObjectMeta, error)

// TaskIterator is used to load retry task from db.
type TaskIterator struct {
	dbReader             spdb.SPDB
	taskType             RetryTaskType
	startTimeStampSecond int64
	endTimeStampSecond   int64
	prefetchFunc         PrefetchFunc
	cachedValueList      []*spdb.UploadObjectMeta
	currentIndex         int
}

func NewTaskIterator(db spdb.SPDB, taskType RetryTaskType, rejectUnsealThresholdSecond int64) *TaskIterator {
	var (
		startTS      int64
		endTS        int64
		prefetchFunc PrefetchFunc
	)

	switch taskType {
	case retryReplicate:
		startTS = sqldb.GetCurrentUnixTime() - rejectUnsealThresholdSecond
	case retrySeal:
		startTS = sqldb.GetCurrentUnixTime() - rejectUnsealThresholdSecond
	case retryRejectUnseal:
		endTS = sqldb.GetCurrentUnixTime() - rejectUnsealThresholdSecond
	}
	prefetchFunc = func(iter *TaskIterator) ([]*spdb.UploadObjectMeta, error) {
		switch iter.taskType {
		case retryReplicate:
			return iter.dbReader.GetUploadMetasToReplicateByStartTS(prefetchLimit, iter.startTimeStampSecond)
		case retrySeal:
			return iter.dbReader.GetUploadMetasToSealByStartTS(prefetchLimit, iter.startTimeStampSecond)
		case retryRejectUnseal:
			return iter.dbReader.GetUploadMetasToRejectUnsealByRangeTS(prefetchLimit, iter.startTimeStampSecond, iter.endTimeStampSecond)
		}
		return nil, nil
	}
	return &TaskIterator{
		dbReader:             db,
		taskType:             taskType,
		startTimeStampSecond: startTS,
		endTimeStampSecond:   endTS,
		currentIndex:         0,
		prefetchFunc:         prefetchFunc,
	}
}

func (iter *TaskIterator) Valid() bool {
	var err error
	if iter.currentIndex >= len(iter.cachedValueList) {
		iter.cachedValueList, err = iter.prefetchFunc(iter)
		if err != nil {
			log.Errorw("failed to prefetch retry task meta", "iter_type", iter.taskType, "error", err)
			return false
		}
		if len(iter.cachedValueList) == 0 {
			log.Debugw("Skip to iterate due to empty result", "iter_type", iter.taskType)
			return false
		}
		iter.currentIndex = 0
		iter.startTimeStampSecond = iter.cachedValueList[len(iter.cachedValueList)-1].CreateTimeStampSecond
	}
	return true
}

func (iter *TaskIterator) Next() {
	iter.currentIndex++
}

func (iter *TaskIterator) Value() *spdb.UploadObjectMeta {
	return iter.cachedValueList[iter.currentIndex]
}

func (s *TaskRetryScheduler) assignShadowObjectInfo(objectInfo *storagetypes.ObjectInfo) error {
	shadowObject, err := s.manager.baseApp.Consensus().QueryShadowObjectInfo(context.Background(), objectInfo.BucketName, objectInfo.ObjectName)
	if err != nil {
		return err
	}
	// the shadowObjectInfo will be injected into the objectInfo and passed to related Tasks.
	// e.g. UploadObjectTask, ReceivePieceTask, SealObjetTask
	objectInfo.PayloadSize = shadowObject.PayloadSize
	objectInfo.Version = shadowObject.Version
	objectInfo.Checksums = shadowObject.Checksums
	objectInfo.UpdatedAt = shadowObject.UpdatedAt
	return nil
}

func (s *TaskRetryScheduler) makeCheckSumsForAgentUpload(ctx context.Context, objectInfo *storagetypes.ObjectInfo, secondaryEndpoints []string) ([][]byte, error) {
	integrityMeta, err := s.manager.baseApp.GfSpDB().GetPendingIntegrity(objectInfo, piecestore.PrimarySPRedundancyIndex)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get object integrity",
			"objectID", objectInfo.Id.Uint64(), "error", err)
		return nil, err
	}
	params, err := s.manager.baseApp.Consensus().QueryStorageParamsByTimestamp(ctx, objectInfo.GetLatestUpdatedTime())
	if err != nil {
		log.CtxErrorw(ctx, "failed to query storage params by timestamp",
			"objectID", objectInfo.Id.Uint64(), "error", err)
		return nil, err
	}
	spc := s.manager.baseApp.PieceOp().SegmentPieceCount(objectInfo.GetPayloadSize(), params.VersionedParams.GetMaxSegmentSize())
	if stored := len(integrityMeta.PieceChecksumList); stored != int(spc) {
		return nil, fmt.Errorf("the upload has the checksums of %d segments, the object has %d segments", stored, spc)
	}
	expectChecksums := make([][]byte, 0)
	expectChecksums = append(expectChecksums, hash.GenerateIntegrityHash(integrityMeta.PieceChecksumList))
	for redundancyIdx := range secondaryEndpoints {
		var ecHash [][]byte
		ecHash, err = s.manager.baseApp.GfSpDB().GetAllReplicatePieceChecksum(objectInfo.Id.Uint64(), int32(redundancyIdx), spc)
		if err != nil {
			log.CtxErrorw(ctx, "failed to get all replicate piece",
				"objectID", objectInfo.Id.Uint64(), "error", err)
			return nil, err
		}
		expectChecksums = append(expectChecksums, hash.GenerateIntegrityHash(ecHash))
	}
	return expectChecksums, nil
}
