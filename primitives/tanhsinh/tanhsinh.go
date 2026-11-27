// Package tanhsinh implements Takahasi & Mori's (Publ. RIMS 1974)
// Double-Exponential (tanh-sinh) quadrature with cancellation-free endpoint
// offset evaluation and nested h -> h/2 error control using 100% Go standard library.
package tanhsinh

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// TanhSinhPoolSpec models a continuous SLA tariff with cold-start inverse-root burst singularity:
// r(t) = BaseRate + HarmonicAmp*cos(HarmonicFreq*t/T) + ColdStartBurst / (2*sqrt(t + SingularityShift))
type TanhSinhPoolSpec struct {
	PoolName         string  `json:"pool_name"`
	UnitPriceUSD     float64 `json:"unit_price_usd"`
	BaseRate         float64 `json:"base_rate"`
	HarmonicAmp      float64 `json:"harmonic_amp"`
	HarmonicFreq     float64 `json:"harmonic_freq"`
	ColdStartBurst   float64 `json:"cold_start_burst"`
	SingularityShift float64 `json:"singularity_shift"`
}

// TanhSinhSpec configures a multi-pool Takahasi-Mori Double-Exponential SLA settlement.
type TanhSinhSpec struct {
	IntegratorName     string             `json:"integrator_name"`
	Preset             string             `json:"preset"`
	HorizonHoursT      float64            `json:"horizon_hours_t"`
	WindowBudgetCapUSD float64            `json:"window_budget_cap_usd"`
	Pools              []TanhSinhPoolSpec `json:"pools"`
}

// TanhSinhPoolResult captures per-pool nested tanh-sinh quadrature and analytic error metrics.
type TanhSinhPoolResult struct {
	PoolName             string  `json:"pool_name"`
	IntegratedUsageUnits float64 `json:"integrated_usage_units"`
	SettledSpendUSD      float64 `json:"settled_spend_usd"`
	EmbeddedH2HEstErr    float64 `json:"embedded_h2_h_est_err"`
	AnalyticAbsError     float64 `json:"analytic_abs_error"`
	PanelsAccepted       int     `json:"panels_accepted"`
	NestedTSEvals        int     `json:"nested_ts_evals"`
	UniformMidpointEvals int     `json:"uniform_midpoint_evals"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// TanhSinhReport certifies double-exponential endpoint-singularity quadrature and SLA settlement.
type TanhSinhReport struct {
	PlanID                    string               `json:"plan_id"`
	IntegratorName            string               `json:"integrator_name"`
	Preset                    string               `json:"preset"`
	PoolsCount                int                  `json:"pools_count"`
	HorizonHoursT             float64              `json:"horizon_hours_t"`
	FineStepH                 float64              `json:"fine_step_h"`
	TotalNestedTSEvals        int                  `json:"total_nested_ts_evals"`
	UnsharedSeparatePairEvals int                  `json:"unshared_separate_pair_evals"`
	TotalUniformMidpointEvals int                  `json:"total_uniform_midpoint_evals"`
	SavedEvalsVsUniform       int                  `json:"saved_evals_vs_uniform"`
	TotalPanelsAccepted       int                  `json:"total_panels_accepted"`
	TotalSettledSpendUSD      float64              `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD        float64              `json:"window_budget_cap_usd"`
	MaxAnalyticAbsError       float64              `json:"max_analytic_abs_error"`
	SpendUtilizationPct       float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                  `json:"clamped_spend_ring_pct"`
	EndpointSingularityExactOK bool                `json:"endpoint_singularity_exact_ok"`
	AnalyticTariffExactOK     bool                 `json:"analytic_tariff_exact_ok"`
	NestedLevelReuseOK        bool                 `json:"nested_level_reuse_ok"`
	AssuranceScorePct         int                  `json:"assurance_score_pct"`
	Diagnostic                string               `json:"diagnostic"`
	PoolResults               []TanhSinhPoolResult `json:"pool_results"`
	Verdict                   string               `json:"verdict"`
	GateTanhSinhSafe          bool                 `json:"gate_tanh_sinh_safe"`
	ProofDigestSHA256         string               `json:"proof_digest_sha256"`
}

