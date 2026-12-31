package object

import (
	"context"
	"errors"

	abci "github.com/cometbft/cometbft/abci/types"
	tmctypes "github.com/cometbft/cometbft/rpc/core/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/log"
	"github.com/forbole/juno/v4/models"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	blockcommon "github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/common"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

var (
	EventCreateObject               = proto.MessageName(&storagetypes.EventCreateObject{})
	EventCancelCreateObject         = proto.MessageName(&storagetypes.EventCancelCreateObject{})
	EventSealObject                 = proto.MessageName(&storagetypes.EventSealObject{})
	EventCopyObject                 = proto.MessageName(&storagetypes.EventCopyObject{})
	EventDeleteObject               = proto.MessageName(&storagetypes.EventDeleteObject{})
	EventRejectSealObject           = proto.MessageName(&storagetypes.EventRejectSealObject{})
	EventDiscontinueObject          = proto.MessageName(&storagetypes.EventDiscontinueObject{})
	EventUpdateObjectInfo           = proto.MessageName(&storagetypes.EventUpdateObjectInfo{})
	EventUpdateObjectContent        = proto.MessageName(&storagetypes.EventUpdateObjectContent{})
	EventUpdateObjectContentSuccess = proto.MessageName(&storagetypes.EventUpdateObjectContentSuccess{})
	EventCancelUpdateObjectContent  = proto.MessageName(&storagetypes.EventCancelUpdateObjectContent{})
	EventMirrorObject               = proto.MessageName(&storagetypes.EventMirrorObject{})
	EventMirrorObjectResult         = proto.MessageName(&storagetypes.EventMirrorObjectResult{})
)

var ObjectEvents = map[string]bool{
	EventCreateObject:               true,
	EventCancelCreateObject:         true,
	EventSealObject:                 true,
	EventCopyObject:                 true,
	EventDeleteObject:               true,
	EventRejectSealObject:           true,
	EventDiscontinueObject:          true,
	EventUpdateObjectInfo:           true,
	EventUpdateObjectContent:        true,
	EventUpdateObjectContentSuccess: true,
	EventCancelUpdateObjectContent:  true,
	EventMirrorObject:               true,
	EventMirrorObjectResult:         true,
}

var (
	// endedUpdateColumns are the columns that the end of a content update writes.
	endedUpdateColumns = []string{"operator", "update_at", "update_tx_hash", "update_time", "is_updating"}
	// sealedUpdateColumns are the columns that a content update writes when the object has its new content.
	sealedUpdateColumns = append([]string{"content_updated_time", "updater", "payload_size", "checksums", "version"}, endedUpdateColumns...)
)

func (m *Module) ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (database.SQLStatements, error) {
	if !ObjectEvents[event.Type] {
		return nil, nil
	}

	typedEvent, err := sdk.ParseTypedEvent(abci.Event(event))
	if err != nil {
		log.Errorw("parse typed events error", "module", m.Name(), "event", event, "err", err)
		return nil, err
	}

	switch event.Type {
	case EventCreateObject:
		createObject, ok := typedEvent.(*storagetypes.EventCreateObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventCreateObject", "event", typedEvent)
			return nil, errors.New("create object event assert error")
		}
		return m.handleCreateObject(ctx, block, txHash, createObject), nil
	case EventCancelCreateObject:
		cancelCreateObject, ok := typedEvent.(*storagetypes.EventCancelCreateObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventCancelCreateObject", "event", typedEvent)
			return nil, errors.New("cancel create object event assert error")
		}
		return m.handleCancelCreateObject(ctx, block, txHash, cancelCreateObject), nil
	case EventSealObject:
		sealObject, ok := typedEvent.(*storagetypes.EventSealObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventSealObject", "event", typedEvent)
			return nil, errors.New("seal object event assert error")
		}
		return m.handleSealObject(ctx, block, txHash, sealObject), nil
	case EventCopyObject:
		copyObject, ok := typedEvent.(*storagetypes.EventCopyObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventCopyObject", "event", typedEvent)
			return nil, errors.New("copy object event assert error")
		}
		return m.handleCopyObject(ctx, block, txHash, copyObject), nil
	case EventDeleteObject:
		deleteObject, ok := typedEvent.(*storagetypes.EventDeleteObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventDeleteObject", "event", typedEvent)
			return nil, errors.New("delete object event assert error")
		}
		return m.handleDeleteObject(ctx, block, txHash, deleteObject), nil
	case EventRejectSealObject:
		rejectSealObject, ok := typedEvent.(*storagetypes.EventRejectSealObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventRejectSealObject", "event", typedEvent)
			return nil, errors.New("reject seal object event assert error")
		}
		return m.handleRejectSealObject(ctx, block, txHash, rejectSealObject), nil
	case EventDiscontinueObject:
		discontinueObject, ok := typedEvent.(*storagetypes.EventDiscontinueObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventDiscontinueObject", "event", typedEvent)
			return nil, errors.New("discontinue object event assert error")
		}
		return m.handleEventDiscontinueObject(ctx, block, txHash, discontinueObject), nil
	case EventUpdateObjectInfo:
		updateObjectInfo, ok := typedEvent.(*storagetypes.EventUpdateObjectInfo)
		if !ok {
			log.Errorw("type assert error", "type", "EventUpdateObjectInfo", "event", typedEvent)
			return nil, errors.New("update object event assert error")
		}
		return m.handleUpdateObjectInfo(ctx, block, txHash, updateObjectInfo), nil
	case EventUpdateObjectContent:
		updateObjectContent, ok := typedEvent.(*storagetypes.EventUpdateObjectContent)
		if !ok {
			log.Errorw("type assert error", "type", "EventUpdateObjectContent", "event", typedEvent)
			return nil, errors.New("update object event assert error")
		}
		return m.handleUpdateObjectContent(ctx, block, txHash, updateObjectContent)
	case EventUpdateObjectContentSuccess:
		updateObjectContent, ok := typedEvent.(*storagetypes.EventUpdateObjectContentSuccess)
		if !ok {
			log.Errorw("type assert error", "type", "EventUpdateObjectContentSuccess", "event", typedEvent)
			return nil, errors.New("update object success event assert error")
		}
		return m.handleUpdateObjectContentSuccess(ctx, block, txHash, updateObjectContent), nil
	case EventCancelUpdateObjectContent:
		cancelUpdateObjectContent, ok := typedEvent.(*storagetypes.EventCancelUpdateObjectContent)
		if !ok {
			log.Errorw("type assert error", "type", "EventCancelUpdateObjectContent", "event", typedEvent)
			return nil, errors.New("cancel update object event assert error")
		}
		return m.handleCancelUpdateObjectContent(ctx, block, txHash, cancelUpdateObjectContent), nil
	case EventMirrorObject:
		mirrorObject, ok := typedEvent.(*storagetypes.EventMirrorObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventMirrorObject", "event", typedEvent)
			return nil, errors.New("mirror object event assert error")
		}
		return m.handleMirrorObject(ctx, block, txHash, mirrorObject), nil
	case EventMirrorObjectResult:
		mirrorObjectResult, ok := typedEvent.(*storagetypes.EventMirrorObjectResult)
		if !ok {
			log.Errorw("type assert error", "type", "EventMirrorObjectResult", "event", typedEvent)
			return nil, errors.New("mirror object result event assert error")
		}
		return m.handleMirrorObjectResult(ctx, block, txHash, mirrorObjectResult), nil
	}
	return nil, nil
}

func (m *Module) handleCreateObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, createObject *storagetypes.EventCreateObject) database.SQLStatements {
	object := &models.Object{
		BucketID:       common.BigToHash(createObject.BucketId.BigInt()),
		BucketName:     createObject.BucketName,
		ObjectID:       common.BigToHash(createObject.ObjectId.BigInt()),
		ObjectName:     createObject.ObjectName,
		Creator:        common.HexToAddress(createObject.Creator),
		Owner:          common.HexToAddress(createObject.Owner),
		PayloadSize:    createObject.PayloadSize,
		Visibility:     createObject.Visibility.String(),
		ContentType:    createObject.ContentType,
		Status:         createObject.Status.String(),
		RedundancyType: createObject.RedundancyType.String(),
		SourceType:     createObject.SourceType.String(),
		CheckSums:      createObject.Checksums,

		CreateTxHash: txHash,
		CreateAt:     block.Block.Height,
		CreateTime:   createObject.CreateAt,
		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   createObject.CreateAt,
		Removed:      false,
	}

	m.newObjects.add(block.Block.Height, object)
	return database.OneStatement(m.db.SaveObjectToSQL(ctx, object))
}

