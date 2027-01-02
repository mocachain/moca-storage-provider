package manager

import (
	"cmp"
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/store/config"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"

	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// The tests in this file run the bucket migrate scheduler on the SP database of a MySQL server: the one that
// "make test-mysql" provides on 127.0.0.1:3306 (root/root), or the one that BLOCKSYNCER_TEST_DB_ADDRESS/_USER/_PASSWORD
// point at. They are skipped when nothing listens there.

const (
	migrateTestBucket = uint64(7)
	migrateTestSrcSP  = uint32(2)
	migrateTestDestSP = uint32(1)
)

func migrateTestEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// newMigrateStore returns the SP database on a new schema of the test MySQL server.
func newMigrateStore(t *testing.T) spdb.SPDB {
	t.Helper()
	user := migrateTestEnv("BLOCKSYNCER_TEST_DB_USER", "root")
	password := migrateTestEnv("BLOCKSYNCER_TEST_DB_PASSWORD", "root")
	address := migrateTestEnv("BLOCKSYNCER_TEST_DB_ADDRESS", "127.0.0.1:3306")
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Skipf("no mysql server at %s, 'make test-mysql' starts one: %v", address, err)
	}
	_ = conn.Close()
	name := test.CreateDatabase(t, user, password, address, "manager_migrate")
	store, err := sqldb.NewSpDB(&config.SQLDBConfig{User: user, Passwd: password, Address: address, Database: name})
	require.NoError(t, err)
	return store
}

// migrateWorld is what the destination SP of a bucket migration sees of the chain and of the source SP. It outlives
// the processes of the destination SP.
type migrateWorld struct {
	mu           sync.Mutex
	gvgs         []*virtualgrouptypes.GlobalVirtualGroup // the gvgs of the bucket at the source SP
	bucketErr    func() error                            // what the chain answers when it is asked for the bucket, nil for the bucket
	bucketStatus storagetypes.BucketStatus
	startBlock   uint64 // the block in which the migration started, as the index lists it
	// the index has, at the block that the subscribe loop is at, the completion or the cancel of the migration
	completeSeen bool
	cancelSeen   bool
	indexBehind  int   // how many times the index answers that it has not reached the block it is asked for
	preErr       error // what the source SP answers when it is told that a migration starts
	quotaErr     error // what the source SP answers when it is asked for the quota of the bucket
	postErr      error // what the source SP answers when it is told how a migration ended
	completeErr  error // what this SP gets back for the transaction that completes the migration
	bucketGone   bool  // the index has no bucket any more
	destGVGs     []uint32
	firstDestGVG uint32 // the id of the first of them, 77 if it is not set
	preDeducts   int
	completed    []*storagetypes.MsgCompleteMigrateBucket
	posts        []*gfsptask.GfSpBucketMigrationInfo
	// the start blocks that the notices of a start and of an end name
	preBlocks, postBlocks []uint64
}

func (w *migrateWorld) set(change func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change()
}

func (w *migrateWorld) completeMsgs() []*storagetypes.MsgCompleteMigrateBucket {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*storagetypes.MsgCompleteMigrateBucket(nil), w.completed...)
}

func (w *migrateWorld) asked() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.indexBehind > 0 {
		w.indexBehind--
		return errors.New("request block height exceed latest height")
	}
	return nil
}

func (w *migrateWorld) openEvent() *metadatatypes.ListMigrateBucketEvents {
	return &metadatatypes.ListMigrateBucketEvents{Event: &storagetypes.EventMigrationBucket{
		BucketName: "bucket", BucketId: sdkmath.NewUint(migrateTestBucket), DstPrimarySpId: migrateTestDestSP,
	}, BlockId: w.startBlock}
}

// listed is what the index reports for the block that the subscribe loop is at.
func (w *migrateWorld) listed() []*metadatatypes.ListMigrateBucketEvents {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.completeSeen {
		return nil
	}
	events := w.openEvent()
	if w.cancelSeen {
		events.CancelEvent = &storagetypes.EventCancelMigrationBucket{BucketId: events.Event.BucketId}
	}
	return []*metadatatypes.ListMigrateBucketEvents{events}
}

// migrateProcess is one run of the manager of the destination SP.
type migrateProcess struct {
	manager   *ManageModular
	scheduler *BucketMigrateScheduler
	inUse     func(gvgID uint32) bool // what the virtual group manager asks before it deletes an empty gvg
}

