package signer

import (
	"cmp"
	"context"
	stderrors "errors"
	"fmt"
	"slices"
	"sync"
	"time"

	ethcmn "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/pkg/log"
)

// Optimistic sends of the seal account.
//
// A seal takes the next nonce and is sent while earlier seals still wait for
// their block, up to [Chain] EvmSealsInFlight at a time. Its evidence and a
// row in state optimistic are committed before the send. Rows of one account
// are sent in the order of their nonces, under the scope lock, and an object
// has at most one of them.
//
// One loop per signer asks for the receipts, in the order of the nonces, every
// EvmReceiptPollIntervalMs while a row is open, and ends the row of each
// transaction that is in a block.
//
// The account is held (no seal is sent) when a send is refused for its nonce,
// when the answer to a send stays unknown, when the oldest open transaction
// has no receipt for evmFlightCheckInterval, when a row was handled by someone
// else, and when rows are loaded for a new lease. While it is held, the loop
// checks each open row as a pending row is checked (evm_state_auto.go): its
// receipt, the chain's own evidence, or the same bytes sent again. Once no row
// is open the next seal reads the account nonce from the chain and sending
// goes on.
//
// All other transactions keep the one pending row of their scope. A rejected
// seal shares the seal account: it runs when no seal is open, and seals wait
// for it.

const (
	// evmReceiptWait bounds how long a request waits for its receipt.
	evmReceiptWait = 5 * time.Minute
	// evmFlightCheckInterval is how long the oldest open transaction may stay
	// without a receipt before the account is held, and the time between two
	// checks of a held account.
	evmFlightCheckInterval = 10 * time.Second
)

var (
	errEvmAccountHeld    = stderrors.New("the seal account settles its open transactions before it sends again")
	errEvmSignerStopping = stderrors.New("the signer is stopping")
)

// evmFlight is an optimistic row this process watches.
type evmFlight struct {
	row pendingRecord
	// object is "bucket/object"; empty for a row loaded from the DB.
	object string

	// Guarded by evmFlights.mu. err is read after done is closed.
	waiting bool // a request waits for the result
	ended   bool
	err     error
	done    chan struct{}
}

// evmFlights is what the seal account has in flight. The DB rows stay the
// source of truth; after a restart they are loaded into it.
type evmFlights struct {
	checkEvery time.Duration
	// ctx ends when the signer stops.
	ctx  context.Context
	stop context.CancelFunc

	mu   sync.Mutex
	open map[uint64]*evmFlight // by row id
	// held: nothing is sent until no row is open and the nonce was read again.
	held bool
	// alone counts the requests that wait for an account without open rows.
	alone int
	// progressAt is when a row last ended, or the first one was opened.
	progressAt time.Time
	// checkedAt is when a held account was last checked.
	checkedAt time.Time
	running   bool
	// changed is closed and replaced on every change that can give a waiting
	// request its turn.
	changed chan struct{}
}

func newEvmFlights() *evmFlights {
	ctx, stop := context.WithCancel(context.Background())
	return &evmFlights{
		checkEvery: evmFlightCheckInterval, ctx: ctx, stop: stop,
		open: map[uint64]*evmFlight{}, changed: make(chan struct{}),
	}
}

// shutdown ends the loop and every wait. The open rows stay in the DB.
func (f *evmFlights) shutdown() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stop()
}

func (f *evmFlights) notifyLocked() {
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *evmFlights) notify() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifyLocked()
}

// add opens a flight for row. A row that is already open is left as it is.
func (f *evmFlights) add(row pendingRecord, object string, waiting bool) *evmFlight {
	f.mu.Lock()
	defer f.mu.Unlock()
	if flight, ok := f.open[row.ID]; ok {
		return flight
	}
	if len(f.open) == 0 {
		f.progressAt = time.Now()
	}
	flight := &evmFlight{row: row, object: object, waiting: waiting, done: make(chan struct{})}
	f.open[row.ID] = flight
	return flight
}

// end closes a flight with the result err and reports whether a request still
// waited for it.
func (f *evmFlights) end(flight *evmFlight, err error) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.open, flight.row.ID)
	f.progressAt = time.Now()
	waited := flight.waiting
	flight.waiting, flight.ended, flight.err = false, true, err
	close(flight.done)
	f.notifyLocked()
	return waited
}

