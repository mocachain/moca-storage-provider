package gater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	sdktypes "github.com/cosmos/cosmos-sdk/types"
	commonhash "github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	modelgateway "github.com/mocachain/moca-storage-provider/model/gateway"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/util"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

const (
	MaxSpRequestExpiryAgeInSec int32 = 1000
	checkPermissionRetry             = 3
	checkPermissionSleepTime         = 3 * time.Second
)

// getApprovalHandler handles the get create bucket/object approval request.
// Before create bucket/object to the moca, the user should the primary
// SP whether willing serve for the user to manage the bucket/object.
// SP checks the user's account if it has the permission to operate, and send
// the request to approver that running the SP approval's strategy.
func (g *GateModular) getApprovalHandler(w http.ResponseWriter, r *http.Request) {
	var (
		err                   error
		reqCtx                *RequestContext
		approvalMsg           []byte
		createBucketApproval  = storagetypes.MsgCreateBucket{}
		migrateBucketApproval = storagetypes.MsgMigrateBucket{}
		createObjectApproval  = storagetypes.MsgCreateObject{}
		fingerprint           []byte
		spInfo                *sptypes.StorageProvider
		authenticated         bool
	)
	startTime := time.Now()
	defer func() {
		reqCtx.Cancel()
		if err != nil {
			reqCtx.SetError(gfsperrors.MakeGfSpError(err))
			reqCtx.SetHTTPCode(int(gfsperrors.MakeGfSpError(err).GetHttpStatusCode()))
			modelgateway.MakeErrorResponse(w, gfsperrors.MakeGfSpError(err))
			metrics.ReqCounter.WithLabelValues(GatewayTotalFailure).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(startTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewayFailureGetApproval).Inc()
			metrics.ReqTime.WithLabelValues(GatewayFailureGetApproval).Observe(time.Since(startTime).Seconds())
		} else {
			reqCtx.SetHTTPCode(http.StatusOK)
			metrics.ReqCounter.WithLabelValues(GatewayTotalSuccess).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalSuccess).Observe(time.Since(startTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewaySuccessGetApproval).Inc()
			metrics.ReqTime.WithLabelValues(GatewaySuccessGetApproval).Observe(time.Since(startTime).Seconds())
		}
		log.CtxDebugw(reqCtx.Context(), reqCtx.String())
	}()

	reqCtx, err = NewRequestContext(r, g)
	if err != nil {
		return
	}

	approvalType := reqCtx.vars["action"]
	approvalMsg, err = hex.DecodeString(r.Header.Get(GnfdUnsignedApprovalMsgHeader))
	if err != nil {
		log.Errorw("failed to parse approval header", "approval_type", approvalType,
			"approval", r.Header.Get(GnfdUnsignedApprovalMsgHeader))
		err = ErrDecodeMsg
		return
	}
	fingerprint = commonhash.GenerateChecksum(approvalMsg)

	switch approvalType {
	case createBucketApprovalAction:
		// check sp status firstly
		spInfo, err = g.baseApp.Consensus().QuerySP(reqCtx.Context(), g.baseApp.OperatorAddress())
		if err != nil {
			log.Errorw("failed to query sp by operator address", "operator_address", g.baseApp.OperatorAddress(),
				"error", err)
			return
		}
		spStatus := spInfo.GetStatus()
		if spStatus != sptypes.STATUS_IN_SERVICE && !fromSpMaintenanceAcct(spStatus, spInfo.MaintenanceAddress, reqCtx.account) {
			log.Errorw("sp is not in service status", "operator_address", g.baseApp.OperatorAddress(),
				"sp_status", spStatus, "sp_id", spInfo.GetId(), "endpoint", spInfo.GetEndpoint(), "request_acct", reqCtx.account)
			err = ErrSPUnavailable
			return
		}
		if err = storagetypes.ModuleCdc.UnmarshalJSON(approvalMsg, &createBucketApproval); err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to unmarshal approval", "approval",
				r.Header.Get(GnfdUnsignedApprovalMsgHeader), "error", err)
			err = ErrDecodeMsg
			return
		}
		if err = createBucketApproval.ValidateBasic(); err != nil {
			log.Errorw("failed to basic check bucket approval msg", "bucket_approval_msg",
				createBucketApproval, "error", err)
			err = ErrValidateMsg
			return
		}
		startVerifyAuthentication := time.Now()
		authenticated, err = g.baseApp.GfSpClient().VerifyAuthentication(reqCtx.Context(), coremodule.AuthOpAskCreateBucketApproval,
			reqCtx.Account(), createBucketApproval.GetBucketName(), "")
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_bucket_auth_cost").Observe(time.Since(startVerifyAuthentication).Seconds())
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_bucket_auth_end").Observe(time.Since(startTime).Seconds())
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to verify authentication", "error", err)
			return
		}
		if !authenticated {
			log.CtxError(reqCtx.Context(), "no permission to operate")
			err = ErrNoPermission
			return
		}
		task := &gfsptask.GfSpCreateBucketApprovalTask{}
		task.InitApprovalCreateBucketTask(reqCtx.Account(), &createBucketApproval, fingerprint, g.baseApp.TaskPriority(task))
		var approvalTask coretask.ApprovalCreateBucketTask
		startAskCreateBucketApproval := time.Now()
		authenticated, approvalTask, err = g.baseApp.GfSpClient().AskCreateBucketApproval(reqCtx.Context(), task)
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_bucket_ask_approval_cost").Observe(time.Since(startAskCreateBucketApproval).Seconds())
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_bucket_ask_approval_end").Observe(time.Since(startTime).Seconds())
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to ask create bucket approval", "error", err)
			return
		}
		if !authenticated {
			log.CtxErrorw(reqCtx.Context(), "refuse the ask create bucket approval")
			err = ErrRefuseApproval
			return
		}
		bz := storagetypes.ModuleCdc.MustMarshalJSON(approvalTask.GetCreateBucketInfo())
		w.Header().Set(GnfdSignedApprovalMsgHeader, hex.EncodeToString(sdktypes.MustSortJSON(bz)))
	case migrateBucketApprovalAction:
		if err = storagetypes.ModuleCdc.UnmarshalJSON(approvalMsg, &migrateBucketApproval); err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to unmarshal approval", "approval",
				r.Header.Get(GnfdUnsignedApprovalMsgHeader), "error", err)
			err = ErrDecodeMsg
			return
		}
		if err = migrateBucketApproval.ValidateBasic(); err != nil {
			log.Errorw("failed to basic check migrate bucket approval msg", "bucket_approval_msg",
				migrateBucketApproval, "error", err)
			err = ErrValidateMsg
			return
		}
		authenticated, err = g.baseApp.GfSpClient().VerifyAuthentication(
			reqCtx.Context(), coremodule.AuthOpAskMigrateBucketApproval,
			reqCtx.Account(), migrateBucketApproval.GetBucketName(), "")
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to verify authentication", "error", err)
			return
		}
		if !authenticated {
			log.CtxErrorw(reqCtx.Context(), "no permission to operate")
			err = ErrNoPermission
			return
		}
		task := &gfsptask.GfSpMigrateBucketApprovalTask{}
		task.InitApprovalMigrateBucketTask(&migrateBucketApproval, g.baseApp.TaskPriority(task))
		var approvalTask coretask.ApprovalMigrateBucketTask
		authenticated, approvalTask, err = g.baseApp.GfSpClient().AskMigrateBucketApproval(reqCtx.Context(), task)
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to ask migrate bucket approval", "error", err)
			return
		}
		if !authenticated {
			log.CtxErrorw(reqCtx.Context(), "refuse the ask migrate bucket approval")
			err = ErrRefuseApproval
			return
		}
		bz := storagetypes.ModuleCdc.MustMarshalJSON(approvalTask.GetMigrateBucketInfo())
		w.Header().Set(GnfdSignedApprovalMsgHeader, hex.EncodeToString(sdktypes.MustSortJSON(bz)))
	case createObjectApprovalAction:
		if err = storagetypes.ModuleCdc.UnmarshalJSON(approvalMsg, &createObjectApproval); err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to unmarshal approval", "approval",
				r.Header.Get(GnfdUnsignedApprovalMsgHeader), "error", err)
			err = ErrDecodeMsg
			return
		}
		if err = createObjectApproval.ValidateBasic(); err != nil {
			log.Errorw("failed to basic check approval msg", "object_approval_msg",
				createObjectApproval, "error", err)
			err = ErrValidateMsg
			return
		}
		// This code block checks for unsupported or potentially risky formats in object names.
		// The checks are essential for ensuring the security and compatibility of the object names within the system.
		// 1. ".." in object names: Checked to prevent path traversal attacks which might access directories outside the intended scope.
		// 2. Object name being "/": The root directory should not be used as an object name due to potential security risks and ambiguity.
		// 3. "\\" in object names: Backslashes are checked because they are often not supported in UNIX-like file systems and can cause issues in path parsing.
		// 4. SQL Injection patterns in object names: Ensures that the object name does not contain patterns that could be used for SQL injection attacks, maintaining the integrity of the database.
		if strings.Contains(createObjectApproval.GetObjectName(), "..") ||
			createObjectApproval.GetObjectName() == "/" ||
			strings.Contains(createObjectApproval.GetObjectName(), "\\") ||
			util.IsSQLInjection(createObjectApproval.GetObjectName()) {
			log.Errorw("failed to check object name", "object_approval_msg",
				createObjectApproval, "error", err)
			err = ErrInvalidObjectName
			return
		}
		if err = g.checkSPAndBucketStatus(reqCtx.Context(), createObjectApproval.GetBucketName(), createObjectApproval.Creator); err != nil {
			log.Errorw("create object approval failed to check sp and bucket status", "error", err)
			return
		}

		startVerifyAuthentication := time.Now()
		authenticated, err = g.baseApp.GfSpClient().VerifyAuthentication(
			reqCtx.Context(), coremodule.AuthOpAskCreateObjectApproval,
			reqCtx.Account(), createObjectApproval.GetBucketName(),
			createObjectApproval.GetObjectName())
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_object_auth_cost").Observe(time.Since(startVerifyAuthentication).Seconds())
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_object_auth_end").Observe(time.Since(startTime).Seconds())
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to verify authentication", "error", err)
			return
		}
		if !authenticated {
			log.CtxErrorw(reqCtx.Context(), "no permission to operate")
			err = ErrNoPermission
			return
		}
		task := &gfsptask.GfSpCreateObjectApprovalTask{}
		task.InitApprovalCreateObjectTask(reqCtx.Account(), &createObjectApproval, fingerprint, g.baseApp.TaskPriority(task))
		var approvedTask coretask.ApprovalCreateObjectTask
		startAskCreateObjectApproval := time.Now()
		authenticated, approvedTask, err = g.baseApp.GfSpClient().AskCreateObjectApproval(reqCtx.Context(), task)
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_object_ask_approval_cost").Observe(time.Since(startAskCreateObjectApproval).Seconds())
		metrics.PerfApprovalTime.WithLabelValues("gateway_create_object_ask_approval_end").Observe(time.Since(startTime).Seconds())
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to ask object approval", "error", err)
			return
		}
		if !authenticated {
			log.CtxErrorw(reqCtx.Context(), "refuse the ask create object approval")
			err = ErrRefuseApproval
			return
		}
		bz := storagetypes.ModuleCdc.MustMarshalJSON(approvedTask.GetCreateObjectInfo())
		w.Header().Set(GnfdSignedApprovalMsgHeader, hex.EncodeToString(sdktypes.MustSortJSON(bz)))
	default:
		err = ErrUnsupportedRequestType
		return
	}
	log.CtxDebugw(reqCtx.Context(), "succeed to ask approval")
}

