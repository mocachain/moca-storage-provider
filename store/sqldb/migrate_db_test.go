package sqldb

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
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

// migrateTestMigration is the migration of the test bucket to the sp that started at the block.
func migrateTestMigration(dstSPID uint32, startBlock uint64) spdb.BucketMigration {
	return spdb.BucketMigration{BucketID: migrateTestBucketID, DstSPID: dstSPID, StartBlock: startBlock}
}

// preDeduct pre-deducts size for the migration from a charged quota of 1000.
func preDeduct(store *SpDBImpl, migration spdb.BucketMigration, size uint64) (bool, error) {
	return store.PreDeductBucketMigrationQuota(migration,
		&spdb.ReadRecord{BucketID: migration.BucketID, ReadSize: size, ReadTimestampUs: GetCurrentTimestampUs()},
		&spdb.BucketQuota{ChargedQuotaSize: 1000})
}

func requirePreDeducted(t *testing.T, store *SpDBImpl, migration spdb.BucketMigration, size uint64) {
	t.Helper()
	opened, err := preDeduct(store, migration, size)
	require.NoError(t, err)
	require.True(t, opened)
}

// requireServed adds the bytes to what the migration was served, and checks whether they were counted.
func requireServed(t *testing.T, store *SpDBImpl, migration spdb.BucketMigration, bytes uint64, wantCounted bool) {
	t.Helper()
	counted, err := store.AddBucketMigrationServedBytes(migration, bytes)
	require.NoError(t, err)
	require.Equal(t, wantCounted, counted)
}

func createMigrateTestTraffic(t *testing.T, store *SpDBImpl, month string, readConsumed uint64) {
	t.Helper()
	require.NoError(t, store.db.Create(&BucketTrafficTable{
		BucketID: migrateTestBucketID, Month: month, ReadConsumedSize: readConsumed, ChargedQuotaSize: 1000, ModifiedTime: time.Now(),
	}).Error)
}

