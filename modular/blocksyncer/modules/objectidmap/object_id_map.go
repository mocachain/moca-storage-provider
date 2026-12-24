package objectidmap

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
)

var (
	EventCreateObject = proto.MessageName(&storagetypes.EventCreateObject{})
	EventCopyObject   = proto.MessageName(&storagetypes.EventCopyObject{})
)

// buildPrefixTreeEvents maps event types that trigger the creation or deletion of prefix tree nodes.
// If an event type is present and set to true in this map,
// it means that event will result in changes to the prefix tree structure.
var buildPrefixTreeEvents = map[string]bool{
	EventCreateObject: true,
	EventCopyObject:   true,
}

func (m *Module) ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (database.SQLStatements, error) {
	if !buildPrefixTreeEvents[event.Type] {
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
		return m.handleCreateObject(ctx, createObject), nil
	case EventCopyObject:
		copyObject, ok := typedEvent.(*storagetypes.EventCopyObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventCopyObject", "event", typedEvent)
			return nil, errors.New("copy object event assert error")
		}
		return m.handleCopyObject(ctx, copyObject), nil
	default:
		return nil, nil
	}
}

// handleCreateObject handles EventCreateObject.
func (m *Module) handleCreateObject(ctx context.Context, createObject *storagetypes.EventCreateObject) database.SQLStatements {
	objectIDMap := &bsdb.ObjectIDMap{
		ObjectID:   common.BigToHash(createObject.ObjectId.BigInt()),
		BucketName: createObject.BucketName,
	}

	return database.OneStatement(m.db.CreateObjectIDMap(ctx, objectIDMap))
}

func (m *Module) handleCopyObject(ctx context.Context, copyObject *storagetypes.EventCopyObject) database.SQLStatements {
	objectIDMap := &bsdb.ObjectIDMap{
		ObjectID:   common.BigToHash(copyObject.DstObjectId.BigInt()),
		BucketName: copyObject.DstBucketName,
	}

	return database.OneStatement(m.db.CreateObjectIDMap(ctx, objectIDMap))
}