func (m *Module) handleSealObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, sealObject *storagetypes.EventSealObject) database.SQLStatements {
	object := &models.Object{
		BucketName:          sealObject.BucketName,
		ObjectName:          sealObject.ObjectName,
		ObjectID:            common.BigToHash(sealObject.ObjectId.BigInt()),
		Operator:            common.HexToAddress(sealObject.Operator),
		LocalVirtualGroupId: sealObject.LocalVirtualGroupId,
		Status:              sealObject.Status.String(),
		SealedTxHash:        txHash,
		CheckSums:           sealObject.GetChecksums(),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
		Removed:      false,
	}

	var res database.SQLStatements
	res.Add(m.db.UpdateStorageSizeToSQL(ctx, common.BigToHash(sealObject.ObjectId.BigInt()), sealObject.BucketName, "+"))
	res.Add(m.db.UpdateChargeSizeToSQL(ctx, common.BigToHash(sealObject.ObjectId.BigInt()), sealObject.BucketName, "+"))
	res.Add(m.db.UpdateObjectToSQL(ctx, object))

	return res
}

func (m *Module) handleCancelCreateObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, cancelCreateObject *storagetypes.EventCancelCreateObject) database.SQLStatements {
	object := &models.Object{
		BucketName:   cancelCreateObject.BucketName,
		ObjectName:   cancelCreateObject.ObjectName,
		ObjectID:     common.BigToHash(cancelCreateObject.ObjectId.BigInt()),
		Operator:     common.HexToAddress(cancelCreateObject.Operator),
		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
		Removed:      true,
	}

	return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object))
}

