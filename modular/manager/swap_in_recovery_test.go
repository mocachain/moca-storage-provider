package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
)

const swapInValidity = 10 * time.Minute

// swapInRun is the swap-in of this SP (id 1) for a slot of SP 3: the primary slot of family 4 with GVGs
// 5 and 6, or a secondary slot of GVG 9. It is the chain and the recovery tables as the manager reads
// and writes them. The GVGs have no objects.
type swapInRun struct {
	// mu is held by every read and write of the chain and the tables.
	mu           sync.Mutex
	vgfID, gvgID uint32
	// swapIn is the reservation on chain, nil when there is none.
	swapIn *virtualgrouptypes.SwapInInfo
	// dropsExpired makes the chain stop returning a reservation at its expiration time.
	dropsExpired bool
	chainErr     error
	// slotErr fails the queries of the family and the GVG.
	slotErr    error
	reserveErr error
	confirmErr error
	// statsErr fails the listing of the progress records.
	statsErr error
	// holder is the SP that holds the slot on chain. Without a holder the chain does not have the GVG.
	holder uint32
	stats  map[uint32]spdb.RecoverGVGStats
	// failed is the recover failed objects: the GVG of each object id.
	failed map[uint64]uint32
	// listed is the cursors of the object listings of each GVG.
	listed                        map[uint32][]uint64
	reserves, refusals, completes int
	// asked has the GVGs of each query for failed objects.
	asked [][]uint32
	// verified is the number of objects that the verify schedulers have verified.
	verified atomic.Uint64
}

