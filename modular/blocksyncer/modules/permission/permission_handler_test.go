package permission

import (
	"context"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/DATA-DOG/go-sqlmock"
	tmctypes "github.com/cometbft/cometbft/rpc/core/types"
	tmtypes "github.com/cometbft/cometbft/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	junodatabase "github.com/forbole/juno/v4/database"
	junomysql "github.com/forbole/juno/v4/database/mysql"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
)

func dryRunDB(t *testing.T) *database.DB {
	sqlDB, _, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	gormDB, err := gorm.Open(gormmysql.New(gormmysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{DryRun: true, SkipDefaultTransaction: true})
	require.NoError(t, err)
	return &database.DB{Database: &junomysql.Database{Impl: junodatabase.Impl{Db: gormDB}}}
}

func TestPolicyExpirationAtEpochIsStoredAsPast(t *testing.T) {
	m := NewModule(dryRunDB(t))
	block := &tmctypes.ResultBlock{Block: &tmtypes.Block{Header: tmtypes.Header{Height: 7, Time: time.Unix(1700000000, 0)}}}
	epoch := time.Unix(0, 0)

	statements, err := m.handlePutPolicy(context.Background(), block, &permissiontypes.EventPutPolicy{
		PolicyId: sdkmath.NewUint(3), ResourceId: sdkmath.NewUint(4), Principal: &permissiontypes.Principal{},
		ExpirationTime: &epoch,
		Statements:     []*permissiontypes.Statement{{ExpirationTime: &epoch}},
	})
	require.NoError(t, err)
	require.Len(t, statements, 3)
	require.Contains(t, statements[1].SQL, "DELETE FROM `statements`")
	for _, insert := range []database.SQLStatement{statements[0], statements[2]} {
		require.Contains(t, insert.Vars, int64(1), insert.SQL)
	}
}

func TestPrincipalTextHasOneForm(t *testing.T) {
	const address = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"
	bech32, err := sdk.Bech32ifyAddressBytes(sdk.GetConfig().GetBech32AccountAddrPrefix(), sdk.MustAccAddressFromHex(address))
	require.NoError(t, err)
	account, group := permissiontypes.PRINCIPAL_TYPE_GNFD_ACCOUNT, permissiontypes.PRINCIPAL_TYPE_GNFD_GROUP
	for _, tc := range []struct {
		principalType permissiontypes.PrincipalType
		typed, stored string
	}{
		{account, address, address},
		{account, strings.ToLower(address), address},
		{account, strings.ToLower(address[2:]), address},
		{account, bech32, address},
		{group, "31", "31"},
		{group, "037", "31"}, // octal
		{group, "0x001f", "31"},
	} {
		text, err := principalText(&permissiontypes.Principal{Type: tc.principalType, Value: tc.typed})
		require.NoError(t, err, tc.typed)
		require.Equal(t, tc.stored, text, tc.typed)
	}
	for _, principalType := range []permissiontypes.PrincipalType{account, group} {
		_, err := principalText(&permissiontypes.Principal{Type: principalType, Value: "grn:g::group"})
		require.Error(t, err)
	}
}
