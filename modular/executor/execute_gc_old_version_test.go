package executor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	corepiecestore "github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
	"github.com/mocachain/moca-storage-provider/modular/manager"
	"github.com/mocachain/moca-storage-provider/store/config"
	psclient "github.com/mocachain/moca-storage-provider/store/piecestore/client"
	"github.com/mocachain/moca-storage-provider/store/piecestore/storage"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
)

// The tests in this file run on a MySQL server: the one that "make test-mysql" provides on 127.0.0.1:3306 (root/root),
// or the one that BLOCKSYNCER_TEST_DB_ADDRESS/_USER/_PASSWORD point at. They are skipped when nothing listens there.

const oldVersionTestObjectID = uint64(7)

// oldVersionTest is an SP with its database on the MySQL server of the tests and its pieces in memory, and the object
// of the tests as the chain has it: nil when it is deleted.
type oldVersionTest struct {
	t      *testing.T
	cfg    *config.SQLDBConfig
	pieces corepiecestore.PieceStore
	object *storagetypes.ObjectInfo

	e  *ExecuteModular
	db *sqldb.SpDBImpl
}

func oldVersionTestEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func newOldVersionTest(t *testing.T) *oldVersionTest {
	o := &oldVersionTest{t: t, object: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(oldVersionTestObjectID)}}
	o.cfg = &config.SQLDBConfig{
		User:    oldVersionTestEnv("BLOCKSYNCER_TEST_DB_USER", "root"),
		Passwd:  oldVersionTestEnv("BLOCKSYNCER_TEST_DB_PASSWORD", "root"),
		Address: oldVersionTestEnv("BLOCKSYNCER_TEST_DB_ADDRESS", "127.0.0.1:3306"),
	}
	conn, err := net.DialTimeout("tcp", o.cfg.Address, time.Second)
	if err != nil {
		t.Skipf("no mysql server at %s, 'make test-mysql' starts one: %v", o.cfg.Address, err)
	}
	_ = conn.Close()
	o.cfg.Database = test.CreateDatabase(t, o.cfg.User, o.cfg.Passwd, o.cfg.Address, "executor_old_version")
	o.pieces, err = psclient.NewStoreClient(&storage.PieceStoreConfig{
		Store: storage.ObjectStorageConfig{Storage: storage.MemoryStore, BucketURL: "mock", IAMType: storage.AKSKIAMType},
	})
	require.NoError(t, err)
	o.start()
	return o
}

// start starts the SP on its database and its pieces. A second call is a restart.
func (o *oldVersionTest) start() {
	var err error
	o.db, err = sqldb.NewSpDB(o.cfg)
	require.NoError(o.t, err)
	chain := consensus.NewMockConsensus(gomock.NewController(o.t))
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), fmt.Sprint(oldVersionTestObjectID)).DoAndReturn(
		func(context.Context, string) (*storagetypes.ObjectInfo, error) {
			if o.object == nil {
				return nil, errors.New("No such object")
			}
			return o.object, nil
		}).AnyTimes()
	o.e = setup(o.t)
	o.e.baseApp.SetGfSpDB(o.db)
	o.e.baseApp.SetPieceStore(o.pieces)
	o.e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	o.e.baseApp.SetConsensus(chain)
}

func (o *oldVersionTest) pieceKey(redundancyIndex int32, version int64, segment int) string {
	return o.e.baseApp.PieceOp().ChallengePieceKey(oldVersionTestObjectID, uint32(segment), redundancyIndex, version)
}

func oldVersionTestPiece(version int64, segment int) []byte {
	return []byte(fmt.Sprintf("version %d segment %d", version, segment))
}

func oldVersionTestChecksums(version int64, segments int) [][]byte {
	checksums := make([][]byte, segments)
	for segment := range checksums {
		checksums[segment] = hash.GenerateChecksum(oldVersionTestPiece(version, segment))
	}
	return checksums
}

