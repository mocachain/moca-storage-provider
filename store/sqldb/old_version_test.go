package sqldb

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
	"github.com/mocachain/moca-storage-provider/store/config"
)

// The tests in this file run on a MySQL server: the one that "make test-mysql" provides on 127.0.0.1:3306 (root/root),
// or the one that BLOCKSYNCER_TEST_DB_ADDRESS/_USER/_PASSWORD point at. They are skipped when nothing listens there.

const oldVersionTestObjectID = uint64(7)

func oldVersionTestEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// oldVersionTestConfig creates a database on the MySQL server of the tests and returns how to open it.
func oldVersionTestConfig(t *testing.T) *config.SQLDBConfig {
	cfg := &config.SQLDBConfig{
		User:    oldVersionTestEnv("BLOCKSYNCER_TEST_DB_USER", "root"),
		Passwd:  oldVersionTestEnv("BLOCKSYNCER_TEST_DB_PASSWORD", "root"),
		Address: oldVersionTestEnv("BLOCKSYNCER_TEST_DB_ADDRESS", "127.0.0.1:3306"),
	}
	conn, err := net.DialTimeout("tcp", cfg.Address, time.Second)
	if err != nil {
		t.Skipf("no mysql server at %s, 'make test-mysql' starts one: %v", cfg.Address, err)
	}
	_ = conn.Close()
	cfg.Database = test.CreateDatabase(t, cfg.User, cfg.Passwd, cfg.Address, "sqldb_old_version")
	return cfg
}

func oldVersionTestStore(t *testing.T) *SpDBImpl {
	store, err := NewSpDB(oldVersionTestConfig(t))
	require.NoError(t, err)
	return store
}

// oldVersionTestChecksums returns the piece checksums of a version that has the given number of pieces.
func oldVersionTestChecksums(version int64, pieces int) [][]byte {
	checksums := make([][]byte, pieces)
	for i := range checksums {
		checksums[i] = hash.GenerateChecksum([]byte{byte(version), byte(i)})
	}
	return checksums
}

// setOldVersionTestShadow stores the shadow integrity meta info of a version that has the given number of pieces.
func setOldVersionTestShadow(t *testing.T, store *SpDBImpl, redundancyIndex int32, version int64, pieces int) {
	t.Helper()
	require.NoError(t, store.SetShadowObjectIntegrity(&corespdb.ShadowIntegrityMeta{
		ObjectID:          oldVersionTestObjectID,
		RedundancyIndex:   redundancyIndex,
		IntegrityChecksum: hash.GenerateIntegrityHash(oldVersionTestChecksums(version, pieces)),
		PieceChecksumList: oldVersionTestChecksums(version, pieces),
		Version:           version,
		ObjectSize:        uint64(pieces),
	}))
}

// setOldVersionTestIntegrity stores the integrity meta info of a version that has the given number of pieces.
func setOldVersionTestIntegrity(t *testing.T, store *SpDBImpl, redundancyIndex int32, version int64, pieces int) {
	t.Helper()
	require.NoError(t, store.SetObjectIntegrity(&corespdb.IntegrityMeta{
		ObjectID:          oldVersionTestObjectID,
		RedundancyIndex:   redundancyIndex,
		IntegrityChecksum: hash.GenerateIntegrityHash(oldVersionTestChecksums(version, pieces)),
		PieceChecksumList: oldVersionTestChecksums(version, pieces),
		ObjectSize:        uint64(pieces),
		Version:           version,
	}))
}

// requireOldVersionTestIntegrity requires that the integrity meta info of the object is the one of the version.
func requireOldVersionTestIntegrity(t *testing.T, store *SpDBImpl, redundancyIndex int32, version int64, pieces int) {
	t.Helper()
	meta, err := store.GetObjectIntegrity(oldVersionTestObjectID, redundancyIndex)
	require.NoError(t, err)
	require.Equal(t, oldVersionTestChecksums(version, pieces), meta.PieceChecksumList)
	require.Equal(t, hash.GenerateIntegrityHash(oldVersionTestChecksums(version, pieces)), meta.IntegrityChecksum)
}

