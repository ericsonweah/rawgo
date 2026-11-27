// Package clenshawcurtis implements Clenshaw-Curtis Spectral Chebyshev-Extrema
// Quadrature (Numerische Mathematik 2, 1960) with exact DCT moment weights on
// x_j = cos(j*pi/N) and nested N/2 -> N embedded error estimation (reusing all
// N/2+1 coarse Chebyshev nodes inside the N+1 fine rule with zero wasted evaluations).
// Zero third-party dependencies; zero sibling RawGo imports.
package clenshawcurtis

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// TariffPoolCurve defines a continuous SLA/compute burn rate r(t) = Base + Linear*t + Quad*t^2 + Amp*cos(Omega*t)
// integrated over [0, HorizonHoursT] with closed-form antiderivative verification.
type TariffPoolCurve struct {
	PoolName   string  `json:"pool_name"`
	BaseRate   float64 `json:"base_rate"`
	LinearRate float64 `json:"linear_rate"`
	QuadRate   float64 `json:"quad_rate"`
	HarmonicAmp float64 `json:"harmonic_amp"`
	Omega      float64 `json:"omega"`
	UnitUSD    float64 `json:"unit_usd"`
}

// ClenshawCurtisSpec configures a Clenshaw-Curtis spectral SLA settlement run.
type ClenshawCurtisSpec struct {
	IntegratorName     string            `json:"integrator_name"`
	Preset             string            `json:"preset"`
	HorizonHoursT      float64           `json:"horizon_hours_t"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
	Pools              []TariffPoolCurve `json:"pools"`
}

// CCPoolResult records per-pool nested N=8 -> N=16 Clenshaw-Curtis spectral settlement.
type CCPoolResult struct {
	PoolName             string  `json:"pool_name"`
	IntegratedUsageUnits float64 `json:"integrated_usage_units"`
	SettledSpendUSD      float64 `json:"settled_spend_usd"`
	EmbeddedN16N8EstErr  float64 `json:"embedded_n16_n8_est_err"`
	AnalyticAbsError     float64 `json:"analytic_abs_error"`
	PanelsAccepted       int     `json:"panels_accepted"`
	NestedCCEvals        int     `json:"nested_cc_evals"`
	UniformTrapezoidEval int     `json:"uniform_trapezoid_eval"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// ClenshawCurtisReport summarizes a certified Clenshaw-Curtis spectral quadrature plan.
type ClenshawCurtisReport struct {
	PlanID                     string         `json:"plan_id"`
	IntegratorName             string         `json:"integrator_name"`
	Preset                     string         `json:"preset"`
	PoolsCount                 int            `json:"pools_count"`
	HorizonHoursT              float64        `json:"horizon_hours_t"`
	SpectralOrderN             int            `json:"spectral_order_n"`
	TotalNestedCCEvals         int            `json:"total_nested_cc_evals"`
	UnsharedSeparatePairEvals  int            `json:"unshared_separate_pair_evals"`
	TotalUniformTrapEvals      int            `json:"total_uniform_trap_evals"`
	SavedEvalsVsUniform        int            `json:"saved_evals_vs_uniform"`
	TotalPanelsAccepted        int            `json:"total_panels_accepted"`
	TotalSettledSpendUSD       float64        `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD         float64        `json:"window_budget_cap_usd"`
	MaxAnalyticAbsError        float64        `json:"max_analytic_abs_error"`
	SpendUtilizationPct        float64        `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int            `json:"clamped_spend_ring_pct"`
	ChebyshevDegreeExactOK     bool           `json:"chebyshev_degree_exact_ok"`
	AnalyticExactAgreementOK   bool           `json:"analytic_exact_agreement_ok"`
	NestedNodeReuseOK          bool           `json:"nested_node_reuse_ok"`
	AssuranceScorePct          int            `json:"assurance_score_pct"`
	Diagnostic                 string         `json:"diagnostic"`
	PoolResults                []CCPoolResult `json:"pool_results"`
	Verdict                    string         `json:"verdict"`
	GateClenshawCurtisSafe     bool           `json:"gate_clenshaw_curtis_safe"`
	ProofDigestSHA256          string         `json:"proof_digest_sha256"`
}

// NodesAndWeights computes the N+1 Chebyshev-Lobatto extrema x_j = cos(j*pi/N) on [-1, 1]
// and exact Clenshaw-Curtis spectral weights w_j for even N >= 2.
func NodesAndWeights(n int) ([]float64, []float64, error) {
	if n < 2 || n%2 != 0 {
		return nil, nil, errors.New("clenshawcurtis: spectral order N must be an even integer >= 2")
	}
	nodes := make([]float64, n+1)
	weights := make([]float64, n+1)
	nf := float64(n)
	for j := 0; j <= n; j++ {
		theta := float64(j) * math.Pi / nf
		nodes[j] = math.Cos(theta)
		sum := 0.0
		for k := 1; k <= n/2; k++ {
			b := 2.0
			if k == n/2 {
				b = 1.0
			}
			sum += (b / float64(4*k*k-1)) * math.Cos(2.0*float64(k)*theta)
		}
		c := 2.0
		if j == 0 || j == n {
			c = 1.0
		}
		weights[j] = (c / nf) * (1.0 - sum)
	}
	return nodes, weights, nil
}

// IntegrateNestedPanel integrates f over [a, b] using nested N=8 inside N=16 Clenshaw-Curtis,
// evaluating f at ONLY 17 points (since x_{2k}^{(16)} == x_k^{(8)} identically!).
func IntegrateNestedPanel(f func(float64) float64, a, b float64, x16, w16, w8 []float64) (i16 float64, estErr float64, evals int) {
	mid := 0.5 * (a + b)
	half := 0.5 * (b - a)
	var fv [17]float64
	for j := 0; j <= 16; j++ {
		fv[j] = f(mid + half*x16[j])
	}
	s16 := 0.0
	for j := 0; j <= 16; j++ {
		s16 += w16[j] * fv[j]
	}
	s8 := 0.0
	for k := 0; k <= 8; k++ {
		s8 += w8[k] * fv[2*k]
	}
	i16 = half * s16
	i8 := half * s8
	return i16, math.Abs(i16 - i8), 17
}

func evalCurve(c TariffPoolCurve, t float64) float64 {
	return c.BaseRate + c.LinearRate*t + c.QuadRate*t*t + c.HarmonicAmp*math.Cos(c.Omega*t)
}

func exactCurveIntegral(c TariffPoolCurve, T float64) float64 {
	poly := c.BaseRate*T + 0.5*c.LinearRate*T*T + (c.QuadRate/3.0)*T*T*T
	harm := 0.0
	if math.Abs(c.Omega) < 1e-12 {
		harm = c.HarmonicAmp * T
	} else {
		harm = c.HarmonicAmp * math.Sin(c.Omega*T) / c.Omega
	}
	return poly + harm
}

// PresetClenshawCurtisSpec returns one of three deterministic Clenshaw-Curtis spectral SLA scenarios.
func PresetClenshawCurtisSpec(preset, integratorName string) ClenshawCurtisSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "clenshaw-curtis-cheb16-v63"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	switch p {
	case "oscillatory_tariff_harmonic_near_cap_warn", "harmonic_warn":
		return ClenshawCurtisSpec{
			IntegratorName:     name,
			Preset:             "oscillatory_tariff_harmonic_near_cap_warn",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1200.0,
			Pools: []TariffPoolCurve{
				{PoolName: "us-east-burst", BaseRate: 14.5, LinearRate: 0.42, QuadRate: 0.012, HarmonicAmp: 3.4, Omega: 0.52, UnitUSD: 1.0},
				{PoolName: "eu-central-burst", BaseRate: 12.0, LinearRate: 0.35, QuadRate: 0.010, HarmonicAmp: 2.8, Omega: 0.48, UnitUSD: 1.0},
			},
		}
	case "sustained_burn_budget_cap_breach", "budget_breach":
		return ClenshawCurtisSpec{
			IntegratorName:     name,
			Preset:             "sustained_burn_budget_cap_breach",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 900.0,
			Pools: []TariffPoolCurve{
				{PoolName: "us-east-surge", BaseRate: 22.0, LinearRate: 0.65, QuadRate: 0.018, HarmonicAmp: 4.5, Omega: 0.55, UnitUSD: 1.0},
				{PoolName: "eu-central-surge", BaseRate: 18.5, LinearRate: 0.50, QuadRate: 0.015, HarmonicAmp: 3.6, Omega: 0.45, UnitUSD: 1.0},
			},
		}
	default:
		return ClenshawCurtisSpec{
			IntegratorName:     name,
			Preset:             "certified_clenshaw_curtis_spectral_optimal",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1500.0,
			Pools: []TariffPoolCurve{
				{PoolName: "us-east-core", BaseRate: 9.2, LinearRate: 0.18, QuadRate: 0.005, HarmonicAmp: 1.6, Omega: 0.26, UnitUSD: 1.0},
				{PoolName: "eu-central-core", BaseRate: 7.8, LinearRate: 0.15, QuadRate: 0.004, HarmonicAmp: 1.3, Omega: 0.22, UnitUSD: 1.0},
				{PoolName: "ap-northeast-core", BaseRate: 6.4, LinearRate: 0.12, QuadRate: 0.003, HarmonicAmp: 1.1, Omega: 0.20, UnitUSD: 1.0},
			},
		}
	}
}