// start runs a new process of the destination SP on store, as after a restart.
func (w *migrateWorld) start(t *testing.T, store spdb.SPDB) *migrateProcess {
	t.Helper()
	ctrl := gomock.NewController(t)
	// the deposits are set, as in what the chain answers: a task with an unset one is changed when it is encoded
	srcSP := &sptypes.StorageProvider{Id: migrateTestSrcSP, Endpoint: "http://src", TotalDeposit: sdkmath.ZeroInt()}
	destSP := &sptypes.StorageProvider{Id: migrateTestDestSP, Endpoint: "http://dest", TotalDeposit: sdkmath.ZeroInt()}
	destGVG := func(id uint32) *virtualgrouptypes.GlobalVirtualGroup {
		return &virtualgrouptypes.GlobalVirtualGroup{Id: id, FamilyId: 9, PrimarySpId: migrateTestDestSP, TotalDeposit: sdkmath.ZeroInt()}
	}
	for _, gvg := range w.gvgs {
		if gvg.TotalDeposit.IsNil() {
			gvg.TotalDeposit = sdkmath.ZeroInt()
		}
	}

	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(destSP, nil).AnyTimes()
	chain.EXPECT().QuerySPFreeQuota(gomock.Any(), gomock.Any()).Return(uint64(0), nil).AnyTimes()
	chain.EXPECT().QueryBucketInfoById(gomock.Any(), migrateTestBucket).DoAndReturn(
		func(context.Context, uint64) (*storagetypes.BucketInfo, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.bucketErr != nil {
				if err := w.bucketErr(); err != nil {
					return nil, err
				}
			}
			return &storagetypes.BucketInfo{
				Id: sdkmath.NewUint(migrateTestBucket), BucketName: "bucket", BucketStatus: w.bucketStatus, GlobalVirtualGroupFamilyId: 5,
			}, nil
		}).AnyTimes()
	chain.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(5)).Return(
		&virtualgrouptypes.GlobalVirtualGroupFamily{Id: 5, PrimarySpId: migrateTestSrcSP}, nil).AnyTimes()
	chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id uint32) (*virtualgrouptypes.GlobalVirtualGroup, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			for _, picked := range w.destGVGs {
				if picked == id {
					return destGVG(id), nil
				}
			}
			return nil, errors.New("not a gvg that this sp picked for the migration")
		}).AnyTimes()

	groups := vgmgr.NewMockVirtualGroupManager(ctrl)
	groups.EXPECT().QuerySPByID(migrateTestSrcSP).Return(srcSP, nil).AnyTimes()
	groups.EXPECT().QuerySPByID(migrateTestDestSP).Return(destSP, nil).AnyTimes()
	groups.EXPECT().PickGlobalVirtualGroupForBucketMigrate(gomock.Any()).DoAndReturn(
		func(vgmgr.GVGPickFilter) (*vgmgr.GlobalVirtualGroupMeta, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			id := cmp.Or(w.firstDestGVG, 77) + uint32(len(w.destGVGs))
			w.destGVGs = append(w.destGVGs, id)
			return &vgmgr.GlobalVirtualGroupMeta{ID: id, FamilyID: 9, PrimarySPID: migrateTestDestSP}, nil
		}).AnyTimes()
	groups.EXPECT().PickVirtualGroupFamily(gomock.Any()).Return(&vgmgr.VirtualGroupFamilyMeta{ID: 9}, nil).AnyTimes()
	process := &migrateProcess{}
	groups.EXPECT().KeepEmptyGVGs(gomock.Any()).Do(func(inUse func(uint32) bool) { process.inUse = inUse })

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(1), nil).AnyTimes()
	client.EXPECT().ListMigrateBucketEventsUntilLatest(gomock.Any(), uint64(1), migrateTestDestSP).DoAndReturn(
		func(context.Context, uint64, uint32, ...any) ([]*metadatatypes.ListMigrateBucketEvents, uint64, error) {
			if err := w.asked(); err != nil {
				return nil, 1, err
			}
			return w.listed(), 1, nil
		}).AnyTimes()
	client.EXPECT().ListGlobalVirtualGroupsByBucket(gomock.Any(), migrateTestBucket).DoAndReturn(
		func(context.Context, uint64, ...any) ([]*virtualgrouptypes.GlobalVirtualGroup, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.gvgs, nil
		}).AnyTimes()
	client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).AnyTimes()
	client.EXPECT().PreMigrateBucket(gomock.Any(), srcSP.Endpoint, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, startBlock uint64, _ *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.preBlocks = append(w.preBlocks, startBlock)
			if w.preErr == nil {
				w.preDeducts++
			}
			return gfsptask.GfSpBucketQuotaInfo{}, w.preErr
		}).AnyTimes()
	client.EXPECT().QueryLatestBucketQuota(gomock.Any(), srcSP.Endpoint, gomock.Any()).DoAndReturn(
		func(context.Context, string, *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return gfsptask.GfSpBucketQuotaInfo{BucketId: migrateTestBucket, Month: "2026-12", BucketName: "bucket"}, w.quotaErr
		}).AnyTimes()
	client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(migrateTestBucket), true).DoAndReturn(
		func(context.Context, int64, bool, ...any) (*metadatatypes.Bucket, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.bucketGone {
				return nil, nil
			}
			return &metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{
				Id: sdkmath.NewUint(migrateTestBucket), BucketName: "bucket", BucketStatus: w.bucketStatus,
			}}, nil
		}).AnyTimes()
	client.EXPECT().CompleteMigrateBucket(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *storagetypes.MsgCompleteMigrateBucket) (string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.completed = append(w.completed, msg)
			return "tx", w.completeErr
		}).AnyTimes()
	client.EXPECT().PostMigrateBucket(gomock.Any(), srcSP.Endpoint, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, startBlock uint64, msg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.posts, w.postBlocks = append(w.posts, msg), append(w.postBlocks, startBlock)
			return gfsptask.GfSpBucketQuotaInfo{}, w.postErr
		}).AnyTimes()
	client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("100", nil).AnyTimes()

	manager := setup(t)
	manager.gcBucketMigrationQueue = gfsptqueue.NewGfSpTQueueWithLimit("gc-bucket-migration-test", DefaultGlobalGCBucketMigrationParallel)
	manager.gcBucketMigrationQueue.SetRetireTaskStrategy(manager.GCBucketMigrationQueue)
	manager.gcBucketMigrationQueue.SetFilterTaskStrategy(manager.FilterUploadingTask)
	manager.migrateGVGQueue = gfsptqueue.NewGfSpTQueueWithLimit("migrate-gvg-test", 16)
	manager.migrateGVGQueue.SetRetireTaskStrategy(manager.GCMigrateGVGQueue)
	manager.migrateGVGQueue.SetFilterTaskStrategy(manager.FilterGVGTask)
	manager.virtualGroupManager = groups
	manager.baseApp.SetGfSpDB(store)
	manager.baseApp.SetGfSpClient(client)
	manager.baseApp.SetConsensus(chain)

	scheduler := &BucketMigrateScheduler{}
	manager.bucketMigrateScheduler = scheduler
	require.NoError(t, scheduler.Init(manager))
	process.manager, process.scheduler = manager, scheduler
	t.Cleanup(process.kill)
	return process
}