// oldVersionTestObject returns the object as the chain has it when the version, which has the given number of pieces, is
// sealed.
func oldVersionTestObject(version int64, pieces int) *storagetypes.ObjectInfo {
	checksum := hash.GenerateIntegrityHash(oldVersionTestChecksums(version, pieces))
	return &storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(oldVersionTestObjectID), Version: version, Checksums: [][]byte{checksum, checksum, checksum, checksum, checksum, checksum},
	}
}

// oldVersionTestRecords returns the old versions that the store has, without their ids.
func oldVersionTestRecords(t *testing.T, store *SpDBImpl) []corespdb.OldVersion {
	t.Helper()
	oldVersions, err := store.ListOldVersion(0, time.Now().Unix(), 100)
	require.NoError(t, err)
	records := make([]corespdb.OldVersion, len(oldVersions))
	for i, oldVersion := range oldVersions {
		records[i] = *oldVersion
		records[i].ID, records[i].ReplacedAt = 0, 0
	}
	return records
}

// A sealed update makes the checksums of the new version the row of the object at once, and records the version
// before it, with the redundancy index and the number of the pieces that the SP has of it.
func TestPromoteShadowObjectIntegrityRecordsTheOldVersion(t *testing.T) {
	cases := []struct {
		name     string
		oldIndex int32
		newIndex int32
	}{
		{"primary", -1, -1},
		{"secondary", 2, 2},
		{"secondary that the update moves to another redundancy index", 2, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := oldVersionTestStore(t)
			setOldVersionTestIntegrity(t, store, tc.oldIndex, 1, 3)
			setOldVersionTestShadow(t, store, tc.newIndex, 2, 2)

			// the version of the shadow integrity meta info is not the sealed one
			require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, tc.newIndex, 3))
			require.Empty(t, oldVersionTestRecords(t, store))
			requireOldVersionTestIntegrity(t, store, tc.oldIndex, 1, 3)

			require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, tc.newIndex, 2))

			requireOldVersionTestIntegrity(t, store, tc.newIndex, 2, 2)
			_, err := store.GetShadowObjectIntegrity(oldVersionTestObjectID, tc.newIndex)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			if tc.oldIndex != tc.newIndex {
				_, err = store.GetObjectIntegrity(oldVersionTestObjectID, tc.oldIndex)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			require.Equal(t, []corespdb.OldVersion{
				{ObjectID: oldVersionTestObjectID, RedundancyIndex: tc.oldIndex, Version: 1, PieceCount: 3},
			}, oldVersionTestRecords(t, store))
		})
	}
}

// Without a row of the version before, there are no pieces to delete later.
func TestPromoteShadowObjectIntegrityWithoutVersionBefore(t *testing.T) {
	store := oldVersionTestStore(t)
	setOldVersionTestShadow(t, store, 2, 1, 2)

	require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, 2, 1))

	requireOldVersionTestIntegrity(t, store, 2, 1, 2)
	require.Empty(t, oldVersionTestRecords(t, store))
}

