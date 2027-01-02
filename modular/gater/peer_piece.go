package gater

import (
	"context"
	"slices"

	"github.com/mocachain/moca-common/go/redundancy"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/modular/downloader"
	"github.com/mocachain/moca-storage-provider/modular/executor"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// This file gives the pieces of this sp to other sps, for a migration, a swap out or a recovery. The rule:
//
//	Another sp may read a piece only if this sp holds that slot of the object's gvg, and the other sp is entitled
//	to it now.
//
// The other sp is entitled
//   - to the slots of an object in a bucket that migrates to it, while the chain has the bucket as migrating,
//   - to the slots of a gvg whose family this sp swaps out to it,
//   - to the secondary slot of a gvg that this sp swaps out to it,
//   - to what it needs to recover the slot that it holds in the gvg, or that it is the swap in successor of.
//
// The object, its bucket, its storage params and its gvg come from the chain, and so do the key and the size of
// the piece. A slot of a gvg is -1 for the primary sp and the index of a secondary sp otherwise.

// A piece read counts as a medium priority task for a migration and as a low priority one for a recovery.
const (
	migrationReadPriority = coretask.DefaultSmallerPriority
	recoveryReadPriority  = coretask.UnSchedulingPriority
)

// peerObject is a sealed object with its bucket, storage params and gvg, as the chain has them.
type peerObject struct {
	info   *storagetypes.ObjectInfo
	bucket *storagetypes.BucketInfo
	params *storagetypes.Params
	gvg    *virtualgrouptypes.GlobalVirtualGroup
}

// loadPeerObject loads the object that the request of another sp names. The request has to name the id and the
// version that the chain has.
func (g *GateModular) loadPeerObject(ctx context.Context, named *storagetypes.ObjectInfo) (*peerObject, error) {
	if named == nil {
		return nil, ErrInvalidHeader
	}
	info, gvg, err := g.baseApp.Consensus().QueryObjectInfoAndGVG(ctx, named.GetBucketName(), named.GetObjectName())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get object info from consensus", "error", err)
		return nil, ErrInvalidHeader
	}
	if info.GetObjectStatus() != storagetypes.OBJECT_STATUS_SEALED || gvg == nil {
		return nil, ErrNotSealedState
	}
	if named.Id.IsNil() || !named.Id.Equal(info.Id) || named.GetVersion() != info.GetVersion() {
		log.CtxErrorw(ctx, "the request names another object or version", "named_id", named.Id, "named_version",
			named.GetVersion(), "object_id", info.Id, "version", info.GetVersion())
		return nil, ErrObjectChanged
	}
	bucket, err := g.baseApp.Consensus().QueryBucketInfo(ctx, info.GetBucketName())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get bucket info from consensus", "error", err)
		return nil, ErrInvalidHeader
	}
	params, err := g.baseApp.Consensus().QueryStorageParamsByTimestamp(ctx, info.GetLatestUpdatedTime())
	if err != nil {
		log.CtxErrorw(ctx, "failed to get storage params", "error", err)
		return nil, ErrInvalidHeader
	}
	return &peerObject{info: info, bucket: bucket, params: params, gvg: gvg}, nil
}

// holdsSlot reports whether the sp holds the slot of the gvg.
func holdsSlot(gvg *virtualgrouptypes.GlobalVirtualGroup, spID uint32, slot int32) bool {
	if slot == piecestore.PrimarySPRedundancyIndex {
		return gvg.GetPrimarySpId() == spID
	}
	secondaries := gvg.GetSecondarySpIds()
	return slot >= 0 && int(slot) < len(secondaries) && secondaries[slot] == spID
}