// getChallengeInfoHandler handles get challenge piece info request. Current only moca
// validator can challenge piece is store correctly. The challenge piece info includes:
// the challenged piece data, all piece hashes and the integrity hash. The challenger
// can verify the info whether are correct by comparing with the moca info.
func (g *GateModular) getChallengeInfoHandler(w http.ResponseWriter, r *http.Request) {
	var (
		err           error
		reqCtx        *RequestContext
		authenticated bool
		integrity     []byte
		checksums     [][]byte
		data          []byte
	)
	startTime := time.Now()
	defer func() {
		reqCtx.Cancel()
		if err != nil {
			reqCtx.SetError(gfsperrors.MakeGfSpError(err))
			reqCtx.SetHTTPCode(int(gfsperrors.MakeGfSpError(err).GetHttpStatusCode()))
			modelgateway.MakeErrorResponse(w, gfsperrors.MakeGfSpError(err))
			metrics.ReqCounter.WithLabelValues(GatewayTotalFailure).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(startTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewayFailureGetChallengeInfo).Inc()
			metrics.ReqTime.WithLabelValues(GatewayFailureGetChallengeInfo).Observe(time.Since(startTime).Seconds())
		} else {
			reqCtx.SetHTTPCode(http.StatusOK)
			metrics.ReqCounter.WithLabelValues(GatewayTotalSuccess).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(startTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewaySuccessGetChallengeInfo).Inc()
			metrics.ReqTime.WithLabelValues(GatewaySuccessGetChallengeInfo).Observe(time.Since(startTime).Seconds())
		}
		log.CtxDebugw(reqCtx.Context(), reqCtx.String())
		metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_total_time").Observe(time.Since(startTime).Seconds())
	}()

	reqCtx, err = NewRequestContext(r, g)
	if err != nil {
		return
	}
	objectID, err := util.StringToUint64(reqCtx.request.Header.Get(GnfdObjectIDHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse object id", "object_id",
			reqCtx.request.Header.Get(GnfdObjectIDHeader))
		err = ErrInvalidHeader
		return
	}

	getObjectTime := time.Now()
	objectInfo, err := g.baseApp.Consensus().QueryObjectInfoByID(reqCtx.Context(),
		reqCtx.request.Header.Get(GnfdObjectIDHeader))
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_object_time").Observe(time.Since(getObjectTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to get object info from consensus", "error", err)
		if strings.Contains(err.Error(), "No such object") {
			err = ErrNoSuchObject
		} else {
			err = ErrConsensusWithDetail("failed to get object info from consensus, object_id: " + fmt.Sprint(objectID) + "error: " + err.Error())
		}
		return
	}
	authTime := time.Now()
	authenticated, err = g.baseApp.GfSpClient().VerifyAuthentication(reqCtx.Context(),
		coremodule.AuthOpTypeGetChallengePieceInfo, reqCtx.Account(), objectInfo.GetBucketName(),
		objectInfo.GetObjectName())
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_auth_time").Observe(time.Since(authTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to verify authentication", "error", err)
		return
	}
	if !authenticated {
		log.CtxErrorw(reqCtx.Context(), "failed to get challenge info due to no permission")
		err = ErrNoPermission
		return
	}

	getBucketTime := time.Now()
	bucketInfo, err := g.baseApp.Consensus().QueryBucketInfo(reqCtx.Context(), objectInfo.GetBucketName())
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_bucket_time").Observe(time.Since(getBucketTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to get bucket info from consensus", "error", err)
		err = ErrConsensusWithDetail("failed to get bucket info from consensus, bucket_name: " + objectInfo.GetBucketName() + ", error: " + err.Error())
		return
	}
	redundancyIdx, err := util.StringToInt32(reqCtx.request.Header.Get(GnfdRedundancyIndexHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse redundancy index", "redundancy_idx",
			reqCtx.request.Header.Get(GnfdRedundancyIndexHeader))
		err = ErrInvalidHeader
		return
	}
	segmentIdx, err := util.StringToUint32(reqCtx.request.Header.Get(GnfdPieceIndexHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse segment index", "segment_idx",
			reqCtx.request.Header.Get(GnfdPieceIndexHeader))
		err = ErrInvalidHeader
		return
	}
	getParamTime := time.Now()
	params, err := g.baseApp.Consensus().QueryStorageParamsByTimestamp(reqCtx.Context(), objectInfo.GetLatestUpdatedTime())
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_param_time").Observe(time.Since(getParamTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to get storage params", "error", err)
		return
	}
	var pieceSize uint64
	if redundancyIdx < 0 {
		pieceSize = uint64(g.baseApp.PieceOp().SegmentPieceSize(objectInfo.GetPayloadSize(),
			segmentIdx, params.VersionedParams.GetMaxSegmentSize()))
	} else {
		pieceSize = uint64(g.baseApp.PieceOp().ECPieceSize(objectInfo.GetPayloadSize(),
			segmentIdx, params.VersionedParams.GetMaxSegmentSize(),
			params.VersionedParams.GetRedundantDataChunkNum()))
	}
	task := &gfsptask.GfSpChallengePieceTask{}
	task.InitChallengePieceTask(objectInfo, bucketInfo, params, g.baseApp.TaskPriority(task), reqCtx.Account(),
		redundancyIdx, segmentIdx, g.baseApp.TaskTimeout(task, pieceSize), g.baseApp.TaskMaxRetry(task))
	ctx := log.WithValue(reqCtx.Context(), log.CtxKeyTask, task.Key().String())
	getChallengeInfoTime := time.Now()
	integrity, checksums, data, err = g.baseApp.GfSpClient().GetChallengeInfo(reqCtx.Context(), task)
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_info_time").Observe(time.Since(getChallengeInfoTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get challenge info", "error", err)
		return
	}

	w.Header().Set(GnfdObjectIDHeader, util.Uint64ToString(objectID))
	w.Header().Set(GnfdIntegrityHashHeader, hex.EncodeToString(integrity))
	w.Header().Set(GnfdPieceHashHeader, util.BytesSliceToString(checksums))
	_, err = w.Write(data)
	if err != nil {
		log.CtxErrorw(ctx, "failed to reply data", "error", err)
		err = ErrReplyData
		return
	}
	metrics.ReqPieceSize.WithLabelValues(GatewayChallengePieceSize).Observe(float64(len(data)))
	log.CtxDebug(reqCtx.Context(), "succeed to get challenge info")
}