func newSwapInRun(t *testing.T, m *ManageModular, vgfID, gvgID uint32) *swapInRun {
	t.Helper()
	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	db := spdb.NewMockSPDB(ctrl)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetConsensus(con)
	m.baseApp.SetGfSpDB(db)
	m.baseApp.SetGfSpClient(client)
	run := &swapInRun{
		vgfID: vgfID, gvgID: gvgID, holder: 3,
		swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: 1, TargetSpId: 3, ExpirationTime: uint64(time.Now().Add(swapInValidity).Unix())},
		stats:  make(map[uint32]spdb.RecoverGVGStats), failed: make(map[uint64]uint32), listed: make(map[uint32][]uint64),
	}
	for _, g := range run.newStats() {
		run.stats[g.VirtualGroupID] = *g
		run.failed[uint64(g.VirtualGroupID)] = g.VirtualGroupID
	}

	con.EXPECT().QuerySwapInInfo(gomock.Any(), vgfID, gvgID).DoAndReturn(func(context.Context, uint32, uint32) (*virtualgrouptypes.SwapInInfo, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		if run.chainErr != nil {
			return nil, run.chainErr
		}
		if run.swapIn == nil || run.dropsExpired && time.Now().Unix() >= int64(run.swapIn.ExpirationTime) {
			return nil, errors.New("swap in info not exist")
		}
		swapIn := *run.swapIn
		return &swapIn, nil
	}).AnyTimes()
	con.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(4)).DoAndReturn(func(context.Context, uint32) (*virtualgrouptypes.GlobalVirtualGroupFamily, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		return &virtualgrouptypes.GlobalVirtualGroupFamily{Id: 4, PrimarySpId: run.holder, GlobalVirtualGroupIds: []uint32{5, 6}}, errors.Join(run.chainErr, run.slotErr)
	}).AnyTimes()
	con.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(9)).DoAndReturn(func(context.Context, uint32) (*virtualgrouptypes.GlobalVirtualGroup, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		if run.holder == 0 {
			return nil, errors.New("global virtual group not exist")
		}
		return &virtualgrouptypes.GlobalVirtualGroup{Id: 9, PrimarySpId: 8, SecondarySpIds: []uint32{2, run.holder, 7}}, errors.Join(run.chainErr, run.slotErr)
	}).AnyTimes()
	con.EXPECT().ConfirmTransaction(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) (*sdk.TxResponse, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		return nil, run.confirmErr
	}).AnyTimes()
	client.EXPECT().ReserveSwapIn(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *virtualgrouptypes.MsgReserveSwapIn) (string, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		assert.Equal(t, &virtualgrouptypes.MsgReserveSwapIn{TargetSpId: 3, GlobalVirtualGroupFamilyId: vgfID, GlobalVirtualGroupId: gvgID}, msg)
		if run.reserveErr != nil {
			run.refusals++
			return "", run.reserveErr
		}
		run.reserves++
		run.swapIn = &virtualgrouptypes.SwapInInfo{SuccessorSpId: 1, TargetSpId: 3, ExpirationTime: uint64(time.Now().Add(swapInValidity).Unix())}
		return "reserve", nil
	}).AnyTimes()
	client.EXPECT().CompleteSwapIn(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *virtualgrouptypes.MsgCompleteSwapIn) (string, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		assert.Equal(t, &virtualgrouptypes.MsgCompleteSwapIn{GlobalVirtualGroupFamilyId: vgfID, GlobalVirtualGroupId: gvgID}, msg)
		run.completes++
		run.swapIn, run.holder = nil, 1
		return "complete", nil
	}).AnyTimes()
	client.EXPECT().ListObjectsInGVG(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id uint32, cursor uint64, _ uint32, _ ...grpc.DialOption) ([]*metadatatypes.ObjectDetails, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		run.listed[id] = append(run.listed[id], cursor)
		return nil, nil
	}).AnyTimes()

	db.EXPECT().ListRecoverGVGStats().DoAndReturn(func() ([]*spdb.RecoverGVGStats, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		var all []*spdb.RecoverGVGStats
		for _, id := range slices.Sorted(maps.Keys(run.stats)) {
			g := run.stats[id]
			all = append(all, &g)
		}
		return all, run.statsErr
	}).AnyTimes()
	db.EXPECT().GetRecoverGVGStats(gomock.Any()).DoAndReturn(func(id uint32) (*spdb.RecoverGVGStats, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		g, ok := run.stats[id]
		if !ok {
			return nil, gorm.ErrRecordNotFound
		}
		return &g, nil
	}).AnyTimes()
	db.EXPECT().SetRecoverGVGStats(gomock.Any()).DoAndReturn(func(stats []*spdb.RecoverGVGStats) error {
		run.mu.Lock()
		defer run.mu.Unlock()
		for _, g := range stats {
			if _, ok := run.stats[g.VirtualGroupID]; !ok {
				run.stats[g.VirtualGroupID] = *g
			}
		}
		return nil
	}).AnyTimes()
	db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).DoAndReturn(func(g *spdb.RecoverGVGStats) error {
		run.mu.Lock()
		defer run.mu.Unlock()
		if _, ok := run.stats[g.VirtualGroupID]; ok {
			run.stats[g.VirtualGroupID] = *g
		}
		return nil
	}).AnyTimes()
	db.EXPECT().DeleteRecoverGVGStats(gomock.Any()).DoAndReturn(func(id uint32) error {
		run.mu.Lock()
		defer run.mu.Unlock()
		delete(run.stats, id)
		return nil
	}).AnyTimes()
	db.EXPECT().DeleteRecoverFailedObjectsByGVG(gomock.Any()).DoAndReturn(func(id uint32) error {
		run.mu.Lock()
		defer run.mu.Unlock()
		maps.DeleteFunc(run.failed, func(_ uint64, gvgID uint32) bool { return gvgID == id })
		return nil
	}).AnyTimes()
	db.EXPECT().GetRecoverFailedObjects(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(gvgIDs []uint32, _, _ uint32) ([]*spdb.RecoverFailedObject, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		run.asked = append(run.asked, gvgIDs)
		return nil, nil
	}).AnyTimes()
	indexAtChain(con, client)
	return run
}

// newStats returns the progress records that the recovery of the slot starts with.
func (run *swapInRun) newStats() []*spdb.RecoverGVGStats {
	if run.vgfID == 0 {
		return []*spdb.RecoverGVGStats{{VirtualGroupID: 9, RedundancyIndex: 1, Limit: recoverBatchSize}}
	}
	return []*spdb.RecoverGVGStats{
		{VirtualGroupFamilyID: 4, VirtualGroupID: 5, RedundancyIndex: -1, Limit: recoverBatchSize},
		{VirtualGroupFamilyID: 4, VirtualGroupID: 6, RedundancyIndex: -1, Limit: recoverBatchSize},
	}
}

// setStats changes the progress record of every GVG of the slot.
func (run *swapInRun) setStats(change func(g *spdb.RecoverGVGStats)) {
	for id, g := range run.stats {
		change(&g)
		run.stats[id] = g
	}
}