// peerMigrationPiece returns the piece that the caller copies for the gvg task that it signed: a piece of an object
// in the bucket that migrates to it or, when the task has no bucket id, in the gvg that this sp swaps out to it, alone
// or with its family. A piece of a migrating bucket is added to the served bytes of that migration, and is only returned
// while the quota for the migration is pre-deducted. An empty piece is reported as an error of the piece store.
func (g *GateModular) peerMigrationPiece(ctx context.Context, callerID uint32, gvgTask *gfsptask.GfSpMigrateGVGTask,
	pieceTask *gfsptask.GfSpMigratePieceTask,
) ([]byte, error) {
	o, err := g.loadPeerObject(ctx, pieceTask.GetObjectInfo())
	if err != nil {
		return nil, err
	}
	spID, err := g.getSPID()
	if err != nil {
		return nil, ErrConsensusWithDetail("failed to query sp id, error: " + err.Error())
	}
	slot := pieceTask.GetRedundancyIdx()
	if !holdsSlot(o.gvg, spID, slot) {
		log.CtxErrorw(ctx, "this sp does not hold the slot", "gvg", o.gvg, "sp_id", spID, "slot", slot)
		return nil, ErrInvalidRedundancyIndex
	}

	bucketID, gvgID := gvgTask.GetBucketID(), gvgTask.GetSrcGvg().GetId()
	if bucketID != 0 {
		if o.bucket.Id.Uint64() != bucketID || o.bucket.GetBucketStatus() != storagetypes.BUCKET_STATUS_MIGRATING {
			log.CtxErrorw(ctx, "the object is not in the bucket of the task, or the bucket does not migrate", "bucket_id",
				o.bucket.Id, "bucket_status", o.bucket.GetBucketStatus(), "task_bucket_id", bucketID)
			return nil, ErrNoPermission
		}
	} else if o.gvg.GetId() != gvgID {
		log.CtxErrorw(ctx, "the object is in another gvg", "gvg_id", o.gvg.GetId(), "task_gvg_id", gvgID)
		return nil, ErrNoPermission
	}
	permission, err := g.baseApp.GfSpClient().VerifyMigrateGVGPermission(ctx, bucketID, gvgID, callerID,
		slot == piecestore.PrimarySPRedundancyIndex)
	if err != nil {
		log.CtxErrorw(ctx, "failed to verify migrate gvg permission", "bucket_id", bucketID, "gvg_id", gvgID,
			"dest_sp", callerID, "error", err)
		return nil, err
	}
	if permission.GetEffect() != permissiontypes.EFFECT_ALLOW {
		return nil, ErrNoPermission
	}
	piece, err := g.storedPiece(ctx, o, pieceTask.GetSegmentIdx(), slot, migrationReadPriority)
	if err != nil {
		return nil, err
	}
	if len(piece) == 0 {
		log.CtxErrorw(ctx, "the stored piece is empty", "object_id", o.info.Id, "version", o.info.GetVersion(),
			"segment_index", pieceTask.GetSegmentIdx(), "slot", slot)
		return nil, downloader.ErrPieceStoreWithDetail("the stored piece is empty, object_id: " + o.info.Id.String())
	}
	if bucketID == 0 {
		return piece, nil
	}
	counted, err := g.baseApp.GfSpDB().AddBucketMigrationServedBytes(spdb.BucketMigration{
		BucketID: bucketID, DstSPID: callerID, StartBlock: permission.GetStartBlock(),
	}, uint64(len(piece)))
	if err != nil {
		log.CtxErrorw(ctx, "failed to count the served piece", "bucket_id", bucketID, "error", err)
		return nil, err
	}
	if !counted {
		log.CtxErrorw(ctx, "no quota is pre-deducted for the migration", "bucket_id", bucketID, "dest_sp", callerID,
			"start_block", permission.GetStartBlock())
		return nil, ErrNoPermission
	}
	return piece, nil
}

// peerRecoveryPiece returns the piece that helps the caller to recover the slot ecIdx of the object's gvg: the EC
// piece of that slot, built from the segment, when this sp is the primary sp, and its own EC piece otherwise.
func (g *GateModular) peerRecoveryPiece(ctx context.Context, callerID uint32, task *gfsptask.GfSpRecoverPieceTask) ([]byte, error) {
	o, err := g.loadPeerObject(ctx, task.GetObjectInfo())
	if err != nil {
		return nil, err
	}
	if o.info.GetRedundancyType() != storagetypes.REDUNDANCY_EC_TYPE {
		return nil, ErrRecoveryRedundancyType
	}
	ecIdx := task.GetEcIdx()
	ecPieceCount := o.params.GetRedundantDataChunkNum() + o.params.GetRedundantParityChunkNum()
	if ecIdx < piecestore.PrimarySPRedundancyIndex || ecIdx >= int32(ecPieceCount) {
		return nil, executor.ErrRecoveryPieceIndex
	}
	if err = g.checkRecovery(ctx, o.gvg, callerID, ecIdx); err != nil {
		return nil, err
	}

	spID, err := g.getSPID()
	if err != nil {
		return nil, ErrConsensusWithDetail("failed to query sp id, error: " + err.Error())
	}
	if ecIdx != piecestore.PrimarySPRedundancyIndex && holdsSlot(o.gvg, spID, piecestore.PrimarySPRedundancyIndex) {
		return g.ecPieceFromSegment(ctx, o, task.GetSegmentIdx(), ecIdx)
	}
	slot := slices.Index(o.gvg.GetSecondarySpIds(), spID)
	if slot < 0 {
		log.CtxErrorw(ctx, "this sp does not hold a slot to recover from", "gvg", o.gvg, "sp_id", spID, "ec_idx", ecIdx)
		return nil, ErrRecoverySP
	}
	return g.storedPiece(ctx, o, task.GetSegmentIdx(), int32(slot), recoveryReadPriority)
}

