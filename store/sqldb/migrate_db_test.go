package sqldb

import (
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
	"github.com/mocachain/moca-storage-provider/store/config"
	"github.com/mocachain/moca-storage-provider/store/types"
)

// The tests in this file run on a MySQL server: the one that "make test-mysql" provides on 127.0.0.1:3306 (root/root),
// or the one that BLOCKSYNCER_TEST_DB_ADDRESS/_USER/_PASSWORD point at. They are skipped when nothing listens there.

func migrateTestEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// migrateBucketProgressBeforeServedBytes is the migrate bucket progress table as it was before it had served bytes.
type migrateBucketProgressBeforeServedBytes struct {
	BucketID              uint64 `gorm:"primary_key"`
	SubscribedBlockHeight uint64 `gorm:"primary_key"`
	MigrationState        int    `gorm:"migration_state"`

	TotalGvgNum            uint32
	MigratedFinishedGvgNum uint32
	GcFinishedGvgNum       uint32

	PreDeductedQuota uint64
	RecoupQuota      uint64

	LastGcObjectID uint64
	LastGcGvgID    uint64
}

func (migrateBucketProgressBeforeServedBytes) TableName() string {
	return MigrateBucketProgressTableName
}

// migrateTestDatabase creates a database on the MySQL server of the tests and returns how to open it.
func migrateTestDatabase(t *testing.T) (user, password, address, name string) {
	user = migrateTestEnv("BLOCKSYNCER_TEST_DB_USER", "root")
	password = migrateTestEnv("BLOCKSYNCER_TEST_DB_PASSWORD", "root")
	address = migrateTestEnv("BLOCKSYNCER_TEST_DB_ADDRESS", "127.0.0.1:3306")
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Skipf("no mysql server at %s, 'make test-mysql' starts one: %v", address, err)
	}
	_ = conn.Close()
	return user, password, address, test.CreateDatabase(t, user, password, address, "sqldb_migrate")
}

const (
	migrateTestBucketID    = uint64(7)
	migrateTestPreDeducted = int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_PRE_DEDUCT_QUOTA_DONE)
	migrateTestFinished    = int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED)
)

func requireMigrateProgress(t *testing.T, store *SpDBImpl, wantState int, wantPreDeducted, wantServed, wantRecouped uint64) {
	t.Helper()
	var row MigrateBucketProgressTable
	require.NoError(t, store.db.First(&row, "bucket_id = ?", migrateTestBucketID).Error)
	require.Equal(t, wantState, row.MigrationState)
	require.Equal(t, wantPreDeducted, row.PreDeductedQuota)
	require.Equal(t, wantServed, row.ServedBytes)
	require.Equal(t, wantRecouped, row.RecoupQuota)
}

// The source sp of a bucket migration counts the bytes that it serves to the dest sp from zero for each
// pre-deduction and only while the pre-deduction is open.
func TestBucketMigrationServedBytes(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	const (
		bucketID    = migrateTestBucketID
		preDeducted = migrateTestPreDeducted
		finished    = migrateTestFinished
	)

	before, err := gorm.Open(mysql.Open(fmt.Sprintf("%s:%s@tcp(%s)/%s?charset=utf8mb4&parseTime=True&loc=Local", user, password, address, name)))
	require.NoError(t, err)
	require.NoError(t, before.AutoMigrate(&migrateBucketProgressBeforeServedBytes{}))
	require.NoError(t, before.Create(&migrateBucketProgressBeforeServedBytes{
		BucketID: bucketID, MigrationState: preDeducted, PreDeductedQuota: 100,
	}).Error)
	beforeDB, err := before.DB()
	require.NoError(t, err)
	require.NoError(t, beforeDB.Close())

	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)

	requireMigrateProgress(t, store, preDeducted, 100, 0, 0)
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID, 30, preDeducted))
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID, 20, preDeducted))
	requireMigrateProgress(t, store, preDeducted, 100, 50, 0)

	// a bucket without a pre-deduction has nothing to count against
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID+1, 30, preDeducted))
	_, err = store.QueryMigrateBucketProgress(bucketID + 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// the pre-deduction is closed
	month := GetCurrentYearMonth()
	require.NoError(t, store.db.Create(&BucketTrafficTable{BucketID: bucketID, Month: month, ReadConsumedSize: 100, ModifiedTime: time.Now()}).Error)
	recouped, err := store.RecoupBucketMigrationQuota(bucketID, month)
	require.NoError(t, err)
	require.Equal(t, uint64(50), recouped)
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID, 7, preDeducted))
	requireMigrateProgress(t, store, finished, 100, 50, 50)

	// the next pre-deduction of the bucket
	require.NoError(t, store.UpdateBucketMigrationPreDeductedQuota(bucketID, 80, preDeducted))
	requireMigrateProgress(t, store, preDeducted, 80, 0, 50)
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID, 16, preDeducted))
	requireMigrateProgress(t, store, preDeducted, 80, 16, 50)

	// and one of the bucket when it is empty
	recouped, err = store.RecoupBucketMigrationQuota(bucketID, month)
	require.NoError(t, err)
	require.Equal(t, uint64(64), recouped)
	require.NoError(t, store.UpdateBucketMigrationPreDeductedQuota(bucketID, 0, preDeducted))
	requireMigrateProgress(t, store, preDeducted, 0, 0, 64)
}

