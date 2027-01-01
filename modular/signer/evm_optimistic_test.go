package signer

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	ethcmn "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	dto "github.com/prometheus/client_model/go"

	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca/v2/sdk/client"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// flightEnv is a signer that sends seals ahead against a node whose accepted
// transactions wait in its mempool until mine puts them into a block.
type flightEnv struct {
	t      *testing.T
	node   *fakeEvmNode
	store  *memEvmStateStore
	client *MocaChainSignClient

	mu         sync.Mutex
	mined      uint64 // the committed account nonce
	height     uint64
	noReceipt  map[ethcmn.Hash]bool // in a block with a failure code only
	nonceReads int
	queried    []ethcmn.Hash // the receipt queries, in order
}

const (
	flightPoll = 2 * time.Millisecond
	// flightCheck is the check interval of the tests that need more than the
	// first check of a held account.
	flightCheck = 40 * time.Millisecond
	// flightQuiet is long enough for many rounds of the loop.
	flightQuiet = 15 * time.Millisecond
)

func newFlightEnv(t *testing.T, limit uint64) *flightEnv {
	t.Helper()
	env := &flightEnv{t: t, node: newFakeEvmNode(t, scenarioNonce), store: newMemEvmStateStore(), mined: scenarioNonce, height: 100}
	installFakeEvmSeams(t, env.node)
	waitForEvmTxFn = waitForEvmReceipt
	transactionReceiptFn = func(ctx context.Context, _ *ethclient.Client, hash ethcmn.Hash) (*ethtypes.Receipt, error) {
		env.mu.Lock()
		env.queried = append(env.queried, hash)
		env.mu.Unlock()
		return env.receipt(ctx, hash)
	}
	getNonceOnChainFn = func(context.Context, *MocaChainSignClient, *client.MocaClient) (uint64, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.nonceReads++
		return env.mined, nil
	}
	getCosmosNonceFn = func(*client.MocaClient, context.Context) (uint64, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.mined, nil
	}
	env.start(limit)
	return env
}

// start starts a signer on the env's store and node.
func (env *flightEnv) start(limit uint64) {
	env.t.Helper()
	c := newFakeEvmSignClientNoLease(env.t, env.node, scenarioNonce, env.store)
	c.sealsInFlight, c.evmReceiptPollInterval, c.evm.flights.checkEvery = limit, flightPoll, time.Hour
	c.autoChain = &evmAutoChain{evm: flightChain{env: env}, cosmos: flightCosmos{env: env}}
	if err := c.checkEvmStateOnStart(context.Background()); err != nil {
		env.t.Fatalf("startup check: %v", err)
	}
	env.client = c
	env.t.Cleanup(func() { env.stopSigner(c) })
	acquireEvmLeaseForTest(env.t, c)
}

// checkEvery sets the check interval. The tests set it after their sends, so
// that a slow machine doesn't hold the account before all of them are out.
func (env *flightEnv) checkEvery(d time.Duration) {
	flights := env.client.evm.flights
	flights.mu.Lock()
	defer flights.mu.Unlock()
	flights.checkEvery = d
}

func (env *flightEnv) stopSigner(c *MocaChainSignClient) {
	c.evm.flights.shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.evm.waitWorkers(ctx); err != nil {
		env.t.Errorf("the loop still runs: %v", err)
	}
}

// restart stops the signer and starts another one on the same store.
func (env *flightEnv) restart(limit uint64) {
	env.t.Helper()
	env.stopSigner(env.client)
	env.store.expireLease(fakeEvmChainID)
	env.start(limit)
}

func (env *flightEnv) receipt(ctx context.Context, hash ethcmn.Hash) (*ethtypes.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env.mu.Lock()
	mined, noReceipt := env.mined, env.noReceipt[hash]
	env.mu.Unlock()
	receipt, ok := env.node.receipt(hash)
	if !ok || noReceipt || env.txOf(hash).Nonce() >= mined {
		return nil, ethereum.NotFound
	}
	return receipt, nil
}

func (env *flightEnv) txOf(hash ethcmn.Hash) *ethtypes.Transaction {
	env.node.mu.Lock()
	defer env.node.mu.Unlock()
	return env.node.committed[hash]
}

// mine puts the next n transactions of the mempool into a block.
func (env *flightEnv) mine(n uint64) {
	_, _, next := env.node.snapshot()
	env.mu.Lock()
	defer env.mu.Unlock()
	env.mined = min(env.mined+n, next)
	env.height++
}

func (env *flightEnv) mineAll() { env.mine(1 << 32) }

// dropMempool makes the node forget every transaction that is not in a block.
func (env *flightEnv) dropMempool() {
	env.mu.Lock()
	defer env.mu.Unlock()
	env.node.mu.Lock()
	defer env.node.mu.Unlock()
	env.node.accountNonce = env.mined
	env.node.accepted = slices.DeleteFunc(env.node.accepted, func(tx *ethtypes.Transaction) bool {
		if tx.Nonce() < env.mined {
			return false
		}
		delete(env.node.cache, tx.Hash())
		delete(env.node.committed, tx.Hash())
		env.node.executions[executionKey(tx)]--
		return true
	})
}

func (env *flightEnv) reads() int {
	env.mu.Lock()
	defer env.mu.Unlock()
	return env.nonceReads
}

// flightChain is the EVM RPC the checks read; each height it reports is new.
type flightChain struct {
	EvmDisposeChain
	env *flightEnv
}

func (c flightChain) ChainID(context.Context) (*big.Int, error) { return big.NewInt(5151), nil }

func (c flightChain) BlockNumber(context.Context) (uint64, error) {
	c.env.mu.Lock()
	defer c.env.mu.Unlock()
	c.env.height++
	return c.env.height, nil
}

func (c flightChain) NonceAt(context.Context, ethcmn.Address, *big.Int) (uint64, error) {
	c.env.mu.Lock()
	defer c.env.mu.Unlock()
	return c.env.mined, nil
}

func (c flightChain) PendingNonceAt(context.Context, ethcmn.Address) (uint64, error) {
	_, _, nonce := c.env.node.snapshot()
	return nonce, nil
}

