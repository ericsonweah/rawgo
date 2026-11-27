package prismmdp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for PRISM-Style PCTL Markov Decision Process verification.
const (
	VerdictCertifiedPCTLBound      = "CERTIFIED_PCTL_MDP_PROBABILITY_BOUND"
	VerdictWarnAdversarialMargin   = "WARN_BOUNDARY_ADVERSARIAL_SCHEDULER"
	VerdictViolatedPCTLReachability = "VIOLATED_PCTL_WORST_CASE_REACHABILITY"
)

// MDPBranch represents one probabilistic outcome s' with probability Prob under action Act from state FromState.
type MDPBranch struct {
	ToState string  `json:"to_state"`
	Prob    float64 `json:"prob"`
}

// MDPActionChoice defines one nondeterministic action available at FromState.
type MDPActionChoice struct {
	FromState string      `json:"from_state"`
	Action    string      `json:"action"`
	Branches  []MDPBranch `json:"branches"`
}

// MDPSpec configures a finite Markov Decision Process and bounded PCTL safety threshold P_{<= MaxFailProb}[F^{<= K} Fail].
type MDPSpec struct {
	PolicyName      string            `json:"policy_name"`
	Preset          string            `json:"preset"`
	InitialState    string            `json:"initial_state"`
	States          []string          `json:"states"`
	GoalStates      []string          `json:"goal_states"`
	FailStates      []string          `json:"fail_states"`
	HorizonSteps    int               `json:"horizon_steps"`
	MaxFailProbBound float64          `json:"max_fail_prob_bound"`
	Choices         []MDPActionChoice `json:"choices"`
}

// SchedulerPolicyEntry records the synthesized worst-case (Pmax) and best-case (Pmin) actions at each state.
type SchedulerPolicyEntry struct {
	State            string  `json:"state"`
	AdversarialAct   string  `json:"adversarial_act"`
	CooperativeAct   string  `json:"cooperative_act"`
	PMaxFailFromHere float64 `json:"pmax_fail_from_here"`
	PMinFailFromHere float64 `json:"pmin_fail_from_here"`
}

// HorizonStepBound records Pmax and Pmin failure reachability at horizon step k.
type HorizonStepBound struct {
	Step     int     `json:"step"`
	PMaxFail float64 `json:"pmax_fail"`
	PMinFail float64 `json:"pmin_fail"`
}

// MDPReport captures the Bellman minimax/minimin PCTL model-checking result and synthesized adversary.
type MDPReport struct {
	ProofID                 string                 `json:"proof_id"`
	PolicyName              string                 `json:"policy_name"`
	Preset                  string                 `json:"preset"`
	StatesCount             int                    `json:"states_count"`
	NondetChoicesCount      int                    `json:"nondet_choices_count"`
	HorizonSteps            int                    `json:"horizon_steps"`
	MaxFailProbBound        float64                `json:"max_fail_prob_bound"`
	WorstCasePMaxFail       float64                `json:"worst_case_pmax_fail"`
	BestCasePMinFail        float64                `json:"best_case_pmin_fail"`
	WorstCaseSafeProbPct    float64                `json:"worst_case_safe_prob_pct"`
	NondetGapProb           float64                `json:"nondet_gap_prob"`
	PCTLFormula             string                 `json:"pctl_formula"`
	PCTLSatisfied           bool                   `json:"pctl_satisfied"`
	SafetyScorePct          int                    `json:"safety_score_pct"`
	WorstSchedulerSummary   string                 `json:"worst_scheduler_summary"`
	Diagnostic              string                 `json:"diagnostic"`
	StatePolicies           []SchedulerPolicyEntry `json:"state_policies"`
	HorizonCurve            []HorizonStepBound     `json:"horizon_curve"`
	Verdict                 string                 `json:"verdict"`
	GateAllowed             bool                   `json:"gate_allowed"`
	ProofDigestSHA256       string                 `json:"proof_digest_sha256"`
}

