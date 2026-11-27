// Package gausskronrod implements Kronrod (1965) & Laurie's (1997, Math. Comp.
// 66:1133-1145) Adaptive Nested G7-K15 Gauss-Kronrod Quadrature, reusing all 7
// Gauss-Legendre abscissae inside a 15-node Kronrod extension for embedded
// |K15 - G7| error control on bursty cloud SLA billing curves.
package gausskronrod

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	// Symmetric non-negative Kronrod K15 abscissae on [0, 1]; indices 1, 3, 5, 7 are the G7 Gauss nodes.
	gk15X = [8]float64{
		0.99145537112081263,
		0.94910791234275852,
		0.86486442335976907,
		0.74153118559939444,
		0.58608723546769113,
		0.40584515137739717,
		0.20778495500789847,
		0.00000000000000000,
	}
	gk15WK = [8]float64{
		0.022935322010529224,
		0.063092092629978553,
		0.10479001032225018,
		0.14065325971552592,
		0.16900472663926790,
		0.19035057806478541,
		0.20443294007529889,
		0.20948214108472783,
	}
	gk15WG = [4]float64{
		0.12948496616886969, // at gk15X[1]
		0.27970539148927667, // at gk15X[3]
		0.38183005050511894, // at gk15X[5]
		0.41795918367346939, // at gk15X[7] = 0
	}
)

// GKPoolSpec defines one regional pool's bursty demand curve r(t) = B + G / (1 + ((t - t0)/w)^2) + A * cos(omega * t).
type GKPoolSpec struct {
	PoolName    string  `json:"pool_name"`
	BaseRate    float64 `json:"base_rate"`
	SpikePeakG  float64 `json:"spike_peak_g"`
	SpikeCenter float64 `json:"spike_center"`
	SpikeWidthW float64 `json:"spike_width_w"`
	WaveAmpA    float64 `json:"wave_amp_a"`
	WaveOmega   float64 `json:"wave_omega"`
	UnitRateUSD float64 `json:"unit_rate_usd"`
}

// GaussKronrodSpec configures a multi-pool adaptive G7-K15 Gauss-Kronrod billing run.
type GaussKronrodSpec struct {
	IntegratorName     string       `json:"integrator_name"`
	Preset             string       `json:"preset"`
	HorizonHoursT      float64      `json:"horizon_hours_t"`
	WindowBudgetCapUSD float64      `json:"window_budget_cap_usd"`
	AbsoluteTolerance  float64      `json:"absolute_tolerance"`
	MaxRecursionDepth  int          `json:"max_recursion_depth"`
	Pools              []GKPoolSpec `json:"pools"`
}