// handleCopyObject adds the row of a copy. The event does not name the visibility of the copy, so it is indexed as private.
func (m *Module) handleCopyObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, copyObject *storagetypes.EventCopyObject) database.SQLStatements {
	object := &models.Object{
		BucketName:          copyObject.DstBucketName,
		ObjectID:            common.BigToHash(copyObject.DstObjectId.BigInt()),
		ObjectName:          copyObject.DstObjectName,
		Creator:             common.HexToAddress(copyObject.Operator),
		Operator:            common.HexToAddress(copyObject.Operator),
		LocalVirtualGroupId: copyObject.LocalVirtualGroupId,
		Visibility:          storagetypes.VISIBILITY_TYPE_PRIVATE.String(),
		Status:              storagetypes.OBJECT_STATUS_CREATED.String(),

		CreateAt:     block.Block.Height,
		CreateTxHash: txHash,
		CreateTime:   block.Block.Time.UTC().Unix(),
		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
	}

	m.newObjects.add(block.Block.Height, object)
	var res database.SQLStatements
	res.Add(m.db.SaveObjectToSQL(ctx, object))
	res.Add(m.db.CompleteCopiedObjectToSQL(ctx, object, copyObject.SrcBucketName, common.BigToHash(copyObject.SrcObjectId.BigInt())))
	return res
}

