package sqldb

import (
	"net"
	"os"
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

// oldVersionTestRecords returns the old versions that the store has, without their ids.
func oldVersionTestRecords(t *testing.T, store *SpDBImpl) []corespdb.OldVersion {
	t.Helper()
	oldVersions, err := store.ListOldVersion(0, time.Now().Unix(), 100)
	require.NoError(t, err)
	records := make([]corespdb.OldVersion, len(oldVersions))
	for i, oldVersion := range oldVersions {
		records[i] = *oldVersion
		records[i].ID = 0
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
	require.Equal(t, corespdb.OldVersion{ID: oldVersions[0].ID, ObjectID: oldVersionTestObjectID, RedundancyIndex: -1, Version: 0, PieceCount: 3}, *oldVersions[0])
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

		meta, err := store.GetSealedIntegrity(oldVersionTestObjectID, 2, hash.GenerateIntegrityHash(oldVersionTestChecksums(1, 2)))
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
