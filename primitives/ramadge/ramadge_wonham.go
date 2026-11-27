package ramadge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

//Verdict constants for Ramadge-Wonham Supervisory Discrete-Event Control synthesis.
const (
	VerdictCertifiedSupremalSupervisor = "CERTIFIED_SUPREMAL_CONTROLLABLE_SUPERVISOR"
	VerdictWarnRestrictedTrim          = "WARN_RESTRICTED_NONBLOCKING_TRIM"
	VerdictBlockedUncontrollableReach  = "BLOCKED_UNCONTROLLABLE_BAD_REACH"
)

// PlantTransition defines one discrete-event transition delta(FromState, Event) = ToState.
type PlantTransition struct {
	FromState    string `json:"from_state"`
	Event        string `json:"event"`
	ToState      string `json:"to_state"`
	Controllable bool   `json:"controllable"`
}

// PlantSpec specifies a discrete-event plant DFA G = (Q, Sigma_c U Sigma_uc, delta, q0, Qm, Qbad).
type PlantSpec struct {
	WorkflowName string            `json:"workflow_name"`
	Preset       string            `json:"preset"`
	InitialState string            `json:"initial_state"`
	States       []string          `json:"states"`
	MarkedStates []string          `json:"marked_states"`
	BadStates    []string          `json:"bad_states"`
	Transitions  []PlantTransition `json:"transitions"`
}

// DisabledTransitionAudit records a controllable rollout action disabled by supervisor S
// or an uncontrollable hazard edge discovered during fixed-point pruning.
type DisabledTransitionAudit struct {
	FromState    string `json:"from_state"`
	Event        string `json:"event"`
	ToState      string `json:"to_state"`
	Controllable bool   `json:"controllable"`
	Action       string `json:"action"` // "ENABLED", "DISABLED_BY_SUPERVISOR", "UNCONTROLLABLE_HAZARD"
	Reason       string `json:"reason"`
}

// StateDisposition records how each plant state behaved in sup C(K, G).
type StateDisposition struct {
	State  string `json:"state"`
	Marked bool   `json:"marked"`
	Bad    bool   `json:"bad"`
	Status string `json:"status"` // "SUPREMAL_SAFE", "PRUNED_FORBIDDEN", "PRUNED_UNCONTROLLABLE_PRE", "PRUNED_NONBLOCKING_TRIM"
}

// SupervisorReport captures the synthesized supremal controllable & nonblocking sublanguage sup C(K, G).
type SupervisorReport struct {
	ProofID                 string                    `json:"proof_id"`
	WorkflowName            string                    `json:"workflow_name"`
	Preset                  string                    `json:"preset"`
	PlantStatesCount        int                       `json:"plant_states_count"`
	PlantTransitionsCount   int                       `json:"plant_transitions_count"`
	ControllableEventsCount int                       `json:"controllable_events_count"`
	UncontrollableCount     int                       `json:"uncontrollable_events_count"`
	FixedPointIterations    int                       `json:"fixed_point_iterations"`
	SupremalSafeStatesCount int                       `json:"supremal_safe_states_count"`
	DisabledControllableCnt int                       `json:"disabled_controllable_count"`
	BlockingTrimmedCount    int                       `json:"blocking_trimmed_count"`
	UncontrollablePrunedCnt int                       `json:"uncontrollable_pruned_count"`
	InitialStateSurvives    bool                      `json:"initial_state_survives"`
	NonblockingVerified     bool                      `json:"nonblocking_verified"`
	ControllableVerified    bool                      `json:"controllable_verified"`
	SafetyScorePct          int                       `json:"safety_score_pct"`
	WitnessCascadePath      string                    `json:"witness_cascade_path,omitempty"`
	Diagnostic              string                    `json:"diagnostic"`
	TransitionAudits        []DisabledTransitionAudit `json:"transition_audits"`
	StateDispositions       []StateDisposition        `json:"state_dispositions"`
	Verdict                 string                    `json:"verdict"`
	GateAllowed             bool                      `json:"gate_allowed"`
	ProofDigestSHA256       string                    `json:"proof_digest_sha256"`
}

