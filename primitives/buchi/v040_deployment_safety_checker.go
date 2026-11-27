package buchi

import (
	"fmt"
	"strings"
	"time"
)

// ReleaseCutoverSpec parameterizes a pre-cutover deployment topology for Kripke synthesis and LTL model checking.
type ReleaseCutoverSpec struct {
	CheckID              string `json:"check_id,omitempty"`
	ReleaseName          string `json:"release_name"`
	Preset               string `json:"preset,omitempty"` // "safe_fenced_canary", "unauthenticated_public_route", "unfenced_dual_leader", "unbounded_retry_starvation"
	RequireAuthGate      bool   `json:"require_auth_gate"`
	RequireEpochFencing  bool   `json:"require_epoch_fencing"`
	BoundedRetryRollback bool   `json:"bounded_retry_rollback"`
	MaxCanaryRetries     int    `json:"max_canary_retries,omitempty"`
}

// NormalizeReleaseCutoverSpec applies named preset defaults while preserving explicit custom flags when Preset == "custom".
func NormalizeReleaseCutoverSpec(spec ReleaseCutoverSpec) ReleaseCutoverSpec {
	out := spec
	if strings.TrimSpace(out.ReleaseName) == "" {
		out.ReleaseName = "release-v20-canary"
	}
	preset := strings.ToLower(strings.TrimSpace(out.Preset))
	switch preset {
	case "", "safe", "safe_fenced_canary":
		out.Preset = "safe_fenced_canary"
		out.RequireAuthGate = true
		out.RequireEpochFencing = true
		out.BoundedRetryRollback = true
	case "unauthenticated_public_route", "unauth_route":
		out.Preset = "unauthenticated_public_route"
		out.RequireAuthGate = false
		out.RequireEpochFencing = true
		out.BoundedRetryRollback = true
	case "unfenced_dual_leader", "dual_leader", "split_brain":
		out.Preset = "unfenced_dual_leader"
		out.RequireAuthGate = true
		out.RequireEpochFencing = false
		out.BoundedRetryRollback = true
	case "unbounded_retry_starvation", "starvation", "liveness_bug":
		out.Preset = "unbounded_retry_starvation"
		out.RequireAuthGate = true
		out.RequireEpochFencing = true
		out.BoundedRetryRollback = false
	default:
		out.Preset = "custom"
	}
	if out.MaxCanaryRetries <= 0 {
		out.MaxCanaryRetries = 2
	}
	if out.MaxCanaryRetries > 4 {
		out.MaxCanaryRetries = 4
	}
	return out
}