// poll does what one round of the scheduler's subscribe loop does with what the index lists for its block.
func (p *migrateProcess) poll(w *migrateWorld) {
	listed := w.listed()
	for _, events := range listed {
		_ = p.scheduler.processEvents(events)
	}
	_ = p.scheduler.confirmCompleted(listed)
}

// kill stops the plans of the process.
func (p *migrateProcess) kill() {
	if plan, err := p.scheduler.getExecutePlanByBucketID(migrateTestBucket); err == nil {
		plan.stopSPSchedule()
	}
}

func migrateTestTaskKey(srcGVG uint32) coretask.TKey {
	return gfsptask.GfSpMigrateGVGTaskKey(srcGVG, migrateTestBucket, piecestore.PrimarySPRedundancyIndex)
}

// task waits for the task of a gvg in the queue and returns a copy of it, as the executor that it is dispatched to
// has one.
func (p *migrateProcess) task(t *testing.T, srcGVG uint32) *gfsptask.GfSpMigrateGVGTask {
	t.Helper()
	key := migrateTestTaskKey(srcGVG)
	require.Eventually(t, func() bool { return p.manager.migrateGVGQueue.Has(key) }, 5*time.Second, 10*time.Millisecond,
		"no task in the queue for gvg %d", srcGVG)
	queued := p.manager.migrateGVGQueue.PopByKey(key).(*gfsptask.GfSpMigrateGVGTask)
	require.NoError(t, p.manager.migrateGVGQueue.Push(queued))
	sent, err := queued.Marshal()
	require.NoError(t, err)
	dispatched := &gfsptask.GfSpMigrateGVGTask{}
	require.NoError(t, dispatched.Unmarshal(sent))
	return dispatched
}

// A bucket migration goes on after each restart of the destination SP: a gvg that was being copied is copied on from
// the object it had reached and into the gvg that was picked for it, the source SP is asked to deduct quota once, the
// transaction that completes the migration is sent although it could not be sent when the last gvg was reported, it is
// sent again while the chain has not completed the migration, and the migration ends although the chain completed it
// while the SP was down.
func TestBucketMigrationGoesOnAfterRestart(t *testing.T) {
	store := newMigrateStore(t)
	ctx := context.Background()
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, startBlock: 10,
		gvgs: []*virtualgrouptypes.GlobalVirtualGroup{
			{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}, {Id: 19, FamilyId: 5, PrimarySpId: migrateTestSrcSP},
		},
	}
	savedDestGVGs := func() map[uint32]uint32 {
		units, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
		require.NoError(t, err)
		saved := make(map[uint32]uint32)
		for _, unit := range units {
			saved[unit.GlobalVirtualGroupID] = unit.DestGlobalVirtualGroupID
		}
		return saved
	}
	state := func() storetypes.BucketMigrationState {
		saved, err := store.QueryMigrateBucketState(migrateTestBucket)
		require.NoError(t, err)
		return storetypes.BucketMigrationState(saved)
	}

	first := world.start(t, store)
	first.poll(world)
	half, whole := first.task(t, 18), first.task(t, 19)
	picked := savedDestGVGs()
	require.Len(t, picked, 2)
	half.SetLastMigratedObjectID(40)
	half.SetMigratedBytesSize(300)
	require.NoError(t, first.manager.HandleMigrateGVGTask(ctx, half))
	whole.SetLastMigratedObjectID(90)
	whole.SetFinished(true)
	require.NoError(t, first.manager.HandleMigrateGVGTask(ctx, whole))
	first.kill()

	second := world.start(t, store)
	second.poll(world)
	half = second.task(t, 18)
	require.Equal(t, uint64(40), half.GetLastMigratedObjectID())
	require.Equal(t, uint64(300), half.GetMigratedBytesSize())
	require.Equal(t, picked[18], half.GetDestGvg().GetId())
	require.Equal(t, picked, savedDestGVGs())
	require.Equal(t, 1, world.preDeducts)

	world.set(func() { world.quotaErr = errors.New("the source sp does not answer") })
	half.SetLastMigratedObjectID(80)
	half.SetFinished(true)
	require.Error(t, second.manager.HandleMigrateGVGTask(ctx, half))
	require.Empty(t, world.completeMsgs())
	second.kill()

	world.set(func() { world.quotaErr = nil })
	third := world.start(t, store)
	third.poll(world)
	require.Eventually(t, func() bool { return len(world.completeMsgs()) == 1 }, 5*time.Second, 10*time.Millisecond,
		"the transaction that completes the migration is not sent")
	mapping := make(map[uint32]uint32)
	for _, gvg := range world.completeMsgs()[0].GvgMappings {
		mapping[gvg.SrcGlobalVirtualGroupId] = gvg.DstGlobalVirtualGroupId
	}
	require.Equal(t, picked, mapping)
	require.Eventually(t, func() bool {
		return state() == storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE
	}, 5*time.Second, 10*time.Millisecond)
	third.kill()

	fourth := world.start(t, store)
	fourth.poll(world)
	require.Eventually(t, func() bool { return len(world.completeMsgs()) == 2 }, 5*time.Second, 10*time.Millisecond,
		"the transaction that completes the migration is not sent again")
	fourth.kill()
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE, state())

	world.set(func() { world.bucketStatus, world.completeSeen = storagetypes.BUCKET_STATUS_CREATED, true })
	fifth := world.start(t, store)
	fifth.poll(world)
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED, state())
	require.Empty(t, savedDestGVGs())
	require.Len(t, world.posts, 1)
	require.True(t, world.posts[0].GetFinished())
	require.Len(t, world.completeMsgs(), 2)
}