// PresetPlantSpec returns deterministic canary rollout discrete-event plants for Wave 27.
func PresetPlantSpec(preset, workflowName string) PlantSpec {
	name := strings.TrimSpace(workflowName)
	if name == "" {
		name = "canary-rollout-supervisor-v31"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "nonblocking_trim_restricted_supervisor":
		return PlantSpec{
			WorkflowName: name,
			Preset:       p,
			InitialState: "IDLE",
			States: []string{
				"IDLE",
				"STAGE_CANARY",
				"DRAIN_HEALTHY",
				"PROMOTED_STEADY",
				"QUARANTINE_LOCK",
				"ORPHAN_DRAIN_LOOP",
				"RISKY_FAST_PROMOTE",
				"REPLICA_LAG_FAULT",
				"CASCADE_OUTAGE",
			},
			MarkedStates: []string{"IDLE", "PROMOTED_STEADY"},
			BadStates:    []string{"CASCADE_OUTAGE"},
			Transitions: []PlantTransition{
				{FromState: "IDLE", Event: "start_canary", ToState: "STAGE_CANARY", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "drain_conns", ToState: "DRAIN_HEALTHY", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "abort_rollback", ToState: "IDLE", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "enter_quarantine_lock", ToState: "QUARANTINE_LOCK", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "fast_promote_skip_drain", ToState: "RISKY_FAST_PROMOTE", Controllable: true},
				{FromState: "DRAIN_HEALTHY", Event: "promote_canary", ToState: "PROMOTED_STEADY", Controllable: true},
				{FromState: "DRAIN_HEALTHY", Event: "abort_rollback", ToState: "IDLE", Controllable: true},
				{FromState: "QUARANTINE_LOCK", Event: "retry_orphan_drain", ToState: "ORPHAN_DRAIN_LOOP", Controllable: false},
				{FromState: "ORPHAN_DRAIN_LOOP", Event: "spin_wait_tick", ToState: "ORPHAN_DRAIN_LOOP", Controllable: false},
				{FromState: "RISKY_FAST_PROMOTE", Event: "lag_spike", ToState: "REPLICA_LAG_FAULT", Controllable: false},
				{FromState: "REPLICA_LAG_FAULT", Event: "cascade_trip", ToState: "CASCADE_OUTAGE", Controllable: false},
			},
		}
	case "uncontrollable_cascade_unpreventable":
		return PlantSpec{
			WorkflowName: name,
			Preset:       p,
			InitialState: "IDLE",
			States: []string{
				"IDLE",
				"STAGE_CANARY",
				"DRAIN_HEALTHY",
				"PROMOTED_STEADY",
				"REPLICA_LAG_FAULT",
				"CASCADE_OUTAGE",
			},
			MarkedStates: []string{"IDLE", "PROMOTED_STEADY"},
			BadStates:    []string{"CASCADE_OUTAGE"},
			Transitions: []PlantTransition{
				{FromState: "IDLE", Event: "start_canary", ToState: "STAGE_CANARY", Controllable: true},
				{FromState: "IDLE", Event: "brownout_surge", ToState: "REPLICA_LAG_FAULT", Controllable: false},
				{FromState: "STAGE_CANARY", Event: "drain_conns", ToState: "DRAIN_HEALTHY", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "abort_rollback", ToState: "IDLE", Controllable: true},
				{FromState: "DRAIN_HEALTHY", Event: "promote_canary", ToState: "PROMOTED_STEADY", Controllable: true},
				{FromState: "REPLICA_LAG_FAULT", Event: "cascade_trip", ToState: "CASCADE_OUTAGE", Controllable: false},
			},
		}
	default:
		return PlantSpec{
			WorkflowName: name,
			Preset:       "certified_controllable_canary_supervisor",
			InitialState: "IDLE",
			States: []string{
				"IDLE",
				"STAGE_CANARY",
				"DRAIN_HEALTHY",
				"PROMOTED_STEADY",
				"RISKY_FAST_PROMOTE",
				"REPLICA_LAG_FAULT",
				"CASCADE_OUTAGE",
			},
			MarkedStates: []string{"IDLE", "PROMOTED_STEADY"},
			BadStates:    []string{"CASCADE_OUTAGE"},
			Transitions: []PlantTransition{
				{FromState: "IDLE", Event: "start_canary", ToState: "STAGE_CANARY", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "drain_conns", ToState: "DRAIN_HEALTHY", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "abort_rollback", ToState: "IDLE", Controllable: true},
				{FromState: "STAGE_CANARY", Event: "fast_promote_skip_drain", ToState: "RISKY_FAST_PROMOTE", Controllable: true},
				{FromState: "DRAIN_HEALTHY", Event: "promote_canary", ToState: "PROMOTED_STEADY", Controllable: true},
				{FromState: "DRAIN_HEALTHY", Event: "abort_rollback", ToState: "IDLE", Controllable: true},
				{FromState: "RISKY_FAST_PROMOTE", Event: "lag_spike", ToState: "REPLICA_LAG_FAULT", Controllable: false},
				{FromState: "REPLICA_LAG_FAULT", Event: "cascade_trip", ToState: "CASCADE_OUTAGE", Controllable: false},
			},
		}
	}
}

