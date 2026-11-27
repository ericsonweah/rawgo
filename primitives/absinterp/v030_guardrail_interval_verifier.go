package absinterp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// GuardrailVerifierSpec configures abstract interpretation + Miné relational octagon verification
// over autoscaler PID/step formulas and token-bucket rate-limiter loops.
type GuardrailVerifierSpec struct {
	PolicyName      string `json:"policy_name"`
	Preset          string `json:"preset"` // "clamped_hysteresis_autoscaler", "unclamped_zero_divisor_autoscaler", "oscillating_gain_instability"
	MinReplicas     int64  `json:"min_replicas"`
	MaxReplicas     int64  `json:"max_replicas"`
	MaxStepDelta    int64  `json:"max_step_delta"`
	TargetP95LowMS  int64  `json:"target_p95_low_ms"`
	TargetP95HighMS int64  `json:"target_p95_high_ms"`
	BurstCapacity   int64  `json:"burst_capacity"`
}

// AbstractVariableBound summarizes the converged post-fixpoint interval and relational property for one variable.
type AbstractVariableBound struct {
	Variable          string `json:"variable"`
	InitialInterval   string `json:"initial_interval"`
	WidenedInterval   string `json:"widened_interval"`
	NarrowedInterval  string `json:"narrowed_interval"`
	Low               int64  `json:"low"`
	High              int64  `json:"high"`
	IsBounded         bool   `json:"is_bounded"`
	RelationalSummary string `json:"relational_summary"`
}

// GuardrailHazardItem records a sound static safety proof or potential numerical hazard.
type GuardrailHazardItem struct {
	CheckID     string `json:"check_id"`
	Title       string `json:"title"`
	Expression  string `json:"expression"`
	Status      string `json:"status"` // "PROVEN_SAFE" or "HAZARD_DETECTED"
	Safe        bool   `json:"safe"`
	Explanation string `json:"explanation"`
}

// GuardrailVerificationReport summarizes interval + relational octagon abstract interpretation results.
type GuardrailVerificationReport struct {
	ProofID                 string                  `json:"proof_id"`
	PolicyName              string                  `json:"policy_name"`
	Preset                  string                  `json:"preset"`
	WideningIterations      int                     `json:"widening_iterations"`
	NarrowingIterations     int                     `json:"narrowing_iterations"`
	OctagonConverged        bool                    `json:"octagon_converged"`
	StrongClosureVerified   bool                    `json:"strong_closure_verified"`
	DivisionByZeroSafe      bool                    `json:"division_by_zero_safe"`
	OverflowSafe            bool                    `json:"overflow_safe"`
	OscillationFree         bool                    `json:"oscillation_free"`
	ConservationProven      bool                    `json:"conservation_proven"`
	MaxStepInvariant        string                  `json:"max_step_invariant"`
	TokenConservationBound  string                  `json:"token_conservation_bound"`
	SafetyScorePct          int                     `json:"safety_score_pct"`
	VariableBounds          []AbstractVariableBound `json:"variable_bounds"`
	Checks                  []GuardrailHazardItem   `json:"checks"`
	Verdict                 string                  `json:"verdict"` // "PROVEN_BOUNDED_STABLE", "BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED", "BLOCKED_OSCILLATION_RISK"
	GatePassed              bool                    `json:"gate_passed"`
	ProofDigestSHA256       string                  `json:"proof_digest_sha256"`
}