// SolveClenshawCurtis executes nested N=8 -> N=16 Clenshaw-Curtis spectral integration across all pools.
func SolveClenshawCurtis(spec ClenshawCurtisSpec) (*ClenshawCurtisReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("clenshawcurtis: integrator_name is required")
	}
	if spec.HorizonHoursT <= 0 {
		return nil, errors.New("clenshawcurtis: horizon_hours_t must be positive")
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("clenshawcurtis: at least one tariff pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1500.0
	}

	x16, w16, err := NodesAndWeights(16)
	if err != nil {
		return nil, err
	}
	x8, w8, err := NodesAndWeights(8)
	if err != nil {
		return nil, err
	}

	// Verify nested Chebyshev node reuse x16[2*k] == x8[k] and degree-16 exactness on x^14 + x^6 + 1
	nestedOK := true
	for k := 0; k <= 8; k++ {
		if math.Abs(x16[2*k]-x8[k]) > 1e-14 {
			nestedOK = false
			break
		}
	}
	polyApprox, _, _ := IntegrateNestedPanel(func(x float64) float64 {
		return math.Pow(x, 14) + math.Pow(x, 6) + 1.0
	}, -1.0, 1.0, x16, w16, w8)
	polyExact := (2.0 / 15.0) + (2.0 / 7.0) + 2.0
	degreeExactOK := math.Abs(polyApprox-polyExact) < 1e-12

	panels := 2
	panelWidth := spec.HorizonHoursT / float64(panels)
	results := make([]CCPoolResult, len(spec.Pools))
	totalNestedEvals := 0
	totalUnsharedEvals := 0
	totalUniformTrap := 0
	totalPanels := 0
	totalSpend := 0.0
	maxAbsErr := 0.0
	analyticOK := true

	for idx, pl := range spec.Pools {
		unitUSD := pl.UnitUSD
		if unitUSD <= 0 {
			unitUSD = 1.0
		}
		usage := 0.0
		estErr := 0.0
		evals := 0
		for p := 0; p < panels; p++ {
			a := float64(p) * panelWidth
			b := float64(p+1) * panelWidth
			val, perr, pevals := IntegrateNestedPanel(func(t float64) float64 {
				return evalCurve(pl, t)
			}, a, b, x16, w16, w8)
			usage += val
			estErr += perr
			evals += pevals
		}
		exactUsage := exactCurveIntegral(pl, spec.HorizonHoursT)
		absErr := math.Abs(usage - exactUsage)
		if absErr > maxAbsErr {
			maxAbsErr = absErr
		}
		if absErr > 1e-7 {
			analyticOK = false
		}
		spend := math.Round(usage*unitUSD*100.0) / 100.0
		totalSpend += spend
		unifTrap := 512
		totalNestedEvals += evals
		totalUnsharedEvals += panels * (17 + 9)
		totalUniformTrap += unifTrap
		totalPanels += panels

		results[idx] = CCPoolResult{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: math.Round(usage*1000.0) / 1000.0,
			SettledSpendUSD:      spend,
			EmbeddedN16N8EstErr:  estErr,
			AnalyticAbsError:     absErr,
			PanelsAccepted:       panels,
			NestedCCEvals:        evals,
			UniformTrapezoidEval: unifTrap,
		}
	}

	totalSpend = math.Round(totalSpend*100.0) / 100.0
	for i := range results {
		share := 0
		if totalSpend > 0 {
			share = min(100, max(5, int(math.Round((results[i].SettledSpendUSD/totalSpend)*100.0))))
		}
		results[i].ClampedSpendSharePct = share
	}

	spendUtil := math.Round((totalSpend/capUSD)*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(spendUtil))))

	verdict := "CERTIFIED_CLENSHAW_CURTIS_SPECTRAL_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !degreeExactOK || !analyticOK || !nestedOK || totalSpend > capUSD {
		verdict = "BREACH_CLENSHAW_CURTIS_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if spendUtil >= 75.0 {
		verdict = "WARN_CLENSHAW_CURTIS_SPEND_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	canon := fmt.Sprintf("clenshawcurtis:v1|name=%s|preset=%s|pools=%d|evals=%d|spend=%.2f/%.2f|err=%.3e|verdict=%s",
		name, spec.Preset, len(results), totalNestedEvals, totalSpend, capUSD, maxAbsErr, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Clenshaw-Curtis N=8/N=16 %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d nested Chebyshev evals vs %d uniform, max abs err=%.2e.",
		verdict, name, totalSpend, capUSD, spendUtil, totalNestedEvals, totalUniformTrap, maxAbsErr)

	return &ClenshawCurtisReport{
		PlanID:                    "cc_" + digestHex[:12],
		IntegratorName:            name,
		Preset:                    spec.Preset,
		PoolsCount:                len(results),
		HorizonHoursT:             spec.HorizonHoursT,
		SpectralOrderN:            16,
		TotalNestedCCEvals:        totalNestedEvals,
		UnsharedSeparatePairEvals: totalUnsharedEvals,
		TotalUniformTrapEvals:     totalUniformTrap,
		SavedEvalsVsUniform:       max(0, totalUniformTrap-totalNestedEvals),
		TotalPanelsAccepted:       totalPanels,
		TotalSettledSpendUSD:      totalSpend,
		WindowBudgetCapUSD:        capUSD,
		MaxAnalyticAbsError:       maxAbsErr,
		SpendUtilizationPct:       spendUtil,
		ClampedSpendRingPct:       clampedRing,
		ChebyshevDegreeExactOK:    degreeExactOK,
		AnalyticExactAgreementOK:  analyticOK,
		NestedNodeReuseOK:         nestedOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		PoolResults:               results,
		Verdict:                   verdict,
		GateClenshawCurtisSafe:    gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