// A bucket can be cancelled and migrate to this SP again while the SP does not follow the index, which then lists the
// new migration only. The SP ends the one that it has, tells the source SP how much was copied, and copies every gvg
// from its first object.
func TestBucketMigrationStartsAnewInAnotherBlock(t *testing.T) {
	for _, tt := range []struct {
		name    string
		restart bool
		postErr error // what the source SP answers the first notice
		again   bool  // the index lists the same block, or none
		block   uint64
	}{
		{name: "in the same process", block: 20},
		{name: "after a restart", restart: true, block: 20},
		{name: "after a restart, the source sp does not answer", restart: true, postErr: errors.New("no answer"), block: 20},
		{name: "after a restart, the same migration", restart: true, again: true, block: 10},
		{name: "after a restart, an index that lists no block", restart: true, again: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			store := newMigrateStore(t)
			world := &migrateWorld{
				bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, startBlock: 10,
				gvgs: []*virtualgrouptypes.GlobalVirtualGroup{
					{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}, {Id: 19, FamilyId: 5, PrimarySpId: migrateTestSrcSP},
				},
			}
			units := func() map[uint32]*spdb.MigrateGVGUnitMeta {
				list, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
				require.NoError(t, err)
				saved := make(map[uint32]*spdb.MigrateGVGUnitMeta)
				for _, unit := range list {
					saved[unit.GlobalVirtualGroupID] = unit
				}
				return saved
			}
			process := world.start(t, store)
			process.poll(world)
			half, whole := process.task(t, 18), process.task(t, 19)
			half.SetLastMigratedObjectID(40)
			half.SetMigratedBytesSize(300)
			require.NoError(t, process.manager.HandleMigrateGVGTask(ctx, half))
			whole.SetLastMigratedObjectID(90)
			whole.SetMigratedBytesSize(500)
			whole.SetFinished(true)
			require.NoError(t, process.manager.HandleMigrateGVGTask(ctx, whole))
			before := units()
			require.Equal(t, int(Migrated), before[19].MigrateStatus)

			if tt.restart {
				time.Sleep(time.Until(time.Unix(whole.GetCreateTime()+1, 0))) // no process lives for less than a second
				process.kill()
				process = world.start(t, store)
			}
			world.set(func() { world.startBlock, world.postErr = tt.block, tt.postErr })
			for range 3 { // the end, a second notice if the first one was not answered, and the start
				process.poll(world)
			}
			task := process.task(t, 18)
			after := units()
			require.Len(t, after, 2)
			if tt.again {
				require.Equal(t, uint64(40), task.GetLastMigratedObjectID())
				require.Equal(t, int(Migrated), after[19].MigrateStatus)
				require.Equal(t, 1, world.preDeducts)
				require.Empty(t, world.posts)
				return
			}
			require.Zero(t, task.GetLastMigratedObjectID())
			require.Zero(t, process.task(t, 19).GetLastMigratedObjectID())
			for id, unit := range after {
				require.Zero(t, unit.LastMigratedObjectID, "gvg %d", id)
				require.Zero(t, unit.MigratedBytesSize, "gvg %d", id)
				require.NotEqual(t, int(Migrated), unit.MigrateStatus, "gvg %d", id)
				require.NotEqual(t, before[id].DestGlobalVirtualGroupID, unit.DestGlobalVirtualGroupID, "gvg %d", id)
			}
			require.Equal(t, 2, world.preDeducts)
			require.Equal(t, []uint64{10, 20}, world.preBlocks)
			for i, post := range world.posts {
				require.False(t, post.GetFinished())
				require.Equal(t, uint64(800), post.GetMigratedBytesSize())
				require.Equal(t, uint64(10), world.postBlocks[i])
			}
			require.Len(t, world.posts, map[bool]int{true: 2, false: 1}[tt.postErr != nil])
			record, err := store.QueryMigrateBucketProgress(migrateTestBucket)
			require.NoError(t, err)
			require.Equal(t, uint64(20), record.SubscribedBlockHeight)
			// a report for the migration before does not count
			whole.SetLastMigratedObjectID(91)
			require.ErrorIs(t, process.manager.HandleMigrateGVGTask(ctx, whole), ErrCanceledTask)
			require.Empty(t, world.completeMsgs())
		})
	}
}