func requireReadConsumed(t *testing.T, store *SpDBImpl, month string, want uint64) {
	t.Helper()
	var row BucketTrafficTable
	require.NoError(t, store.db.First(&row, "bucket_id = ? and month = ?", migrateTestBucketID, month).Error)
	require.Equal(t, want, row.ReadConsumedSize)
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
	month := GetCurrentYearMonth()
	createMigrateTestTraffic(t, store, month, 100)

	// the row names no migration: it becomes the one of the migration that is served first
	migration := migrateTestMigration(8, 500)
	requireMigrateProgress(t, store, preDeducted, 100, 0, 0)
	for _, unnamed := range []spdb.BucketMigration{migrateTestMigration(8, 0), migrateTestMigration(0, 500), migrateTestMigration(0, 0)} {
		counted, err := store.AddBucketMigrationServedBytes(unnamed, 30)
		require.Error(t, err)
		require.False(t, counted)
	}
	requireServed(t, store, migration, 30, true)
	requireServed(t, store, migrateTestMigration(9, 500), 5, false)
	requireServed(t, store, migrateTestMigration(8, 600), 5, false)
	requireServed(t, store, migration, 20, true)
	requireMigrateProgress(t, store, preDeducted, 100, 50, 0)
	opened, err := preDeduct(store, migration, 100)
	require.NoError(t, err)
	require.False(t, opened)
	requireReadConsumed(t, store, month, 100)

	// a bucket without a pre-deduction has nothing to count against
	requireServed(t, store, spdb.BucketMigration{BucketID: bucketID + 1, DstSPID: 8, StartBlock: 500}, 30, false)
	_, err = store.QueryMigrateBucketProgress(bucketID + 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// the pre-deduction is closed
	recouped, err := store.RecoupBucketMigrationQuota(migration)
	require.NoError(t, err)
	require.Equal(t, uint64(50), recouped)
	requireServed(t, store, migration, 7, false)
	requireMigrateProgress(t, store, finished, 100, 50, 50)

	// the next migration
	migration = migrateTestMigration(8, 600)
	requirePreDeducted(t, store, migration, 80)
	requireMigrateProgress(t, store, preDeducted, 80, 0, 0)
	requireServed(t, store, migration, 16, true)
	requireMigrateProgress(t, store, preDeducted, 80, 16, 0)

	// and one of the bucket when it is empty
	recouped, err = store.RecoupBucketMigrationQuota(migration)
	require.NoError(t, err)
	require.Equal(t, uint64(64), recouped)
	requirePreDeducted(t, store, migrateTestMigration(8, 900), 0)
	requireMigrateProgress(t, store, preDeducted, 0, 0, 0)
}

// Each migration of a bucket has a pre-deduction of its own: the first notice of a migration deducts its quota, closes
// an open pre-deduction of another one and starts the served bytes from zero. A migration is another one if it goes to
// another sp or started at another block.
func TestPreDeductBucketMigrationQuota(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	month := GetCurrentYearMonth()
	requireRecords := func(want int64) {
		t.Helper()
		var records int64
		require.NoError(t, store.db.Model(&ReadRecordTable{}).Where("bucket_id = ?", migrateTestBucketID).Count(&records).Error)
		require.Equal(t, want, records)
	}

	// without a traffic row of the month nothing is saved
	first := migrateTestMigration(8, 500)
	opened, err := preDeduct(store, first, 100)
	require.Error(t, err)
	require.False(t, opened)
	_, err = store.QueryMigrateBucketProgress(migrateTestBucketID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	requireRecords(0)

	createMigrateTestTraffic(t, store, month, 0)
	requirePreDeducted(t, store, first, 100)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
	requireReadConsumed(t, store, month, 100)
	requireServed(t, store, first, 60, true)

	// the notice of the same migration again
	opened, err = preDeduct(store, first, 100)
	require.NoError(t, err)
	require.False(t, opened)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 60, 0)
	requireReadConsumed(t, store, month, 100)
	requireRecords(1)

	consumed, records := uint64(100), int64(1)
	for _, next := range []spdb.BucketMigration{migrateTestMigration(9, 700), migrateTestMigration(9, 800), migrateTestMigration(8, 800)} {
		requireServed(t, store, next, 100, false)
		requirePreDeducted(t, store, next, 100)
		consumed, records = consumed-40+100, records+1 // 40 of 100 were not served to the migration before
		requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
		requireReadConsumed(t, store, month, consumed)
		requireRecords(records)
		requireServed(t, store, first, 5, false)
		requireServed(t, store, next, 60, true)
	}

	// a late notice of an earlier migration leaves everything as it is, also after the end of the later one
	for _, state := range []int{migrateTestPreDeducted, migrateTestFinished} {
		for _, earlier := range []spdb.BucketMigration{first, migrateTestMigration(9, 700), migrateTestMigration(8, 799)} {
			opened, err = preDeduct(store, earlier, 100)
			require.ErrorIs(t, err, ErrLaterMigration)
			require.False(t, opened)
			requireMigrateProgress(t, store, state, 100, 60, 0)
			requireReadConsumed(t, store, month, consumed)
			requireRecords(records)
		}
		require.NoError(t, store.UpdateBucketMigrationProgress(migrateTestBucketID, migrateTestFinished))
	}
	require.NoError(t, store.UpdateBucketMigrationProgress(migrateTestBucketID, migrateTestPreDeducted))

	// a quota that does not suffice leaves everything as it is
	opened, err = preDeduct(store, migrateTestMigration(9, 900), 1000)
	require.ErrorIs(t, err, ErrCheckQuotaEnough)
	require.False(t, opened)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 60, 0)
	requireReadConsumed(t, store, month, consumed)
	requireRecords(records)

	// a notice of the same migration after its end leaves everything as it is
	recouped, err := store.RecoupBucketMigrationQuota(migrateTestMigration(8, 800))
	require.NoError(t, err)
	require.Equal(t, uint64(40), recouped)
	consumed -= 40
	opened, err = preDeduct(store, migrateTestMigration(8, 800), 100)
	require.NoError(t, err)
	require.False(t, opened)
	requireMigrateProgress(t, store, migrateTestFinished, 100, 60, 40)
	requireReadConsumed(t, store, month, consumed)
	requireRecords(records)
	requireServed(t, store, migrateTestMigration(8, 800), 5, false)

	// one to another sp from the same block is another migration
	requirePreDeducted(t, store, migrateTestMigration(9, 800), 100)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
	requireReadConsumed(t, store, month, consumed+100)
	requireRecords(records + 1)
}