// getChallengeInfoV2Handler handles get challenge piece info request. Currently, only
// moca validator can challenge piece whether is stored correctly. The challenge
// piece info includes: the challenged piece data, all piece hashes and the integrity hash.
// The challenger can verify the info whether are correct by comparing with the moca info.
// The difference between the v2 interface and the old interface(getChallengeInfoHandler) is the
// format of the returned results, which is intended to avoid the limitation of http header size.
func (g *GateModular) getChallengeInfoV2Handler(w http.ResponseWriter, r *http.Request) {
	var (
		err           error
		reqCtx        *RequestContext
		authenticated bool
		integrity     []byte
		checksums     [][]byte
		data          []byte
	)
	startTime := time.Now()
	defer func() {
		reqCtx.Cancel()
		if err != nil {
			reqCtx.SetError(gfsperrors.MakeGfSpError(err))
			reqCtx.SetHTTPCode(int(gfsperrors.MakeGfSpError(err).GetHttpStatusCode()))
			modelgateway.MakeErrorResponse(w, gfsperrors.MakeGfSpError(err))
			metrics.ReqCounter.WithLabelValues(GatewayTotalFailure).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(startTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewayFailureGetChallengeInfo).Inc()
			metrics.ReqTime.WithLabelValues(GatewayFailureGetChallengeInfo).Observe(time.Since(startTime).Seconds())
		} else {
			reqCtx.SetHTTPCode(http.StatusOK)
			metrics.ReqCounter.WithLabelValues(GatewayTotalSuccess).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(startTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewaySuccessGetChallengeInfo).Inc()
			metrics.ReqTime.WithLabelValues(GatewaySuccessGetChallengeInfo).Observe(time.Since(startTime).Seconds())
		}
		log.CtxDebugw(reqCtx.Context(), reqCtx.String())
		metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_total_time").Observe(time.Since(startTime).Seconds())
	}()

	reqCtx, err = NewRequestContext(r, g)
	if err != nil {
		return
	}
	_, err = util.StringToUint64(reqCtx.request.Header.Get(GnfdObjectIDHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse object id", "object_id",
			reqCtx.request.Header.Get(GnfdObjectIDHeader))
		err = ErrInvalidHeader
		return
	}

	getObjectTime := time.Now()
	objectInfo, err := g.baseApp.Consensus().QueryObjectInfoByID(reqCtx.Context(),
		reqCtx.request.Header.Get(GnfdObjectIDHeader))
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_object_time").Observe(time.Since(getObjectTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to get object info from consensus",
			"object_id", reqCtx.request.Header.Get(GnfdObjectIDHeader), "error", err)
		if strings.Contains(err.Error(), "No such object") {
			err = ErrNoSuchObject
		} else {
			err = ErrConsensusWithDetail("failed to get object info from consensus, object_id:" + reqCtx.request.Header.Get(GnfdObjectIDHeader) + ", error: " + err.Error())
		}
		return
	}
	authTime := time.Now()
	authenticated, err = g.baseApp.GfSpClient().VerifyAuthentication(reqCtx.Context(),
		coremodule.AuthOpTypeGetChallengePieceInfo, reqCtx.Account(), objectInfo.GetBucketName(),
		objectInfo.GetObjectName())
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_auth_time").Observe(time.Since(authTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to verify authentication", "error", err)
		return
	}
	if !authenticated {
		log.CtxErrorw(reqCtx.Context(), "failed to get challenge info due to no permission")
		err = ErrNoPermission
		return
	}

	getBucketTime := time.Now()
	bucketInfo, err := g.baseApp.Consensus().QueryBucketInfo(reqCtx.Context(), objectInfo.GetBucketName())
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_bucket_time").Observe(time.Since(getBucketTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to get bucket info from consensus", "error", err)
		err = ErrConsensusWithDetail("failed to get bucket info from consensus, bucket_name: " + objectInfo.GetBucketName() + ", error: " + err.Error())
		return
	}
	redundancyIdx, err := util.StringToInt32(reqCtx.request.Header.Get(GnfdRedundancyIndexHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse redundancy index", "redundancy_idx",
			reqCtx.request.Header.Get(GnfdRedundancyIndexHeader))
		err = ErrInvalidHeader
		return
	}
	segmentIdx, err := util.StringToUint32(reqCtx.request.Header.Get(GnfdPieceIndexHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse segment index", "segment_idx",
			reqCtx.request.Header.Get(GnfdPieceIndexHeader))
		err = ErrInvalidHeader
		return
	}
	getParamTime := time.Now()
	params, err := g.baseApp.Consensus().QueryStorageParamsByTimestamp(reqCtx.Context(), objectInfo.GetLatestUpdatedTime())
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_param_time").Observe(time.Since(getParamTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to get storage params", "error", err)
		return
	}
	var pieceSize uint64
	if redundancyIdx < 0 {
		pieceSize = uint64(g.baseApp.PieceOp().SegmentPieceSize(objectInfo.GetPayloadSize(),
			segmentIdx, params.VersionedParams.GetMaxSegmentSize()))
	} else {
		pieceSize = uint64(g.baseApp.PieceOp().ECPieceSize(objectInfo.GetPayloadSize(),
			segmentIdx, params.VersionedParams.GetMaxSegmentSize(),
			params.VersionedParams.GetRedundantDataChunkNum()))
	}
	task := &gfsptask.GfSpChallengePieceTask{}
	task.InitChallengePieceTask(objectInfo, bucketInfo, params, g.baseApp.TaskPriority(task), reqCtx.Account(),
		redundancyIdx, segmentIdx, g.baseApp.TaskTimeout(task, pieceSize), g.baseApp.TaskMaxRetry(task))
	ctx := log.WithValue(reqCtx.Context(), log.CtxKeyTask, task.Key().String())
	getChallengeInfoTime := time.Now()
	integrity, checksums, data, err = g.baseApp.GfSpClient().GetChallengeInfo(reqCtx.Context(), task)
	metrics.PerfChallengeTimeHistogram.WithLabelValues("challenge_get_info_time").Observe(time.Since(getChallengeInfoTime).Seconds())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get challenge info", "error", err)
		return
	}

	xmlInfo := struct {
		XMLName         xml.Name `xml:"GetChallengeInfo"`
		Version         string   `xml:"version,attr"`
		ObjectID        string   `xml:"ObjectID"`
		RedundancyIndex string   `xml:"RedundancyIndex"`
		PieceIndex      string   `xml:"PieceIndex"`
		IntegrityHash   string   `xml:"IntegrityHash"`
		PieceHash       string   `xml:"PieceHash"`
		PieceData       string   `xml:"PieceData"`
	}{
		Version:         GnfdResponseXMLVersion,
		ObjectID:        reqCtx.request.Header.Get(GnfdObjectIDHeader),
		RedundancyIndex: reqCtx.request.Header.Get(GnfdRedundancyIndexHeader),
		PieceIndex:      reqCtx.request.Header.Get(GnfdPieceIndexHeader),
		IntegrityHash:   hex.EncodeToString(integrity),
		PieceHash:       util.BytesSliceToString(checksums),
		PieceData:       hex.EncodeToString(data),
	}
	xmlBody, err := xml.Marshal(&xmlInfo)
	if err != nil {
		log.Errorw("failed to marshal xml", "error", err)
		err = ErrEncodeResponseWithDetail("failed to marshal xml, object_id: " + reqCtx.request.Header.Get(GnfdObjectIDHeader) + "error: " + err.Error())
		return
	}
	w.Header().Set(ContentTypeHeader, ContentTypeXMLHeaderValue)
	_, err = w.Write(xmlBody)
	if err != nil {
		log.CtxErrorw(ctx, "failed to reply data", "error", err)
		err = ErrReplyData
		return
	}
	metrics.ReqPieceSize.WithLabelValues(GatewayChallengePieceSize).Observe(float64(len(data)))
	log.CtxDebug(reqCtx.Context(), "succeed to get challenge info")
}

