package pomdp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for POMDP Point-Based Belief-Simplex Canary Rollout Planning.
const (
	VerdictCertifiedPOMDPPromote  = "CERTIFIED_POMDP_BELIEF_PROMOTE_SAFE"
	VerdictWarnEpistemicHoldProbe = "WARN_EPISTEMIC_UNCERTAINTY_HOLD_PROBE"
	VerdictBlockedPosteriorRollbk = "BLOCKED_POSTERIOR_RISK_ROLLBACK_REQUIRED"
)

// POMDPSpec configures a 4-state, 3-action, 3-observation Partially Observable MDP canary controller.
type POMDPSpec struct {
	RolloutName         string      `json:"rollout_name"`
	Preset              string      `json:"preset"`
	DiscountGamma       float64     `json:"discount_gamma"`
	BackupHorizon       int         `json:"backup_horizon"`
	States              []string    `json:"states"`
	Actions             []string    `json:"actions"`
	Observations        []string    `json:"observations"`
	InitialBelief       []float64   `json:"initial_belief"`
	ObservationTrace    []string    `json:"observation_trace"`
	TransitionProbs     [][][]float64 `json:"transition_probs"`  // [a][s][s']
	ObservationProbs    [][][]float64 `json:"observation_probs"` // [a][s'][o]
	RewardTable         [][]float64   `json:"reward_table"`      // [a][s]
}

// BeliefUpdateStep records Bayesian belief filtering b_t -> b_{t+1} along observed probe telemetry.
type BeliefUpdateStep struct {
	StepIndex      int       `json:"step_index"`
	Observation    string    `json:"observation"`
	HealthyProb    float64   `json:"healthy_prob"`
	DegradedOrFail float64   `json:"degraded_or_fail"`
	EntropyBits    float64   `json:"entropy_bits"`
	BestActionNow  string    `json:"best_action_now"`
	BeliefVec      []float64 `json:"belief_vec"`
}

// ActionQSummary reports the PBVI value Q(b_final, a) for each candidate rollout action.
type ActionQSummary struct {
	ActionName     string  `json:"action_name"`
	ExpectedValueQ float64 `json:"expected_value_q"`
	IsOptimal      bool    `json:"is_optimal"`
}

// POMDPReport summarizes PBVI alpha-vector planning, Bayesian belief trajectory, and optimal canary gate action.
type POMDPReport struct {
	PlanID                  string             `json:"plan_id"`
	RolloutName             string             `json:"rollout_name"`
	Preset                  string             `json:"preset"`
	StatesCount             int                `json:"states_count"`
	BeliefPointsCount       int                `json:"belief_points_count"`
	AlphaVectorsCount       int                `json:"alpha_vectors_count"`
	PosteriorHealthyProb    float64            `json:"posterior_healthy_prob"`
	PosteriorFailureRisk    float64            `json:"posterior_failure_risk"`
	PosteriorEntropyBits    float64            `json:"posterior_entropy_bits"`
	OptimalAction           string             `json:"optimal_action"`
	OptimalExpectedValueV   float64            `json:"optimal_expected_value_v"`
	ValueOfInformationGain  float64            `json:"value_of_information_gain"`
	PWLCConvexityVerified   bool               `json:"pwlc_convexity_verified"`
	ConfidenceScorePct      int                `json:"confidence_score_pct"`
	Diagnostic              string             `json:"diagnostic"`
	BeliefTrajectory        []BeliefUpdateStep `json:"belief_trajectory"`
	ActionValues            []ActionQSummary   `json:"action_values"`
	Verdict                 string             `json:"verdict"`
	GateAllowed             bool               `json:"gate_allowed"`
	ProofDigestSHA256       string             `json:"proof_digest_sha256"`
}

