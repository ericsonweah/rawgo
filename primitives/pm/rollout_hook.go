package pm

import (
	"sync"
	"sync/atomic"
	"time"
)

// RolloutSlotStatus records the active/candidate Blue-Green process slot weights for a supervised service.
type RolloutSlotStatus struct {
	ServiceName      string    `json:"service_name"`
	Phase            string    `json:"phase"`
	ActiveStableSlot string    `json:"active_stable_slot"`
	CandidateSlot    string    `json:"candidate_slot"`
	StableWeight     int       `json:"stable_weight"`
	CanaryWeight     int       `json:"canary_weight"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// RolloutSlotTracker tracks Blue-Green / Canary slot assignments for supervised process groups
// using a lock-free copy-on-write atomic snapshot for zero-contention status reads.
type RolloutSlotTracker struct {
	writeMu sync.Mutex
	snap    atomic.Pointer[map[string]RolloutSlotStatus]
}

// NewRolloutSlotTracker creates a Blue-Green slot tracker for process management.
func NewRolloutSlotTracker() *RolloutSlotTracker {
	t := &RolloutSlotTracker{}
	empty := make(map[string]RolloutSlotStatus)
	t.snap.Store(&empty)
	return t
}

// RecordSlotUpdate stores the latest Blue-Green / Canary traffic weight assignment for a service.
func (t *RolloutSlotTracker) RecordSlotUpdate(st RolloutSlotStatus) {
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = time.Now().UTC()
	}
	t.writeMu.Lock()
	prev := t.snap.Load()
	var next map[string]RolloutSlotStatus
	if prev != nil {
		next = make(map[string]RolloutSlotStatus, len(*prev)+1)
		for k, v := range *prev {
			next[k] = v
		}
	} else {
		next = make(map[string]RolloutSlotStatus, 1)
	}
	next[st.ServiceName] = st
	t.snap.Store(&next)
	t.writeMu.Unlock()
}

// GetSlotStatus retrieves the latest Blue-Green / Canary slot status for serviceName without locking.
func (t *RolloutSlotTracker) GetSlotStatus(serviceName string) (RolloutSlotStatus, bool) {
	m := t.snap.Load()
	if m == nil {
		return RolloutSlotStatus{}, false
	}
	st, ok := (*m)[serviceName]
	return st, ok
}
