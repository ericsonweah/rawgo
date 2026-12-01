package resilience

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrChaosNetworkPartition is returned when a request or frame is blocked by a simulated network partition.
	ErrChaosNetworkPartition = errors.New("resilience: chaos network partition blocked communication")
	// ErrChaosPacketLoss is returned when a frame or request is dropped by a simulated packet-loss fault.
	ErrChaosPacketLoss = errors.New("resilience: chaos packet loss dropped frame")
	// ErrChaosPayloadCorrupted is returned when a frame payload is mutated by a simulated corruption fault.
	ErrChaosPayloadCorrupted = errors.New("resilience: chaos fault corrupted payload")
	// ErrChaosInjectedFault is returned when a programmable error fault is triggered.
	ErrChaosInjectedFault = errors.New("resilience: chaos injected fault triggered")
)

// ChaosFaultType identifies the category of fault injected by a ChaosRule.
type ChaosFaultType string

const (
	FaultPartition      ChaosFaultType = "partition"
	FaultLatency        ChaosFaultType = "latency"
	FaultPacketLoss     ChaosFaultType = "packet_loss"
	FaultClockSkew      ChaosFaultType = "clock_skew"
	FaultHTTPStatus     ChaosFaultType = "http_status"
	FaultPayloadCorrupt ChaosFaultType = "payload_corrupt"
)