// leave marks that no request waits for flight any more. It reports false
// when the flight ended first; then its result is set.
func (f *evmFlights) leave(flight *evmFlight) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if flight.ended {
		return false
	}
	flight.waiting = false
	return true
}

func (f *evmFlights) isWaiting(flight *evmFlight) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return flight.waiting
}

// list is the open flights in the order of their nonces.
func (f *evmFlights) list() []*evmFlight {
	f.mu.Lock()
	defer f.mu.Unlock()
	flights := make([]*evmFlight, 0, len(f.open))
	for _, flight := range f.open {
		flights = append(flights, flight)
	}
	slices.SortFunc(flights, func(a, b *evmFlight) int {
		return cmp.Or(cmp.Compare(a.row.Nonce, b.row.Nonce), cmp.Compare(a.row.ID, b.row.ID))
	})
	return flights
}

// hasNonce reports whether a transaction of scope at nonce is open.
func (f *evmFlights) hasNonce(scope SignType, nonce uint64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, flight := range f.open {
		if flight.row.Scope == scope && flight.row.Nonce == nonce {
			return true
		}
	}
	return false
}

func (f *evmFlights) hold() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdLocked()
}

func (f *evmFlights) holdLocked() {
	if !f.held {
		f.held, f.checkedAt = true, time.Time{}
	}
}

func (f *evmFlights) isHeld() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.held
}

func (f *evmFlights) resume() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = false
	f.notifyLocked()
}

// checkDue reports whether the open rows are to be checked now. It holds the
// account when the oldest transaction made no progress for checkEvery.
func (f *evmFlights) checkDue(now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.open) == 0 {
		return false
	}
	if now.Sub(f.progressAt) >= f.checkEvery {
		f.holdLocked()
	}
	if !f.held || now.Sub(f.checkedAt) < f.checkEvery {
		return false
	}
	f.checkedAt = now
	return true
}

// room reports whether turn may send now. A turn with a limit of one needs an
// account without open rows and goes before the others.
func (f *evmFlights) room(turn *sealTurn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.roomLocked(turn)
}

func (f *evmFlights) roomLocked(turn *sealTurn) bool {
	if turn.limit <= 1 {
		return len(f.open) == 0
	}
	if f.alone != 0 {
		return false
	}
	if len(f.open) == 0 {
		return true
	}
	if f.held || uint64(len(f.open)) >= turn.limit {
		return false
	}
	for _, flight := range f.open {
		if flight.object == turn.object {
			return false
		}
	}
	return true
}

// wait returns when turn may have room, or when the lease is not held: then
// the request fails under the scope lock.
func (f *evmFlights) wait(ctx context.Context, turn *sealTurn, lease *evmLease) error {
	for {
		f.mu.Lock()
		ready, changed := f.roomLocked(turn), f.changed
		f.mu.Unlock()
		if f.ctx.Err() != nil {
			return errEvmSignerStopping
		}
		if _, ok := lease.fence(); ready || !ok {
			return nil
		}
		select {
		case <-changed:
		case <-f.ctx.Done():
		case <-ctx.Done():
			return fmt.Errorf("waiting for earlier transactions of the seal account: %w", ctx.Err())
		}
	}
}

func (f *evmFlights) waitAlone(delta int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alone += delta
	f.notifyLocked()
}

// sealTurn is a request's right to sign with the seal account. It holds the
// scope lock until release.
type sealTurn struct {
	client *MocaChainSignClient
	scope  SignType
	object string
	// limit is how many transactions of the account may be in flight with
	// this one; up to one means that nothing else is.
	limit uint64

	locked bool
	// ready: the turn had room, under lease epoch epoch.
	ready bool
	epoch uint64
}

// takeSealTurn waits until the seal account has room for a transaction on the
// object and takes the scope lock.
func (client *MocaChainSignClient) takeSealTurn(ctx context.Context, scope SignType, bucket, object string,
	limit uint64,
) (*sealTurn, error) {
	turn := &sealTurn{client: client, scope: scope, object: bucket + "/" + object, limit: limit}
	if err := turn.take(ctx); err != nil {
		return nil, err
	}
	return turn, nil
}

