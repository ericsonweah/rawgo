// Package shubertpiyavskii implements the Shubert (1972) / Piyavskii (1972)
// global Lipschitz sawtooth-minorant optimization algorithm for non-convex
// multi-modal enterprise cloud discount-cliff tariffs, certifying exact global
// lower bounds B_lower <= f* <= f_best while escaping deceptive local minima.
package shubertpiyavskii

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// ShubertChannelSpec defines one non-convex multi-modal cloud commitment tariff on [DomainA, DomainB].
type ShubertChannelSpec struct {
	ChannelName     string  `json:"channel_name"`
	DomainA         float64 `json:"domain_a"`
	DomainB         float64 `json:"domain_b"`
	BaseIntercept   float64 `json:"base_intercept"`
	LinearSlopeUSD  float64 `json:"linear_slope_usd"`
	QuadCoeffUSD    float64 `json:"quad_coeff_usd"`
	GlobalSweetSpot float64 `json:"global_sweet_spot"`
	WaveAmpUSD      float64 `json:"wave_amp_usd"`
	WaveFreqRad     float64 `json:"wave_freq_rad"`
	LipschitzConstL float64 `json:"lipschitz_const_l"`
}

// ShubertPiyavskiiSpec defines a multi-channel global Lipschitz tariff optimization run.
type ShubertPiyavskiiSpec struct {
	SolverName            string               `json:"solver_name"`
	Preset                string               `json:"preset,omitempty"`
	Channels              []ShubertChannelSpec `json:"channels"`
	GlobalGapToleranceUSD float64              `json:"global_gap_tolerance_usd"`
	MaxEvalsPerChannel    int                  `json:"max_evals_per_channel"`
	HourlyBudgetCapUSD    float64              `json:"hourly_budget_cap_usd"`
}

// ShubertChannelResult captures one channel's global minimizer, sawtooth minorant bound, and local-trap savings.
type ShubertChannelResult struct {
	ChannelName          string  `json:"channel_name"`
	GlobalOptimalUnits   float64 `json:"global_optimal_units"`
	BestUpperSpendUSD    float64 `json:"best_upper_spend_usd"`
	SawtoothLowerUSD     float64 `json:"sawtooth_lower_usd"`
	CertifiedGapUSD      float64 `json:"certified_gap_usd"`
	LocalTrapSavingsUSD  float64 `json:"local_trap_savings_usd"`
	EvaluationsRun       int     `json:"evaluations_run"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// ShubertPiyavskiiReport contains the machine-checkable global Lipschitz sawtooth certificate.
type ShubertPiyavskiiReport struct {
	PlanID                     string                 `json:"plan_id"`
	SolverName                 string                 `json:"solver_name"`
	Preset                     string                 `json:"preset"`
	ChannelsCount              int                    `json:"channels_count"`
	TotalEvaluationsRun        int                    `json:"total_evaluations_run"`
	TotalSawtoothTeeth         int                    `json:"total_sawtooth_teeth"`
	NonConvexChannelsConfirmed int                    `json:"non_convex_channels_confirmed"`
	TotalBestUpperSpendUSD     float64                `json:"total_best_upper_spend_usd"`
	TotalSawtoothLowerBoundUSD float64                `json:"total_sawtooth_lower_bound_usd"`
	TotalGlobalOptimalityGap   float64                `json:"total_global_optimality_gap"`
	TotalLocalTrapSavingsUSD   float64                `json:"total_local_trap_savings_usd"`
	HourlyBudgetCapUSD         float64                `json:"hourly_budget_cap_usd"`
	SpendUtilizationPct        float64                `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                    `json:"clamped_spend_ring_pct"`
	LipschitzBoundValidOK      bool                   `json:"lipschitz_bound_valid_ok"`
	GlobalGapConvergedOK       bool                   `json:"global_gap_converged_ok"`
	NonConvexTrapEscapedOK     bool                   `json:"non_convex_trap_escaped_ok"`
	AssuranceScorePct          int                    `json:"assurance_score_pct"`
	Diagnostic                 string                 `json:"diagnostic"`
	ChannelResults             []ShubertChannelResult `json:"channel_results"`
	Verdict                    string                 `json:"verdict"`
	GateShubertSafe            bool                   `json:"gate_shubert_safe"`
	ProofDigestSHA256          string                 `json:"proof_digest_sha256"`
}

func evalNonConvexTariff(ch ShubertChannelSpec, x float64) float64 {
	dx := x - ch.GlobalSweetSpot
	return ch.BaseIntercept +
		ch.LinearSlopeUSD*x +
		ch.QuadCoeffUSD*dx*dx -
		ch.WaveAmpUSD*math.Cos(ch.WaveFreqRad*dx)
}