// SynthesizeReleaseCutoverKripke constructs the finite total Kripke state-transition model M = (S, S_0, R, L)
// for a release cutover plan, capturing auth-gate exposure, epoch-fenced leader handoff, and canary retry/rollback finality.
func SynthesizeReleaseCutoverKripke(spec ReleaseCutoverSpec) KripkeModel {
	cfg := NormalizeReleaseCutoverSpec(spec)
	states := []KripkeState{
		{
			ID:      "preflight_staged",
			Initial: true,
			Labels:  []string{"staged", "auth_gate", "old_leader_write"},
		},
		{
			ID:     "canary_boot",
			Labels: []string{"cutover_started", "canary_active", "auth_gate", "old_leader_write"},
		},
		{
			ID:     "epoch_fence_drain",
			Labels: []string{"cutover_started", "fenced_drain", "auth_gate"},
		},
		{
			ID:     "serving_healthy",
			Labels: []string{"serving_healthy", "public_route", "auth_gate", "new_leader_write", "terminal"},
		},
		{
			ID:     "rollback_abort",
			Labels: []string{"cutover_started", "aborting", "auth_gate", "old_leader_write"},
		},
		{
			ID:     "rolled_back",
			Labels: []string{"rolled_back", "public_route", "auth_gate", "old_leader_write", "terminal"},
		},
	}

	transitions := []KripkeTransition{
		{From: "preflight_staged", To: "canary_boot"},
		{From: "serving_healthy", To: "serving_healthy"},
		{From: "rollback_abort", To: "rolled_back"},
		{From: "rolled_back", To: "rolled_back"},
	}

	// 1. Auth-gate routing check: if auth gate is omitted on canary/public ingress, traffic can hit an unauthenticated route.
	if !cfg.RequireAuthGate {
		states = append(states, KripkeState{
			ID:     "unauthenticated_ingress",
			Labels: []string{"cutover_started", "public_route", "new_leader_write"},
		})
		transitions = append(transitions,
			KripkeTransition{From: "canary_boot", To: "unauthenticated_ingress"},
			KripkeTransition{From: "unauthenticated_ingress", To: "serving_healthy"},
			KripkeTransition{From: "unauthenticated_ingress", To: "unauthenticated_ingress"},
		)
	}

	// 2. Epoch-fenced leader handoff check: if epoch fencing is omitted, old and new leaders can write concurrently (split-brain).
	if cfg.RequireEpochFencing {
		transitions = append(transitions,
			KripkeTransition{From: "canary_boot", To: "epoch_fence_drain"},
			KripkeTransition{From: "epoch_fence_drain", To: "serving_healthy"},
			KripkeTransition{From: "epoch_fence_drain", To: "rollback_abort"},
		)
	} else {
		states = append(states, KripkeState{
			ID:     "unfenced_dual_leader",
			Labels: []string{"cutover_started", "public_route", "auth_gate", "old_leader_write", "new_leader_write"},
		})
		transitions = append(transitions,
			KripkeTransition{From: "canary_boot", To: "unfenced_dual_leader"},
			KripkeTransition{From: "unfenced_dual_leader", To: "serving_healthy"},
			KripkeTransition{From: "unfenced_dual_leader", To: "unfenced_dual_leader"},
			KripkeTransition{From: "epoch_fence_drain", To: "serving_healthy"},
		)
	}

	// 3. Canary health-probe retry loop: bounded retries force deterministic rollback_abort; unbounded retries allow starvation!
	if cfg.BoundedRetryRollback {
		prev := "canary_boot"
		for r := 1; r <= cfg.MaxCanaryRetries; r++ {
			stID := fmt.Sprintf("canary_retry_%d", r)
			states = append(states, KripkeState{
				ID:     stID,
				Labels: []string{"cutover_started", "retrying", "auth_gate", "old_leader_write"},
			})
			transitions = append(transitions,
				KripkeTransition{From: prev, To: stID},
				KripkeTransition{From: stID, To: "epoch_fence_drain"},
			)
			prev = stID
		}
		transitions = append(transitions, KripkeTransition{From: prev, To: "rollback_abort"})
	} else {
		states = append(states,
			KripkeState{
				ID:     "canary_retry_1",
				Labels: []string{"cutover_started", "retrying", "auth_gate", "old_leader_write"},
			},
			KripkeState{
				ID:     "canary_backoff_loop",
				Labels: []string{"cutover_started", "retrying", "auth_gate", "old_leader_write"},
			},
		)
		transitions = append(transitions,
			KripkeTransition{From: "canary_boot", To: "canary_retry_1"},
			KripkeTransition{From: "canary_retry_1", To: "canary_backoff_loop"},
			KripkeTransition{From: "canary_backoff_loop", To: "canary_retry_1"},
			KripkeTransition{From: "canary_retry_1", To: "epoch_fence_drain"},
		)
	}

	return KripkeModel{
		States:      states,
		Transitions: transitions,
	}
}

// FormatLassoTrace formats a LassoCounterexample as a human-readable omega-trace:
// "s0 -> s1 -> [c0 -> c1]^omega".
func FormatLassoTrace(lasso *LassoCounterexample) string {
	if lasso == nil || len(lasso.Cycle) == 0 {
		return ""
	}
	cyclePart := "[" + strings.Join(lasso.Cycle, " -> ") + "]^omega"
	if len(lasso.Prefix) == 0 {
		return cyclePart
	}
	return strings.Join(lasso.Prefix, " -> ") + " -> " + cyclePart
}

// DeploymentInvariantResult captures the Büchi automaton and Nested-DFS verification result for a single LTL deployment property.
type DeploymentInvariantResult struct {
	ID                string               `json:"id"`
	Title             string               `json:"title"`
	Kind              string               `json:"kind"` // "safety" or "liveness"
	Formula           string               `json:"formula"`
	NegatedNNF        string               `json:"negated_nnf"`
	Holds             bool                 `json:"holds"`
	NBAStates         int                  `json:"nba_states"`
	NBATransitions    int                  `json:"nba_transitions"`
	BlueStatesVisited int                  `json:"blue_states_visited"`
	RedStatesVisited  int                  `json:"red_states_visited"`
	LassoFormatted    string               `json:"lasso_formatted,omitempty"`
	Counterexample    *LassoCounterexample `json:"counterexample,omitempty"`
}