func (turn *sealTurn) take(ctx context.Context) error {
	client, st := turn.client, turn.client.evm
	turn.ready = false
	if st == nil {
		turn.lock()
		return nil
	}
	flights := st.flights
	if turn.limit <= 1 {
		flights.waitAlone(1)
		defer flights.waitAlone(-1)
	}
	for {
		if err := flights.wait(ctx, turn, st.lease); err != nil {
			return err
		}
		turn.lock()
		fence, ok := st.lease.fence()
		if !ok || client.syncEvmScopeEpoch(ctx, st, fence, turn.scope, nil) != nil {
			// resolvePendingEvmTx reports either one to the request.
			return nil
		}
		if !flights.room(turn) {
			turn.release()
			continue
		}
		if flights.isHeld() {
			nonce, err := client.getNonceOnChain(ctx, client.mocaClients[turn.scope])
			if err != nil {
				turn.release()
				return fmt.Errorf("failed to get seal account nonce, error: %w", err)
			}
			client.sealAccNonce = nonce
			flights.resume()
		}
		turn.ready, turn.epoch = true, fence.Epoch
		return nil
	}
}

func (turn *sealTurn) lock() {
	turn.client.sealLock.Lock()
	turn.locked = true
}

func (turn *sealTurn) release() {
	if turn.locked {
		turn.locked = false
		turn.client.sealLock.Unlock()
	}
}

// refreshNonce holds the account after a send was refused for its nonce and
// takes the turn again, which reads the nonce from the chain once no
// transaction is open.
func (turn *sealTurn) refreshNonce(ctx context.Context) error {
	if st := turn.client.evm; st != nil {
		st.flights.hold()
	}
	turn.release()
	return turn.take(ctx)
}

// submitSealEvmTx sends a transaction of the seal account under turn and
// waits for its receipt. With a limit above one the turn is released after the
// send, so that the next one can follow. The results are those of submitEvmTx.
func (client *MocaChainSignClient) submitSealEvmTx(ctx context.Context, turn *sealTurn, operation ethcmn.Hash,
	nonce uint64, signedTx *types.Transaction,
) (string, error) {
	st := client.evm
	if st == nil {
		return "", errEvmStateNotConfigured
	}
	fence, ok := st.lease.fence()
	if !ok {
		return "", errEvmLeaseNotHeld
	}
	if !turn.ready || turn.epoch != fence.Epoch || st.flights.isHeld() {
		// Nothing is recorded or sent: the caller takes the turn again.
		return "", &evmNonceRejectedError{err: errEvmAccountHeld}
	}
	if turn.limit <= 1 {
		txHash, err := client.submitEvmTx(ctx, turn.scope, operation, nonce, signedTx)
		if txHash != "" {
			client.sealAccNonce = nonce + 1
		}
		return txHash, err
	}
	row, confirmed, err := client.recordAndSendEvmTx(ctx, st, fence, turn.scope, operation, nonce, signedTx, true)
	if err != nil {
		return "", err
	}
	flight := st.flights.add(row, turn.object, true)
	if !confirmed {
		st.flights.hold()
	}
	client.sealAccNonce = nonce + 1
	client.watchFlights(st)
	turn.release()
	return row.TxHash.String(), client.waitFlight(ctx, st, flight)
}

// waitFlight waits until the loop ends flight. A request that leaves earlier
// leaves the row open; its result is kept for the next request.
func (client *MocaChainSignClient) waitFlight(ctx context.Context, st *evmState, flight *evmFlight) error {
	waitCtx, cancel := context.WithTimeout(ctx, evmReceiptWait)
	defer cancel()
	var reason error
	select {
	case <-flight.done:
		return flight.err
	case <-waitCtx.Done():
		reason = waitCtx.Err()
	case <-st.flights.ctx.Done():
		reason = errEvmSignerStopping
	}
	if !st.flights.leave(flight) {
		return flight.err
	}
	return fmt.Errorf("EVM transaction submitted but unconfirmed: scope=%s nonce=%d hash=%s: %w",
		flight.row.Scope, flight.row.Nonce, flight.row.TxHash.Hex(), reason)
}