func evalTariffSecondDeriv(ch ShubertChannelSpec, x float64) float64 {
	dx := x - ch.GlobalSweetSpot
	return 2.0*ch.QuadCoeffUSD + ch.WaveAmpUSD*ch.WaveFreqRad*ch.WaveFreqRad*math.Cos(ch.WaveFreqRad*dx)
}

// analyticLipschitz computes the exact supremum bound on |f'(x)| over [DomainA, DomainB].
func analyticLipschitz(ch ShubertChannelSpec) float64 {
	gA := math.Abs(ch.LinearSlopeUSD + 2.0*ch.QuadCoeffUSD*(ch.DomainA-ch.GlobalSweetSpot))
	gB := math.Abs(ch.LinearSlopeUSD + 2.0*ch.QuadCoeffUSD*(ch.DomainB-ch.GlobalSweetSpot))
	return math.Max(gA, gB) + math.Abs(ch.WaveAmpUSD*ch.WaveFreqRad) + 0.05
}

// PresetShubertPiyavskiiSpec returns deterministic non-convex multi-modal enterprise rebate portfolios.
func PresetShubertPiyavskiiSpec(preset, solverName string) ShubertPiyavskiiSpec {
	name := solverName
	if name == "" {
		name = "shubert-piyavskii-global-v52"
	}

	switch preset {
	case "high_lipschitz_oscillation_tight_cap_warn":
		// Exact 4-channel global optimum at x* = 30.0: (142-20)+(146-20)+(150-20)+(154-20) = $512.00/hr
		// vs $558.00/hr cap -> 91.76% >= 86.0% warn threshold!
		chs := []ShubertChannelSpec{
			{ChannelName: "iad_enterprise_wave", DomainA: 0, DomainB: 50, BaseIntercept: 142, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 20, WaveFreqRad: 0.45},
			{ChannelName: "ord_enterprise_wave", DomainA: 0, DomainB: 50, BaseIntercept: 146, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 20, WaveFreqRad: 0.45},
			{ChannelName: "fra_enterprise_wave", DomainA: 0, DomainB: 50, BaseIntercept: 150, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 20, WaveFreqRad: 0.45},
			{ChannelName: "nrt_enterprise_wave", DomainA: 0, DomainB: 50, BaseIntercept: 154, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 20, WaveFreqRad: 0.45},
		}
		for i := range chs {
			chs[i].LipschitzConstL = analyticLipschitz(chs[i])
		}
		return ShubertPiyavskiiSpec{
			SolverName:            name,
			Preset:                preset,
			Channels:              chs,
			GlobalGapToleranceUSD: 0.05,
			MaxEvalsPerChannel:    600,
			HourlyBudgetCapUSD:    558.0,
		}
	case "nonconvex_floor_budget_breach":
		// Exact global optimum = (160 + 165 + 170 + 175) = $670.00/hr, sawtooth lower bound >= $669.80 > $520.00/hr cap!
		chs := []ShubertChannelSpec{
			{ChannelName: "iad_surge_cliff", DomainA: 0, DomainB: 50, BaseIntercept: 175, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 15, WaveFreqRad: 0.45},
			{ChannelName: "ord_surge_cliff", DomainA: 0, DomainB: 50, BaseIntercept: 180, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 15, WaveFreqRad: 0.45},
			{ChannelName: "fra_surge_cliff", DomainA: 0, DomainB: 50, BaseIntercept: 185, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 15, WaveFreqRad: 0.45},
			{ChannelName: "nrt_surge_cliff", DomainA: 0, DomainB: 50, BaseIntercept: 190, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 15, WaveFreqRad: 0.45},
		}
		for i := range chs {
			chs[i].LipschitzConstL = analyticLipschitz(chs[i])
		}
		return ShubertPiyavskiiSpec{
			SolverName:            name,
			Preset:                preset,
			Channels:              chs,
			GlobalGapToleranceUSD: 0.05,
			MaxEvalsPerChannel:    600,
			HourlyBudgetCapUSD:    520.0,
		}
	default:
		if preset == "" {
			preset = "certified_shubert_global_multimodal_optimal"
		}
		// Exact global optimum = (107 + 112 + 117 + 122) = $458.00/hr vs $640.00/hr cap (71.56% < 86%),
		// escaping deceptive local valleys near x ~ 16.2 to save ~$60/hr!
		chs := []ShubertChannelSpec{
			{ChannelName: "iad_rebate_wave", DomainA: 0, DomainB: 50, BaseIntercept: 125, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 18, WaveFreqRad: 0.45},
			{ChannelName: "ord_rebate_wave", DomainA: 0, DomainB: 50, BaseIntercept: 130, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 18, WaveFreqRad: 0.45},
			{ChannelName: "fra_rebate_wave", DomainA: 0, DomainB: 50, BaseIntercept: 135, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 18, WaveFreqRad: 0.45},
			{ChannelName: "nrt_rebate_wave", DomainA: 0, DomainB: 50, BaseIntercept: 140, LinearSlopeUSD: 0, QuadCoeffUSD: 0.08, GlobalSweetSpot: 30, WaveAmpUSD: 18, WaveFreqRad: 0.45},
		}
		for i := range chs {
			chs[i].LipschitzConstL = analyticLipschitz(chs[i])
		}
		return ShubertPiyavskiiSpec{
			SolverName:            name,
			Preset:                preset,
			Channels:              chs,
			GlobalGapToleranceUSD: 0.05,
			MaxEvalsPerChannel:    600,
			HourlyBudgetCapUSD:    640.0,
		}
	}
}

