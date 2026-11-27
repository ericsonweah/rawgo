package test

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// HistoryOp represents a single concurrent operation interval [InvokeTime, CompleteTime]
// recorded during a Jepsen/Knossos/Elle-style distributed consistency test.
type HistoryOp struct {
	ID           int    `json:"id"`
	ClientID     string `json:"client_id,omitempty"`
	NodeID       string `json:"node_id,omitempty"`
	OpType       string `json:"op_type"` // "read", "write", "cas", "add"
	Input        any    `json:"input,omitempty"`
	Expected     any    `json:"expected,omitempty"` // Used by CAS (compare-and-swap expected old value)
	Output       any    `json:"output,omitempty"`
	InvokeTime   int64  `json:"invoke_time"`
	CompleteTime int64  `json:"complete_time"` // Use math.MaxInt64 for indeterminate/crashed ops
	Indeterminate bool  `json:"indeterminate,omitempty"`
}

// StateModel defines the sequential specification against which a concurrent history is checked for linearizability.
type StateModel interface {
	// Init returns the initial abstract state of the sequential specification.
	Init() any
	// Step attempts to transition from state given (op, Next) and returns (nextState, valid).
	Step(state any, op HistoryOp) (any, bool)
	// Describe returns a canonical string representation of state for memoization and witness traces.
	Describe(state any) string
}

// LinearizabilityResult reports the outcome of a Wing & Gong / Knossos linearizability check.
type LinearizabilityResult struct {
	Linearizable           bool     `json:"linearizable"`
	LinearizationOrder     []int    `json:"linearization_order,omitempty"`
	WitnessTrace           []string `json:"witness_trace,omitempty"`
	StatesExplored         int      `json:"states_explored"`
	ViolationOpID          int      `json:"violation_op_id,omitempty"`
	ViolationReason        string   `json:"violation_reason,omitempty"`
	ConcurrentOpsAtFailure []int    `json:"concurrent_ops_at_failure,omitempty"`
}

// CheckLinearizability performs a Wing & Gong / Knossos backtracking search with state memoization
// to verify whether the concurrent history ops is linearizable with respect to model.
//
// Two operations A and B are constrained by real-time precedence (A < B) iff A.CompleteTime < B.InvokeTime.
// If A and B overlap in time, they may be linearized in either order.
func CheckLinearizability(ops []HistoryOp, model StateModel) LinearizabilityResult {
	n := len(ops)
	if n == 0 {
		return LinearizabilityResult{
			Linearizable:       true,
			LinearizationOrder: []int{},
			WitnessTrace:       []string{},
		}
	}
	if model == nil {
		model = RegisterModel(nil)
	}

	// Copy and normalize operation indices
	items := make([]HistoryOp, n)
	for i, op := range ops {
		cp := op
		if cp.ID == 0 {
			cp.ID = i + 1
		}
		if cp.Indeterminate && cp.CompleteTime <= cp.InvokeTime {
			cp.CompleteTime = math.MaxInt64
		}
		items[i] = cp
	}

	// Sort deterministically by InvokeTime, then CompleteTime, then ID
	sort.Slice(items, func(i, j int) bool {
		if items[i].InvokeTime != items[j].InvokeTime {
			return items[i].InvokeTime < items[j].InvokeTime
		}
		if items[i].CompleteTime != items[j].CompleteTime {
			return items[i].CompleteTime < items[j].CompleteTime
		}
		return items[i].ID < items[j].ID
	})

	used := make([]bool, n)
	order := make([]int, 0, n)
	trace := make([]string, 0, n)
	visited := make(map[string]bool)
	statesExplored := 0

	var furthestDepth int
	var failureOp HistoryOp
	var failureStateDesc string
	var failureCandidates []int

	// An unpicked operation i is minimal (eligible to be linearized next) iff there is no
	// unpicked operation j whose CompleteTime < items[i].InvokeTime.
	eligibleOps := func() []int {
		minComplete := int64(math.MaxInt64)
		for i := 0; i < n; i++ {
			if !used[i] && items[i].CompleteTime < minComplete {
				minComplete = items[i].CompleteTime
			}
		}
		var cands []int
		for i := 0; i < n; i++ {
			if !used[i] && items[i].InvokeTime <= minComplete {
				cands = append(cands, i)
			}
		}
		return cands
	}

	maskFingerprint := func(stateDesc string) string {
		var sb strings.Builder
		for i := 0; i < n; i++ {
			if used[i] {
				sb.WriteByte('1')
			} else {
				sb.WriteByte('0')
			}
		}
		sb.WriteByte('|')
		sb.WriteString(stateDesc)
		return sb.String()
	}

	var search func(depth int, state any) bool
	search = func(depth int, state any) bool {
		if depth == n {
			return true
		}
		sDesc := model.Describe(state)
		fp := maskFingerprint(sDesc)
		if visited[fp] {
			return false
		}
		visited[fp] = true
		statesExplored++

		cands := eligibleOps()
		for _, idx := range cands {
			op := items[idx]
			nextState, ok := model.Step(state, op)
			if ok {
				used[idx] = true
				order = append(order, op.ID)
				trace = append(trace, fmt.Sprintf("op#%d(%s in=%v out=%v) -> %s",
					op.ID, op.OpType, op.Input, op.Output, model.Describe(nextState)))
				if search(depth+1, nextState) {
					return true
				}
				trace = trace[:len(trace)-1]
				order = order[:len(order)-1]
				used[idx] = false
			} else if depth >= furthestDepth {
				furthestDepth = depth
				failureOp = op
				failureStateDesc = sDesc
				failureCandidates = make([]int, 0, len(cands))
				for _, cIdx := range cands {
					failureCandidates = append(failureCandidates, items[cIdx].ID)
				}
			}
		}
		return false
	}

	ok := search(0, model.Init())
	if ok {
		return LinearizabilityResult{
			Linearizable:       true,
			LinearizationOrder: order,
			WitnessTrace:       trace,
			StatesExplored:     statesExplored,
		}
	}

	reason := fmt.Sprintf("operation #%d (%s input=%v output=%v) cannot linearize from model state %s",
		failureOp.ID, failureOp.OpType, failureOp.Input, failureOp.Output, failureStateDesc)
	return LinearizabilityResult{
		Linearizable:           false,
		StatesExplored:         statesExplored,
		ViolationOpID:          failureOp.ID,
		ViolationReason:        reason,
		ConcurrentOpsAtFailure: failureCandidates,
	}
}