// DeploymentSafetyCheckReport summarizes full pre-cutover LTL model checking across safety and liveness properties.
type DeploymentSafetyCheckReport struct {
	CheckID               string                      `json:"check_id"`
	ReleaseName           string                      `json:"release_name"`
	Preset                string                      `json:"preset"`
	Spec                  ReleaseCutoverSpec          `json:"spec"`
	AllInvariantsHold     bool                        `json:"all_invariants_hold"`
	GateVerdict           string                      `json:"gate_verdict"` // "APPROVED" or "BLOCKED_COUNTEREXAMPLE"
	ViolatedCount         int                         `json:"violated_count"`
	KripkeStateCount      int                         `json:"kripke_state_count"`
	KripkeTransitionCount int                         `json:"kripke_transition_count"`
	TotalBlueStates       int                         `json:"total_blue_states"`
	TotalRedStates        int                         `json:"total_red_states"`
	FirstViolatedFormula  string                      `json:"first_violated_formula,omitempty"`
	FirstLassoFormatted   string                      `json:"first_lasso_formatted,omitempty"`
	Invariants            []DeploymentInvariantResult `json:"invariants"`
	CheckedAt             time.Time                   `json:"checked_at"`
}

type canonicalInvariantSpec struct {
	id      string
	title   string
	kind    string
	formula string
}

func defaultDeploymentInvariants() []canonicalInvariantSpec {
	return []canonicalInvariantSpec{
		{
			id:      "auth_gate_safety",
			title:   "Authenticated Public Ingress Safety",
			kind:    "safety",
			formula: "G !(public_route && !auth_gate)",
		},
		{
			id:      "fenced_leader_mutex",
			title:   "Epoch-Fenced Single-Leader Write Exclusion",
			kind:    "safety",
			formula: "G !(old_leader_write && new_leader_write)",
		},
		{
			id:      "cutover_liveness_finality",
			title:   "Bounded-Retry Cutover or Rollback Finality",
			kind:    "liveness",
			formula: "G(cutover_started -> F(serving_healthy || rolled_back))",
		},
		{
			id:      "terminal_cutover_mutex",
			title:   "Cutover vs Rollback Terminal Mutual Exclusion",
			kind:    "safety",
			formula: "G !(serving_healthy && rolled_back)",
		},
	}
}

// VerifyDeploymentCutoverSafety synthesizes the release Kripke structure and runs Courcoubetis-Vardi-Wolper-Yannakakis
// two-color Nested DFS across all canonical deployment safety & liveness LTL specifications.
func VerifyDeploymentCutoverSafety(spec ReleaseCutoverSpec) (DeploymentSafetyCheckReport, error) {
	norm := NormalizeReleaseCutoverSpec(spec)
	model := SynthesizeReleaseCutoverKripke(norm)
	specs := defaultDeploymentInvariants()

	now := time.Now().UTC()
	checkID := strings.TrimSpace(norm.CheckID)
	if checkID == "" {
		checkID = fmt.Sprintf("ltl_%d", now.UnixNano())
	}

	results := make([]DeploymentInvariantResult, 0, len(specs))
	allHold := true
	violatedCount := 0
	totalBlue := 0
	totalRed := 0
	firstFormula := ""
	firstLasso := ""

	for _, inv := range specs {
		mc, err := ModelCheckLTL(model, inv.formula)
		if err != nil {
			return DeploymentSafetyCheckReport{}, err
		}
		lassoStr := FormatLassoTrace(mc.Counterexample)
		if !mc.Holds {
			allHold = false
			violatedCount++
			if firstLasso == "" {
				firstFormula = inv.formula
				firstLasso = lassoStr
			}
		}
		totalBlue += mc.BlueStatesVisited
		totalRed += mc.RedStatesVisited
		results = append(results, DeploymentInvariantResult{
			ID:                inv.id,
			Title:             inv.title,
			Kind:              inv.kind,
			Formula:           inv.formula,
			NegatedNNF:        mc.NegatedNNF,
			Holds:             mc.Holds,
			NBAStates:         mc.Automaton.NBAStates,
			NBATransitions:    mc.Automaton.NBATransitions,
			BlueStatesVisited: mc.BlueStatesVisited,
			RedStatesVisited:  mc.RedStatesVisited,
			LassoFormatted:    lassoStr,
			Counterexample:    mc.Counterexample,
		})
	}

	verdict := "APPROVED"
	if !allHold {
		verdict = "BLOCKED_COUNTEREXAMPLE"
	}

	return DeploymentSafetyCheckReport{
		CheckID:               checkID,
		ReleaseName:           norm.ReleaseName,
		Preset:                norm.Preset,
		Spec:                  norm,
		AllInvariantsHold:     allHold,
		GateVerdict:           verdict,
		ViolatedCount:         violatedCount,
		KripkeStateCount:      len(model.States),
		KripkeTransitionCount: len(model.Transitions),
		TotalBlueStates:       totalBlue,
		TotalRedStates:        totalRed,
		FirstViolatedFormula:  firstFormula,
		FirstLassoFormatted:   firstLasso,
		Invariants:            results,
		CheckedAt:             now,
	}, nil
}