// loadFlights opens a flight for every optimistic row of the scope and holds
// the account when there is any. Callers hold the scope lock.
func (client *MocaChainSignClient) loadFlights(ctx context.Context, st *evmState, scope SignType) error {
	rows, err := st.store.ListOptimistic(ctx, st.chainID)
	if err != nil {
		return fmt.Errorf("failed to read EVM optimistic state: %w", err)
	}
	for _, row := range rows {
		if row.Scope == scope {
			st.flights.add(row, "", false)
		}
	}
	if len(st.flights.list()) != 0 {
		st.flights.hold()
		client.watchFlights(st)
	}
	return nil
}

// watchFlights starts the loop unless it runs. The loop ends when no row is
// open.
func (client *MocaChainSignClient) watchFlights(st *evmState) {
	flights := st.flights
	flights.mu.Lock()
	defer flights.mu.Unlock()
	if flights.running || len(flights.open) == 0 || flights.ctx.Err() != nil {
		return
	}
	flights.running = true
	st.workers.Add(1)
	go func() {
		defer st.workers.Done()
		interval := client.evmReceiptPollInterval
		if interval <= 0 {
			interval = time.Duration(gfspconfig.DefaultEvmReceiptPollIntervalMs) * time.Millisecond
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for !flights.idle() {
			select {
			case <-ticker.C:
				client.pollFlights(flights.ctx, st)
			case <-flights.ctx.Done():
			}
		}
	}()
}

// idle reports whether the loop has nothing left to do, and if so marks it
// ended.
func (f *evmFlights) idle() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.open) != 0 && f.ctx.Err() == nil {
		return false
	}
	f.running = false
	return true
}

// pollFlights is one round of the loop. It asks for receipts up to the first
// transaction that has none.
func (client *MocaChainSignClient) pollFlights(ctx context.Context, st *evmState) {
	fence, ok := st.lease.fence()
	if !ok {
		// Requests that wait for a turn fail without a lease.
		st.flights.notify()
		return
	}
	for _, flight := range st.flights.list() {
		receipt := client.flightReceipt(ctx, flight)
		if receipt == nil || !client.endWithReceipt(ctx, st, fence, flight, receipt) {
			break
		}
	}
	if st.flights.checkDue(time.Now()) {
		client.checkFlights(ctx, st, fence)
	}
}

func (client *MocaChainSignClient) flightReceipt(ctx context.Context, flight *evmFlight) *types.Receipt {
	qctx, cancel := context.WithTimeout(ctx, evmChainQueryTimeout)
	defer cancel()
	receipt, err := transactionReceiptFn(qctx, client.evmClient, flight.row.TxHash)
	if err != nil {
		return nil
	}
	return receipt
}

// checkFlights checks every open row of a held account, in the order of the
// nonces, and sends the bytes of those the chain does not decide again.
func (client *MocaChainSignClient) checkFlights(ctx context.Context, st *evmState, fence evmFence) {
	client.sealLock.Lock()
	defer client.sealLock.Unlock()
	rctx, cancel := evmStateCtx(ctx)
	defer cancel()
	// A refusal that is not recorded yet comes before any bytes are sent.
	if _, handled, err := client.retryEvmMemory(rctx, st, fence, SignSeal, ethcmn.Hash{}); handled {
		log.CtxWarnw(ctx, "failed to check the optimistic EVM transactions", "error", err)
		return
	}
	rows, err := st.store.ListOptimistic(rctx, st.chainID)
	if err != nil {
		log.CtxWarnw(ctx, "failed to read EVM optimistic state", "error", err)
		return
	}
	log.CtxWarnw(ctx, "the seal account settles its open EVM transactions", "open", len(rows))
	for _, flight := range st.flights.list() {
		index := slices.IndexFunc(rows, func(row pendingRecord) bool { return row.ID == flight.row.ID })
		if index < 0 {
			client.endGone(ctx, st, flight)
			continue
		}
		row := rows[index]
		ectx, cancelEvidence := evmStateCtx(ctx)
		signedTx, err := st.loadEvidence(ectx, &fence, "optimistic", row.ID, row.ref(), row.audit(""))
		cancelEvidence()
		if err != nil {
			continue
		}
		if receipt := client.flightReceipt(ctx, flight); receipt != nil {
			client.endWithReceipt(ctx, st, fence, flight, receipt)
			continue
		}
		moved, sent, err := client.autoDisposePending(ctx, st, fence, SignSeal, row, signedTx)
		if err != nil {
			log.CtxWarnw(ctx, "failed to check the EVM optimistic transaction on chain", "tx_hash", row.TxHash.Hex(), "error", err)
		}
		if moved {
			client.endGone(ctx, st, flight)
			continue
		}
		if !sent {
			client.rebroadcastPendingEvmTx(ctx, SignSeal, row, signedTx)
		}
	}
}