// upload stores the pieces and the checksums of a version of the object for a redundancy index: version 0 as the
// version that the object was created with, a later one as an update of the object that is not sealed yet.
func (o *oldVersionTest) upload(redundancyIndex int32, version int64, segments int) {
	o.t.Helper()
	for segment := 0; segment < segments; segment++ {
		require.NoError(o.t, o.pieces.PutPiece(context.Background(), o.pieceKey(redundancyIndex, version, segment), oldVersionTestPiece(version, segment)))
	}
	checksums := oldVersionTestChecksums(version, segments)
	if version == 0 {
		require.NoError(o.t, o.db.SetObjectIntegrity(&corespdb.IntegrityMeta{
			ObjectID: oldVersionTestObjectID, RedundancyIndex: redundancyIndex, PieceChecksumList: checksums,
			IntegrityChecksum: hash.GenerateIntegrityHash(checksums), ObjectSize: uint64(segments),
		}))
		return
	}
	o.object.IsUpdating = true
	require.NoError(o.t, o.db.SetShadowObjectIntegrity(&corespdb.ShadowIntegrityMeta{
		ObjectID: oldVersionTestObjectID, RedundancyIndex: redundancyIndex, PieceChecksumList: checksums,
		IntegrityChecksum: hash.GenerateIntegrityHash(checksums), ObjectSize: uint64(segments), Version: version,
	}))
}

// gc runs the gc stale version object task that the manager pushes at the given time for a shadow integrity meta.
func (o *oldVersionTest) gc(meta *corespdb.ShadowIntegrityMeta, createTime time.Time) {
	o.t.Helper()
	task := &gfsptask.GfSpGCStaleVersionObjectTask{}
	task.InitGCStaleVersionObjectTask(0, meta.ObjectID, meta.RedundancyIndex, meta.IntegrityChecksum, meta.PieceChecksumList,
		meta.Version, meta.ObjectSize, 0)
	task.SetCreateTime(createTime.Unix())
	require.NoError(o.t, o.e.gcStaleVersionObjectFromShadowIntegrityMeta(context.Background(), task))
}

// gcShadow runs the gc stale version object task of the shadow integrity meta of a redundancy index.
func (o *oldVersionTest) gcShadow(redundancyIndex int32) {
	o.t.Helper()
	shadow, err := o.db.GetShadowObjectIntegrity(oldVersionTestObjectID, redundancyIndex)
	require.NoError(o.t, err)
	o.gc(shadow, time.Now())
}

// seal seals the update of the object to the version, and runs the gc stale version object tasks that the manager
// pushes after the seal.
func (o *oldVersionTest) seal(version int64, redundancyIndexes ...int32) {
	o.t.Helper()
	o.object.Version, o.object.IsUpdating = version, false
	for _, redundancyIndex := range redundancyIndexes {
		o.gcShadow(redundancyIndex)
	}
}

// stored returns how many of the pieces of a version the SP can read, the way a download of that version does.
func (o *oldVersionTest) stored(redundancyIndex int32, version int64, segments int) int {
	o.t.Helper()
	stored := 0
	for segment := 0; segment < segments; segment++ {
		piece, err := o.pieces.GetPiece(context.Background(), o.pieceKey(redundancyIndex, version, segment), 0, -1)
		if err == nil {
			require.Equal(o.t, oldVersionTestPiece(version, segment), piece)
			stored++
		}
	}
	return stored
}

// requireIntegrity requires that the integrity meta of the object is the one of the version.
func (o *oldVersionTest) requireIntegrity(redundancyIndex int32, version int64, segments int) {
	o.t.Helper()
	meta, err := o.db.GetObjectIntegrity(oldVersionTestObjectID, redundancyIndex)
	require.NoError(o.t, err)
	require.Equal(o.t, oldVersionTestChecksums(version, segments), meta.PieceChecksumList)
}

