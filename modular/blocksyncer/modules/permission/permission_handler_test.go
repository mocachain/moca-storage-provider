package permission

import (
	"context"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/DATA-DOG/go-sqlmock"
	tmctypes "github.com/cometbft/cometbft/rpc/core/types"
	tmtypes "github.com/cometbft/cometbft/types"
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
	require.Len(t, statements, 2)
	for sql, values := range statements {
		require.Contains(t, values, int64(1), sql)
	}
}