// after lets the schedulers run for the duration, then calls f while they wait.
func (run *swapInRun) after(d time.Duration, f func()) {
	time.Sleep(d)
	synctest.Wait()
	run.mu.Lock()
	defer run.mu.Unlock()
	f()
}

func TestRecoverFailedObjectSchedulerStart_EndsRecoveryWithSwapIn(t *testing.T) {
	progress := func(g *spdb.RecoverGVGStats) { g.StartAfter += 50 }
	completed := func(g *spdb.RecoverGVGStats) { g.Status = spdb.Completed }
	for name, tc := range map[string]struct {
		// during changes the chain and the tables while the scheduler runs
		during                      func(t *testing.T, run *swapInRun)
		startErr                    error // of the progress records while the scheduler starts
		wantReserves, wantCompletes int
	}{
		"completed": {wantCompletes: 1, during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() {
				require.Zero(t, run.completes, "the swap-in was completed before the GVG was recovered")
				run.setStats(completed)
			})
		}},
		"cancelled": {during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() { run.chainErr = errors.New("chain unreachable") })
			run.after(time.Minute, func() {
				require.Len(t, run.stats, 1, "the recovery was released while the chain could not be read")
				run.chainErr, run.swapIn = nil, nil
			})
		}},
		"cancelled and reserved again, twice": {wantCompletes: 1, during: func(t *testing.T, run *swapInRun) {
			reservation := run.swapIn
			for range 2 {
				run.after(time.Minute, func() { run.swapIn = nil })
				run.after(2*recoverFailedObjectInterval, func() {
					require.Len(t, run.stats, 1, "the recovery was released while the slot was reserved again")
					run.swapIn = reservation
				})
			}
			run.after(time.Minute, func() {
				require.Len(t, run.stats, 1)
				run.setStats(completed)
			})
		}},
		"gvg deleted": {during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() { run.swapIn, run.holder = nil, 0 })
		}},
		"gvg deleted, the reservation is left": {during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() {
				run.setStats(completed)
				run.holder = 0
			})
		}},
		"completed while the gvg cannot be read": {wantCompletes: 1, during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() {
				run.setStats(completed)
				run.slotErr = errors.New("chain unreachable")
			})
			run.after(time.Minute, func() {
				require.Zero(t, run.completes, "the swap-in was completed without a look at its slot")
				require.Len(t, run.stats, 1, "the recovery was released without a look at its slot")
				run.slotErr = nil
			})
		}},
		"cancelled and reserved for another slot": {during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() {
				run.setStats(completed)
				run.swapIn.TargetSpId = 7
			})
		}},
		"reserved by another sp": {during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() { run.swapIn.SuccessorSpId = 2 })
		}},
		"expired without progress": {during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() { run.dropsExpired = true })
			run.after(swapInValidity, func() {})
		}},
		"expired without progress that could not be read at the start": {startErr: errors.New("database unavailable"), during: func(t *testing.T, run *swapInRun) {
			run.after(time.Minute, func() { run.dropsExpired, run.statsErr = true, nil })
			run.after(swapInValidity, func() {})
		}},
		"expired and not reserved again": {during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() {
				run.dropsExpired, run.reserveErr = true, errors.New("swap in failed")
				run.setStats(progress)
			})
			run.after(swapInValidity+maxReserveTries*time.Minute, func() { require.Equal(t, maxReserveTries*confirmRetryNumber, run.refusals) })
		}},
		"expired and not reserved again at first": {wantReserves: 1, during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() {
				run.dropsExpired, run.reserveErr = true, errors.New("the signer does not answer")
				run.setStats(progress)
			})
			run.after(swapInValidity+time.Minute, func() {
				require.Len(t, run.stats, 1, "the recovery was released after a try")
				run.reserveErr = nil
			})
			run.after(time.Minute, func() {
				require.Equal(t, 1, run.reserves)
				require.Len(t, run.stats, 1)
			})
			run.after(swapInValidity, func() {}) // without progress in the new reservation
		}},
		"expired and reserved again without an answer": {wantReserves: 2, during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() {
				run.dropsExpired, run.confirmErr = true, errors.New("the transaction is not indexed")
				run.setStats(progress)
			})
			run.after(swapInValidity+2*time.Minute, func() {
				require.Equal(t, 1, run.reserves)
				require.Len(t, run.stats, 1, "the recovery was released although the slot is reserved again")
				run.setStats(progress)
			})
			run.after(swapInValidity, func() {
				require.Equal(t, 2, run.reserves, "the tries of a new reservation are counted anew")
				require.Len(t, run.stats, 1)
			})
			run.after(swapInValidity, func() {})
		}},
		"expired in every reservation, with progress in the first two": {wantReserves: 2, during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() { run.dropsExpired = true })
			for i := range 2 {
				run.after(0, func() { run.setStats(progress) })
				run.after(swapInValidity+time.Minute, func() {
					require.Equal(t, i+1, run.reserves)
					require.Len(t, run.stats, 1, "the recovery was released although the slot is reserved again")
				})
			}
			run.after(swapInValidity, func() {})
		}},
		"expired while objects are verified": {wantReserves: 1, during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() { run.dropsExpired = true })
			run.after(time.Minute, func() { run.verified.Add(1) })
			run.after(swapInValidity, func() {
				require.Equal(t, 1, run.reserves)
				require.Len(t, run.stats, 1, "the recovery was released although it verified an object")
			})
			run.after(swapInValidity, func() {})
		}},
		"expired while the progress cannot be read": {wantReserves: 1, during: func(t *testing.T, run *swapInRun) {
			run.after(0, func() {
				run.dropsExpired, run.statsErr = true, errors.New("database unavailable")
				run.setStats(progress)
			})
			run.after(swapInValidity+time.Minute, func() {
				require.Zero(t, run.reserves)
				require.Len(t, run.stats, 1, "the recovery was released although its progress is not known")
				run.statsErr = nil
			})
			run.after(time.Minute, func() { require.Equal(t, 1, run.reserves) })
			run.after(swapInValidity, func() {})
		}},
		"expired reservation still on chain, then completed": {wantCompletes: 1, during: func(t *testing.T, run *swapInRun) {
			run.after(2*swapInValidity, func() {
				require.Len(t, run.stats, 1, "the recovery was released although the reservation is on chain")
				run.setStats(completed)
			})
		}},
		"expired reservation still on chain, then cancelled": {during: func(t *testing.T, run *swapInRun) {
			run.after(2*swapInValidity, func() {
				run.setStats(progress)
				run.swapIn = nil
			})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				run := newSwapInRun(t, m, 0, 9)
				run.statsErr = tc.startErr
				ended := make(chan struct{})
				go func() {
					NewRecoverFailedObjectScheduler(m, 0, 9, 1, &run.verified).Start()
					close(ended)
				}()
				synctest.Wait()

				tc.during(t, run)

				run.after(time.Minute, func() {
					require.Equal(t, tc.wantReserves, run.reserves, "reservations sent")
					require.Equal(t, tc.wantCompletes, run.completes, "completions sent")
					require.Empty(t, run.stats, "the progress records of the ended swap-in were kept")
					require.Empty(t, run.failed, "the failed objects of the ended swap-in were kept")
				})
				<-ended
			})
		})
	}
}