// The record of an old version is still there when the SP starts again, and it is listed from the time at which the
// version was replaced. An SP that stopped before it deleted the shadow integrity meta info promotes it again after
// the start, and that leaves the record as it is.
func TestOldVersionSurvivesRestart(t *testing.T) {
	cfg := oldVersionTestConfig(t)
	store, err := NewSpDB(cfg)
	require.NoError(t, err)
	setOldVersionTestIntegrity(t, store, -1, 0, 3)
	setOldVersionTestShadow(t, store, -1, 1, 2)
	require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, -1, 1))
	replacedAt := time.Now().Unix() - 600
	require.NoError(t, store.db.Model(&OldVersionTable{}).Where("object_id = ?", oldVersionTestObjectID).Update("replaced_at", replacedAt).Error)
	sqlDB, err := store.db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	store, err = NewSpDB(cfg)
	require.NoError(t, err)
	setOldVersionTestShadow(t, store, -1, 1, 2)
	require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, -1, 1))

	requireOldVersionTestIntegrity(t, store, -1, 1, 2)
	oldVersions, err := store.ListOldVersion(0, replacedAt-1, 10)
	require.NoError(t, err)
	require.Empty(t, oldVersions)
	oldVersions, err = store.ListOldVersion(0, replacedAt, 10)
	require.NoError(t, err)
	require.Len(t, oldVersions, 1)
	require.Equal(t, corespdb.OldVersion{ID: oldVersions[0].ID, ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 0, PieceCount: 3, ReplacedAt: replacedAt}, *oldVersions[0])
	oldVersion, err := store.GetOldVersion(oldVersionTestObjectID, -1, 0)
	require.NoError(t, err)
	require.Equal(t, oldVersions[0], oldVersion)
	_, err = store.GetOldVersion(oldVersionTestObjectID, -1, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// Each update that is sealed leaves one old version. They are listed in the order in which they were replaced, a
// few at a time, and a deleted one is not listed again.
func TestOldVersionsOfSeveralUpdates(t *testing.T) {
	store := oldVersionTestStore(t)
	setOldVersionTestIntegrity(t, store, -1, 0, 1)
	for version := int64(1); version <= 3; version++ {
		setOldVersionTestShadow(t, store, -1, version, int(version)+1)
		require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, -1, version))
	}
	// the next update is not sealed
	setOldVersionTestShadow(t, store, -1, 4, 5)

	requireOldVersionTestIntegrity(t, store, -1, 3, 4)
	require.Equal(t, []corespdb.OldVersion{
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 0, PieceCount: 1},
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 1, PieceCount: 2},
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 2, PieceCount: 3},
	}, oldVersionTestRecords(t, store))

	now := time.Now().Unix()
	firstTwo, err := store.ListOldVersion(0, now, 2)
	require.NoError(t, err)
	require.Len(t, firstTwo, 2)
	rest, err := store.ListOldVersion(firstTwo[1].ID, now, 2)
	require.NoError(t, err)
	require.Len(t, rest, 1)
	require.Equal(t, int64(2), rest[0].Version)
	afterLast, err := store.ListOldVersion(rest[0].ID, now, 2)
	require.NoError(t, err)
	require.Empty(t, afterLast)

	require.NoError(t, store.DeleteOldVersion(oldVersionTestObjectID, -1, 1))
	require.Equal(t, []corespdb.OldVersion{
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 0, PieceCount: 1},
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 2, PieceCount: 3},
	}, oldVersionTestRecords(t, store))
}

// The shadow integrity meta info of a sealed update also becomes the row of the object when the SP is asked for the
// checksums of the sealed object, or when the next update of the object arrives. Both record the old version.
func TestOldVersionOfLatePromotion(t *testing.T) {
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(oldVersionTestObjectID), Version: 2, IsUpdating: true}
	next := &corespdb.IntegrityMeta{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(2, 1), ObjectSize: 1}
	want := []corespdb.OldVersion{{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 0, PieceCount: 3}}

	t.Run("the checksums of the sealed object", func(t *testing.T) {
		store := oldVersionTestStore(t)
		setOldVersionTestIntegrity(t, store, 2, 0, 3)
		setOldVersionTestShadow(t, store, 2, 1, 2)

		meta, err := store.GetSealedIntegrity(oldVersionTestObject(1, 2), 2)
		require.NoError(t, err)
		require.Equal(t, oldVersionTestChecksums(1, 2), meta.PieceChecksumList)

		requireOldVersionTestIntegrity(t, store, 2, 1, 2)
		require.Equal(t, want, oldVersionTestRecords(t, store))
	})
	t.Run("the next update", func(t *testing.T) {
		store := oldVersionTestStore(t)
		setOldVersionTestIntegrity(t, store, 2, 0, 3)
		setOldVersionTestShadow(t, store, 2, 1, 2)

		require.NoError(t, store.SetPendingIntegrity(object, next))

		requireOldVersionTestIntegrity(t, store, 2, 1, 2)
		require.Equal(t, want, oldVersionTestRecords(t, store))
		shadow, err := store.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
		require.NoError(t, err)
		require.Equal(t, int64(2), shadow.Version)
	})
}

