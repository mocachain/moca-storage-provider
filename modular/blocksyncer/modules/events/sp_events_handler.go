package events

import (
	"context"
	"errors"

	abci "github.com/cometbft/cometbft/abci/types"
	tmctypes "github.com/cometbft/cometbft/rpc/core/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/log"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	vgtypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

var (
	EventMigrationBucket         = proto.MessageName(&storagetypes.EventMigrationBucket{})
	EventCompleteMigrationBucket = proto.MessageName(&storagetypes.EventCompleteMigrationBucket{})
	EventCancelMigrationBucket   = proto.MessageName(&storagetypes.EventCancelMigrationBucket{})
	EventRejectMigrateBucket     = proto.MessageName(&storagetypes.EventRejectMigrateBucket{})

	EventSwapOut         = proto.MessageName(&vgtypes.EventSwapOut{})
	EventCompleteSwapOut = proto.MessageName(&vgtypes.EventCompleteSwapOut{})
	EventCancelSwapOut   = proto.MessageName(&vgtypes.EventCancelSwapOut{})

	EventSpExit         = proto.MessageName(&vgtypes.EventStorageProviderExit{})
	EventCompleteSpExit = proto.MessageName(&vgtypes.EventCompleteStorageProviderExit{})
)

var SpExitEvents = map[string]bool{
	EventMigrationBucket:         true,
	EventCompleteMigrationBucket: true,
	EventCancelMigrationBucket:   true,
	EventSwapOut:                 true,
	EventCompleteSwapOut:         true,
	EventCancelSwapOut:           true,
	EventSpExit:                  true,
	EventCompleteSpExit:          true,
	EventRejectMigrateBucket:     true,
}

func (m *Module) ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (database.SQLStatements, error) {
	if !SpExitEvents[event.Type] {
		return nil, nil
	}

	typedEvent, err := sdk.ParseTypedEvent(abci.Event(event))
	if err != nil {
		log.Errorw("parse typed events error", "module", m.Name(), "event", event, "err", err)
		return nil, err
	}

	log.Debugw("HandleEvent", "event", event)
	switch event.Type {
	case EventMigrationBucket:
		migrationBucket, ok := typedEvent.(*storagetypes.EventMigrationBucket)
		if !ok {
			log.Errorw("type assert error", "type", "EventMigrationBucket", "event", typedEvent)
			return nil, errors.New("migration bucket event assert error")
		}
		log.Debugw("HandleEvent EventMigrationBucket", "migrationBucket", migrationBucket)
		return m.handleMigrationBucket(ctx, block, txHash, migrationBucket), nil
	case EventSwapOut:
		swapOut, ok := typedEvent.(*vgtypes.EventSwapOut)
		if !ok {
			log.Errorw("type assert error", "type", "EventSwapOut", "event", typedEvent)
			return nil, errors.New("swap out event assert error")
		}
		return m.handleSwapOut(ctx, block, txHash, swapOut), nil
	case EventCompleteMigrationBucket:
		migrationBucket, ok := typedEvent.(*storagetypes.EventCompleteMigrationBucket)
		if !ok {
			log.Errorw("type assert error", "type", "EventCompleteMigrationBucket", "event", typedEvent)
			return nil, errors.New("migration bucket complete event assert error")
		}
		return m.handleCompleteMigrationBucket(ctx, block, txHash, migrationBucket), nil
	case EventSpExit:
		storageProviderExit, ok := typedEvent.(*vgtypes.EventStorageProviderExit)
		if !ok {
			log.Errorw("type assert error", "type", "EventStorageProviderExit", "event", typedEvent)
			return nil, errors.New("storage provider Exit event assert error")
		}
		return m.handleStorageProviderExit(ctx, block, txHash, storageProviderExit), nil
	case EventCompleteSpExit:
		completeStorageProviderExit, ok := typedEvent.(*vgtypes.EventCompleteStorageProviderExit)
		if !ok {
			log.Errorw("type assert error", "type", "EventCompleteStorageProviderExit", "event", typedEvent)
			return nil, errors.New("complete storage provider Exit event assert error")
		}
		return m.handleCompleteStorageProviderExit(ctx, block, txHash, completeStorageProviderExit), nil
	case EventCancelMigrationBucket:
		cancelMigrationBucket, ok := typedEvent.(*storagetypes.EventCancelMigrationBucket)
		if !ok {
			log.Errorw("type assert error", "type", "EventCancelMigrationBucket", "event", typedEvent)
			return nil, errors.New("cancel Migration Bucket event assert error")
		}
		return m.handleCancelMigrationBucket(ctx, block, txHash, cancelMigrationBucket), nil
	case EventCancelSwapOut:
		cancelSwapOut, ok := typedEvent.(*vgtypes.EventCancelSwapOut)
		if !ok {
			log.Errorw("type assert error", "type", "EventCancelSwapOut", "event", typedEvent)
			return nil, errors.New("cancel swap out event assert error")
		}
		return m.handleCancelSwapOut(ctx, block, txHash, cancelSwapOut), nil
	case EventCompleteSwapOut:
		completeSwapOut, ok := typedEvent.(*vgtypes.EventCompleteSwapOut)
		if !ok {
			log.Errorw("type assert error", "type", "EventCompleteSwapOut", "event", typedEvent)
			return nil, errors.New("complete swap out event assert error")
		}
		return m.handleCompleteSwapOut(ctx, block, txHash, completeSwapOut), nil
	case EventRejectMigrateBucket:
		rejectMigrationBucket, ok := typedEvent.(*storagetypes.EventRejectMigrateBucket)
		if !ok {
			log.Errorw("type assert error", "type", "EventRejectMigrationBucket", "event", typedEvent)
			return nil, errors.New("reject migration bucket event assert error")
		}
		return m.handleRejectMigrateBucket(ctx, block, txHash, rejectMigrationBucket), nil
	default:
		return nil, nil
	}
}

func (m *Module) handleMigrationBucket(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, migrationBucket *storagetypes.EventMigrationBucket) database.SQLStatements {
	eventMigrateBucketItem := &bsdb.EventMigrationBucket{
		BucketID:       common.BigToHash(migrationBucket.BucketId.BigInt()),
		Operator:       common.HexToAddress(migrationBucket.Operator),
		BucketName:     migrationBucket.BucketName,
		DstPrimarySpId: migrationBucket.DstPrimarySpId,
		Status:         migrationBucket.Status.String(),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventMigrationBucket(ctx, eventMigrateBucketItem))
}

func (m *Module) handleCompleteMigrationBucket(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, completeMigrationBucket *storagetypes.EventCompleteMigrationBucket) database.SQLStatements {
	eventCompleteMigrateBucketItem := &bsdb.EventCompleteMigrationBucket{
		BucketID:                   common.BigToHash(completeMigrationBucket.BucketId.BigInt()),
		Operator:                   common.HexToAddress(completeMigrationBucket.Operator),
		BucketName:                 completeMigrationBucket.BucketName,
		GlobalVirtualGroupFamilyId: completeMigrationBucket.GlobalVirtualGroupFamilyId,
		SrcPrimarySpId:             completeMigrationBucket.SrcPrimarySpId,
		Status:                     completeMigrationBucket.Status.String(),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventCompleteMigrationBucket(ctx, eventCompleteMigrateBucketItem))
}

func (m *Module) handleSwapOut(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, swapOut *vgtypes.EventSwapOut) database.SQLStatements {
	eventSwapOut := &bsdb.EventSwapOut{
		StorageProviderId:          swapOut.StorageProviderId,
		GlobalVirtualGroupFamilyId: swapOut.GlobalVirtualGroupFamilyId,
		GlobalVirtualGroupIds:      swapOut.GlobalVirtualGroupIds,
		SuccessorSpId:              swapOut.SuccessorSpId,

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventSwapOut(ctx, eventSwapOut))
}

func (m *Module) handleCancelSwapOut(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, cancelSwapOut *vgtypes.EventCancelSwapOut) database.SQLStatements {
	eventCancelSwapOut := &bsdb.EventCancelSwapOut{
		StorageProviderId:          cancelSwapOut.StorageProviderId,
		GlobalVirtualGroupFamilyId: cancelSwapOut.GlobalVirtualGroupFamilyId,
		GlobalVirtualGroupIds:      cancelSwapOut.GlobalVirtualGroupIds,
		SuccessorSpId:              cancelSwapOut.SuccessorSpId,

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventCancelSwapOut(ctx, eventCancelSwapOut))
}

func (m *Module) handleCompleteSwapOut(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, completeSwapOut *vgtypes.EventCompleteSwapOut) database.SQLStatements {
	eventCompleteSwapOut := &bsdb.EventCompleteSwapOut{
		StorageProviderId:          completeSwapOut.StorageProviderId,
		SrcStorageProviderId:       completeSwapOut.SrcStorageProviderId,
		GlobalVirtualGroupFamilyId: completeSwapOut.GlobalVirtualGroupFamilyId,
		GlobalVirtualGroupIds:      completeSwapOut.GlobalVirtualGroupIds,

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventCompleteSwapOut(ctx, eventCompleteSwapOut))
}

func (m *Module) handleStorageProviderExit(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, storageProviderExit *vgtypes.EventStorageProviderExit) database.SQLStatements {
	eventSPExit := &bsdb.EventStorageProviderExit{
		StorageProviderId: storageProviderExit.StorageProviderId,
		OperatorAddress:   common.HexToAddress(storageProviderExit.OperatorAddress),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventSPExit(ctx, eventSPExit))
}

func (m *Module) handleCompleteStorageProviderExit(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, completeStorageProviderExit *vgtypes.EventCompleteStorageProviderExit) database.SQLStatements {
	eventSPCompleteExit := &bsdb.EventCompleteStorageProviderExit{
		StorageProviderId: completeStorageProviderExit.StorageProviderId,
		OperatorAddress:   common.HexToAddress(completeStorageProviderExit.OperatorAddress),
		TotalDeposit:      (*common.Big)(completeStorageProviderExit.TotalDeposit.BigInt()),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventSPCompleteExit(ctx, eventSPCompleteExit))
}

func (m *Module) handleCancelMigrationBucket(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, cancelMigrationBucket *storagetypes.EventCancelMigrationBucket) database.SQLStatements {
	eventCancelMigrationBucket := &bsdb.EventCancelMigrationBucket{
		BucketID:   common.BigToHash(cancelMigrationBucket.BucketId.BigInt()),
		Operator:   common.HexToAddress(cancelMigrationBucket.Operator),
		BucketName: cancelMigrationBucket.BucketName,
		Status:     cancelMigrationBucket.Status.String(),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventCancelMigrationBucket(ctx, eventCancelMigrationBucket))
}

func (m *Module) handleRejectMigrateBucket(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, migrationBucket *storagetypes.EventRejectMigrateBucket) database.SQLStatements {
	eventRejectMigrateBucketItem := &bsdb.EventRejectMigrateBucket{
		BucketID:   common.BigToHash(migrationBucket.BucketId.BigInt()),
		Operator:   common.HexToAddress(migrationBucket.Operator),
		BucketName: migrationBucket.BucketName,
		Status:     migrationBucket.Status.String(),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.SaveEventRejectMigrationBucket(ctx, eventRejectMigrateBucketItem))
}
