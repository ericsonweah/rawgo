package pm

import (
	"sync"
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

// RolloutSlotTracker tracks Blue-Green / Canary slot assignments for supervised process groups.
type RolloutSlotTracker struct {
	mu    sync.RWMutex
	slots map[string]RolloutSlotStatus
}

// NewRolloutSlotTracker creates a Blue-Green slot tracker for process management.
func NewRolloutSlotTracker() *RolloutSlotTracker {
	return &RolloutSlotTracker{
		slots: make(map[string]RolloutSlotStatus),
	}
}

// RecordSlotUpdate stores the latest Blue-Green / Canary traffic weight assignment for a service.
func (t *RolloutSlotTracker) RecordSlotUpdate(st RolloutSlotStatus) {
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = time.Now().UTC()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.slots[st.ServiceName] = st
}

// GetSlotStatus retrieves the latest Blue-Green / Canary slot status for serviceName.
func (t *RolloutSlotTracker) GetSlotStatus(serviceName string) (RolloutSlotStatus, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	st, ok := t.slots[serviceName]
	return st, ok
}
