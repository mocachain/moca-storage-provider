package signer

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	ethcmn "github.com/ethereum/go-ethereum/common"
)

// memFault is an injected failure for one store call.
type memFault int

const (
	memFaultNone memFault = iota
	// memFaultFail rolls the transaction back (or fails the read).
	memFaultFail
	// memFaultCommitUnknownApplied commits, then reports the commit as unknown.
	memFaultCommitUnknownApplied
	// memFaultCommitUnknownLost does not commit and reports it as unknown.
	memFaultCommitUnknownLost
)

var errMemInjected = errors.New("injected store failure")

type memLease struct {
	owner   string
	epoch   uint64
	expires time.Time
}

type memAudit struct {
	chainID string
	epoch   uint64
	event   evmAuditEvent
}

// memEvmStateStore is the in-memory evmStateStore for tests. It keeps the
// semantics the SQL store has: fencing, 0-row and conflict errors, unique
// keys, the append-only evidence table with RESTRICT references, and
// injectable failures per call ("record", "mark", "resolve", "consume",
// "manual_resolve", "manual_settle", "auto_resolve", "auto_settle",
// "audit" for any audit insert inside a transition, "append_audit",
// "acquire", "renew", and reads "get_pending", "get_outcome",
// "get_signed_tx", "list_pending", "list_optimistic", "list_outcomes",
// "has_audit", "list_signed_at_nonce"). pending holds the pending and the
// optimistic rows.
type memEvmStateStore struct {
	mu       sync.Mutex
	now      func() time.Time
	nextID   uint64
	signed   map[uint64]signedTxEvidence
	pending  map[uint64]pendingRecord
	outcomes map[uint64]outcomeRecord
	leases   map[string]*memLease
	audits   []memAudit
	faults   map[string][]memFault
	calls    map[string]int
	// hooks run once, under the store lock, when op is next called; they
	// change the maps directly, as a concurrent writer would.
	hooks map[string]func(m *memEvmStateStore)
}

var _ evmStateStore = (*memEvmStateStore)(nil)

func newMemEvmStateStore() *memEvmStateStore {
	return &memEvmStateStore{
		now:      time.Now,
		signed:   map[uint64]signedTxEvidence{},
		pending:  map[uint64]pendingRecord{},
		outcomes: map[uint64]outcomeRecord{},
		leases:   map[string]*memLease{},
		faults:   map[string][]memFault{},
		calls:    map[string]int{},
		hooks:    map[string]func(m *memEvmStateStore){},
	}
}

// hookOnce runs fn the next time op is called.
func (m *memEvmStateStore) hookOnce(op string, fn func(m *memEvmStateStore)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hooks[op] = fn
}

// inject queues faults for the next calls of op.
func (m *memEvmStateStore) inject(op string, faults ...memFault) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.faults[op] = append(m.faults[op], faults...)
}

func (m *memEvmStateStore) pop(op string) memFault {
	m.calls[op]++
	if hook, ok := m.hooks[op]; ok {
		delete(m.hooks, op)
		hook(m)
	}
	queue := m.faults[op]
	if len(queue) == 0 {
		return memFaultNone
	}
	m.faults[op] = queue[1:]
	return queue[0]
}

func (m *memEvmStateStore) id() uint64 {
	m.nextID++
	return m.nextID
}

func (m *memEvmStateStore) read(op string) error {
	if m.pop(op) != memFaultNone {
		return fmt.Errorf("%s: %w", op, errMemInjected)
	}
	return nil
}

func (m *memEvmStateStore) fence(f evmFence) error {
	lease, ok := m.leases[f.ChainID]
	if !ok || lease.owner != f.Owner || lease.epoch != f.Epoch || !lease.expires.After(m.now()) {
		return errEvmLeaseNotHeld
	}
	return nil
}

