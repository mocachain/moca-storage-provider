package permission

import (
	"context"
	"errors"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/util"
	"github.com/mocachain/moca-storage-provider/store/bsdb"

	abci "github.com/cometbft/cometbft/abci/types"
	tmctypes "github.com/cometbft/cometbft/rpc/core/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/log"
	"github.com/forbole/juno/v4/models"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
)

var (
	EventPutPolicy    = proto.MessageName(&permissiontypes.EventPutPolicy{})
	EventDeletePolicy = proto.MessageName(&permissiontypes.EventDeletePolicy{})
)

var PolicyEvents = map[string]bool{
	EventPutPolicy:    true,
	EventDeletePolicy: true,
}

func (m *Module) ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (map[string][]interface{}, error) {
	if !PolicyEvents[event.Type] {
		return nil, nil
	}

	typedEvent, err := sdk.ParseTypedEvent(abci.Event(event))
	if err != nil {
		log.Errorw("parse typed events error", "module", m.Name(), "event", event, "err", err)
		return nil, err
	}
	switch event.Type {
	case EventPutPolicy:
		putPolicy, ok := typedEvent.(*permissiontypes.EventPutPolicy)
		if !ok {
			log.Errorw("type assert error", "type", "EventCreateObject", "event", typedEvent)
			return nil, errors.New("put policy event assert error")
		}
		return m.handlePutPolicy(ctx, block, putPolicy)
	case EventDeletePolicy:
		deletePolicy, ok := typedEvent.(*permissiontypes.EventDeletePolicy)
		if !ok {
			log.Errorw("type assert error", "type", "EventCancelCreateObject", "event", typedEvent)
			return nil, errors.New("cancel delete policy event assert error")
		}
		return m.handleDeletePolicy(ctx, block, deletePolicy), nil
	}
	return nil, nil
}

func (m *Module) HandleEvent(ctx context.Context, block *tmctypes.ResultBlock, _ common.Hash, event sdk.Event) error {
	return nil
}

// principalText returns the text that the index has for a principal: an account as a 0x address with checksum, a group
// id as a decimal number.
func principalText(principal *permissiontypes.Principal) (string, error) {
	switch principal.Type {
	case permissiontypes.PRINCIPAL_TYPE_GNFD_ACCOUNT:
		address, err := principal.GetAccountAddress()
		if err != nil {
			return "", err
		}
		return address.String(), nil
	case permissiontypes.PRINCIPAL_TYPE_GNFD_GROUP:
		groupID, err := principal.GetGroupID()
		if err != nil {
			return "", err
		}
		return groupID.String(), nil
	default:
		return principal.Value, nil
	}
}

func (m *Module) handlePutPolicy(ctx context.Context, block *tmctypes.ResultBlock, policy *permissiontypes.EventPutPolicy) (map[string][]interface{}, error) {
	principalValue, err := principalText(policy.Principal)
	if err != nil {
		return nil, err
	}
	p := &models.Permission{
		PrincipalType:   int32(policy.Principal.Type),
		PrincipalValue:  principalValue,
		ResourceType:    policy.ResourceType.String(),
		ResourceID:      common.BigToHash(policy.ResourceId.BigInt()),
		PolicyID:        common.BigToHash(policy.PolicyId.BigInt()),
		CreateTimestamp: block.Block.Time.Unix(),
		ExpirationTime:  util.ExpirationToUnix(policy.ExpirationTime),
	}

	statements := make([]*models.Statements, 0)
	for _, statement := range policy.Statements {
		actionValue := 0
		for _, action := range statement.Actions {
			value, ok := bsdb.ActionTypeMap[action]
			if !ok {
				return nil, errors.New("unknown action type action")
			}
			actionValue |= 1 << value
		}
		s := &models.Statements{
			PolicyID:       common.BigToHash(policy.PolicyId.BigInt()),
			Effect:         statement.Effect.String(),
			ActionValue:    actionValue,
			ExpirationTime: util.ExpirationToUnix(statement.ExpirationTime),
		}
		if statement.LimitSize != nil {
			s.LimitSize = statement.LimitSize.Value
		}
		if len(statement.Resources) != 0 {
			s.Resources = statement.Resources
		}
		statements = append(statements, s)
	}

	res := make(map[string][]interface{})
	k, v := m.db.SavePermissionToSQL(ctx, p)
	res[k] = v
	if len(statements) != 0 {
		k, v = m.db.MultiSaveStatementToSQL(ctx, statements)
		res[k] = v
	}

	return res, nil
}

func (m *Module) handleDeletePolicy(ctx context.Context, block *tmctypes.ResultBlock, event *permissiontypes.EventDeletePolicy) map[string][]interface{} {
	policyIDHash := common.BigToHash(event.PolicyId.BigInt())
	res := make(map[string][]interface{})
	k, v := m.db.UpdatePermissionToSQL(ctx, &models.Permission{
		PolicyID:        policyIDHash,
		Removed:         true,
		UpdateTimestamp: block.Block.Time.Unix(),
	})
	res[k] = v
	k, v = m.db.RemoveStatementsToSQL(ctx, policyIDHash)
	res[k] = v
	return res
}
