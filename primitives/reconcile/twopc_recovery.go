package reconcile

import "sync"

// Origin: RawGo 2PC Presumed-Abort Barrier Registry (synchronized with primitives/twopc).
// Maintains standalone independence of primitives/reconcile while enabling reconcile Sagas
// and effect ledgers to track 2PC prepare/commit barriers.

// TwoPCBarrierStatus records the prepare/commit state of a distributed reconciliation barrier.
type TwoPCBarrierStatus struct {
	TxID         string   `json:"tx_id"`
	Participants []string `json:"participants"`
	Committed    bool     `json:"committed"`
	Aborted      bool     `json:"aborted"`
}

// TwoPCBarrierRegistry tracks active and resolved 2PC barriers during reconciliation workflows.
type TwoPCBarrierRegistry struct {
	mu       sync.RWMutex
	barriers map[string]*TwoPCBarrierStatus
}

// NewTwoPCBarrierRegistry creates a new 2PC barrier registry.
func NewTwoPCBarrierRegistry() *TwoPCBarrierRegistry {
	return &TwoPCBarrierRegistry{
		barriers: make(map[string]*TwoPCBarrierStatus),
	}
}

// RecordBarrier records the outcome of a 2PC transaction barrier.
func (r *TwoPCBarrierRegistry) RecordBarrier(txID string, participants []string, committed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.barriers[txID] = &TwoPCBarrierStatus{
		TxID:         txID,
		Participants: append([]string(nil), participants...),
		Committed:    committed,
		Aborted:      !committed,
	}
}

// GetBarrier retrieves the recorded status for txID.
func (r *TwoPCBarrierRegistry) GetBarrier(txID string) (TwoPCBarrierStatus, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.barriers[txID]
	if !ok {
		return TwoPCBarrierStatus{}, false
	}
	return *b, true
}
