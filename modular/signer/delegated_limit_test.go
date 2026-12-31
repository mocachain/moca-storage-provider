package signer

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func at(now time.Time) func() time.Time {
	return func() time.Time { return now }
}

func TestDelegatedTxLimit_CountsAnAccount(t *testing.T) {
	limit := delegatedTxLimit{window: 24 * time.Hour, perAccount: 2, total: 10}
	start := time.Unix(1_700_000_000, 0)
	require.NoError(t, limit.take("0xAb", at(start)))
	require.NoError(t, limit.take("0xab", at(start.Add(12*time.Hour))))
	require.ErrorIs(t, limit.take("0xAB", at(start.Add(24*time.Hour-time.Second))), ErrDelegatedTxAccountLimit)
	require.NoError(t, limit.take("0xcd", at(start.Add(24*time.Hour-time.Second))), "another account")
	require.Len(t, limit.sent, 3, "a refused transaction doesn't count")
	require.NoError(t, limit.take("0xab", at(start.Add(24*time.Hour))), "the first one is a day old")
	require.ErrorIs(t, limit.take("0xab", at(start.Add(24*time.Hour))), ErrDelegatedTxAccountLimit)
	require.NoError(t, limit.take("0xab", at(start.Add(36*time.Hour))), "the second one is a day old")
}

func TestDelegatedTxLimit_CountsAllAccounts(t *testing.T) {
	limit := delegatedTxLimit{window: 24 * time.Hour, perAccount: 2, total: 3}
	start := time.Unix(1_700_000_000, 0)
	for i := range 3 {
		require.NoError(t, limit.take(fmt.Sprintf("0x%d", i), at(start.Add(time.Duration(i)*time.Hour))))
	}
	require.ErrorIs(t, limit.take("0x9", at(start.Add(24*time.Hour-time.Second))), ErrDelegatedTxTotalLimit)
	require.NoError(t, limit.take("0x9", at(start.Add(24*time.Hour))), "the first one is a day old")
	require.ErrorIs(t, limit.take("0x9", at(start.Add(24*time.Hour))), ErrDelegatedTxTotalLimit)
	require.Len(t, limit.sent, 3)
}

func TestDelegatedTxLimit_WindowOfAnHour(t *testing.T) {
	limit := delegatedTxLimit{window: time.Hour, perAccount: 1, total: 2}
	start := time.Unix(1_700_000_000, 0)
	require.NoError(t, limit.take("0x1", at(start)))
	require.ErrorIs(t, limit.take("0x1", at(start.Add(time.Hour-time.Second))), ErrDelegatedTxAccountLimit)
	require.NoError(t, limit.take("0x2", at(start.Add(time.Hour-time.Second))))
	require.ErrorIs(t, limit.take("0x3", at(start.Add(time.Hour-time.Second))), ErrDelegatedTxTotalLimit)
	require.NoError(t, limit.take("0x1", at(start.Add(time.Hour))), "the first one is an hour old")
}

func TestDelegatedTxLimit_ForgetsAnAccountWithItsLastEntry(t *testing.T) {
	limit := delegatedTxLimit{window: time.Hour, perAccount: 2, total: 10}
	start := time.Unix(1_700_000_000, 0)
	require.NoError(t, limit.take("0x1", at(start)))
	require.NoError(t, limit.take("0x2", at(start)))
	require.NoError(t, limit.take("0x2", at(start.Add(time.Minute))))
	require.NoError(t, limit.take("0x3", at(start.Add(time.Hour))))
	require.Equal(t, map[string]uint64{"0x2": 1, "0x3": 1}, limit.ofAccount)
}