// =============================================================================
// Built-In Sequential Specifications: Register, CASRegister, Set
// =============================================================================

type registerModel struct {
	initial any
}

// RegisterModel returns a sequential atomic Read/Write register specification for CheckLinearizability.
func RegisterModel(initial any) StateModel {
	return &registerModel{initial: initial}
}

func (m *registerModel) Init() any { return m.initial }

func (m *registerModel) Step(state any, op HistoryOp) (any, bool) {
	switch strings.ToLower(strings.TrimSpace(op.OpType)) {
	case "write", "put", "set":
		return op.Input, true
	case "read", "get":
		return state, fmt.Sprint(state) == fmt.Sprint(op.Output)
	default:
		return state, false
	}
}

func (m *registerModel) Describe(state any) string {
	return fmt.Sprintf("reg(%v)", state)
}

type casRegisterModel struct {
	initial any
}

// CASRegisterModel returns a sequential atomic Read/Write/Compare-And-Swap register specification.
func CASRegisterModel(initial any) StateModel {
	return &casRegisterModel{initial: initial}
}

func (m *casRegisterModel) Init() any { return m.initial }

func (m *casRegisterModel) Step(state any, op HistoryOp) (any, bool) {
	switch strings.ToLower(strings.TrimSpace(op.OpType)) {
	case "write", "put":
		return op.Input, true
	case "read", "get":
		return state, fmt.Sprint(state) == fmt.Sprint(op.Output)
	case "cas", "compare_and_swap":
		curMatch := fmt.Sprint(state) == fmt.Sprint(op.Expected)
		outBool, _ := op.Output.(bool)
		if curMatch && outBool {
			return op.Input, true
		}
		if !curMatch && !outBool {
			return state, true
		}
		return state, false
	default:
		return state, false
	}
}

func (m *casRegisterModel) Describe(state any) string {
	return fmt.Sprintf("cas_reg(%v)", state)
}

type setModel struct{}

// SetModel returns a sequential monotonic Set specification supporting "add" and "read" operations.
func SetModel() StateModel {
	return &setModel{}
}

func (m *setModel) Init() any { return "" }