// gcOldVersions runs the gc stale version object tasks that the manager pushes when the given time has passed since
// now: those of the old versions whose keep time is over by then. It returns how many these are.
func (o *oldVersionTest) gcOldVersions(passed time.Duration) int {
	o.t.Helper()
	now := time.Now().Add(passed)
	replacedAt := now.Unix() - int64(manager.DefaultGCStaleVersionKeepTime)
	oldVersions, err := o.db.ListOldVersion(0, replacedAt, 100)
	require.NoError(o.t, err)
	for _, oldVersion := range oldVersions {
		o.gc(&corespdb.ShadowIntegrityMeta{
			ObjectID:          oldVersion.ObjectID,
			RedundancyIndex:   oldVersion.RedundancyIndex,
			PieceChecksumList: make([][]byte, oldVersion.PieceCount),
			Version:           oldVersion.Version,
		}, now)
	}
	return len(oldVersions)
}

// An update of an object is sealed while a download of the version before runs. The checksums of the new version
// are the integrity meta of the object at once. The download still reads all its pieces, also after a restart of the
// SP, and when the keep time is over the pieces of the version before are deleted.
func TestGCStaleVersionKeepsOldVersionForRunningDownloads(t *testing.T) {
	const primary = corepiecestore.PrimarySPRedundancyIndex
	cases := []struct {
		name string
		old  []int32
		new  []int32
	}{
		{"primary", []int32{primary}, []int32{primary}},
		{"secondary", []int32{2}, []int32{2}},
		{"secondary that the update moves to another redundancy index", []int32{2}, []int32{4}},
		{"primary that is a secondary too", []int32{primary, 2}, []int32{primary, 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := newOldVersionTest(t)
			for i := range tc.old {
				o.upload(tc.old[i], 0, 3)
				o.upload(tc.new[i], 1, 2)
			}

			o.seal(1, tc.new...)

			for i := range tc.old {
				o.requireIntegrity(tc.new[i], 1, 2)
				require.Equal(t, 2, o.stored(tc.new[i], 1, 2))
				require.Equal(t, 3, o.stored(tc.old[i], 0, 3), "the pieces of the version before, right after the seal")
			}

			o.start()
			require.Zero(t, o.gcOldVersions(time.Duration(manager.DefaultGCStaleVersionKeepTime-60)*time.Second))
			for i := range tc.old {
				require.Equal(t, 3, o.stored(tc.old[i], 0, 3), "the pieces of the version before, within the keep time")
			}

			require.Equal(t, len(tc.old), o.gcOldVersions(time.Duration(manager.DefaultGCStaleVersionKeepTime)*time.Second))
			for i := range tc.old {
				require.Zero(t, o.stored(tc.old[i], 0, 3), "the pieces of the version before, after the keep time")
				require.Equal(t, 2, o.stored(tc.new[i], 1, 2))
				o.requireIntegrity(tc.new[i], 1, 2)
			}
			require.Zero(t, o.gcOldVersions(24*time.Hour))
		})
	}
}

// Several updates of an object are sealed within the keep time, and one more is being uploaded. Every version
// before the sealed one is deleted in the end. The sealed one and the one that is being uploaded stay.
func TestGCStaleVersionDeletesOldVersionsOfSeveralUpdates(t *testing.T) {
	const primary = corepiecestore.PrimarySPRedundancyIndex
	o := newOldVersionTest(t)
	o.upload(primary, 0, 1)
	for version := int64(1); version <= 3; version++ {
		o.upload(primary, version, int(version)+1)
		o.seal(version, primary)
	}
	o.upload(primary, 4, 5)
	o.gcShadow(primary)
	for version := int64(0); version <= 4; version++ {
		require.Equal(t, int(version)+1, o.stored(primary, version, int(version)+1))
	}

	require.Equal(t, 3, o.gcOldVersions(time.Duration(manager.DefaultGCStaleVersionKeepTime)*time.Second))

	for version := int64(0); version <= 2; version++ {
		require.Zero(t, o.stored(primary, version, int(version)+1))
	}
	require.Equal(t, 4, o.stored(primary, 3, 4))
	require.Equal(t, 5, o.stored(primary, 4, 5))
	o.requireIntegrity(primary, 3, 4)
	shadow, err := o.db.GetShadowObjectIntegrity(oldVersionTestObjectID, primary)
	require.NoError(t, err)
	require.Equal(t, int64(4), shadow.Version)
	require.Zero(t, o.gcOldVersions(24*time.Hour))
}