// The shadow row of an update that never became the row of the object is recorded as an old version when the shadow row
// of a later update replaces it. The one of a later update stays.
func TestOldVersionOfReplacedShadow(t *testing.T) {
	store := oldVersionTestStore(t)
	setOldVersionTestIntegrity(t, store, 4, 2, 3)
	setOldVersionTestShadow(t, store, 2, 1, 2)
	pending := func(version int64) error {
		object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(oldVersionTestObjectID), Version: version, IsUpdating: true}
		return store.SetPendingIntegrity(object, &corespdb.IntegrityMeta{
			ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(version, 1), ObjectSize: 1,
		})
	}
	want := []corespdb.OldVersion{{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 1, PieceCount: 2}}

	// the second call is a repeated upload of the same update
	for range 2 {
		require.NoError(t, pending(3))
		require.Equal(t, want, oldVersionTestRecords(t, store))
	}
	require.ErrorIs(t, pending(2), errLaterUpdate)

	require.Equal(t, want, oldVersionTestRecords(t, store))
	requireOldVersionTestIntegrity(t, store, 4, 2, 3)
	shadow, err := store.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
	require.NoError(t, err)
	require.Equal(t, int64(3), shadow.Version)
	require.Equal(t, oldVersionTestChecksums(3, 1), shadow.PieceChecksumList)

	// the integrity checksum of a finished upload is only set on the row of its version
	for _, version := range []int64{3, 2} {
		object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(oldVersionTestObjectID), Version: version, IsUpdating: true}
		require.NoError(t, store.SetPendingIntegrityChecksum(object, 2, []byte{byte(version)}))
	}
	shadow, err = store.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
	require.NoError(t, err)
	require.Equal(t, []byte{3}, shadow.IntegrityChecksum)
}

// The old version gets the version of the row that is replaced: the SP might not store every version. All rows of
// earlier versions become old versions.
func TestOldVersionsOfSkippedVersions(t *testing.T) {
	store := oldVersionTestStore(t)
	setOldVersionTestIntegrity(t, store, 2, 0, 1)
	setOldVersionTestIntegrity(t, store, 4, 2, 3)
	setOldVersionTestShadow(t, store, 1, 5, 2)

	require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, 1, 5))

	requireOldVersionTestIntegrity(t, store, 1, 5, 2)
	require.Equal(t, []corespdb.OldVersion{
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 0, PieceCount: 1},
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: 4, Version: 2, PieceCount: 3},
	}, oldVersionTestRecords(t, store))
	for _, redundancyIndex := range []int32{2, 4} {
		_, err := store.GetObjectIntegrity(oldVersionTestObjectID, redundancyIndex)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
}

// A database without the version column gets it at the start. A row without a version is the one of the version before
// the update that replaces it.
func TestOldVersionOfRowWithoutVersion(t *testing.T) {
	cfg := oldVersionTestConfig(t)
	store, err := NewSpDB(cfg)
	require.NoError(t, err)
	setOldVersionTestIntegrity(t, store, 2, 2, 3)
	require.NoError(t, store.db.Exec("ALTER TABLE integrity_meta_00 DROP COLUMN version").Error)
	sqlDB, err := store.db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	store, err = NewSpDB(cfg)
	require.NoError(t, err)
	requireOldVersionTestIntegrity(t, store, 2, 2, 3)
	meta, err := store.GetObjectIntegrity(oldVersionTestObjectID, 2)
	require.NoError(t, err)
	require.Equal(t, corespdb.UnknownVersion, meta.Version)

	setOldVersionTestShadow(t, store, 4, 3, 2)
	require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, 4, 3))
	requireOldVersionTestIntegrity(t, store, 4, 3, 2)
	require.Equal(t, []corespdb.OldVersion{
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 2, PieceCount: 3},
	}, oldVersionTestRecords(t, store))
}