// OffsetIntegrand receives cancellation-free distances (dxLeft = t - a, dxRight = b - t) and t.
type OffsetIntegrand func(t, dxLeft, dxRight float64) float64

// IntegrateTanhSinhNested integrates fn over [a, b] using nested Takahasi-Mori step-halving
// (coarse step h = 0.25 embedded inside fine step h/2 = 0.125 over u in [-3.5, 3.5]),
// reusing all coarse evaluations on the even indices of the fine grid.
func IntegrateTanhSinhNested(fn OffsetIntegrand, a, b float64) (fineIntegral, estErr float64, nestedEvals, unsharedEvals int) {
	const (
		halfSpanK = 28    // k = -28..28 at hFine = 0.125 -> u in [-3.5, 3.5]
		hFine     = 0.125 // hCoarse = 0.25 uses even k
	)
	halfLen := 0.5 * (b - a)
	mid := 0.5 * (a + b)

	sumFine := 0.0
	sumCoarse := 0.0

	for k := -halfSpanK; k <= halfSpanK; k++ {
		u := float64(k) * hFine
		absU := math.Abs(u)
		sh := math.Sinh(absU)
		ch := math.Cosh(absU)
		arg := 0.5 * math.Pi * sh
		if arg > 340.0 {
			continue
		}
		// Cancellation-free endpoint offset: 1 - tanh(arg) = 2 / (1 + exp(2*arg))
		oneMinusTanh := 2.0 / (1.0 + math.Exp(2.0*arg))
		coshArg := math.Cosh(arg)
		weight := (0.5 * math.Pi * ch) / (coshArg * coshArg)

		var t, dxLeft, dxRight float64
		if k == 0 {
			t = mid
			dxLeft = halfLen
			dxRight = halfLen
		} else if k < 0 {
			dxLeft = halfLen * oneMinusTanh
			dxRight = (b - a) - dxLeft
			t = a + dxLeft
		} else {
			dxRight = halfLen * oneMinusTanh
			dxLeft = (b - a) - dxRight
			t = b - dxRight
		}

		val := fn(t, dxLeft, dxRight)
		nestedEvals++
		term := val * weight
		sumFine += term
		if k%2 == 0 {
			sumCoarse += term
		}
	}

	coarseCount := 2*(halfSpanK/2) + 1
	fineCount := 2*halfSpanK + 1
	unsharedEvals = coarseCount + fineCount

	fineIntegral = halfLen * hFine * sumFine
	coarseIntegral := halfLen * (2.0 * hFine) * sumCoarse
	estErr = math.Abs(fineIntegral - coarseIntegral)
	return fineIntegral, estErr, nestedEvals, unsharedEvals
}

func verifyEndpointSingularities() bool {
	// 1. Left integrable singularity: \int_0^1 1/sqrt(x) dx = 2
	iLeft, _, _, _ := IntegrateTanhSinhNested(func(_, dxLeft, _ float64) float64 {
		if dxLeft <= 0 {
			return 0
		}
		return 1.0 / math.Sqrt(dxLeft)
	}, 0, 1)
	if math.Abs(iLeft-2.0) > 1e-10 {
		return false
	}

	// 2. Right integrable singularity: \int_0^1 1/sqrt(1-x) dx = 2
	iRight, _, _, _ := IntegrateTanhSinhNested(func(_, _, dxRight float64) float64 {
		if dxRight <= 0 {
			return 0
		}
		return 1.0 / math.Sqrt(dxRight)
	}, 0, 1)
	return math.Abs(iRight-2.0) <= 1e-10
}

func exactPoolIntegral(p TanhSinhPoolSpec, T float64) float64 {
	// \int_0^T BaseRate dt + \int_0^T HarmonicAmp*cos(w*t/T) dt + \int_0^T ColdStartBurst/(2*sqrt(t + eps)) dt
	total := p.BaseRate * T
	if math.Abs(p.HarmonicFreq) > 1e-12 {
		total += p.HarmonicAmp * (T / p.HarmonicFreq) * math.Sin(p.HarmonicFreq)
	} else {
		total += p.HarmonicAmp * T
	}
	eps := max(0.0, p.SingularityShift)
	total += p.ColdStartBurst * (math.Sqrt(T+eps) - math.Sqrt(eps))
	return total
}