// A plan completes only the migration it has copied: when its last gvg is copied, it asks the index for the migration
// that is open at the block of the chain. The subscribe loop has not seen the change yet.
func TestBucketMigrationCompletesOnlyItself(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(world *migrateWorld)
		want   int
	}{
		"no change":                   {change: func(*migrateWorld) {}, want: 1},
		"the index is behind":         {change: func(world *migrateWorld) { world.indexBehind = 1 }, want: 1},
		"cancelled":                   {change: func(world *migrateWorld) { world.cancelSeen = true }},
		"cancelled and started again": {change: func(world *migrateWorld) { world.startBlock = 20 }},
	} {
		t.Run(name, func(t *testing.T) {
			world := &migrateWorld{
				bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, startBlock: 10,
				gvgs: []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
			}
			process := world.start(t, newMigrateStore(t))
			process.poll(world)
			finish := func() error {
				copied := process.task(t, 18)
				copied.SetLastMigratedObjectID(40)
				copied.SetFinished(true)
				return process.manager.HandleMigrateGVGTask(context.Background(), copied)
			}
			world.set(func() { tt.change(world) })
			err := finish()
			require.Len(t, world.completeMsgs(), tt.want)
			if tt.want == 1 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			world.set(func() { world.cancelSeen, world.startBlock = false, 20 })
			for range 2 { // the end and the start
				process.poll(world)
			}
			require.NoError(t, finish())
			require.Len(t, world.completeMsgs(), 1)
		})
	}
}

// A bucket is deleted when its last gvg is copied. The plan ends with the event of the cancelled migration, which the
// subscribe loop sees later.
func TestBucketMigrationEndsWithItsDeletedBucket(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, startBlock: 10,
		gvgs: []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
	}
	process := world.start(t, store)
	process.poll(world)
	copied := process.task(t, 18)
	copied.SetFinished(true)
	world.set(func() { world.bucketGone = true })
	require.ErrorIs(t, process.manager.HandleMigrateGVGTask(context.Background(), copied), errMigratingBucketDeleted)
	require.True(t, process.inUse(77))

	world.set(func() { world.cancelSeen = true })
	process.poll(world)
	_, err := process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
	require.Error(t, err)
	require.False(t, process.inUse(77))
	units, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
	require.NoError(t, err)
	require.Empty(t, units)
	require.Empty(t, world.completeMsgs())
}

// The gvgs that a migration copies into are in use from its start to its end, also after a restart.
func TestBucketMigrationKeepsItsDestGVGs(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, startBlock: 10,
		gvgs: []*virtualgrouptypes.GlobalVirtualGroup{
			{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}, {Id: 19, FamilyId: 5, PrimarySpId: migrateTestSrcSP},
		},
	}
	process := world.start(t, store)
	require.False(t, process.inUse(77))
	for range 2 {
		process.poll(world)
		process.task(t, 18)
		require.Len(t, world.destGVGs, 2)
		for _, gvgID := range world.destGVGs {
			require.True(t, process.inUse(gvgID), "gvg %d", gvgID)
		}
		require.False(t, process.inUse(18), "a gvg of the source sp")
		process.kill()
		process = world.start(t, store)
	}
	process.poll(world)
	require.True(t, process.inUse(77))
	world.set(func() { world.cancelSeen, world.bucketStatus = true, storagetypes.BUCKET_STATUS_CREATED })
	process.poll(world)
	require.False(t, process.inUse(77))
}

// After a restart, a migration goes on when its source SP is known: the plan asks it for the quota of the bucket. An
// error of the chain leaves the migration to the next round.
func TestBucketMigrationWaitsForItsSourceSP(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
		gvgs:         []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
	}
	before := world.start(t, store)
	before.poll(world)
	before.task(t, 18)
	before.kill()

	process := world.start(t, store)
	queries := 0
	world.set(func() {
		world.bucketErr = func() error {
			if queries++; queries == 2 { // the first one is for the status of the bucket
				return errors.New("no answer")
			}
			return nil
		}
	})
	process.poll(world)
	_, err := process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
	require.Error(t, err)

	process.poll(world)
	plan, err := process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
	require.NoError(t, err)
	require.Equal(t, migrateTestSrcSP, plan.srcSP.GetId())
	process.task(t, 18)
	require.Equal(t, 1, world.preDeducts)
}

// The migration of a bucket without objects ends when the chain has completed it.
func TestEmptyBucketMigrationEnds(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING}

	process := world.start(t, store)
	process.poll(world)
	require.NotEmpty(t, world.completeMsgs())
	world.set(func() { world.bucketStatus, world.completeSeen = storagetypes.BUCKET_STATUS_CREATED, true })
	process.poll(world)

	saved, err := store.QueryMigrateBucketState(migrateTestBucket)
	require.NoError(t, err)
	require.Equal(t, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED), saved)
	require.Equal(t, 0, world.preDeducts)
	require.Empty(t, world.posts)
}

