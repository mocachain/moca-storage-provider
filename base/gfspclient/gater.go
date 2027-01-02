package gfspclient

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/cosmos/gogoproto/proto"
	commonhttp "github.com/mocachain/moca-common/go/http"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

const peerApprovalExpiry = 5 * time.Minute

// spilt server and client const definition avoids circular references
// TODO:: extract the common parts of http to the gfsp app layer
const (
	// ReplicateObjectPiecePath defines replicate-object path style
	ReplicateObjectPiecePath = "/moca/receiver/v1/replicate-piece"
	// GnfdReplicatePieceApprovalHeader defines secondary approved msg for replicating piece
	GnfdReplicatePieceApprovalHeader = "X-Gnfd-Replicate-Piece-Approval-Msg"
	// GnfdReceiveMsgHeader defines receive piece data meta
	GnfdReceiveMsgHeader = "X-Gnfd-Receive-Msg"
	// GnfdIntegrityHashHeader defines integrity hash, which is used by challenge and receiver
	GnfdIntegrityHashHeader = "X-Gnfd-Integrity-Hash"
	// GnfdIntegrityHashSignatureHeader defines integrity hash signature, which is used by receiver
	GnfdIntegrityHashSignatureHeader = "X-Gnfd-Integrity-Hash-Signature"
	// RecoveryObjectPiecePath defines recovery-object path style
	RecoveryObjectPiecePath = "/moca/recovery/v1/get-piece"
	// GnfdRecoveryMsgHeader defines receive piece data meta
	GnfdRecoveryMsgHeader = "X-Gnfd-Recovery-Msg"

	// MigratePiecePath defines migrate piece path which is used in SP exiting case
	MigratePiecePath = "/moca/migrate/v1/migrate-piece"
	// GnfdMigratePieceMsgHeader defines migrate piece msg header
	GnfdMigratePieceMsgHeader = "X-Gnfd-Migrate-Piece-Msg"
	// GnfdMigrateGVGMsgHeader defines migrate gvg msg header
	GnfdMigrateGVGMsgHeader = "X-Gnfd-Migrate-GVG-Msg"
	// NotifyMigrateSwapOutTaskPath defines dispatch migrate gvg task from src sp to dest sp.
	NotifyMigrateSwapOutTaskPath = "/moca/migrate/v1/notify-migrate-swap-out-task"
	// GnfdMigrateSwapOutMsgHeader defines migrate swap out msg header
	GnfdMigrateSwapOutMsgHeader = "X-Gnfd-Migrate-Swap-Out-Msg"
	// SecondarySPMigrationBucketApprovalPath defines secondary sp sign migration bucket approval
	SecondarySPMigrationBucketApprovalPath = "/moca/migrate/v1/migration-bucket-approval"
	// SwapOutApprovalPath defines get swap out approval path
	SwapOutApprovalPath = "/moca/migrate/v1/get-swap-out-approval"
	// GnfdSecondarySPMigrationBucketMsgHeader defines secondary sp migration bucket sign doc header.
	GnfdSecondarySPMigrationBucketMsgHeader = "X-Gnfd-Secondary-Migration-Bucket-Msg"
	// GnfdSecondarySPMigrationBucketApprovalHeader defines secondary sp migration bucket bls approval header.
	GnfdSecondarySPMigrationBucketApprovalHeader = "X-Gnfd-Secondary-Migration-Bucket-Approval"
	// MigrateQueryBucketQuotaPath defines query bucket quota from src sp
	MigrateQueryBucketQuotaPath = "/moca/migrate/v1/migrate-query-bucket-quota"
	// MigrateQueryBucketQuotaHasEnoughQuotaPath defines query bucket quota from src sp
	MigrateQueryBucketQuotaHasEnoughQuotaPath = "/moca/migrate/v1/migrate-query-bucket-has-enough-quota"
	// PreMigrateBucketPath defines pre migrate bucket, can lock quota for migrate bucket
	PreMigrateBucketPath = "/moca/migrate/v1/pre-migrate-bucket"
	// PostMigrateBucketPath defines notifying the source sp about the completion of migration bucket
	PostMigrateBucketPath = "/moca/migrate/v1/post-migrate-bucket"
	// GnfdMigrateBucketMsgHeader defines migrate bucket msg header
	GnfdMigrateBucketMsgHeader = "X-Gnfd-Migrate-Bucket-Msg"
	// GnfdMigrateStartBlockHeader defines the block in which the bucket migration of a notice started
	GnfdMigrateStartBlockHeader = "X-Gnfd-Migrate-Start-Block"
	// GnfdUnsignedApprovalMsgHeader defines unsigned msg, which is used by get-approval
	GnfdUnsignedApprovalMsgHeader = "X-Gnfd-Unsigned-Msg"
	// GnfdSignedApprovalMsgHeader defines signed msg, which is used by get-approval
	GnfdSignedApprovalMsgHeader = "X-Gnfd-Signed-Msg"
	// GnfdQuotaInfoHeader defines quota info, which is used by sp
	GnfdQuotaInfoHeader = "X-Gnfd-Quota-Info"
)