func (c flightChain) TransactionReceipt(ctx context.Context, hash ethcmn.Hash) (*ethtypes.Receipt, error) {
	return c.env.receipt(ctx, hash)
}

// flightCosmos finds the transactions that failed without a receipt.
type flightCosmos struct {
	CosmosDisposeChain
	env *flightEnv
}

func (c flightCosmos) Network(context.Context) (string, error) { return fakeEvmChainID, nil }

func (c flightCosmos) SearchEthereumTx(_ context.Context, hash ethcmn.Hash, _ uint64) (*CosmosTxView, error) {
	c.env.mu.Lock()
	defer c.env.mu.Unlock()
	if c.env.noReceipt[hash] {
		return &CosmosTxView{Hash: "FAILED", Height: c.env.height, Code: 11}, nil
	}
	return nil, nil
}

// flightCall is a request that runs in the background.
type flightCall struct {
	env  *flightEnv
	name string
	done chan struct{}
	hash string
	err  error
}

func (env *flightEnv) call(name string, fn func() (string, error)) *flightCall {
	call := &flightCall{env: env, name: name, done: make(chan struct{})}
	go func() {
		defer close(call.done)
		call.hash, call.err = fn()
	}()
	return call
}

func (env *flightEnv) sealCtx(ctx context.Context, object string, gvg uint32) *flightCall {
	c := env.client
	return env.call(object, func() (string, error) {
		return c.SealObjectEvm(ctx, SignSeal, &storagetypes.MsgSealObject{BucketName: "bucket", ObjectName: object, GlobalVirtualGroupId: gvg})
	})
}

func (env *flightEnv) seal(object string) *flightCall {
	return env.sealCtx(scenarioCtx(env.t), object, 1)
}

func (env *flightEnv) reject(object string) *flightCall {
	return env.rejectCtx(scenarioCtx(env.t), object)
}

func (env *flightEnv) rejectCtx(ctx context.Context, object string) *flightCall {
	c := env.client
	return env.call("reject "+object, func() (string, error) {
		return c.RejectUnSealObjectEvm(ctx, SignSeal, &storagetypes.MsgRejectSealObject{BucketName: "bucket", ObjectName: object})
	})
}

// rejectSent rejects the object and waits until the transaction is sent.
func (env *flightEnv) rejectSent(object string) *flightCall {
	env.t.Helper()
	before := len(env.sentNonces())
	call := env.reject(object)
	env.eventually(object+" is rejected", func() bool { return len(env.sentNonces()) > before })
	return call
}

// sealSent requests a seal and waits until the node was sent one more
// transaction.
func (env *flightEnv) sealSent(object string) *flightCall {
	env.t.Helper()
	before := len(env.sentNonces())
	call := env.seal(object)
	env.eventually(object+" is sent", func() bool { return len(env.sentNonces()) > before })
	return call
}

func (env *flightEnv) eventually(what string, ok func() bool) {
	env.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			env.t.Fatalf("not reached: %s; mined=%d open=%+v; %s", what, env.mined, env.store.optimisticRows(), env.node.describe())
		}
		time.Sleep(time.Millisecond)
	}
}

func (call *flightCall) wait() {
	call.env.t.Helper()
	call.env.eventually(call.name+" returns", func() bool { return !call.running() })
}

func (call *flightCall) running() bool {
	select {
	case <-call.done:
		return false
	default:
		return true
	}
}

// ok waits for the call and returns the nonce of the transaction it reports,
// which must be in a block.
func (call *flightCall) ok() uint64 {
	call.env.t.Helper()
	call.wait()
	if call.err != nil {
		call.env.t.Fatalf("%s: %v; %s", call.name, call.err, call.env.node.describe())
	}
	if _, err := call.env.receipt(context.Background(), ethcmn.HexToHash(call.hash)); err != nil {
		call.env.t.Fatalf("%s returned %q, which is in no block; %s", call.name, call.hash, call.env.node.describe())
	}
	return call.env.txOf(ethcmn.HexToHash(call.hash)).Nonce()
}

func (call *flightCall) fails(want string) {
	call.env.t.Helper()
	call.wait()
	if call.err == nil || !strings.Contains(call.err.Error(), want) {
		call.env.t.Fatalf("%s: want an error with %q, got hash=%q err=%v", call.name, want, call.hash, call.err)
	}
}

// quiet checks that nothing more is sent while many receipt rounds pass.
func (env *flightEnv) quiet(why string) {
	env.t.Helper()
	_, before, _ := env.node.snapshot()
	time.Sleep(flightQuiet)
	if _, after, _ := env.node.snapshot(); len(after) != len(before) {
		env.t.Fatalf("%s: %d sends became %d; %s", why, len(before), len(after), env.node.describe())
	}
}

// sentNonces are the nonces of the sends the node has handled.
func (env *flightEnv) sentNonces() []uint64 {
	_, sends, _ := env.node.snapshot()
	nonces := make([]uint64, 0, len(sends))
	for _, send := range sends {
		if send.result != "" {
			nonces = append(nonces, send.nonce)
		}
	}
	return nonces
}

// notSent checks that no transaction with nonce is sent while many receipt
// rounds pass.
func (env *flightEnv) notSent(nonce uint64, why string) {
	env.t.Helper()
	time.Sleep(flightQuiet)
	if slices.Contains(env.sentNonces(), nonce) {
		env.t.Fatalf("%s: nonce %d was sent; %s", why, nonce, env.node.describe())
	}
}

func (env *flightEnv) requireSent(nonces ...uint64) {
	env.t.Helper()
	if got := env.sentNonces(); !slices.Equal(got, nonces) {
		env.t.Fatalf("sent nonces %v, want %v; %s", got, nonces, env.node.describe())
	}
}

// requireExecuted checks that every transaction in a block ran a different
// call: no seal ran twice.
func (env *flightEnv) requireExecuted(n int) {
	env.t.Helper()
	env.node.mu.Lock()
	defer env.node.mu.Unlock()
	executed := 0
	for key, count := range env.node.executions {
		if count > 1 {
			env.t.Fatalf("%s ran %d times", key, count)
		}
		executed += count
	}
	if executed != n {
		env.t.Fatalf("%d seals ran, want %d", executed, n)
	}
}