// replicateHandler handles the replicate piece from primary SP request. The Primary
// replicates the piece data one by one, and will ask the integrity hash and the
// signature to seal object on moca.
func (g *GateModular) replicateHandler(w http.ResponseWriter, r *http.Request) {
	var (
		err        error
		reqCtx     *RequestContext
		receiveMsg []byte
		data       []byte
		integrity  []byte
		signature  []byte
	)
	receivePieceStartTime := time.Now()
	defer func() {
		reqCtx.Cancel()
		if err != nil {
			reqCtx.SetError(gfsperrors.MakeGfSpError(err))
			reqCtx.SetHTTPCode(int(gfsperrors.MakeGfSpError(err).GetHttpStatusCode()))
			modelgateway.MakeErrorResponse(w, gfsperrors.MakeGfSpError(err))
			metrics.ReqCounter.WithLabelValues(GatewayTotalFailure).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(receivePieceStartTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewayFailureReplicatePiece).Inc()
			metrics.ReqTime.WithLabelValues(GatewayFailureReplicatePiece).Observe(time.Since(receivePieceStartTime).Seconds())
		} else {
			reqCtx.SetHTTPCode(http.StatusOK)
			metrics.ReqCounter.WithLabelValues(GatewayTotalSuccess).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalSuccess).Observe(time.Since(receivePieceStartTime).Seconds())
			metrics.ReqCounter.WithLabelValues(GatewaySuccessReplicatePiece).Inc()
			metrics.ReqTime.WithLabelValues(GatewaySuccessReplicatePiece).Observe(time.Since(receivePieceStartTime).Seconds())
		}
		log.CtxDebugw(reqCtx.Context(), reqCtx.String())
	}()

	// ignore the error, because the replicate request only between SPs, the request
	// verification is by signature of the ReceivePieceTask
	reqCtx, _ = NewRequestContext(r, g)
	decodeTime := time.Now()
	receiveMsg, err = hex.DecodeString(r.Header.Get(GnfdReceiveMsgHeader))

	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_decode_task_time").Observe(time.Since(decodeTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse receive header",
			"receive", r.Header.Get(GnfdReceiveMsgHeader))
		err = ErrDecodeMsg
		return
	}

	receiveTask := gfsptask.GfSpReceivePieceTask{}
	err = json.Unmarshal(receiveMsg, &receiveTask)
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to unmarshal receive header",
			"receive", r.Header.Get(GnfdReceiveMsgHeader))
		err = ErrDecodeMsg
		return
	}
	if receiveTask.GetObjectInfo() == nil {
		log.CtxErrorw(reqCtx.Context(), "receive task params error")
		err = ErrInvalidHeader
		return
	}

	// verify receive task signature
	signatureAddr, err := reqCtx.verifyTaskSignature(receiveTask.GetSignBytes(), receiveTask.GetSignature())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to verify receive task", "error", err, "task", receiveTask)
		err = ErrSignature
		return
	}

	// check if the update time of the task has expired
	taskUpdateTime := receiveTask.GetUpdateTime()
	timeDifference := time.Duration(time.Now().Unix()-taskUpdateTime) * time.Second
	if int32(timeDifference.Seconds()) > MaxSpRequestExpiryAgeInSec {
		log.CtxErrorw(reqCtx.Context(), "the update time of receive task has exceeded the expiration time", "object", receiveTask.ObjectInfo.ObjectName)
		err = ErrTaskMsgExpired
		return
	}

	err = g.useChainObject(reqCtx.Context(), &receiveTask)
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to use the object on chain", "object name", receiveTask.ObjectInfo.ObjectName, "error", err)
		return
	}
	err = g.checkReplicatePermission(reqCtx.Context(), &receiveTask, signatureAddr.String())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to check the replicate permission", "object name", receiveTask.ObjectInfo.ObjectName, "error", err)
		return
	}

	log.CtxInfow(reqCtx.Context(), "debugInfo", "receiveTask", receiveTask)

	if !receiveTask.GetIsAgentUploadTask() && int(receiveTask.GetRedundancyIdx()) >= len(receiveTask.GetObjectInfo().GetChecksums()) {
		log.CtxErrorw(reqCtx.Context(), "receive task params error", "object_id", receiveTask.GetObjectInfo().Id, "object_name", receiveTask.GetObjectInfo().GetObjectName())
		err = ErrInvalidHeader
		return
	}

	readDataTime := time.Now()
	data, err = readReplicateBody(r.Body, g.replicatePieceSize(&receiveTask))
	metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_read_piece_time").Observe(time.Since(readDataTime).Seconds())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to read replicate piece data", "error", err)
		err = ErrExceptionStream
		return
	}
	if !receiveTask.GetFinished() {
		metrics.ReqPieceSize.WithLabelValues(GatewayReplicatePieceSize).Observe(float64(len(data)))
		handlePieceTime := time.Now()
		err = g.baseApp.GfSpClient().ReplicatePiece(reqCtx.Context(), &receiveTask, data)
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_receive_data_time").Observe(time.Since(handlePieceTime).Seconds())
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to receive piece", "error", err)
			return
		}
	} else {
		donePieceTime := time.Now()
		integrity, signature, err = g.baseApp.GfSpClient().DoneReplicatePiece(reqCtx.Context(), &receiveTask)
		metrics.PerfReceivePieceTimeHistogram.WithLabelValues("receive_piece_done_time").Observe(time.Since(donePieceTime).Seconds())
		if err != nil {
			log.CtxErrorw(reqCtx.Context(), "failed to done receive piece", "error", err)
			return
		}
		w.Header().Set(GnfdIntegrityHashHeader, hex.EncodeToString(integrity))
		w.Header().Set(GnfdIntegrityHashSignatureHeader, hex.EncodeToString(signature))
	}
	log.CtxDebug(reqCtx.Context(), "succeed to replicate piece")
}

