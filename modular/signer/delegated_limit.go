package signer

import (
	"strings"
	"sync"
	"time"
)

// delegatedTx is a transaction that the operator account was asked to send for an account.
type delegatedTx struct {
	account string
	at      time.Time
}

// delegatedTxLimit counts the delegated transactions within the window. Every gateway sends its requests to the signer,
// so the count is the one of the storage provider. It is in memory and starts again with the signer.
type delegatedTxLimit struct {
	window     time.Duration
	perAccount uint64
	total      uint64

	mux       sync.Mutex
	sent      []delegatedTx     // the oldest first, at most total
	ofAccount map[string]uint64 // how many of sent an account has
}

// take counts a transaction for the account, or refuses it if the account or the storage provider is at its limit.
// It reads the clock under the lock, so sent is in the order of time.
func (l *delegatedTxLimit) take(account string, clock func() time.Time) error {
	account = strings.ToLower(account)
	l.mux.Lock()
	defer l.mux.Unlock()
	now := clock()
	for len(l.sent) > 0 && now.Sub(l.sent[0].at) >= l.window {
		old := l.sent[0].account
		if l.ofAccount[old]--; l.ofAccount[old] == 0 {
			delete(l.ofAccount, old)
		}
		l.sent = l.sent[1:]
	}
	if l.ofAccount[account] >= l.perAccount {
		return ErrDelegatedTxAccountLimit
	}
	if uint64(len(l.sent)) >= l.total {
		return ErrDelegatedTxTotalLimit
	}
	if l.ofAccount == nil {
		l.ofAccount = make(map[string]uint64)
	}
	l.ofAccount[account]++
	l.sent = append(l.sent, delegatedTx{account: account, at: now})
	return nil
}