func TestTriggerRecoverForSuccessorSP_RecoversFromFreshProgressRecords(t *testing.T) {
	for name, slot := range map[string]recoverySlot{"family": {vgfID: 4}, "gvg": {gvgID: 9}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				run := newSwapInRun(t, m, slot.vgfID, slot.gvgID)
				// the records of another swap-in of the same GVGs
				run.setStats(func(g *spdb.RecoverGVGStats) { g.Status, g.StartAfter, g.RedundancyIndex = spdb.Completed, 70, 2 })
				want := run.newStats()
				m.recoveriesResumed = true

				require.NoError(t, m.TriggerRecoverForSuccessorSP(context.Background(), slot.vgfID, slot.gvgID, want[0].RedundancyIndex))

				run.after(0, func() {
					for _, g := range want {
						require.Equal(t, *g, run.stats[g.VirtualGroupID])
					}
					require.Empty(t, run.failed, "failed objects of an earlier recovery were kept")
					require.Equal(t, int64(2*len(want)+1), m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers started")
				})
				run.after(time.Minute, func() {
					for _, g := range want {
						require.Equal(t, []uint64{0, 0}, run.listed[g.VirtualGroupID], "the GVG is recovered and verified from its first object")
					}
					require.Equal(t, 1, run.completes)
					require.Empty(t, run.stats, "the progress records of the completed swap-in were kept")
					require.Zero(t, m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers still running")
				})
			})
		})
	}
}