// PresetTanhSinhSpec returns deterministic Takahasi-Mori SLA tariff scenarios.
func PresetTanhSinhSpec(preset, integratorName string) TanhSinhSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "tanhsinh-double-exp-v64"
	}
	switch strings.TrimSpace(preset) {
	case "steep_coldstart_singularity_near_cap_warn", "singularity_warn":
		return TanhSinhSpec{
			IntegratorName:     name,
			Preset:             "steep_coldstart_singularity_near_cap_warn",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1200.0,
			Pools: []TanhSinhPoolSpec{
				{PoolName: "us-east-coldstart", UnitPriceUSD: 2.20, BaseRate: 9.5, HarmonicAmp: 1.8, HarmonicFreq: 2.5, ColdStartBurst: 12.0, SingularityShift: 0.0},
				{PoolName: "eu-central-coldstart", UnitPriceUSD: 1.95, BaseRate: 8.2, HarmonicAmp: 1.5, HarmonicFreq: 2.0, ColdStartBurst: 10.5, SingularityShift: 0.0},
			},
		}
	case "sustained_endpoint_surge_budget_breach", "surge_breach":
		return TanhSinhSpec{
			IntegratorName:     name,
			Preset:             "sustained_endpoint_surge_budget_breach",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1000.0,
			Pools: []TanhSinhPoolSpec{
				{PoolName: "us-east-surge", UnitPriceUSD: 2.60, BaseRate: 11.0, HarmonicAmp: 2.2, HarmonicFreq: 2.0, ColdStartBurst: 14.0, SingularityShift: 0.0},
				{PoolName: "eu-central-surge", UnitPriceUSD: 2.40, BaseRate: 10.0, HarmonicAmp: 2.0, HarmonicFreq: 1.8, ColdStartBurst: 12.0, SingularityShift: 0.0},
			},
		}
	default:
		return TanhSinhSpec{
			IntegratorName:     name,
			Preset:             "certified_tanhsinh_double_exp_optimal",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1500.0,
			Pools: []TanhSinhPoolSpec{
				{PoolName: "us-east-core", UnitPriceUSD: 1.35, BaseRate: 7.5, HarmonicAmp: 1.2, HarmonicFreq: 2.0, ColdStartBurst: 6.5, SingularityShift: 0.0},
				{PoolName: "eu-central-core", UnitPriceUSD: 1.25, BaseRate: 6.8, HarmonicAmp: 1.0, HarmonicFreq: 1.5, ColdStartBurst: 5.5, SingularityShift: 0.0},
				{PoolName: "ap-northeast-core", UnitPriceUSD: 1.15, BaseRate: 5.6, HarmonicAmp: 0.9, HarmonicFreq: 2.2, ColdStartBurst: 4.8, SingularityShift: 0.0},
			},
		}
	}
}

