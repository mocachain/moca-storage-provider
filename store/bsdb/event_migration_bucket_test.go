package bsdb_test

import (
	"cmp"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
	"github.com/mocachain/moca-storage-provider/store/config"
)

// newMigrationTestDB returns a reader of a new index database, and the database. It runs on the MySQL server that
// "make test-mysql" starts, or on the one that BLOCKSYNCER_TEST_DB_ADDRESS/_USER/_PASSWORD point at.
func newMigrationTestDB(t *testing.T) (*bsdb.BsDBImpl, *gorm.DB) {
	t.Helper()
	cfg := &gfspconfig.GfSpConfig{BsDB: config.SQLDBConfig{
		User:    cmp.Or(os.Getenv("BLOCKSYNCER_TEST_DB_USER"), "root"),
		Passwd:  cmp.Or(os.Getenv("BLOCKSYNCER_TEST_DB_PASSWORD"), "root"),
		Address: cmp.Or(os.Getenv("BLOCKSYNCER_TEST_DB_ADDRESS"), "127.0.0.1:3306"),
	}}
	cfg.BsDB.Database = test.CreateDatabase(t, cfg.BsDB.User, cfg.BsDB.Passwd, cfg.BsDB.Address, "migrations")
	reader, err := bsdb.NewBsDB(cfg)
	require.NoError(t, err)
	db, err := bsdb.InitDB(&cfg.BsDB)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&bsdb.EventMigrationBucket{}, &bsdb.EventCompleteMigrationBucket{},
		&bsdb.EventCancelMigrationBucket{}, &bsdb.EventRejectMigrateBucket{}, &models.Bucket{}, &models.LocalVirtualGroup{}))
	return reader, db
}