// A recovery starts only for the slot that this SP has reserved on chain, and only while no other recovery runs. A refused
// start changes nothing.
func TestTriggerRecoverForSuccessorSP_Refused(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(m *ManageModular, run *swapInRun)
		vgfID   uint32
		index   int32
		wantErr string
	}{
		"no reservation":          {index: 1, change: func(_ *ManageModular, run *swapInRun) { run.swapIn = nil }, wantErr: "swap in info not exist"},
		"reserved by another sp":  {index: 1, change: func(_ *ManageModular, run *swapInRun) { run.swapIn.SuccessorSpId = 2 }, wantErr: "reserved by sp 2"},
		"another slot":            {index: 2, wantErr: "does not have the redundancy index 2"},
		"the primary slot":        {index: -1, wantErr: "does not have the redundancy index -1"},
		"the target has no slot":  {index: -1, change: func(_ *ManageModular, run *swapInRun) { run.swapIn.TargetSpId = 99 }, wantErr: "does not have the redundancy index -1"},
		"the manager is starting": {index: 1, change: func(m *ManageModular, _ *swapInRun) { m.recoveriesResumed = false }, wantErr: "the manager is starting"},
		"a recovery runs":         {index: 1, change: func(m *ManageModular, _ *swapInRun) { m.verifyTerminationSignal.Add(1) }, wantErr: "a recovery is running"},
		"another start":           {index: 1, change: func(m *ManageModular, _ *swapInRun) { m.recoverStartMux.Lock() }, wantErr: "another recovery is being started"},
		"a family too":            {index: 1, vgfID: 4, wantErr: "not for both"},
	} {
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			run := newSwapInRun(t, m, 0, 9)
			run.setStats(func(g *spdb.RecoverGVGStats) { g.StartAfter = 70 })
			m.recoveriesResumed = true
			if tc.change != nil {
				tc.change(m, run)
			}
			stats, failed := maps.Clone(run.stats), maps.Clone(run.failed)
			running := m.recoverProcessCount.Load() + m.verifyTerminationSignal.Load()

			require.ErrorContains(t, m.TriggerRecoverForSuccessorSP(context.Background(), tc.vgfID, 9, tc.index), tc.wantErr)

			require.Equal(t, stats, run.stats)
			require.Equal(t, failed, run.failed)
			require.Equal(t, running, m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers started")
		})
	}
}

// Of several starts at the same moment one is done. When its recovery has ended the next one can start.
func TestTriggerRecoverForSuccessorSP_StartsOneRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := setup(t)
		run := newSwapInRun(t, m, 0, 9)
		stats := run.stats
		run.stats = make(map[uint32]spdb.RecoverGVGStats)
		require.NoError(t, m.resumeRecoveries(), "without a recovery")
		run.stats = stats
		var started atomic.Int64
		for range 8 {
			go func() {
				if err := m.TriggerRecoverForSuccessorSP(context.Background(), 0, 9, 1); err == nil {
					started.Add(1)
				} else {
					assert.Regexp(t, "a recovery is running|another recovery is being started", err.Error())
				}
			}()
		}
		run.after(0, func() {
			require.Equal(t, int64(1), started.Load())
			require.Equal(t, int64(3), m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers started")
		})
		run.after(time.Minute, func() {
			require.Equal(t, 1, run.completes)
			run.holder = 3
			run.swapIn = &virtualgrouptypes.SwapInInfo{SuccessorSpId: 1, TargetSpId: 3, ExpirationTime: uint64(time.Now().Add(swapInValidity).Unix())}
		})
		require.NoError(t, m.TriggerRecoverForSuccessorSP(context.Background(), 0, 9, 1))
		run.after(time.Minute, func() { require.Equal(t, 2, run.completes) })
	})
}