func (s *GfSpClient) ReplicatePieceToSecondary(ctx context.Context, endpoint string, receive coretask.ReceivePieceTask,
	data []byte,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint+ReplicateObjectPiecePath, bytes.NewReader(data))
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", endpoint, "error", err)
		return err
	}

	receiveTask := receive.(*gfsptask.GfSpReceivePieceTask)
	receiveMsg, err := json.Marshal(receiveTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to replicate piece to secondary sp due to marshal error", "error", err)
		return err
	}
	receiveHeader := hex.EncodeToString(receiveMsg)
	req.Header.Add(GnfdReceiveMsgHeader, receiveHeader)
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to replicate piece, status_code(%d) endpoint(%s)", resp.StatusCode, endpoint)
	}
	return nil
}

func (s *GfSpClient) GetPieceFromECChunks(ctx context.Context, endpoint string, task coretask.RecoveryPieceTask) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+RecoveryObjectPiecePath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", endpoint, "error", err)
		return nil, err
	}

	recoveryTask := task.(*gfsptask.GfSpRecoverPieceTask)
	recoveryMsg, err := json.Marshal(recoveryTask)
	if err != nil {
		return nil, err
	}
	recoveryHeader := hex.EncodeToString(recoveryMsg)
	req.Header.Add(GnfdRecoveryMsgHeader, recoveryHeader)

	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.CtxErrorw(ctx, "client do recovery request to SPs", "error", err)
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get recovery piece, status_code(%d) endpoint(%s)", resp.StatusCode, endpoint)
	}

	return resp.Body, nil
}

func (s *GfSpClient) DoneReplicatePieceToSecondary(ctx context.Context, endpoint string,
	receive coretask.ReceivePieceTask,
) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint+ReplicateObjectPiecePath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", endpoint, "error", err)
		return nil, err
	}

	receiveTask := receive.(*gfsptask.GfSpReceivePieceTask)
	receiveMsg, err := json.Marshal(receiveTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to done replicate to secondary sp due to marshal error", "error", err)
		return nil, err
	}
	receiveHeader := hex.EncodeToString(receiveMsg)
	req.Header.Add(GnfdReceiveMsgHeader, receiveHeader)
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to done replicate piece, status_code(%d) endpoint(%s)", resp.StatusCode, endpoint)
	}
	signature, err := hex.DecodeString(resp.Header.Get(GnfdIntegrityHashSignatureHeader))
	if err != nil {
		return nil, err
	}
	return signature, nil
}

func (s *GfSpClient) MigratePiece(ctx context.Context, gvgTask *gfsptask.GfSpMigrateGVGTask, pieceTask *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
	endpoint := pieceTask.GetSrcSpEndpoint()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s%s", endpoint, MigratePiecePath), nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", endpoint, "error", err)
		return nil, err
	}

	msg, err := json.Marshal(gvgTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to marshal gvg task", "gvg_task", gvgTask, "piece_task", pieceTask)
		return nil, err
	}
	req.Header.Add(GnfdMigrateGVGMsgHeader, hex.EncodeToString(msg))
	msg, err = json.Marshal(pieceTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to marshal piece task", "gvg_task", gvgTask, "piece_task", pieceTask)
		return nil, err
	}
	req.Header.Add(GnfdMigratePieceMsgHeader, hex.EncodeToString(msg))
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to send requests to migrate pieces", "error", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to migrate pieces, status_code(%d), endpoint(%s)", resp.StatusCode, endpoint)
	}
	data, err := io.ReadAll(http.MaxBytesReader(nil, resp.Body, migratePieceSize(pieceTask)))
	if err != nil {
		log.CtxErrorw(ctx, "failed to get resp body", "endpoint", endpoint, "error", err)
		return nil, err
	}
	return data, nil
}

