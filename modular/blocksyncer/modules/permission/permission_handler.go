package permission

import (
	"context"
	"errors"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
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

func (m *Module) ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (database.SQLStatements, error) {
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

func (m *Module) handlePutPolicy(ctx context.Context, block *tmctypes.ResultBlock, policy *permissiontypes.EventPutPolicy) (database.SQLStatements, error) {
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

	statements, err := m.replaceStatements(ctx, p.PolicyID, policy.Statements)
	if err != nil {
		return nil, err
	}
	return append(database.OneStatement(m.db.SavePermissionToSQL(ctx, p)), statements...), nil
}

// SyncPolicy writes the principal and the statements that a policy has on the chain.
func (m *Module) SyncPolicy(ctx context.Context, policyID common.Hash, policy *permissiontypes.Policy) (database.SQLStatements, error) {
	principalValue, err := principalText(policy.Principal)
	if err != nil {
		return nil, err
	}
	statements, err := m.replaceStatements(ctx, policyID, policy.Statements)
	if err != nil {
		return nil, err
	}
	return append(m.db.ReplacePrincipalValueToSQL(ctx, &models.Permission{
		PrincipalType:  int32(policy.Principal.Type),
		PrincipalValue: principalValue,
		ResourceType:   policy.ResourceType.String(),
		ResourceID:     common.BigToHash(policy.ResourceId.BigInt()),
		PolicyID:       policyID,
	}), statements...), nil
}

// replaceStatements makes list the only statements of a policy.
func (m *Module) replaceStatements(ctx context.Context, policyID common.Hash, list []*permissiontypes.Statement) (database.SQLStatements, error) {
	statements := make([]*models.Statements, 0)
	for _, statement := range list {
		actionValue := 0
		for _, action := range statement.Actions {
			value, ok := bsdb.ActionTypeMap[action]
			if !ok {
				return nil, errors.New("unknown action type action")
			}
			actionValue |= 1 << value
		}
		s := &models.Statements{
			PolicyID:       policyID,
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

	res := database.OneStatement(m.db.DeleteStatementsToSQL(ctx, policyID))
	if len(statements) != 0 {
		res.Add(m.db.MultiSaveStatementToSQL(ctx, statements))
	}

	return res, nil
}

func (m *Module) handleDeletePolicy(ctx context.Context, block *tmctypes.ResultBlock, event *permissiontypes.EventDeletePolicy) database.SQLStatements {
	return m.RemovePolicy(ctx, common.BigToHash(event.PolicyId.BigInt()), block.Block.Time.Unix())
}

// RemovePolicy marks a policy and its statements as removed.
func (m *Module) RemovePolicy(ctx context.Context, policyID common.Hash, updateTime int64) database.SQLStatements {
	var res database.SQLStatements
	res.Add(m.db.UpdatePermissionToSQL(ctx, &models.Permission{
		PolicyID:        policyID,
		Removed:         true,
		UpdateTimestamp: updateTime,
	}))
	res.Add(m.db.RemoveStatementsToSQL(ctx, policyID))
	return res
}
