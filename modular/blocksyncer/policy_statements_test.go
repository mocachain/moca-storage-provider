package blocksyncer

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	"github.com/forbole/juno/v4/parser"
	"github.com/mocachain/moca/v2/types/resource"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

func putPolicy(id uint64, effects ...permissiontypes.Effect) *permissiontypes.EventPutPolicy {
	event := &permissiontypes.EventPutPolicy{
		PolicyId:     sdkmath.NewUint(id),
		Principal:    permissiontypes.NewPrincipalWithAccount(sdk.AccAddress(make([]byte, 20))),
		ResourceType: resource.RESOURCE_TYPE_BUCKET,
		ResourceId:   sdkmath.NewUint(id),
	}
	for _, effect := range effects {
		event.Statements = append(event.Statements, &permissiontypes.Statement{Effect: effect})
	}
	return event
}

// statementEffects returns the effects of the indexed statements of a policy.
func (i *testIndex) statementEffects(t *testing.T, policyID int64) []string {
	t.Helper()
	var statements []bsdb.Statement
	i.rows(t, bsdb.StatementTableName, &statements, "policy_id = ? AND removed = false", common.BigToHash(big.NewInt(policyID)))
	effects := []string{}
	for _, statement := range statements {
		effects = append(effects, statement.Effect)
	}
	return effects
}

func TestPolicyWrittenAgain(t *testing.T) {
	const allow, deny = permissiontypes.EFFECT_ALLOW, permissiontypes.EFFECT_DENY
	index := newTestIndex(t, strictSQLMode, "permission")
	index.migrateTables(t)

	require.NoError(t, index.indexBlock(t, putPolicy(1, allow, allow), putPolicy(2, deny)))
	require.Equal(t, []string{"EFFECT_ALLOW", "EFFECT_ALLOW"}, index.statementEffects(t, 1))

	require.NoError(t, index.indexBlock(t, putPolicy(1, deny, allow)))
	require.Equal(t, []string{"EFFECT_DENY", "EFFECT_ALLOW"}, index.statementEffects(t, 1))

	require.NoError(t, index.indexBlock(t, putPolicy(1, allow), putPolicy(1)))
	require.Empty(t, index.statementEffects(t, 1))
	require.Equal(t, []string{"EFFECT_DENY"}, index.statementEffects(t, 2))
}

func TestSyncPolicyStatements(t *testing.T) {
	const allow, deny = permissiontypes.EFFECT_ALLOW, permissiontypes.EFFECT_DENY
	index := newTestIndex(t, strictSQLMode, "permission", "bucket")
	index.migrateTables(t)
	require.NoError(t, index.indexBlock(t, putPolicy(1, deny), putPolicy(2, deny), putPolicy(3, deny), putPolicy(4, deny)))
	require.NoError(t, index.indexBlock(t, &permissiontypes.EventDeletePolicy{PolicyId: sdkmath.NewUint(4)}))
	// statements that the chain does not have
	extra := func(id int64) *models.Statements {
		return &models.Statements{PolicyID: common.BigToHash(big.NewInt(id)), Effect: allow.String()}
	}
	require.NoError(t, index.db.Db.Create([]*models.Statements{extra(1), extra(2), extra(3)}).Error)

	chain := consensus.NewMockConsensus(gomock.NewController(t))
	app := &gfspapp.GfSpBaseApp{}
	app.SetConsensus(chain)
	syncer := &BlockSyncerModular{baseApp: app, parserCtx: &parser.Context{Database: index.DB}}
	policy := func(id uint64, effects ...permissiontypes.Effect) *permissiontypes.Policy {
		event := putPolicy(id, effects...)
		return &permissiontypes.Policy{Principal: event.Principal, ResourceType: event.ResourceType, ResourceId: event.ResourceId, Statements: event.Statements}
	}

	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(1), nil)
	require.ErrorContains(t, syncer.syncPolicyStatements(context.Background()), "at height 1, the index at 2")

	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(2), nil).AnyTimes()
	chain.EXPECT().QueryPolicyByID(gomock.Any(), "1").Return(policy(1, deny), nil).Times(2)
	chain.EXPECT().QueryPolicyByID(gomock.Any(), "2").Return(nil, storagetypes.ErrNoSuchPolicy)
	chain.EXPECT().QueryPolicyByID(gomock.Any(), "3").Return(nil, errors.New("node is down"))
	require.ErrorContains(t, syncer.syncPolicyStatements(context.Background()), "node is down")

	chain.EXPECT().QueryPolicyByID(gomock.Any(), "3").Return(policy(3), nil)
	require.NoError(t, syncer.syncPolicyStatements(context.Background()))
	require.Equal(t, []string{"EFFECT_DENY"}, index.statementEffects(t, 1))
	require.Empty(t, index.statementEffects(t, 2))
	require.Empty(t, index.statementEffects(t, 3))
	left, err := index.db.GetPolicyIDs(context.Background())
	require.NoError(t, err)
	require.Len(t, left, 2)

	require.NoError(t, syncer.syncPolicyStatements(context.Background()))
}