// SynthesizeSupremalSupervisor computes the Ramadge-Wonham supremal controllable & nonblocking
// sublanguage sup C(K, G) via greatest fixed-point iteration.
func SynthesizeSupremalSupervisor(spec PlantSpec) (*SupervisorReport, error) {
	if len(spec.States) == 0 {
		return nil, errors.New("ramadge: States must be non-empty")
	}
	initState := strings.TrimSpace(spec.InitialState)
	if initState == "" {
		return nil, errors.New("ramadge: InitialState is required")
	}

	stateSet := make(map[string]bool, len(spec.States))
	orderedStates := make([]string, 0, len(spec.States))
	for _, s := range spec.States {
		clean := strings.TrimSpace(s)
		if clean != "" && !stateSet[clean] {
			stateSet[clean] = true
			orderedStates = append(orderedStates, clean)
		}
	}
	if !stateSet[initState] {
		return nil, fmt.Errorf("ramadge: InitialState %q not in States", initState)
	}

	markedSet := make(map[string]bool, len(spec.MarkedStates))
	for _, m := range spec.MarkedStates {
		if clean := strings.TrimSpace(m); stateSet[clean] {
			markedSet[clean] = true
		}
	}
	badSet := make(map[string]bool, len(spec.BadStates))
	for _, b := range spec.BadStates {
		if clean := strings.TrimSpace(b); stateSet[clean] {
			badSet[clean] = true
		}
	}

	ctrlEvents := make(map[string]bool)
	unctrlEvents := make(map[string]bool)
	transitions := make([]PlantTransition, 0, len(spec.Transitions))
	for _, tr := range spec.Transitions {
		u := strings.TrimSpace(tr.FromState)
		v := strings.TrimSpace(tr.ToState)
		ev := strings.TrimSpace(tr.Event)
		if u == "" || v == "" || ev == "" {
			continue
		}
		if !stateSet[u] || !stateSet[v] {
			return nil, fmt.Errorf("ramadge: transition %s -[%s]-> %s references unknown state", u, ev, v)
		}
		transitions = append(transitions, PlantTransition{
			FromState:    u,
			Event:        ev,
			ToState:      v,
			Controllable: tr.Controllable,
		})
		if tr.Controllable {
			ctrlEvents[ev] = true
		} else {
			unctrlEvents[ev] = true
		}
	}

	// Track why each pruned state was evicted for auditability.
	// Step 0: Evict forbidden states Q_bad and their backward uncontrollable attractor Attr_uc(Q_bad) first,
	// separating safety/controllability evictions from genuine nonblocking livelock/deadlock trims.
	badUnctrlPre := computeUncontrollableBadAttractor(orderedStates, badSet, transitions)
	pruneReason := make(map[string]string, len(orderedStates))
	active := make(map[string]bool, len(orderedStates))
	unctrlPrunedTotal := 0
	for _, s := range orderedStates {
		if badSet[s] {
			pruneReason[s] = "PRUNED_FORBIDDEN"
		} else if badUnctrlPre[s] {
			pruneReason[s] = "PRUNED_UNCONTROLLABLE_PRE"
			unctrlPrunedTotal++
		} else {
			active[s] = true
		}
	}

	blockingTrimmedTotal := 0
	iters := 0

	for {
		iters++
		prevCount := len(active)

		// Step 1: Forward reachability from q0 inside active.
		reach := make(map[string]bool, len(active))
		if active[initState] {
			queue := []string{initState}
			reach[initState] = true
			for len(queue) > 0 {
				cur := queue[0]
				queue = queue[1:]
				for _, tr := range transitions {
					if tr.FromState == cur && active[tr.ToState] && !reach[tr.ToState] {
						reach[tr.ToState] = true
						queue = append(queue, tr.ToState)
					}
				}
			}
		}

		// Step 2: Co-accessibility (backward reachability from Qm intersect reach).
		coReach := make(map[string]bool, len(reach))
		bQueue := make([]string, 0, len(markedSet))
		for s := range reach {
			if markedSet[s] {
				coReach[s] = true
				bQueue = append(bQueue, s)
			}
		}
		for len(bQueue) > 0 {
			cur := bQueue[0]
			bQueue = bQueue[1:]
			for _, tr := range transitions {
				if tr.ToState == cur && reach[tr.FromState] && !coReach[tr.FromState] {
					coReach[tr.FromState] = true
					bQueue = append(bQueue, tr.FromState)
				}
			}
		}

		for s := range active {
			if !coReach[s] {
				if reach[s] {
					if pruneReason[s] == "" {
						pruneReason[s] = "PRUNED_NONBLOCKING_TRIM"
						blockingTrimmedTotal++
					}
				} else if pruneReason[s] == "" {
					pruneReason[s] = "PRUNED_NONBLOCKING_TRIM"
				}
			}
		}

		// Step 3: Backward uncontrollable closure (for uncontrollable escapes into newly trimmed blocking states).
		nextActive := make(map[string]bool, len(coReach))
		for s := range coReach {
			nextActive[s] = true
		}
		changedUnctrl := true
		for changedUnctrl {
			changedUnctrl = false
			for _, tr := range transitions {
				if !tr.Controllable && nextActive[tr.FromState] && !nextActive[tr.ToState] {
					delete(nextActive, tr.FromState)
					pruneReason[tr.FromState] = "PRUNED_UNCONTROLLABLE_PRE"
					unctrlPrunedTotal++
					changedUnctrl = true
				}
			}
		}

		active = nextActive
		if len(active) == prevCount {
			break
		}
	}

	// Build deterministic state dispositions and transition audits.
	dispositions := make([]StateDisposition, 0, len(orderedStates))
	for _, s := range orderedStates {
		status := "SUPREMAL_SAFE"
		if !active[s] {
			status = pruneReason[s]
			if status == "" {
				status = "PRUNED_NONBLOCKING_TRIM"
			}
		}
		dispositions = append(dispositions, StateDisposition{
			State:  s,
			Marked: markedSet[s],
			Bad:    badSet[s],
			Status: status,
		})
	}

	audits := make([]DisabledTransitionAudit, 0, len(transitions))
	disabledCtrlCount := 0
	for _, tr := range transitions {
		if active[tr.FromState] && active[tr.ToState] {
			audits = append(audits, DisabledTransitionAudit{
				FromState:    tr.FromState,
				Event:        tr.Event,
				ToState:      tr.ToState,
				Controllable: tr.Controllable,
				Action:       "ENABLED",
				Reason:       "target remains inside supremal controllable & nonblocking core",
			})
		} else if active[tr.FromState] && !active[tr.ToState] && tr.Controllable {
			disabledCtrlCount++
			reason := "preventive disablement blocks uncontrollable cascade into forbidden state"
			if pruneReason[tr.ToState] == "PRUNED_NONBLOCKING_TRIM" {
				reason = "preventive disablement avoids non-coaccessible livelock/deadlock branch"
			}
			audits = append(audits, DisabledTransitionAudit{
				FromState:    tr.FromState,
				Event:        tr.Event,
				ToState:      tr.ToState,
				Controllable: true,
				Action:       "DISABLED_BY_SUPERVISOR",
				Reason:       reason,
			})
		} else if !tr.Controllable && !active[tr.ToState] {
			audits = append(audits, DisabledTransitionAudit{
				FromState:    tr.FromState,
				Event:        tr.Event,
				ToState:      tr.ToState,
				Controllable: false,
				Action:       "UNCONTROLLABLE_HAZARD",
				Reason:       "uncontrollable plant fault propagates backward into predecessor eviction",
			})
		} else {
			audits = append(audits, DisabledTransitionAudit{
				FromState:    tr.FromState,
				Event:        tr.Event,
				ToState:      tr.ToState,
				Controllable: tr.Controllable,
				Action:       "PRUNED_SUBGRAPH",
				Reason:       "origin state outside supremal supervisor sublanguage",
			})
		}
	}

	initSurvives := active[initState]
	ctrlVerified := verifyControllability(active, transitions)
	nonblockingVerified := verifyNonblocking(initState, active, markedSet, transitions)

	witnessCascade := ""
	if !initSurvives {
		witnessCascade = findUncontrollablePathToBad(initState, badSet, transitions)
	}

	var verdict, diag string
	var gateAllowed bool
	var score int

	if !initSurvives || !ctrlVerified || !nonblockingVerified {
		verdict = VerdictBlockedUncontrollableReach
		gateAllowed = false
		score = 0
		diag = fmt.Sprintf("Supremal controllable sublanguage is EMPTY (q0=%s evicted): uncontrollable cascade %s reaches forbidden state without any disableable controllable gate.",
			initState, witnessCascade)
	} else if blockingTrimmedTotal > 0 {
		verdict = VerdictWarnRestrictedTrim
		gateAllowed = true
		score = 82
		diag = fmt.Sprintf("Supervisor restricted %d controllable transition(s) and trimmed %d blocking livelock/deadlock state(s) to preserve nonblocking co-accessibility across %d safe states.",
			disabledCtrlCount, blockingTrimmedTotal, len(active))
	} else {
		verdict = VerdictCertifiedSupremalSupervisor
		gateAllowed = true
		score = 100
		diag = fmt.Sprintf("Certified supremal controllable & nonblocking supervisor sup C(K,G): %d safe states preserved, %d hazardous controllable transition(s) disabled in %d fixed-point iterations.",
			len(active), disabledCtrlCount, iters)
	}

	wfName := strings.TrimSpace(spec.WorkflowName)
	if wfName == "" {
		wfName = "canary-rollout-supervisor-v31"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digest := computeSupervisorDigest(wfName, preset, verdict, dispositions, audits, iters)
	return &SupervisorReport{
		ProofID:                 "rw_" + digest[:12],
		WorkflowName:            wfName,
		Preset:                  preset,
		PlantStatesCount:        len(orderedStates),
		PlantTransitionsCount:   len(transitions),
		ControllableEventsCount: len(ctrlEvents),
		UncontrollableCount:     len(unctrlEvents),
		FixedPointIterations:    iters,
		SupremalSafeStatesCount: len(active),
		DisabledControllableCnt: disabledCtrlCount,
		BlockingTrimmedCount:    blockingTrimmedTotal,
		UncontrollablePrunedCnt: unctrlPrunedTotal,
		InitialStateSurvives:    initSurvives,
		NonblockingVerified:     nonblockingVerified,
		ControllableVerified:    ctrlVerified,
		SafetyScorePct:          score,
		WitnessCascadePath:      witnessCascade,
		Diagnostic:              diag,
		TransitionAudits:        audits,
		StateDispositions:       dispositions,
		Verdict:                 verdict,
		GateAllowed:             gateAllowed,
		ProofDigestSHA256:       digest,
	}, nil
}

func computeUncontrollableBadAttractor(states []string, badSet map[string]bool, transitions []PlantTransition) map[string]bool {
	attr := make(map[string]bool, len(states))
	for s := range badSet {
		attr[s] = true
	}
	changed := true
	for changed {
		changed = false
		for _, tr := range transitions {
			if !tr.Controllable && attr[tr.ToState] && !attr[tr.FromState] {
				attr[tr.FromState] = true
				changed = true
			}
		}
	}
	return attr
}

func verifyControllability(active map[string]bool, transitions []PlantTransition) bool {
	for _, tr := range transitions {
		if !tr.Controllable && active[tr.FromState] && !active[tr.ToState] {
			return false
		}
	}
	return true
}

func verifyNonblocking(initState string, active, markedSet map[string]bool, transitions []PlantTransition) bool {
	if !active[initState] {
		return false
	}
	// Every reachable state in active must be able to reach at least one marked state in active.
	coReach := make(map[string]bool, len(active))
	q := make([]string, 0, len(markedSet))
	for s := range active {
		if markedSet[s] {
			coReach[s] = true
			q = append(q, s)
		}
	}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for _, tr := range transitions {
			if tr.ToState == cur && active[tr.FromState] && !coReach[tr.FromState] {
				coReach[tr.FromState] = true
				q = append(q, tr.FromState)
			}
		}
	}
	for s := range active {
		if !coReach[s] {
			return false
		}
	}
	return true
}