// A pre-deduction that the version before made names no migration. The notice of a migration deducts its quota once.
func TestPreDeductBucketMigrationQuotaAfterTheVersionBefore(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	month := GetCurrentYearMonth()
	createMigrateTestTraffic(t, store, month, 130)
	require.NoError(t, store.db.Create(&MigrateBucketProgressTable{
		BucketID: migrateTestBucketID, MigrationState: migrateTestPreDeducted, PreDeductedQuota: 100,
	}).Error)
	migration := migrateTestMigration(8, 500)
	requirePreDeducted(t, store, migration, 100)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
	requireReadConsumed(t, store, month, 130)
	opened, err := preDeduct(store, migration, 100)
	require.NoError(t, err)
	require.False(t, opened)
	requireReadConsumed(t, store, month, 130)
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
	requireFreeConsumed := func(yearMonth string, want uint64) {
		t.Helper()
		var row BucketTrafficTable
		require.NoError(t, store.db.First(&row, "bucket_id = ? and month = ?", bucketID, yearMonth).Error)
		require.Equal(t, want, row.FreeQuotaConsumedSize)
	}

	migration := migrateTestMigration(8, 500)
	require.NoError(t, store.db.Create(&MigrateBucketProgressTable{
		BucketID: bucketID, MigrationState: migrateTestPreDeducted, PreDeductedQuota: 100, PreDeductedMonth: lastMonth,
		PreDeductedDstSPID: 8, PreDeductedStartBlock: 500,
	}).Error)
	requireServed(t, store, migration, 40, true)

	// the bucket has no traffic
	_, err = store.RecoupBucketMigrationQuota(migration)
	require.Error(t, err)
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 40, 0)

	// the month has changed since the quota was deducted, and the bucket has no traffic of the new month yet
	require.NoError(t, store.db.Create(&BucketTrafficTable{BucketID: bucketID, Month: lastMonth, ReadConsumedSize: 30, FreeQuotaConsumedSize: 70, FreeQuotaSize: 5, ModifiedTime: time.Now()}).Error)
	last, err := store.RecoupBucketMigrationQuota(migration)
	require.NoError(t, err)
	require.Equal(t, uint64(60), last)
	requireMigrateProgress(t, store, migrateTestFinished, 100, 40, 60)
	requireTraffic(lastMonth, 30, 65)
	requireFreeConsumed(lastMonth, 10)

	// the bucket has traffic of a month that has not begun for this process
	nextMonth := TimeToYearMonth(monthStart.AddDate(0, 1, 0))
	require.NoError(t, store.db.Create(&BucketTrafficTable{BucketID: bucketID, Month: month, ReadConsumedSize: 30, FreeQuotaConsumedSize: 70, FreeQuotaSize: 5, ModifiedTime: time.Now()}).Error)
	require.NoError(t, store.db.Create(&BucketTrafficTable{BucketID: bucketID, Month: nextMonth, FreeQuotaSize: 5, ModifiedTime: time.Now()}).Error)
	require.NoError(t, store.db.Model(&MigrateBucketProgressTable{}).Where("bucket_id = ?", bucketID).
		Updates(map[string]any{"migration_state": migrateTestPreDeducted, "pre_deducted_month": month}).Error)
	last, err = store.RecoupBucketMigrationQuota(migration)
	require.NoError(t, err)
	require.Equal(t, uint64(60), last)
	requireTraffic(nextMonth, 0, 65)
	requireTraffic(month, 30, 5)
	requireFreeConsumed(month, 10)
	require.NoError(t, store.db.Delete(&BucketTrafficTable{}, "bucket_id = ? AND month >= ?", bucketID, month).Error)

	// the notice of the end of the next migration arrives several times at once
	createMigrateTestTraffic(t, store, month, 0)
	migration = migrateTestMigration(8, 600)
	requirePreDeducted(t, store, migration, 100)
	requireServed(t, store, migration, 40, true)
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
			recouped[i], errs[i] = store.RecoupBucketMigrationQuota(migration)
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
	requireTraffic(lastMonth, 30, 65)
	requireMigrateProgress(t, store, migrateTestFinished, 100, 40, 60)

	// and once more later
	again, err := store.RecoupBucketMigrationQuota(migration)
	require.NoError(t, err)
	require.Zero(t, again)
	requireTraffic(month, 40, 0)
}