// replicatePieceSize returns the size of the piece of the task, which is 0 after the last piece.
func (g *GateModular) replicatePieceSize(receiveTask *gfsptask.GfSpReceivePieceTask) int64 {
	if receiveTask.GetFinished() {
		return 0
	}
	objectInfo, params := receiveTask.GetObjectInfo(), receiveTask.GetStorageParams()
	if objectInfo.GetRedundancyType() == storagetypes.REDUNDANCY_EC_TYPE {
		return g.baseApp.PieceOp().ECPieceSize(objectInfo.GetPayloadSize(), receiveTask.GetSegmentIdx(),
			params.GetMaxSegmentSize(), params.GetRedundantDataChunkNum())
	}
	return g.baseApp.PieceOp().SegmentPieceSize(objectInfo.GetPayloadSize(), receiveTask.GetSegmentIdx(), params.GetMaxSegmentSize())
}

func readReplicateBody(body io.Reader, maxSize int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSize {
		return nil, ErrInvalidPayloadSize
	}
	return data, nil
}

// useChainObject replaces the object and the storage params of the task with the ones on chain, and checks that the
// object waits for the piece.
func (g *GateModular) useChainObject(ctx context.Context, receiveTask *gfsptask.GfSpReceivePieceTask) error {
	var (
		objectInfo *storagetypes.ObjectInfo
		err        error
	)
	for retry := 0; retry < checkPermissionRetry; retry++ {
		objectInfo, err = g.baseApp.Consensus().QueryObjectInfo(ctx, receiveTask.ObjectInfo.BucketName, receiveTask.ObjectInfo.ObjectName)
		if err != nil {
			err = ErrConsensusWithDetail("failed to get object info from consensus, object_name: " + receiveTask.ObjectInfo.ObjectName + "bucket_name: " + receiveTask.ObjectInfo.BucketName + ", error:" + err.Error())
			time.Sleep(checkPermissionSleepTime)
			continue
		}
		break
	}
	if err != nil {
		if strings.Contains(err.Error(), "No such object") {
			err = ErrNoSuchObject
		}
		return err
	}
	if receiveTask.BucketMigration {
		// if it is bucket migration, the status should be sealed
		if objectInfo.ObjectStatus != storagetypes.OBJECT_STATUS_SEALED {
			return ErrNotSealedState
		}
		// the pieces belong to the sealed object, also while an update is pending
		objectInfo.IsUpdating = false
	} else {
		// if it is replicate when uploading, the status should be created
		if objectInfo.ObjectStatus != storagetypes.OBJECT_STATUS_CREATED && !objectInfo.IsUpdating {
			return ErrNotCreatedState
		}
		if err = g.checkAndAssignShadowObjectInfo(ctx, objectInfo); err != nil {
			return ErrConsensusWithDetail("failed to get shadow object info from consensus, object_name: " + objectInfo.ObjectName + ", error: " + err.Error())
		}
	}
	if receiveTask.ObjectInfo.Id.String() != objectInfo.Id.String() || receiveTask.ObjectInfo.Version != objectInfo.Version {
		return ErrObjectChanged
	}
	// an unsealed delegated object has no checksums on chain yet
	if len(objectInfo.Checksums) == 0 {
		objectInfo.Checksums = receiveTask.ObjectInfo.Checksums
	}

	params, err := g.baseApp.Consensus().QueryStorageParamsByTimestamp(ctx, objectInfo.GetLatestUpdatedTime())
	if err != nil {
		return ErrConsensusWithDetail("failed to get storage params, object_name: " + objectInfo.ObjectName + ", error: " + err.Error())
	}
	segmentCount := g.baseApp.PieceOp().SegmentPieceCount(objectInfo.PayloadSize, params.GetMaxSegmentSize())
	if !receiveTask.GetFinished() && receiveTask.GetSegmentIdx() >= segmentCount {
		log.CtxErrorw(ctx, "segment index is out of range", "segment_idx", receiveTask.GetSegmentIdx(), "segment_count", segmentCount)
		return ErrInvalidHeader
	}
	receiveTask.SetObjectInfo(objectInfo)
	receiveTask.SetStorageParams(params)
	return nil
}