// PresetMDPSpec returns deterministic multi-AZ canary failover MDPs for Wave 28.
func PresetMDPSpec(preset, policyName string) MDPSpec {
	name := strings.TrimSpace(policyName)
	if name == "" {
		name = "canary-failover-pctl-mdp-v32"
	}
	p := strings.TrimSpace(preset)
	states := []string{
		"CANARY_INIT",
		"HEALTH_PROBE",
		"RETRY_HEDGED",
		"AZ_FAILOVER",
		"PROMOTED_SAFE",
		"OUTAGE_FAIL",
	}

	switch p {
	case "boundary_adversarial_scheduler_margin":
		// Cooperative Pmin ~= 0.0036, but adversarial GC + cross-AZ congestion pushes Pmax ~= 0.0164 in [0.010, 0.020]!
		return MDPSpec{
			PolicyName:       name,
			Preset:           p,
			InitialState:     "CANARY_INIT",
			States:           states,
			GoalStates:       []string{"PROMOTED_SAFE"},
			FailStates:       []string{"OUTAGE_FAIL"},
			HorizonSteps:     12,
			MaxFailProbBound: 0.020,
			Choices: []MDPActionChoice{
				{
					FromState: "CANARY_INIT",
					Action:    "nominal_az_dispatch",
					Branches:  []MDPBranch{{ToState: "HEALTH_PROBE", Prob: 0.94}, {ToState: "RETRY_HEDGED", Prob: 0.06}},
				},
				{
					FromState: "CANARY_INIT",
					Action:    "correlated_gc_pause",
					Branches:  []MDPBranch{{ToState: "HEALTH_PROBE", Prob: 0.78}, {ToState: "RETRY_HEDGED", Prob: 0.22}},
				},
				{
					FromState: "HEALTH_PROBE",
					Action:    "quorum_fast_ack",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.96}, {ToState: "RETRY_HEDGED", Prob: 0.04}},
				},
				{
					FromState: "HEALTH_PROBE",
					Action:    "skewed_tail_probe",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.88}, {ToState: "RETRY_HEDGED", Prob: 0.12}},
				},
				{
					FromState: "RETRY_HEDGED",
					Action:    "hedged_dual_retry",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.86}, {ToState: "AZ_FAILOVER", Prob: 0.13}, {ToState: "OUTAGE_FAIL", Prob: 0.01}},
				},
				{
					FromState: "RETRY_HEDGED",
					Action:    "cross_az_congestion",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.74}, {ToState: "AZ_FAILOVER", Prob: 0.24}, {ToState: "OUTAGE_FAIL", Prob: 0.02}},
				},
				{
					FromState: "AZ_FAILOVER",
					Action:    "fenced_standby_takeover",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.93}, {ToState: "OUTAGE_FAIL", Prob: 0.07}},
				},
				{
					FromState: "AZ_FAILOVER",
					Action:    "delayed_dns_drain",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.88}, {ToState: "OUTAGE_FAIL", Prob: 0.12}},
				},
			},
		}
	case "violated_unhedged_cascading_timeout_mdp":
		// Unhedged retry cascade: adversarial timeout storm pushes Pmax ~= 0.198 > 0.020!
		return MDPSpec{
			PolicyName:       name,
			Preset:           p,
			InitialState:     "CANARY_INIT",
			States:           states,
			GoalStates:       []string{"PROMOTED_SAFE"},
			FailStates:       []string{"OUTAGE_FAIL"},
			HorizonSteps:     12,
			MaxFailProbBound: 0.020,
			Choices: []MDPActionChoice{
				{
					FromState: "CANARY_INIT",
					Action:    "single_replica_probe",
					Branches:  []MDPBranch{{ToState: "HEALTH_PROBE", Prob: 0.85}, {ToState: "RETRY_HEDGED", Prob: 0.15}},
				},
				{
					FromState: "CANARY_INIT",
					Action:    "correlated_timeout_storm",
					Branches:  []MDPBranch{{ToState: "HEALTH_PROBE", Prob: 0.55}, {ToState: "RETRY_HEDGED", Prob: 0.45}},
				},
				{
					FromState: "HEALTH_PROBE",
					Action:    "unhedged_commit",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.80}, {ToState: "RETRY_HEDGED", Prob: 0.20}},
				},
				{
					FromState: "RETRY_HEDGED",
					Action:    "blocking_linear_retry",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.50}, {ToState: "AZ_FAILOVER", Prob: 0.35}, {ToState: "OUTAGE_FAIL", Prob: 0.15}},
				},
				{
					FromState: "AZ_FAILOVER",
					Action:    "cold_standby_boot",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.65}, {ToState: "OUTAGE_FAIL", Prob: 0.35}},
				},
			},
		}
	default:
		// Certified multi-AZ quorum hedged MDP: Pmax(F<=12 OUTAGE_FAIL) ~= 0.0029 << 0.020!
		return MDPSpec{
			PolicyName:       name,
			Preset:           "certified_multi_az_quorum_failover_mdp",
			InitialState:     "CANARY_INIT",
			States:           states,
			GoalStates:       []string{"PROMOTED_SAFE"},
			FailStates:       []string{"OUTAGE_FAIL"},
			HorizonSteps:     12,
			MaxFailProbBound: 0.020,
			Choices: []MDPActionChoice{
				{
					FromState: "CANARY_INIT",
					Action:    "az_east_nominal",
					Branches:  []MDPBranch{{ToState: "HEALTH_PROBE", Prob: 0.95}, {ToState: "RETRY_HEDGED", Prob: 0.05}},
				},
				{
					FromState: "CANARY_INIT",
					Action:    "az_west_jitter",
					Branches:  []MDPBranch{{ToState: "HEALTH_PROBE", Prob: 0.90}, {ToState: "RETRY_HEDGED", Prob: 0.10}},
				},
				{
					FromState: "HEALTH_PROBE",
					Action:    "quorum_fast_ack",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.97}, {ToState: "RETRY_HEDGED", Prob: 0.03}},
				},
				{
					FromState: "HEALTH_PROBE",
					Action:    "gc_pause_probe",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.92}, {ToState: "RETRY_HEDGED", Prob: 0.08}},
				},
				{
					FromState: "RETRY_HEDGED",
					Action:    "hedged_dual_az_retry",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.92}, {ToState: "AZ_FAILOVER", Prob: 0.075}, {ToState: "OUTAGE_FAIL", Prob: 0.005}},
				},
				{
					FromState: "RETRY_HEDGED",
					Action:    "packet_loss_burst",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.88}, {ToState: "AZ_FAILOVER", Prob: 0.11}, {ToState: "OUTAGE_FAIL", Prob: 0.01}},
				},
				{
					FromState: "AZ_FAILOVER",
					Action:    "hot_fenced_standby",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.97}, {ToState: "OUTAGE_FAIL", Prob: 0.03}},
				},
				{
					FromState: "AZ_FAILOVER",
					Action:    "warm_standby_switch",
					Branches:  []MDPBranch{{ToState: "PROMOTED_SAFE", Prob: 0.95}, {ToState: "OUTAGE_FAIL", Prob: 0.05}},
				},
			},
		}
	}
}