// The task of a shadow integrity meta waits in the queue until its version is sealed and the next update replaces it. The
// version is an old version then: its pieces stay for the keep time.
func TestGCStaleVersionTaskRunsAfterTheNextUpdate(t *testing.T) {
	const primary = corepiecestore.PrimarySPRedundancyIndex
	o := newOldVersionTest(t)
	o.upload(primary, 0, 3)
	o.upload(primary, 1, 2)
	queued, err := o.db.GetShadowObjectIntegrity(oldVersionTestObjectID, primary)
	require.NoError(t, err)
	queuedAt := time.Now()
	o.seal(1, primary)
	o.upload(primary, 2, 1)
	o.seal(2, primary)

	o.gc(queued, queuedAt)

	require.Equal(t, 2, o.stored(primary, 1, 2))
	o.requireIntegrity(primary, 2, 1)
	require.Equal(t, 2, o.gcOldVersions(time.Duration(manager.DefaultGCStaleVersionKeepTime)*time.Second))
	require.Zero(t, o.stored(primary, 0, 3))
	require.Zero(t, o.stored(primary, 1, 2))
	require.Equal(t, 1, o.stored(primary, 2, 1))
}

// The pieces of an update that this SP did not seal are deleted at once when a later version is sealed.
func TestGCStaleVersionDeletesUnsealedUpdateAtOnce(t *testing.T) {
	o := newOldVersionTest(t)
	o.upload(2, 0, 3)
	o.upload(2, 1, 2)
	o.object.Version, o.object.IsUpdating = 2, false

	o.gcShadow(2)

	require.Zero(t, o.stored(2, 1, 2))
	_, err := o.db.GetShadowObjectIntegrity(oldVersionTestObjectID, 2)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// The pieces of an update that is cancelled are deleted at once, and the sealed version stays.
func TestGCStaleVersionDeletesCancelledUpdateAtOnce(t *testing.T) {
	const primary = corepiecestore.PrimarySPRedundancyIndex
	o := newOldVersionTest(t)
	o.upload(primary, 0, 3)
	o.upload(primary, 1, 2)
	o.object.IsUpdating = false

	o.gcShadow(primary)

	require.Zero(t, o.stored(primary, 1, 2))
	require.Equal(t, 3, o.stored(primary, 0, 3))
	o.requireIntegrity(primary, 0, 3)
	_, err := o.db.GetShadowObjectIntegrity(oldVersionTestObjectID, primary)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Zero(t, o.gcOldVersions(24*time.Hour))
}

// When the object is deleted, the gc of deleted objects deletes the pieces of all its versions. The old version is
// then done with, whether its pieces are still there or not.
func TestGCStaleVersionOfDeletedObject(t *testing.T) {
	const primary = corepiecestore.PrimarySPRedundancyIndex
	for _, gcObjectRan := range []bool{true, false} {
		t.Run(fmt.Sprintf("gc of deleted objects ran %t", gcObjectRan), func(t *testing.T) {
			o := newOldVersionTest(t)
			o.upload(primary, 0, 3)
			o.upload(primary, 1, 2)
			o.seal(1, primary)
			o.object = nil
			if gcObjectRan {
				_, err := o.pieces.DeletePiecesByPrefix(context.Background(), fmt.Sprintf("s%d_", oldVersionTestObjectID))
				require.NoError(t, err)
				require.Zero(t, o.stored(primary, 1, 2))
			}

			require.Equal(t, 1, o.gcOldVersions(time.Duration(manager.DefaultGCStaleVersionKeepTime)*time.Second))

			require.Zero(t, o.stored(primary, 0, 3))
			require.Zero(t, o.gcOldVersions(24*time.Hour))
		})
	}
}