// commit applies a transaction body according to the fault injected for op.
// body must check everything first and only mutate through apply.
func (m *memEvmStateStore) commit(op string, check func() error, apply func()) error {
	fault := m.pop(op)
	if err := check(); err != nil {
		return err
	}
	switch fault {
	case memFaultFail:
		return fmt.Errorf("%s: %w", op, errMemInjected)
	case memFaultCommitUnknownLost:
		return &evmCommitUnknownError{err: fmt.Errorf("%s: %w", op, errMemInjected)}
	}
	apply()
	if fault == memFaultCommitUnknownApplied {
		return &evmCommitUnknownError{err: fmt.Errorf("%s: %w", op, errMemInjected)}
	}
	return nil
}

func (m *memEvmStateStore) auditCheck(n int) error {
	for i := 0; i < n; i++ {
		if m.pop("audit") != memFaultNone {
			return fmt.Errorf("audit insert: %w", errMemInjected)
		}
	}
	return nil
}

func (m *memEvmStateStore) addAudit(chainID string, epoch uint64, event evmAuditEvent) {
	m.audits = append(m.audits, memAudit{chainID: chainID, epoch: epoch, event: event})
}

func (m *memEvmStateStore) AcquireLease(_ context.Context, chainID, owner string, ttl time.Duration) (uint64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var epoch uint64
	acquired := false
	err := m.commit("acquire", func() error { return nil }, func() {
		lease, ok := m.leases[chainID]
		if !ok {
			lease = &memLease{}
			m.leases[chainID] = lease
		}
		if lease.expires.After(m.now()) && lease.owner != owner {
			return
		}
		previous := lease.owner
		lease.owner, lease.epoch, lease.expires = owner, lease.epoch+1, m.now().Add(ttl)
		epoch, acquired = lease.epoch, true
		m.addAudit(chainID, epoch, evmAuditEvent{Event: evmAuditLeaseAcquired, Detail: "owner=" + owner + " previous_owner=" + previous})
	})
	if err != nil {
		return 0, false, err
	}
	return epoch, acquired, nil
}

func (m *memEvmStateStore) RenewLease(_ context.Context, fence evmFence, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pop("renew") != memFaultNone {
		return false, errMemInjected
	}
	if m.fence(fence) != nil {
		return false, nil
	}
	m.leases[fence.ChainID].expires = m.now().Add(ttl)
	return true, nil
}

func (m *memEvmStateStore) ReleaseLease(_ context.Context, fence evmFence) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lease, ok := m.leases[fence.ChainID]; ok && lease.owner == fence.Owner && lease.epoch == fence.Epoch {
		lease.expires = time.Unix(1, 0)
	}
	return nil
}

func (m *memEvmStateStore) GetPending(_ context.Context, chainID string, scope SignType) (*pendingRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("get_pending"); err != nil {
		return nil, err
	}
	for _, p := range m.pending {
		if !p.Optimistic && p.ChainID == chainID && p.Scope == scope {
			copied := p
			return &copied, nil
		}
	}
	return nil, nil
}