// localGradientTrap simulates a local gradient descent started near the low-volume local valley x0 = DomainA + 0.25*(DomainB-DomainA).
func localGradientTrap(ch ShubertChannelSpec) float64 {
	x := ch.DomainA + 0.25*(ch.DomainB-ch.DomainA)
	for step := 0; step < 80; step++ {
		dx := x - ch.GlobalSweetSpot
		grad := ch.LinearSlopeUSD + 2.0*ch.QuadCoeffUSD*dx + ch.WaveAmpUSD*ch.WaveFreqRad*math.Sin(ch.WaveFreqRad*dx)
		x -= 0.08 * grad
		if x < ch.DomainA {
			x = ch.DomainA
		}
		if x > ch.DomainB {
			x = ch.DomainB
		}
	}
	return evalNonConvexTariff(ch, x)
}

// SolveShubertPiyavskii executes Shubert-Piyavskii sawtooth minorant global Lipschitz
// optimization across all channels and certifies global lower and upper bounds.
func SolveShubertPiyavskii(spec ShubertPiyavskiiSpec) (*ShubertPiyavskiiReport, error) {
	m := len(spec.Channels)
	if m == 0 {
		return nil, errors.New("shubertpiyavskii: channels must be non-empty")
	}
	if spec.HourlyBudgetCapUSD <= 0 {
		return nil, errors.New("shubertpiyavskii: hourly_budget_cap_usd must be positive")
	}
	gapTol := spec.GlobalGapToleranceUSD
	if gapTol <= 0 {
		gapTol = 0.05
	}
	maxEvals := spec.MaxEvalsPerChannel
	if maxEvals <= 2 {
		maxEvals = 600
	}

	results := make([]ShubertChannelResult, m)
	totEvals := 0
	totTeeth := 0
	nonConvexCnt := 0
	totUpper := 0.0
	totLower := 0.0
	totSavings := 0.0
	lipValidOK := true
	gapConvOK := true

	for idx, ch := range spec.Channels {
		if ch.DomainB <= ch.DomainA {
			return nil, fmt.Errorf("shubertpiyavskii: invalid domain on %q", ch.ChannelName)
		}
		L := ch.LipschitzConstL
		reqL := analyticLipschitz(ch) - 0.05
		if L <= 0 {
			L = analyticLipschitz(ch)
		}
		if L < reqL-1e-6 {
			lipValidOK = false
		}

		// Confirm negative curvature somewhere on [DomainA, DomainB]
		hasNegCurv := false
		for s := 0; s <= 40; s++ {
			probeX := ch.DomainA + (float64(s)/40.0)*(ch.DomainB-ch.DomainA)
			if evalTariffSecondDeriv(ch, probeX) < -1e-4 {
				hasNegCurv = true
				break
			}
		}
		if hasNegCurv {
			nonConvexCnt++
		}

		xs := make([]float64, 2, maxEvals+2)
		ys := make([]float64, 2, maxEvals+2)
		xs[0], xs[1] = ch.DomainA, ch.DomainB
		ys[0], ys[1] = evalNonConvexTariff(ch, xs[0]), evalNonConvexTariff(ch, xs[1])
		evals := 2

		bestX, bestY := xs[0], ys[0]
		if ys[1] < bestY {
			bestX, bestY = xs[1], ys[1]
		}
		lowerBound := math.Inf(-1)

		for evals < maxEvals {
			minToothIdx := 0
			minToothR := math.Inf(1)
			minToothZ := 0.5 * (xs[0] + xs[1])
			for j := 0; j < len(xs)-1; j++ {
				dx := xs[j+1] - xs[j]
				if math.Abs(ys[j+1]-ys[j]) > L*dx+1e-7 {
					lipValidOK = false
				}
				rJ := 0.5*(ys[j]+ys[j+1]) - 0.5*L*dx
				if rJ < minToothR {
					minToothR = rJ
					minToothIdx = j
					minToothZ = 0.5*(xs[j]+xs[j+1]) + (ys[j]-ys[j+1])/(2.0*L)
				}
			}
			lowerBound = minToothR
			if bestY-lowerBound <= gapTol {
				break
			}

			// Clamp z strictly inside (xs[minToothIdx], xs[minToothIdx+1])
			lo, hi := xs[minToothIdx], xs[minToothIdx+1]
			pad := 1e-12 * (hi - lo)
			z := math.Max(lo+pad, math.Min(hi-pad, minToothZ))
			fz := evalNonConvexTariff(ch, z)
			evals++
			if fz < bestY {
				bestY = fz
				bestX = z
			}

			// Insert (z, fz) at minToothIdx + 1
			xs = append(xs, 0)
			ys = append(ys, 0)
			copy(xs[minToothIdx+2:], xs[minToothIdx+1:len(xs)-1])
			copy(ys[minToothIdx+2:], ys[minToothIdx+1:len(ys)-1])
			xs[minToothIdx+1] = z
			ys[minToothIdx+1] = fz
		}

		// Final sawtooth lower bound scan
		minToothR := math.Inf(1)
		for j := 0; j < len(xs)-1; j++ {
			rJ := 0.5*(ys[j]+ys[j+1]) - 0.5*L*(xs[j+1]-xs[j])
			if rJ < minToothR {
				minToothR = rJ
			}
		}
		lowerBound = minToothR
		chGap := math.Max(0.0, bestY-lowerBound)
		if chGap > gapTol*2.0 {
			gapConvOK = false
		}

		localCost := localGradientTrap(ch)
		sav := math.Max(0.0, localCost-bestY)

		totEvals += evals
		totTeeth += len(xs) - 1
		totUpper += bestY
		totLower += lowerBound
		totSavings += sav

		results[idx] = ShubertChannelResult{
			ChannelName:         ch.ChannelName,
			GlobalOptimalUnits:  bestX,
			BestUpperSpendUSD:   bestY,
			SawtoothLowerUSD:    lowerBound,
			CertifiedGapUSD:     chGap,
			LocalTrapSavingsUSD: sav,
			EvaluationsRun:      evals,
		}
	}

	for i := range results {
		results[i].ClampedSpendSharePct = max(4, min(100, int(math.Round((results[i].BestUpperSpendUSD/math.Max(1.0, totUpper))*100.0))))
	}

	totGap := math.Max(0.0, totUpper-totLower)
	trapEscapedOK := totSavings > 1.0
	utilPct := (totUpper / spec.HourlyBudgetCapUSD) * 100.0
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_SHUBERT_PIYAVSKII_GLOBAL_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Shubert-Piyavskii global sawtooth certified: upper=$%.2f/$%.1f/hr (%.1f%%), lower=$%.2f/hr, global_gap=$%.3f, local_trap_saved=$%.2f/hr (%d evals).",
		totUpper, spec.HourlyBudgetCapUSD, utilPct, totLower, totGap, totSavings, totEvals)

	if !lipValidOK || !gapConvOK || totUpper > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_SHUBERT_BUDGET_OR_LIPSCHITZ_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Shubert-Piyavskii global lower/upper budget breach: upper=$%.2f/hr, certified_lower=$%.2f/hr vs cap $%.1f/hr (%.1f%%).",
			totUpper, totLower, spec.HourlyBudgetCapUSD, utilPct)
	} else if utilPct >= 86.0 {
		verdict = "WARN_HIGH_LIPSCHITZ_TEETH_OR_CAP_TIGHT"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Shubert-Piyavskii global optimum near budget ceiling: upper=$%.2f/$%.1f/hr (%.1f%%), lower=$%.2f/hr, local_trap_saved=$%.2f/hr.",
			totUpper, spec.HourlyBudgetCapUSD, utilPct, totLower, totSavings)
	}

	name := spec.SolverName
	if name == "" {
		name = "shubert-piyavskii-global"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("shubertpiyavskii|%s|%s|%d|%d|%.4f|%.4f|%.4f|%s",
		name, preset, m, totEvals, totUpper, totLower, totSavings, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ShubertPiyavskiiReport{
		PlanID:                     "shp_" + digest[:12],
		SolverName:                 name,
		Preset:                     preset,
		ChannelsCount:              m,
		TotalEvaluationsRun:        totEvals,
		TotalSawtoothTeeth:         totTeeth,
		NonConvexChannelsConfirmed: nonConvexCnt,
		TotalBestUpperSpendUSD:     totUpper,
		TotalSawtoothLowerBoundUSD: totLower,
		TotalGlobalOptimalityGap:   totGap,
		TotalLocalTrapSavingsUSD:   totSavings,
		HourlyBudgetCapUSD:         spec.HourlyBudgetCapUSD,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		LipschitzBoundValidOK:      lipValidOK,
		GlobalGapConvergedOK:       gapConvOK,
		NonConvexTrapEscapedOK:     trapEscapedOK,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		ChannelResults:             results,
		Verdict:                    verdict,
		GateShubertSafe:            gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