// The source sp gives back the quota that it pre-deducted for a bucket migration and did not serve, and closes the
// pre-deduction, in one step: however many notices of the end arrive at once, the quota goes back once, and a
// pre-deduction whose quota the traffic does not take stays open.
func TestBucketMigrationQuotaRecoup(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	const bucketID = migrateTestBucketID
	month := GetCurrentYearMonth()
	monthStart, err := time.Parse("2006-01", month)
	require.NoError(t, err)
	lastMonth := TimeToYearMonth(monthStart.AddDate(0, -1, 0))
	requireTraffic := func(yearMonth string, wantReadConsumed, wantFreeQuota uint64) {
		t.Helper()
		var row BucketTrafficTable
		require.NoError(t, store.db.First(&row, "bucket_id = ? and month = ?", bucketID, yearMonth).Error)
		require.Equal(t, wantReadConsumed, row.ReadConsumedSize)
		require.Equal(t, wantFreeQuota, row.FreeQuotaSize)
	}

	require.NoError(t, store.UpdateBucketMigrationPreDeductedQuota(bucketID, 100, migrateTestPreDeducted))
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID, 40, migrateTestPreDeducted))

	// the bucket has no traffic of the month
	_, err = store.RecoupBucketMigrationQuota(bucketID, month)
	require.Error(t, err)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 40, 0)

	// the month has changed since the quota was deducted, and the bucket has no traffic of the new month yet
	require.NoError(t, store.db.Create(&BucketTrafficTable{BucketID: bucketID, Month: lastMonth, ReadConsumedSize: 100, ModifiedTime: time.Now()}).Error)
	last, err := store.RecoupBucketMigrationQuota(bucketID, lastMonth)
	require.NoError(t, err)
	require.Equal(t, uint64(60), last)
	requireMigrateProgress(t, store, migrateTestFinished, 100, 40, 60)
	requireTraffic(lastMonth, 40, 0)

	// the notice of the end of the next migration arrives several times at once
	require.NoError(t, store.UpdateBucketMigrationPreDeductedQuota(bucketID, 100, migrateTestPreDeducted))
	require.NoError(t, store.AddBucketMigrationServedBytes(bucketID, 40, migrateTestPreDeducted))
	require.NoError(t, store.db.Create(&BucketTrafficTable{BucketID: bucketID, Month: month, ReadConsumedSize: 100, ModifiedTime: time.Now()}).Error)
	const notices = 8
	var (
		wg       sync.WaitGroup
		start    = make(chan struct{})
		recouped [notices]uint64
		errs     [notices]error
	)
	for i := 0; i < notices; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			recouped[i], errs[i] = store.RecoupBucketMigrationQuota(bucketID, month)
		}(i)
	}
	close(start)
	wg.Wait()
	var total uint64
	for i := 0; i < notices; i++ {
		require.NoError(t, errs[i])
		total += recouped[i]
	}
	require.Equal(t, uint64(60), total)
	requireTraffic(month, 40, 0)
	requireTraffic(lastMonth, 40, 0)
	requireMigrateProgress(t, store, migrateTestFinished, 100, 40, 60)

	// and once more later
	again, err := store.RecoupBucketMigrationQuota(bucketID, month)
	require.NoError(t, err)
	require.Zero(t, again)
	requireTraffic(month, 40, 0)
}