// A GVG that was completed before the restart is verified from its first object before the swap-in is completed.
func TestResumeRecoveries_VerifiesCompletedGVGs(t *testing.T) {
	for name, slot := range map[string]recoverySlot{"family": {vgfID: 4}, "gvg": {gvgID: 9}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				run := newSwapInRun(t, m, slot.vgfID, slot.gvgID)
				run.setStats(func(g *spdb.RecoverGVGStats) { g.Status, g.StartAfter = spdb.Completed, 70 })
				gvgs := len(run.stats)

				require.NoError(t, m.resumeRecoveries())

				run.after(time.Minute, func() {
					require.Len(t, run.listed, gvgs)
					for id := range run.listed {
						require.Equal(t, []uint64{0}, run.listed[id])
					}
					require.Equal(t, 1, run.completes)
					require.Empty(t, run.stats)
				})
			})
		})
	}
}

// Nothing is started when the progress records can't be read or changed.
func TestResumeRecoveries_FailsWithTheDatabase(t *testing.T) {
	m := setup(t)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().ListRecoverGVGStats().Return([]*spdb.RecoverGVGStats{{VirtualGroupID: 9, RedundancyIndex: 1, Status: spdb.Completed}}, nil)
	db.EXPECT().UpdateRecoverGVGStats(&spdb.RecoverGVGStats{VirtualGroupID: 9, RedundancyIndex: 1, Status: spdb.Processed}).Return(mockErr)
	require.ErrorIs(t, m.resumeRecoveries(), mockErr)
	require.False(t, m.recovering())
	require.False(t, m.recoveriesResumed)
}

func TestResumeRecoveries_ContinuesFromProgressRecords(t *testing.T) {
	for name, slot := range map[string]recoverySlot{"family": {vgfID: 4}, "gvg": {gvgID: 9}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				run := newSwapInRun(t, m, slot.vgfID, slot.gvgID)
				run.setStats(func(g *spdb.RecoverGVGStats) { g.StartAfter, g.NextStartAfter = 70, 70 })
				gvgs := len(run.stats)

				require.NoError(t, m.resumeRecoveries())

				require.True(t, m.recoveriesResumed)
				require.Equal(t, int64(2*gvgs+1), m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers started")
				run.after(time.Minute, func() {
					for id := range run.listed {
						require.Equal(t, []uint64{70, 0}, run.listed[id], "the GVG is recovered from its cursor, then verified")
					}
					require.Len(t, run.listed, gvgs)
					require.Equal(t, 1, run.completes)
					require.Empty(t, run.stats, "the progress records of the completed swap-in were kept")
					require.Zero(t, m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers still running")
				})
			})
		})
	}
}

// The recovery of GVG 9 is another slot and has its own failed objects.
func TestRecoverFailedObjectSchedulerStart_RetriesTheObjectsOfItsSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := setup(t)
		run := newSwapInRun(t, m, 4, 0)
		run.stats[9] = spdb.RecoverGVGStats{VirtualGroupID: 9, RedundancyIndex: 1, Limit: recoverBatchSize}
		ended := make(chan struct{})
		go func() {
			NewRecoverFailedObjectScheduler(m, 4, 0, -1, &run.verified).Start()
			close(ended)
		}()
		run.after(time.Minute, func() {
			require.NotEmpty(t, run.asked)
			for _, gvgIDs := range run.asked {
				require.Equal(t, []uint32{5, 6}, gvgIDs)
			}
			run.swapIn = nil
		})
		<-ended
		require.Equal(t, []uint32{9}, slices.Collect(maps.Keys(run.stats)), "progress records that are left")
	})
}

func TestResumeRecoveries_ReleasesRecoveryWithoutReservation(t *testing.T) {
	for name, change := range map[string]func(run *swapInRun){
		"no reservation":                 func(run *swapInRun) { run.swapIn = nil },
		"the target has lost the family": func(run *swapInRun) { run.holder = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				run := newSwapInRun(t, m, 4, 0)
				change(run)

				require.NoError(t, m.resumeRecoveries())

				run.after(time.Minute, func() {
					require.Empty(t, run.stats)
					require.Empty(t, run.failed)
					require.Zero(t, run.reserves+run.completes)
					require.Zero(t, m.recoverProcessCount.Load()+m.verifyTerminationSignal.Load(), "schedulers still running")
				})
			})
		})
	}
}

