package executor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/mocachain/moca-storage-provider/core/piecestore"

	"github.com/0xPolygon/polygon-edge/bls"
	"github.com/avast/retry-go/v4"
	"github.com/cometbft/cometbft/votepool"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-common/go/redundancy"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

var (
	RtyAttNum = uint(3)
	RtyAttem  = retry.Attempts(RtyAttNum)
	RtyDelay  = retry.Delay(time.Millisecond * 500)
	RtyErr    = retry.LastErrorOnly(true)
	// RtyIf ends the attempts after a request to another SP that took as long as it may.
	RtyIf = retry.RetryIf(func(err error) bool {
		var netErr net.Error
		return !errors.As(err, &netErr) || !netErr.Timeout()
	})

	replicateTimeOut = 10 * time.Second
)

func (e *ExecuteModular) HandleReplicatePieceTask(ctx context.Context, task coretask.ReplicatePieceTask) {
	var (
		err        error
		blsSig     bls.Signatures
		objectInfo *storagetypes.ObjectInfo
	)
	startReplicateTime := time.Now()
	defer func() {
		task.SetError(err)
		metrics.PerfPutObjectTime.WithLabelValues("background_replicate_cost").Observe(time.Since(startReplicateTime).Seconds())
	}()
	if task == nil || task.GetObjectInfo() == nil || task.GetStorageParams() == nil {
		err = ErrDanglingPointer
		return
	}

	objectInfo, err = e.baseApp.Consensus().QueryObjectInfo(ctx, task.GetObjectInfo().GetBucketName(), task.GetObjectInfo().ObjectName)
	if err != nil {
		// If an error occurs in the query, ignore the error and continue the process
		log.CtxErrorw(ctx, "failed to query object info", "error", err)
	}
	if objectInfo != nil && objectInfo.ObjectStatus == storagetypes.OBJECT_STATUS_SEALED && !objectInfo.GetIsUpdating() {
		task.SetSealed(true)
		log.CtxInfow(ctx, "object has been sealed", "bucket_name", task.GetObjectInfo().GetBucketName(), "object_id", task.GetObjectInfo().Id, "object_name", task.GetObjectInfo().GetObjectName())
		return
	}

	replicatePieceTotalTime := time.Now()
	err = e.handleReplicatePiece(ctx, task)
	metrics.PerfPutObjectTime.WithLabelValues("background_replicate_object_time").Observe(time.Since(replicatePieceTotalTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_task_replicate_object_end_time").Observe(time.Since(startReplicateTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to replicate piece", "task_info", task.Info(), "error", err)
		return
	}
	log.CtxDebugw(ctx, "succeed to replicate all pieces", "task_info", task.Info())

	blsSigBts := task.GetSecondarySignatures()
	for signatureIndex, sigBts := range blsSigBts {
		signature, parseErr := bls.UnmarshalSignature(sigBts)
		if parseErr != nil {
			log.CtxErrorw(ctx, "failed to generate multiple signatures",
				"signature_index", signatureIndex, "signature_length", len(sigBts),
				"object_id", task.GetObjectInfo().Id, "gvg_id", task.GetGlobalVirtualGroupId(), "error", parseErr)
			err = ErrInvalidSecondaryBlsSignature
			return
		}
		blsSig = append(blsSig, signature)
	}

	task.AppendLog("executor-end-replicate-object")
	metrics.ExecutorCounter.WithLabelValues(ExecutorSuccessReplicateAllPiece).Inc()
	metrics.ExecutorTime.WithLabelValues(ExecutorSuccessReplicateAllPiece).Observe(time.Since(replicatePieceTotalTime).Seconds())

	sealTime := time.Now()
	var sealErr error
	blsAggSigs, _ := blsSig.Aggregate().Marshal()
	if task.GetIsAgentUpload() {
		expectCheckSums, makeErr := e.makeCheckSumsForAgentUpload(ctx, task.GetObjectInfo(), len(task.GetSecondaryEndpoints()), task.GetStorageParams())
		if makeErr != nil {
			log.CtxErrorw(ctx, "failed to makeCheckSumsForAgentUpload", "error", makeErr)
			err = makeErr
			return
		}
		sealMsgV2 := &storagetypes.MsgSealObjectV2{
			Operator:                    e.baseApp.OperatorAddress(),
			BucketName:                  task.GetObjectInfo().GetBucketName(),
			ObjectName:                  task.GetObjectInfo().GetObjectName(),
			GlobalVirtualGroupId:        task.GetGlobalVirtualGroupId(),
			SecondarySpBlsAggSignatures: blsAggSigs,
			ExpectChecksums:             expectCheckSums,
		}
		sealErr = e.sealObjectV2(ctx, task, sealMsgV2)
	} else {
		sealMsg := &storagetypes.MsgSealObject{
			Operator:                    e.baseApp.OperatorAddress(),
			BucketName:                  task.GetObjectInfo().GetBucketName(),
			ObjectName:                  task.GetObjectInfo().GetObjectName(),
			GlobalVirtualGroupId:        task.GetGlobalVirtualGroupId(),
			SecondarySpBlsAggSignatures: blsAggSigs,
		}
		sealErr = e.sealObject(ctx, task, sealMsg)
	}
	metrics.PerfPutObjectTime.WithLabelValues("background_seal_object_cost").Observe(time.Since(sealTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_task_seal_object_end").Observe(time.Since(startReplicateTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("replicate_object_total_time_from_uploading_to_sealing").Observe(time.Since(
		time.Unix(task.GetObjectInfo().GetCreateAt(), 0)).Seconds())
	if sealErr == nil {
		task.SetSealed(true)
	}
	log.CtxDebugw(ctx, "finish combine seal object", "task_info", task.Info(), "error", sealErr)
}