// migratePieceSize returns the size of the piece of the task: a segment for the primary SP, an EC piece for a secondary SP.
func migratePieceSize(task *gfsptask.GfSpMigratePieceTask) int64 {
	pieceOp, payloadSize, params := &gfsppieceop.GfSpPieceOp{}, task.GetObjectInfo().GetPayloadSize(), task.GetStorageParams()
	if task.GetRedundancyIdx() == piecestore.PrimarySPRedundancyIndex {
		return pieceOp.SegmentPieceSize(payloadSize, task.GetSegmentIdx(), params.GetMaxSegmentSize())
	}
	return pieceOp.ECPieceSize(payloadSize, task.GetSegmentIdx(), params.GetMaxSegmentSize(), params.GetRedundantDataChunkNum())
}

// NotifyDestSPMigrateSwapOut is used to notify dest sp start migrate swap out task.
func (s *GfSpClient) NotifyDestSPMigrateSwapOut(ctx context.Context, destEndpoint string, swapOut *virtualgrouptypes.MsgSwapOut) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, destEndpoint+NotifyMigrateSwapOutTaskPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", destEndpoint, "error", err)
		return err
	}
	marshalSwapOut, err := json.Marshal(swapOut)
	if err != nil {
		return err
	}
	req.Header.Add(GnfdMigrateSwapOutMsgHeader, hex.EncodeToString(marshalSwapOut))
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to notify migrate swap out msg", "error", err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to notify migrate swap out, status_code(%d), endpoint(%s)", resp.StatusCode, destEndpoint)
	}
	return nil
}