func (m *memEvmStateStore) ListPending(_ context.Context, chainID string) ([]pendingRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("list_pending"); err != nil {
		return nil, err
	}
	var out []pendingRecord
	for _, p := range m.pending {
		if !p.Optimistic && p.ChainID == chainID {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *memEvmStateStore) ListOptimistic(_ context.Context, chainID string) ([]pendingRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("list_optimistic"); err != nil {
		return nil, err
	}
	var out []pendingRecord
	for _, p := range m.pending {
		if p.Optimistic && p.ChainID == chainID {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Nonce < out[j].Nonce || (out[i].Nonce == out[j].Nonce && out[i].ID < out[j].ID)
	})
	return out, nil
}

// optimisticOutcome is an optimistic row as a query for outcome rows reads it.
func optimisticOutcome(p pendingRecord) *outcomeRecord {
	return &outcomeRecord{
		ID: p.ID, SignedTxID: p.SignedTxID, ChainID: p.ChainID, Scope: p.Scope, Operation: p.Operation,
		From: p.From, Nonce: p.Nonce, TxHash: p.TxHash, State: evmOutcomeOptimistic,
	}
}

func (m *memEvmStateStore) GetOutcome(_ context.Context, chainID string, scope SignType, operation ethcmn.Hash) (*outcomeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("get_outcome"); err != nil {
		return nil, err
	}
	for _, o := range m.outcomes {
		if o.ChainID == chainID && o.Scope == scope && o.Operation == operation {
			copied := o
			return &copied, nil
		}
	}
	for _, p := range m.pending {
		if p.Optimistic && p.ChainID == chainID && p.Scope == scope && p.Operation == operation {
			return optimisticOutcome(p), nil
		}
	}
	return nil, nil
}

func (m *memEvmStateStore) ListOutcomes(_ context.Context, chainID string) ([]outcomeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("list_outcomes"); err != nil {
		return nil, err
	}
	var out []outcomeRecord
	for _, o := range m.outcomes {
		if o.ChainID == chainID {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *memEvmStateStore) GetSignedTx(_ context.Context, id uint64) (*signedTxEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("get_signed_tx"); err != nil {
		return nil, err
	}
	evidence, ok := m.signed[id]
	if !ok {
		return nil, nil
	}
	evidence.Raw = append([]byte(nil), evidence.Raw...)
	return &evidence, nil
}

func (m *memEvmStateStore) HasAudit(_ context.Context, chainID, event string, txHash ethcmn.Hash, outcomeID uint64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("has_audit"); err != nil {
		return false, err
	}
	for _, a := range m.audits {
		if a.chainID != chainID || a.event.Event != event {
			continue
		}
		if txHash != (ethcmn.Hash{}) && a.event.TxHash != txHash {
			continue
		}
		if outcomeID != 0 && (a.event.OutcomeID == nil || *a.event.OutcomeID != outcomeID) {
			continue
		}
		return true, nil
	}
	return false, nil
}

func (m *memEvmStateStore) ForeignChainIDs(_ context.Context, chainID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, p := range m.pending {
		if p.ChainID != chainID {
			seen[p.ChainID] = true
		}
	}
	for _, o := range m.outcomes {
		if o.ChainID != chainID {
			seen[o.ChainID] = true
		}
	}
	for id := range m.leases {
		if id != chainID {
			seen[id] = true
		}
	}
	for _, e := range m.signed {
		if e.ChainID != chainID {
			seen[e.ChainID] = true
		}
	}
	for _, a := range m.audits {
		if a.chainID != chainID {
			seen[a.chainID] = true
		}
	}
	var out []string
	for id := range seen {
		out = append(out, id)
	}
	return out, nil
}

func (m *memEvmStateStore) Record(_ context.Context, fence evmFence, evidence signedTxEvidence, pending pendingRecord) (pendingRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	reuse := uint64(0)
	err := m.commit("record", func() error {
		if err := m.fence(fence); err != nil {
			return err
		}
		for _, o := range m.outcomes {
			if o.ChainID == pending.ChainID && o.Scope == pending.Scope && o.Operation == pending.Operation {
				return fmt.Errorf("%w: operation has active outcome %d", errEvmStateConflict, o.ID)
			}
		}
		for _, e := range m.signed {
			if e.ChainID == evidence.ChainID && e.TxHash == evidence.TxHash {
				if !sameEvidence(e, evidence) {
					return fmt.Errorf("%w: evidence differs", errEvmStateConflict)
				}
				reuse = e.ID
			}
		}
		for _, p := range m.pending {
			if p.ChainID != pending.ChainID || p.Scope != pending.Scope {
				continue
			}
			if p.Optimistic && p.Operation == pending.Operation {
				return fmt.Errorf("%w: operation has optimistic row %d", errEvmStateConflict, p.ID)
			}
			if !p.Optimistic && !pending.Optimistic {
				return fmt.Errorf("%w: scope already has a pending transaction", errEvmStateConflict)
			}
		}
		return m.auditCheck(1)
	}, func() {
		if reuse == 0 {
			evidence.ID = m.id()
			evidence.LeaseEpoch = fence.Epoch
			evidence.Raw = append([]byte(nil), evidence.Raw...)
			m.signed[evidence.ID] = evidence
			reuse = evidence.ID
		}
		pending.SignedTxID = reuse
		pending.ID = m.id()
		pending.LeaseEpoch = fence.Epoch
		m.pending[pending.ID] = pending
		m.addAudit(pending.ChainID, fence.Epoch, pending.recordedAudit())
	})
	if err != nil {
		return pendingRecord{}, err
	}
	return pending, nil
}

func (m *memEvmStateStore) lockPending(pending pendingRecord) error {
	if pending.Optimistic {
		p, ok := m.pending[pending.ID]
		if !ok || !p.Optimistic {
			return errEvmRowGone
		}
		if p.TxHash != pending.TxHash {
			return fmt.Errorf("%w: optimistic row is %s", errEvmStateConflict, p.TxHash.Hex())
		}
		return nil
	}
	for _, p := range m.pending {
		if !p.Optimistic && p.ChainID == pending.ChainID && p.Scope == pending.Scope {
			if p.ID != pending.ID || p.TxHash != pending.TxHash {
				return fmt.Errorf("%w: scope pending is %s", errEvmStateConflict, p.TxHash.Hex())
			}
			return nil
		}
	}
	return errEvmRowGone
}

func (m *memEvmStateStore) MarkAmbiguous(_ context.Context, fence evmFence, pending pendingRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commit("mark", func() error {
		if err := m.fence(fence); err != nil {
			return err
		}
		if err := m.lockPending(pending); err != nil {
			return err
		}
		return m.auditCheck(1)
	}, func() {
		p := m.pending[pending.ID]
		p.Ambiguous = true
		m.pending[pending.ID] = p
		m.addAudit(pending.ChainID, fence.Epoch, pending.audit(evmAuditMarkedAmbiguous))
	})
}

func (m *memEvmStateStore) ResolvePending(_ context.Context, fence evmFence, pending pendingRecord, terminal pendingTerminal) (*outcomeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var outcome *outcomeRecord
	err := m.commit("resolve", func() error {
		if err := m.fence(fence); err != nil {
			return err
		}
		if err := m.lockPending(pending); err != nil {
			return err
		}
		if terminal.Kind == terminalSuccessKeep {
			if _, ok := m.signed[pending.SignedTxID]; !ok {
				return fmt.Errorf("%w: evidence row missing", errEvmStateConflict)
			}
			for _, o := range m.outcomes {
				if o.ChainID == pending.ChainID && o.Scope == pending.Scope && o.Operation == pending.Operation {
					return fmt.Errorf("%w: operation already has an active outcome", errEvmStateConflict)
				}
			}
		}
		return m.auditCheck(len(terminal.Kind.auditEvents()))
	}, func() {
		delete(m.pending, pending.ID)
		if terminal.Kind == terminalSuccessKeep {
			o := outcomeRecord{
				ID: pending.ID, SignedTxID: pending.SignedTxID, ChainID: pending.ChainID, Scope: pending.Scope,
				Operation: pending.Operation, From: pending.From, Nonce: pending.Nonce, TxHash: pending.TxHash,
				ResultTxHash: pending.TxHash, State: evmOutcomeSucceeded, ReceiptBlock: terminal.ReceiptBlock, Source: terminal.Source,
			}
			m.outcomes[o.ID] = o
			outcome = &o
		}
		for _, name := range terminal.Kind.auditEvents() {
			event := pending.audit(name)
			event.ReceiptStatus = terminal.ReceiptStatus
			event.Detail = terminal.Detail
			if outcome != nil && name == evmAuditOutcomeCreated {
				event.OutcomeID = uint64Ptr(outcome.ID)
				event.OutcomeState = outcome.State
			}
			m.addAudit(pending.ChainID, fence.Epoch, event)
		}
	})
	if err != nil && !isEvmCommitUnknown(err) {
		return nil, err
	}
	return outcome, err
}

func (m *memEvmStateStore) ConsumeOutcome(_ context.Context, fence evmFence, outcome outcomeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commit("consume", func() error {
		if err := m.fence(fence); err != nil {
			return err
		}
		current, ok := m.outcomes[outcome.ID]
		if !ok {
			return errEvmRowGone
		}
		if current.State != evmOutcomeSucceeded || current.Operation != outcome.Operation || current.Scope != outcome.Scope {
			return fmt.Errorf("%w: outcome changed", errEvmStateConflict)
		}
		return m.auditCheck(1)
	}, func() {
		delete(m.outcomes, outcome.ID)
		m.addAudit(outcome.ChainID, fence.Epoch, outcome.audit(evmAuditOutcomeConsumed))
	})
}

func (m *memEvmStateStore) AppendAudit(_ context.Context, fence *evmFence, chainID string, event evmAuditEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	epoch := uint64(0)
	return m.commit("append_audit", func() error {
		if fence != nil {
			if err := m.fence(*fence); err != nil {
				return err
			}
			epoch = fence.Epoch
		}
		return nil
	}, func() { m.addAudit(chainID, epoch, event) })
}

func (m *memEvmStateStore) GetSignedTxByHash(_ context.Context, chainID string, txHash ethcmn.Hash) (*signedTxEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("get_signed_tx"); err != nil {
		return nil, err
	}
	for _, e := range m.signed {
		if e.ChainID == chainID && e.TxHash == txHash {
			e.Raw = append([]byte(nil), e.Raw...)
			return &e, nil
		}
	}
	return nil, nil
}

func (m *memEvmStateStore) GetOutcomeByID(_ context.Context, chainID string, id uint64) (*outcomeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("get_outcome"); err != nil {
		return nil, err
	}
	if p, ok := m.pending[id]; ok && p.Optimistic && p.ChainID == chainID {
		return optimisticOutcome(p), nil
	}
	o, ok := m.outcomes[id]
	if !ok || o.ChainID != chainID {
		return nil, nil
	}
	return &o, nil
}

func (m *memEvmStateStore) ManualResolvePending(_ context.Context, pending pendingRecord, result *outcomeRecord, event evmAuditEvent) error {
	return m.resolvePendingTo("manual_resolve", nil, pending, result, event)
}

func (m *memEvmStateStore) AutoResolvePending(_ context.Context, fence evmFence, pending pendingRecord, result *outcomeRecord,
	event evmAuditEvent,
) error {
	return m.resolvePendingTo("auto_resolve", &fence, pending, result, event)
}

func (m *memEvmStateStore) resolvePendingTo(op string, fence *evmFence, pending pendingRecord, result *outcomeRecord,
	event evmAuditEvent,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	epoch := uint64(0)
	return m.commit(op, func() error {
		if fence != nil {
			if err := m.fence(*fence); err != nil {
				return err
			}
			epoch = fence.Epoch
		}
		if err := m.lockPending(pending); err != nil {
			return err
		}
		if result != nil {
			if _, ok := m.signed[pending.SignedTxID]; !ok {
				return fmt.Errorf("%w: evidence row missing", errEvmStateConflict)
			}
			for _, o := range m.outcomes {
				if o.ChainID == pending.ChainID && o.Scope == pending.Scope && o.Operation == pending.Operation {
					return fmt.Errorf("%w: operation already has an active outcome", errEvmStateConflict)
				}
			}
		}
		return m.auditCheck(1)
	}, func() {
		delete(m.pending, pending.ID)
		if result != nil {
			o := *result
			o.ID, o.SignedTxID, o.ChainID, o.Scope = pending.ID, pending.SignedTxID, pending.ChainID, pending.Scope
			o.Operation, o.From, o.Nonce, o.TxHash = pending.Operation, pending.From, pending.Nonce, pending.TxHash
			m.outcomes[o.ID] = o
		}
		m.addAudit(pending.ChainID, epoch, event)
	})
}

func (m *memEvmStateStore) ManualSettleOutcome(_ context.Context, outcome outcomeRecord, from []evmOutcomeState, to *outcomeRecord,
	event evmAuditEvent,
) error {
	return m.settleOutcome("manual_settle", nil, outcome, from, to, event)
}

func (m *memEvmStateStore) AutoSettleOutcome(_ context.Context, fence evmFence, outcome outcomeRecord, from []evmOutcomeState,
	to *outcomeRecord, event evmAuditEvent,
) error {
	return m.settleOutcome("auto_settle", &fence, outcome, from, to, event)
}

func (m *memEvmStateStore) settleOutcome(op string, fence *evmFence, outcome outcomeRecord, from []evmOutcomeState,
	to *outcomeRecord, event evmAuditEvent,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	epoch := uint64(0)
	return m.commit(op, func() error {
		if fence != nil {
			if err := m.fence(*fence); err != nil {
				return err
			}
			epoch = fence.Epoch
		}
		current, ok := m.outcomes[outcome.ID]
		if !ok || current.ChainID != outcome.ChainID {
			return errEvmRowGone
		}
		if err := checkSettleable(current, outcome, from); err != nil {
			return err
		}
		return m.auditCheck(1)
	}, func() {
		if to == nil {
			delete(m.outcomes, outcome.ID)
		} else {
			o := m.outcomes[outcome.ID]
			o.State, o.ResultTxHash, o.EvidenceTxHash, o.EvidenceKind = to.State, to.ResultTxHash, to.EvidenceTxHash, to.EvidenceKind
			o.Reason, o.ReceiptBlock, o.Source = to.Reason, to.ReceiptBlock, to.Source
			m.outcomes[outcome.ID] = o
		}
		m.addAudit(outcome.ChainID, epoch, event)
	})
}

func (m *memEvmStateStore) ListSignedTxAtNonce(_ context.Context, chainID string, from ethcmn.Address, nonce, afterID,
	window uint64,
) ([]signedTxEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.read("list_signed_at_nonce"); err != nil {
		return nil, err
	}
	var out []signedTxEvidence
	for id, e := range m.signed {
		if id > afterID && e.ChainID == chainID && e.From == from && e.Nonce == nonce {
			e.Raw = append([]byte(nil), e.Raw...)
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if uint64(len(out)) > window {
		out = out[:window]
	}
	return out, nil
}

// Test helpers that act on the tables directly, as the CLI or an operator would.

func (m *memEvmStateStore) pendingRows() []pendingRecord { return m.openRows(false) }

func (m *memEvmStateStore) optimisticRows() []pendingRecord { return m.openRows(true) }

func (m *memEvmStateStore) openRows(optimistic bool) []pendingRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pendingRecord
	for _, p := range m.pending {
		if p.Optimistic == optimistic {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *memEvmStateStore) pendingOf(scope SignType) (pendingRecord, bool) {
	for _, p := range m.pendingRows() {
		if p.Scope == scope {
			return p, true
		}
	}
	return pendingRecord{}, false
}

func (m *memEvmStateStore) outcomeRows() []outcomeRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []outcomeRecord
	for _, o := range m.outcomes {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *memEvmStateStore) auditEvents(event string) []evmAuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []evmAuditEvent
	for _, a := range m.audits {
		if a.event.Event == event {
			out = append(out, a.event)
		}
	}
	return out
}

func (m *memEvmStateStore) signedRow(id uint64) (signedTxEvidence, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.signed[id]
	return e, ok
}

// putOutcome inserts an outcome row directly, bypassing the invariants.
func (m *memEvmStateStore) putOutcome(o outcomeRecord) outcomeRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	o.ID = m.id()
	m.outcomes[o.ID] = o
	return o
}

// tamper changes an evidence row in place, as a corrupted DB would.
func (m *memEvmStateStore) tamper(id uint64, change func(*signedTxEvidence)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.signed[id]
	change(&e)
	m.signed[id] = e
}

// tamperOutcome changes an outcome row in place.
func (m *memEvmStateStore) tamperOutcome(id uint64, change func(*outcomeRecord)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.outcomes[id]
	change(&o)
	m.outcomes[id] = o
}

// tamperPending changes a pending row in place.
func (m *memEvmStateStore) tamperPending(id uint64, change func(*pendingRecord)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending[id]
	change(&p)
	m.pending[id] = p
}

// deleteSignedTx models the RESTRICT foreign keys.
func (m *memEvmStateStore) deleteSignedTx(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.pending {
		if p.SignedTxID == id {
			return errors.New("foreign key: referenced by pending")
		}
	}
	for _, o := range m.outcomes {
		if o.SignedTxID == id {
			return errors.New("foreign key: referenced by outcome")
		}
	}
	delete(m.signed, id)
	return nil
}

// expireLease makes the chain's lease expire now.
func (m *memEvmStateStore) expireLease(chainID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lease, ok := m.leases[chainID]; ok {
		lease.expires = m.now().Add(-time.Millisecond)
	}
}