// The notice of the end of a migration closes the pre-deduction of that migration only. An sp of the version before
// doesn't name the start block: its notice closes the one of its latest migration.
func TestBucketMigrationQuotaRecoupOfAnotherMigration(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	month := GetCurrentYearMonth()
	createMigrateTestTraffic(t, store, month, 0)
	requirePreDeducted(t, store, migrateTestMigration(8, 500), 100)
	for _, other := range []spdb.BucketMigration{migrateTestMigration(9, 500), migrateTestMigration(9, 0), migrateTestMigration(8, 400), {BucketID: 6, DstSPID: 8, StartBlock: 500}} {
		recouped, err := store.RecoupBucketMigrationQuota(other)
		require.NoError(t, err)
		require.Zero(t, recouped)
		requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
		requireReadConsumed(t, store, month, 100)
	}
	recouped, err := store.RecoupBucketMigrationQuota(migrateTestMigration(8, 0))
	require.NoError(t, err)
	require.Equal(t, uint64(100), recouped)
	requireMigrateProgress(t, store, migrateTestFinished, 100, 0, 100)
	requireReadConsumed(t, store, month, 0)
}

// Quota that was pre-deducted in an earlier month goes back as free quota, at most what the bucket has consumed of it in
// that month: the other quota of the bucket starts anew with each month, and what it has consumed since stays as it is.
func TestBucketMigrationQuotaRecoupInALaterMonth(t *testing.T) {
	now := GetCurrentTimestampUs()
	month := TimestampYearMonth(now)
	monthStart, err := time.Parse("2006-01", month)
	require.NoError(t, err)
	for _, monthsAgo := range []int{1, 3} {
		t.Run(fmt.Sprint(monthsAgo), func(t *testing.T) {
			user, password, address, name := migrateTestDatabase(t)
			store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
			require.NoError(t, err)
			then := monthStart.AddDate(0, -monthsAgo, 14)
			quota := &spdb.BucketQuota{ChargedQuotaSize: 100}
			preDeductAt := func(migration spdb.BucketMigration, size uint64, at int64) {
				t.Helper()
				opened, err := store.PreDeductBucketMigrationQuota(migration, &spdb.ReadRecord{BucketID: migrateTestBucketID, ReadSize: size, ReadTimestampUs: at}, quota)
				require.NoError(t, err)
				require.True(t, opened)
			}
			traffic := func(yearMonth string) (readConsumed, freeConsumed, free uint64) {
				t.Helper()
				var row BucketTrafficTable
				require.NoError(t, store.db.First(&row, "bucket_id = ? and month = ?", migrateTestBucketID, yearMonth).Error)
				return row.ReadConsumedSize, row.FreeQuotaConsumedSize, row.FreeQuotaSize
			}
			requireTraffic := func(yearMonth string, wantRead, wantFreeConsumed, wantFree uint64) {
				t.Helper()
				read, freeConsumed, free := traffic(yearMonth)
				require.Equal(t, []uint64{wantRead, wantFreeConsumed, wantFree}, []uint64{read, freeConsumed, free})
			}
			require.NoError(t, store.db.Create(&BucketTrafficTable{
				BucketID: migrateTestBucketID, Month: TimeToYearMonth(then), FreeQuotaSize: 1000, ChargedQuotaSize: 100, ModifiedTime: time.Now(),
			}).Error)
			preDeductAt(migrateTestMigration(8, 500), 600, then.UnixMicro())
			requireTraffic(TimeToYearMonth(then), 100, 500, 500)
			requireServed(t, store, migrateTestMigration(8, 500), 50, true)
			require.NoError(t, store.InitBucketTraffic(&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadTimestampUs: now}, quota))
			require.NoError(t, store.db.Model(&BucketTrafficTable{}).Where("bucket_id = ? and month = ?", migrateTestBucketID, month).Update("read_consumed_size", 30).Error)

			// the next migration needs the quota of the one before
			preDeductAt(migrateTestMigration(9, 700), 1000, now)
			requireTraffic(month, 100, 930, 70)
			recouped, err := store.RecoupBucketMigrationQuota(migrateTestMigration(9, 700))
			require.NoError(t, err)
			require.Equal(t, uint64(1000), recouped)

			// and the notice of the end, before or after the first download of the month
			for i, downloaded := range []bool{false, true} {
				migration := migrateTestMigration(8, 900+uint64(i))
				require.NoError(t, store.db.Delete(&BucketTrafficTable{}, "bucket_id = ? and month = ?", migrateTestBucketID, month).Error)
				require.NoError(t, store.db.Model(&BucketTrafficTable{}).Where("bucket_id = ?", migrateTestBucketID).
					Updates(map[string]any{"read_consumed_size": 0, "free_quota_consumed_size": 0, "free_quota_size": 1000}).Error)
				preDeductAt(migration, 600, then.UnixMicro())
				requireServed(t, store, migration, 250, true)
				initMonth := func() {
					require.NoError(t, store.InitBucketTraffic(&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadTimestampUs: now}, quota))
				}
				if downloaded {
					initMonth()
				}
				recouped, err = store.RecoupBucketMigrationQuota(migration)
				require.NoError(t, err)
				require.Equal(t, uint64(350), recouped)
				requireMigrateProgress(t, store, migrateTestFinished, 600, 250, 350)
				if !downloaded {
					initMonth()
				}
				requireTraffic(month, 0, 0, 850)
			}
		})
	}
}