// The index finds a policy by the text of its principal, also when the chain keeps another text of the same address.
func TestSyncPolicyPrincipal(t *testing.T) {
	const address, allow = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", permissiontypes.EFFECT_ALLOW
	short := strings.ToLower(address[2:])
	index := newTestIndex(t, strictSQLMode, "permission", "bucket")
	index.migrateTables(t)
	put := func(id, resourceID uint64, principal string) *permissiontypes.EventPutPolicy {
		event := putPolicy(id, allow)
		event.Principal.Value, event.ResourceId = principal, sdkmath.NewUint(resourceID)
		return event
	}
	// policy 1 is removed, policy 2 has the same account and bucket, policy 3 another bucket
	require.NoError(t, index.indexBlock(t, put(1, 7, address), &permissiontypes.EventDeletePolicy{PolicyId: sdkmath.NewUint(1)}))
	for _, id := range []int64{2, 3} {
		require.NoError(t, index.db.Db.Create(&models.Permission{
			PrincipalType: int32(permissiontypes.PRINCIPAL_TYPE_GNFD_ACCOUNT), PrincipalValue: short,
			ResourceType: resource.RESOURCE_TYPE_BUCKET.String(), ResourceID: common.BigToHash(big.NewInt(id + 5)),
			PolicyID: common.BigToHash(big.NewInt(id)),
		}).Error)
	}

	chain := consensus.NewMockConsensus(gomock.NewController(t))
	app := &gfspapp.GfSpBaseApp{}
	app.SetConsensus(chain)
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(1), nil).AnyTimes()
	for id := uint64(2); id <= 3; id++ {
		event := put(id, id+5, short)
		chain.EXPECT().QueryPolicyByID(gomock.Any(), event.PolicyId.String()).Return(&permissiontypes.Policy{
			Principal: event.Principal, ResourceType: event.ResourceType, ResourceId: event.ResourceId, Statements: event.Statements,
		}, nil)
	}
	syncer := &BlockSyncerModular{baseApp: app, parserCtx: &parser.Context{Database: index.DB}}
	require.NoError(t, syncer.syncPolicyStatements(context.Background()))
	require.NoError(t, index.indexBlock(t, put(3, 8, short)))

	var rows []models.Permission
	index.rows(t, (&models.Permission{}).TableName(), &rows, "resource_id IN ?", []common.Hash{common.BigToHash(big.NewInt(7)), common.BigToHash(big.NewInt(8))})
	require.Len(t, rows, 2)
	for i, row := range rows {
		require.Equal(t, common.BigToHash(big.NewInt(int64(i+2))), row.PolicyID)
		require.Equal(t, address, row.PrincipalValue)
		require.False(t, row.Removed)
	}
	require.Equal(t, []string{"EFFECT_ALLOW"}, index.statementEffects(t, 2))
}