func (m *Module) handleDeleteObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, deleteObject *storagetypes.EventDeleteObject) database.SQLStatements {
	object := &models.Object{
		BucketName:          deleteObject.BucketName,
		ObjectName:          deleteObject.ObjectName,
		ObjectID:            common.BigToHash(deleteObject.ObjectId.BigInt()),
		LocalVirtualGroupId: deleteObject.LocalVirtualGroupId,

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
		Removed:      true,
	}

	var res database.SQLStatements
	res.Add(m.db.UpdateStorageSizeToSQL(ctx, common.BigToHash(deleteObject.ObjectId.BigInt()), deleteObject.BucketName, "-"))
	res.Add(m.db.UpdateChargeSizeToSQL(ctx, common.BigToHash(deleteObject.ObjectId.BigInt()), deleteObject.BucketName, "-"))
	res.Add(m.db.UpdateObjectToSQL(ctx, object))
	return res
}

// RejectSeal event won't emit a delete event, need to be deleted manually here in metadata service
// handle logic is set as removed, no need to set status
func (m *Module) handleRejectSealObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, rejectSealObject *storagetypes.EventRejectSealObject) database.SQLStatements {
	object := &models.Object{
		BucketName: rejectSealObject.BucketName,
		ObjectName: rejectSealObject.ObjectName,
		ObjectID:   common.BigToHash(rejectSealObject.ObjectId.BigInt()),
		Operator:   common.HexToAddress(rejectSealObject.Operator),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
	}
	if rejectSealObject.ForUpdate {
		return database.OneStatement(m.db.UpdateObjectColumnsToSQL(ctx, object, endedUpdateColumns...))
	}
	object.Removed = true
	return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object))
}

func (m *Module) handleEventDiscontinueObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, discontinueObject *storagetypes.EventDiscontinueObject) database.SQLStatements {
	object := &models.Object{
		BucketName:   discontinueObject.BucketName,
		ObjectID:     common.BigToHash(discontinueObject.ObjectId.BigInt()),
		DeleteReason: discontinueObject.Reason,
		DeleteAt:     discontinueObject.DeleteAt,
		Status:       storagetypes.OBJECT_STATUS_DISCONTINUED.String(),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
		Removed:      false,
	}

	return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object))
}

func (m *Module) handleUpdateObjectInfo(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, updateObject *storagetypes.EventUpdateObjectInfo) database.SQLStatements {
	object := &models.Object{
		BucketName: updateObject.BucketName,
		ObjectID:   common.BigToHash(updateObject.ObjectId.BigInt()),
		ObjectName: updateObject.ObjectName,
		Operator:   common.HexToAddress(updateObject.Operator),
		Visibility: updateObject.Visibility.String(),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object))
}

// handleUpdateObjectContent marks the object as updating until the seal, the rejection or the cancellation of the update.
// The event of the chain names the object by its id only.
func (m *Module) handleUpdateObjectContent(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, updateObject *storagetypes.EventUpdateObjectContent) (database.SQLStatements, error) {
	objectID := common.BigToHash(updateObject.ObjectId.BigInt())
	bucketName, err := m.bucketOfObject(ctx, block.Block.Height, objectID)
	if err != nil {
		log.Errorw("failed to get the bucket of an updated object", "object_id", updateObject.ObjectId, "error", err)
		return nil, err
	}
	if bucketName == "" {
		log.Errorw("skip the update of an object that is not in the index", "object_id", updateObject.ObjectId)
		return nil, nil
	}
	object := &models.Object{
		BucketName: bucketName,
		ObjectID:   objectID,
		Operator:   common.HexToAddress(updateObject.Operator),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
	}
	if updateObject.PayloadSize != 0 {
		object.IsUpdating = true
		return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object)), nil
	}

	// an update to an empty object needs no seal, no other event follows
	object.ContentUpdatedTime = object.UpdateTime
	object.Updater = object.Operator
	object.CheckSums = updateObject.Checksums
	object.Version = updateObject.Version
	var res database.SQLStatements
	res.Add(m.db.UpdateStorageSizeToSQL(ctx, objectID, bucketName, "-"))
	res.Add(m.db.UpdateChargeSizeToSQL(ctx, objectID, bucketName, "-"))
	res.Add(m.db.UpdateObjectColumnsToSQL(ctx, object, append([]string{"local_virtual_group_id"}, sealedUpdateColumns...)...))
	res.Add(m.db.UpdateChargeSizeToSQL(ctx, objectID, bucketName, "+"))
	return res, nil
}