// checkReplicatePermission checks that the sender is the primary SP of the object, or the destination SP of its
// migrating bucket with a piece of its own slot, and that the piece is for this SP.
func (g *GateModular) checkReplicatePermission(ctx context.Context, receiveTask *gfsptask.GfSpReceivePieceTask, signatureAddr string) error {
	bucketInfo, err := g.baseApp.Consensus().QueryBucketInfo(ctx, receiveTask.GetObjectInfo().GetBucketName())
	if err != nil {
		return ErrConsensusWithDetail("failed to get bucket info from consensus, bucket_name: " + receiveTask.GetObjectInfo().GetBucketName() + ", error: " + err.Error())
	}
	gvg, err := g.baseApp.Consensus().QueryGlobalVirtualGroup(ctx, receiveTask.GetGlobalVirtualGroupID())
	if err != nil {
		return ErrConsensusWithDetail("failed to get queryGVGInfo, gvg id: " + fmt.Sprint(receiveTask.GetGlobalVirtualGroupID()) + ", error: " + err.Error())
	}

	if gvg == nil {
		return ErrConsensusWithDetail("QueryGVGInfo nil, with gvg id: " + fmt.Sprint(receiveTask.GetGlobalVirtualGroupID()))
	}
	if receiveTask.GetBucketMigration() {
		err = g.checkMigrationDestination(ctx, bucketInfo, gvg.GetPrimarySpId())
		if err != nil {
			return err
		}
		if err = g.checkSenderHoldsSlot(ctx, receiveTask, gvg.GetPrimarySpId()); err != nil {
			return err
		}
	} else if gvg.GetFamilyId() != bucketInfo.GetGlobalVirtualGroupFamilyId() {
		log.CtxErrorw(ctx, "gvg is not in the family of the bucket", "gvg_info", gvg, "bucket_info", bucketInfo)
		return ErrPrimaryMismatch
	}

	// judge if sender is the primary sp of the gvg
	primarySp, err := g.baseApp.Consensus().QuerySPByID(ctx, gvg.PrimarySpId)
	if err != nil {
		return ErrConsensusWithDetail("failed to querySPInfo, primarySpId: " + fmt.Sprint(gvg.PrimarySpId) + ", error: " + err.Error())
	}

	if primarySp.GetOperatorAccAddress().String() != signatureAddr {
		log.CtxErrorw(ctx, "primary sp mismatch", "expected",
			primarySp.GetOperatorAccAddress().String(), "actual", signatureAddr)
		return ErrPrimaryMismatch
	}

	// judge if myself is the right secondary sp of the gvg
	spID, err := g.getSPID()
	if err != nil {
		return ErrConsensusWithDetail("failed to getSPID, gvg info:" + gvg.String() + ", error: " + err.Error())
	}

	expectSecondarySPID, err := expectedSecondarySP(gvg, receiveTask.GetRedundancyIdx())
	if err != nil {
		return err
	}
	if expectSecondarySPID != spID {
		log.CtxErrorw(ctx, "secondary sp mismatch", "gvg_info", gvg, "expected", expectSecondarySPID, "actual", spID)
		return ErrSecondaryMismatch
	}

	return nil
}