// GKPoolResult summarizes one pool's nested G7-K15 adaptive settlement vs non-nested grids.
type GKPoolResult struct {
	PoolName             string  `json:"pool_name"`
	IntegratedUsageUnits float64 `json:"integrated_usage_units"`
	SettledSpendUSD      float64 `json:"settled_spend_usd"`
	EmbeddedK15G7EstErr  float64 `json:"embedded_k15_g7_est_err"`
	AnalyticAbsError     float64 `json:"analytic_abs_error"`
	PanelsAccepted       int     `json:"panels_accepted"`
	NestedGKEvals        int     `json:"nested_gk_evals"`
	UniformTrapezoidEval int     `json:"uniform_trapezoid_eval"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// GaussKronrodReport summarizes a multi-pool G7-K15 Gauss-Kronrod SLA settlement plan.
type GaussKronrodReport struct {
	PlanID                    string         `json:"plan_id"`
	IntegratorName            string         `json:"integrator_name"`
	Preset                    string         `json:"preset"`
	PoolsCount                int            `json:"pools_count"`
	HorizonHoursT             float64        `json:"horizon_hours_t"`
	TotalNestedGKEvals        int            `json:"total_nested_gk_evals"`
	UnsharedSeparatePairEvals int            `json:"unshared_separate_pair_evals"`
	TotalUniformTrapEvals     int            `json:"total_uniform_trap_evals"`
	SavedEvalsVsUniform       int            `json:"saved_evals_vs_uniform"`
	TotalPanelsAccepted       int            `json:"total_panels_accepted"`
	TotalSettledSpendUSD      float64        `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD        float64        `json:"window_budget_cap_usd"`
	MaxAnalyticAbsError       float64        `json:"max_analytic_abs_error"`
	SpendUtilizationPct       float64        `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int            `json:"clamped_spend_ring_pct"`
	PolynomialDegreeExactOK   bool           `json:"polynomial_degree_exact_ok"`
	AnalyticExactAgreementOK  bool           `json:"analytic_exact_agreement_ok"`
	NestedAbscissaReuseOK     bool           `json:"nested_abscissa_reuse_ok"`
	AssuranceScorePct         int            `json:"assurance_score_pct"`
	Diagnostic                string         `json:"diagnostic"`
	PoolResults               []GKPoolResult `json:"pool_results"`
	Verdict                   string         `json:"verdict"`
	GateGaussKronrodSafe      bool           `json:"gate_gauss_kronrod_safe"`
	ProofDigestSHA256         string         `json:"proof_digest_sha256"`
}

// PresetGaussKronrodSpec returns one of three deterministic 4-pool G7-K15 SLA portfolios on [0, 10h].
func PresetGaussKronrodSpec(preset, integratorName string) GaussKronrodSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "gauss-kronrod-g7k15-v62"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_gauss_kronrod_g7k15_optimal"
	}

	switch p {
	case "sharp_gradient_burst_near_cap_warn":
		return GaussKronrodSpec{
			IntegratorName:     name,
			Preset:             p,
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 700.0,
			AbsoluteTolerance:  1e-8,
			MaxRecursionDepth:  12,
			Pools: []GKPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 4.50, SpikePeakG: 62.0, SpikeCenter: 4.2, SpikeWidthW: 0.035, WaveAmpA: 0.45, WaveOmega: 1.4, UnitRateUSD: 3.85},
				{PoolName: "eu-west-gpu", BaseRate: 3.45, SpikePeakG: 50.0, SpikeCenter: 4.2, SpikeWidthW: 0.035, WaveAmpA: 0.35, WaveOmega: 1.4, UnitRateUSD: 4.80},
				{PoolName: "ap-south-nvme", BaseRate: 4.10, SpikePeakG: 54.0, SpikeCenter: 4.2, SpikeWidthW: 0.035, WaveAmpA: 0.40, WaveOmega: 1.4, UnitRateUSD: 2.95},
				{PoolName: "us-west-egress", BaseRate: 3.05, SpikePeakG: 42.0, SpikeCenter: 4.2, SpikeWidthW: 0.035, WaveAmpA: 0.30, WaveOmega: 1.4, UnitRateUSD: 3.10},
			},
		}

	case "sustained_spike_budget_cap_breach":
		return GaussKronrodSpec{
			IntegratorName:     name,
			Preset:             p,
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 560.0,
			AbsoluteTolerance:  1e-8,
			MaxRecursionDepth:  12,
			Pools: []GKPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 5.20, SpikePeakG: 75.0, SpikeCenter: 4.2, SpikeWidthW: 0.045, WaveAmpA: 0.50, WaveOmega: 1.4, UnitRateUSD: 3.95},
				{PoolName: "eu-west-gpu", BaseRate: 4.05, SpikePeakG: 62.0, SpikeCenter: 4.2, SpikeWidthW: 0.045, WaveAmpA: 0.40, WaveOmega: 1.4, UnitRateUSD: 4.95},
				{PoolName: "ap-south-nvme", BaseRate: 4.70, SpikePeakG: 66.0, SpikeCenter: 4.2, SpikeWidthW: 0.045, WaveAmpA: 0.45, WaveOmega: 1.4, UnitRateUSD: 3.05},
				{PoolName: "us-west-egress", BaseRate: 3.55, SpikePeakG: 52.0, SpikeCenter: 4.2, SpikeWidthW: 0.045, WaveAmpA: 0.35, WaveOmega: 1.4, UnitRateUSD: 3.15},
			},
		}

	default:
		return GaussKronrodSpec{
			IntegratorName:     name,
			Preset:             "certified_gauss_kronrod_g7k15_optimal",
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 700.0,
			AbsoluteTolerance:  1e-8,
			MaxRecursionDepth:  12,
			Pools: []GKPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 3.20, SpikePeakG: 38.0, SpikeCenter: 4.2, SpikeWidthW: 0.055, WaveAmpA: 0.35, WaveOmega: 1.2, UnitRateUSD: 3.85},
				{PoolName: "eu-west-gpu", BaseRate: 2.50, SpikePeakG: 31.0, SpikeCenter: 4.2, SpikeWidthW: 0.055, WaveAmpA: 0.28, WaveOmega: 1.2, UnitRateUSD: 4.80},
				{PoolName: "ap-south-nvme", BaseRate: 2.95, SpikePeakG: 33.5, SpikeCenter: 4.2, SpikeWidthW: 0.055, WaveAmpA: 0.30, WaveOmega: 1.2, UnitRateUSD: 2.95},
				{PoolName: "us-west-egress", BaseRate: 2.30, SpikePeakG: 26.0, SpikeCenter: 4.2, SpikeWidthW: 0.055, WaveAmpA: 0.24, WaveOmega: 1.2, UnitRateUSD: 3.10},
			},
		}
	}
}

func evalGKRate(pl GKPoolSpec, t float64) float64 {
	u := (t - pl.SpikeCenter) / pl.SpikeWidthW
	return pl.BaseRate + pl.SpikePeakG/(1.0+u*u) + pl.WaveAmpA*math.Cos(pl.WaveOmega*t)
}

func exactGKIntegral(pl GKPoolSpec, T float64) float64 {
	lorentz := pl.SpikePeakG * pl.SpikeWidthW * (math.Atan((T-pl.SpikeCenter)/pl.SpikeWidthW) + math.Atan(pl.SpikeCenter/pl.SpikeWidthW))
	wave := 0.0
	if math.Abs(pl.WaveOmega) > 1e-12 {
		wave = pl.WaveAmpA * math.Sin(pl.WaveOmega*T) / pl.WaveOmega
	} else {
		wave = pl.WaveAmpA * T
	}
	return pl.BaseRate*T + lorentz + wave
}

func panelG7K15(fn func(float64) float64, a, b float64) (float64, float64) {
	mid := 0.5 * (a + b)
	half := 0.5 * (b - a)
	fCenter := fn(mid)
	resK := gk15WK[7] * fCenter
	resG := gk15WG[3] * fCenter

	for j := 0; j < 7; j++ {
		dx := half * gk15X[j]
		fSum := fn(mid-dx) + fn(mid+dx)
		resK += gk15WK[j] * fSum
		if j%2 == 1 {
			resG += gk15WG[j/2] * fSum
		}
	}
	k15 := resK * half
	g7 := resG * half
	return k15, math.Abs(k15 - g7)
}

func adaptiveG7K15(fn func(float64) float64, a, b, eps float64, depth, maxDepth int, evals, panels *int, estErr *float64) float64 {
	k15, errEst := panelG7K15(fn, a, b)
	*evals += 15
	if depth >= maxDepth || errEst <= eps {
		*panels++
		*estErr += errEst
		return k15
	}
	m := 0.5 * (a + b)
	return adaptiveG7K15(fn, a, m, 0.5*eps, depth+1, maxDepth, evals, panels, estErr) +
		adaptiveG7K15(fn, m, b, 0.5*eps, depth+1, maxDepth, evals, panels, estErr)
}

func verifyDegreeExactness() bool {
	// G7 exact up to deg 13 (test x^12 on [-1,1] -> 2/13), K15 exact up to deg 23 (test x^22 -> 2/23)
	k12, err12 := panelG7K15(func(x float64) float64 { return math.Pow(x, 12) }, -1.0, 1.0)
	k22, _ := panelG7K15(func(x float64) float64 { return math.Pow(x, 22) }, -1.0, 1.0)
	return math.Abs(k12-2.0/13.0) < 1e-13 && err12 < 1e-13 && math.Abs(k22-2.0/23.0) < 1e-13
}

// SolveGaussKronrod executes nested G7-K15 adaptive SLA integration across all pools.
func SolveGaussKronrod(spec GaussKronrodSpec) (*GaussKronrodReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("gausskronrod: integrator_name is required")
	}
	if len(spec.Pools) < 1 {
		return nil, errors.New("gausskronrod: at least 1 pool is required")
	}
	if spec.HorizonHoursT <= 0 || spec.WindowBudgetCapUSD <= 0 || spec.AbsoluteTolerance <= 0 || spec.MaxRecursionDepth < 2 {
		return nil, errors.New("gausskronrod: invalid horizon, budget cap, tolerance, or max_recursion_depth")
	}

	polyExactOK := verifyDegreeExactness()
	T := spec.HorizonHoursT
	results := make([]GKPoolResult, len(spec.Pools))

	totalNestedEvals := 0
	totalPanels := 0
	totalUnifEvals := 0
	totalSpend := 0.0
	maxAbsErr := 0.0
	analyticOK := true

	for idx, pl := range spec.Pools {
		if pl.UnitRateUSD <= 0 || pl.SpikeWidthW <= 0 {
			return nil, fmt.Errorf("gausskronrod: invalid rate or spike_width_w on pool %q", pl.PoolName)
		}

		exactI := exactGKIntegral(pl, T)
		evals := 0
		panels := 0
		estErr := 0.0
		fn := func(t float64) float64 { return evalGKRate(pl, t) }
		val := adaptiveG7K15(fn, 0, T, spec.AbsoluteTolerance, 1, min(14, spec.MaxRecursionDepth), &evals, &panels, &estErr)

		absErr := math.Abs(val - exactI)
		if absErr > maxAbsErr {
			maxAbsErr = absErr
		}
		if absErr > 1e-6*math.Max(1.0, math.Abs(exactI)) {
			analyticOK = false
		}

		// Benchmark uniform trapezoid evaluations up to 4096 panels (4097 evals)
		fa := fn(0)
		fb := fn(T)
		unifEvals := 2
		for k := 2; k <= 12; k++ {
			nP := 1 << k
			h := T / float64(nP)
			sumMid := 0.0
			for i := 1; i < nP; i++ {
				sumMid += fn(float64(i) * h)
			}
			trap := h * (0.5*(fa+fb) + sumMid)
			unifEvals = nP + 1
			if math.Abs(trap-exactI) <= spec.AbsoluteTolerance {
				break
			}
		}

		spend := val * pl.UnitRateUSD
		totalSpend += spend
		totalNestedEvals += evals
		totalPanels += panels
		totalUnifEvals += unifEvals

		results[idx] = GKPoolResult{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: math.Round(val*10000) / 10000,
			SettledSpendUSD:      math.Round(spend*100) / 100,
			EmbeddedK15G7EstErr:  estErr,
			AnalyticAbsError:     absErr,
			PanelsAccepted:       panels,
			NestedGKEvals:        evals,
			UniformTrapezoidEval: unifEvals,
		}
	}

	for i := range results {
		denom := math.Max(1.0, totalSpend)
		results[i].ClampedSpendSharePct = max(0, min(100, int(math.Round(results[i].SettledSpendUSD*100.0/denom))))
	}

	// Without nested Kronrod abscissa reuse, separate 7-pt + 15-pt rules take 22 evals/panel instead of 15!
	unsharedEvals := (totalNestedEvals / 15) * 22
	nestedReuseOK := totalNestedEvals < unsharedEvals && totalNestedEvals < totalUnifEvals
	savedVsUnif := max(0, totalUnifEvals-totalNestedEvals)

	utilPct := totalSpend * 100.0 / spec.WindowBudgetCapUSD
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_GAUSS_KRONROD_G7K15_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !polyExactOK || !analyticOK || totalSpend > spec.WindowBudgetCapUSD {
		verdict = "VIOLATED_GAUSS_KRONROD_BUDGET_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Gauss-Kronrod G7-K15 budget breach on %s: spend=$%.2f > $%.2f cap (%.1f%%), err=%.2e.",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, maxAbsErr)
	} else if utilPct >= 85.0 {
		verdict = "WARN_GAUSS_KRONROD_SHARP_GRADIENT_NEAR_CAP"
		gateSafe = true
		score = 87
		diag = fmt.Sprintf("Gauss-Kronrod sharp burst near cap on %s: spend=$%.2f/$%.2f (%.1f%%), %d vs %d evals.",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, totalNestedEvals, totalUnifEvals)
	} else {
		diag = fmt.Sprintf("Certified G7-K15 Gauss-Kronrod on %s: spend=$%.2f/$%.2f (%.1f%%), %d nested vs %d unshared / %d trap evals.",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, totalNestedEvals, unsharedEvals, totalUnifEvals)
	}

	canon := fmt.Sprintf("gausskronrod|v1|%s|%s|%d|%d|%d|%d|%.2f|%.4e|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Pools), totalNestedEvals, unsharedEvals, totalPanels,
		totalSpend, maxAbsErr, polyExactOK, analyticOK, nestedReuseOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &GaussKronrodReport{
		PlanID:                    "gkr_" + digest[:12],
		IntegratorName:            name,
		Preset:                    spec.Preset,
		PoolsCount:                len(spec.Pools),
		HorizonHoursT:             T,
		TotalNestedGKEvals:        totalNestedEvals,
		UnsharedSeparatePairEvals: unsharedEvals,
		TotalUniformTrapEvals:     totalUnifEvals,
		SavedEvalsVsUniform:       savedVsUnif,
		TotalPanelsAccepted:       totalPanels,
		TotalSettledSpendUSD:      math.Round(totalSpend*100) / 100,
		WindowBudgetCapUSD:        spec.WindowBudgetCapUSD,
		MaxAnalyticAbsError:       maxAbsErr,
		SpendUtilizationPct:       math.Round(utilPct*10) / 10,
		ClampedSpendRingPct:       clampedRingPct,
		PolynomialDegreeExactOK:   polyExactOK,
		AnalyticExactAgreementOK:  analyticOK,
		NestedAbscissaReuseOK:     nestedReuseOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		PoolResults:               results,
		Verdict:                   verdict,
		GateGaussKronrodSafe:      gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