func (env *flightEnv) requireNoRows() {
	env.t.Helper()
	if open, pending, outcomes := env.store.optimisticRows(), env.store.pendingRows(), env.store.outcomeRows(); len(open)+len(pending)+len(outcomes) != 0 {
		env.t.Fatalf("rows left: optimistic=%+v pending=%+v outcomes=%+v", open, pending, outcomes)
	}
}

func TestSealsInFlightAreSentWithoutReceipts(t *testing.T) {
	env := newFlightEnv(t, 3)
	a, b, c := env.sealSent("a"), env.sealSent("b"), env.sealSent("c")
	env.requireSent(7, 8, 9)
	rows := env.store.optimisticRows()
	if len(rows) != 3 || len(env.store.pendingRows()) != 0 {
		t.Fatalf("want 3 optimistic rows and no pending one, got %+v and %+v", rows, env.store.pendingRows())
	}
	for _, event := range env.store.auditEvents(evmAuditRecorded) {
		if event.Detail != "optimistic" {
			t.Fatalf("recorded audit has detail %q", event.Detail)
		}
	}

	d := env.seal("d")
	env.quiet("the limit is reached")
	if !a.running() || !b.running() || !c.running() {
		t.Fatal("a seal returned before its receipt")
	}

	env.mine(1)
	if nonce := a.ok(); nonce != 7 {
		t.Fatalf("a returned the transaction at nonce %d", nonce)
	}
	env.eventually("d is sent", func() bool { return len(env.sentNonces()) == 4 })
	env.mineAll()
	if got := []uint64{b.ok(), c.ok(), d.ok()}; !slices.Equal(got, []uint64{8, 9, 10}) {
		t.Fatalf("b, c and d returned the transactions at %v", got)
	}
	env.requireNoRows()
	env.requireExecuted(4)
	if env.reads() != 0 {
		t.Fatalf("the nonce was read %d times without any trouble", env.reads())
	}
}

func TestSealsInFlightV2(t *testing.T) {
	env := newFlightEnv(t, 2)
	ctx := scenarioCtx(t)
	sealV2 := func(object string) *flightCall {
		return env.call(object, func() (string, error) {
			return env.client.SealObjectV2Evm(ctx, SignSeal, &storagetypes.MsgSealObjectV2{BucketName: "bucket", ObjectName: object})
		})
	}
	a, b := sealV2("a"), sealV2("b")
	env.eventually("both are sent", func() bool { return len(env.store.optimisticRows()) == 2 && len(env.sentNonces()) == 2 })
	env.requireSent(7, 8)
	env.mineAll()
	a.ok()
	b.ok()
	env.requireNoRows()
}

// A limit of one keeps the pending row: a seal is sent after the receipt of
// the one before.
func TestSealsInFlightLimitOne(t *testing.T) {
	env := newFlightEnv(t, 1)
	a := env.sealSent("a")
	if _, ok := env.store.pendingOf(SignSeal); !ok || len(env.store.optimisticRows()) != 0 {
		t.Fatalf("want one pending row, got %+v and optimistic %+v", env.store.pendingRows(), env.store.optimisticRows())
	}
	b := env.seal("b")
	env.quiet("a has no receipt")
	env.mineAll()
	a.ok()
	env.eventually("b is sent", func() bool { return len(env.sentNonces()) == 2 })
	env.mineAll()
	if nonce := b.ok(); nonce != 8 {
		t.Fatalf("b took nonce %d", nonce)
	}
	env.requireNoRows()
}

func TestSealsInFlightOneTransactionPerObject(t *testing.T) {
	env := newFlightEnv(t, 8)
	first := env.sealSent("a")
	other := env.sealCtx(scenarioCtx(t), "a", 2) // the same object in another group
	env.quiet("the object has a transaction in flight")
	b := env.sealSent("b")
	env.mine(1)
	first.ok()
	env.eventually("the second seal of a is sent", func() bool { return len(env.sentNonces()) == 3 })
	env.mineAll()
	b.ok()
	if nonce := other.ok(); nonce != 9 {
		t.Fatalf("the second seal of a took nonce %d", nonce)
	}
}

func TestSealsInFlightRevertedInTheMiddle(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b, c := env.sealSent("a"), env.sealSent("b"), env.sealSent("c")
	env.node.setReceiptStatus(env.node.sentTx(t, 1).Hash(), ethtypes.ReceiptStatusFailed)
	env.mineAll()
	a.ok()
	c.ok()
	b.fails("failed in block")
	env.requireNoRows()

	again := env.sealSent("b")
	env.mineAll()
	if nonce := again.ok(); nonce != 10 {
		t.Fatalf("b was signed again at nonce %d, want 10", nonce)
	}
	env.requireExecuted(3)
	if env.reads() != 0 {
		t.Fatal("a reverted transaction uses its nonce; the chain nonce need not be read")
	}
}

// The first transaction is in a block, failed and has no receipt. The check
// ends it, and the ones behind it by their receipts.
func TestSealsInFlightFailedWithoutReceipt(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b := env.sealSent("a"), env.sealSent("b")
	env.mu.Lock()
	env.noReceipt = map[ethcmn.Hash]bool{env.node.sentTx(t, 0).Hash(): true}
	env.mu.Unlock()
	env.mineAll()
	env.checkEvery(flightCheck)
	b.ok()
	a.fails("request it again")
	if len(env.store.auditEvents(evmAuditAutoResolvedFailed)) != 1 {
		t.Fatal("the failure is not in the audit")
	}
	env.requireNoRows()
	again := env.sealSent("a")
	env.mineAll()
	if nonce := again.ok(); nonce != 9 {
		t.Fatalf("a was signed again at nonce %d", nonce)
	}
}