// gcTask returns the gc task of the bucket in the queue, nil if there is none.
func (p *migrateProcess) gcTask() (found *gfsptask.GfSpGCBucketMigrationTask) {
	p.manager.gcBucketMigrationQueue.ScanTask(func(task coretask.Task) {
		if task.Key() == gfsptask.GfSpGCBucketMigrationTaskKey(migrateTestBucket) {
			found = task.(*gfsptask.GfSpGCBucketMigrationTask)
		}
	})
	return found
}

// After a migration to this SP was cancelled or rejected, the bucket can migrate to it again, also while the pieces of
// the one before are cleaned up: the new migration waits for the executor that is at work on that, which ends its run
// because the bucket is migrating. It starts from an empty record, and the job of the one before does not count for it.
func TestBucketMigratesAgainAfterStop(t *testing.T) {
	const cleaning = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING)
	bucketID := sdkmath.NewUint(migrateTestBucket)
	stops := map[string]*metadatatypes.ListMigrateBucketEvents{
		"cancelled": {CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID}},
		"rejected":  {RejectEvent: &storagetypes.EventRejectMigrateBucket{BucketId: bucketID}},
	}
	for name, stop := range stops {
		for _, gc := range []string{"not queued", "queued", "at an executor", "at an executor that stopped"} {
			t.Run(name+", gc "+gc, func(t *testing.T) {
				store := newMigrateStore(t)
				ctx := context.Background()
				world := &migrateWorld{
					bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
					gvgs:         []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
				}
				process := world.start(t, store)
				process.poll(world)
				before := process.task(t, 18)
				world.set(func() { world.bucketStatus = storagetypes.BUCKET_STATUS_CREATED })
				require.NoError(t, process.scheduler.processEvents(stop))
				_, err := process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
				require.Error(t, err)
				state, err := store.QueryMigrateBucketState(migrateTestBucket)
				require.NoError(t, err)
				require.Equal(t, cleaning, state)
				require.Nil(t, process.gcTask())
				if gc != "not queued" {
					require.NoError(t, process.scheduler.pushGCTasks(ctx))
					require.NotNil(t, process.gcTask(), "the copied pieces are not cleaned up")
				}
				var run *gfsptask.GfSpGCBucketMigrationTask
				if gc == "at an executor" || gc == "at an executor that stopped" {
					run = process.manager.nextTask(&rcmgr.Unlimited{}, "executor").(*gfsptask.GfSpGCBucketMigrationTask)
				}
				world.set(func() { world.bucketStatus = storagetypes.BUCKET_STATUS_MIGRATING })

				// what a version that did not delete the units of an ended migration has left
				require.NoError(t, store.InsertMigrateGVGUnit(&spdb.MigrateGVGUnitMeta{
					MigrateGVGKey: MakeBucketMigrateKey(migrateTestBucket, 99), BucketID: migrateTestBucket, GlobalVirtualGroupID: 99,
					DestGlobalVirtualGroupID: 70, SrcSPID: 5, DestSPID: migrateTestDestSP, MigrateStatus: int(Migrated),
				}))

				switch gc {
				case "at an executor":
					process.poll(world)
					_, err = process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
					require.Error(t, err, "the bucket migrates again while an executor deletes its pieces")
					require.False(t, process.manager.migrateGVGQueue.Has(migrateTestTaskKey(18)))
					ended := *run.Task
					report := &gfsptask.GfSpGCBucketMigrationTask{Task: &ended, BucketId: migrateTestBucket}
					report.SetError(ErrBucketMigrating)
					require.NoError(t, process.manager.HandleGCBucketMigrationTask(ctx, report))
					require.Nil(t, process.gcTask())
					require.NoError(t, process.scheduler.pushGCTasks(ctx))
					require.Nil(t, process.gcTask(), "the gc of a bucket that migrates")
				case "at an executor that stopped":
					run.SetUpdateTime(time.Now().Unix() - run.GetTimeout() - 1)
				}
				process.poll(world)
				require.Nil(t, process.gcTask())
				again := process.task(t, 18)
				units, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
				require.NoError(t, err)
				require.Len(t, units, 1)
				require.Equal(t, uint32(18), units[0].GlobalVirtualGroupID)
				require.Equal(t, 2, world.preDeducts)

				before.SetLastMigratedObjectID(500)
				before.SetFinished(true)
				require.ErrorIs(t, process.manager.HandleMigrateGVGTask(ctx, before), ErrCanceledTask)
				require.True(t, process.manager.migrateGVGQueue.Has(migrateTestTaskKey(18)))
				require.Empty(t, world.completeMsgs())

				again.SetLastMigratedObjectID(10)
				require.NoError(t, process.manager.HandleMigrateGVGTask(ctx, again))
				units, err = store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
				require.NoError(t, err)
				require.Equal(t, uint64(10), units[0].LastMigratedObjectID)
				require.Equal(t, int(Migrating), units[0].MigrateStatus)
			})
		}
	}
}

