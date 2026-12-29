package signer

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
)

func TestDefaultSignerOptions_RejectsGasMarginAboveLimit(t *testing.T) {
	clearSignerKeyEnvironment(t)
	cfg := signerConfigWithChain()
	cfg.Chain.EvmGasMarginPercent = gfspconfig.MaxEvmGasMarginPercent + 1

	err := DefaultSignerOptions(&SignModular{}, cfg)
	require.ErrorContains(t, err, "EvmGasMarginPercent 101 is above 100")
}

func TestDefaultSignerOptions_DefaultsGasMarginAndLimits(t *testing.T) {
	clearSignerKeyEnvironment(t)
	cfg := signerConfigWithChain()

	// The call fails later on the missing keys; the defaults are set before that.
	_ = DefaultSignerOptions(&SignModular{}, cfg)
	require.Equal(t, gfspconfig.DefaultEvmGasMarginPercent, cfg.Chain.EvmGasMarginPercent)
	// Upper bounds sit above the gas measured on a v2 network (seal: up to 473k).
	require.Equal(t, uint64(DefaultSealGasLimit), cfg.Chain.SealGasLimit)
	require.Greater(t, cfg.Chain.SealGasLimit, uint64(473_079))
}

func TestDefaultSignerOptions_ReceiptPollInterval(t *testing.T) {
	clearSignerKeyEnvironment(t)
	for name, tc := range map[string]struct {
		set, want uint64
		wantErr   string
	}{
		"not set": {0, gfspconfig.DefaultEvmReceiptPollIntervalMs, ""},
		"longest": {gfspconfig.MaxEvmReceiptPollIntervalMs, gfspconfig.MaxEvmReceiptPollIntervalMs, ""},
		"above":   {gfspconfig.MaxEvmReceiptPollIntervalMs + 1, gfspconfig.MaxEvmReceiptPollIntervalMs + 1, "EvmReceiptPollIntervalMs 10001 is above 10000"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := signerConfigWithChain()
			cfg.Chain.EvmReceiptPollIntervalMs = tc.set

			// The call fails later on the missing keys; the limit is checked before that.
			err := DefaultSignerOptions(&SignModular{}, cfg)
			require.Error(t, err)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NotContains(t, err.Error(), "EvmReceiptPollIntervalMs")
			}
			require.Equal(t, tc.want, cfg.Chain.EvmReceiptPollIntervalMs)
		})
	}
}

func TestDefaultSignerOptions_DefaultsEvmSealsInFlight(t *testing.T) {
	clearSignerKeyEnvironment(t)
	for configured, want := range map[uint64]uint64{0: gfspconfig.DefaultEvmSealsInFlight, 1: 1, 64: 64} {
		cfg := signerConfigWithChain()
		cfg.Chain.EvmSealsInFlight = configured
		// The call fails later on the missing keys; the limit is checked before that.
		require.NotContains(t, DefaultSignerOptions(&SignModular{}, cfg).Error(), "EvmSealsInFlight")
		require.Equal(t, want, cfg.Chain.EvmSealsInFlight)
	}
	cfg := signerConfigWithChain()
	cfg.Chain.EvmSealsInFlight = gfspconfig.MaxEvmSealsInFlight + 1
	require.ErrorContains(t, DefaultSignerOptions(&SignModular{}, cfg), "EvmSealsInFlight 65 is above 64")
}