func TestSealsInFlightDroppedAreSentAgainInOrder(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b, c := env.sealSent("a"), env.sealSent("b"), env.sealSent("c")
	env.dropMempool()
	env.checkEvery(flightCheck)
	env.eventually("the open transactions are sent again", func() bool { return len(env.sentNonces()) >= 6 })
	if got := env.sentNonces()[:6]; !slices.Equal(got, []uint64{7, 8, 9, 7, 8, 9}) {
		t.Fatalf("sent nonces %v; %s", got, env.node.describe())
	}
	if n := env.node.distinctSentHashes(); n != 3 {
		t.Fatalf("%d different transactions were sent, want the same 3", n)
	}
	d := env.seal("d")
	env.notSent(10, "the account is held")
	env.mineAll()
	a.ok()
	b.ok()
	c.ok()
	env.eventually("d is sent", func() bool { return slices.Contains(env.sentNonces(), 10) })
	env.mineAll()
	d.ok()
	env.requireNoRows()
	env.requireExecuted(4)
	if env.reads() != 1 {
		t.Fatalf("the nonce was read %d times, want once", env.reads())
	}
}

// The node dropped the transactions and refuses the first one for good. Its
// operation and the ones behind it are blocked, the account goes on at the
// chain nonce, and a blocked seal is signed again once another transaction
// used its nonce.
func TestSealsInFlightDroppedAndRefused(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b := env.sealSent("a"), env.sealSent("b")
	refused := env.node.sentTx(t, 0).Hash()
	env.node.mu.Lock()
	env.node.script = func(_ int, tx *ethtypes.Transaction) fakeEvmAction {
		if tx.Hash() == refused {
			return fakeEvmAction{kind: fakeEvmRPCError, code: -32000, message: "insufficient funds"}
		}
		return fakeEvmAction{}
	}
	env.node.mu.Unlock()
	env.dropMempool()
	env.checkEvery(flightCheck)
	a.fails("changed while it was in flight")
	b.fails("changed while it was in flight")
	outcomes := env.store.outcomeRows()
	if len(outcomes) != 2 || outcomes[0].Reason != evmReasonDropped || outcomes[1].Reason != evmReasonNonceGap {
		t.Fatalf("want a dropped and b nonce_gap, got %+v", outcomes)
	}
	env.seal("a").fails("is blocked")

	d := env.sealSent("d")
	env.mineAll()
	if nonce := d.ok(); nonce != 7 {
		t.Fatalf("d took nonce %d, want the chain nonce 7", nonce)
	}
	env.client.evm.mu.Lock()
	clear(env.client.evm.outcomeChecked) // the checks of one outcome are 10 s apart
	env.client.evm.mu.Unlock()
	again := env.sealSent("a")
	env.mineAll()
	if nonce := again.ok(); nonce != 8 {
		t.Fatalf("a was signed again at nonce %d", nonce)
	}
	env.requireExecuted(2)
}

// The answers of a node to a fee cap below the base fee and below the minimum gas price.
const (
	baseFeeRefusal  = "max fee per gas less than block base fee (10000000000 < 11000000000): insufficient fee"
	minPriceRefusal = "failed to broadcast transaction: provided fee < minimum global fee (20 < 30). Please increase the priority tip " +
		"(for EIP-1559 txs) or the gas prices (for access list or legacy txs): insufficient fee"
)

func baseFeeRefusals(t *testing.T) float64 {
	t.Helper()
	var counter dto.Metric
	if err := metrics.ReqCounter.WithLabelValues(signerBaseFeeAboveMax).Write(&counter); err != nil {
		t.Fatal(err)
	}
	return counter.GetCounter().GetValue()
}

// The base fee rose above the configured maximum and the node dropped the
// transactions. They stay open, are sent again unchanged, and execute when the
// base fee has fallen.
func TestSealsInFlightWaitForTheBaseFee(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b := env.sealSent("a"), env.sealSent("b")
	setScript := func(script func(int, *ethtypes.Transaction) fakeEvmAction) {
		env.node.mu.Lock()
		defer env.node.mu.Unlock()
		env.node.script = script
	}
	before := baseFeeRefusals(t)
	setScript(scriptAll(fakeEvmAction{kind: fakeEvmRPCError, code: -32000, message: baseFeeRefusal}))
	env.dropMempool()
	env.checkEvery(flightCheck)
	env.eventually("several checks are refused", func() bool { return baseFeeRefusals(t) >= before+6 })
	if outcomes := env.store.outcomeRows(); len(outcomes) != 0 || len(env.store.optimisticRows()) != 2 {
		t.Fatalf("both seals must stay open, got outcomes %+v", outcomes)
	}

	setScript(nil)
	env.eventually("both are accepted", func() bool {
		accepted, _, _ := env.node.snapshot()
		return len(accepted) == 2
	})
	env.mineAll()
	a.ok()
	b.ok()
	env.requireExecuted(2)
	env.requireNoRows()
	if n := env.node.distinctSentHashes(); n != 2 {
		t.Fatalf("only the recorded bytes may be sent, saw %d transactions", n)
	}
}

// Only a transaction that offers the configured maximum waits for the base fee.
func TestWaitsForBaseFee(t *testing.T) {
	c := &MocaChainSignClient{maxEvmGasPrice: big.NewInt(20)}
	capped := func(fee int64) *ethtypes.Transaction {
		return ethtypes.NewTx(&ethtypes.DynamicFeeTx{GasFeeCap: big.NewInt(fee), GasTipCap: new(big.Int)})
	}
	refusal := &fakeRPCError{code: -32000, msg: baseFeeRefusal}
	for name, tc := range map[string]struct {
		tx   *ethtypes.Transaction
		err  error
		want bool
	}{
		"base fee":               {capped(20), refusal, true},
		"minimum gas price":      {capped(20), &fakeRPCError{code: -32000, msg: minPriceRefusal}, true},
		"the maximum was raised": {capped(19), refusal, false},
		"legacy, below maximum":  {ethtypes.NewTx(&ethtypes.LegacyTx{GasPrice: big.NewInt(1)}), refusal, false},
		"no funds":               {capped(20), &fakeRPCError{code: -32000, msg: "insufficient funds"}, false},
		"accepted":               {capped(20), nil, false},
	} {
		if got := c.waitsForBaseFee(tc.tx, tc.err); got != tc.want {
			t.Errorf("%s: got %t, want %t", name, got, tc.want)
		}
	}
}