func (m *setModel) Step(state any, op HistoryOp) (any, bool) {
	cur := make(map[string]bool)
	if s, ok := state.(string); ok && s != "" {
		for _, elem := range strings.Split(s, ",") {
			cur[elem] = true
		}
	}
	switch strings.ToLower(strings.TrimSpace(op.OpType)) {
	case "add":
		cur[fmt.Sprint(op.Input)] = true
		return canonicalSetString(cur), true
	case "read":
		outMap := make(map[string]bool)
		switch tv := op.Output.(type) {
		case []string:
			for _, e := range tv {
				outMap[e] = true
			}
		case string:
			if tv != "" {
				for _, e := range strings.Split(tv, ",") {
					outMap[strings.TrimSpace(e)] = true
				}
			}
		}
		return canonicalSetString(cur), canonicalSetString(cur) == canonicalSetString(outMap)
	default:
		return state, false
	}
}

func (m *setModel) Describe(state any) string {
	return fmt.Sprintf("set{%v}", state)
}

func canonicalSetString(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// =============================================================================
// Elle-Style Subsystem Invariant Checkers (ReBAC Zookies & Distributed Sagas)
// =============================================================================

// ReBACZookieHistoryEvent records a tuple mutation or permission check with a Zanzibar zookie consistency token.
type ReBACZookieHistoryEvent struct {
	EventID    int    `json:"event_id"`
	Kind       string `json:"kind"` // "write_tuple", "delete_tuple", "check"
	Tuple      string `json:"tuple"`
	Permission string `json:"permission,omitempty"`
	Zookie     uint64 `json:"zookie"`
	MinZookie  uint64 `json:"min_zookie,omitempty"`
	Allowed    bool   `json:"allowed,omitempty"`
}

// ZookieVerificationResult summarizes Zanzibar zookie causal consistency and new-enemy verification.
type ZookieVerificationResult struct {
	Valid      bool     `json:"valid"`
	Events     int      `json:"events"`
	Anomalies  []string `json:"anomalies,omitempty"`
}

// VerifyReBACZookieConsistency verifies Zanzibar zookie monotonicity and new-enemy causal consistency across a history of tuple writes, deletes, and permission checks.
func VerifyReBACZookieConsistency(events []ReBACZookieHistoryEvent) ZookieVerificationResult {
	var anomalies []string
	var lastWriteZookie uint64

	// Track latest zookie at which each tuple was granted or revoked
	grantedAt := make(map[string]uint64)
	revokedAt := make(map[string]uint64)

	for i, ev := range events {
		id := ev.EventID
		if id == 0 {
			id = i + 1
		}
		switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
		case "write_tuple", "write":
			if ev.Zookie <= lastWriteZookie {
				anomalies = append(anomalies, fmt.Sprintf("event #%d: non-monotonic write zookie %d <= previous %d", id, ev.Zookie, lastWriteZookie))
			}
			lastWriteZookie = ev.Zookie
			grantedAt[ev.Tuple] = ev.Zookie

		case "delete_tuple", "delete":
			if ev.Zookie <= lastWriteZookie {
				anomalies = append(anomalies, fmt.Sprintf("event #%d: non-monotonic delete zookie %d <= previous %d", id, ev.Zookie, lastWriteZookie))
			}
			lastWriteZookie = ev.Zookie
			revokedAt[ev.Tuple] = ev.Zookie

		case "check":
			if ev.MinZookie > 0 && ev.Zookie < ev.MinZookie {
				anomalies = append(anomalies, fmt.Sprintf("event #%d: check evaluated at stale zookie %d < requested MinZookie %d", id, ev.Zookie, ev.MinZookie))
			}
			// New-enemy check: if tuple was revoked at zookie R, and not re-granted after R, any check at MinZookie >= R must NOT allow access!
			if revZ, wasRevoked := revokedAt[ev.Tuple]; wasRevoked {
				grantZ := grantedAt[ev.Tuple]
				if revZ > grantZ && ev.MinZookie >= revZ && ev.Allowed {
					anomalies = append(anomalies, fmt.Sprintf("event #%d: Zanzibar new-enemy violation on %q (allowed=true at MinZookie=%d after revocation zookie=%d)",
						id, ev.Tuple, ev.MinZookie, revZ))
				}
			}
			// Stale-negative check: if tuple was granted at zookie G (and not revoked after G), any check at MinZookie >= G must observe Allowed=true!
			if grantZ, wasGranted := grantedAt[ev.Tuple]; wasGranted {
				revZ := revokedAt[ev.Tuple]
				if grantZ > revZ && ev.MinZookie >= grantZ && !ev.Allowed {
					anomalies = append(anomalies, fmt.Sprintf("event #%d: stale read on %q (allowed=false at MinZookie=%d despite grant zookie=%d)",
						id, ev.Tuple, ev.MinZookie, grantZ))
				}
			}
		}
	}

	return ZookieVerificationResult{
		Valid:     len(anomalies) == 0,
		Events:    len(events),
		Anomalies: anomalies,
	}
}