func TestDelegatedTxLimit_ConcurrentRequestsStayInOrder(t *testing.T) {
	const accounts, requests = 8, 200
	limit := delegatedTxLimit{window: time.Hour, perAccount: 150, total: 1000}
	clock := func() time.Time {
		if limit.mux.TryLock() {
			limit.mux.Unlock()
			t.Error("the clock is read without the lock")
		}
		return time.Now()
	}
	var wg sync.WaitGroup
	for i := range accounts {
		wg.Go(func() {
			for range requests {
				_ = limit.take(fmt.Sprintf("0x%d", i), clock)
			}
		})
	}
	wg.Wait()
	require.Len(t, limit.sent, 1000)
	require.True(t, slices.IsSortedFunc(limit.sent, func(a, b delegatedTx) int { return a.at.Compare(b.at) }))
	counted := make(map[string]uint64)
	for _, tx := range limit.sent {
		counted[tx.account]++
	}
	require.Equal(t, counted, limit.ofAccount)
	for account, n := range counted {
		require.LessOrEqual(t, n, uint64(150), account)
	}
}

// Each way to send a delegated transaction asks the limit first. The signer has no client here, so a request that passes
// the limit panics.
func TestSignModular_LimitsEveryDelegatedTx(t *testing.T) {
	const account = "0x00000000000000000000000000000000000000AA"
	create := &storagetypes.MsgDelegateCreateObject{Creator: account}
	update := &storagetypes.MsgDelegateUpdateObjectContent{Updater: account}
	for name, send := range map[string]func(*SignModular) (string, error){
		"create":     func(s *SignModular) (string, error) { return s.DelegateCreateObject(context.Background(), create) },
		"create evm": func(s *SignModular) (string, error) { return s.DelegateCreateObjectEvm(context.Background(), create) },
		"update": func(s *SignModular) (string, error) {
			return s.DelegateUpdateObjectContent(context.Background(), update)
		},
		"update evm": func(s *SignModular) (string, error) {
			return s.DelegateUpdateObjectContentEvm(context.Background(), update)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &SignModular{delegatedTxs: delegatedTxLimit{window: time.Hour, perAccount: 1, total: 2}}
			require.Panics(t, func() { _, _ = send(s) })
			_, err := send(s)
			require.ErrorIs(t, err, ErrDelegatedTxAccountLimit)
			require.EqualValues(t, http.StatusTooManyRequests, gfsperrors.MakeGfSpError(err).GetHttpStatusCode())
		})
	}
}

func TestDefaultSignerOptions_DelegatedTxLimits(t *testing.T) {
	clearSignerKeyEnvironment(t)
	for _, tc := range []struct {
		name                   string
		hours, account, total  uint64
		wantHours              int
		wantAccount, wantTotal uint64
		wantErr                string
	}{
		{name: "defaults", wantHours: 24, wantAccount: 1000, wantTotal: 100000},
		{name: "all set", hours: 1, account: 7, total: 70, wantHours: 1, wantAccount: 7, wantTotal: 70},
		{name: "a total below the default of an account", total: 5, wantHours: 24, wantAccount: 5, wantTotal: 5},
		{name: "an account above the total", account: 8, total: 7, wantErr: "DelegatedTxPerAccount 8 is above DelegatedTxTotal 7"},
		{name: "an account above the default of the total", account: 100001, wantErr: "DelegatedTxPerAccount 100001 is above DelegatedTxTotal 100000"},
		{name: "a total above the maximum", total: gfspconfig.MaxDelegatedTxTotal + 1, wantErr: "DelegatedTxTotal 200001 is above 200000"},
		{name: "a window above the maximum", hours: 25, wantErr: "DelegatedTxWindowHours 25 is above 24"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := signerConfigWithChain()
			cfg.Chain.DelegatedTxWindowHours, cfg.Chain.DelegatedTxPerAccount, cfg.Chain.DelegatedTxTotal = tc.hours, tc.account, tc.total
			s := &SignModular{}
			err := DefaultSignerOptions(s, cfg)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			// The call fails later on the missing keys; the limits are set before that.
			require.NotContains(t, err.Error(), "DelegatedTx")
			require.Equal(t, time.Duration(tc.wantHours)*time.Hour, s.delegatedTxs.window)
			require.Equal(t, tc.wantAccount, s.delegatedTxs.perAccount)
			require.Equal(t, tc.wantTotal, s.delegatedTxs.total)
		})
	}
}