// checkMigrationDestination checks that the bucket is migrating to the given SP.
func (g *GateModular) checkMigrationDestination(ctx context.Context, bucketInfo *storagetypes.BucketInfo, spID uint32) error {
	if bucketInfo.GetBucketStatus() != storagetypes.BUCKET_STATUS_MIGRATING {
		log.CtxErrorw(ctx, "bucket is not migrating", "bucket_info", bucketInfo)
		return ErrPrimaryMismatch
	}
	permission, err := g.baseApp.GfSpClient().VerifyMigrateGVGPermission(ctx, bucketInfo.Id.Uint64(), 0 /*not used*/, spID, false)
	if err != nil {
		return err
	}
	if permission.GetEffect() != permissiontypes.EFFECT_ALLOW {
		log.CtxErrorw(ctx, "bucket is migrating to another sp", "bucket_info", bucketInfo, "sp_id", spID)
		return ErrPrimaryMismatch
	}
	return nil
}

// checkSenderHoldsSlot checks that the sender holds the slot of the piece in the gvg that the object has now. The
// destination SP of a migrating bucket passes on the pieces of the slot that it leaves to become the primary SP.
func (g *GateModular) checkSenderHoldsSlot(ctx context.Context, receiveTask *gfsptask.GfSpReceivePieceTask, senderID uint32) error {
	named := receiveTask.GetObjectInfo()
	objectInfo, gvg, err := g.baseApp.Consensus().QueryObjectInfoAndGVG(ctx, named.GetBucketName(), named.GetObjectName())
	if err != nil {
		return ErrConsensusWithDetail("failed to get the gvg of the object, object_name: " + named.GetObjectName() + ", error: " + err.Error())
	}
	if !objectInfo.Id.Equal(named.Id) || objectInfo.GetVersion() != named.GetVersion() {
		return ErrObjectChanged
	}
	if !holdsSlot(gvg, senderID, receiveTask.GetRedundancyIdx()) {
		log.CtxErrorw(ctx, "the sender does not hold the slot of the piece", "gvg", gvg, "sp_id", senderID,
			"redundancy_idx", receiveTask.GetRedundancyIdx())
		return ErrInvalidRedundancyIndex
	}
	return nil
}