// After the release of a recovery its tasks are gone, and no report and no scheduler records a failed object for it. The
// recovery of another GVG and the one of a piece for a download go on.
func TestReleaseGVGRecovery_LeavesNothingBehind(t *testing.T) {
	ctx := context.Background()
	m := setup(t)
	run := newSwapInRun(t, m, 4, 0)
	db := m.baseApp.GfSpDB().(*spdb.MockSPDB)
	db.EXPECT().InsertRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error {
		run.mu.Lock()
		defer run.mu.Unlock()
		run.failed[o.ObjectID] = o.VirtualGroupID
		return nil
	}).AnyTimes()
	m.recoverObjectStats = NewObjectsSegmentsStats()
	m.recoveryTaskMap = make(map[string]string)
	m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), 100)
	m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
	m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	newTask := func(objectID uint64, gvgID uint32, bySuccessor bool) *gfsptask.GfSpRecoverPieceTask {
		task := &gfsptask.GfSpRecoverPieceTask{}
		task.InitRecoverPieceTask(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(objectID), ObjectName: fmt.Sprint(objectID)}, &storagetypes.Params{},
			coretask.DefaultSmallerPriority, 0, -1, 1, MaxRecoveryTime, 1)
		task.SetBySuccessorSP(bySuccessor)
		task.SetGVGID(gvgID)
		m.recoverObjectStats.put(objectID, 0, 1)
		return task
	}
	running, waiting, other, download := newTask(51, 5, true), newTask(52, 5, true), newTask(61, 6, true), newTask(53, 5, false)
	for _, task := range []*gfsptask.GfSpRecoverPieceTask{running, waiting, other, download} {
		require.NoError(t, m.HandleRecoverPieceTask(ctx, task))
	}
	fail := func(task *gfsptask.GfSpRecoverPieceTask) error {
		base := *task.Task
		report := *task
		report.Task = &base
		report.SetError(errors.New("no piece"))
		return m.HandleRecoverPieceTask(ctx, &report)
	}
	for _, task := range []*gfsptask.GfSpRecoverPieceTask{running, waiting, other, download} {
		task.SetRetry(task.GetMaxRetry() + 1) // in its last run
	}

	require.NoError(t, m.releaseGVGRecovery(5))

	require.ErrorIs(t, fail(running), ErrCanceledTask)
	require.False(t, m.recoveryQueue.Has(waiting.Key()))
	require.True(t, m.recoveryQueue.Has(download.Key()))
	require.Len(t, m.recoveryTaskMap, 2)
	require.NoError(t, m.recordFailedObject(&spdb.RecoverFailedObject{ObjectID: 54, VirtualGroupID: 5}))
	require.NoError(t, fail(other))
	require.Equal(t, map[uint64]uint32{6: 6, 61: 6}, run.failed)
}

// A task that waits for an executor during the release of its recovery reaches none, also if the same piece is recovered
// anew by then.
func TestReleaseGVGRecovery_DropsTheTaskOfAnExecutor(t *testing.T) {
	for name, resumed := range map[string]bool{"released": false, "released and started again": true} {
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			newSwapInRun(t, m, 4, 0)
			m.recoveryTaskMap = make(map[string]string)
			m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), 100)
			m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
			m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
			newTask := func(objectID uint64, gvgID uint32, bySuccessor bool) *gfsptask.GfSpRecoverPieceTask {
				task := &gfsptask.GfSpRecoverPieceTask{}
				task.InitRecoverPieceTask(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(objectID)}, &storagetypes.Params{},
					coretask.DefaultSmallerPriority, 0, -1, 1, MaxRecoveryTime, 1)
				task.SetBySuccessorSP(bySuccessor)
				task.SetGVGID(gvgID)
				return task
			}
			handOut := func(task *gfsptask.GfSpRecoverPieceTask) {
				require.NoError(t, m.recoveryQueue.Push(task))
				require.Same(t, task, m.nextTask(&rcmgr.Unlimited{}, "executor"))
			}
			released, download, other := newTask(51, 5, true), newTask(53, 5, false), newTask(61, 6, true)
			handOut(released)
			handOut(download)
			handOut(other)

			require.NoError(t, m.releaseGVGRecovery(5))

			require.False(t, m.recoveryQueue.Has(released.Key()))
			require.True(t, m.recoveryQueue.Has(download.Key()))
			require.True(t, m.recoveryQueue.Has(other.Key()))
			if resumed {
				handOut(newTask(51, 5, true))
				return
			}
			require.Nil(t, m.nextTask(&rcmgr.Unlimited{}, "executor"))
			released.SetError(mockErr)
			require.Equal(t, ErrCanceledTask, m.HandleRecoverPieceTask(context.Background(), released))
		})
	}
}