// The free quota that a bucket has left in the month after a migration was cancelled, with the downloads beside it.
func TestFreeQuotaAfterAMigrationOfTheLastMonth(t *testing.T) {
	monthStart, err := time.Parse("2006-01", GetCurrentYearMonth())
	require.NoError(t, err)
	then := monthStart.AddDate(0, -1, 14)
	quota := &spdb.BucketQuota{ChargedQuotaSize: 100}
	type step func(t *testing.T, store *SpDBImpl)
	download := func(size uint64) step {
		return func(t *testing.T, store *SpDBImpl) {
			require.NoError(t, store.CheckQuotaAndAddReadRecord(&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadSize: size, ReadTimestampUs: then.UnixMicro()}, quota))
		}
	}
	failInTheMonth := func(size uint64) step {
		return func(t *testing.T, store *SpDBImpl) {
			require.NoError(t, store.db.Transaction(func(tx *gorm.DB) error {
				var traffic BucketTrafficTable
				require.NoError(t, lockLatestTraffic(tx, migrateTestBucketID, &traffic))
				return returnConsumedQuota(tx, &traffic, size)
			}))
		}
	}
	failLater := func(size uint64) step {
		return func(t *testing.T, store *SpDBImpl) {
			require.NoError(t, store.UpdateExtraQuota(migrateTestBucketID, size, TimeToYearMonth(then)))
		}
	}
	start := func(t *testing.T, store *SpDBImpl) {
		opened, err := store.PreDeductBucketMigrationQuota(migrateTestMigration(8, 500),
			&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadSize: 200, ReadTimestampUs: then.UnixMicro()}, quota)
		require.NoError(t, err)
		require.True(t, opened)
	}
	cancel := func(want uint64) step {
		return func(t *testing.T, store *SpDBImpl) {
			recouped, err := store.RecoupBucketMigrationQuota(migrateTestMigration(8, 500))
			require.NoError(t, err)
			require.Equal(t, want, recouped)
			requireMigrateProgress(t, store, migrateTestFinished, 200, 0, want)
		}
	}
	nextMonth := func(t *testing.T, store *SpDBImpl) {
		require.NoError(t, store.InitBucketTraffic(&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadTimestampUs: GetCurrentTimestampUs()}, quota))
	}
	startTooEarly := func(t *testing.T, store *SpDBImpl) {
		_, err := store.PreDeductBucketMigrationQuota(migrateTestMigration(8, 500),
			&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadSize: 200, ReadTimestampUs: GetCurrentTimestampUs()}, quota)
		require.Error(t, err)
	}
	expire := func(wantKept ...string) step {
		return func(t *testing.T, store *SpDBImpl) {
			require.NoError(t, store.db.Create(&BucketTrafficTable{
				BucketID: migrateTestBucketID, Month: TimeToYearMonth(then.AddDate(0, -1, 0)), ModifiedTime: time.Now(),
			}).Error)
			require.NoError(t, store.DeleteExpiredBucketTraffic(GetCurrentYearMonth()))
			var kept []string
			require.NoError(t, store.db.Model(&BucketTrafficTable{}).Order("month").Pluck("month", &kept).Error)
			require.Equal(t, append(wantKept, GetCurrentYearMonth()), kept)
			require.NoError(t, store.DeleteExpiredBucketTraffic(GetCurrentYearMonth()))
		}
	}
	loseLastMonth := func(t *testing.T, store *SpDBImpl) {
		require.NoError(t, store.db.Delete(&BucketTrafficTable{}, "month = ?", TimeToYearMonth(then)).Error)
	}
	for _, tt := range []struct {
		name  string
		steps []step
		want  uint64
	}{
		{"no download", []step{start, nextMonth, cancel(100)}, 1000},
		{"a download after the start", []step{start, download(100), nextMonth, cancel(200)}, 1000},
		{"a download before the start", []step{download(100), start, nextMonth, cancel(200)}, 1000},
		{"a download of more than the charged quota", []step{start, download(250), nextMonth, cancel(200)}, 850},
		{"a failed download", []step{start, download(100), failInTheMonth(100), nextMonth, cancel(200)}, 1000},
		{"a failed download whose quota comes back in the next month", []step{start, download(100), nextMonth, failLater(100), cancel(100)}, 1000},
		{"a failed download whose quota comes back before the month has traffic", []step{start, download(100), failLater(100), nextMonth, cancel(100)}, 1000},
		{"a failed download whose quota comes back after the cancel", []step{start, download(100), nextMonth, cancel(200), failLater(100)}, 1000},
		{"only a failed download, of charged quota", []step{download(100), nextMonth, failLater(100)}, 1000},
		{"only a failed download, of free quota", []step{download(100), download(100), failLater(100), nextMonth}, 1000},
		{"a start after the month has changed", []step{nextMonth, start, cancel(200)}, 1000},
		{"a start before the month has traffic", []step{startTooEarly, nextMonth}, 1000},
		{"old traffic is deleted", []step{start, nextMonth, expire(TimeToYearMonth(then)), cancel(100), expire()}, 1000},
		{"the traffic of the last month is missing", []step{start, nextMonth, loseLastMonth, cancel(0)}, 900},
	} {
		t.Run(tt.name, func(t *testing.T) {
			user, password, address, name := migrateTestDatabase(t)
			store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
			require.NoError(t, err)
			require.NoError(t, store.db.Create(&BucketTrafficTable{
				BucketID: migrateTestBucketID, Month: TimeToYearMonth(then), FreeQuotaSize: 1000, ChargedQuotaSize: 100, ModifiedTime: time.Now(),
			}).Error)
			for _, step := range tt.steps {
				step(t, store)
			}
			var traffic BucketTrafficTable
			require.NoError(t, store.db.First(&traffic, "bucket_id = ? AND month = ?", migrateTestBucketID, GetCurrentYearMonth()).Error)
			require.Equal(t, tt.want, traffic.FreeQuotaSize)
			require.Zero(t, traffic.ReadConsumedSize)
			require.Zero(t, traffic.FreeQuotaConsumedSize)
		})
	}
}