// The events of a bucket, in the order of the chain. SP 3 and SP 4 are the destinations.
func TestBucketMigrationEvents(t *testing.T) {
	const (
		start    = "start"
		complete = "complete"
		cancel   = "cancel"
		reject   = "reject"
		group    = uint32(9)
	)
	type event struct {
		kind  string
		block int64
		sp    uint32
	}
	cases := []struct {
		name   string
		events []event
		active uint32 // the SP of the active migration, 0 if there is none
		latest uint32 // the SP of the latest migration
		// the blocks of the objects that the gc after the latest end of a migration lists, nil if none has ended
		gc []int64
	}{
		{name: "active", events: []event{{start, 20, 3}}, active: 3, latest: 3},
		{name: "completed", events: []event{{start, 20, 3}, {complete, 30, 0}}, latest: 3, gc: []int64{10, 30}},
		{name: "cancelled", events: []event{{start, 20, 3}, {cancel, 30, 0}}, latest: 3, gc: []int64{10, 30}},
		{name: "rejected", events: []event{{start, 20, 3}, {reject, 30, 0}}, latest: 3, gc: []int64{10, 30}},
		{
			name:   "rejected, started again and completed",
			events: []event{{start, 20, 3}, {reject, 25, 0}, {start, 30, 3}, {complete, 50, 0}}, latest: 3, gc: []int64{10, 30, 50},
		},
		{
			name:   "cancelled, started again and completed",
			events: []event{{start, 20, 3}, {cancel, 25, 0}, {start, 30, 3}, {complete, 50, 0}}, latest: 3, gc: []int64{10, 30, 50},
		},
		{
			name:   "completed, and a later one rejected",
			events: []event{{start, 5, 3}, {complete, 20, 0}, {start, 30, 4}, {reject, 40, 0}}, latest: 4, gc: []int64{10, 30},
		},
		{name: "started and cancelled in one block", events: []event{{start, 20, 3}, {cancel, 20, 0}}, latest: 3, gc: []int64{10}},
		{
			name:   "cancelled and started again in one block",
			events: []event{{start, 20, 3}, {cancel, 30, 0}, {start, 30, 3}}, active: 3, latest: 3, gc: []int64{10, 30},
		},
		{
			name:   "rejected and started to another sp in one block",
			events: []event{{start, 20, 3}, {reject, 30, 0}, {start, 30, 4}}, active: 4, latest: 4, gc: []int64{10, 30},
		},
		{
			name:   "completed and started to another sp in one block, then cancelled",
			events: []event{{start, 20, 3}, {complete, 30, 0}, {start, 30, 4}, {cancel, 50, 0}}, latest: 4, gc: []int64{10, 30, 50},
		},
		{
			name:   "all in one block, and active",
			events: []event{{start, 30, 3}, {cancel, 30, 0}, {start, 30, 4}}, active: 4, latest: 4, gc: []int64{10, 30},
		},
		{
			name:   "all in one block, and ended",
			events: []event{{start, 30, 4}, {cancel, 30, 0}, {start, 30, 3}, {cancel, 30, 0}}, latest: 3, gc: []int64{10, 30},
		},
	}

	reader, db := newMigrationTestDB(t)
	for i, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			id := common.BigToHash(big.NewInt(int64(i + 1)))
			bucket := &models.Bucket{BucketID: id, BucketName: fmt.Sprintf("bucket-%d", i)}
			require.NoError(t, db.Create(bucket).Error)
			require.NoError(t, db.Create(&models.LocalVirtualGroup{LocalVirtualGroupId: 1, GlobalVirtualGroupId: group, BucketID: id}).Error)
			objects := bsdb.GetObjectsTableName(bucket.BucketName)
			require.NoError(t, db.Table(objects).AutoMigrate(&models.Object{}))
			for _, block := range []int64{10, 30, 50} {
				require.NoError(t, db.Table(objects).Create(&models.Object{
					BucketID: id, BucketName: bucket.BucketName, ObjectID: common.BigToHash(big.NewInt(int64(i*100) + block)),
					LocalVirtualGroupId: 1, Status: "OBJECT_STATUS_SEALED", CreateAt: block,
				}).Error)
			}
			// a bucket next to it, whose events do not count
			other := common.BigToHash(big.NewInt(int64(i + 1000)))
			require.NoError(t, db.Create(&bsdb.EventMigrationBucket{BucketID: other, DstPrimarySpId: 5, CreateAt: 60}).Error)
			require.NoError(t, db.Create(&bsdb.EventCancelMigrationBucket{BucketID: other, CreateAt: 70}).Error)

			for _, e := range tt.events {
				var row any
				switch e.kind {
				case start:
					row = &bsdb.EventMigrationBucket{BucketID: id, DstPrimarySpId: e.sp, CreateAt: e.block, CreateTime: 1}
				case complete:
					row = &bsdb.EventCompleteMigrationBucket{BucketID: id, CreateAt: e.block, CreateTime: 1}
				case cancel:
					row = &bsdb.EventCancelMigrationBucket{BucketID: id, CreateAt: e.block, CreateTime: 1}
				case reject:
					row = &bsdb.EventRejectMigrateBucket{BucketID: id, CreateAt: e.block, CreateTime: 1}
				}
				require.NoError(t, db.Create(row).Error)
			}

			latest, err := reader.GetEventMigrationBucketByBucketID(id)
			if tt.active != 0 {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, bsdb.ErrMigrationEnded)
			}
			require.Equal(t, tt.latest, latest.DstPrimarySpId)

			active, err := reader.GetActiveBucketMigrationAt(id, 100)
			require.NoError(t, err)
			require.Equal(t, tt.active != 0, active != nil)
			if active != nil {
				require.Equal(t, latest.ID, active.ID)
			}
			active, err = reader.GetActiveBucketMigrationAt(id, 1)
			require.NoError(t, err)
			require.Nil(t, active)

			listed, _, err := reader.ListObjectsByGVGAndBucketForGC(id, group, common.Hash{}, 10)
			if tt.gc == nil {
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				return
			}
			require.NoError(t, err)
			var blocks []int64
			for _, object := range listed {
				blocks = append(blocks, object.CreateAt)
			}
			require.Equal(t, tt.gc, blocks)
		})
	}

	_, err := reader.GetEventMigrationBucketByBucketID(common.BigToHash(big.NewInt(500)))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// An error of the database is no answer: not "the migration is active", and not "nothing to delete".
func TestBucketMigrationEventsWithoutATable(t *testing.T) {
	for _, table := range []string{bsdb.EventCompleteMigrationTableName, bsdb.EventCancelMigrationTableName, bsdb.EventRejectMigrateTableName} {
		reader, db := newMigrationTestDB(t)
		id := common.BigToHash(big.NewInt(1))
		require.NoError(t, db.Create(&models.Bucket{BucketID: id, BucketName: "migrated-bucket"}).Error)
		require.NoError(t, db.Create(&models.LocalVirtualGroup{LocalVirtualGroupId: 1, GlobalVirtualGroupId: 9, BucketID: id}).Error)
		require.NoError(t, db.Create(&bsdb.EventMigrationBucket{BucketID: id, DstPrimarySpId: 3, CreateAt: 20}).Error)
		require.NoError(t, db.Migrator().DropTable(table))

		for _, read := range []func() error{
			func() error { _, err := reader.GetEventMigrationBucketByBucketID(id); return err },
			func() error { _, err := reader.GetActiveBucketMigrationAt(id, 20); return err },
			func() error { _, _, err := reader.ListObjectsByGVGAndBucketForGC(id, 9, common.Hash{}, 10); return err },
		} {
			err := read()
			require.Error(t, err, table)
			require.NotErrorIs(t, err, bsdb.ErrMigrationEnded)
			require.NotErrorIs(t, err, gorm.ErrRecordNotFound)
		}
	}
}