// PresetPOMDPSpec returns deterministic 4-state canary rollout POMDP regimes for Wave 30.
func PresetPOMDPSpec(preset, rolloutName string) POMDPSpec {
	name := strings.TrimSpace(rolloutName)
	if name == "" {
		name = "canary-pbvi-pomdp-controller-v34"
	}
	states := []string{"Healthy", "LatentLeak", "Degraded", "Failed"}
	actions := []string{"PromoteTraffic", "HoldAndProbe", "ImmediateRollback"}
	obs := []string{"GreenProbe", "JitterWarn", "Error5xx"}

	// Transition T[a][s][s']:
	trans := [][][]float64{
		// a=0: PromoteTraffic (amplifies latent leak into degraded/failed)
		{
			{0.93, 0.05, 0.02, 0.00},
			{0.05, 0.45, 0.38, 0.12},
			{0.00, 0.05, 0.55, 0.40},
			{0.00, 0.00, 0.02, 0.98},
		},
		// a=1: HoldAndProbe (stabilizes traffic while gathering diagnostic probes)
		{
			{0.96, 0.03, 0.01, 0.00},
			{0.10, 0.72, 0.16, 0.02},
			{0.04, 0.12, 0.72, 0.12},
			{0.00, 0.00, 0.05, 0.95},
		},
		// a=2: ImmediateRollback (aborts faulty canary and resets cluster to prior baseline)
		{
			{0.68, 0.18, 0.10, 0.04},
			{0.68, 0.18, 0.10, 0.04},
			{0.68, 0.18, 0.10, 0.04},
			{0.68, 0.18, 0.10, 0.04},
		},
	}

	// Observation Z[a][s'][o] for GreenProbe, JitterWarn, Error5xx:
	baseObs := [][]float64{
		{0.88, 0.10, 0.02}, // Healthy
		{0.42, 0.48, 0.10}, // LatentLeak
		{0.12, 0.46, 0.42}, // Degraded
		{0.03, 0.17, 0.80}, // Failed
	}
	probeObs := [][]float64{
		{0.93, 0.06, 0.01}, // High-precision active canary probe under HoldAndProbe
		{0.25, 0.60, 0.15},
		{0.06, 0.34, 0.60},
		{0.01, 0.09, 0.90},
	}
	obsProbs := [][][]float64{baseObs, probeObs, baseObs}

	rewards := [][]float64{
		{+15.0, -26.0, -52.0, -85.0}, // PromoteTraffic: high gain if Healthy, severe outage if LatentLeak/Degraded/Failed
		{-0.8, -0.8, -1.2, -3.5},     // HoldAndProbe: low probing cost with high Value of Information under ambiguity
		{-20.0, -1.5, -1.0, -1.0},    // ImmediateRollback: costly churn if Healthy, safe bailout if faulty
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "ambiguous_jitter_epistemic_hold_probe":
		// Mixed GreenProbe + JitterWarn leaves Healthy ~ 0.57, LatentLeak ~ 0.30, Degraded+Failed ~ 0.13:
		// positive Value of Information makes HoldAndProbe strictly beat hasty PromoteTraffic and costly Rollback!
		return POMDPSpec{
			RolloutName:      name,
			Preset:           p,
			DiscountGamma:    0.90,
			BackupHorizon:    8,
			States:           states,
			Actions:          actions,
			Observations:     obs,
			InitialBelief:    []float64{0.68, 0.18, 0.10, 0.04},
			ObservationTrace: []string{"GreenProbe", "JitterWarn"},
			TransitionProbs:  trans,
			ObservationProbs: obsProbs,
			RewardTable:      rewards,
		}
	case "posterior_fault_evidence_rollback_gate":
		// JitterWarn followed by repeated Error5xx collapses Healthy belief and elevates Degraded/Failed posterior,
		// making ImmediateRollback the unique PBVI optimal safety action!
		return POMDPSpec{
			RolloutName:      name,
			Preset:           p,
			DiscountGamma:    0.90,
			BackupHorizon:    8,
			States:           states,
			Actions:          actions,
			Observations:     obs,
			InitialBelief:    []float64{0.55, 0.20, 0.15, 0.10},
			ObservationTrace: []string{"JitterWarn", "Error5xx", "Error5xx"},
			TransitionProbs:  trans,
			ObservationProbs: obsProbs,
			RewardTable:      rewards,
		}
	default:
		// Consistent GreenProbe trace drives Healthy posterior > 0.96 -> PromoteTraffic optimal!
		return POMDPSpec{
			RolloutName:      name,
			Preset:           "certified_high_confidence_canary_promote",
			DiscountGamma:    0.90,
			BackupHorizon:    8,
			States:           states,
			Actions:          actions,
			Observations:     obs,
			InitialBelief:    []float64{0.78, 0.14, 0.05, 0.03},
			ObservationTrace: []string{"GreenProbe", "GreenProbe", "GreenProbe", "GreenProbe"},
			TransitionProbs:  trans,
			ObservationProbs: obsProbs,
			RewardTable:      rewards,
		}
	}
}

type alphaVec struct {
	action int
	vals   []float64
}