// requireWaiting waits until the number of transactions that wait for a lock in the database, and of ends, is n.
func requireWaiting(t *testing.T, store *SpDBImpl, database string, ends chan error, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int
		require.NoError(t, store.db.Raw("SELECT COUNT(DISTINCT engine_transaction_id) FROM performance_schema.data_locks "+
			"WHERE lock_status = 'WAITING' AND object_schema = ?", database).Scan(&waiting).Error)
		return waiting+len(ends) == n
	}, 10*time.Second, 20*time.Millisecond)
}

// Quota of the last month can come back while the first download of this month adds its traffic. It is in the traffic of
// this month then, whichever of the two is first.
func TestQuotaReturnedWhileAMonthStarts(t *testing.T) {
	monthStart, err := time.Parse("2006-01", GetCurrentYearMonth())
	require.NoError(t, err)
	monthsAgo := func(n int) string { return TimeToYearMonth(monthStart.AddDate(0, -n, 0)) }
	giveBack := map[string]func(store *SpDBImpl) error{
		"of a migration": func(store *SpDBImpl) error {
			recouped, err := store.RecoupBucketMigrationQuota(migrateTestMigration(8, 500))
			if err == nil && recouped != 100 {
				err = fmt.Errorf("recouped %d", recouped)
			}
			return err
		},
		"of a download": func(store *SpDBImpl) error { return store.UpdateExtraQuota(migrateTestBucketID, 100, monthsAgo(1)) },
	}
	for name, returnQuota := range giveBack {
		for _, quotaFirst := range []bool{true, false} {
			for _, months := range []int{1, 2} {
				t.Run(fmt.Sprintf("%s, first %v, months %d", name, quotaFirst, months), func(t *testing.T) {
					user, password, address, name := migrateTestDatabase(t)
					store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
					require.NoError(t, err)
					for n := months; n > 0; n-- {
						require.NoError(t, store.db.Create(&BucketTrafficTable{
							BucketID: migrateTestBucketID, Month: monthsAgo(n), FreeQuotaConsumedSize: 300, FreeQuotaSize: 500, ModifiedTime: time.Now(),
						}).Error)
					}
					require.NoError(t, store.db.Create(&MigrateBucketProgressTable{
						BucketID: migrateTestBucketID, MigrationState: migrateTestPreDeducted, PreDeductedQuota: 300, ServedBytes: 200,
						PreDeductedDstSPID: 8, PreDeductedStartBlock: 500, PreDeductedMonth: monthsAgo(1),
					}).Error)

					// both wait for the traffic of the last month, one after the other
					holder := store.db.Begin()
					defer holder.Rollback()
					require.NoError(t, holder.Exec("SELECT * FROM bucket_traffic WHERE month = ? FOR UPDATE", monthsAgo(1)).Error)
					steps := []func() error{
						func() error { return returnQuota(store) },
						func() error {
							return store.InitBucketTraffic(&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadTimestampUs: GetCurrentTimestampUs()}, &spdb.BucketQuota{})
						},
					}
					if !quotaFirst {
						slices.Reverse(steps)
					}
					ends := make(chan error, len(steps))
					for i, step := range steps {
						go func() { ends <- step() }()
						requireWaiting(t, store, name, ends, i+1)
					}
					require.NoError(t, holder.Commit().Error)
					for range steps {
						require.NoError(t, <-ends)
					}

					var traffic BucketTrafficTable
					require.NoError(t, store.db.First(&traffic, "bucket_id = ? AND month = ?", migrateTestBucketID, GetCurrentYearMonth()).Error)
					require.Equal(t, uint64(600), traffic.FreeQuotaSize)
				})
			}
		}
	}
}