// The checksums that the SP makes for the sealed version, from its pieces, in a recovery or in a migration, replace the
// ones of an earlier version like an update does. They leave a row for another redundancy index that has the same
// version or none. They don't replace a later version: then their own version is an old one.
func TestSetSealedIntegrity(t *testing.T) {
	sealed := func(redundancyIndex int32, version int64, pieces int) *corespdb.IntegrityMeta {
		return &corespdb.IntegrityMeta{
			ObjectID:          oldVersionTestObjectID,
			RedundancyIndex:   redundancyIndex,
			IntegrityChecksum: hash.GenerateIntegrityHash(oldVersionTestChecksums(version, pieces)),
			PieceChecksumList: oldVersionTestChecksums(version, pieces),
			Version:           version,
		}
	}
	replaced := func(redundancyIndex int32, version int64) []corespdb.OldVersion {
		return []corespdb.OldVersion{{ObjectID: oldVersionTestObjectID, RedundancyIndex: redundancyIndex, Version: version, PieceCount: 3}}
	}
	refused := []corespdb.OldVersion{{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 3, PieceCount: 2}}
	cases := []struct {
		name       string
		index      int32
		version    int64
		want       []corespdb.OldVersion
		keepsIndex bool
		isRefused  bool
	}{
		{"an earlier version", 2, 1, replaced(2, 1), false, false},
		{"an earlier version for another redundancy index", 4, 1, replaced(4, 1), false, false},
		{"no version", 2, corespdb.UnknownVersion, replaced(2, 2), false, false},
		{"no version for another redundancy index", 4, corespdb.UnknownVersion, []corespdb.OldVersion{}, true, false},
		{"the same version", 2, 3, []corespdb.OldVersion{}, false, false},
		{"the same version for another redundancy index", 4, 3, []corespdb.OldVersion{}, true, false},
		{"a later version", 2, 4, refused, true, true},
		{"a later version for another redundancy index", 4, 4, refused, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := oldVersionTestStore(t)
			setOldVersionTestIntegrity(t, store, tc.index, tc.version, 3)

			require.NoError(t, store.SetSealedIntegrity(sealed(2, 3, 2)))

			require.Equal(t, tc.want, oldVersionTestRecords(t, store))
			if tc.keepsIndex {
				requireOldVersionTestIntegrity(t, store, tc.index, tc.version, 3)
			}
			if !tc.isRefused {
				requireOldVersionTestIntegrity(t, store, 2, 3, 2)
			}
		})
	}
}

// Several callers make the same shadow row the row of the object at once: the manager after the seal, the gc task and a
// challenge. One of them does it, and the old version has the number of the pieces of the version before.
func TestPromoteShadowObjectIntegrityAtOnce(t *testing.T) {
	store := oldVersionTestStore(t)
	setOldVersionTestIntegrity(t, store, -1, 0, 1)
	want := []corespdb.OldVersion{}
	for version := int64(1); version <= 20; version++ {
		pieces := int(version)%3 + 2
		setOldVersionTestShadow(t, store, -1, version, pieces)
		before, err := store.GetObjectIntegrity(oldVersionTestObjectID, -1)
		require.NoError(t, err)
		want = append(want, corespdb.OldVersion{
			ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: version - 1, PieceCount: uint32(len(before.PieceChecksumList)),
		})
		start, errs := make(chan struct{}), make(chan error)
		for i := 0; i < 8; i++ {
			go func() {
				<-start
				if i%2 == 0 {
					errs <- store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, -1, version)
					return
				}
				_, err := store.GetSealedIntegrity(oldVersionTestObject(version, pieces), -1)
				errs <- err
			}()
		}
		close(start)
		for i := 0; i < 8; i++ {
			require.NoError(t, <-errs)
		}
		requireOldVersionTestIntegrity(t, store, -1, version, pieces)
		require.Equal(t, want, oldVersionTestRecords(t, store))
	}
}

// Two of three segments have a checksum of version 1 when version 2 stores its checksum of the second one.
func TestListReplicatePieceSegmentsOfVersion(t *testing.T) {
	store := oldVersionTestStore(t)
	for _, record := range []struct {
		segment uint32
		version int64
	}{{0, 1}, {1, 1}, {1, 2}} {
		require.NoError(t, store.SetReplicatePieceChecksum(oldVersionTestObjectID, record.segment, -1, []byte("checksum"), record.version))
	}
	for version, want := range map[int64][]uint32{1: {0}, 2: {1}, 3: {}} {
		segments, err := store.ListReplicatePieceSegments(oldVersionTestObjectID, -1, version)
		require.NoError(t, err)
		require.Equal(t, want, segments, "version %d", version)
	}
}