// A bucket that has moved away can migrate back while its pieces are cleaned up here. As long as that migration has not
// started, the gc keeps its record, and it goes on when the migration is cancelled.
func TestBucketMigratesBackDuringItsGC(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, preErr: errors.New("the source sp does not answer"),
		gvgs: []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
	}
	state := func() storetypes.BucketMigrationState {
		saved, err := store.QueryMigrateBucketState(migrateTestBucket)
		require.NoError(t, err)
		return storetypes.BucketMigrationState(saved)
	}
	started, err := store.StartBucketMigrationGC(migrateTestBucket, 1)
	require.NoError(t, err)
	require.True(t, started)

	process := world.start(t, store)
	process.poll(world)
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING, state())
	require.NoError(t, process.scheduler.pushGCTasks(t.Context()))
	require.Nil(t, process.gcTask(), "the gc of a bucket that migrates")

	world.set(func() { world.bucketStatus, world.cancelSeen = storagetypes.BUCKET_STATUS_CREATED, true })
	process.poll(world)
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING, state())
	require.NoError(t, process.scheduler.pushGCTasks(t.Context()))
	require.NotNil(t, process.gcTask())
	process.scheduler.postponeGC(migrateTestBucket, time.Hour)

	world.set(func() {
		world.bucketStatus, world.cancelSeen, world.preErr = storagetypes.BUCKET_STATUS_MIGRATING, false, nil
	})
	process.poll(world)
	process.task(t, 18)
	require.Nil(t, process.gcTask())
	require.False(t, process.scheduler.gcWaits(migrateTestBucket), "a later gc waits for a run of this one")
	require.Equal(t, 1, world.preDeducts)
}

// The source SP is told about the end of a migration that it has deducted quota for, also if no units are saved for it.
func TestStoppedBucketMigrationWithoutUnitsTellsSourceSP(t *testing.T) {
	store := newMigrateStore(t)
	require.NoError(t, store.UpdateBucketMigrationProgress(migrateTestBucket, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_PRE_DEDUCT_QUOTA_DONE)))
	world := &migrateWorld{bucketStatus: storagetypes.BUCKET_STATUS_CREATED, cancelSeen: true}
	process := world.start(t, store)
	process.poll(world)
	require.Len(t, world.posts, 1)
	require.False(t, world.posts[0].GetFinished())
	require.Zero(t, world.posts[0].GetMigratedBytesSize())
	state, err := store.QueryMigrateBucketState(migrateTestBucket)
	require.NoError(t, err)
	require.Equal(t, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING), state)
}

// When a migration to this SP is cancelled or rejected, the source SP is told how much was copied, for which it gives
// back the quota of the rest. A source SP that does not answer is told in a later round, and until then the migration
// keeps its record; a new migration of the bucket does not wait for it.
func TestStoppedBucketMigrationTellsSourceSP(t *testing.T) {
	bucketID := sdkmath.NewUint(migrateTestBucket)
	stops := map[string]*metadatatypes.ListMigrateBucketEvents{
		"cancelled": {CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID}},
		"rejected":  {RejectEvent: &storagetypes.EventRejectMigrateBucket{BucketId: bucketID}},
	}
	stopped := map[string]storetypes.BucketMigrationState{
		"cancelled": storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE,
		"rejected":  storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE,
	}
	for name, stop := range stops {
		for _, migratesAgain := range []bool{false, true} {
			title := name + ", then the source sp answers"
			if migratesAgain {
				title = name + ", then the bucket migrates again"
			}
			t.Run(title, func(t *testing.T) {
				store := newMigrateStore(t)
				ctx := context.Background()
				world := &migrateWorld{
					bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
					gvgs: []*virtualgrouptypes.GlobalVirtualGroup{
						{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}, {Id: 19, FamilyId: 5, PrimarySpId: migrateTestSrcSP},
					},
				}
				record := func() (storetypes.BucketMigrationState, int) {
					state, err := store.QueryMigrateBucketState(migrateTestBucket)
					require.NoError(t, err)
					units, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
					require.NoError(t, err)
					return storetypes.BucketMigrationState(state), len(units)
				}

				process := world.start(t, store)
				process.poll(world)
				half, whole := process.task(t, 18), process.task(t, 19)
				half.SetLastMigratedObjectID(40)
				half.SetMigratedBytesSize(300)
				require.NoError(t, process.manager.HandleMigrateGVGTask(ctx, half))
				whole.SetLastMigratedObjectID(90)
				whole.SetMigratedBytesSize(50)
				whole.SetFinished(true)
				require.NoError(t, process.manager.HandleMigrateGVGTask(ctx, whole))

				world.set(func() { world.postErr = errors.New("the source sp does not answer") })
				require.NoError(t, process.scheduler.processEvents(stop))
				state, units := record()
				require.Equal(t, stopped[name], state)
				require.Equal(t, 2, units)
				require.Len(t, world.posts, 1)

				if migratesAgain {
					process.poll(world)
				} else {
					world.set(func() { world.postErr = nil })
					require.NoError(t, process.scheduler.processEvents(stop))
				}
				state, units = record()
				require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING, state)
				require.Equal(t, 0, units)
				require.Len(t, world.posts, 2)
				for _, post := range world.posts {
					require.False(t, post.GetFinished())
					require.Equal(t, uint64(350), post.GetMigratedBytesSize())
				}
				_, err := process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
				require.Error(t, err)

				// the job of the stopped migration reports once more and is refused, which is all that happens
				half.SetLastMigratedObjectID(50)
				require.ErrorIs(t, process.manager.HandleMigrateGVGTask(ctx, half), ErrCanceledTask)
				require.Len(t, world.posts, 2)

				if migratesAgain {
					process.poll(world)
					process.task(t, 18)
					require.Equal(t, 2, world.preDeducts)
				}
			})
		}
	}
}

