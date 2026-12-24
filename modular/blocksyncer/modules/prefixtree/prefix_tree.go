package prefixtree

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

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
	EventCreateObject       = proto.MessageName(&storagetypes.EventCreateObject{})
	EventCopyObject         = proto.MessageName(&storagetypes.EventCopyObject{})
	EventDeleteObject       = proto.MessageName(&storagetypes.EventDeleteObject{})
	EventCancelCreateObject = proto.MessageName(&storagetypes.EventCancelCreateObject{})
	EventRejectSealObject   = proto.MessageName(&storagetypes.EventRejectSealObject{})
)

// BuildPrefixTreeEvents maps event types that trigger the creation or deletion of prefix tree nodes.
// If an event type is present and set to true in this map,
// it means that event will result in changes to the prefix tree structure.
var BuildPrefixTreeEvents = map[string]bool{
	EventCreateObject:       true,
	EventCopyObject:         true,
	EventDeleteObject:       true,
	EventCancelCreateObject: true,
	EventRejectSealObject:   true,
}

func (m *Module) ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (database.SQLStatements, error) {
	if !BuildPrefixTreeEvents[event.Type] {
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
		return m.createObject(ctx, createObject.BucketName, createObject.ObjectName, common.BigToHash(createObject.ObjectId.BigInt())), nil
	case EventCopyObject:
		copyObject, ok := typedEvent.(*storagetypes.EventCopyObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventCopyObject", "event", typedEvent)
			return nil, errors.New("copy object event assert error")
		}
		return m.createObject(ctx, copyObject.DstBucketName, copyObject.DstObjectName, common.BigToHash(copyObject.DstObjectId.BigInt())), nil
	case EventDeleteObject:
		deleteObject, ok := typedEvent.(*storagetypes.EventDeleteObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventDeleteObject", "event", typedEvent)
			return nil, errors.New("delete object event assert error")
		}
		return m.deleteObject(ctx, deleteObject.BucketName, deleteObject.ObjectName), nil
	case EventCancelCreateObject:
		cancelObject, ok := typedEvent.(*storagetypes.EventCancelCreateObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventCancelCreateObject", "event", typedEvent)
			return nil, errors.New("cancel create object event assert error")
		}
		return m.deleteObject(ctx, cancelObject.BucketName, cancelObject.ObjectName), nil
	case EventRejectSealObject:
		rejectSealObject, ok := typedEvent.(*storagetypes.EventRejectSealObject)
		if !ok {
			log.Errorw("type assert error", "type", "EventRejectSealObject", "event", typedEvent)
			return nil, errors.New("reject seal object event assert error")
		}
		// the object stays when only an update of its content is rejected
		if rejectSealObject.ForUpdate {
			return nil, nil
		}
		return m.deleteObject(ctx, rejectSealObject.BucketName, rejectSealObject.ObjectName), nil
	default:
		return nil, nil
	}
}

// createObject adds the rows of a file and of the folders on its path that do not exist yet.
func (m *Module) createObject(ctx context.Context, bucketName, objectName string, objectID common.Hash) database.SQLStatements {
	var res database.SQLStatements
	nodes := pathNodes(bucketName, objectName)
	nodes[len(nodes)-1].ObjectID = objectID
	for _, node := range nodes {
		res.Add(m.db.CreatePrefixTreeNode(ctx, node))
	}
	return res
}

// deleteObject deletes the rows of a file and of the folders on its path that are empty without it.
func (m *Module) deleteObject(ctx context.Context, bucketName, objectName string) database.SQLStatements {
	var res database.SQLStatements
	for _, node := range slices.Backward(pathNodes(bucketName, objectName)) {
		res.Add(m.db.DeletePrefixTreeNode(ctx, node))
	}
	return res
}

// pathNodes returns the nodes on the path of a file: "a/", "a/b/" and the file for "a/b/file".
func pathNodes(bucketName, objectName string) []*bsdb.SlashPrefixTreeNode {
	var nodes []*bsdb.SlashPrefixTreeNode
	start := 0
	for _, name := range strings.SplitAfter(objectName, "/") {
		end := start + len(name)
		nodes = append(nodes, &bsdb.SlashPrefixTreeNode{
			PathName:   cmp.Or(objectName[:start], "/"),
			FullName:   objectName[:end],
			Name:       name,
			IsFolder:   true,
			BucketName: bucketName,
		})
		start = end
	}
	file := nodes[len(nodes)-1]
	file.IsFolder, file.IsObject, file.ObjectName = false, true, objectName
	return nodes
}