// afterOldVersionTestRead runs the function once, after the first read of the table in a transaction.
func afterOldVersionTestRead(t *testing.T, store *SpDBImpl, table string, run func()) {
	t.Helper()
	var hasRun atomic.Bool
	require.NoError(t, store.db.Callback().Query().After("gorm:query").Register("after_read", func(tx *gorm.DB) {
		if _, isTx := tx.Statement.ConnPool.(gorm.TxCommitter); isTx && tx.Statement.Table == table && !hasRun.Swap(true) {
			run()
		}
	}))
}

// The checksums of a later version stay when a caller continues with an earlier one.
func TestLaterVersionStays(t *testing.T) {
	t.Run("the shadow row of an earlier version", func(t *testing.T) {
		store := oldVersionTestStore(t)
		setOldVersionTestIntegrity(t, store, 4, 2, 3)
		setOldVersionTestShadow(t, store, 2, 1, 1)

		require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, 2, 1))

		requireOldVersionTestIntegrity(t, store, 4, 2, 3)
		_, err := store.GetObjectIntegrity(oldVersionTestObjectID, 2)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = store.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Equal(t, []corespdb.OldVersion{
			{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 1, PieceCount: 1},
		}, oldVersionTestRecords(t, store))
	})
	t.Run("a later row that is inserted after the read", func(t *testing.T) {
		store := oldVersionTestStore(t)
		afterOldVersionTestRead(t, store, "integrity_meta_00", func() { setOldVersionTestIntegrity(t, store, 2, 2, 3) })

		require.NoError(t, store.SetSealedIntegrity(&corespdb.IntegrityMeta{
			ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(1, 1), Version: 1,
		}))

		requireOldVersionTestIntegrity(t, store, 2, 2, 3)
		meta, err := store.GetObjectIntegrity(oldVersionTestObjectID, 2)
		require.NoError(t, err)
		require.Equal(t, int64(2), meta.Version)
		require.Equal(t, []corespdb.OldVersion{
			{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 1, PieceCount: 1},
		}, oldVersionTestRecords(t, store))
	})
	t.Run("the shadow row of the next update", func(t *testing.T) {
		store := oldVersionTestStore(t)
		setOldVersionTestIntegrity(t, store, 2, 0, 3)
		setOldVersionTestShadow(t, store, 2, 1, 2)
		// the upload of the next update waits for the transaction
		next, done := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(oldVersionTestObjectID), Version: 2, IsUpdating: true}, make(chan error)
		afterOldVersionTestRead(t, store, "shadow_integrity_meta", func() {
			go func() {
				done <- store.SetPendingIntegrity(next, &corespdb.IntegrityMeta{
					ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(2, 1), ObjectSize: 1,
				})
			}()
			time.Sleep(200 * time.Millisecond)
		})

		require.NoError(t, store.PromoteShadowObjectIntegrity(oldVersionTestObjectID, 2, 1))
		require.NoError(t, <-done)

		requireOldVersionTestIntegrity(t, store, 2, 1, 2)
		shadow, err := store.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
		require.NoError(t, err)
		require.Equal(t, int64(2), shadow.Version)
		require.Equal(t, []corespdb.OldVersion{
			{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 0, PieceCount: 3},
		}, oldVersionTestRecords(t, store))
	})
}