// A migration that is cancelled although its completing transaction is saved as sent ends as a cancelled one: the
// source SP is told how much was copied. That holds while the index has the bucket as created again and the subscribe
// loop has not reached the block of the cancel.
func TestCancelledBucketMigrationIsNotTakenForCompleted(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
		gvgs:         []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
	}
	state := func() storetypes.BucketMigrationState {
		saved, err := store.QueryMigrateBucketState(migrateTestBucket)
		require.NoError(t, err)
		return storetypes.BucketMigrationState(saved)
	}

	process := world.start(t, store)
	process.poll(world)
	whole := process.task(t, 18)
	whole.SetMigratedBytesSize(300)
	whole.SetFinished(true)
	require.NoError(t, process.manager.HandleMigrateGVGTask(context.Background(), whole))
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE, state())

	world.set(func() { world.bucketStatus = storagetypes.BUCKET_STATUS_CREATED })
	process.poll(world)
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE, state())
	require.Empty(t, world.posts)

	world.set(func() { world.cancelSeen = true })
	process.poll(world)
	require.Equal(t, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING, state())
	require.Len(t, world.posts, 1)
	require.False(t, world.posts[0].GetFinished())
	require.Equal(t, uint64(300), world.posts[0].GetMigratedBytesSize())
}

// After a cancel the bucket can go to another SP, and the source SP then refuses the notice of this one. The migration
// to this SP ends all the same, from each step it can be in, also when this SP sees the cancel after a restart. Its
// record is free for the next migration once the pieces are cleaned up.
func TestCancelledBucketMigrationEndsAfterTheBucketMovedOn(t *testing.T) {
	const cleaning = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING)
	cases := []struct {
		name string
		// run brings the migration to a step and returns the state that it has there
		run func(t *testing.T, world *migrateWorld, process *migrateProcess) storetypes.BucketMigrationState
	}{
		{name: "while gvgs are copied", run: func(t *testing.T, world *migrateWorld, process *migrateProcess) storetypes.BucketMigrationState {
			process.task(t, 18)
			return storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING
		}},
		{name: "after the completing transaction", run: func(t *testing.T, world *migrateWorld, process *migrateProcess) storetypes.BucketMigrationState {
			whole := process.task(t, 18)
			whole.SetFinished(true)
			require.NoError(t, process.manager.HandleMigrateGVGTask(context.Background(), whole))
			return storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE
		}},
		{name: "while the notice waits for the source sp", run: func(t *testing.T, world *migrateWorld, process *migrateProcess) storetypes.BucketMigrationState {
			process.task(t, 18)
			world.set(func() { world.cancelSeen, world.postErr = true, errors.New("the source sp does not answer") })
			process.poll(world)
			return storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			store := newMigrateStore(t)
			world := &migrateWorld{
				bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
				gvgs:         []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
			}
			process := world.start(t, store)
			process.poll(world)
			step := tt.run(t, world, process)
			// the state of a pushed task is saved after the push
			require.Eventually(t, func() bool {
				state, err := store.QueryMigrateBucketState(migrateTestBucket)
				return err == nil && storetypes.BucketMigrationState(state) == step
			}, 5*time.Second, 10*time.Millisecond, "the migration is not in the state %s", step)
			process.kill()

			world.set(func() {
				world.bucketStatus, world.cancelSeen, world.postErr = storagetypes.BUCKET_STATUS_CREATED, true, gfspclient.ErrNoPermission
			})
			process = world.start(t, store)
			process.poll(world)
			state, err := store.QueryMigrateBucketState(migrateTestBucket)
			require.NoError(t, err)
			require.Equal(t, cleaning, state)
			units, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
			require.NoError(t, err)
			require.Empty(t, units)
			require.False(t, world.posts[len(world.posts)-1].GetFinished())
		})
	}
}

// A migration is complete when the chain says so, also when this SP got an error for the completing transaction and has
// not saved it as sent.
func TestBucketMigrationEndsWithoutTheAnswerToItsTransaction(t *testing.T) {
	store := newMigrateStore(t)
	world := &migrateWorld{
		bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING,
		gvgs:         []*virtualgrouptypes.GlobalVirtualGroup{{Id: 18, FamilyId: 5, PrimarySpId: migrateTestSrcSP}},
		completeErr:  errors.New("no answer"),
	}
	process := world.start(t, store)
	process.poll(world)
	whole := process.task(t, 18)
	whole.SetFinished(true)
	require.Error(t, process.manager.HandleMigrateGVGTask(context.Background(), whole))
	require.Len(t, world.completeMsgs(), 1)
	state, err := store.QueryMigrateBucketState(migrateTestBucket)
	require.NoError(t, err)
	require.True(t, migrationRunning(state))
	require.NotEqual(t, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE), state)

	world.set(func() { world.bucketStatus, world.completeSeen = storagetypes.BUCKET_STATUS_CREATED, true })
	process.poll(world)
	state, err = store.QueryMigrateBucketState(migrateTestBucket)
	require.NoError(t, err)
	require.Equal(t, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED), state)
	units, err := store.ListMigrateGVGUnitsByBucketID(migrateTestBucket)
	require.NoError(t, err)
	require.Empty(t, units)
	require.Len(t, world.posts, 1)
	require.True(t, world.posts[0].GetFinished())
	_, err = process.scheduler.getExecutePlanByBucketID(migrateTestBucket)
	require.Error(t, err)
}
