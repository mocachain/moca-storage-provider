package signer

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ethereum/go-ethereum"
	ethcmn "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/require"
)

func TestWaitForEvmReceipt(t *testing.T) {
	original := transactionReceiptFn
	t.Cleanup(func() { transactionReceiptFn = original })
	mined := &ethtypes.Receipt{Status: ethtypes.ReceiptStatusSuccessful}
	const interval = 300 * time.Millisecond
	for name, tc := range map[string]struct {
		answers []any
		wantErr string
	}{
		"in the third answer":              {[]any{ethereum.NotFound, ethereum.NotFound, mined}, ""},
		"the block is not stored yet":      {[]any{errors.New("block not found at height 7"), mined}, ""},
		"the transaction failed":           {[]any{ethereum.NotFound, &ethtypes.Receipt{Status: ethtypes.ReceiptStatusFailed}}, "has failed with response code"},
		"the node can't be asked":          {[]any{errors.New("connection refused")}, "connection refused"},
		"the transaction is never in time": {nil, context.DeadlineExceeded.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start, calls := time.Now(), 0
				transactionReceiptFn = func(context.Context, *ethclient.Client, ethcmn.Hash) (*ethtypes.Receipt, error) {
					calls++
					require.Equal(t, time.Duration(calls)*interval, time.Since(start), "query %d", calls)
					if tc.answers == nil {
						return nil, ethereum.NotFound
					}
					receipt, _ := tc.answers[calls-1].(*ethtypes.Receipt)
					err, _ := tc.answers[calls-1].(error)
					return receipt, err
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*interval+interval/2)
				defer cancel()
				receipt, err := waitForEvmReceipt(ctx, nil, interval, ethcmn.HexToHash("0x01"))
				if tc.answers == nil {
					require.Equal(t, 10, calls)
				} else {
					require.Equal(t, len(tc.answers), calls)
				}
				if tc.wantErr != "" {
					require.ErrorContains(t, err, tc.wantErr)
					return
				}
				require.NoError(t, err)
				require.Equal(t, mined, receipt)
			})
		})
	}
}