// checkRecovery checks that the caller may recover the slot of the gvg: it holds the slot, or the chain names it as
// the swap in successor of the sp that holds it.
func (g *GateModular) checkRecovery(ctx context.Context, gvg *virtualgrouptypes.GlobalVirtualGroup, callerID uint32, slot int32) error {
	if holdsSlot(gvg, callerID, slot) {
		return nil
	}
	familyID, gvgID, holder := gvg.GetFamilyId(), virtualgrouptypes.NoSpecifiedGVGId, gvg.GetPrimarySpId()
	if slot != piecestore.PrimarySPRedundancyIndex {
		if int(slot) >= len(gvg.GetSecondarySpIds()) {
			return ErrRecoverySP
		}
		familyID, gvgID, holder = virtualgrouptypes.NoSpecifiedFamilyID, gvg.GetId(), gvg.GetSecondarySpIds()[slot]
	}
	swapIn, err := g.baseApp.Consensus().QuerySwapInInfo(ctx, familyID, gvgID)
	if err != nil || swapIn.GetSuccessorSpId() != callerID || swapIn.GetTargetSpId() != holder {
		log.CtxErrorw(ctx, "the caller may not recover the slot", "gvg", gvg, "slot", slot, "caller_sp_id", callerID,
			"swap_in", swapIn, "error", err)
		return ErrRecoverySP
	}
	return nil
}

// storedPiece reads the piece of a segment that this sp stores in a slot of the object's gvg: the segment in the
// primary slot, the EC piece of the slot in a secondary one.
func (g *GateModular) storedPiece(ctx context.Context, o *peerObject, segmentIdx uint32, slot int32,
	priority coretask.TPriority,
) ([]byte, error) {
	op, params := g.baseApp.PieceOp(), o.params
	size := op.SegmentPieceSize(o.info.GetPayloadSize(), segmentIdx, params.GetMaxSegmentSize())
	if slot != piecestore.PrimarySPRedundancyIndex {
		size = op.ECPieceSize(o.info.GetPayloadSize(), segmentIdx, params.GetMaxSegmentSize(), params.GetRedundantDataChunkNum())
	}
	key := op.ChallengePieceKey(o.info.Id.Uint64(), segmentIdx, slot, o.info.GetVersion())
	return g.readPiece(ctx, o, key, 0, size, priority)
}

// ecPieceFromSegment builds the EC piece ecIdx of a segment from the segment that this sp stores as primary sp.
func (g *GateModular) ecPieceFromSegment(ctx context.Context, o *peerObject, segmentIdx uint32, ecIdx int32) ([]byte, error) {
	op, params := g.baseApp.PieceOp(), o.params
	key := op.SegmentPieceKey(o.info.Id.Uint64(), segmentIdx, o.info.GetVersion())
	ecPieceSize := op.ECPieceSize(o.info.GetPayloadSize(), segmentIdx, params.GetMaxSegmentSize(), params.GetRedundantDataChunkNum())
	// a data chunk before the last one is a range of the segment, the other pieces need the EC encoding
	if ecIdx < int32(params.GetRedundantDataChunkNum())-1 {
		return g.readPiece(ctx, o, key, int64(ecIdx)*ecPieceSize, ecPieceSize, recoveryReadPriority)
	}
	segment, err := g.readPiece(ctx, o, key, 0,
		op.SegmentPieceSize(o.info.GetPayloadSize(), segmentIdx, params.GetMaxSegmentSize()), recoveryReadPriority)
	if err != nil {
		return nil, err
	}
	ecData, err := redundancy.EncodeRawSegment(segment, int(params.GetRedundantDataChunkNum()),
		int(params.GetRedundantParityChunkNum()))
	if err != nil {
		log.CtxErrorw(ctx, "failed to ec encode the segment", "error", err)
		return nil, err
	}
	return ecData[ecIdx], nil
}

// readPiece reads a range of a piece of the object from the piece store, without charging the read quota of the
// bucket.
func (g *GateModular) readPiece(ctx context.Context, o *peerObject, key string, offset, length int64,
	priority coretask.TPriority,
) ([]byte, error) {
	pieceTask := &gfsptask.GfSpDownloadPieceTask{}
	pieceTask.InitDownloadPieceTask(o.info, o.bucket, o.params, priority, false, o.bucket.GetOwner(),
		uint64(length), key, uint64(offset), uint64(length),
		g.baseApp.TaskTimeout(pieceTask, uint64(length)), g.baseApp.TaskMaxRetry(pieceTask))
	data, err := g.baseApp.GfSpClient().GetPiece(ctx, pieceTask)
	if err != nil {
		log.CtxErrorw(ctx, "failed to download piece", "piece_key", key, "error", err)
		return nil, err
	}
	return data, nil
}