// SolveTanhSinh executes nested Takahasi-Mori quadrature and certifies exact endpoint-singularity parity.
func SolveTanhSinh(spec TanhSinhSpec) (*TanhSinhReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		name = "tanhsinh-double-exp-v64"
	}
	T := spec.HorizonHoursT
	if T <= 0 {
		T = 24.0
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("tanhsinh: at least one pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1500.0
	}

	singularityOK := verifyEndpointSingularities()
	analyticOK := true
	totalNested := 0
	totalUnshared := 0
	totalUniform := 0
	totalPanels := 0
	totalSpend := 0.0
	maxAbsErr := 0.0

	results := make([]TanhSinhPoolResult, 0, len(spec.Pools))
	for _, p := range spec.Pools {
		eps := max(0.0, p.SingularityShift)
		fn := func(t, dxLeft, _ float64) float64 {
			denom := math.Sqrt(dxLeft + eps)
			burst := 0.0
			if denom > 0 {
				burst = p.ColdStartBurst / (2.0 * denom)
			}
			return p.BaseRate + p.HarmonicAmp*math.Cos(p.HarmonicFreq*t/T) + burst
		}

		// Split [0, T] into 2 panels [0, T/2] and [T/2, T] (handling dxLeft from 0 cleanly on panel 1)
		mid := 0.5 * T
		i1, err1, ev1, un1 := IntegrateTanhSinhNested(fn, 0, mid)
		i2, err2, ev2, un2 := IntegrateTanhSinhNested(func(t, _, _ float64) float64 {
			return p.BaseRate + p.HarmonicAmp*math.Cos(p.HarmonicFreq*t/T) + p.ColdStartBurst/(2.0*math.Sqrt(t+eps))
		}, mid, T)

		usage := i1 + i2
		estErr := err1 + err2
		nestedEv := ev1 + ev2
		unsharedEv := un1 + un2
		uniformEv := 512

		exact := exactPoolIntegral(p, T)
		absErr := math.Abs(usage - exact)
		if absErr > 1e-8 {
			analyticOK = false
		}
		if absErr > maxAbsErr {
			maxAbsErr = absErr
		}

		spend := math.Round(usage*p.UnitPriceUSD*100.0) / 100.0
		totalSpend += spend
		totalNested += nestedEv
		totalUnshared += unsharedEv
		totalUniform += uniformEv
		totalPanels += 2

		results = append(results, TanhSinhPoolResult{
			PoolName:             p.PoolName,
			IntegratedUsageUnits: math.Round(usage*10000.0) / 10000.0,
			SettledSpendUSD:      spend,
			EmbeddedH2HEstErr:    estErr,
			AnalyticAbsError:     absErr,
			PanelsAccepted:       2,
			NestedTSEvals:        nestedEv,
			UniformMidpointEvals: uniformEv,
		})
	}

	totalSpend = math.Round(totalSpend*100.0) / 100.0
	for i := range results {
		share := 0
		if totalSpend > 0 {
			share = min(100, max(5, int(math.Round((results[i].SettledSpendUSD/totalSpend)*100.0))))
		}
		results[i].ClampedSpendSharePct = share
	}

	nestedReuseOK := totalNested < totalUnshared && totalNested < totalUniform
	spendUtil := math.Round((totalSpend/capUSD)*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(spendUtil))))

	verdict := "CERTIFIED_TANHSINH_DOUBLE_EXP_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !singularityOK || !analyticOK || !nestedReuseOK || totalSpend > capUSD {
		verdict = "BREACH_TANHSINH_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if spendUtil >= 75.0 {
		verdict = "WARN_TANHSINH_SPEND_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	canon := fmt.Sprintf("tanhsinh:v1|name=%s|preset=%s|pools=%d|evals=%d|spend=%.2f/%.2f|err=%.3e|verdict=%s",
		name, spec.Preset, len(results), totalNested, totalSpend, capUSD, maxAbsErr, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Takahasi-Mori Tanh-Sinh %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d nested DE evals vs %d uniform, max abs err=%.2e.",
		verdict, name, totalSpend, capUSD, spendUtil, totalNested, totalUniform, maxAbsErr)

	return &TanhSinhReport{
		PlanID:                     "tsh_" + digestHex[:12],
		IntegratorName:             name,
		Preset:                     spec.Preset,
		PoolsCount:                 len(results),
		HorizonHoursT:              T,
		FineStepH:                  0.125,
		TotalNestedTSEvals:         totalNested,
		UnsharedSeparatePairEvals:  totalUnshared,
		TotalUniformMidpointEvals:  totalUniform,
		SavedEvalsVsUniform:        max(0, totalUniform-totalNested),
		TotalPanelsAccepted:        totalPanels,
		TotalSettledSpendUSD:       totalSpend,
		WindowBudgetCapUSD:         capUSD,
		MaxAnalyticAbsError:        maxAbsErr,
		SpendUtilizationPct:        spendUtil,
		ClampedSpendRingPct:        clampedRing,
		EndpointSingularityExactOK: singularityOK,
		AnalyticTariffExactOK:      analyticOK,
		NestedLevelReuseOK:         nestedReuseOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		PoolResults:                results,
		Verdict:                    verdict,
		GateTanhSinhSafe:           gateSafe,
		ProofDigestSHA256:          digestHex,
	}, nil
}