// Several callers save the checksums of different versions at once while the SP has no row yet. The latest version stays,
// and each version before it that was saved is recorded.
func TestFirstRowsAtOnce(t *testing.T) {
	const versions = 6
	for name, save := range map[string]func(*SpDBImpl, int64) error{
		"uploads of updates": func(store *SpDBImpl, version int64) error {
			object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(oldVersionTestObjectID), Version: 2 * version, IsUpdating: true}
			return store.SetPendingIntegrity(object, &corespdb.IntegrityMeta{
				ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(2*version, 1), ObjectSize: 1,
			})
		},
		"sealed versions": func(store *SpDBImpl, version int64) error {
			return store.SetSealedIntegrity(&corespdb.IntegrityMeta{
				ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(2*version, 1), Version: 2 * version,
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := oldVersionTestStore(t)
			for range 20 {
				for _, table := range []string{"integrity_meta_00", ShadowIntegrityMetaTableName, "old_version"} {
					require.NoError(t, store.db.Exec("DELETE FROM "+table).Error)
				}
				start, saved := make(chan struct{}), make([]error, versions+1)
				var wg sync.WaitGroup
				for version := 1; version <= versions; version++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						saved[version] = save(store, int64(version))
					}()
				}
				close(start)
				wg.Wait()

				want := []int64{}
				for version := 1; version < versions; version++ {
					if saved[version] == nil {
						want = append(want, int64(2*version))
					} else {
						require.ErrorIs(t, saved[version], errLaterUpdate)
					}
				}
				require.NoError(t, saved[versions])
				got := []int64{}
				for _, record := range oldVersionTestRecords(t, store) {
					got = append(got, record.Version)
				}
				require.ElementsMatch(t, want, got)
				var latest int64
				require.NoError(t, store.db.Raw("SELECT version FROM integrity_meta_00 UNION SELECT version FROM "+ShadowIntegrityMetaTableName).Scan(&latest).Error)
				require.Equal(t, int64(2*versions), latest)
			}
		})
	}
}

// Two transactions that lock the same two rows in opposite order both finish.
func TestIntegrityTransactionAfterDeadlock(t *testing.T) {
	store := oldVersionTestStore(t)
	for _, redundancyIndex := range []int32{0, 1} {
		setOldVersionTestShadow(t, store, redundancyIndex, 1, 1)
	}
	var firstLocks sync.WaitGroup
	firstLocks.Add(2)
	var attempts atomic.Int32
	run := func(first, second int32) error {
		var once sync.Once
		return store.integrityTransaction(func(tx *gorm.DB) error {
			attempts.Add(1)
			for _, redundancyIndex := range []int32{first, second} {
				err := tx.Table(ShadowIntegrityMetaTableName).Where("object_id = ? and redundancy_index = ?", oldVersionTestObjectID, redundancyIndex).
					UpdateColumn("object_size", gorm.Expr("object_size + 1")).Error
				if err != nil {
					return err
				}
				once.Do(func() {
					firstLocks.Done()
					firstLocks.Wait()
				})
			}
			return nil
		})
	}

	done := make(chan error)
	go func() { done <- run(0, 1) }()
	require.NoError(t, run(1, 0))
	require.NoError(t, <-done)

	require.Equal(t, int32(3), attempts.Load())
	for _, redundancyIndex := range []int32{0, 1} {
		shadow, err := store.GetShadowObjectIntegrity(oldVersionTestObjectID, redundancyIndex)
		require.NoError(t, err)
		require.Equal(t, uint64(3), shadow.ObjectSize)
	}
}

// A save for another redundancy index that comes in between keeps one row for the object, of the later version.
func TestFirstRowsForOtherRedundancyIndex(t *testing.T) {
	store := oldVersionTestStore(t)
	afterOldVersionTestRead(t, store, "integrity_meta_00", func() { setOldVersionTestIntegrity(t, store, 4, 2, 3) })

	require.NoError(t, store.SetSealedIntegrity(&corespdb.IntegrityMeta{
		ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(1, 1), Version: 1,
	}))

	requireOldVersionTestIntegrity(t, store, 4, 2, 3)
	_, err := store.GetObjectIntegrity(oldVersionTestObjectID, 2)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, []corespdb.OldVersion{
		{ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, Version: 1, PieceCount: 1},
	}, oldVersionTestRecords(t, store))
}

// The shadow row of an update that is not sealed stays, also if the update has the same data as the sealed version.
func TestGetSealedIntegrityLeavesUnsealedUpdate(t *testing.T) {
	store := oldVersionTestStore(t)
	require.NoError(t, store.SetShadowObjectIntegrity(&corespdb.ShadowIntegrityMeta{
		ObjectID: oldVersionTestObjectID, RedundancyIndex: 2, PieceChecksumList: oldVersionTestChecksums(1, 2), Version: 2, ObjectSize: 2,
	}))

	_, err := store.GetSealedIntegrity(oldVersionTestObject(1, 2), 2)

	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	shadow, err := store.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), shadow.Version)
}