func expectedSecondarySP(gvg *virtualgrouptypes.GlobalVirtualGroup, redundancyIdx int32) (uint32, error) {
	if redundancyIdx < 0 || int(redundancyIdx) >= len(gvg.GetSecondarySpIds()) {
		return 0, fmt.Errorf("redundancy index %d is out of range", redundancyIdx)
	}
	return gvg.GetSecondarySpIds()[redundancyIdx], nil
}

// getRecoverDataHandler handles the query for recovery request from secondary SP or primary SP.
// if it is used to recovery primary SP and the handler SP is the corresponding secondary,
// it returns the EC piece data stored in the secondary SP for the requested object.
// if it is used to recovery secondary SP and the handler is the corresponding primary SP,
// it directly returns the EC piece data of the secondary SP.
func (g *GateModular) getRecoverDataHandler(w http.ResponseWriter, r *http.Request) {
	var (
		err         error
		reqCtx      *RequestContext
		recoveryMsg []byte
	)
	startTime := time.Now()
	defer func() {
		reqCtx.Cancel()
		if err != nil {
			reqCtx.SetError(gfsperrors.MakeGfSpError(err))
			reqCtx.SetHTTPCode(int(gfsperrors.MakeGfSpError(err).GetHttpStatusCode()))
			modelgateway.MakeErrorResponse(w, gfsperrors.MakeGfSpError(err))
			metrics.ReqCounter.WithLabelValues(GatewayTotalFailure).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalFailure).Observe(time.Since(startTime).Seconds())
		} else {
			reqCtx.SetHTTPCode(http.StatusOK)
			metrics.ReqCounter.WithLabelValues(GatewayTotalSuccess).Inc()
			metrics.ReqTime.WithLabelValues(GatewayTotalSuccess).Observe(time.Since(startTime).Seconds())
		}
		log.CtxDebugw(reqCtx.Context(), reqCtx.String())
	}()

	// ignore the error, because the recovery request only between SPs, the request
	// verification is by signature of the RecoveryTask
	reqCtx, _ = NewRequestContext(r, g)

	recoveryMsg, err = hex.DecodeString(r.Header.Get(GnfdRecoveryMsgHeader))
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to parse recovery header",
			"header", r.Header.Get(GnfdRecoveryMsgHeader))
		err = ErrDecodeMsg
		return
	}

	recoveryTask := gfsptask.GfSpRecoverPieceTask{}
	err = json.Unmarshal(recoveryMsg, &recoveryTask)
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to unmarshal recovery msg header",
			"header", r.Header.Get(GnfdRecoveryMsgHeader))
		err = ErrDecodeMsg
		return
	}

	// verify recovery task signature
	signatureAddr, err := reqCtx.verifyTaskSignature(recoveryTask.GetSignBytes(), recoveryTask.GetSignature())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to verify recovery task", "error", err, "task", recoveryTask)
		err = ErrSignature
		return
	}

	// check if the update time of the task has expired
	taskUpdateTime := recoveryTask.GetUpdateTime()
	timeDifference := time.Duration(time.Now().Unix()-taskUpdateTime) * time.Second
	if int32(timeDifference.Seconds()) > MaxSpRequestExpiryAgeInSec {
		log.CtxErrorw(reqCtx.Context(), "the update time of recovery task has exceeded the expiration time", "object", recoveryTask.GetObjectInfo().GetObjectName())
		err = ErrTaskMsgExpired
		return
	}

	caller, err := g.spCachePool.QuerySPByAddress(signatureAddr.String())
	if err != nil {
		log.CtxErrorw(reqCtx.Context(), "failed to query the sp of the recovery task", "address", signatureAddr.String(), "error", err)
		err = ErrRecoverySP
		return
	}
	pieceData, err := g.peerRecoveryPiece(reqCtx.Context(), caller.GetId(), &recoveryTask)
	if err != nil {
		return
	}

	_, err = w.Write(pieceData)
	if err != nil {
		err = ErrReplyData
		log.CtxErrorw(reqCtx.Context(), "failed to reply the recovery data", "error", err)
		return
	}
	log.CtxDebugw(reqCtx.Context(), "succeed to get one ec piece data")
}