// A refusal for the price proves that the node did not admit the transaction.
func TestPriceRefusalIsNotAmbiguous(t *testing.T) {
	for _, msg := range []string{baseFeeRefusal, minPriceRefusal} {
		err := &fakeRPCError{code: -32000, msg: msg}
		if !isEvmPriceRefusal(err) || classifyEvmSendError(context.Background(), err) != evmSendRejected {
			t.Errorf("not a refusal for the price: %s", msg)
		}
	}
}

// A nonce gap that an open transaction still closes blocks nothing.
func TestSealsInFlightGapBehindAnOpenTransaction(t *testing.T) {
	for name, hinder := range map[string]func(env *flightEnv, first ethcmn.Hash){
		"the evidence of the first is not read": func(env *flightEnv, _ ethcmn.Hash) {
			// Each check reads the evidence of a, then that of b.
			env.store.inject("get_signed_tx", memFaultFail, memFaultNone, memFaultFail, memFaultNone, memFaultFail, memFaultNone)
		},
		"the re-send of the first has no clear answer": func(env *flightEnv, first ethcmn.Hash) {
			unclear := 3
			env.node.mu.Lock()
			defer env.node.mu.Unlock()
			env.node.script = func(_ int, tx *ethtypes.Transaction) fakeEvmAction {
				if tx.Hash() == first && unclear > 0 {
					unclear--
					return fakeEvmAction{kind: fakeEvmDropOnly}
				}
				return fakeEvmAction{}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := newFlightEnv(t, 8)
			a, b := env.sealSent("a"), env.sealSent("b")
			hinder(env, env.node.sentTx(t, 0).Hash())
			env.dropMempool()
			env.checkEvery(flightCheck)
			env.eventually("both are in the mempool again", func() bool {
				_, _, next := env.node.snapshot()
				return next == 9
			})
			env.mineAll()
			if first, second := a.ok(), b.ok(); first != 7 || second != 8 {
				t.Fatalf("nonces %d and %d, want 7 and 8", first, second)
			}
			env.requireNoRows()
			env.requireExecuted(2)
		})
	}
}

func TestSealsInFlightRefusedNonceHigh(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b := env.sealSent("a"), env.sealSent("b")
	env.dropMempool()
	c := env.seal("c")
	env.eventually("a and b are sent again", func() bool { return len(env.sentNonces()) == 5 })
	env.requireSent(7, 8, 9, 7, 8)
	if len(env.store.auditEvents(evmAuditNotAdmittedNonceHigh)) != 1 {
		t.Fatal("the refusal is not in the audit")
	}
	env.quiet("a and b are open")
	env.mineAll()
	a.ok()
	b.ok()
	env.eventually("c is sent again", func() bool { return len(env.sentNonces()) == 6 })
	env.mineAll()
	if nonce := c.ok(); nonce != 9 {
		t.Fatalf("c took nonce %d", nonce)
	}
	env.requireNoRows()
	env.requireExecuted(3)
}

// Someone else used the account's nonce while seals are in flight.
func TestSealsInFlightRefusedNonceLow(t *testing.T) {
	env := newFlightEnv(t, 8)
	a := env.sealSent("a")
	env.node.commitExternal()
	b := env.sealSent("b")
	env.eventually("the refusal is in the audit", func() bool { return len(env.store.auditEvents(evmAuditNotAdmittedNonceLow)) == 1 })
	env.notSent(9, "a is open")
	env.mineAll()
	a.ok()
	env.eventually("b is signed again", func() bool { return slices.Contains(env.sentNonces(), 9) })
	env.mineAll()
	if nonce := b.ok(); nonce != 9 {
		t.Fatalf("b took nonce %d", nonce)
	}
	env.requireNoRows()
	env.requireExecuted(2)
}

func TestSealsInFlightAmbiguousSend(t *testing.T) {
	script := func(env *flightEnv, kind fakeEvmActionKind) {
		env.node.script = func(send int, _ *ethtypes.Transaction) fakeEvmAction {
			if send == 2 {
				return fakeEvmAction{kind: kind}
			}
			return fakeEvmAction{}
		}
	}
	t.Run("a re-send is accepted", func(t *testing.T) {
		env := newFlightEnv(t, 8)
		script(env, fakeEvmDropOnly)
		a, b := env.sealSent("a"), env.sealSent("b")
		c := env.seal("c")
		env.eventually("c is sent", func() bool { return len(env.sentNonces()) == 4 })
		env.requireSent(7, 8, 8, 9)
		env.mineAll()
		a.ok()
		b.ok()
		c.ok()
		if env.reads() != 0 {
			t.Fatal("the account was held")
		}
	})
	t.Run("the answer stays unknown", func(t *testing.T) {
		env := newFlightEnv(t, 8)
		script(env, fakeEvmAdmitThenDrop)
		a, b := env.sealSent("a"), env.sealSent("b")
		env.eventually("b is marked", func() bool { return len(env.store.auditEvents(evmAuditMarkedAmbiguous)) == 1 })
		env.eventually("the account is held", env.client.evm.flights.isHeld)
		c := env.seal("c")
		env.notSent(9, "the account is held")
		env.mineAll()
		a.ok()
		b.ok()
		env.eventually("c is sent", func() bool { return slices.Contains(env.sentNonces(), 9) })
		env.mineAll()
		c.ok()
		env.requireNoRows()
		env.requireExecuted(3)
		if env.reads() != 1 {
			t.Fatalf("the nonce was read %d times, want once", env.reads())
		}
	})
}

