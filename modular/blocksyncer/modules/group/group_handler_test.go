package group

import (
	"context"
	"slices"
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
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func dryRunDB(t *testing.T) *database.DB {
	sqlDB, _, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	gormDB, err := gorm.Open(gormmysql.New(gormmysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{DryRun: true, SkipDefaultTransaction: true})
	require.NoError(t, err)
	return &database.DB{Database: &junomysql.Database{Impl: junodatabase.Impl{Db: gormDB}}}
}

func TestMemberExpirationAtEpochIsStoredAsPast(t *testing.T) {
	m := NewModule(dryRunDB(t))
	block := &tmctypes.ResultBlock{Block: &tmtypes.Block{Header: tmtypes.Header{Height: 7, Time: time.Unix(1700000000, 0)}}}
	epoch := time.Unix(0, 0)
	member := &storagetypes.EventGroupMemberDetail{Member: "0x0000000000000000000000000000000000000001", ExpirationTime: &epoch}

	renewed := m.handleRenewGroupMember(context.Background(), block, &storagetypes.EventRenewGroupMember{
		GroupId: sdkmath.NewUint(3), Members: []*storagetypes.EventGroupMemberDetail{member},
	})
	require.Len(t, renewed, 1)
	require.True(t, hasValue(renewed, int64(1)), "no expiration of 1 in %v", renewed)

	added := m.handleUpdateGroupMember(context.Background(), block, &storagetypes.EventUpdateGroupMember{
		GroupId: sdkmath.NewUint(3), MembersToAdd: []*storagetypes.EventGroupMemberDetail{member},
	})
	require.True(t, hasValue(added, int64(1)), "no expiration of 1 in %v", added)
}

func hasValue(statements database.SQLStatements, want interface{}) bool {
	for _, statement := range statements {
		if slices.Contains(statement.Vars, want) {
			return true
		}
	}
	return false
}