// A migration starts with a record of its own: nothing is left of the migration before, and other buckets keep theirs.
func TestStartBucketMigration(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	const started = int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_PRE_DEDUCT_QUOTA_DONE)
	for _, bucketID := range []uint64{5, 6} {
		require.NoError(t, store.db.Create(&MigrateBucketProgressTable{
			BucketID: bucketID, SubscribedBlockHeight: 10, MigrationState: migrateTestFinished,
			PreDeductedQuota: 5, RecoupQuota: 4, LastGcObjectID: 3, LastGcGvgID: 2,
		}).Error)
	}
	other, err := store.QueryMigrateBucketProgress(6)
	require.NoError(t, err)

	for _, block := range []uint64{20, 20, 0} { // again for the same block, and for one that is not known
		require.NoError(t, store.StartBucketMigration(5, block, started))
		var rows []MigrateBucketProgressTable
		require.NoError(t, store.db.Find(&rows, "bucket_id = ?", 5).Error)
		require.Len(t, rows, 1)
		require.Equal(t, MigrateBucketProgressTable{BucketID: 5, SubscribedBlockHeight: block, MigrationState: started}, rows[0])
	}
	require.NoError(t, store.StartBucketMigration(7, 30, started), "a bucket without a record")
	require.NoError(t, store.UpdateBucketMigrationProgress(7, migrateTestFinished))
	first, err := store.QueryMigrateBucketProgress(7)
	require.NoError(t, err)
	require.Equal(t, uint64(30), first.SubscribedBlockHeight, "the block stays while the state changes")
	kept, err := store.QueryMigrateBucketProgress(6)
	require.NoError(t, err)
	require.Equal(t, other, kept)
}

// The gc of a bucket that has moved away starts from every state but the ones of a migration to this sp, and its
// progress is saved while it runs.
func TestBucketMigrationGCStates(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	const (
		srcGC  = types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING
		destGC = types.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING
	)
	starts := map[types.BucketMigrationState]bool{
		types.BucketMigrationState_BUCKET_MIGRATION_STATE_INIT_UNSPECIFIED:             true,
		types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_PRE_DEDUCT_QUOTA_DONE: true,
		types.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED:           true,
		srcGC:  true,
		destGC: true,
	}
	row := func(bucketID uint64) MigrateBucketProgressTable {
		var progress MigrateBucketProgressTable
		require.NoError(t, store.db.First(&progress, "bucket_id = ?", bucketID).Error)
		return progress
	}
	for value, stateName := range types.BucketMigrationState_name {
		state, bucketID := types.BucketMigrationState(value), uint64(value+100)
		require.NoError(t, store.db.Create(&MigrateBucketProgressTable{BucketID: bucketID, MigrationState: int(state), PreDeductedQuota: 5}).Error)

		// a report of the gc
		require.NoError(t, store.UpdateBucketMigrationGCProgress(spdb.MigrateBucketProgressMeta{BucketID: bucketID, MigrateState: migrateTestFinished, LastGcObjectID: 9}))
		if state == srcGC || state == destGC {
			require.Equal(t, migrateTestFinished, row(bucketID).MigrationState, stateName)
			require.Equal(t, uint64(9), row(bucketID).LastGcObjectID, stateName)
			require.NoError(t, store.UpdateBucketMigrationProgress(bucketID, int(state)))
		} else {
			require.Equal(t, int(state), row(bucketID).MigrationState, stateName)
			require.Zero(t, row(bucketID).LastGcObjectID, stateName)
		}

		started, err := store.StartBucketMigrationGC(bucketID)
		require.NoError(t, err)
		require.Equal(t, starts[state], started, stateName)
		want := state
		if starts[state] {
			want = srcGC
		}
		require.Equal(t, int(want), row(bucketID).MigrationState, stateName)
		require.Equal(t, uint64(5), row(bucketID).PreDeductedQuota, stateName)
	}

	// a bucket without a record
	require.NoError(t, store.UpdateBucketMigrationGCProgress(spdb.MigrateBucketProgressMeta{BucketID: 7, MigrateState: migrateTestFinished}))
	_, err = store.QueryMigrateBucketProgress(7)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	for range 2 {
		started, err := store.StartBucketMigrationGC(7)
		require.NoError(t, err)
		require.True(t, started)
		require.Equal(t, int(srcGC), row(7).MigrationState)
	}
}