func TestSealsInFlightRestart(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("mempool lost=%t", lost), func(t *testing.T) {
			env := newFlightEnv(t, 8)
			a, b := env.sealSent("a"), env.sealSent("b")
			first, second := env.node.sentTx(t, 0), env.node.sentTx(t, 1)
			if lost {
				env.dropMempool()
			}
			env.restart(8)
			a.fails(errEvmSignerStopping.Error())
			b.fails(errEvmSignerStopping.Error())
			if len(env.store.auditEvents(evmAuditLoadedOnStart)) != 2 {
				t.Fatal("the loaded rows are not in the audit")
			}

			c := env.seal("c")
			env.eventually("the open transactions are sent again", func() bool { return len(env.sentNonces()) >= 4 })
			if slices.Contains(env.sentNonces(), 9) {
				t.Fatalf("c was sent while loaded rows are open; %s", env.node.describe())
			}
			env.eventually("both are in the mempool", func() bool { _, _, next := env.node.snapshot(); return next == 9 })
			env.mineAll()
			env.eventually("c is sent", func() bool { return slices.Contains(env.sentNonces(), 9) })
			env.mineAll()
			c.ok()

			// The results are kept for the seals whose callers are gone.
			for object, tx := range map[string]*ethtypes.Transaction{"a": first, "b": second} {
				again := env.seal(object)
				again.ok()
				if again.hash != tx.Hash().String() {
					t.Fatalf("%s returned %s, want the original %s", object, again.hash, tx.Hash())
				}
			}
			if n := env.node.distinctSentHashes(); n != 3 {
				t.Fatalf("%d transactions were signed, want 3", n)
			}
			env.requireNoRows()
			env.requireExecuted(3)
		})
	}
}

// Rows sent with a higher limit are settled first after a restart with one.
func TestSealsInFlightRestartWithLimitOne(t *testing.T) {
	env := newFlightEnv(t, 8)
	env.sealSent("a")
	env.sealSent("b")
	env.restart(1)
	c := env.seal("c")
	env.notSent(9, "optimistic rows are open")
	env.mineAll()
	env.eventually("c is sent", func() bool { return slices.Contains(env.sentNonces(), 9) })
	if len(env.store.pendingRows()) != 1 || len(env.store.optimisticRows()) != 0 {
		t.Fatalf("want c pending, got %+v and optimistic %+v", env.store.pendingRows(), env.store.optimisticRows())
	}
	env.mineAll()
	c.ok()
}

func TestSealsInFlightStartChecksEvidence(t *testing.T) {
	env := newFlightEnv(t, 8)
	env.sealSent("a")
	env.stopSigner(env.client)
	env.store.tamper(env.store.optimisticRows()[0].SignedTxID, func(e *signedTxEvidence) { e.Raw = append(e.Raw, 0) })
	c := newFakeEvmSignClientNoLease(t, env.node, scenarioNonce, env.store)
	if err := c.checkEvmStateOnStart(context.Background()); err == nil || !strings.Contains(err.Error(), "optimistic") {
		t.Fatalf("the signer starts on a row with invalid evidence: %v", err)
	}
}

func TestSealsInFlightNewLease(t *testing.T) {
	env := newFlightEnv(t, 2)
	a, b := env.sealSent("a"), env.sealSent("b")
	c := env.seal("c")
	env.quiet("the limit is reached")

	lease := env.client.evm.lease
	fence, _ := lease.fence()
	lease.lose(context.Background(), fence, "test")
	c.fails(errEvmLeaseNotHeld.Error())
	env.seal("d").fails(errEvmLeaseNotHeld.Error())
	env.mine(1)
	time.Sleep(flightQuiet)
	if !a.running() || len(env.store.optimisticRows()) != 2 {
		t.Fatal("a row was ended without a lease")
	}

	acquireEvmLeaseForTest(t, env.client)
	a.ok()
	d := env.seal("d")
	env.notSent(9, "a transaction of the earlier lease is open")
	env.mineAll()
	b.ok()
	env.eventually("d is sent", func() bool { return slices.Contains(env.sentNonces(), 9) })
	env.mineAll()
	d.ok()
	env.requireNoRows()
}

// Another signer took the lease and ended the rows. The requests of this one
// ask again; the kept result answers them.
func TestSealsInFlightSettledByAnotherSigner(t *testing.T) {
	env := newFlightEnv(t, 8)
	a := env.sealSent("a")
	original := env.node.sentTx(t, 0).Hash().String()
	first := env.client
	fence, _ := first.evm.lease.fence()
	first.evm.lease.lose(context.Background(), fence, "test")
	env.store.expireLease(fakeEvmChainID)
	env.start(8)
	env.mineAll()
	env.eventually("the other signer keeps the result", func() bool { return len(env.store.outcomeRows()) == 1 })
	env.stopSigner(env.client)

	env.store.expireLease(fakeEvmChainID)
	env.client = first
	acquireEvmLeaseForTest(t, first)
	a.fails("request it again")
	again := env.seal("a")
	again.ok()
	if again.hash != original {
		t.Fatalf("got %s, want %s", again.hash, original)
	}
	// the other signer might have sent the same transaction again
	env.requireExecuted(1)
}

func TestSealsInFlightRequestLeaves(t *testing.T) {
	env := newFlightEnv(t, 8)
	ctx, cancel := context.WithCancel(scenarioCtx(t))
	a := env.sealCtx(ctx, "a", 1)
	env.eventually("a is sent", func() bool { return len(env.sentNonces()) == 1 })
	b := env.sealSent("b")
	cancel()
	a.fails("unconfirmed")
	if a.hash == "" {
		t.Fatal("the hash of the sent transaction is not returned")
	}
	again := env.seal("a")
	env.quiet("a is still in flight")
	env.mineAll()
	b.ok()
	again.ok()
	if again.hash != a.hash {
		t.Fatalf("got %s, want the original %s", again.hash, a.hash)
	}
	env.requireSent(7, 8)
	env.requireNoRows()
}

// The request leaves while its success is being recorded: the request that
// waits for the object gets the original hash.
func TestSealsInFlightRequestLeavesAtTheEnd(t *testing.T) {
	env := newFlightEnv(t, 8)
	flights := env.client.evm.flights
	ctx, cancel := context.WithCancel(scenarioCtx(t))
	defer cancel()
	a := env.sealCtx(ctx, "a", 1)
	env.eventually("a is in flight", func() bool { return len(flights.list()) == 1 })
	flight := flights.list()[0]
	again := env.seal("a")
	env.store.hookOnce("resolve", func(*memEvmStateStore) {
		cancel()
		for flights.isWaiting(flight) {
			time.Sleep(time.Millisecond)
		}
	})
	env.mineAll()
	a.fails("unconfirmed")
	again.ok()
	if again.hash != a.hash {
		t.Fatalf("got %s, want the original %s", again.hash, a.hash)
	}
	env.requireSent(7)
	env.requireNoRows()
}