func (e *ExecuteModular) handleReplicatePiece(ctx context.Context, rTask coretask.ReplicatePieceTask) error {
	var (
		segmentPieceCount = e.baseApp.PieceOp().SegmentPieceCount(
			rTask.GetObjectInfo().GetPayloadSize(),
			rTask.GetStorageParams().VersionedParams.GetMaxSegmentSize())
		replicateCount = rTask.GetStorageParams().VersionedParams.GetRedundantDataChunkNum() +
			rTask.GetStorageParams().VersionedParams.GetRedundantParityChunkNum()
		secondarySignatures = make([][]byte, replicateCount)
	)

	log.Debugw("replicate task info", "task_sps", rTask.GetSecondaryEndpoints())

	// Validate cardinality up front, before any piece is replicated: replicateSegment
	// below indexes the pieces of a segment (one for each of the replicateCount
	// secondaries) by ranging over rTask.GetSecondaryEndpoints(), so a mismatch
	// between the two must be rejected before that loop runs - checking only
	// afterward, from doneReplicate, is too late to prevent the out-of-range index.
	gvg, err := e.baseApp.GfSpClient().GetGlobalVirtualGroupByGvgID(ctx, rTask.GetGlobalVirtualGroupId())
	if err != nil {
		return ErrConsensusWithDetail("query gvg error: " + err.Error())
	}
	if gvg == nil {
		return fmt.Errorf("gvg not exist")
	}
	if err = validateReplicateCardinality(rTask.GetSecondaryEndpoints(), gvg.GetSecondarySpIds(), secondarySignatures); err != nil {
		return err
	}

	doneReplicate := func() error {
		log.Debug("start to done replicate")
		// gvg was already fetched and its cardinality validated above, before
		// replication started; reuse it here rather than querying again.
		if rTask.GetIsAgentUpload() {
			objectInfo := rTask.GetObjectInfo()
			expectCheckSums, makeErr := e.makeCheckSumsForAgentUpload(ctx, rTask.GetObjectInfo(), len(rTask.GetSecondaryEndpoints()), rTask.GetStorageParams())
			if makeErr != nil {
				log.CtxErrorw(ctx, "failed to makeCheckSumsForAgentUpload ", "error", makeErr)
				return makeErr
			}
			objectInfo.Checksums = expectCheckSums
			rTask.SetObjectInfo(objectInfo)
		}
		for rIdx, spEp := range rTask.GetSecondaryEndpoints() {
			log.Debugw("start to done replicate", "sp", spEp)
			signature, innerErr := e.doneReplicatePiece(ctx, rTask, spEp, int32(rIdx))
			if innerErr != nil {
				metrics.ExecutorCounter.WithLabelValues(ExecutorFailureDoneReplicatePiece).Inc()
				return innerErr
			}
			msg := storagetypes.NewSecondarySpSealObjectSignDoc(e.baseApp.ChainID(), gvg.Id, rTask.GetObjectInfo().Id, storagetypes.GenerateHash(rTask.GetObjectInfo().GetChecksums()[:])).GetBlsSignHash()
			innerErr = veritySecondarySpBlsSignature(e.getSpByID(gvg.GetSecondarySpIds()[rIdx]), signature, msg[:])
			if innerErr != nil {
				rTask.SetNotAvailableSpIdx(int32(rIdx))
				log.CtxErrorw(ctx, "failed to verify secondary SP bls signature", "secondary_sp_id", gvg.GetSecondarySpIds()[rIdx], "error", innerErr.Error())
				return ErrInvalidSecondaryBlsSignature
			}
			secondarySignatures[rIdx] = signature
			metrics.ExecutorCounter.WithLabelValues(ExecutorSuccessDoneReplicatePiece).Inc()
		}
		log.Debug("finish to done replicate")
		return nil
	}

	startReplicatePieceTime := time.Now()
	for segIdx := uint32(0); segIdx < segmentPieceCount; segIdx++ {
		pieces, pieceErr := e.secondaryPieces(ctx, rTask, segIdx)
		if pieceErr != nil {
			return pieceErr
		}
		if err = e.replicateSegment(ctx, rTask, segIdx, pieces); err != nil {
			return err
		}
	}
	metrics.PerfPutObjectTime.WithLabelValues("background_replicate_all_piece_time").Observe(time.Since(startReplicatePieceTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_replicate_all_piece_end_time").Observe(time.Since(startReplicatePieceTime).Seconds())
	doneTime := time.Now()
	err = doneReplicate()
	metrics.PerfPutObjectTime.WithLabelValues("background_done_replicate_time").Observe(time.Since(doneTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_done_replicate_piece_end_time").Observe(time.Since(startReplicatePieceTime).Seconds())
	if err != nil {
		return err
	}
	rTask.SetSecondarySignatures(secondarySignatures)
	return nil
}

// secondaryPieces reads a segment of the object and returns the piece of each secondary SP.
func (e *ExecuteModular) secondaryPieces(ctx context.Context, rTask coretask.ReplicatePieceTask, segIdx uint32) ([][]byte, error) {
	params := rTask.GetStorageParams().VersionedParams
	pieceKey := e.baseApp.PieceOp().SegmentPieceKey(rTask.GetObjectInfo().Id.Uint64(), segIdx, rTask.GetObjectInfo().Version)
	startGetPieceTime := time.Now()
	segData, err := e.baseApp.PieceStore().GetPiece(ctx, pieceKey, 0, -1)
	metrics.PerfPutObjectTime.WithLabelValues("background_get_piece_time").Observe(time.Since(startGetPieceTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_get_piece_end_time").Observe(time.Since(time.Unix(rTask.GetCreateTime(), 0)).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get segment data from piece store", "error", err)
		return nil, err
	}
	if rTask.GetObjectInfo().GetRedundancyType() != storagetypes.REDUNDANCY_EC_TYPE {
		return slices.Repeat([][]byte{segData}, int(params.GetRedundantDataChunkNum()+params.GetRedundantParityChunkNum())), nil
	}
	ecTime := time.Now()
	ecData, err := redundancy.EncodeRawSegment(segData, int(params.GetRedundantDataChunkNum()), int(params.GetRedundantParityChunkNum()))
	metrics.PerfPutObjectTime.WithLabelValues("background_ec_time").Observe(time.Since(ecTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_ec_end_time").Observe(time.Since(time.Unix(rTask.GetCreateTime(), 0)).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to ec encode data", "error", err)
		return nil, err
	}
	return ecData, nil
}

// replicateSegment sends the pieces of a segment to the secondary SPs. The first piece that fails ends the others, and
// its error is returned.
func (e *ExecuteModular) replicateSegment(ctx context.Context, rTask coretask.ReplicatePieceTask, segIdx uint32, pieces [][]byte) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var (
		wg     sync.WaitGroup
		logMux sync.Mutex
	)
	appendLog := func(line string) {
		logMux.Lock()
		defer logMux.Unlock()
		rTask.AppendLog(line)
	}
	for redundancyIdx, sp := range rTask.GetSecondaryEndpoints() {
		wg.Go(func() {
			if err := e.doReplicatePiece(ctx, rTask, sp, segIdx, int32(redundancyIdx), pieces[redundancyIdx], appendLog); err != nil {
				cancel(err)
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

// setNotAvailableSP records the secondary SP whose request failed. A request that ended together with its context says
// nothing about the SP.
func setNotAvailableSP(ctx context.Context, rTask coretask.ReplicatePieceTask, redundancyIdx int32) {
	if ctx.Err() == nil {
		rTask.SetNotAvailableSpIdx(redundancyIdx)
	}
}

func validateReplicateCardinality(endpoints []string, secondarySPIDs []uint32, signatures [][]byte) error {
	if len(endpoints) != len(secondarySPIDs) || len(endpoints) != len(signatures) {
		return ErrReplicateIdsOutOfBounds
	}
	return nil
}

func (e *ExecuteModular) doReplicatePiece(ctx context.Context, rTask coretask.ReplicatePieceTask,
	spEndpoint string, segmentIdx uint32, redundancyIdx int32, data []byte, appendLog func(string),
) (err error) {
	var signature []byte
	if rTask.GetObjectInfo() == nil {
		log.CtxErrorw(ctx, "ReplicatePieceTask object info is empty")
		return ErrInvalidReplicatePieceTask
	}
	appendLog(fmt.Sprintf("executor-begin-replicate-piece-sIdx:%d-rIdx-%d", segmentIdx, redundancyIdx))
	startTime := time.Now()
	defer func() {
		if err != nil {
			appendLog(fmt.Sprintf("executor-end-replicate-piece-sIdx:%d-rIdx-%d-error:%s-endpoint:%s",
				segmentIdx, redundancyIdx, err.Error(), spEndpoint))
			metrics.ExecutorCounter.WithLabelValues(ExecutorFailureReplicateOnePiece).Inc()
			metrics.ExecutorTime.WithLabelValues(ExecutorFailureReplicateOnePiece).Observe(time.Since(startTime).Seconds())
		} else {
			appendLog(fmt.Sprintf("executor-end-replicate-piece-sIdx:%d-rIdx-%d-endpoint:%s",
				segmentIdx, redundancyIdx, spEndpoint))
			metrics.ExecutorCounter.WithLabelValues(ExecutorSuccessReplicateOnePiece).Inc()
			metrics.ExecutorTime.WithLabelValues(ExecutorSuccessReplicateOnePiece).Observe(time.Since(startTime).Seconds())
		}
	}()
	receive := &gfsptask.GfSpReceivePieceTask{}
	receive.InitReceivePieceTask(rTask.GetGlobalVirtualGroupId(), rTask.GetObjectInfo(), rTask.GetStorageParams(),
		e.baseApp.TaskPriority(rTask), segmentIdx, redundancyIdx, int64(len(data)), rTask.GetIsAgentUpload())
	pieceHash := hash.GenerateChecksum(data)
	// save EC Chunk hash to db
	if rTask.GetIsAgentUpload() {
		objectId := rTask.GetObjectInfo().Id.Uint64()
		if err = e.baseApp.GfSpDB().SetReplicatePieceChecksum(rTask.GetObjectInfo().Id.Uint64(), segmentIdx, redundancyIdx, pieceHash, rTask.GetObjectInfo().GetVersion()); err != nil {
			log.CtxErrorw(ctx, "failed to set replicate piece checksum", "object_id", objectId,
				"segment_index", segmentIdx, "redundancy_index", redundancyIdx, "error", err)
			detail := fmt.Sprintf("failed to set replicate piece checksum, object_id: %d, segment_index: %v, redundancy_index: %v, error: %s",
				objectId, segmentIdx, redundancyIdx, err.Error())
			err = ErrGfSpDBWithDetail(detail)
			return
		}
	}
	receive.SetPieceChecksum(pieceHash)
	ctx = log.WithValue(ctx, log.CtxKeyTask, receive.Key().String())
	signTime := time.Now()
	signature, err = e.baseApp.GfSpClient().SignReceiveTask(ctx, receive)
	metrics.PerfPutObjectTime.WithLabelValues("background_sign_receive_cost").Observe(time.Since(signTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_sign_receive_end").Observe(time.Since(startTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to sign receive task", "segment_idx", segmentIdx,
			"redundancy_idx", redundancyIdx, "error", err)
		return
	}
	receive.SetSignature(signature)
	replicateOnePieceTime := time.Now()
	if err = retry.Do(func() error {
		return e.baseApp.GfSpClient().ReplicatePieceToSecondary(ctx, spEndpoint, receive, data)
	}, RtyAttem,
		RtyDelay,
		RtyErr,
		RtyIf,
		retry.Context(ctx),
		retry.OnRetry(func(n uint, err error) {
			log.CtxErrorw(ctx, "failed to replicate piece", "sp_endpoint", spEndpoint, "segment_idx", segmentIdx, "redundancy_idx", redundancyIdx, "error", err, "attempt", n, "max_attempts", RtyAttNum)
		})); err != nil {
		setNotAvailableSP(ctx, rTask, redundancyIdx)
		log.CtxErrorw(ctx, "failed to replicate piece", "sp_endpoint", spEndpoint, "segment_idx", segmentIdx, "redundancy_idx", redundancyIdx, "error", err)
		return err
	}
	metrics.PerfPutObjectTime.WithLabelValues("background_replicate_one_piece_cost").Observe(time.Since(replicateOnePieceTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_replicate_one_piece_end").Observe(time.Since(startTime).Seconds())
	log.CtxDebugw(ctx, "succeed to replicate piece", "segment_idx", segmentIdx,
		"redundancy_idx", redundancyIdx)
	return
}

func (e *ExecuteModular) doneReplicatePiece(ctx context.Context, rTask coretask.ReplicatePieceTask,
	spEndpoint string, redundancyIdx int32,
) ([]byte, error) {
	var (
		err           error
		signature     []byte
		taskSignature []byte
	)
	rTask.AppendLog(fmt.Sprintf("executor-begin-done_replicate-piece-rIdx-%d", redundancyIdx))
	startTime := time.Now()
	defer func() {
		if err != nil {
			rTask.AppendLog(fmt.Sprintf("executor-begin-done_replicate-piece-rIdx-%d-error:%s-endpoint:%s",
				redundancyIdx, err.Error(), spEndpoint))
			metrics.ExecutorCounter.WithLabelValues(ExecutorFailureDoneReplicatePiece).Inc()
			metrics.ExecutorTime.WithLabelValues(ExecutorFailureDoneReplicatePiece).Observe(time.Since(startTime).Seconds())
		} else {
			rTask.AppendLog(fmt.Sprintf("executor-begin-done_replicate-piece-rIdx-%d-endpoint:%s",
				redundancyIdx, spEndpoint))
			metrics.ExecutorCounter.WithLabelValues(ExecutorSuccessDoneReplicatePiece).Inc()
			metrics.ExecutorTime.WithLabelValues(ExecutorSuccessDoneReplicatePiece).Observe(time.Since(startTime).Seconds())
		}
	}()

	receive := &gfsptask.GfSpReceivePieceTask{}
	receive.InitReceivePieceTask(rTask.GetGlobalVirtualGroupId(), rTask.GetObjectInfo(), rTask.GetStorageParams(),
		e.baseApp.TaskPriority(rTask), 0, redundancyIdx, 0, rTask.GetIsAgentUpload())
	receive.SetFinished(true)
	signTime := time.Now()
	taskSignature, err = e.baseApp.GfSpClient().SignReceiveTask(ctx, receive)
	metrics.PerfPutObjectTime.WithLabelValues("background_sign_receive_cost").Observe(time.Since(signTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_sign_receive_end").Observe(time.Since(signTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to sign done receive task", "redundancy_idx", redundancyIdx, "error", err)
		return nil, err
	}
	receive.SetSignature(taskSignature)
	doneReplicateTime := time.Now()
	if err = retry.Do(func() error {
		signature, err = e.baseApp.GfSpClient().DoneReplicatePieceToSecondary(ctx, spEndpoint, receive)
		return err
	}, RtyAttem,
		RtyDelay,
		RtyErr,
		RtyIf,
		retry.Context(ctx),
		retry.OnRetry(func(n uint, err error) {
			log.CtxErrorw(ctx, "failed to done replicate piece", "endpoint", spEndpoint, "redundancy_idx", redundancyIdx, "error", err, "attempt", n, "max_attempts", RtyAttNum)
		})); err != nil {
		setNotAvailableSP(ctx, rTask, redundancyIdx)
		log.CtxErrorw(ctx, "failed to done replicate piece", "endpoint", spEndpoint, "redundancy_idx", redundancyIdx, "error", err)
		return nil, err
	}
	metrics.PerfPutObjectTime.WithLabelValues("background_done_receive_http_cost").Observe(time.Since(doneReplicateTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("background_done_receive_http_end").Observe(time.Since(signTime).Seconds())
	if !rTask.GetIsAgentUpload() && int(redundancyIdx+1) >= len(rTask.GetObjectInfo().GetChecksums()) {
		log.CtxErrorw(ctx, "failed to done replicate piece, replicate idx out of bounds", "redundancy_idx", redundancyIdx)
		return nil, ErrReplicateIdsOutOfBounds
	}
	log.CtxDebugw(ctx, "succeed to done replicate", "endpoint", spEndpoint, "redundancy_idx", redundancyIdx)
	return signature, nil
}

func veritySecondarySpBlsSignature(secondarySp *sptypes.StorageProvider, signature, sigDoc []byte) error {
	if secondarySp == nil {
		return fmt.Errorf("secondary SP is nil")
	}

	if len(secondarySp.BlsKey) == 0 {
		return fmt.Errorf("secondary SP[%d] missing BLS key", secondarySp.Id)
	}

	publicKey, err := bls.UnmarshalPublicKey(secondarySp.BlsKey)
	if err != nil {
		return err
	}
	sig, err := bls.UnmarshalSignature(signature)
	if err != nil {
		return err
	}
	if !sig.Verify(publicKey, sigDoc, votepool.DST) {
		return fmt.Errorf("failed to verify SP[%d] bls signature", secondarySp.Id)
	}
	return nil
}

func (e *ExecuteModular) makeCheckSumsForAgentUpload(ctx context.Context, objectInfo *storagetypes.ObjectInfo, redundancyCount int, params *storagetypes.Params) ([][]byte, error) {
	integrityMeta, err := e.baseApp.GfSpDB().GetPendingIntegrity(objectInfo, piecestore.PrimarySPRedundancyIndex)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get object integrity",
			"objectID", objectInfo.Id.Uint64(), "error", err)
		return nil, err
	}
	spc := e.baseApp.PieceOp().SegmentPieceCount(objectInfo.GetPayloadSize(), params.VersionedParams.GetMaxSegmentSize())
	if stored := len(integrityMeta.PieceChecksumList); stored != int(spc) {
		return nil, fmt.Errorf("the upload has the checksums of %d segments, the object has %d segments", stored, spc)
	}
	expectChecksums := make([][]byte, 0)
	expectChecksums = append(expectChecksums, hash.GenerateIntegrityHash(integrityMeta.PieceChecksumList))
	for redundancyIdx := 0; redundancyIdx < redundancyCount; redundancyIdx++ {
		var ecHash [][]byte
		ecHash, err = e.baseApp.GfSpDB().GetAllReplicatePieceChecksum(objectInfo.Id.Uint64(), int32(redundancyIdx), spc)
		if err != nil {
			log.CtxErrorw(ctx, "failed to get all replicate piece",
				"objectID", objectInfo.Id.Uint64(), "error", err)
			return nil, err
		}

		expectChecksums = append(expectChecksums, hash.GenerateIntegrityHash(ecHash))
	}

	return expectChecksums, nil
}