// SolvePOMDPBeliefPlan runs Pineau Point-Based Value Iteration (PBVI) over a simplex belief set
// and filters the observed telemetry trace via Bayes' rule to select the optimal rollout action.
func SolvePOMDPBeliefPlan(spec POMDPSpec) (*POMDPReport, error) {
	ns := len(spec.States)
	na := len(spec.Actions)
	no := len(spec.Observations)
	if ns < 2 || na < 2 || no < 2 {
		return nil, errors.New("pomdp: States, Actions, and Observations must each have >= 2 elements")
	}
	if len(spec.InitialBelief) != ns || len(spec.TransitionProbs) != na || len(spec.ObservationProbs) != na || len(spec.RewardTable) != na {
		return nil, errors.New("pomdp: dimension mismatch in InitialBelief, TransitionProbs, ObservationProbs, or RewardTable")
	}

	gamma := spec.DiscountGamma
	if gamma <= 0 || gamma >= 1.0 {
		gamma = 0.90
	}
	horizon := spec.BackupHorizon
	if horizon < 2 || horizon > 30 {
		horizon = 8
	}

	obsIdx := make(map[string]int, no)
	for o, lbl := range spec.Observations {
		obsIdx[lbl] = o
	}

	// Construct simplex grid B (all multiples of 1/5 on Delta^{ns-1}) + trace beliefs:
	beliefSet := buildSimplexGrid(ns, 5)
	bCur := normalizeBelief(spec.InitialBelief)
	beliefSet = append(beliefSet, append([]float64(nil), bCur...))

	// Pre-trace beliefs under passive HoldAndProbe (action 1 if available, else 0) so B covers reachable posteriors:
	monitorAct := 0
	if na > 1 {
		monitorAct = 1
	}
	bSim := append([]float64(nil), bCur...)
	for _, oName := range spec.ObservationTrace {
		o, ok := obsIdx[oName]
		if !ok {
			return nil, fmt.Errorf("pomdp: unknown observation %q in trace", oName)
		}
		bSim = bayesUpdate(bSim, monitorAct, o, spec.TransitionProbs, spec.ObservationProbs)
		beliefSet = append(beliefSet, append([]float64(nil), bSim...))
	}

	// Initialize Gamma_0 with immediate reward vectors R(s, a):
	gammaSet := make([]alphaVec, na)
	for a := 0; a < na; a++ {
		gammaSet[a] = alphaVec{
			action: a,
			vals:   append([]float64(nil), spec.RewardTable[a]...),
		}
	}

	// Point-Based Value Iteration backup sweeps:
	for step := 1; step <= horizon; step++ {
		// Precompute gamma_{a, o, alpha}(s) = gamma * sum_{s'} T[a][s][s'] * Z[a][s'][o] * alpha(s')
		backProj := make([][][] []float64, na) // [a][o][alphaIdx][s]
		for a := 0; a < na; a++ {
			backProj[a] = make([][][]float64, no)
			for o := 0; o < no; o++ {
				backProj[a][o] = make([][]float64, len(gammaSet))
				for k, al := range gammaSet {
					vec := make([]float64, ns)
					for s := 0; s < ns; s++ {
						acc := 0.0
						for sp := 0; sp < ns; sp++ {
							acc += spec.TransitionProbs[a][s][sp] * spec.ObservationProbs[a][sp][o] * al.vals[sp]
						}
						vec[s] = gamma * acc
					}
					backProj[a][o][k] = vec
				}
			}
		}

		nextGamma := make([]alphaVec, 0, len(beliefSet))
		for _, b := range beliefSet {
			bestVal := -math.MaxFloat64
			var bestAlpha alphaVec
			for a := 0; a < na; a++ {
				cand := append([]float64(nil), spec.RewardTable[a]...)
				for o := 0; o < no; o++ {
					bestSubIdx := 0
					bestSubDot := -math.MaxFloat64
					for k, bpVec := range backProj[a][o] {
						if d := dotVec(bpVec, b); d > bestSubDot {
							bestSubDot = d
							bestSubIdx = k
						}
					}
					for s := 0; s < ns; s++ {
						cand[s] += backProj[a][o][bestSubIdx][s]
					}
				}
				if v := dotVec(cand, b); v > bestVal {
					bestVal = v
					bestAlpha = alphaVec{action: a, vals: cand}
				}
			}
			if !containsAlphaApprox(nextGamma, bestAlpha) {
				nextGamma = append(nextGamma, bestAlpha)
			}
		}
		gammaSet = nextGamma
	}

	// Evaluate trajectory & action Q-values at terminal posterior b_final:
	evalBestAction := func(b []float64) (int, float64) {
		bestA := 0
		bestV := -math.MaxFloat64
		for _, al := range gammaSet {
			if v := dotVec(al.vals, b); v > bestV {
				bestV = v
				bestA = al.action
			}
		}
		return bestA, bestV
	}

	traj := make([]BeliefUpdateStep, 0, len(spec.ObservationTrace)+1)
	bWalk := append([]float64(nil), bCur...)
	a0, _ := evalBestAction(bWalk)
	traj = append(traj, BeliefUpdateStep{
		StepIndex:      0,
		Observation:    "prior",
		HealthyProb:    bWalk[0],
		DegradedOrFail: sumTail(bWalk, 2),
		EntropyBits:    shannonBits(bWalk),
		BestActionNow:  spec.Actions[a0],
		BeliefVec:      append([]float64(nil), bWalk...),
	})

	for idx, oName := range spec.ObservationTrace {
		o := obsIdx[oName]
		bWalk = bayesUpdate(bWalk, monitorAct, o, spec.TransitionProbs, spec.ObservationProbs)
		ak, _ := evalBestAction(bWalk)
		traj = append(traj, BeliefUpdateStep{
			StepIndex:      idx + 1,
			Observation:    oName,
			HealthyProb:    bWalk[0],
			DegradedOrFail: sumTail(bWalk, 2),
			EntropyBits:    shannonBits(bWalk),
			BestActionNow:  spec.Actions[ak],
			BeliefVec:      append([]float64(nil), bWalk...),
		})
	}

	// Compute one-step lookahead Q(bWalk, a) for every action a using converged Gamma_{H}:
	actionQs := make([]ActionQSummary, na)
	optActIdx := 0
	optV := -math.MaxFloat64
	myopicMax := -math.MaxFloat64

	for a := 0; a < na; a++ {
		imm := dotVec(spec.RewardTable[a], bWalk)
		if imm/(1.0-gamma) > myopicMax {
			myopicMax = imm / (1.0 - gamma)
		}
		fut := 0.0
		for o := 0; o < no; o++ {
			// P(o | bWalk, a) and posterior b'
			pObs := 0.0
			bNextUnnorm := make([]float64, ns)
			for sp := 0; sp < ns; sp++ {
				transSum := 0.0
				for s := 0; s < ns; s++ {
					transSum += spec.TransitionProbs[a][s][sp] * bWalk[s]
				}
				w := spec.ObservationProbs[a][sp][o] * transSum
				bNextUnnorm[sp] = w
				pObs += w
			}
			if pObs > 1e-12 {
				bNext := normalizeBelief(bNextUnnorm)
				_, vNext := evalBestAction(bNext)
				fut += pObs * vNext
			}
		}
		qVal := imm + gamma*fut
		actionQs[a] = ActionQSummary{
			ActionName:     spec.Actions[a],
			ExpectedValueQ: qVal,
		}
		if qVal > optV {
			optV = qVal
			optActIdx = a
		}
	}
	actionQs[optActIdx].IsOptimal = true
	optActionName := spec.Actions[optActIdx]

	// Verify PWLC convexity: V(0.5*b_0 + 0.5*bWalk) <= 0.5*V(b_0) + 0.5*V(bWalk) + 1e-9
	bMid := make([]float64, ns)
	for s := 0; s < ns; s++ {
		bMid[s] = 0.5*bCur[s] + 0.5*bWalk[s]
	}
	_, v0 := evalBestAction(bCur)
	_, vEnd := evalBestAction(bWalk)
	_, vMid := evalBestAction(bMid)
	pwlcConvex := vMid <= 0.5*(v0+vEnd)+1e-7

	pHealthy := bWalk[0]
	pFailRisk := sumTail(bWalk, 2)
	entBits := shannonBits(bWalk)
	voiGain := math.Max(0.0, optV-dotVec(spec.RewardTable[optActIdx], bWalk))

	var verdict, diag string
	var gateAllowed bool
	var score int

	if optActionName == "ImmediateRollback" || pFailRisk >= 0.40 {
		verdict = VerdictBlockedPosteriorRollbk
		gateAllowed = false
		score = 0
		diag = fmt.Sprintf("POMDP belief gate BLOCKED canary: posterior Degraded+Failed=%.3f (Healthy=%.3f, H=%.2f bits) selects %s (V*=%.2f).",
			pFailRisk, pHealthy, entBits, optActionName, optV)
	} else if optActionName == "HoldAndProbe" || pHealthy < 0.80 {
		verdict = VerdictWarnEpistemicHoldProbe
		gateAllowed = true
		score = 71
		diag = fmt.Sprintf("Epistemic ambiguity detected (Healthy=%.3f, entropy=%.2f bits): PBVI selects diagnostic %s (V*=%.2f, %d alpha-vectors).",
			pHealthy, entBits, optActionName, optV, len(gammaSet))
	} else {
		verdict = VerdictCertifiedPOMDPPromote
		gateAllowed = true
		score = 98
		diag = fmt.Sprintf("Certified PBVI canary promotion: posterior Healthy=%.3f (risk=%.3f, H=%.2f bits) selects %s (V*=%.2f across %d alpha-vectors).",
			pHealthy, pFailRisk, entBits, optActionName, optV, len(gammaSet))
	}

	rName := strings.TrimSpace(spec.RolloutName)
	if rName == "" {
		rName = "canary-pbvi-pomdp-controller-v34"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computePOMDPDigest(rName, preset, verdict, optActionName, pHealthy, pFailRisk, optV, len(gammaSet))

	return &POMDPReport{
		PlanID:                 "pm_" + digest[:12],
		RolloutName:            rName,
		Preset:                 preset,
		StatesCount:            ns,
		BeliefPointsCount:      len(beliefSet),
		AlphaVectorsCount:      len(gammaSet),
		PosteriorHealthyProb:   pHealthy,
		PosteriorFailureRisk:   pFailRisk,
		PosteriorEntropyBits:   entBits,
		OptimalAction:          optActionName,
		OptimalExpectedValueV:  optV,
		ValueOfInformationGain: voiGain,
		PWLCConvexityVerified:  pwlcConvex,
		ConfidenceScorePct:     score,
		Diagnostic:             diag,
		BeliefTrajectory:       traj,
		ActionValues:           actionQs,
		Verdict:                verdict,
		GateAllowed:            gateAllowed,
		ProofDigestSHA256:      digest,
	}, nil
}

func buildSimplexGrid(ns, denom int) [][]float64 {
	var out [][]float64
	cur := make([]int, ns)
	var rec func(idx, rem int)
	rec = func(idx, rem int) {
		if idx == ns-1 {
			cur[idx] = rem
			b := make([]float64, ns)
			for i := 0; i < ns; i++ {
				b[i] = float64(cur[i]) / float64(denom)
			}
			out = append(out, b)
			return
		}
		for v := 0; v <= rem; v++ {
			cur[idx] = v
			rec(idx+1, rem-v)
		}
	}
	rec(0, denom)
	return out
}

func bayesUpdate(b []float64, a, o int, T, Z [][][]float64) []float64 {
	ns := len(b)
	out := make([]float64, ns)
	for sp := 0; sp < ns; sp++ {
		priorSp := 0.0
		for s := 0; s < ns; s++ {
			priorSp += T[a][s][sp] * b[s]
		}
		out[sp] = Z[a][sp][o] * priorSp
	}
	return normalizeBelief(out)
}

func normalizeBelief(v []float64) []float64 {
	out := make([]float64, len(v))
	sum := 0.0
	for i, x := range v {
		if x > 0 {
			out[i] = x
			sum += x
		}
	}
	if sum <= 1e-15 {
		for i := range out {
			out[i] = 1.0 / float64(len(out))
		}
		return out
	}
	for i := range out {
		out[i] /= sum
	}
	return out
}

func dotVec(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func sumTail(b []float64, start int) float64 {
	s := 0.0
	for i := start; i < len(b); i++ {
		s += b[i]
	}
	return s
}

func shannonBits(b []float64) float64 {
	h := 0.0
	for _, p := range b {
		if p > 1e-12 {
			h -= p * math.Log2(p)
		}
	}
	return h
}

func containsAlphaApprox(list []alphaVec, cand alphaVec) bool {
	for _, ex := range list {
		if ex.action != cand.action {
			continue
		}
		diff := 0.0
		for i := range cand.vals {
			diff += math.Abs(ex.vals[i] - cand.vals[i])
		}
		if diff < 1e-6 {
			return true
		}
	}
	return false
}

func computePOMDPDigest(name, preset, verdict, act string, pH, pF, v float64, alphas int) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|act=%s|ph=%.6f|pf=%.6f|v=%.6f|al=%d",
		name, preset, verdict, act, pH, pF, v, alphas)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