// SagaStepEvent represents a recorded forward or compensating step in a distributed saga trace.
type SagaStepEvent struct {
	StepIndex      int    `json:"step_index"`
	StepName       string `json:"step_name"`
	Phase          string `json:"phase"`  // "forward" or "compensate"
	Status         string `json:"status"` // "succeeded", "failed", "compensated"
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// SagaTraceRecord represents a complete distributed saga execution history to be verified.
type SagaTraceRecord struct {
	SagaID      string          `json:"saga_id"`
	Status      string          `json:"status"` // "completed", "compensated", "pivot_passed", "failed"
	PivotIndex  int             `json:"pivot_index"`
	PivotPassed bool            `json:"pivot_passed"`
	Events      []SagaStepEvent `json:"events"`
}

// SagaInvariantResult reports whether a set of distributed saga execution traces satisfies all formal saga invariants.
type SagaInvariantResult struct {
	Valid      bool     `json:"valid"`
	SagasChecked int    `json:"sagas_checked"`
	Violations []string `json:"violations,omitempty"`
}

// VerifySagaInvariants verifies three formal invariants across distributed saga traces:
//  1. Point-of-No-Return (Pivot) Invariant: Once PivotPassed is true (or a step >= PivotIndex succeeds when PivotIndex >= 0),
//     no compensating step may ever execute.
//  2. Reverse-Order Compensation Invariant: If a pre-pivot forward step fails, all previously succeeded forward steps
//     must be compensated in exact reverse order (k-1, k-2, ..., 0).
//  3. Step Idempotency Key Uniqueness: No (SagaID, IdempotencyKey) may commit duplicate successful executions.
func VerifySagaInvariants(traces []SagaTraceRecord) SagaInvariantResult {
	var violations []string
	seenIdem := make(map[string]bool)

	for _, tr := range traces {
		var succeededForward []int
		var compensatedOrder []int
		pivotReached := tr.PivotPassed

		for _, ev := range tr.Events {
			if ev.IdempotencyKey != "" && (ev.Status == "succeeded" || ev.Status == "compensated") {
				key := tr.SagaID + "|" + ev.IdempotencyKey
				if seenIdem[key] {
					violations = append(violations, fmt.Sprintf("saga %q: duplicate committed execution for idempotency key %q", tr.SagaID, ev.IdempotencyKey))
				}
				seenIdem[key] = true
			}

			if ev.Phase == "forward" && ev.Status == "succeeded" {
				succeededForward = append(succeededForward, ev.StepIndex)
				if tr.PivotIndex >= 0 && ev.StepIndex >= tr.PivotIndex {
					pivotReached = true
				}
			}
			if ev.Phase == "compensate" {
				if pivotReached {
					violations = append(violations, fmt.Sprintf("saga %q: point-of-no-return violation — compensated step %d (%s) after pivot was passed",
						tr.SagaID, ev.StepIndex, ev.StepName))
				}
				compensatedOrder = append(compensatedOrder, ev.StepIndex)
			}
		}

		if tr.Status == "compensated" {
			// Verify exact reverse order of succeededForward
			if len(compensatedOrder) != len(succeededForward) {
				violations = append(violations, fmt.Sprintf("saga %q: incomplete compensation (succeeded forward=%v, compensated=%v)",
					tr.SagaID, succeededForward, compensatedOrder))
			} else {
				for i := 0; i < len(succeededForward); i++ {
					expectedIdx := succeededForward[len(succeededForward)-1-i]
					if compensatedOrder[i] != expectedIdx {
						violations = append(violations, fmt.Sprintf("saga %q: out-of-order compensation at pos %d (expected step %d, got %d)",
							tr.SagaID, i, expectedIdx, compensatedOrder[i]))
					}
				}
			}
		}
	}

	return SagaInvariantResult{
		Valid:        len(violations) == 0,
		SagasChecked: len(traces),
		Violations:   violations,
	}
}
