package metadata

import (
	"context"

	"cosmossdk.io/math"
	"github.com/forbole/juno/v4/common"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	model "github.com/mocachain/moca-storage-provider/store/bsdb"
	storage_types "github.com/mocachain/moca/v2/x/storage/types"
	virtual_types "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// GfSpListVirtualGroupFamiliesBySpID list virtual group families by sp id
func (r *MetadataModular) GfSpListVirtualGroupFamiliesBySpID(ctx context.Context, req *types.GfSpListVirtualGroupFamiliesBySpIDRequest) (resp *types.GfSpListVirtualGroupFamiliesBySpIDResponse, err error) {
	var (
		families []*model.GlobalVirtualGroupFamily
		res      []*virtual_types.GlobalVirtualGroupFamily
	)

	ctx = log.Context(ctx, req)
	log.Debugw("GfSpListVirtualGroupFamiliesBySpID", "sp-id", req.SpId)
	families, err = r.baseApp.GfBsDB().ListVirtualGroupFamiliesBySpID(req.SpId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to list virtual group families by sp id", "error", err)
		return nil, err
	}

	res = make([]*virtual_types.GlobalVirtualGroupFamily, len(families))
	for i, family := range families {
		res[i] = &virtual_types.GlobalVirtualGroupFamily{
			Id:                    family.GlobalVirtualGroupFamilyId,
			GlobalVirtualGroupIds: family.GlobalVirtualGroupIds,
			VirtualPaymentAddress: family.VirtualPaymentAddress.String(),
		}
	}

	resp = &types.GfSpListVirtualGroupFamiliesBySpIDResponse{GlobalVirtualGroupFamilies: res}
	log.CtxInfow(ctx, "succeed to list virtual group families by sp id", "request", req, "response", resp)
	return resp, nil
}

// GfSpGetGlobalVirtualGroupByGvgID get global virtual group by gvg id
func (r *MetadataModular) GfSpGetGlobalVirtualGroupByGvgID(ctx context.Context, req *types.GfSpGetGlobalVirtualGroupByGvgIDRequest) (resp *types.GfSpGetGlobalVirtualGroupByGvgIDResponse, err error) {
	var (
		gvg *model.GlobalVirtualGroup
		res *virtual_types.GlobalVirtualGroup
	)

	ctx = log.Context(ctx, req)
	log.Debugw("GfSpGetGlobalVirtualGroupByGvgID", "gvg-id", req.GvgId)
	gvg, err = r.baseApp.GfBsDB().GetGlobalVirtualGroupByGvgID(req.GvgId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get global virtual group by gvg id", "error", err)
		return nil, err
	}

	if gvg != nil {
		res = &virtual_types.GlobalVirtualGroup{
			Id:                    gvg.GlobalVirtualGroupId,
			FamilyId:              gvg.FamilyId,
			PrimarySpId:           gvg.PrimarySpId,
			SecondarySpIds:        gvg.SecondarySpIds,
			StoredSize:            gvg.StoredSize,
			VirtualPaymentAddress: gvg.VirtualPaymentAddress.String(),
			TotalDeposit:          math.NewIntFromBigInt(gvg.TotalDeposit.Raw()),
		}
	}

	resp = &types.GfSpGetGlobalVirtualGroupByGvgIDResponse{GlobalVirtualGroup: res}
	log.CtxInfow(ctx, "succeed to get global virtual group by gvg id", "request", req, "response", resp)
	return resp, nil
}

// GfSpGetVirtualGroupFamily get virtual group families by vgf id
func (r *MetadataModular) GfSpGetVirtualGroupFamily(ctx context.Context, req *types.GfSpGetVirtualGroupFamilyRequest) (resp *types.GfSpGetVirtualGroupFamilyResponse, err error) {
	var (
		family *model.GlobalVirtualGroupFamily
		res    *virtual_types.GlobalVirtualGroupFamily
	)

	ctx = log.Context(ctx, req)
	log.Debugw("GfSpGetVirtualGroupFamily", "vgf-id", req.VgfId)
	family, err = r.baseApp.GfBsDB().GetVirtualGroupFamiliesByVgfID(req.VgfId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get virtual group families by vgf id", "error", err)
		return nil, err
	}

	if family != nil {
		res = &virtual_types.GlobalVirtualGroupFamily{
			Id:                    family.GlobalVirtualGroupFamilyId,
			GlobalVirtualGroupIds: family.GlobalVirtualGroupIds,
			VirtualPaymentAddress: family.VirtualPaymentAddress.String(),
		}
	}

	resp = &types.GfSpGetVirtualGroupFamilyResponse{Vgf: res}
	log.CtxInfow(ctx, "succeed to get virtual group families by vgf id", "request", req, "response", resp)
	return resp, nil
}

// GfSpGetGlobalVirtualGroup get global virtual group by lvg id and bucket id
func (r *MetadataModular) GfSpGetGlobalVirtualGroup(ctx context.Context, req *types.GfSpGetGlobalVirtualGroupRequest) (resp *types.GfSpGetGlobalVirtualGroupResponse, err error) {
	var (
		gvg *model.GlobalVirtualGroup
		res *virtual_types.GlobalVirtualGroup
	)

	ctx = log.Context(ctx, req)
	log.Debugw("GfSpGetGlobalVirtualGroup", "lvg-id", req.LvgId, "bucket-id", req.BucketId)
	gvg, err = r.baseApp.GfBsDB().GetGvgByBucketAndLvgID(common.BigToHash(math.NewUint(req.BucketId).BigInt()), req.LvgId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get global virtual group by lvg id and bucket id", "error", err)
		return nil, err
	}

	if gvg != nil {
		res = &virtual_types.GlobalVirtualGroup{
			Id:                    gvg.GlobalVirtualGroupId,
			FamilyId:              gvg.FamilyId,
			PrimarySpId:           gvg.PrimarySpId,
			SecondarySpIds:        gvg.SecondarySpIds,
			StoredSize:            gvg.StoredSize,
			VirtualPaymentAddress: gvg.VirtualPaymentAddress.String(),
			TotalDeposit:          math.NewIntFromBigInt(gvg.TotalDeposit.Raw()),
		}
	}

	resp = &types.GfSpGetGlobalVirtualGroupResponse{Gvg: res}
	log.CtxInfow(ctx, "succeed to get global virtual group by lvg id and bucket id", "request", req, "response", resp)
	return resp, nil
}

// bucketMigration is a migration of a bucket with the event that ended it: complete, cancel or reject. While the
// migration is active, all three are nil.
type bucketMigration struct {
	event    *model.EventMigrationBucket
	complete *model.EventCompleteMigrationBucket
	cancel   *model.EventCancelMigrationBucket
	reject   *model.EventRejectMigrateBucket
	endedAt  int64
	// firstEnd is the first block whose events can end the migration, 0 if it is not known yet
	firstEnd int64
}

func (m *bucketMigration) ended() bool {
	return m.complete != nil || m.cancel != nil || m.reject != nil
}

// latestBucketMigrations returns the latest migration of each bucket in events, with the first event from it on that
// ended a migration of the bucket. The later ones belong to other migrations, which can go to other SPs. When several
// of these events are in one block, a complete event of the SP that the migration goes to counts first, then a cancel
// event, then a reject event, and then a complete event of another SP.
func (r *MetadataModular) latestBucketMigrations(ctx context.Context, events []*model.EventMigrationBucket, completeEvents []*model.EventCompleteMigrationBucket,
	cancelEvents []*model.EventCancelMigrationBucket, rejectEvents []*model.EventRejectMigrateBucket,
) ([]*bucketMigration, error) {
	latest := make(map[common.Hash]*bucketMigration)
	migrations := make([]*bucketMigration, 0)
	for _, e := range events {
		m := latest[e.BucketID]
		if m == nil {
			m = &bucketMigration{event: e}
			latest[e.BucketID] = m
			migrations = append(migrations, m)
		}
		if e.CreateAt > m.event.CreateAt || (e.CreateAt == m.event.CreateAt && e.ID > m.event.ID) {
			m.event = e
		}
	}

	// completed reports whether the complete event of m is one of the SP that m goes to, by its operator address on the
	// chain
	completed := func(m *bucketMigration) (bool, error) {
		sp, err := r.baseApp.Consensus().QuerySPByID(ctx, m.event.DstPrimarySpId)
		if err != nil {
			return false, err
		}
		return common.HexToAddress(sp.GetOperatorAddress()) == m.complete.Operator, nil
	}

	// end sets the event at block as the end of the latest migration of the bucket, if it is the first one that can be
	end := func(bucketID common.Hash, block int64, set func(m *bucketMigration)) error {
		m := latest[bucketID]
		if m == nil || block < m.event.CreateAt || (m.ended() && block > m.endedAt) {
			return nil
		}
		if m.ended() && block == m.endedAt {
			if m.complete == nil {
				return nil
			}
			if own, err := completed(m); err != nil || own {
				return err
			}
		}
		if block == m.event.CreateAt && m.firstEnd == 0 {
			// a migration that is still active after its first block started after the events that ended one there
			active, err := r.baseApp.GfBsDB().GetActiveBucketMigrationAt(bucketID, block)
			if err != nil {
				return err
			}
			m.firstEnd = block
			if active != nil && active.ID == m.event.ID {
				m.firstEnd++
			}
		}
		if block < m.firstEnd {
			return nil
		}
		m.complete, m.cancel, m.reject, m.endedAt = nil, nil, nil, block
		set(m)
		return nil
	}
	for _, e := range completeEvents {
		if err := end(e.BucketID, e.CreateAt, func(m *bucketMigration) { m.complete = e }); err != nil {
			return nil, err
		}
	}
	for _, e := range cancelEvents {
		if err := end(e.BucketID, e.CreateAt, func(m *bucketMigration) { m.cancel = e }); err != nil {
			return nil, err
		}
	}
	for _, e := range rejectEvents {
		if err := end(e.BucketID, e.CreateAt, func(m *bucketMigration) { m.reject = e }); err != nil {
			return nil, err
		}
	}
	return migrations, nil
}

// GfSpListMigrateBucketEvents lists the latest migration of each bucket to an SP. A migration that was cancelled or
// rejected is listed with that event, also when the bucket has migrated to another SP since. One that is complete is
// not listed.
func (r *MetadataModular) GfSpListMigrateBucketEvents(ctx context.Context, req *types.GfSpListMigrateBucketEventsRequest) (resp *types.GfSpListMigrateBucketEventsResponse, err error) {
	var (
		events         []*model.EventMigrationBucket
		completeEvents []*model.EventCompleteMigrationBucket
		cancelEvents   []*model.EventCancelMigrationBucket
		rejectEvents   []*model.EventRejectMigrateBucket
		res            []*types.ListMigrateBucketEvents
		filters        []func(*gorm.DB) *gorm.DB
		latestBlock    uint64
	)

	ctx = log.Context(ctx, req)
	latestBlock, err = r.baseApp.GfBsDB().GetLatestBlockNumber()
	if err != nil {
		log.CtxErrorw(ctx, "failed to list migrate bucket events", "error", err)
		return nil, err
	}
	if latestBlock < req.BlockId {
		log.CtxError(ctx, "failed to list migrate bucket events due to request block id exceed current block syncer block height")
		return nil, ErrExceedBlockHeight
	}
	log.Debugw("GfSpListMigrateBucketEvents", "sp-id", req.SpId, "block-id", req.BlockId)
	lastBlock := req.BlockId
	if req.UntilLatest {
		lastBlock = latestBlock
	}
	filters = append(filters, model.CreateAtFilter(int64(lastBlock)))
	events, completeEvents, cancelEvents, rejectEvents, err = r.baseApp.GfBsDB().ListMigrateBucketEvents(req.SpId, filters...)
	if err != nil {
		log.CtxErrorw(ctx, "failed to list migrate bucket events", "error", err)
		return nil, err
	}

	migrations, err := r.latestBucketMigrations(ctx, events, completeEvents, cancelEvents, rejectEvents)
	if err != nil {
		log.CtxErrorw(ctx, "failed to find the ends of the bucket migrations", "error", err)
		return nil, err
	}
	res = make([]*types.ListMigrateBucketEvents, 0)
	for _, migration := range migrations {
		if migration.complete != nil {
			continue
		}
		listed := &types.ListMigrateBucketEvents{Event: &storage_types.EventMigrationBucket{
			Operator:       migration.event.Operator.String(),
			BucketName:     migration.event.BucketName,
			BucketId:       math.NewUintFromBigInt(migration.event.BucketID.Big()),
			DstPrimarySpId: migration.event.DstPrimarySpId,
		}, BlockId: uint64(migration.event.CreateAt)}
		if cancel := migration.cancel; cancel != nil {
			listed.CancelEvent = &storage_types.EventCancelMigrationBucket{
				Operator:   cancel.Operator.String(),
				BucketName: cancel.BucketName,
				BucketId:   math.NewUintFromBigInt(cancel.BucketID.Big()),
			}
		}
		if reject := migration.reject; reject != nil {
			listed.RejectEvent = &storage_types.EventRejectMigrateBucket{
				Operator:   reject.Operator.String(),
				BucketName: reject.BucketName,
				BucketId:   math.NewUintFromBigInt(reject.BucketID.Big()),
			}
		}
		res = append(res, listed)
	}

	resp = &types.GfSpListMigrateBucketEventsResponse{Events: res, LastBlockId: lastBlock}
	log.CtxInfow(ctx, "succeed to list migrate bucket events", "request", req, "response", resp)
	return resp, nil
}

// GfSpListCompleteMigrationBucketEvents list migrate bucket events, sp_id should be src sp id
func (r *MetadataModular) GfSpListCompleteMigrationBucketEvents(ctx context.Context, req *types.GfSpListCompleteMigrationBucketEventsRequest) (resp *types.GfSpListCompleteMigrationBucketEventsResponse, err error) {
	var (
		completeEvents    []*model.EventCompleteMigrationBucket
		spCompleteEvent   *storage_types.EventCompleteMigrationBucket
		completeEventsMap map[common.Hash]*model.EventCompleteMigrationBucket
		res               []*storage_types.EventCompleteMigrationBucket
		filters           []func(*gorm.DB) *gorm.DB
		latestBlock       uint64
	)

	ctx = log.Context(ctx, req)
	if latestBlock, err = r.baseApp.GfBsDB().GetLatestBlockNumber(); err != nil {
		log.CtxErrorw(ctx, "failed to list migrate bucket events", "error", err)
		return nil, err
	}
	if latestBlock < req.BlockId {
		// log.CtxError(ctx, "failed to list migrate bucket events due to request block id exceed current block syncer block height")
		return nil, ErrExceedBlockHeight
	}
	log.Debugw("GfSpListCompleteMigrationBucketEvents", "src_sp_id", req.SrcSpId, "block_id", req.BlockId)
	lastBlock := req.BlockId
	if req.UntilLatest {
		lastBlock = latestBlock
	}
	filters = append(filters, model.CreateAtRangeFilter(int64(req.BlockId), int64(lastBlock)))
	if completeEvents, err = r.baseApp.GfBsDB().ListCompleteMigrationBucket(req.SrcSpId, filters...); err != nil {
		log.CtxErrorw(ctx, "failed to list complete migrate bucket events", "error", err)
		return nil, err
	}

	completeEventsMap = make(map[common.Hash]*model.EventCompleteMigrationBucket)
	for _, e := range completeEvents {
		completeEventsMap[e.BucketID] = e
	}

	res = make([]*storage_types.EventCompleteMigrationBucket, 0)
	blocks := make([]uint64, 0, len(completeEvents))

	for _, e := range completeEvents {
		blocks = append(blocks, uint64(e.CreateAt))
		spCompleteEvent = &storage_types.EventCompleteMigrationBucket{
			Operator:                   e.Operator.String(),
			BucketName:                 e.BucketName,
			BucketId:                   math.NewUintFromBigInt(e.BucketID.Big()),
			GlobalVirtualGroupFamilyId: e.GlobalVirtualGroupFamilyId,
		}
		res = append(res, spCompleteEvent)
	}

	resp = &types.GfSpListCompleteMigrationBucketEventsResponse{CompleteEvents: res, LastBlockId: lastBlock, CompleteBlocks: blocks}
	log.CtxInfow(ctx, "succeed to list complete migrate bucket events", "request", req, "response", resp)
	return resp, nil
}

// GfSpListSwapOutEvents list swap out events
func (r *MetadataModular) GfSpListSwapOutEvents(ctx context.Context, req *types.GfSpListSwapOutEventsRequest) (resp *types.GfSpListSwapOutEventsResponse, err error) {
	var (
		events            []*model.EventSwapOut
		completeEvents    []*model.EventCompleteSwapOut
		cancelEvents      []*model.EventCancelSwapOut
		spEvent           *virtual_types.EventSwapOut
		spCompleteEvent   *virtual_types.EventCompleteSwapOut
		spCancelEvent     *virtual_types.EventCancelSwapOut
		eventsMap         map[string]*model.EventSwapOut
		completeEventsMap map[string]*model.EventCompleteSwapOut
		cancelEventsMap   map[string]*model.EventCancelSwapOut
		res               []*types.ListSwapOutEvents
		idx               string
		latestBlock       uint64
	)

	ctx = log.Context(ctx, req)
	latestBlock, err = r.baseApp.GfBsDB().GetLatestBlockNumber()
	if err != nil {
		log.CtxErrorw(ctx, "failed to list migrate swap out events", "error", err)
		return nil, err
	}
	if latestBlock < req.BlockId {
		log.CtxError(ctx, "failed to list migrate swap out events due to request block id exceed current block syncer block height")
		return nil, ErrExceedBlockHeight
	}
	log.Debugw("GfSpListSwapOutEvents", "sp-id", req.SpId, "block-id", req.BlockId)
	lastBlock := req.BlockId
	if req.UntilLatest {
		lastBlock = latestBlock
	}
	events, completeEvents, cancelEvents, err = r.baseApp.GfBsDB().ListSwapOutEvents(lastBlock, req.SpId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to list migrate swap out events", "error", err)
		return nil, err
	}

	blocks := make(map[string]swapOutBlocks)
	eventsMap = make(map[string]*model.EventSwapOut)
	for _, e := range events {
		idx = model.CreateSwapOutIdx(e.GlobalVirtualGroupFamilyId, e.StorageProviderId, e.GlobalVirtualGroupIds)
		eventsMap[idx] = e
		if blocks[idx] == nil {
			blocks[idx] = swapOutBlocks{}
		}
		blocks[idx][e.CreateAt]++
	}

	completeEventsMap = make(map[string]*model.EventCompleteSwapOut)
	for _, e := range completeEvents {
		idx = model.CreateSwapOutIdx(e.GlobalVirtualGroupFamilyId, e.SrcStorageProviderId, e.GlobalVirtualGroupIds)
		completeEventsMap[idx] = e
		if blocks[idx] != nil {
			blocks[idx][e.CreateAt]--
		}
	}

	cancelEventsMap = make(map[string]*model.EventCancelSwapOut)
	for _, e := range cancelEvents {
		idx = model.CreateSwapOutIdx(e.GlobalVirtualGroupFamilyId, e.StorageProviderId, e.GlobalVirtualGroupIds)
		cancelEventsMap[idx] = e
		if blocks[idx] != nil {
			blocks[idx][e.CreateAt]--
		}
	}

	res = make([]*types.ListSwapOutEvents, 0)
	for _, event := range eventsMap {
		idx = model.CreateSwapOutIdx(event.GlobalVirtualGroupFamilyId, event.StorageProviderId, event.GlobalVirtualGroupIds)
		complete := completeEventsMap[idx]
		cancel := cancelEventsMap[idx]
		spCompleteEvent = nil
		spCancelEvent = nil
		spEvent = &virtual_types.EventSwapOut{
			StorageProviderId:          event.StorageProviderId,
			GlobalVirtualGroupFamilyId: event.GlobalVirtualGroupFamilyId,
			GlobalVirtualGroupIds:      event.GlobalVirtualGroupIds,
			SuccessorSpId:              event.SuccessorSpId,
		}
		open := blocks[idx].open()
		if complete != nil && complete.CreateAt >= event.CreateAt && !open {
			spCompleteEvent = &virtual_types.EventCompleteSwapOut{
				StorageProviderId:          complete.StorageProviderId,
				SrcStorageProviderId:       complete.SrcStorageProviderId,
				GlobalVirtualGroupFamilyId: complete.GlobalVirtualGroupFamilyId,
				GlobalVirtualGroupIds:      complete.GlobalVirtualGroupIds,
			}
		}
		if cancel != nil && cancel.CreateAt >= event.CreateAt && spCompleteEvent == nil && !open {
			spCancelEvent = &virtual_types.EventCancelSwapOut{
				StorageProviderId:          cancel.StorageProviderId,
				GlobalVirtualGroupFamilyId: cancel.GlobalVirtualGroupFamilyId,
				GlobalVirtualGroupIds:      cancel.GlobalVirtualGroupIds,
				SuccessorSpId:              cancel.SuccessorSpId,
			}
		}
		res = append(res, &types.ListSwapOutEvents{
			Events:         spEvent,
			CompleteEvents: spCompleteEvent,
			CancelEvents:   spCancelEvent,
		})
	}

	resp = &types.GfSpListSwapOutEventsResponse{Events: res}
	log.CtxInfow(ctx, "succeed to list migrate swap out events", "request", req, "response", resp)
	return resp, nil
}

// GfSpListGlobalVirtualGroupsBySecondarySP list global virtual group by secondary sp id
func (r *MetadataModular) GfSpListGlobalVirtualGroupsBySecondarySP(ctx context.Context, req *types.GfSpListGlobalVirtualGroupsBySecondarySPRequest) (resp *types.GfSpListGlobalVirtualGroupsBySecondarySPResponse, err error) {
	var (
		groups []*model.GlobalVirtualGroup
		res    []*virtual_types.GlobalVirtualGroup
	)

	ctx = log.Context(ctx, req)
	log.Debugw("GfSpListGlobalVirtualGroupsBySecondarySP", "sp-id", req.SpId)
	groups, err = r.baseApp.GfBsDB().ListGvgBySecondarySpID(req.SpId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get global virtual group by lvg id and bucket id", "error", err)
		return nil, err
	}

	res = make([]*virtual_types.GlobalVirtualGroup, len(groups))
	for i, gvg := range groups {
		res[i] = &virtual_types.GlobalVirtualGroup{
			Id:                    gvg.GlobalVirtualGroupId,
			FamilyId:              gvg.FamilyId,
			PrimarySpId:           gvg.PrimarySpId,
			SecondarySpIds:        gvg.SecondarySpIds,
			StoredSize:            gvg.StoredSize,
			VirtualPaymentAddress: gvg.VirtualPaymentAddress.String(),
			TotalDeposit:          math.NewIntFromBigInt(gvg.TotalDeposit.Raw()),
		}
	}

	resp = &types.GfSpListGlobalVirtualGroupsBySecondarySPResponse{Groups: res}
	log.CtxInfow(ctx, "succeed to get global virtual group by secondary sp id", "request", req, "response", resp)
	return resp, nil
}

// GfSpListGlobalVirtualGroupsByBucket list global virtual group by bucket id
func (r *MetadataModular) GfSpListGlobalVirtualGroupsByBucket(ctx context.Context, req *types.GfSpListGlobalVirtualGroupsByBucketRequest) (resp *types.GfSpListGlobalVirtualGroupsByBucketResponse, err error) {
	var (
		groups []*model.GlobalVirtualGroup
		res    []*virtual_types.GlobalVirtualGroup
	)

	ctx = log.Context(ctx, req)
	log.Debugw("GfSpListGlobalVirtualGroupsByBucket", "bucket-id", req.BucketId)
	groups, err = r.baseApp.GfBsDB().ListGvgByBucketID(common.BigToHash(math.NewUint(req.BucketId).BigInt()))
	if err != nil {
		log.CtxErrorw(ctx, "failed to list global virtual group by bucket id", "error", err)
		return nil, err
	}

	res = make([]*virtual_types.GlobalVirtualGroup, len(groups))
	for i, gvg := range groups {
		res[i] = &virtual_types.GlobalVirtualGroup{
			Id:                    gvg.GlobalVirtualGroupId,
			FamilyId:              gvg.FamilyId,
			PrimarySpId:           gvg.PrimarySpId,
			SecondarySpIds:        gvg.SecondarySpIds,
			StoredSize:            gvg.StoredSize,
			VirtualPaymentAddress: gvg.VirtualPaymentAddress.String(),
			TotalDeposit:          math.NewIntFromBigInt(gvg.TotalDeposit.Raw()),
		}
	}

	resp = &types.GfSpListGlobalVirtualGroupsByBucketResponse{Groups: res}
	log.CtxInfow(ctx, "succeed to list global virtual group by bucket id", "request", req, "response", resp)
	return resp, nil
}

// GfSpListSpExitEvents list migrate sp exit events
func (r *MetadataModular) GfSpListSpExitEvents(ctx context.Context, req *types.GfSpListSpExitEventsRequest) (resp *types.GfSpListSpExitEventsResponse, err error) {
	var (
		event           *model.EventStorageProviderExit
		completeEvent   *model.EventCompleteStorageProviderExit
		spEvent         *virtual_types.EventStorageProviderExit
		spCompleteEvent *virtual_types.EventCompleteStorageProviderExit
		latestBlock     uint64
	)
	ctx = log.Context(ctx, req)
	latestBlock, err = r.baseApp.GfBsDB().GetLatestBlockNumber()
	if err != nil {
		log.CtxErrorw(ctx, "failed to list sp exit events", "error", err)
		return nil, err
	}
	if latestBlock < req.BlockId {
		log.CtxError(ctx, "failed to list sp exit events due to request block id exceed current block syncer block height")
		return nil, ErrExceedBlockHeight
	}

	lastBlock := req.BlockId
	if req.UntilLatest {
		lastBlock = latestBlock
	}
	event, completeEvent, err = r.baseApp.GfBsDB().ListSpExitEvents(lastBlock, req.SpId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to list sp exit events", "error", err)
		return nil, err
	}

	if event != nil {
		spEvent = &virtual_types.EventStorageProviderExit{
			StorageProviderId: event.StorageProviderId,
			OperatorAddress:   event.OperatorAddress.String(),
		}
	}

	if completeEvent != nil {
		spCompleteEvent = &virtual_types.EventCompleteStorageProviderExit{
			StorageProviderId: completeEvent.StorageProviderId,
			OperatorAddress:   completeEvent.OperatorAddress.String(),
			TotalDeposit:      math.NewIntFromBigInt(completeEvent.TotalDeposit.Raw()),
		}
	}

	resp = &types.GfSpListSpExitEventsResponse{Events: &types.ListSpExitEvents{
		Event:         spEvent,
		CompleteEvent: spCompleteEvent,
	}, LastBlockId: lastBlock}
	log.CtxInfow(ctx, "succeed to list sp exit events", "request", req, "response", resp)
	return resp, nil
}

// GfSpGetSPMigratingBucketNumber get the latest active migrating bucket by specific sp
func (r *MetadataModular) GfSpGetSPMigratingBucketNumber(ctx context.Context, req *types.GfSpGetSPMigratingBucketNumberRequest) (resp *types.GfSpGetSPMigratingBucketNumberResponse, err error) {
	var count uint64

	ctx = log.Context(ctx, req)

	events, completeEvents, cancelEvents, rejectEvents, err := r.baseApp.GfBsDB().ListMigrateBucketEvents(req.SpId)
	if err != nil {
		log.CtxErrorw(ctx, "failed to list migrate bucket events", "error", err)
		return nil, err
	}

	migrations, err := r.latestBucketMigrations(ctx, events, completeEvents, cancelEvents, rejectEvents)
	if err != nil {
		log.CtxErrorw(ctx, "failed to find the ends of the bucket migrations", "error", err)
		return nil, err
	}
	for _, migration := range migrations {
		if !migration.ended() {
			count++
		}
	}

	resp = &types.GfSpGetSPMigratingBucketNumberResponse{Count: count}
	log.CtxInfow(ctx, "succeed to get the latest active migrating bucket by specific sp", "request", req, "response", resp)
	return resp, nil
}