// QueryLatestBucketQuota is used to query src sp bucket quota before send CompleteMigrateBucket Tx
func (s *GfSpClient) QueryLatestBucketQuota(ctx context.Context, endpoint string, queryMsg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+MigrateQueryBucketQuotaPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", endpoint, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	msg, err := json.Marshal(queryMsg)
	if err != nil {
		log.CtxErrorw(ctx, "failed to query latest bucket quota due to marshal error", "query_msg", queryMsg, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	req.Header.Add(GnfdMigrateBucketMsgHeader, hex.EncodeToString(msg))
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to query latest migrate bucket quota msg", "query_msg", queryMsg, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return gfsptask.GfSpBucketQuotaInfo{}, fmt.Errorf("failed to query latest bucket quota, bucket(%s), status_code(%d), endpoint(%s)", queryMsg, resp.StatusCode, endpoint)
	}

	quotaInfoMsg, err := hex.DecodeString(resp.Header.Get(GnfdQuotaInfoHeader))
	if err != nil {
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	quotaResult := gfsptask.GfSpBucketQuotaInfo{}
	if err = proto.Unmarshal(quotaInfoMsg, &quotaResult); err != nil {
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	return quotaResult, nil
}

// PreMigrateBucket is used to notify src sp and deduct bucket quota before send dest sp migrate gvg task. startBlock is
// the block in which the migration started.
func (s *GfSpClient) PreMigrateBucket(ctx context.Context, srcSPEndpoint string, startBlock uint64, preMsg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srcSPEndpoint+PreMigrateBucketPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", srcSPEndpoint, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	msg, err := json.Marshal(preMsg)
	if err != nil {
		log.CtxErrorw(ctx, "failed to pre migrate bucket due to marshal error", "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	req.Header.Add(GnfdMigrateBucketMsgHeader, hex.EncodeToString(msg))
	setMigrateStartBlock(req, startBlock)
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to pre migrate bucket msg", "bucket_migration_info", preMsg, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return gfsptask.GfSpBucketQuotaInfo{}, fmt.Errorf("failed to pre migrate bucket, bucket_migration_info(%s), status_code(%d), endpoint(%s)", preMsg, resp.StatusCode, srcSPEndpoint)
	}

	quotaInfoMsg, err := hex.DecodeString(resp.Header.Get(GnfdQuotaInfoHeader))
	if err != nil {
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	quotaResult := gfsptask.GfSpBucketQuotaInfo{}
	if err = proto.Unmarshal(quotaInfoMsg, &quotaResult); err != nil {
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	return quotaResult, nil
}

// setMigrateStartBlock adds the block to a notice. It is a header of its own, because the version before doesn't know it
// and could not check the signature of a message that has it.
func setMigrateStartBlock(req *http.Request, startBlock uint64) {
	if startBlock != 0 {
		req.Header.Set(GnfdMigrateStartBlockHeader, strconv.FormatUint(startBlock, 10))
	}
}

// PostMigrateBucket tells the source sp of a bucket migration how it ended. It returns ErrNoPermission when the source
// sp answers that the bucket does not migrate to this sp. startBlock is the block in which the migration started, 0 if it
// is not known.
func (s *GfSpClient) PostMigrateBucket(ctx context.Context, srcSPEndpoint string, startBlock uint64, postMsg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
	bucketID := postMsg.GetBucketId()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srcSPEndpoint+PostMigrateBucketPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", srcSPEndpoint, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	msg, err := json.Marshal(postMsg)
	if err != nil {
		log.CtxErrorw(ctx, "failed to post migrate bucket to src sp due to marshal error", "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	req.Header.Add(GnfdMigrateBucketMsgHeader, hex.EncodeToString(msg))
	setMigrateStartBlock(req, startBlock)
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to post migrate bucket to src sp", "bucket_id", bucketID, "error", err)
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		log.CtxErrorw(ctx, "the src sp refused the post migrate bucket", "bucket_id", bucketID, "endpoint", srcSPEndpoint)
		return gfsptask.GfSpBucketQuotaInfo{}, ErrNoPermission
	}
	if resp.StatusCode != http.StatusOK {
		return gfsptask.GfSpBucketQuotaInfo{}, fmt.Errorf("failed to post migrate bucket to src sp, bucket(%d), status_code(%d), endpoint(%s)", bucketID, resp.StatusCode, srcSPEndpoint)
	}

	quotaInfoMsg, err := hex.DecodeString(resp.Header.Get(GnfdQuotaInfoHeader))
	if err != nil {
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	quotaResult := gfsptask.GfSpBucketQuotaInfo{}
	if err = proto.Unmarshal(quotaInfoMsg, &quotaResult); err != nil {
		return gfsptask.GfSpBucketQuotaInfo{}, err
	}

	return quotaResult, nil
}

// QuerySPHasEnoughQuotaForMigrateBucket is used to query src sp bucket quota at approval phase
func (s *GfSpClient) QuerySPHasEnoughQuotaForMigrateBucket(ctx context.Context, srcSPEndpoint string, queryMsg *gfsptask.GfSpBucketMigrationInfo) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srcSPEndpoint+MigrateQueryBucketQuotaHasEnoughQuotaPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "endpoint", srcSPEndpoint, "error", err)
		return err
	}
	bucketID := queryMsg.GetBucketId()
	msg, err := json.Marshal(queryMsg)
	if err != nil {
		log.CtxErrorw(ctx, "failed to check sp has enough quota for migrate bucket due to marshal error", "error", err)
		return err
	}
	req.Header.Add(GnfdMigrateBucketMsgHeader, hex.EncodeToString(msg))
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to check sp has enough quota for migrate bucket", "bucket_id", bucketID, "error", err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to check sp has enough quota for migrate bucket, bucket(%d), status_code(%d), endpoint(%s)",
			bucketID, resp.StatusCode, srcSPEndpoint)
	}

	quotaInfoMsg, err := hex.DecodeString(resp.Header.Get(GnfdQuotaInfoHeader))
	if err != nil {
		return err
	}

	quotaResult := gfsptask.GfSpBucketQuotaInfo{}
	if err = proto.Unmarshal(quotaInfoMsg, &quotaResult); err != nil {
		return err
	}

	if quotaResult.GetAllowMigrate() {
		return nil
	} else {
		log.CtxErrorw(ctx, "error", fmt.Errorf("failed to check src sp has enough bucket quota, bucket(%d), status_code(%d), endpoint(%s), quota(%s)",
			bucketID, resp.StatusCode, srcSPEndpoint, quotaResult.String()))
		return ErrNoEnoughQuota
	}
}

func (s *GfSpClient) GetSecondarySPMigrationBucketApproval(ctx context.Context, secondarySPEndpoint string,
	signDoc *storagetypes.SecondarySpMigrationBucketSignDoc,
) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, secondarySPEndpoint+SecondarySPMigrationBucketApprovalPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "secondary_sp_endpoint", secondarySPEndpoint, "error", err)
		return nil, err
	}
	msg, err := storagetypes.ModuleCdc.MarshalJSON(signDoc)
	if err != nil {
		return nil, err
	}
	req.Header.Add(GnfdSecondarySPMigrationBucketMsgHeader, hex.EncodeToString(msg))
	req.Header.Set(GnfdUnsignedApprovalMsgHeader, hex.EncodeToString(msg))
	expiry := time.Now().Add(peerApprovalExpiry).UTC().Format(time.RFC3339)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, expiry)
	signature, err := s.SignPeerApprovalRequest(ctx, &gfspserver.GfSpSignPeerApprovalRequest{
		Host: req.URL.Host, ExpiryTimestamp: expiry,
		Request: &gfspserver.GfSpSignPeerApprovalRequest_SecondaryMigrationBucket{SecondaryMigrationBucket: signDoc},
	})
	if err != nil {
		return nil, err
	}
	req.Header.Set(commonhttp.HTTPHeaderAuthorization, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to send requests to get secondary sp migration bucket approval", "secondary_sp_endpoint",
			secondarySPEndpoint, "error", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get resp body, status_code(%d), endpoint(%s)", resp.StatusCode, secondarySPEndpoint)
	}
	signature, err = hex.DecodeString(resp.Header.Get(GnfdSecondarySPMigrationBucketApprovalHeader))
	if err != nil {
		return nil, err
	}
	return signature, nil
}