// VerifyAutoscalerAndRateLimiterGuardrails executes interval widening/narrowing + Miné relational octagon
// fixpoint verification on an autoscaler & rate-limiter control formula.
func VerifyAutoscalerAndRateLimiterGuardrails(spec GuardrailVerifierSpec) (*GuardrailVerificationReport, error) {
	policyName := strings.TrimSpace(spec.PolicyName)
	if policyName == "" {
		policyName = "autoscaler-guardrail-v23"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "clamped_hysteresis_autoscaler"
	}

	minRep := spec.MinReplicas
	if minRep <= 0 {
		minRep = 2
	}
	maxRep := spec.MaxReplicas
	if maxRep < minRep {
		maxRep = 16
	}
	maxStep := spec.MaxStepDelta
	if maxStep <= 0 {
		maxStep = 2
	}
	burstCap := spec.BurstCapacity
	if burstCap <= 0 {
		burstCap = 500
	}

	tLow := spec.TargetP95LowMS
	tHigh := spec.TargetP95HighMS
	gainStep := maxStep
	applyUpperClamp := true

	switch preset {
	case "clamped_hysteresis_autoscaler":
		if tLow <= 0 {
			tLow = 25
		}
		if tHigh < tLow {
			tHigh = 250
		}
	case "unclamped_zero_divisor_autoscaler":
		tLow = 0 // Allows target_p95_ms == 0 -> division-by-zero hazard!
		if tHigh <= 0 {
			tHigh = 200
		}
		applyUpperClamp = false
	case "oscillating_gain_instability":
		if tLow <= 0 {
			tLow = 20
		}
		if tHigh < tLow {
			tHigh = 200
		}
		gainStep = maxStep*3 + 2 // Exceeds max_step_delta hysteresis bound -> bang-bang oscillation!
	default:
		return nil, fmt.Errorf("absinterp: unsupported guardrail preset %q", preset)
	}

	// 1. Abstract Interval Analysis of Autoscaler Error Ratio:
	// ratio_pct := (observed_p95_ms * 100) / target_p95_ms
	obsP95 := NewInterval(5, 5000)
	targetP95 := NewInterval(tLow, tHigh)
	scaledNumer := obsP95.Mul(ConstInterval(100))

	divSafe := true
	ratioIv, divErr := scaledNumer.Div(targetP95)
	if errors.Is(divErr, ErrPotentialDivByZero) {
		divSafe = false
		ratioIv = TopInterval()
	}

	// Check 64-bit arithmetic saturation/overflow under extreme spike queue_lag * weight
	queueLag := NewInterval(0, 100000)
	overflowSafe := true
	if !applyUpperClamp {
		unboundedLoad := TopInterval().Mul(ConstInterval(1000))
		if unboundedLoad.High >= PosInf || unboundedLoad.Low <= NegInf {
			overflowSafe = false
		}
	}
	weightedSignal := queueLag.Mul(ConstInterval(10)).Add(ratioIv)
	if weightedSignal.High >= PosInf || weightedSignal.Low <= NegInf {
		overflowSafe = false
	}

	// 2. Relational Octagon Loop Fixpoint Analysis (Miné 2006) on Replica Controller:
	// Variables: replicas, prev_replicas, step_delta
	vars := []string{"replicas", "prev_replicas", "step_delta"}
	initOct := NewOctagonState(vars)
	_ = initOct.SetInterval("replicas", NewInterval(minRep, minRep+1))
	_ = initOct.SetInterval("prev_replicas", NewInterval(minRep, minRep+1))
	_ = initOct.SetInterval("step_delta", ConstInterval(0))
	_ = initOct.AddDiffLeq("replicas", "prev_replicas", 0)
	_ = initOct.AddDiffLeq("prev_replicas", "replicas", 0)
	initOct.StrongClosure()

	var loopGuards []OctagonGuard
	var body []OctagonStmt
	thresholds := []int64{0, minRep, maxRep, maxStep, -maxStep}

	if applyUpperClamp {
		loopGuards = []OctagonGuard{
			{X: "replicas", SignX: 1, Bound: maxRep - gainStep},
		}
		body = []OctagonStmt{
			{Kind: OctStmtAssignVarOffset, Dst: "prev_replicas", SignSrc: 1, Src: "replicas", Const: 0},
			{Kind: OctStmtAssignConst, Dst: "step_delta", Const: gainStep},
			{Kind: OctStmtAssignAddConst, Dst: "replicas", Const: gainStep},
			{Kind: OctStmtGuard, Guard: OctagonGuard{X: "replicas", SignX: 1, Bound: maxRep}},
			{Kind: OctStmtGuard, Guard: OctagonGuard{X: "replicas", SignX: -1, Bound: -minRep}},
		}
	} else {
		// Unclamped loop guard -> widens replicas to +infinity!
		loopGuards = []OctagonGuard{
			{X: "replicas", SignX: -1, Bound: -minRep},
		}
		body = []OctagonStmt{
			{Kind: OctStmtAssignVarOffset, Dst: "prev_replicas", SignSrc: 1, Src: "replicas", Const: 0},
			{Kind: OctStmtAssignConst, Dst: "step_delta", Const: gainStep},
			{Kind: OctStmtAssignAddConst, Dst: "replicas", Const: gainStep},
		}
	}

	octRep, err := AnalyzeOctagonLoop(OctagonLoopSpec{
		Initial:        initOct,
		LoopGuards:     loopGuards,
		Body:           body,
		Thresholds:     thresholds,
		MaxWidenIters:  32,
		MaxNarrowIters: 12,
	})
	if err != nil {
		return nil, err
	}

	headState := octRep.HeadState
	bodyState := octRep.BodyState
	repWidened := headState.ExtractInterval("replicas")
	repBody := bodyState.ExtractInterval("replicas")
	repCombined := repWidened.Join(repBody)
	stepDiff := bodyState.ExtractDiffInterval("replicas", "prev_replicas")

	oscillationFree := !stepDiff.IsBottom() && stepDiff.High <= maxStep && stepDiff.Low >= -maxStep
	repBounded := !repCombined.IsBottom() && repCombined.Low >= minRep && repCombined.High <= maxRep && repCombined.High < PosInf

	// 3. Token-Bucket Conservation Verification via VerifyConservationLoopOctagon:
	// available_tokens + consumed_tokens == burstCap across refill/drain steps
	consRep, consErr := VerifyConservationLoopOctagon(burstCap, burstCap/10, 10)
	consProven := consErr == nil && consRep.OctagonConservationCertified

	checks := []GuardrailHazardItem{
		{
			CheckID:    "CHK_DIV_ZERO_P95",
			Title:      "Zero-Divisor Exclusion on Target p95 Latency",
			Expression: fmt.Sprintf("(observed_p95 * 100) / %s", targetP95.String()),
			Safe:       divSafe,
			Status:     ternaryStr(divSafe, "PROVEN_SAFE", "HAZARD_DETECTED"),
			Explanation: ternaryStr(
				divSafe,
				fmt.Sprintf("Target p95 interval %s strictly excludes 0; quotient bounded in %s.", targetP95.String(), ratioIv.String()),
				fmt.Sprintf("Target p95 interval %s contains 0 (ErrPotentialDivByZero).", targetP95.String()),
			),
		},
		{
			CheckID:    "CHK_REPLICA_CLAMP_FIXPOINT",
			Title:      "Replica Horizon Widening & Narrowing Fixpoint",
			Expression: fmt.Sprintf("replicas in [%d, %d]", minRep, maxRep),
			Safe:       repBounded && overflowSafe,
			Status:     ternaryStr(repBounded && overflowSafe, "PROVEN_SAFE", "HAZARD_DETECTED"),
			Explanation: ternaryStr(
				repBounded && overflowSafe,
				fmt.Sprintf("Converged in %d widening + %d narrowing steps to %s with zero int64 overflow.", octRep.WideningIterations, octRep.NarrowingIterations, repCombined.String()),
				fmt.Sprintf("Unclamped control transfer widened replicas to %s (overflow/saturation hazard).", repCombined.String()),
			),
		},
		{
			CheckID:    "CHK_OCTAGON_SLEW_RATE",
			Title:      "Relational Octagon Slew-Rate Anti-Oscillation",
			Expression: fmt.Sprintf("|replicas - prev_replicas| <= %d", maxStep),
			Safe:       oscillationFree,
			Status:     ternaryStr(oscillationFree, "PROVEN_SAFE", "HAZARD_DETECTED"),
			Explanation: ternaryStr(
				oscillationFree,
				fmt.Sprintf("Miné octagon difference invariant proves replicas - prev_replicas in %s.", stepDiff.String()),
				fmt.Sprintf("Relational step delta %s breaches hysteresis slew cap %d (bang-bang oscillation).", stepDiff.String(), maxStep),
			),
		},
		{
			CheckID:     "CHK_TOKEN_BUCKET_CONSERVATION",
			Title:       "Rate-Limiter Token Conservation Invariant",
			Expression:  fmt.Sprintf("avail_tokens + drained_tokens == %d", burstCap),
			Safe:        consProven,
			Status:      ternaryStr(consProven, "PROVEN_SAFE", "HAZARD_DETECTED"),
			Explanation: fmt.Sprintf("Octagon sum invariant avail + drained in %s (vs non-relational interval %s).", consRep.OctagonExitSumAB.String(), consRep.IntervalExitSumAB.String()),
		},
	}

	safeCount := 0
	for _, c := range checks {
		if c.Safe {
			safeCount++
		}
	}
	scorePct := (safeCount * 100) / len(checks)

	varBounds := []AbstractVariableBound{
		{
			Variable:          "target_p95_ms",
			InitialInterval:   targetP95.String(),
			WidenedInterval:   targetP95.String(),
			NarrowedInterval:  targetP95.String(),
			Low:               targetP95.Low,
			High:              targetP95.High,
			IsBounded:         divSafe,
			RelationalSummary: ternaryStr(divSafe, "0 excluded from divisor", "0 in divisor interval"),
		},
		{
			Variable:          "error_ratio_pct",
			InitialInterval:   "[2, 20000]",
			WidenedInterval:   ratioIv.String(),
			NarrowedInterval:  ratioIv.String(),
			Low:               ratioIv.Low,
			High:              ratioIv.High,
			IsBounded:         ratioIv.High < PosInf && ratioIv.Low > NegInf,
			RelationalSummary: "scaled p95 quotient",
		},
		{
			Variable:          "replicas",
			InitialInterval:   NewInterval(minRep, minRep+1).String(),
			WidenedInterval:   repWidened.String(),
			NarrowedInterval:  repCombined.String(),
			Low:               repCombined.Low,
			High:              repCombined.High,
			IsBounded:         repBounded,
			RelationalSummary: fmt.Sprintf("replicas - prev_replicas in %s", stepDiff.String()),
		},
		{
			Variable:          "token_bucket_sum",
			InitialInterval:   ConstInterval(burstCap).String(),
			WidenedInterval:   consRep.IntervalExitSumAB.String(),
			NarrowedInterval:  consRep.OctagonExitSumAB.String(),
			Low:               consRep.OctagonExitSumAB.Low,
			High:              consRep.OctagonExitSumAB.High,
			IsBounded:         consProven,
			RelationalSummary: fmt.Sprintf("avail + drained == %d", burstCap),
		},
	}

	verdict := "PROVEN_BOUNDED_STABLE"
	gatePassed := safeCount == len(checks)
	if !divSafe || !repBounded || !overflowSafe {
		verdict = "BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED"
		gatePassed = false
	} else if !oscillationFree {
		verdict = "BLOCKED_OSCILLATION_RISK"
		gatePassed = false
	}

	digestInput := fmt.Sprintf("%s|%s|%s|%s|%s|%d|%t",
		policyName, preset, repCombined.String(), stepDiff.String(), ratioIv.String(), scorePct, gatePassed)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &GuardrailVerificationReport{
		ProofID:                "abs_" + digestHex[:12],
		PolicyName:             policyName,
		Preset:                 preset,
		WideningIterations:     octRep.WideningIterations,
		NarrowingIterations:    octRep.NarrowingIterations,
		OctagonConverged:       octRep.Converged,
		StrongClosureVerified:  headState.IsStronglyClosed(),
		DivisionByZeroSafe:     divSafe,
		OverflowSafe:           overflowSafe,
		OscillationFree:        oscillationFree,
		ConservationProven:     consProven,
		MaxStepInvariant:       fmt.Sprintf("replicas - prev_replicas in %s", stepDiff.String()),
		TokenConservationBound: consRep.OctagonExitSumAB.String(),
		SafetyScorePct:         scorePct,
		VariableBounds:         varBounds,
		Checks:                 checks,
		Verdict:                verdict,
		GatePassed:             gatePassed,
		ProofDigestSHA256:      digestHex,
	}, nil
}

func ternaryStr(cond bool, tVal, fVal string) string {
	if cond {
		return tVal
	}
	return fVal
}