// The object's slot is not free before the hash can be found.
func TestSealsInFlightHandOverIsOneStep(t *testing.T) {
	env := newFlightEnv(t, 8)
	st := env.client.evm
	row := pendingRecord{ID: 1, Scope: SignSeal, Operation: ethcmn.Hash{1}, TxHash: ethcmn.Hash{2}}
	flight := st.flights.add(row, "bucket/a", false, false)
	st.flights.mu.Lock()
	unlock := sync.OnceFunc(st.flights.mu.Unlock)
	defer unlock()
	handed := make(chan struct{})
	go func() {
		defer close(handed)
		st.handOver(flight)
	}()
	locked := 0
	env.eventually("the hand-over holds the state while it waits for the flights", func() bool {
		locked++
		if st.mu.TryLock() {
			st.mu.Unlock()
			locked = 0
		}
		return locked == 10
	})
	unlock()
	<-handed
	if hash := st.memory(SignSeal).awaiting[row.Operation]; hash != row.TxHash {
		t.Fatalf("the hash kept for the next request is %s", hash)
	}
}

func TestSealsInFlightRejects(t *testing.T) {
	env := newFlightEnv(t, 4)
	a := env.sealSent("a")
	x, y := env.rejectSent("x"), env.rejectSent("y")
	z := env.reject("z")
	env.quiet("half of the transactions in flight are rejects")
	b := env.sealSent("b")
	env.requireSent(7, 8, 9, 10)
	if len(env.store.optimisticRows()) != 4 || len(env.store.pendingRows()) != 0 {
		t.Fatal("the rejects are not in flight")
	}
	env.mine(2)
	a.ok()
	if nonce := x.ok(); nonce != 8 {
		t.Fatalf("the reject of x took nonce %d", nonce)
	}
	env.eventually("z is rejected", func() bool { return len(env.sentNonces()) == 5 })
	env.mineAll()
	for _, call := range []*flightCall{y, b, z} {
		call.ok()
	}
	env.requireNoRows()
}

func TestSealsInFlightOneRejectWithASmallLimit(t *testing.T) {
	for _, limit := range []uint64{2, 3} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			env := newFlightEnv(t, limit)
			x := env.rejectSent("x")
			y := env.reject("y")
			env.quiet("one reject is in flight")
			a := env.sealSent("a")
			env.mineAll()
			x.ok()
			a.ok()
			env.eventually("y is rejected", func() bool { return len(env.sentNonces()) == 3 })
			env.mineAll()
			y.ok()
			env.requireNoRows()
		})
	}
}

func TestSealsInFlightRevertedReject(t *testing.T) {
	env := newFlightEnv(t, 4)
	a, x, b := env.sealSent("a"), env.rejectSent("x"), env.sealSent("b")
	env.node.setReceiptStatus(env.node.sentTx(t, 1).Hash(), ethtypes.ReceiptStatusFailed)
	env.mineAll()
	a.ok()
	b.ok()
	x.fails("failed in block")
	env.requireNoRows()
}

// A reject whose request leaves before its turn is not sent.
func TestSealsInFlightRejectLeavesBeforeItsTurn(t *testing.T) {
	for _, limit := range []uint64{1, 2} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			env := newFlightEnv(t, limit)
			x := env.rejectSent("x")
			ctx, cancel := context.WithCancel(scenarioCtx(t))
			y := env.rejectCtx(ctx, "y")
			env.quiet("x has no receipt")
			cancel()
			env.mineAll()
			x.ok()
			y.fails("context canceled")
			env.quiet("y has left")
			env.requireSent(7)
			env.requireNoRows()
		})
	}
}

func TestSealsInFlightRejectOfAnObjectWithASeal(t *testing.T) {
	env := newFlightEnv(t, 4)
	seal := env.sealSent("a")
	reject := env.reject("a")
	env.quiet("the object has a transaction in flight")
	env.mineAll()
	seal.ok()
	env.eventually("a is rejected", func() bool { return len(env.sentNonces()) == 2 })
	env.mineAll()
	reject.ok()
	env.requireNoRows()
}

func TestSealsInFlightRejectsWithLimitOne(t *testing.T) {
	env := newFlightEnv(t, 1)
	reject := env.reject("x")
	env.eventually("x is rejected", func() bool { return len(env.sentNonces()) == 1 })
	a := env.seal("a")
	env.quiet("the reject has no receipt")
	env.mineAll()
	reject.ok()
	env.eventually("a is sent", func() bool { return len(env.sentNonces()) == 2 })
	env.mineAll()
	a.ok()
	env.requireNoRows()
}

func TestSealsInFlightResultWriteFailures(t *testing.T) {
	for name, faults := range map[string][]memFault{
		"write fails":             {memFaultFail, memFaultFail},
		"commit unknown, lost":    {memFaultCommitUnknownLost},
		"commit unknown, applied": {memFaultCommitUnknownApplied},
	} {
		t.Run(name, func(t *testing.T) {
			env := newFlightEnv(t, 8)
			a, b := env.sealSent("a"), env.sealSent("b")
			env.store.inject("resolve", faults...)
			env.mineAll()
			a.ok()
			b.ok()
			env.requireNoRows()
			env.requireExecuted(2)
		})
	}
	t.Run("commit unknown, applied, read back fails", func(t *testing.T) {
		env := newFlightEnv(t, 8)
		a := env.sealSent("a")
		env.store.inject("has_audit", memFaultFail)
		env.store.inject("resolve", memFaultCommitUnknownApplied)
		env.mineAll()
		a.ok()
		env.requireNoRows()
	})
}

// The row's commit result is unknown: nothing is sent for it now, and it is
// settled before the account sends again.
func TestSealsInFlightRecordCommitUnknown(t *testing.T) {
	env := newFlightEnv(t, 8)
	env.store.inject("get_outcome", memFaultNone, memFaultFail)
	env.store.inject("record", memFaultCommitUnknownApplied)
	env.seal("a").fails("failed to record")
	env.requireSent()
	if len(env.store.optimisticRows()) != 1 {
		t.Fatal("the row is gone")
	}
	b := env.seal("b")
	env.eventually("a is sent", func() bool { return len(env.sentNonces()) == 1 })
	env.mineAll()
	env.eventually("b is sent", func() bool { return slices.Contains(env.sentNonces(), 8) })
	env.mineAll()
	b.ok()
	env.seal("a").ok()
	env.requireNoRows()
	env.requireExecuted(2)
}