// However many notices of starts arrive at once, a migration has one pre-deduction, and the bucket one open pre-deduction:
// that of the latest migration.
func TestPreDeductBucketMigrationQuotaAtOnce(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	month := GetCurrentYearMonth()
	createMigrateTestTraffic(t, store, month, 0)
	_, err = store.QueryMigrateBucketState(migrateTestBucketID) // makes the row, as the manager does
	require.NoError(t, err)
	atOnce := func(migrations ...spdb.BucketMigration) (opened int) {
		t.Helper()
		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
			opens = make([]bool, len(migrations))
			errs  = make([]error, len(migrations))
		)
		for i, migration := range migrations {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				opens[i], errs[i] = preDeduct(store, migration, 100)
			}()
		}
		close(start)
		wg.Wait()
		for i := range migrations {
			if opens[i] {
				opened++
			}
			if !errors.Is(errs[i], ErrLaterMigration) {
				require.NoError(t, errs[i])
			}
		}
		return opened
	}
	first := migrateTestMigration(8, 500)
	require.Equal(t, 1, atOnce(first, first, first, first, first, first, first, first))
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
	requireReadConsumed(t, store, month, 100)

	require.Positive(t, atOnce(migrateTestMigration(8, 600), migrateTestMigration(9, 700), migrateTestMigration(10, 800)))
	requireMigrateProgress(t, store, migrateTestPreDeducted, 100, 0, 0)
	requireReadConsumed(t, store, month, 100)
	requireServed(t, store, migrateTestMigration(10, 800), 10, true)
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

		started, err := store.StartBucketMigrationGC(bucketID, 100)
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
		started, err := store.StartBucketMigrationGC(7, 100)
		require.NoError(t, err)
		require.True(t, started)
		require.Equal(t, int(srcGC), row(7).MigrationState)
	}
}