func TestRecoverGVGScheduler_DropsTheBatchQueuedDuringARelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := setup(t)
		m.recoverObjectStats = NewObjectsSegmentsStats()
		m.recoveryTaskMap = make(map[string]string)
		m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), 100)
		m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
		m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
		ctrl := gomock.NewController(t)
		con, db, client := consensus.NewMockConsensus(ctrl), spdb.NewMockSPDB(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
		m.baseApp.SetConsensus(con)
		m.baseApp.SetGfSpDB(db)
		m.baseApp.SetGfSpClient(client)
		released := false
		db.EXPECT().GetRecoverGVGStats(uint32(9)).DoAndReturn(func(uint32) (*spdb.RecoverGVGStats, error) {
			if released {
				return nil, gorm.ErrRecordNotFound
			}
			return &spdb.RecoverGVGStats{VirtualGroupID: 9, RedundancyIndex: 1, Limit: 10, Status: spdb.Processing}, nil
		}).AnyTimes()
		db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).Return(nil).AnyTimes()
		db.EXPECT().DeleteRecoverFailedObjectsByGVG(uint32(9)).Return(nil)
		db.EXPECT().DeleteRecoverGVGStats(uint32(9)).DoAndReturn(func(uint32) error { released = true; return nil })
		client.EXPECT().ListObjectsInGVG(gomock.Any(), uint32(9), uint64(0), uint32(10)).Return([]*metadatatypes.ObjectDetails{{
			Object: &metadatatypes.Object{ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(91), PayloadSize: 25}},
			Gvg:    &virtualgrouptypes.GlobalVirtualGroup{Id: 9},
		}}, nil)
		con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, int64) (*storagetypes.Params, error) {
			require.NoError(t, m.releaseGVGRecovery(9))
			return &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 10}}, nil
		})
		queued := make(chan int, 1)
		go func() {
			time.Sleep(recoverInterval + time.Second)
			queued <- m.recoveryQueue.Len()
		}()

		NewRecoverGVGScheduler(m, 9, 1).Start()

		require.Equal(t, 3, <-queued)
		require.Zero(t, m.recoveryQueue.Len())
	})
}

// The progress record is read as released until the deadline and as completed after it, so a scheduler
// that does not stop on a released recovery still returns.
func TestGVGSchedulers_StopWhenRecoveryIsReleased(t *testing.T) {
	const deadline = time.Hour
	for name, start := range map[string]func(m *ManageModular){
		"recover": func(m *ManageModular) { NewRecoverGVGScheduler(m, 9, 1).Start() },
		"monitor": func(m *ManageModular) {
			s := NewRecoverGVGScheduler(m, 9, 1)
			s.currentBatchObjectIDs[objectVersion{objectID: 91}] = struct{}{}
			s.monitorBatch()
		},
		"verify": func(m *ManageModular) { NewVerifyGVGScheduler(m, 9, 1, new(atomic.Uint64)).Start() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				m.recoverObjectStats = NewObjectsSegmentsStats()
				m.recoverObjectStats.put(91, 0, 1)
				ctrl := gomock.NewController(t)
				con := consensus.NewMockConsensus(ctrl)
				db := spdb.NewMockSPDB(ctrl)
				m.baseApp.SetConsensus(con)
				m.baseApp.SetGfSpDB(db)
				started := time.Now()
				db.EXPECT().GetRecoverGVGStats(uint32(9)).DoAndReturn(func(uint32) (*spdb.RecoverGVGStats, error) {
					if time.Since(started) > deadline {
						return &spdb.RecoverGVGStats{VirtualGroupID: 9, RedundancyIndex: 1, Status: spdb.Completed}, nil
					}
					return nil, gorm.ErrRecordNotFound
				}).AnyTimes()
				db.EXPECT().InsertRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error {
					t.Errorf("object %d of a released recovery was recorded as failed", o.ObjectID)
					return nil
				}).AnyTimes()
				db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).Return(nil).AnyTimes()

				start(m)

				require.Less(t, time.Since(started), time.Minute, "the scheduler kept running after the recovery was released")
			})
		})
	}
}
