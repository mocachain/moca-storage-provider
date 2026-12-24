package blocksyncer

import (
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/forbole/juno/v4/common"
	"github.com/mocachain/moca/v2/types/resource"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	"github.com/stretchr/testify/require"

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
