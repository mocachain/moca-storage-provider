package database

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/forbole/juno/v4/common"
	junodatabase "github.com/forbole/juno/v4/database"
	junomysql "github.com/forbole/juno/v4/database/mysql"
	"github.com/forbole/juno/v4/models"
	"github.com/stretchr/testify/assert"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestUpdateGVGToSQL(t *testing.T) {
	sqlDB, _, err := sqlmock.New()
	assert.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	gormDB, err := gorm.Open(gormmysql.New(gormmysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{DryRun: true, SkipDefaultTransaction: true})
	assert.NoError(t, err)
	db := &DB{Database: &junomysql.Database{Impl: junodatabase.Impl{Db: gormDB}}}

	t.Run("event without SP ids", func(t *testing.T) {
		sql, values := db.UpdateGVGToSQL(context.Background(), &models.GlobalVirtualGroup{GlobalVirtualGroupId: 3})

		assert.NotContains(t, sql, "primary_sp_id")
		assert.NotContains(t, sql, "secondary_sp_ids")
		for _, column := range []string{"`stored_size`=?", "`total_deposit`=?", "`update_at`=?", "`update_tx_hash`=?", "`update_time`=?"} {
			assert.Contains(t, sql, column)
		}
		assert.Contains(t, values, uint32(3))
	})

	t.Run("event with SP ids", func(t *testing.T) {
		sql, values := db.UpdateGVGToSQL(context.Background(), &models.GlobalVirtualGroup{
			GlobalVirtualGroupId: 3, PrimarySpId: 1, SecondarySpIds: common.Uint32Array{4, 5},
		})

		assert.Contains(t, sql, "`primary_sp_id`=?")
		assert.Contains(t, sql, "`secondary_sp_ids`=?")
		assert.Contains(t, values, uint32(1))
		assert.Contains(t, values, common.Uint32Array{4, 5})
	})
}