func (s *GfSpClient) GetSwapOutApproval(ctx context.Context, destSPEndpoint string, swapOutApproval *virtualgrouptypes.MsgSwapOut) (
	*virtualgrouptypes.MsgSwapOut, error,
) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, destSPEndpoint+SwapOutApprovalPath, nil)
	if err != nil {
		log.CtxErrorw(ctx, "client failed to connect to gateway", "dest_sp_endpoint", destSPEndpoint, "error", err)
		return nil, err
	}
	msg, err := virtualgrouptypes.ModuleCdc.MarshalJSON(swapOutApproval)
	if err != nil {
		return nil, err
	}
	req.Header.Add(GnfdUnsignedApprovalMsgHeader, hex.EncodeToString(msg))
	expiry := time.Now().Add(peerApprovalExpiry).UTC().Format(time.RFC3339)
	req.Header.Set(commonhttp.HTTPHeaderExpiryTimestamp, expiry)
	signature, err := s.SignPeerApprovalRequest(ctx, &gfspserver.GfSpSignPeerApprovalRequest{
		Host: req.URL.Host, ExpiryTimestamp: expiry,
		Request: &gfspserver.GfSpSignPeerApprovalRequest_SwapOutApproval{SwapOutApproval: swapOutApproval},
	})
	if err != nil {
		return nil, err
	}
	req.Header.Set(commonhttp.HTTPHeaderAuthorization, commonhttp.Gnfd1Ecdsa+",Signature="+hex.EncodeToString(signature))
	resp, err := s.HTTPClient(ctx).Do(req)
	if err != nil {
		log.Errorw("failed to send requests to get swap out approval", "dest_sp_endpoint",
			destSPEndpoint, "error", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get resp body, statue_code(%d), endpoint(%s)", resp.StatusCode, destSPEndpoint)
	}
	signedMsg, err := hex.DecodeString(resp.Header.Get(GnfdSignedApprovalMsgHeader))
	if err != nil {
		return nil, err
	}
	swapOut := &virtualgrouptypes.MsgSwapOut{}
	if err = virtualgrouptypes.ModuleCdc.UnmarshalJSON(signedMsg, swapOut); err != nil {
		return nil, err
	}
	return swapOut, nil
}