// The traffic of a month starts with the quota that a transaction gives back to the month before, also when this
// transaction has not ended yet.
func TestMonthStartsWhileQuotaIsReturned(t *testing.T) {
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	monthStart, err := time.Parse("2006-01", GetCurrentYearMonth())
	require.NoError(t, err)
	lastMonth := TimeToYearMonth(monthStart.AddDate(0, -1, 0))
	require.NoError(t, store.db.Create(&BucketTrafficTable{
		BucketID: migrateTestBucketID, Month: lastMonth, FreeQuotaConsumedSize: 300, FreeQuotaSize: 500, ModifiedTime: time.Now(),
	}).Error)

	refund := store.db.Begin()
	defer refund.Rollback()
	require.NoError(t, extraQuotaUpdate(migrateTestBucketID, 100, lastMonth)(refund))
	ends := make(chan error, 1)
	go func() {
		ends <- store.InitBucketTraffic(&spdb.ReadRecord{BucketID: migrateTestBucketID, ReadTimestampUs: GetCurrentTimestampUs()}, &spdb.BucketQuota{})
	}()
	requireWaiting(t, store, name, ends, 1)
	require.NoError(t, refund.Commit().Error)
	require.NoError(t, <-ends)

	var traffic BucketTrafficTable
	require.NoError(t, store.db.First(&traffic, "bucket_id = ? AND month = ?", migrateTestBucketID, GetCurrentYearMonth()).Error)
	require.Equal(t, uint64(600), traffic.FreeQuotaSize)
}

// The end of a migration starts no gc if the bucket came back and had a later migration, whether that one goes on or has
// ended. The block tells to which of the two migrations the end belongs.
func TestStartBucketMigrationGCAfterALaterMigration(t *testing.T) {
	const srcGC = int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING)
	user, password, address, name := migrateTestDatabase(t)
	store, err := NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	for i, tt := range []struct {
		name                       string
		state                      int
		startBlock, completedBlock uint64
		want                       error
	}{
		{name: "an earlier migration", state: migrateTestPreDeducted, startBlock: 500, completedBlock: 499, want: ErrLaterMigration},
		{name: "this migration", state: migrateTestPreDeducted, startBlock: 500, completedBlock: 501},
		{name: "this migration, in the block of its start", state: migrateTestPreDeducted, startBlock: 500, completedBlock: 500},
		{name: "a pre-deduction without a block", state: migrateTestPreDeducted, completedBlock: 499},
		{name: "an earlier migration, after the end of this one", state: migrateTestFinished, startBlock: 500, completedBlock: 499, want: ErrLaterMigration},
		{name: "an earlier migration, during the gc after this one", state: srcGC, startBlock: 500, completedBlock: 499, want: ErrLaterMigration},
		{name: "this migration, after its end", state: migrateTestFinished, startBlock: 500, completedBlock: 501},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := MigrateBucketProgressTable{BucketID: uint64(i + 1), MigrationState: tt.state, PreDeductedQuota: 100, PreDeductedDstSPID: 8, PreDeductedStartBlock: tt.startBlock, ServedBytes: 10}
			require.NoError(t, store.db.Create(&row).Error)
			started, err := store.StartBucketMigrationGC(row.BucketID, tt.completedBlock)
			require.ErrorIs(t, err, tt.want)
			require.Equal(t, tt.want == nil, started)
			want := tt.state
			if started {
				want = srcGC
			}
			var after MigrateBucketProgressTable
			require.NoError(t, store.db.First(&after, "bucket_id = ?", row.BucketID).Error)
			require.Equal(t, want, after.MigrationState)

			migration := spdb.BucketMigration{BucketID: row.BucketID, DstSPID: 8, StartBlock: tt.startBlock}
			if migration.StartBlock == 0 {
				return
			}
			counted, err := store.AddBucketMigrationServedBytes(migration, 1)
			require.NoError(t, err)
			require.Equal(t, want == migrateTestPreDeducted, counted, "an open pre-deduction stays open")
		})
	}
}
