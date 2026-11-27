package discovery

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// PoolCircuitConfig configures consecutive-failure outlier ejection and cooldown windows for a multi-host pool.
type PoolCircuitConfig struct {
	FailureThreshold int           `json:"failure_threshold"`
	OpenCooldown     time.Duration `json:"open_cooldown"`
}

// HostNodeDrainState reports live maintenance cordoning, active in-flight request count, and circuit-breaker health.
type HostNodeDrainState struct {
	NodeID              string     `json:"node_id"`
	Cordoned            bool       `json:"cordoned"`
	CordonedReason      string     `json:"cordoned_reason,omitempty"`
	CordonedAt          *time.Time `json:"cordoned_at,omitempty"`
	ActiveInFlight      int64      `json:"active_in_flight"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CircuitOpen         bool       `json:"circuit_open"`
	CircuitOpenUntil    *time.Time `json:"circuit_open_until,omitempty"`
	Drained             bool       `json:"drained"`
	Eligible            bool       `json:"eligible"`
}

type trackedPoolNode struct {
	mu                  sync.Mutex
	cordoned            bool
	cordonedReason      string
	cordonedAt          *time.Time
	consecutiveFailures int
	circuitOpenUntil    time.Time
	inFlight            atomic.Int64
}

// HostPoolCoordinator coordinates zero-drop host cordoning, connection draining, and consecutive-failure circuit ejection.
type HostPoolCoordinator struct {
	mu    sync.RWMutex
	cfg   PoolCircuitConfig
	nodes map[string]*trackedPoolNode
}

// NewHostPoolCoordinator constructs a concurrency-safe HostPoolCoordinator with zero background goroutines.
func NewHostPoolCoordinator(cfg PoolCircuitConfig) *HostPoolCoordinator {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 3
	}
	if cfg.OpenCooldown <= 0 {
		cfg.OpenCooldown = 30 * time.Second
	}
	return &HostPoolCoordinator{
		cfg:   cfg,
		nodes: make(map[string]*trackedPoolNode),
	}
}

func (c *HostPoolCoordinator) getOrCreateNode(nodeID string) *trackedPoolNode {
	id := strings.TrimSpace(nodeID)
	c.mu.RLock()
	n := c.nodes[id]
	c.mu.RUnlock()
	if n != nil {
		return n
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n = c.nodes[id]; n == nil {
		n = &trackedPoolNode{}
		c.nodes[id] = n
	}
	return n
}

func (c *HostPoolCoordinator) snapshotNode(nodeID string, n *trackedPoolNode, now time.Time) HostNodeDrainState {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	inFlight := n.inFlight.Load()
	n.mu.Lock()
	defer n.mu.Unlock()

	circOpen := !n.circuitOpenUntil.IsZero() && now.Before(n.circuitOpenUntil)
	var openUntilPtr *time.Time
	if circOpen {
		cp := n.circuitOpenUntil
		openUntilPtr = &cp
	}
	var cordAtPtr *time.Time
	if n.cordonedAt != nil {
		cp := *n.cordonedAt
		cordAtPtr = &cp
	}
	return HostNodeDrainState{
		NodeID:              nodeID,
		Cordoned:            n.cordoned,
		CordonedReason:      n.cordonedReason,
		CordonedAt:          cordAtPtr,
		ActiveInFlight:      inFlight,
		ConsecutiveFailures: n.consecutiveFailures,
		CircuitOpen:         circOpen,
		CircuitOpenUntil:    openUntilPtr,
		Drained:             n.cordoned && inFlight == 0,
		Eligible:            !n.cordoned && !circOpen,
	}
}

// Cordon marks nodeID unavailable for new admissions while allowing in-flight requests to drain cleanly to zero.
func (c *HostPoolCoordinator) Cordon(nodeID, reason string, now time.Time) HostNodeDrainState {
	id := strings.TrimSpace(nodeID)
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	n := c.getOrCreateNode(id)
	n.mu.Lock()
	n.cordoned = true
	n.cordonedReason = strings.TrimSpace(reason)
	cp := now
	n.cordonedAt = &cp
	n.mu.Unlock()
	return c.snapshotNode(id, n, now)
}

// Uncordon clears maintenance cordoning and resets circuit-breaker failure state so nodeID resumes serving traffic.
func (c *HostPoolCoordinator) Uncordon(nodeID string, now time.Time) HostNodeDrainState {
	id := strings.TrimSpace(nodeID)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	n := c.getOrCreateNode(id)
	n.mu.Lock()
	n.cordoned = false
	n.cordonedReason = ""
	n.cordonedAt = nil
	n.consecutiveFailures = 0
	n.circuitOpenUntil = time.Time{}
	n.mu.Unlock()
	return c.snapshotNode(id, n, now)
}

// RecordProbeOutcome updates consecutive failure counters and opens/closes the node's outlier circuit breaker.
func (c *HostPoolCoordinator) RecordProbeOutcome(nodeID string, healthy bool, now time.Time) HostNodeDrainState {
	id := strings.TrimSpace(nodeID)
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	n := c.getOrCreateNode(id)
	n.mu.Lock()
	if healthy {
		n.consecutiveFailures = 0
		n.circuitOpenUntil = time.Time{}
	} else {
		n.consecutiveFailures++
		if n.consecutiveFailures >= c.cfg.FailureThreshold {
			n.circuitOpenUntil = now.Add(c.cfg.OpenCooldown)
		}
	}
	n.mu.Unlock()
	return c.snapshotNode(id, n, now)
}

// AcquireRequest admits a request onto nodeID unless cordoned or circuit-open, returning a release callback
// that decrements ActiveInFlight and records upstream success/failure.
func (c *HostPoolCoordinator) AcquireRequest(nodeID string, now time.Time) (func(failed bool, finishedAt time.Time), bool) {
	id := strings.TrimSpace(nodeID)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	n := c.getOrCreateNode(id)
	n.mu.Lock()
	if n.cordoned || (!n.circuitOpenUntil.IsZero() && now.Before(n.circuitOpenUntil)) {
		n.mu.Unlock()
		return func(bool, time.Time) {}, false
	}
	n.inFlight.Add(1)
	n.mu.Unlock()

	var once sync.Once
	return func(failed bool, finishedAt time.Time) {
		once.Do(func() {
			n.inFlight.Add(-1)
			c.RecordProbeOutcome(id, !failed, finishedAt)
		})
	}, true
}

// InspectNode returns the current HostNodeDrainState for nodeID.
func (c *HostPoolCoordinator) InspectNode(nodeID string, now time.Time) HostNodeDrainState {
	id := strings.TrimSpace(nodeID)
	n := c.getOrCreateNode(id)
	return c.snapshotNode(id, n, now)
}

// SelectEligibleNodes evaluates candidates, returning eligible active node IDs alongside per-node telemetry.
// Panic-threshold safety: if every non-cordoned node has an open circuit simultaneously, non-cordoned nodes
// are returned as fallback rather than dropping 100% of pool capacity.
func (c *HostPoolCoordinator) SelectEligibleNodes(candidates []string, now time.Time) ([]string, []HostNodeDrainState) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var eligible []string
	var uncordonedFallback []string
	states := make([]HostNodeDrainState, 0, len(candidates))

	for _, rawID := range candidates {
		id := strings.TrimSpace(rawID)
		if id == "" || slices.ContainsFunc(states, func(s HostNodeDrainState) bool { return s.NodeID == id }) {
			continue
		}
		st := c.InspectNode(id, now)
		states = append(states, st)
		if st.Eligible {
			eligible = append(eligible, id)
		} else if !st.Cordoned {
			uncordonedFallback = append(uncordonedFallback, id)
		}
	}
	if len(eligible) == 0 && len(uncordonedFallback) > 0 {
		return uncordonedFallback, states
	}
	return eligible, states
}
