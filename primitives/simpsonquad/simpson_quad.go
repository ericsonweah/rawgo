// Package simpsonquad implements McKeeman (1962) & Lyness's (1969, JACM 16(3):483-495)
// Adaptive Simpson's Rule with 1/15 Richardson local error control for localized
// cloud burst-tariff SLA settlement curves.
package simpsonquad

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SimpsonPoolSpec defines one regional pool's localized Lorentzian burst curve r(t) = B + G / (1 + ((t - t0)/w)^2).
type SimpsonPoolSpec struct {
	PoolName    string  `json:"pool_name"`
	BaseRate    float64 `json:"base_rate"`
	SpikePeakG  float64 `json:"spike_peak_g"`
	SpikeCenter float64 `json:"spike_center"`
	SpikeWidthW float64 `json:"spike_width_w"`
	UnitRateUSD float64 `json:"unit_rate_usd"`
}

// SimpsonQuadSpec configures a multi-pool Lyness Adaptive Simpson billing run.
type SimpsonQuadSpec struct {
	IntegratorName     string            `json:"integrator_name"`
	Preset             string            `json:"preset"`
	HorizonHoursT      float64           `json:"horizon_hours_t"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
	AbsoluteTolerance  float64           `json:"absolute_tolerance"`
	MaxRecursionDepth  int               `json:"max_recursion_depth"`
	Pools              []SimpsonPoolSpec `json:"pools"`
}

// SimpsonPoolResult summarizes one pool's adaptive subinterval settlement vs uniform Simpson grid.
type SimpsonPoolResult struct {
	PoolName             string  `json:"pool_name"`
	IntegratedUsageUnits float64 `json:"integrated_usage_units"`
	SettledSpendUSD      float64 `json:"settled_spend_usd"`
	AnalyticAbsError     float64 `json:"analytic_abs_error"`
	SubintervalsAccepted int     `json:"subintervals_accepted"`
	MaxDepthUsed         int     `json:"max_depth_used"`
	AdaptiveFuncEvals    int     `json:"adaptive_func_evals"`
	UniformSimpsonEvals  int     `json:"uniform_simpson_evals"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// SimpsonQuadReport summarizes a multi-pool Lyness Adaptive Simpson settlement plan.
type SimpsonQuadReport struct {
	PlanID                   string              `json:"plan_id"`
	IntegratorName           string              `json:"integrator_name"`
	Preset                   string              `json:"preset"`
	PoolsCount               int                 `json:"pools_count"`
	HorizonHoursT            float64             `json:"horizon_hours_t"`
	TotalAdaptiveEvals       int                 `json:"total_adaptive_evals"`
	TotalUniformSimpsonEvals int                 `json:"total_uniform_simpson_evals"`
	SavedEvalsVsUniform      int                 `json:"saved_evals_vs_uniform"`
	TotalLeafSubintervals    int                 `json:"total_leaf_subintervals"`
	MaxAdaptiveDepthReached  int                 `json:"max_adaptive_depth_reached"`
	TotalSettledSpendUSD     float64             `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD       float64             `json:"window_budget_cap_usd"`
	MaxAnalyticAbsError      float64             `json:"max_analytic_abs_error"`
	SpendUtilizationPct      float64             `json:"spend_utilization_pct"`
	ClampedSpendRingPct      int                 `json:"clamped_spend_ring_pct"`
	AnalyticLorentzExactOK   bool                `json:"analytic_lorentz_exact_ok"`
	AdaptiveMeshGainVerified bool                `json:"adaptive_mesh_gain_verified"`
	AssuranceScorePct        int                 `json:"assurance_score_pct"`
	Diagnostic               string              `json:"diagnostic"`
	PoolResults              []SimpsonPoolResult `json:"pool_results"`
	Verdict                  string              `json:"verdict"`
	GateSimpsonSafe          bool                `json:"gate_simpson_safe"`
	ProofDigestSHA256        string              `json:"proof_digest_sha256"`
}

// PresetSimpsonQuadSpec returns one of three deterministic 4-pool Lorentzian burst portfolios on [0, 10h].
func PresetSimpsonQuadSpec(preset, integratorName string) SimpsonQuadSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "lyness-adaptive-simpson-v61"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_lyness_adaptive_simpson_optimal"
	}

	switch p {
	case "sharp_localized_burst_spike_near_cap_warn":
		// Sharp w=0.025 flash-crowd spike concentrates subdivisions near t0=3.7h (~$625 / $680 = 91.9% warn band)!
		return SimpsonQuadSpec{
			IntegratorName:     name,
			Preset:             p,
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 680.0,
			AbsoluteTolerance:  1e-6,
			MaxRecursionDepth:  16,
			Pools: []SimpsonPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 4.35, SpikePeakG: 89.6, SpikeCenter: 3.7, SpikeWidthW: 0.025, UnitRateUSD: 3.85},
				{PoolName: "eu-west-gpu", BaseRate: 3.35, SpikePeakG: 70.4, SpikeCenter: 3.7, SpikeWidthW: 0.025, UnitRateUSD: 4.80},
				{PoolName: "ap-south-nvme", BaseRate: 4.00, SpikePeakG: 76.8, SpikeCenter: 3.7, SpikeWidthW: 0.025, UnitRateUSD: 2.95},
				{PoolName: "us-west-egress", BaseRate: 2.95, SpikePeakG: 60.8, SpikeCenter: 3.7, SpikeWidthW: 0.025, UnitRateUSD: 3.10},
			},
		}

	case "extreme_spike_surge_budget_cap_breach":
		return SimpsonQuadSpec{
			IntegratorName:     name,
			Preset:             p,
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 550.0,
			AbsoluteTolerance:  1e-6,
			MaxRecursionDepth:  16,
			Pools: []SimpsonPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 5.10, SpikePeakG: 100.0, SpikeCenter: 3.7, SpikeWidthW: 0.035, UnitRateUSD: 3.95},
				{PoolName: "eu-west-gpu", BaseRate: 4.00, SpikePeakG: 81.5, SpikeCenter: 3.7, SpikeWidthW: 0.035, UnitRateUSD: 4.95},
				{PoolName: "ap-south-nvme", BaseRate: 4.65, SpikePeakG: 88.0, SpikeCenter: 3.7, SpikeWidthW: 0.035, UnitRateUSD: 3.05},
				{PoolName: "us-west-egress", BaseRate: 3.50, SpikePeakG: 69.0, SpikeCenter: 3.7, SpikeWidthW: 0.035, UnitRateUSD: 3.15},
			},
		}

	default:
		// Certified localized w=0.04 burst near t0=3.7h (~$466.5 / $680 = 68.6% safe), adaptive mesh saves >75% evals vs uniform Simpson!
		return SimpsonQuadSpec{
			IntegratorName:     name,
			Preset:             "certified_lyness_adaptive_simpson_optimal",
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 680.0,
			AbsoluteTolerance:  1e-6,
			MaxRecursionDepth:  15,
			Pools: []SimpsonPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 3.10, SpikePeakG: 50.0, SpikeCenter: 3.7, SpikeWidthW: 0.04, UnitRateUSD: 3.85},
				{PoolName: "eu-west-gpu", BaseRate: 2.40, SpikePeakG: 40.6, SpikeCenter: 3.7, SpikeWidthW: 0.04, UnitRateUSD: 4.80},
				{PoolName: "ap-south-nvme", BaseRate: 2.85, SpikePeakG: 43.75, SpikeCenter: 3.7, SpikeWidthW: 0.04, UnitRateUSD: 2.95},
				{PoolName: "us-west-egress", BaseRate: 2.25, SpikePeakG: 34.4, SpikeCenter: 3.7, SpikeWidthW: 0.04, UnitRateUSD: 3.10},
			},
		}
	}
}

func evalBurstRate(pl SimpsonPoolSpec, t float64) float64 {
	u := (t - pl.SpikeCenter) / pl.SpikeWidthW
	return pl.BaseRate + pl.SpikePeakG/(1.0+u*u)
}

func exactLorentzIntegral(pl SimpsonPoolSpec, horizonT float64) float64 {
	return pl.BaseRate*horizonT + pl.SpikePeakG*pl.SpikeWidthW*(math.Atan((horizonT-pl.SpikeCenter)/pl.SpikeWidthW)+math.Atan(pl.SpikeCenter/pl.SpikeWidthW))
}

func adaptiveSimpsonRec(pl SimpsonPoolSpec, a, b, fa, fm, fb, whole, eps float64, depth, maxDepth int, evals, leaves, peakDepth *int) float64 {
	if depth > *peakDepth {
		*peakDepth = depth
	}
	m := 0.5 * (a + b)
	l := 0.5 * (a + m)
	r := 0.5 * (m + b)
	fl := evalBurstRate(pl, l)
	fr := evalBurstRate(pl, r)
	*evals += 2

	leftS := ((m - a) / 6.0) * (fa + 4.0*fl + fm)
	rightS := ((b - m) / 6.0) * (fm + 4.0*fr + fb)
	delta := leftS + rightS - whole

	if depth >= maxDepth || math.Abs(delta) <= 15.0*eps {
		*leaves += 2
		return leftS + rightS + delta/15.0
	}
	return adaptiveSimpsonRec(pl, a, m, fa, fl, fm, leftS, 0.5*eps, depth+1, maxDepth, evals, leaves, peakDepth) +
		adaptiveSimpsonRec(pl, m, b, fm, fr, fb, rightS, 0.5*eps, depth+1, maxDepth, evals, leaves, peakDepth)
}

// SolveSimpsonQuad integrates multi-pool bursty SLA curves via Lyness Adaptive Simpson bisection.
func SolveSimpsonQuad(spec SimpsonQuadSpec) (*SimpsonQuadReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("simpsonquad: integrator_name is required")
	}
	if len(spec.Pools) < 1 {
		return nil, errors.New("simpsonquad: at least 1 pool is required")
	}
	if spec.HorizonHoursT <= 0 || spec.WindowBudgetCapUSD <= 0 || spec.AbsoluteTolerance <= 0 || spec.MaxRecursionDepth < 4 {
		return nil, errors.New("simpsonquad: invalid horizon, budget cap, tolerance, or max_recursion_depth")
	}

	results := make([]SimpsonPoolResult, len(spec.Pools))
	totalAdapEvals := 0
	totalUnifEvals := 0
	totalLeaves := 0
	maxDepthGlobal := 0
	totalSpend := 0.0
	maxAbsErr := 0.0
	analyticOK := true

	T := spec.HorizonHoursT

	for idx, pl := range spec.Pools {
		if pl.UnitRateUSD <= 0 || pl.SpikeWidthW <= 0 {
			return nil, fmt.Errorf("simpsonquad: invalid rate or spike_width_w on pool %q", pl.PoolName)
		}

		exactI := exactLorentzIntegral(pl, T)
		fa := evalBurstRate(pl, 0)
		fm := evalBurstRate(pl, 0.5*T)
		fb := evalBurstRate(pl, T)
		whole := (T / 6.0) * (fa + 4.0*fm + fb)

		evals := 3
		leaves := 0
		peakDepth := 0
		val := adaptiveSimpsonRec(pl, 0, T, fa, fm, fb, whole, spec.AbsoluteTolerance, 1, min(18, spec.MaxRecursionDepth), &evals, &leaves, &peakDepth)

		if peakDepth > maxDepthGlobal {
			maxDepthGlobal = peakDepth
		}
		absErr := math.Abs(val - exactI)
		if absErr > maxAbsErr {
			maxAbsErr = absErr
		}
		if absErr > 1e-5*math.Max(1.0, math.Abs(exactI)) {
			analyticOK = false
		}

		// Benchmark uniform composite Simpson's rule across N = 2^k panels up to 4096 panels (4097 evals)
		unifEvals := 3
		for k := 2; k <= 12; k++ {
			nPanels := 1 << k // even
			h := T / float64(nPanels)
			sumOdd := 0.0
			sumEven := 0.0
			for i := 1; i < nPanels; i++ {
				v := evalBurstRate(pl, float64(i)*h)
				if i%2 == 1 {
					sumOdd += v
				} else {
					sumEven += v
				}
			}
			unifVal := (h / 3.0) * (fa + fb + 4.0*sumOdd + 2.0*sumEven)
			unifEvals = nPanels + 1
			if math.Abs(unifVal-exactI) <= spec.AbsoluteTolerance {
				break
			}
		}

		spend := val * pl.UnitRateUSD
		totalSpend += spend
		totalAdapEvals += evals
		totalUnifEvals += unifEvals
		totalLeaves += leaves

		results[idx] = SimpsonPoolResult{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: math.Round(val*10000) / 10000,
			SettledSpendUSD:      math.Round(spend*100) / 100,
			AnalyticAbsError:     absErr,
			SubintervalsAccepted: leaves,
			MaxDepthUsed:         peakDepth,
			AdaptiveFuncEvals:    evals,
			UniformSimpsonEvals:  unifEvals,
		}
	}

	for i := range results {
		denom := math.Max(1.0, totalSpend)
		results[i].ClampedSpendSharePct = max(0, min(100, int(math.Round(results[i].SettledSpendUSD*100.0/denom))))
	}

	savedEvals := max(0, totalUnifEvals-totalAdapEvals)
	gainOK := totalAdapEvals < totalUnifEvals
	utilPct := totalSpend * 100.0 / spec.WindowBudgetCapUSD
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_LYNESS_ADAPTIVE_SIMPSON_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !analyticOK || totalSpend > spec.WindowBudgetCapUSD {
		verdict = "VIOLATED_SIMPSON_SPIKE_BUDGET_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Adaptive Simpson spike budget breach on %s: spend=$%.2f vs $%.2f cap (%.1f%%), err=%.2e.",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, maxAbsErr)
	} else if utilPct >= 85.0 {
		verdict = "WARN_SIMPSON_SHARP_SPIKE_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Adaptive Simpson sharp spike near cap on %s: spend=$%.2f/$%.2f (%.1f%%), %d vs %d unif evals (depth=%d).",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, totalAdapEvals, totalUnifEvals, maxDepthGlobal)
	} else {
		diag = fmt.Sprintf("Certified Lyness Adaptive Simpson on %s: spend=$%.2f/$%.2f (%.1f%%), %d vs %d unif evals (-%d).",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, totalAdapEvals, totalUnifEvals, savedEvals)
	}

	canon := fmt.Sprintf("simpsonquad|v1|%s|%s|%d|%d|%d|%d|%d|%.2f|%.4e|%t|%t|%s",
		name, spec.Preset, len(spec.Pools), totalAdapEvals, totalUnifEvals,
		totalLeaves, maxDepthGlobal, totalSpend, maxAbsErr, analyticOK, gainOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SimpsonQuadReport{
		PlanID:                   "smp_" + digest[:12],
		IntegratorName:           name,
		Preset:                   spec.Preset,
		PoolsCount:               len(spec.Pools),
		HorizonHoursT:            T,
		TotalAdaptiveEvals:       totalAdapEvals,
		TotalUniformSimpsonEvals: totalUnifEvals,
		SavedEvalsVsUniform:      savedEvals,
		TotalLeafSubintervals:    totalLeaves,
		MaxAdaptiveDepthReached:  maxDepthGlobal,
		TotalSettledSpendUSD:     math.Round(totalSpend*100) / 100,
		WindowBudgetCapUSD:       spec.WindowBudgetCapUSD,
		MaxAnalyticAbsError:      maxAbsErr,
		SpendUtilizationPct:      math.Round(utilPct*10) / 10,
		ClampedSpendRingPct:      clampedRingPct,
		AnalyticLorentzExactOK:   analyticOK,
		AdaptiveMeshGainVerified: gainOK,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		PoolResults:              results,
		Verdict:                  verdict,
		GateSimpsonSafe:          gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