// A refusal that cannot be recorded holds the account until it is.
func TestSealsInFlightRefusalWriteFails(t *testing.T) {
	env := newFlightEnv(t, 8)
	a := env.sealSent("a")
	env.node.commitExternal()
	env.store.inject("resolve", memFaultFail)
	env.seal("b").fails("could not be recorded")
	if !env.client.evm.flights.isHeld() {
		t.Fatal("the account is not held")
	}
	env.mineAll()
	a.ok()
	b := env.seal("b")
	env.eventually("b is signed again", func() bool { return slices.Contains(env.sentNonces(), 9) })
	env.mineAll()
	b.ok()
	env.requireNoRows()
	env.requireExecuted(2)
}

// While no block comes, each round asks for the receipt of the oldest
// transaction only.
func TestSealsInFlightReceiptQueries(t *testing.T) {
	env := newFlightEnv(t, 8)
	calls := []*flightCall{env.sealSent("a"), env.sealSent("b"), env.sealSent("c"), env.sealSent("d")}
	time.Sleep(10 * flightPoll)
	oldest := env.node.sentTx(t, 0).Hash()
	env.mu.Lock()
	queried := slices.Clone(env.queried)
	env.mu.Unlock()
	if len(queried) == 0 || slices.ContainsFunc(queried, func(hash ethcmn.Hash) bool { return hash != oldest }) {
		t.Fatalf("receipts were asked for %v, want only the oldest %s", queried, oldest)
	}
	env.mineAll()
	for _, call := range calls {
		call.ok()
	}
}

// An operator resolves a row while its request waits.
func TestSealsInFlightResolvedByHand(t *testing.T) {
	env := newFlightEnv(t, 8)
	a, b := env.sealSent("a"), env.sealSent("b")
	row := env.store.optimisticRows()[1]
	resolve := func(hash ethcmn.Hash, dryRun bool) *EvmDisposeReport {
		return disposeEvmState(context.Background(), env.store, EvmDisposeRequest{
			Command: EvmDisposeResolve, ChainID: fakeEvmChainID, Scope: string(SignSeal), TxHash: hash, Operator: "op", Reason: "test",
			DryRun: dryRun, BlockWait: time.Second, Poll: time.Millisecond,
		}, flightChain{env: env}, flightCosmos{env: env})
	}
	if report := resolve(row.TxHash, false); report.ExitCode != EvmDisposeExitNotProven || !strings.Contains(report.Error, "stays optimistic") {
		t.Fatalf("resolved without evidence: %+v", report)
	}
	if report := disposeEvmState(context.Background(), env.store, EvmDisposeRequest{
		Command: EvmDisposeDisposeOutcome, ChainID: fakeEvmChainID, OutcomeID: row.ID, Operator: "op", Reason: "test",
	}, nil, nil); report.ExitCode != EvmDisposeExitPrecondition || !strings.Contains(report.Error, "is optimistic") {
		t.Fatalf("an outcome command took an optimistic row: %+v", report)
	}

	// The signer cannot write; the operator records the results.
	env.store.inject("resolve", slices.Repeat([]memFault{memFaultFail}, 10_000)...)
	env.mineAll()
	for _, open := range env.store.optimisticRows() {
		report := resolve(open.TxHash, false)
		if report.ExitCode != EvmDisposeExitOK || !strings.Contains(report.Action, "turn optimistic") {
			t.Fatalf("resolve %s: %+v", open.TxHash.Hex(), report)
		}
	}
	env.store.mu.Lock()
	delete(env.store.faults, "resolve")
	env.store.mu.Unlock()
	a.fails("request it again")
	b.fails("request it again")
	env.seal("a").ok()
	env.seal("b").ok()
	env.requireNoRows()
	env.requireExecuted(2)
}

// Many requests at once: the nonces have no gap, no seal runs twice and the
// limit holds.
func TestSealsInFlightConcurrentRequests(t *testing.T) {
	const limit, seals = 4, 40
	env := newFlightEnv(t, limit)
	stop := make(chan struct{})
	var miner sync.WaitGroup
	miner.Add(1)
	most := 0
	go func() {
		defer miner.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Millisecond):
				most = max(most, len(env.store.optimisticRows()))
				env.mineAll()
			}
		}
	}()
	var calls []*flightCall
	for i := range seals {
		calls = append(calls, env.seal(fmt.Sprintf("object-%d", i)))
	}
	calls = append(calls, env.reject("rejected"))
	hashes := map[string]bool{}
	for _, call := range calls {
		call.ok()
		hashes[call.hash] = true
	}
	close(stop)
	miner.Wait()
	if len(hashes) != seals+1 {
		t.Fatalf("%d different hashes for %d requests", len(hashes), seals+1)
	}
	for i, nonce := range env.sentNonces() {
		if nonce != scenarioNonce+uint64(i) {
			t.Fatalf("send %d has nonce %d; %s", i, nonce, env.node.describe())
		}
	}
	if most > limit {
		t.Fatalf("%d seals were in flight, the limit is %d", most, limit)
	}
	env.requireNoRows()
	env.requireExecuted(seals + 1)
}

// The seal errors of parallel requests are separate values.
func TestSealErrorsAreCopies(t *testing.T) {
	before := ErrSealObjectOnChain.Description
	first, second := failedWith(ErrSealObjectOnChain, fmt.Errorf("one")), failedWith(ErrSealObjectOnChain, fmt.Errorf("two"))
	if !strings.Contains(first.Error(), "one") || !strings.Contains(second.Error(), "two") || ErrSealObjectOnChain.Description != before {
		t.Fatalf("errors share their description: %v, %v, %q", first, second, ErrSealObjectOnChain.Description)
	}
	if !bytes.Contains([]byte(first.Error()), []byte("120002")) {
		t.Fatalf("the error code is lost: %v", first)
	}
}