// VerifyPCTLMarkovDecisionProcess runs exact Bellman minimax & minimin value iteration
// for bounded PCTL reachability P_{<= bound}[F^{<= K} Fail] across all nondeterministic schedulers.
func VerifyPCTLMarkovDecisionProcess(spec MDPSpec) (*MDPReport, error) {
	if len(spec.States) == 0 {
		return nil, errors.New("prismmdp: States must be non-empty")
	}
	initState := strings.TrimSpace(spec.InitialState)
	if initState == "" {
		return nil, errors.New("prismmdp: InitialState is required")
	}

	stateIdx := make(map[string]int, len(spec.States))
	states := make([]string, 0, len(spec.States))
	for _, raw := range spec.States {
		s := strings.TrimSpace(raw)
		if s != "" {
			if _, exists := stateIdx[s]; !exists {
				stateIdx[s] = len(states)
				states = append(states, s)
			}
		}
	}
	s0Idx, ok := stateIdx[initState]
	if !ok {
		return nil, fmt.Errorf("prismmdp: InitialState %q not in States", initState)
	}

	n := len(states)
	isGoal := make([]bool, n)
	for _, g := range spec.GoalStates {
		if idx, exists := stateIdx[strings.TrimSpace(g)]; exists {
			isGoal[idx] = true
		}
	}
	isFail := make([]bool, n)
	failNames := make([]string, 0, len(spec.FailStates))
	for _, f := range spec.FailStates {
		clean := strings.TrimSpace(f)
		if idx, exists := stateIdx[clean]; exists && !isFail[idx] {
			isFail[idx] = true
			failNames = append(failNames, clean)
		}
	}
	if len(failNames) == 0 {
		return nil, errors.New("prismmdp: at least one FailState is required")
	}

	type normBranch struct {
		to   int
		prob float64
	}
	type normAction struct {
		name     string
		branches []normBranch
	}
	actionsByState := make([][]normAction, n)
	totalChoices := 0
	for _, ch := range spec.Choices {
		uIdx, exists := stateIdx[strings.TrimSpace(ch.FromState)]
		if !exists || len(ch.Branches) == 0 {
			continue
		}
		actName := strings.TrimSpace(ch.Action)
		if actName == "" {
			actName = "tau"
		}
		sumP := 0.0
		brs := make([]normBranch, 0, len(ch.Branches))
		for _, b := range ch.Branches {
			vIdx, okTo := stateIdx[strings.TrimSpace(b.ToState)]
			if !okTo || b.Prob < 0 {
				return nil, fmt.Errorf("prismmdp: invalid branch from %s via %s to %q (prob=%v)", ch.FromState, actName, b.ToState, b.Prob)
			}
			if b.Prob > 0 {
				sumP += b.Prob
				brs = append(brs, normBranch{to: vIdx, prob: b.Prob})
			}
		}
		if math.Abs(sumP-1.0) > 1e-5 {
			return nil, fmt.Errorf("prismmdp: branch probabilities for (%s, %s) sum to %.6f (must be 1.0)", ch.FromState, actName, sumP)
		}
		for i := range brs {
			brs[i].prob /= sumP
		}
		actionsByState[uIdx] = append(actionsByState[uIdx], normAction{name: actName, branches: brs})
		totalChoices++
	}

	horizon := spec.HorizonSteps
	if horizon <= 0 || horizon > 128 {
		horizon = 12
	}
	bound := spec.MaxFailProbBound
	if bound <= 0 || bound >= 1.0 {
		bound = 0.020
	}

	vMax := make([]float64, n)
	vMin := make([]float64, n)
	for i := 0; i < n; i++ {
		if isFail[i] {
			vMax[i], vMin[i] = 1.0, 1.0
		}
	}

	advAct := make([]string, n)
	coopAct := make([]string, n)
	for i := 0; i < n; i++ {
		if isFail[i] {
			advAct[i], coopAct[i] = "absorbing_fail", "absorbing_fail"
		} else if isGoal[i] || len(actionsByState[i]) == 0 {
			advAct[i], coopAct[i] = "absorbing_safe", "absorbing_safe"
		}
	}

	stride := maxInt(1, horizon/6)
	curve := make([]HorizonStepBound, 0, 8)

	for step := 1; step <= horizon; step++ {
		nextMax := make([]float64, n)
		nextMin := make([]float64, n)
		for s := 0; s < n; s++ {
			if isFail[s] {
				nextMax[s], nextMin[s] = 1.0, 1.0
				continue
			}
			if isGoal[s] || len(actionsByState[s]) == 0 {
				nextMax[s], nextMin[s] = 0.0, 0.0
				continue
			}
			bestHi := -1.0
			bestLo := 2.0
			hiName := actionsByState[s][0].name
			loName := actionsByState[s][0].name
			for _, act := range actionsByState[s] {
				qHi := 0.0
				qLo := 0.0
				for _, br := range act.branches {
					qHi += br.prob * vMax[br.to]
					qLo += br.prob * vMin[br.to]
				}
				if qHi > bestHi+1e-15 {
					bestHi = qHi
					hiName = act.name
				}
				if qLo < bestLo-1e-15 {
					bestLo = qLo
					loName = act.name
				}
			}
			nextMax[s] = clampProb(bestHi)
			nextMin[s] = clampProb(bestLo)
			advAct[s] = hiName
			coopAct[s] = loName
		}
		vMax = nextMax
		vMin = nextMin
		if step%stride == 0 || step == horizon || step == 1 {
			curve = append(curve, HorizonStepBound{
				Step:     step,
				PMaxFail: vMax[s0Idx],
				PMinFail: vMin[s0Idx],
			})
		}
	}

	policies := make([]SchedulerPolicyEntry, 0, n)
	schedParts := make([]string, 0, n)
	for s := 0; s < n; s++ {
		policies = append(policies, SchedulerPolicyEntry{
			State:            states[s],
			AdversarialAct:   advAct[s],
			CooperativeAct:   coopAct[s],
			PMaxFailFromHere: vMax[s],
			PMinFailFromHere: vMin[s],
		})
		if !isFail[s] && !isGoal[s] && len(actionsByState[s]) > 0 {
			schedParts = append(schedParts, fmt.Sprintf("%s->%s", states[s], advAct[s]))
		}
	}
	schedSummary := strings.Join(schedParts, ", ")

	pMaxInit := vMax[s0Idx]
	pMinInit := vMin[s0Idx]
	safePct := 100.0 * (1.0 - pMaxInit)
	gap := math.Max(0.0, pMaxInit-pMinInit)
	pctlFormula := fmt.Sprintf("P<=%.3f [ F<=%d (%s) ]", bound, horizon, strings.Join(failNames, "|"))
	satisfied := pMaxInit <= bound

	var verdict, diag string
	var gateAllowed bool
	var score int

	if !satisfied {
		verdict = VerdictViolatedPCTLReachability
		gateAllowed = false
		score = 0
		diag = fmt.Sprintf("PCTL specification %s VIOLATED: adversarial scheduler (%s) achieves Pmax=%.4f (%.2f%% > %.2f%% ceiling; Pmin=%.4f).",
			pctlFormula, schedSummary, pMaxInit, pMaxInit*100.0, bound*100.0, pMinInit)
	} else if pMaxInit >= 0.50*bound {
		verdict = VerdictWarnAdversarialMargin
		gateAllowed = true
		score = 74
		diag = fmt.Sprintf("PCTL bound satisfied near adversarial boundary: Pmax=%.4f (%.2f%% within 50..100%% of %.2f%% ceiling; nondeterministic gap=%.4f under %s).",
			pMaxInit, pMaxInit*100.0, bound*100.0, gap, schedSummary)
	} else {
		verdict = VerdictCertifiedPCTLBound
		gateAllowed = true
		score = int(math.Round(clampFloat(safePct, 85.0, 100.0)))
		diag = fmt.Sprintf("Certified PRISM-style PCTL safety %s: worst-case adversarial Pmax=%.4f (%.2f%% << %.2f%% ceiling, safe=%.2f%%) across %d nondeterministic choices.",
			pctlFormula, pMaxInit, pMaxInit*100.0, bound*100.0, safePct, totalChoices)
	}

	polName := strings.TrimSpace(spec.PolicyName)
	if polName == "" {
		polName = "canary-failover-pctl-mdp-v32"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeMDPDigest(polName, preset, verdict, pMaxInit, pMinInit, horizon, policies)

	return &MDPReport{
		ProofID:               "mdp_" + digest[:12],
		PolicyName:            polName,
		Preset:                preset,
		StatesCount:           n,
		NondetChoicesCount:    totalChoices,
		HorizonSteps:          horizon,
		MaxFailProbBound:      bound,
		WorstCasePMaxFail:     pMaxInit,
		BestCasePMinFail:      pMinInit,
		WorstCaseSafeProbPct:  safePct,
		NondetGapProb:         gap,
		PCTLFormula:           pctlFormula,
		PCTLSatisfied:         satisfied,
		SafetyScorePct:        score,
		WorstSchedulerSummary: schedSummary,
		Diagnostic:            diag,
		StatePolicies:         policies,
		HorizonCurve:          curve,
		Verdict:               verdict,
		GateAllowed:           gateAllowed,
		ProofDigestSHA256:     digest,
	}, nil
}

func computeMDPDigest(name, preset, verdict string, pmax, pmin float64, horizon int, policies []SchedulerPolicyEntry) string {
	parts := make([]string, 0, len(policies)+2)
	parts = append(parts, fmt.Sprintf("name=%s|preset=%s|verdict=%s|pmax=%.8f|pmin=%.8f|h=%d", name, preset, verdict, pmax, pmin, horizon))
	sorted := make([]string, len(policies))
	for i, p := range policies {
		sorted[i] = fmt.Sprintf("%s:%s:%s:%.6f:%.6f", p.State, p.AdversarialAct, p.CooperativeAct, p.PMaxFailFromHere, p.PMinFailFromHere)
	}
	sort.Strings(sorted)
	parts = append(parts, sorted...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

func clampProb(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
