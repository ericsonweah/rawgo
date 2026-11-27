// Package goldensection implements exact phi-Golden-Section interior-reuse search
// cross-checked against Kiefer's minimax N-probe Fibonacci lattice search for
// derivative-free unimodal and nonsmooth quasi-convex cloud tariff minimization.
package goldensection

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// GoldenChannelSpec defines one unimodal (possibly nonsmooth kinked) tariff channel on [BracketA, BracketB].
type GoldenChannelSpec struct {
	ChannelName    string  `json:"channel_name"`
	BracketA       float64 `json:"bracket_a"`
	BracketB       float64 `json:"bracket_b"`
	BaseFixedUSD   float64 `json:"base_fixed_usd"`
	LinearSlopeUSD float64 `json:"linear_slope_usd"`
	KinkThreshold  float64 `json:"kink_threshold"`
	KinkPenaltyUSD float64 `json:"kink_penalty_usd"`
	QuadCoeffUSD   float64 `json:"quad_coeff_usd"`
	QuadCenter     float64 `json:"quad_center"`
}

// GoldenSectionSpec defines a multi-channel golden-section & Kiefer-Fibonacci optimization run.
type GoldenSectionSpec struct {
	SolverName         string              `json:"solver_name"`
	Preset             string              `json:"preset,omitempty"`
	Channels           []GoldenChannelSpec `json:"channels"`
	BracketTolerance   float64             `json:"bracket_tolerance"`
	FibonacciOrderN    int                 `json:"fibonacci_order_n"`
	HourlyBudgetCapUSD float64             `json:"hourly_budget_cap_usd"`
}