func findUncontrollablePathToBad(start string, badSet map[string]bool, transitions []PlantTransition) string {
	type node struct {
		state string
		path  string
	}
	visited := map[string]bool{start: true}
	q := []node{{state: start, path: start}}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if badSet[cur.state] {
			return cur.path
		}
		for _, tr := range transitions {
			if tr.FromState == cur.state && !tr.Controllable && !visited[tr.ToState] {
				visited[tr.ToState] = true
				q = append(q, node{
					state: tr.ToState,
					path:  cur.path + " -[" + tr.Event + " (uc)]-> " + tr.ToState,
				})
			}
		}
	}
	return start + " -> (empty co-accessible core)"
}

func computeSupervisorDigest(wfName, preset, verdict string, disp []StateDisposition, audits []DisabledTransitionAudit, iters int) string {
	parts := make([]string, 0, len(disp)+len(audits)+4)
	parts = append(parts, fmt.Sprintf("wf=%s|preset=%s|verdict=%s|iters=%d", wfName, preset, verdict, iters))
	sortedDisp := make([]string, len(disp))
	for i, d := range disp {
		sortedDisp[i] = fmt.Sprintf("S:%s:%s:m=%v:b=%v", d.State, d.Status, d.Marked, d.Bad)
	}
	sort.Strings(sortedDisp)
	parts = append(parts, sortedDisp...)
	for _, a := range audits {
		parts = append(parts, fmt.Sprintf("T:%s->%s:%s:%s", a.FromState, a.ToState, a.Event, a.Action))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