// ChaosRule defines a programmable fault injection rule across HTTP, WebSocket, TCP, UDP, or cluster RPC.
type ChaosRule struct {
	ID           string         `json:"id"`
	Name         string         `json:"name,omitempty"`
	FaultType    ChaosFaultType `json:"fault_type"`
	Protocol     string         `json:"protocol,omitempty"`      // "*", "http", "ws", "tcp", "udp", "rpc"
	SourceNode   string         `json:"source_node,omitempty"`   // Optional source node filter
	TargetNode   string         `json:"target_node,omitempty"`   // Optional target node filter
	RoutePattern string         `json:"route_pattern,omitempty"` // Optional path or action substring/prefix
	Probability  float64        `json:"probability"`             // 0.0..1.0 (default 1.0 when <= 0)
	Latency      time.Duration  `json:"latency,omitempty"`
	Jitter       time.Duration  `json:"jitter,omitempty"`
	ClockSkew    time.Duration  `json:"clock_skew,omitempty"`
	HTTPStatus   int            `json:"http_status,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
	Enabled      bool           `json:"enabled"`
}

// ChaosProbe describes an incoming or outgoing operation evaluated by ChaosEngine.
type ChaosProbe struct {
	Protocol   string `json:"protocol"`
	SourceNode string `json:"source_node,omitempty"`
	TargetNode string `json:"target_node,omitempty"`
	Route      string `json:"route,omitempty"`
}

// ChaosDecision is the deterministic outcome of evaluating ChaosEngine on a ChaosProbe.
type ChaosDecision struct {
	Triggered     bool           `json:"triggered"`
	FaultType     ChaosFaultType `json:"fault_type,omitempty"`
	RuleID        string         `json:"rule_id,omitempty"`
	ScheduleStep  uint64         `json:"schedule_step"`
	Partitioned   bool           `json:"partitioned,omitempty"`
	PacketDropped bool           `json:"packet_dropped,omitempty"`
	Corrupted     bool           `json:"corrupted,omitempty"`
	Delay         time.Duration  `json:"delay,omitempty"`
	ClockSkew     time.Duration  `json:"clock_skew,omitempty"`
	SimulatedTime time.Time      `json:"simulated_time"`
	HTTPStatus    int            `json:"http_status,omitempty"`
	Reason        string         `json:"reason,omitempty"`
}

// ChaosEvent records a triggered fault in the engine's deterministic audit trail.
type ChaosEvent struct {
	Sequence    uint64         `json:"sequence"`
	RuleID      string         `json:"rule_id,omitempty"`
	FaultType   ChaosFaultType `json:"fault_type"`
	Protocol    string         `json:"protocol"`
	SourceNode  string         `json:"source_node,omitempty"`
	TargetNode  string         `json:"target_node,omitempty"`
	Route       string         `json:"route,omitempty"`
	DelayMs     int64          `json:"delay_ms,omitempty"`
	ClockSkewMs int64          `json:"clock_skew_ms,omitempty"`
	Reason      string         `json:"reason"`
	OccurredAt  time.Time      `json:"occurred_at"`
}

// ChaosEngine coordinates deterministic fault injection, network partitions, and clock skew across protocols.
type ChaosEngine struct {
	mu              sync.Mutex
	seed            uint64
	rngState        uint64
	stepCount       uint64
	rules           map[string]ChaosRule
	ruleOrder       []string
	isolatedNodes   map[string]bool
	partitionLinks  map[string]bool // "src->dst"
	nodeClockSkews  map[string]time.Duration
	baseClock       func() time.Time
	events          []ChaosEvent
	maxEvents       int
	pauseSleep      bool // When true, records Delay in ChaosDecision without sleeping wall-clock time
	hasActiveFaults atomic.Bool
}

func (ce *ChaosEngine) refreshActiveLocked() {
	active := len(ce.rules) > 0 || len(ce.isolatedNodes) > 0 || len(ce.partitionLinks) > 0 || len(ce.nodeClockSkews) > 0
	ce.hasActiveFaults.Store(active)
}

// NewChaosEngine creates a new ChaosEngine initialized with a deterministic schedule seed.
func NewChaosEngine(seed uint64) *ChaosEngine {
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	return &ChaosEngine{
		seed:           seed,
		rngState:       seed,
		rules:          make(map[string]ChaosRule),
		isolatedNodes:  make(map[string]bool),
		partitionLinks: make(map[string]bool),
		nodeClockSkews: make(map[string]time.Duration),
		baseClock:      func() time.Time { return time.Now().UTC() },
		maxEvents:      512,
	}
}

// SetSimulateDelayOnly configures whether FaultLatency sleeps wall-clock time (false) or only records Delay in ChaosDecision (true).
func (ce *ChaosEngine) SetSimulateDelayOnly(simulateOnly bool) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	ce.pauseSleep = simulateOnly
}

// Reseed resets the deterministic PRNG state and schedule step counter to seed, enabling exact replay of fault schedules.
func (ce *ChaosEngine) Reseed(seed uint64) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	ce.seed = seed
	ce.rngState = seed
	ce.stepCount = 0
}

// nextFloat64 advances the SplitMix64 deterministic PRNG and returns a uniform value in [0.0, 1.0).
func (ce *ChaosEngine) nextFloat64Locked() float64 {
	ce.stepCount++
	ce.rngState += 0x9E3779B97F4A7C15
	z := ce.rngState
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	z = z ^ (z >> 31)
	return float64(z>>11) / (1 << 53)
}

// AddRule registers or updates a ChaosRule in deterministic evaluation order.
func (ce *ChaosEngine) AddRule(rule ChaosRule) ChaosRule {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	id := strings.TrimSpace(rule.ID)
	if id == "" {
		id = fmt.Sprintf("chaos_rule_%d", len(ce.rules)+1)
	}
	rule.ID = id
	if rule.Probability <= 0 || rule.Probability > 1.0 {
		rule.Probability = 1.0
	}
	if strings.TrimSpace(rule.Protocol) == "" {
		rule.Protocol = "*"
	}
	if _, exists := ce.rules[id]; !exists {
		ce.ruleOrder = append(ce.ruleOrder, id)
		sort.Strings(ce.ruleOrder)
	}
	ce.rules[id] = rule
	ce.refreshActiveLocked()
	return rule
}

// RemoveRule removes a ChaosRule by ID.
func (ce *ChaosEngine) RemoveRule(id string) bool {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	clean := strings.TrimSpace(id)
	if _, ok := ce.rules[clean]; !ok {
		return false
	}
	delete(ce.rules, clean)
	filtered := ce.ruleOrder[:0]
	for _, rID := range ce.ruleOrder {
		if rID != clean {
			filtered = append(filtered, rID)
		}
	}
	ce.ruleOrder = filtered
	ce.refreshActiveLocked()
	return true
}

// ClearRules removes all rules, partitions, and clock skews.
func (ce *ChaosEngine) ClearRules() {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	ce.rules = make(map[string]ChaosRule)
	ce.ruleOrder = nil
	ce.isolatedNodes = make(map[string]bool)
	ce.partitionLinks = make(map[string]bool)
	ce.nodeClockSkews = make(map[string]time.Duration)
	ce.hasActiveFaults.Store(false)
}

// ListRules returns all registered ChaosRules in deterministic ID order.
func (ce *ChaosEngine) ListRules() []ChaosRule {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	out := make([]ChaosRule, 0, len(ce.ruleOrder))
	for _, id := range ce.ruleOrder {
		out = append(out, ce.rules[id])
	}
	return out
}

// IsolateNode completely partitions nodeID from all other nodes in both directions.
func (ce *ChaosEngine) IsolateNode(nodeID string) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	ce.isolatedNodes[strings.TrimSpace(nodeID)] = true
	ce.hasActiveFaults.Store(true)
}

// HealNode removes a full-node partition on nodeID.
func (ce *ChaosEngine) HealNode(nodeID string) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	delete(ce.isolatedNodes, strings.TrimSpace(nodeID))
	ce.refreshActiveLocked()
}

// PartitionLink severs communication between sourceNode and targetNode. If asymmetric is false, both directions are severed.
func (ce *ChaosEngine) PartitionLink(sourceNode, targetNode string, asymmetric bool) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	s := strings.TrimSpace(sourceNode)
	t := strings.TrimSpace(targetNode)
	if s == "" || t == "" {
		return
	}
	ce.partitionLinks[s+"->"+t] = true
	if !asymmetric {
		ce.partitionLinks[t+"->"+s] = true
	}
	ce.hasActiveFaults.Store(true)
}

// HealLink restores communication between sourceNode and targetNode in both directions.
func (ce *ChaosEngine) HealLink(sourceNode, targetNode string) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	s := strings.TrimSpace(sourceNode)
	t := strings.TrimSpace(targetNode)
	delete(ce.partitionLinks, s+"->"+t)
	delete(ce.partitionLinks, t+"->"+s)
	ce.refreshActiveLocked()
}

// IsPartitioned reports whether traffic from sourceNode to targetNode is blocked by the partition matrix.
func (ce *ChaosEngine) IsPartitioned(sourceNode, targetNode string) bool {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	return ce.isPartitionedLocked(sourceNode, targetNode)
}

func (ce *ChaosEngine) isPartitionedLocked(sourceNode, targetNode string) bool {
	s := strings.TrimSpace(sourceNode)
	t := strings.TrimSpace(targetNode)
	if s != "" && ce.isolatedNodes[s] {
		return true
	}
	if t != "" && ce.isolatedNodes[t] {
		return true
	}
	if s != "" && t != "" && ce.partitionLinks[s+"->"+t] {
		return true
	}
	return false
}

// SetNodeClockSkew configures a simulated wall-clock offset (positive or negative) for nodeID.
func (ce *ChaosEngine) SetNodeClockSkew(nodeID string, skew time.Duration) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	clean := strings.TrimSpace(nodeID)
	if skew == 0 {
		delete(ce.nodeClockSkews, clean)
		ce.refreshActiveLocked()
		return
	}
	ce.nodeClockSkews[clean] = skew
	ce.hasActiveFaults.Store(true)
}

// NowForNode returns the simulated UTC time for nodeID incorporating any active node clock skew.
func (ce *ChaosEngine) NowForNode(nodeID string) time.Time {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	skew := ce.nodeClockSkews[strings.TrimSpace(nodeID)]
	return ce.baseClock().Add(skew)
}

// Evaluate checks the partition matrix, node clock skew, and all enabled ChaosRules against probe.
func (ce *ChaosEngine) Evaluate(ctx context.Context, probe ChaosProbe) ChaosDecision {
	ce.mu.Lock()
	now := ce.baseClock()
	src := strings.TrimSpace(probe.SourceNode)
	dst := strings.TrimSpace(probe.TargetNode)
	proto := strings.ToLower(strings.TrimSpace(probe.Protocol))
	if proto == "" {
		proto = "http"
	}
	route := strings.TrimSpace(probe.Route)

	var totalSkew time.Duration
	if src != "" {
		totalSkew += ce.nodeClockSkews[src]
	}
	if dst != "" && dst != src {
		totalSkew += ce.nodeClockSkews[dst]
	}

	// 1. Check explicit node/link partition matrix
	if ce.isPartitionedLocked(src, dst) {
		ce.stepCount++
		dec := ChaosDecision{
			Triggered:     true,
			FaultType:     FaultPartition,
			RuleID:        "partition_matrix",
			ScheduleStep:  ce.stepCount,
			Partitioned:   true,
			ClockSkew:     totalSkew,
			SimulatedTime: now.Add(totalSkew),
			HTTPStatus:    http.StatusServiceUnavailable,
			Reason:        fmt.Sprintf("network partition between %q and %q", src, dst),
		}
		ce.recordEventLocked(probe, dec)
		ce.mu.Unlock()
		return dec
	}

	// 2. Evaluate matching rules in deterministic order
	var dec ChaosDecision
	dec.ClockSkew = totalSkew
	dec.SimulatedTime = now.Add(totalSkew)

	for _, id := range ce.ruleOrder {
		rule := ce.rules[id]
		if !rule.Enabled {
			continue
		}
		if !matchesChaosRule(rule, proto, src, dst, route) {
			continue
		}
		sample := ce.nextFloat64Locked()
		if sample > rule.Probability {
			continue
		}
		dec.Triggered = true
		dec.FaultType = rule.FaultType
		dec.RuleID = rule.ID
		dec.ScheduleStep = ce.stepCount

		switch rule.FaultType {
		case FaultPartition:
			dec.Partitioned = true
			dec.HTTPStatus = rule.HTTPStatus
			if dec.HTTPStatus == 0 {
				dec.HTTPStatus = http.StatusServiceUnavailable
			}
			dec.Reason = firstNonEmpty(rule.ErrorMessage, "chaos network partition rule triggered")

		case FaultPacketLoss:
			dec.PacketDropped = true
			dec.HTTPStatus = rule.HTTPStatus
			if dec.HTTPStatus == 0 {
				dec.HTTPStatus = http.StatusGatewayTimeout
			}
			dec.Reason = firstNonEmpty(rule.ErrorMessage, "chaos packet loss rule dropped frame")

		case FaultPayloadCorrupt:
			dec.Corrupted = true
			dec.Reason = firstNonEmpty(rule.ErrorMessage, "chaos payload corruption rule triggered")

		case FaultClockSkew:
			dec.ClockSkew += rule.ClockSkew
			dec.SimulatedTime = now.Add(dec.ClockSkew)
			dec.Reason = firstNonEmpty(rule.ErrorMessage, fmt.Sprintf("chaos clock skew %s applied", dec.ClockSkew))

		case FaultLatency:
			delay := rule.Latency
			if rule.Jitter > 0 {
				jFrac := ce.nextFloat64Locked()
				delay += time.Duration(float64(rule.Jitter) * jFrac)
			}
			dec.Delay += delay
			dec.Reason = firstNonEmpty(rule.ErrorMessage, fmt.Sprintf("chaos latency %s injected", dec.Delay))

		case FaultHTTPStatus:
			dec.HTTPStatus = rule.HTTPStatus
			if dec.HTTPStatus == 0 {
				dec.HTTPStatus = http.StatusInternalServerError
			}
			dec.Reason = firstNonEmpty(rule.ErrorMessage, fmt.Sprintf("chaos HTTP %d injected", dec.HTTPStatus))
		}

		ce.recordEventLocked(probe, dec)
		if dec.Partitioned || dec.PacketDropped || dec.Corrupted || dec.HTTPStatus >= 400 {
			break
		}
	}

	shouldSleep := dec.Delay > 0 && !ce.pauseSleep
	delayToSleep := dec.Delay
	ce.mu.Unlock()

	if shouldSleep {
		timer := time.NewTimer(delayToSleep)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return dec
}

func matchesChaosRule(rule ChaosRule, proto, src, dst, route string) bool {
	rProto := strings.ToLower(strings.TrimSpace(rule.Protocol))
	if rProto != "" && rProto != "*" && rProto != proto {
		return false
	}
	if rSrc := strings.TrimSpace(rule.SourceNode); rSrc != "" && rSrc != "*" && rSrc != src {
		return false
	}
	if rDst := strings.TrimSpace(rule.TargetNode); rDst != "" && rDst != "*" && rDst != dst {
		return false
	}
	if rPat := strings.TrimSpace(rule.RoutePattern); rPat != "" && rPat != "*" {
		if !strings.Contains(route, rPat) {
			return false
		}
	}
	return true
}

func (ce *ChaosEngine) recordEventLocked(probe ChaosProbe, dec ChaosDecision) {
	ev := ChaosEvent{
		Sequence:    uint64(len(ce.events) + 1),
		RuleID:      dec.RuleID,
		FaultType:   dec.FaultType,
		Protocol:    probe.Protocol,
		SourceNode:  probe.SourceNode,
		TargetNode:  probe.TargetNode,
		Route:       probe.Route,
		DelayMs:     dec.Delay.Milliseconds(),
		ClockSkewMs: dec.ClockSkew.Milliseconds(),
		Reason:      dec.Reason,
		OccurredAt:  ce.baseClock(),
	}
	ce.events = append(ce.events, ev)
	if len(ce.events) > ce.maxEvents {
		ce.events = ce.events[len(ce.events)-ce.maxEvents:]
	}
}

// InterceptTransport evaluates ChaosEngine for a WS, TCP, UDP, or RPC frame, mutating payload if corrupted
// or returning an error when partitioned or dropped.
func (ce *ChaosEngine) InterceptTransport(ctx context.Context, protocol, sourceNode, targetNode, route string, payload []byte) ([]byte, ChaosDecision, error) {
	dec := ce.Evaluate(ctx, ChaosProbe{
		Protocol:   protocol,
		SourceNode: sourceNode,
		TargetNode: targetNode,
		Route:      route,
	})
	if dec.Partitioned {
		return nil, dec, fmt.Errorf("%w: %s", ErrChaosNetworkPartition, dec.Reason)
	}
	if dec.PacketDropped {
		return nil, dec, fmt.Errorf("%w: %s", ErrChaosPacketLoss, dec.Reason)
	}
	if dec.Corrupted {
		corrupted := append([]byte(nil), payload...)
		if len(corrupted) > 0 {
			corrupted[0] ^= 0xFF
		} else {
			corrupted = []byte{0xFF}
		}
		return corrupted, dec, fmt.Errorf("%w: %s", ErrChaosPayloadCorrupted, dec.Reason)
	}
	if dec.HTTPStatus >= 400 {
		return nil, dec, fmt.Errorf("%w: %s", ErrChaosInjectedFault, dec.Reason)
	}
	return payload, dec, nil
}

func firstChaosHeader(h http.Header, canonicalKey string) string {
	if vals := h[canonicalKey]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// HTTPMiddleware wraps an http.Handler with programmable fault injection (partitions, packet loss, latency, clock skew, and HTTP status faults).
func (ce *ChaosEngine) HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ce.hasActiveFaults.Load() {
			next.ServeHTTP(w, r)
			return
		}
		// Never block the chaos control plane itself so operators can heal partitions over HTTP!
		if strings.HasPrefix(r.URL.Path, "/chaos/") || strings.HasPrefix(r.URL.Path, "/_rawgo/") {
			next.ServeHTTP(w, r)
			return
		}
		srcNode := strings.TrimSpace(firstChaosHeader(r.Header, "X-Rawgo-Source-Node"))
		dstNode := strings.TrimSpace(firstChaosHeader(r.Header, "X-Rawgo-Target-Node"))
		dec := ce.Evaluate(r.Context(), ChaosProbe{
			Protocol:   "http",
			SourceNode: srcNode,
			TargetNode: dstNode,
			Route:      r.URL.Path,
		})
		if dec.ClockSkew != 0 {
			w.Header().Set("X-RawGo-Chaos-Clock-Skew", dec.ClockSkew.String())
			w.Header().Set("X-RawGo-Chaos-Simulated-Time", dec.SimulatedTime.Format(time.RFC3339Nano))
		}
		if dec.Delay > 0 {
			w.Header().Set("X-RawGo-Chaos-Delay", dec.Delay.String())
		}
		if dec.Partitioned || dec.PacketDropped || dec.HTTPStatus >= 400 {
			status := dec.HTTPStatus
			if status == 0 {
				status = http.StatusServiceUnavailable
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-RawGo-Chaos-Fault", string(dec.FaultType))
			w.Header().Set("X-RawGo-Chaos-Rule", dec.RuleID)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"ok":false,"chaos_fault":%q,"rule_id":%q,"reason":%q}`, dec.FaultType, dec.RuleID, dec.Reason)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Events returns a snapshot of triggered ChaosEvents.
func (ce *ChaosEngine) Events() []ChaosEvent {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	cp := make([]ChaosEvent, len(ce.events))
	copy(cp, ce.events)
	return cp
}

// Stats returns a summary map of the ChaosEngine state.
func (ce *ChaosEngine) Stats() map[string]any {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	links := make([]string, 0, len(ce.partitionLinks))
	for k := range ce.partitionLinks {
		links = append(links, k)
	}
	sort.Strings(links)
	isolated := make([]string, 0, len(ce.isolatedNodes))
	for k := range ce.isolatedNodes {
		isolated = append(isolated, k)
	}
	sort.Strings(isolated)
	skews := make(map[string]string, len(ce.nodeClockSkews))
	for k, v := range ce.nodeClockSkews {
		skews[k] = v.String()
	}
	return map[string]any{
		"seed":             ce.seed,
		"schedule_steps":   ce.stepCount,
		"rule_count":       len(ce.rules),
		"isolated_nodes":   isolated,
		"partition_links":  links,
		"node_clock_skews": skews,
		"events_recorded":  len(ce.events),
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if clean := strings.TrimSpace(v); clean != "" {
			return clean
		}
	}
	return ""
}