// receiptTerminal is how a receipt ends a row. A success keeps its hash.
func receiptTerminal(receipt *types.Receipt) pendingTerminal {
	terminal := pendingTerminal{Kind: terminalFailed, ReceiptStatus: uint64Ptr(receipt.Status), Source: evmOutcomeSourceResolve}
	if receipt.BlockNumber != nil {
		terminal.ReceiptBlock = receipt.BlockNumber.Uint64()
	}
	if receipt.Status == types.ReceiptStatusSuccessful {
		terminal.Kind = terminalSuccessKeep
	}
	return terminal
}

// endWithReceipt ends the row of a transaction that is in a block. It reports
// false when the row is still open; the loop tries again.
func (client *MocaChainSignClient) endWithReceipt(ctx context.Context, st *evmState, fence evmFence, flight *evmFlight,
	receipt *types.Receipt,
) bool {
	terminal := receiptTerminal(receipt)
	if terminal.Kind == terminalSuccessKeep && st.flights.isWaiting(flight) {
		terminal.Kind, terminal.Source = terminalSuccessConsume, evmOutcomeSourceSubmit
	}
	wctx, cancel := evmStateCtx(ctx)
	defer cancel()
	err := st.applyTerminal(wctx, fence, flight.row, terminal)
	switch {
	case stderrors.Is(err, errEvmRowGone):
		return client.endGone(ctx, st, flight)
	case err != nil:
		log.CtxErrorw(ctx, "failed to record the EVM transaction's terminal state; it is tried again",
			"scope", flight.row.Scope, "tx_hash", flight.row.TxHash.Hex(), "error", err)
		return false
	case terminal.Kind == terminalFailed:
		st.flights.end(flight, fmt.Errorf("EVM transaction %s failed in block %d", flight.row.TxHash.Hex(), terminal.ReceiptBlock))
	case terminal.Kind == terminalSuccessConsume:
		st.handOver(flight)
	default:
		st.flights.end(flight, nil)
	}
	return true
}

// handOver gives the hash of a success that is no longer in the DB to the
// waiting request, or keeps it for the next one. The lock spans both steps, so
// that a request that takes the free slot finds the hash.
func (st *evmState) handOver(flight *evmFlight) {
	mem := st.memory(flight.row.Scope)
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.flights.end(flight, nil) {
		mem.awaiting[flight.row.Operation] = flight.row.TxHash
	}
}

// endGone closes the flight of a row that is no longer optimistic. The audit
// tells whether its success was recorded; otherwise the row was ended by a
// check or outside this signer, and the account is held. It reports false when
// the audit cannot be read.
func (client *MocaChainSignClient) endGone(ctx context.Context, st *evmState, flight *evmFlight) bool {
	rctx, cancel := evmStateCtx(ctx)
	defer cancel()
	kind, landed, err := st.landedTerminal(rctx, flight.row, terminalSuccessConsume)
	switch {
	case err != nil:
		log.CtxWarnw(ctx, "failed to read back EVM state", "tx_hash", flight.row.TxHash.Hex(), "error", err)
		return false
	case landed && kind == terminalSuccessConsume:
		st.handOver(flight)
		return true
	case !landed:
		st.flights.hold()
	}
	st.flights.end(flight, fmt.Errorf("the state of EVM transaction %s changed while it was in flight; request it again",
		flight.row.TxHash.Hex()))
	return true
}

// failedWith is a copy of predefined with err as its description.
func failedWith(predefined *gfsperrors.GfSpError, err error) error {
	failed := *predefined
	failed.SetError(err)
	return &failed
}