// GoldenChannelResult captures one channel's golden-section & Kiefer-Fibonacci minimizers.
type GoldenChannelResult struct {
	ChannelName          string  `json:"channel_name"`
	GoldenOptimalUnits   float64 `json:"golden_optimal_units"`
	FibonacciUnits       float64 `json:"fibonacci_units"`
	OptimalCostUSD       float64 `json:"optimal_cost_usd"`
	GoldenStepsRun       int     `json:"golden_steps_run"`
	ReusedEvaluations    int     `json:"reused_evaluations"`
	FinalBracketWidth    float64 `json:"final_bracket_width"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// GoldenSectionReport contains the machine-checkable phi-Golden-Section & Kiefer-Fibonacci certificate.
type GoldenSectionReport struct {
	PlanID                     string                `json:"plan_id"`
	SolverName                 string                `json:"solver_name"`
	Preset                     string                `json:"preset"`
	ChannelsCount              int                   `json:"channels_count"`
	TotalGoldenSteps           int                   `json:"total_golden_steps"`
	TotalGoldenEvaluations     int                   `json:"total_golden_evaluations"`
	TotalReusedEvaluations     int                   `json:"total_reused_evaluations"`
	TotalFibonacciProbes       int                   `json:"total_fibonacci_probes"`
	GoldenRatioTau             float64               `json:"golden_ratio_tau"`
	TotalOptimalSpendUSD       float64               `json:"total_optimal_spend_usd"`
	HourlyBudgetCapUSD         float64               `json:"hourly_budget_cap_usd"`
	MaxFinalBracketWidth       float64               `json:"max_final_bracket_width"`
	MaxGoldenFibonacciDelta    float64               `json:"max_golden_fibonacci_delta"`
	SpendUtilizationPct        float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                   `json:"clamped_spend_ring_pct"`
	ExactTauShrinkVerified     bool                  `json:"exact_tau_shrink_verified"`
	FibonacciCrossCheckOK      bool                  `json:"fibonacci_cross_check_ok"`
	UnimodalInteriorVerified   bool                  `json:"unimodal_interior_verified"`
	AssuranceScorePct          int                   `json:"assurance_score_pct"`
	Diagnostic                 string                `json:"diagnostic"`
	ChannelResults             []GoldenChannelResult `json:"channel_results"`
	Verdict                    string                `json:"verdict"`
	GateGoldenSectionSafe      bool                  `json:"gate_golden_section_safe"`
	ProofDigestSHA256          string                `json:"proof_digest_sha256"`
}

func evalChannelTariff(ch GoldenChannelSpec, x float64) float64 {
	dx := x - ch.QuadCenter
	return ch.BaseFixedUSD +
		ch.LinearSlopeUSD*x +
		ch.KinkPenaltyUSD*math.Abs(x-ch.KinkThreshold) +
		ch.QuadCoeffUSD*dx*dx
}

// PresetGoldenSectionSpec returns deterministic unimodal and nonsmooth-kink cloud tariff portfolios.
func PresetGoldenSectionSpec(preset, solverName string) GoldenSectionSpec {
	name := solverName
	if name == "" {
		name = "golden-fibonacci-tariff-v51"
	}

	switch preset {
	case "sharp_kink_tight_budget_ceiling_warn":
		// Sharp nonsmooth V-kinks (KinkPenaltyUSD = 5.5 > LinearSlopeUSD) pin exact minima at KinkThreshold:
		// Exact total = (20+120) + (20+112) + (18+102) + (22+90) = $504.00/hr vs $550.00/hr cap (91.64% >= 86%).
		return GoldenSectionSpec{
			SolverName: name,
			Preset:     preset,
			Channels: []GoldenChannelSpec{
				{ChannelName: "iad_commit_tier_a", BracketA: 0, BracketB: 90, BaseFixedUSD: 20, LinearSlopeUSD: 3.0, KinkThreshold: 40, KinkPenaltyUSD: 5.5, QuadCoeffUSD: 0.02, QuadCenter: 40},
				{ChannelName: "ord_commit_tier_b", BracketA: 0, BracketB: 90, BaseFixedUSD: 20, LinearSlopeUSD: 3.2, KinkThreshold: 35, KinkPenaltyUSD: 5.5, QuadCoeffUSD: 0.02, QuadCenter: 35},
				{ChannelName: "fra_egress_tier_c", BracketA: 0, BracketB: 90, BaseFixedUSD: 18, LinearSlopeUSD: 3.4, KinkThreshold: 30, KinkPenaltyUSD: 5.5, QuadCoeffUSD: 0.02, QuadCenter: 30},
				{ChannelName: "nrt_egress_tier_d", BracketA: 0, BracketB: 90, BaseFixedUSD: 22, LinearSlopeUSD: 3.6, KinkThreshold: 25, KinkPenaltyUSD: 5.5, QuadCoeffUSD: 0.02, QuadCenter: 25},
			},
			BracketTolerance:   1e-7,
			FibonacciOrderN:    34,
			HourlyBudgetCapUSD: 550.0,
		}
	case "surge_floor_tariff_cap_breach":
		// Surge rates push exact minimum to $748.00/hr > $520.00/hr budget cap.
		return GoldenSectionSpec{
			SolverName: name,
			Preset:     preset,
			Channels: []GoldenChannelSpec{
				{ChannelName: "iad_surge_tier_a", BracketA: 0, BracketB: 90, BaseFixedUSD: 30, LinearSlopeUSD: 4.5, KinkThreshold: 40, KinkPenaltyUSD: 6.5, QuadCoeffUSD: 0.03, QuadCenter: 40},
				{ChannelName: "ord_surge_tier_b", BracketA: 0, BracketB: 90, BaseFixedUSD: 30, LinearSlopeUSD: 4.8, KinkThreshold: 35, KinkPenaltyUSD: 6.5, QuadCoeffUSD: 0.03, QuadCenter: 35},
				{ChannelName: "fra_surge_tier_c", BracketA: 0, BracketB: 90, BaseFixedUSD: 30, LinearSlopeUSD: 5.0, KinkThreshold: 30, KinkPenaltyUSD: 6.5, QuadCoeffUSD: 0.03, QuadCenter: 30},
				{ChannelName: "nrt_surge_tier_d", BracketA: 0, BracketB: 90, BaseFixedUSD: 30, LinearSlopeUSD: 5.2, KinkThreshold: 25, KinkPenaltyUSD: 6.5, QuadCoeffUSD: 0.03, QuadCenter: 25},
			},
			BracketTolerance:   1e-7,
			FibonacciOrderN:    34,
			HourlyBudgetCapUSD: 520.0,
		}
	default:
		if preset == "" {
			preset = "certified_golden_fibonacci_unimodal_optimal"
		}
		// Smooth + mild kink unimodal channels, total optimal ~$446/hr vs $640/hr cap (~69.7% < 86%).
		return GoldenSectionSpec{
			SolverName: name,
			Preset:     preset,
			Channels: []GoldenChannelSpec{
				{ChannelName: "iad_commit_tier_a", BracketA: 0, BracketB: 90, BaseFixedUSD: 18, LinearSlopeUSD: 2.6, KinkThreshold: 36, KinkPenaltyUSD: 1.2, QuadCoeffUSD: 0.14, QuadCenter: 38},
				{ChannelName: "ord_commit_tier_b", BracketA: 0, BracketB: 90, BaseFixedUSD: 16, LinearSlopeUSD: 2.8, KinkThreshold: 32, KinkPenaltyUSD: 1.2, QuadCoeffUSD: 0.15, QuadCenter: 34},
				{ChannelName: "fra_egress_tier_c", BracketA: 0, BracketB: 90, BaseFixedUSD: 15, LinearSlopeUSD: 3.0, KinkThreshold: 28, KinkPenaltyUSD: 1.2, QuadCoeffUSD: 0.16, QuadCenter: 30},
				{ChannelName: "nrt_egress_tier_d", BracketA: 0, BracketB: 90, BaseFixedUSD: 15, LinearSlopeUSD: 3.2, KinkThreshold: 24, KinkPenaltyUSD: 1.2, QuadCoeffUSD: 0.18, QuadCenter: 26},
			},
			BracketTolerance:   1e-7,
			FibonacciOrderN:    34,
			HourlyBudgetCapUSD: 640.0,
		}
	}
}

func runFibonacciSearch(ch GoldenChannelSpec, orderN int) (float64, int) {
	if orderN < 8 {
		orderN = 28
	}
	if orderN > 75 {
		orderN = 75
	}
	fib := make([]float64, orderN+1)
	fib[0] = 1
	fib[1] = 1
	for i := 2; i <= orderN; i++ {
		fib[i] = fib[i-1] + fib[i-2]
	}

	a, b := ch.BracketA, ch.BracketB
	x1 := a + (fib[orderN-2]/fib[orderN])*(b-a)
	x2 := a + (fib[orderN-1]/fib[orderN])*(b-a)
	f1 := evalChannelTariff(ch, x1)
	f2 := evalChannelTariff(ch, x2)
	probes := 2

	for k := 1; k <= orderN-2; k++ {
		if f1 > f2 {
			a = x1
			x1 = x2
			f1 = f2
			if k == orderN-2 {
				x2 = x1 + 1e-9*(b-a)
			} else {
				x2 = a + (fib[orderN-k-1]/fib[orderN-k])*(b-a)
			}
			f2 = evalChannelTariff(ch, x2)
			probes++
		} else {
			b = x2
			x2 = x1
			f2 = f1
			if k == orderN-2 {
				x1 = x2 - 1e-9*(b-a)
			} else {
				x1 = a + (fib[orderN-k-2]/fib[orderN-k])*(b-a)
			}
			f1 = evalChannelTariff(ch, x1)
			probes++
		}
	}
	return 0.5 * (a + b), probes
}

// SolveGoldenSectionTariff executes phi-Golden-Section reuse minimization alongside
// Kiefer's Fibonacci lattice search and certifies minimax bracket contraction.
func SolveGoldenSectionTariff(spec GoldenSectionSpec) (*GoldenSectionReport, error) {
	m := len(spec.Channels)
	if m == 0 {
		return nil, errors.New("goldensection: channels must be non-empty")
	}
	if spec.HourlyBudgetCapUSD <= 0 {
		return nil, errors.New("goldensection: hourly_budget_cap_usd must be positive")
	}
	tol := spec.BracketTolerance
	if tol <= 0 {
		tol = 1e-7
	}
	fibN := spec.FibonacciOrderN
	if fibN <= 0 {
		fibN = 34
	}

	tau := (math.Sqrt(5.0) - 1.0) / 2.0 // 0.6180339887498949

	results := make([]GoldenChannelResult, m)
	totSteps := 0
	totEvals := 0
	totReused := 0
	totFibProbes := 0
	totSpend := 0.0
	maxWidth := 0.0
	maxFibDelta := 0.0
	tauShrinkOK := true
	unimodalOK := true

	for idx, ch := range spec.Channels {
		if ch.BracketB <= ch.BracketA {
			return nil, fmt.Errorf("goldensection: invalid bracket [%.2f, %.2f] on %q", ch.BracketA, ch.BracketB, ch.ChannelName)
		}
		a, b := ch.BracketA, ch.BracketB
		x1 := b - tau*(b-a)
		x2 := a + tau*(b-a)
		f1 := evalChannelTariff(ch, x1)
		f2 := evalChannelTariff(ch, x2)
		evals := 2
		reused := 0
		steps := 0

		for (b-a) > tol && steps < 200 {
			prevW := b - a
			if f1 < f2 {
				b = x2
				x2 = x1
				f2 = f1
				x1 = b - tau*(b-a)
				f1 = evalChannelTariff(ch, x1)
			} else {
				a = x1
				x1 = x2
				f1 = f2
				x2 = a + tau*(b-a)
				f2 = evalChannelTariff(ch, x2)
			}
			steps++
			evals++
			reused++
			ratio := (b - a) / prevW
			ulpTol := 1e-6 + 128.0*1e-16*math.Max(1.0, math.Max(math.Abs(a), math.Abs(b)))/math.Max(prevW, 1e-15)
			if math.Abs(ratio-tau) > ulpTol {
				tauShrinkOK = false
			}
		}

		xOpt := 0.5 * (a + b)
		fOpt := evalChannelTariff(ch, xOpt)
		// Neighbor unimodal stationarity check
		if evalChannelTariff(ch, math.Max(ch.BracketA, xOpt-1e-4)) < fOpt-1e-7 ||
			evalChannelTariff(ch, math.Min(ch.BracketB, xOpt+1e-4)) < fOpt-1e-7 {
			unimodalOK = false
		}

		xFib, fibProbes := runFibonacciSearch(ch, fibN)
		deltaFib := math.Abs(xOpt - xFib)
		if deltaFib > maxFibDelta {
			maxFibDelta = deltaFib
		}
		if (b - a) > maxWidth {
			maxWidth = b - a
		}

		totSteps += steps
		totEvals += evals
		totReused += reused
		totFibProbes += fibProbes
		totSpend += fOpt

		results[idx] = GoldenChannelResult{
			ChannelName:        ch.ChannelName,
			GoldenOptimalUnits: xOpt,
			FibonacciUnits:     xFib,
			OptimalCostUSD:     fOpt,
			GoldenStepsRun:     steps,
			ReusedEvaluations:  reused,
			FinalBracketWidth:  b - a,
		}
	}

	for i := range results {
		results[i].ClampedSpendSharePct = max(4, min(100, int(math.Round((results[i].OptimalCostUSD/math.Max(1.0, totSpend))*100.0))))
	}

	fibCrossOK := maxFibDelta <= 1e-3
	utilPct := (totSpend / spec.HourlyBudgetCapUSD) * 100.0
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	SharpKinkPresent := false
	for _, ch := range spec.Channels {
		if ch.KinkPenaltyUSD > ch.LinearSlopeUSD {
			SharpKinkPresent = true
			break
		}
	}

	verdict := "CERTIFIED_GOLDEN_FIBONACCI_MINIMAX_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Golden-Section + Kiefer-Fibonacci certified: spend=$%.2f/$%.1f/hr (%.1f%%), tau=%.6f shrink OK=%v, reused_evals=%d, |x_gold-x_fib|=%.2e.",
		totSpend, spec.HourlyBudgetCapUSD, utilPct, tau, tauShrinkOK, totReused, maxFibDelta)

	if !tauShrinkOK || !fibCrossOK || !unimodalOK || totSpend > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_GOLDEN_BUDGET_OR_UNIMODALITY_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Golden-Section budget/unimodality breach: spend=$%.2f/hr vs cap $%.1f/hr (%.1f%%), |x_gold-x_fib|=%.2e.",
			totSpend, spec.HourlyBudgetCapUSD, utilPct, maxFibDelta)
	} else if utilPct >= 86.0 || SharpKinkPresent {
		verdict = "WARN_SHARP_KINK_OR_BUDGET_NEAR_CEILING"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Golden-Section converged across nonsmooth kink / tight ceiling: spend=$%.2f/$%.1f/hr (%.1f%%), reused_evals=%d, |x_gold-x_fib|=%.2e.",
			totSpend, spec.HourlyBudgetCapUSD, utilPct, totReused, maxFibDelta)
	}

	name := spec.SolverName
	if name == "" {
		name = "golden-fibonacci-tariff"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("goldensection|%s|%s|%d|%d|%d|%.4f|%.3e|%.3e|%s",
		name, preset, m, totSteps, totReused, totSpend, maxWidth, maxFibDelta, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &GoldenSectionReport{
		PlanID:                   "gds_" + digest[:12],
		SolverName:               name,
		Preset:                   preset,
		ChannelsCount:            m,
		TotalGoldenSteps:         totSteps,
		TotalGoldenEvaluations:   totEvals,
		TotalReusedEvaluations:   totReused,
		TotalFibonacciProbes:     totFibProbes,
		GoldenRatioTau:           tau,
		TotalOptimalSpendUSD:     totSpend,
		HourlyBudgetCapUSD:       spec.HourlyBudgetCapUSD,
		MaxFinalBracketWidth:     maxWidth,
		MaxGoldenFibonacciDelta:  maxFibDelta,
		SpendUtilizationPct:      utilPct,
		ClampedSpendRingPct:      ringPct,
		ExactTauShrinkVerified:   tauShrinkOK,
		FibonacciCrossCheckOK:    fibCrossOK,
		UnimodalInteriorVerified: unimodalOK,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		ChannelResults:           results,
		Verdict:                  verdict,
		GateGoldenSectionSafe:    gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