// bucketOfObject returns the name of the bucket of an object, or "" if the index does not have the object.
func (m *Module) bucketOfObject(ctx context.Context, height int64, objectID common.Hash) (string, error) {
	if bucketName := m.newObjects.bucketOf(height, objectID); bucketName != "" {
		return bucketName, nil
	}
	return m.db.GetBucketNameByObjectID(ctx, objectID)
}

// handleUpdateObjectContentSuccess, when sealing an updated object, EventUpdateObjectContentSuccess will be emitted before EventSealObjet.
func (m *Module) handleUpdateObjectContentSuccess(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, updateObject *storagetypes.EventUpdateObjectContentSuccess) database.SQLStatements {
	object := &models.Object{
		BucketName: updateObject.BucketName,
		ObjectID:   common.BigToHash(updateObject.ObjectId.BigInt()),
		ObjectName: updateObject.ObjectName,
		Operator:   common.HexToAddress(updateObject.Operator),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),

		ContentType:        updateObject.ContentType,
		IsUpdating:         false,
		ContentUpdatedTime: updateObject.UpdatedAt,
		Updater:            common.HexToAddress(updateObject.Operator),
		PayloadSize:        updateObject.NewPayloadSize,
		CheckSums:          updateObject.NewChecksums,
		Version:            updateObject.Version,
	}
	var res database.SQLStatements
	// deduct the charged size of previous object.
	res.Add(m.db.UpdateStorageSizeToSQL(ctx, common.BigToHash(updateObject.ObjectId.BigInt()), updateObject.BucketName, "-"))
	res.Add(m.db.UpdateChargeSizeToSQL(ctx, common.BigToHash(updateObject.ObjectId.BigInt()), updateObject.BucketName, "-"))
	res.Add(m.db.UpdateObjectColumnsToSQL(ctx, object, append([]string{"content_type"}, sealedUpdateColumns...)...))
	return res
}

func (m *Module) handleCancelUpdateObjectContent(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, cancelUpdateObject *storagetypes.EventCancelUpdateObjectContent) database.SQLStatements {
	object := &models.Object{
		BucketName: cancelUpdateObject.BucketName,
		ObjectName: cancelUpdateObject.ObjectName,
		ObjectID:   common.BigToHash(cancelUpdateObject.ObjectId.BigInt()),
		Operator:   common.HexToAddress(cancelUpdateObject.Operator),

		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),

		IsUpdating: false,
	}
	return database.OneStatement(m.db.UpdateObjectColumnsToSQL(ctx, object, endedUpdateColumns...))
}

func (m *Module) handleMirrorObject(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, mirrorObject *storagetypes.EventMirrorObject) database.SQLStatements {
	object := &models.Object{
		BucketName:   mirrorObject.BucketName,
		ObjectName:   mirrorObject.ObjectName,
		ObjectID:     common.BigToHash(mirrorObject.ObjectId.BigInt()),
		SourceType:   storagetypes.SOURCE_TYPE_MIRROR_PENDING.String(),
		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object))
}

func (m *Module) handleMirrorObjectResult(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, mirrorObjectResult *storagetypes.EventMirrorObjectResult) database.SQLStatements {
	sourceType := storagetypes.SOURCE_TYPE_ORIGIN.String()
	if mirrorObjectResult.Status == 0 {
		if mapped, ok := blockcommon.MapDestChainIDToSourceType(mirrorObjectResult.DestChainId); ok {
			sourceType = mapped.String()
		}
	}

	object := &models.Object{
		BucketName:   mirrorObjectResult.BucketName,
		ObjectName:   mirrorObjectResult.ObjectName,
		ObjectID:     common.BigToHash(mirrorObjectResult.ObjectId.BigInt()),
		SourceType:   sourceType,
		UpdateAt:     block.Block.Height,
		UpdateTxHash: txHash,
		UpdateTime:   block.Block.Time.UTC().Unix(),
	}

	return database.OneStatement(m.db.UpdateObjectToSQL(ctx, object))
}
