// Package gaussradau implements left-endpoint-pinned Gauss-Radau spectral quadrature
// (pairing 3-point R3 degree-4 and 5-point R5 degree-8 rules sharing pinned x1 = -1)
// using Legendre-Jacobi (0,1) orthogonal roots and 100% Go standard library.
package gaussradau

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// RadauPoolSpec models a continuous SLA tariff rate on [0, T]:
// r(t) = BaseRate + PolyC2*(t/T)^2 + PolyC5*(t/T)^5 + ColdStartAmp*exp(-Alpha*(t/T))
type RadauPoolSpec struct {
	PoolName     string  `json:"pool_name"`
	UnitPriceUSD float64 `json:"unit_price_usd"`
	BaseRate     float64 `json:"base_rate"`
	PolyC2       float64 `json:"poly_c2"`
	PolyC5       float64 `json:"poly_c5"`
	ColdStartAmp float64 `json:"cold_start_amp"`
	Alpha        float64 `json:"alpha"`
	PanelsCount  int     `json:"panels_count"`
}

// GaussRadauSpec configures a multi-pool left-endpoint-pinned Gauss-Radau SLA settlement.
type GaussRadauSpec struct {
	IntegratorName     string          `json:"integrator_name"`
	Preset             string          `json:"preset"`
	HorizonHoursT      float64         `json:"horizon_hours_t"`
	WindowBudgetCapUSD float64         `json:"window_budget_cap_usd"`
	Pools              []RadauPoolSpec `json:"pools"`
}

// RadauPoolResult captures per-pool left-pinned R5/R3 quadrature and exact error metrics.
type RadauPoolResult struct {
	PoolName             string  `json:"pool_name"`
	IntegratedUsageUnits float64 `json:"integrated_usage_units"`
	SettledSpendUSD      float64 `json:"settled_spend_usd"`
	PinnedInitialRateR0  float64 `json:"pinned_initial_rate_r0"`
	EmbeddedR5R3EstErr   float64 `json:"embedded_r5_r3_est_err"`
	AnalyticAbsError     float64 `json:"analytic_abs_error"`
	PanelsAccepted       int     `json:"panels_accepted"`
	SharedRadauEvals     int     `json:"shared_radau_evals"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// GaussRadauReport certifies degree-4/degree-8 polynomial exactness, left-endpoint pinning, and SLA spend.
type GaussRadauReport struct {
	PlanID                    string            `json:"plan_id"`
	IntegratorName            string            `json:"integrator_name"`
	Preset                    string            `json:"preset"`
	PoolsCount                int               `json:"pools_count"`
	HorizonHoursT             float64           `json:"horizon_hours_t"`
	TotalPanelsAccepted       int               `json:"total_panels_accepted"`
	TotalSharedRadauEvals     int               `json:"total_shared_radau_evals"`
	UnsharedSeparatePairEvals int               `json:"unshared_separate_pair_evals"`
	TotalUniformRectEvals     int               `json:"total_uniform_rect_evals"`
	SavedEvalsVsUniform       int               `json:"saved_evals_vs_uniform"`
	TotalSettledSpendUSD      float64           `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD        float64           `json:"window_budget_cap_usd"`
	MaxAnalyticAbsError       float64           `json:"max_analytic_abs_error"`
	SpendUtilizationPct       float64           `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int               `json:"clamped_spend_ring_pct"`
	Degree4And8ExactOK        bool              `json:"degree_4_and_8_exact_ok"`
	LeftEndpointPinnedReuseOK bool              `json:"left_endpoint_pinned_reuse_ok"`
	AnalyticExactAgreementOK  bool              `json:"analytic_exact_agreement_ok"`
	AssuranceScorePct         int               `json:"assurance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	PoolResults               []RadauPoolResult `json:"pool_results"`
	Verdict                   string            `json:"verdict"`
	GateGaussRadauSafe        bool              `json:"gate_gauss_radau_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// legendrePnAndDeriv evaluates P_n(x) and P'_n(x) via Bonnet's three-term recurrence.
func legendrePnAndDeriv(n int, x float64) (pn, dpn float64) {
	if n == 0 {
		return 1.0, 0.0
	}
	p0 := 1.0
	p1 := x
	for k := 1; k < n; k++ {
		pk1 := (float64(2*k+1)*x*p1 - float64(k)*p0) / float64(k+1)
		p0 = p1
		p1 = pk1
	}
	pn = p1
	denom := x*x - 1.0
	if math.Abs(denom) > 1e-14 {
		dpn = float64(n) * (x*pn - p0) / denom
	}
	return pn, dpn
}

// BuildLeftGaussRadauRule computes the n-point left-pinned Gauss-Radau nodes and weights on [-1, 1]
// (x[0] = -1, w[0] = 2/n^2, and interior roots of (P_{n-1}(x) + P_n(x))/(1 + x) = 0).
func BuildLeftGaussRadauRule(n int) (nodes []float64, weights []float64) {
	if n < 2 {
		n = 2
	}
	nodes = make([]float64, n)
	weights = make([]float64, n)
	nodes[0] = -1.0
	weights[0] = 2.0 / float64(n*n)

	for k := 1; k < n; k++ {
		// Chebyshev-Radau initial approximation in (-1, 1): -cos(2*k*pi / (2*n - 1))
		theta := float64(2*k) * math.Pi / float64(2*n-1)
		xk := -math.Cos(theta)
		for iter := 0; iter < 16; iter++ {
			pn1, dpn1 := legendrePnAndDeriv(n-1, xk)
			pn, dpn := legendrePnAndDeriv(n, xk)
			q := (pn1 + pn) / (1.0 + xk)
			dq := ((dpn1+dpn)*(1.0+xk) - (pn1 + pn)) / ((1.0 + xk) * (1.0 + xk))
			step := q / dq
			xk -= step
			if math.Abs(step) < 1e-15 {
				break
			}
		}
		pn1, _ := legendrePnAndDeriv(n-1, xk)
		nodes[k] = xk
		weights[k] = (1.0 - xk) / (float64(n*n) * pn1 * pn1)
	}
	return nodes, weights
}

// IntegrateRadauR5R3Composite evaluates paired 5-point (degree-8) and 3-point (degree-4)
// left-pinned Gauss-Radau rules across P panels on [a, b], sharing the left endpoint f(xLo)
// on every panel so evaluations equal 7*P (vs 8*P unshared).
func IntegrateRadauR5R3Composite(fn func(float64) float64, a, b float64, panels int) (r5Integral, r3Integral, estErr, fInitial float64, sharedEvals, unsharedEvals int) {
	if panels < 1 {
		panels = 1
	}
	x3, w3 := BuildLeftGaussRadauRule(3)
	x5, w5 := BuildLeftGaussRadauRule(5)

	panelW := (b - a) / float64(panels)
	for p := 0; p < panels; p++ {
		xLo := a + float64(p)*panelW
		xHi := xLo + panelW
		if p == panels-1 {
			xHi = b
		}
		mid := 0.5 * (xLo + xHi)
		half := 0.5 * (xHi - xLo)

		fLeft := fn(xLo)
		sharedEvals++
		if p == 0 {
			fInitial = fLeft
		}

		r3Panel := w3[0] * fLeft
		for k := 1; k < 3; k++ {
			r3Panel += w3[k] * fn(mid+half*x3[k])
			sharedEvals++
		}
		r3Panel *= half

		r5Panel := w5[0] * fLeft
		for k := 1; k < 5; k++ {
			r5Panel += w5[k] * fn(mid+half*x5[k])
			sharedEvals++
		}
		r5Panel *= half

		r3Integral += r3Panel
		r5Integral += r5Panel
		estErr += math.Abs(r5Panel - r3Panel)
	}
	unsharedEvals = panels * (3 + 5)
	return r5Integral, r3Integral, estErr, fInitial, sharedEvals, unsharedEvals
}

func verifyRadauPolynomialExactness() bool {
	// 3-point Gauss-Radau is exact up to degree 2*3-2 = 4; 5-point is exact up to degree 2*5-2 = 8 on [-1, 1]
	for deg := 0; deg <= 8; deg++ {
		r5, r3, _, f0, shEv, _ := IntegrateRadauR5R3Composite(func(x float64) float64 {
			return math.Pow(x, float64(deg))
		}, -1.0, 1.0, 1)
		if shEv != 7 || math.Abs(f0-math.Pow(-1.0, float64(deg))) > 1e-14 {
			return false
		}
		exact := 0.0
		if deg%2 == 0 {
			exact = 2.0 / float64(deg+1)
		}
		if math.Abs(r5-exact) > 1e-13 {
			return false
		}
		if deg <= 4 && math.Abs(r3-exact) > 1e-13 {
			return false
		}
	}
	return true
}

func exactRadauPoolIntegral(p RadauPoolSpec, T float64) float64 {
	expTerm := p.ColdStartAmp
	if math.Abs(p.Alpha) > 1e-12 {
		expTerm = p.ColdStartAmp * (1.0 - math.Exp(-p.Alpha)) / p.Alpha
	}
	return T * (p.BaseRate + p.PolyC2/3.0 + p.PolyC5/6.0 + expTerm)
}

// PresetGaussRadauSpec returns deterministic left-endpoint-pinned Gauss-Radau SLA scenarios.
func PresetGaussRadauSpec(preset, integratorName string) GaussRadauSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "gaussradau-r5r3-v66"
	}
	switch strings.TrimSpace(preset) {
	case "coldstart_left_pin_surge_near_cap_warn", "surge_warn":
		return GaussRadauSpec{
			IntegratorName:     name,
			Preset:             "coldstart_left_pin_surge_near_cap_warn",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1200.0,
			Pools: []RadauPoolSpec{
				{PoolName: "us-east-radau", UnitPriceUSD: 1.92, BaseRate: 9.0, PolyC2: 3.6, PolyC5: 3.0, ColdStartAmp: 4.8, Alpha: 2.0, PanelsCount: 4},
				{PoolName: "eu-central-radau", UnitPriceUSD: 1.78, BaseRate: 8.2, PolyC2: 3.3, PolyC5: 2.7, ColdStartAmp: 4.2, Alpha: 1.8, PanelsCount: 4},
			},
		}
	case "sustained_radau_budget_cap_breach", "budget_breach":
		return GaussRadauSpec{
			IntegratorName:     name,
			Preset:             "sustained_radau_budget_cap_breach",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1000.0,
			Pools: []RadauPoolSpec{
				{PoolName: "us-east-overcap", UnitPriceUSD: 2.40, BaseRate: 11.4, PolyC2: 4.8, PolyC5: 4.2, ColdStartAmp: 5.8, Alpha: 1.6, PanelsCount: 4},
				{PoolName: "eu-central-overcap", UnitPriceUSD: 2.20, BaseRate: 10.2, PolyC2: 4.5, PolyC5: 3.6, ColdStartAmp: 5.2, Alpha: 1.5, PanelsCount: 4},
			},
		}
	default:
		return GaussRadauSpec{
			IntegratorName:     name,
			Preset:             "certified_gauss_radau_left_pinned_optimal",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1500.0,
			Pools: []RadauPoolSpec{
				{PoolName: "us-east-core", UnitPriceUSD: 1.25, BaseRate: 7.0, PolyC2: 2.4, PolyC5: 1.8, ColdStartAmp: 3.2, Alpha: 2.0, PanelsCount: 4},
				{PoolName: "eu-central-core", UnitPriceUSD: 1.15, BaseRate: 6.4, PolyC2: 2.1, PolyC5: 1.5, ColdStartAmp: 2.8, Alpha: 1.8, PanelsCount: 4},
				{PoolName: "ap-northeast-core", UnitPriceUSD: 1.05, BaseRate: 5.2, PolyC2: 1.8, PolyC5: 1.2, ColdStartAmp: 2.4, Alpha: 2.2, PanelsCount: 4},
			},
		}
	}
}

// SolveGaussRadau executes composite left-pinned Gauss-Radau quadrature and certifies exactness.
func SolveGaussRadau(spec GaussRadauSpec) (*GaussRadauReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		name = "gaussradau-r5r3-v66"
	}
	T := spec.HorizonHoursT
	if T <= 0 {
		T = 24.0
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("gaussradau: at least one pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1500.0
	}

	polyExactOK := verifyRadauPolynomialExactness()
	leftPinReuseOK := true
	analyticOK := true

	totalPanels := 0
	totalShared := 0
	totalUnshared := 0
	totalUniform := 0
	totalSpend := 0.0
	maxAbsErr := 0.0

	results := make([]RadauPoolResult, 0, len(spec.Pools))
	for _, p := range spec.Pools {
		panels := p.PanelsCount
		if panels < 1 {
			panels = 4
		}
		rateFn := func(t float64) float64 {
			u := t / T
			u2 := u * u
			u5 := u2 * u2 * u
			return p.BaseRate + p.PolyC2*u2 + p.PolyC5*u5 + p.ColdStartAmp*math.Exp(-p.Alpha*u)
		}

		usage, _, estErr, fInit, shEv, unEv := IntegrateRadauR5R3Composite(rateFn, 0, T, panels)
		if shEv != 7*panels || shEv >= unEv || math.Abs(fInit-rateFn(0)) > 1e-13 {
			leftPinReuseOK = false
		}

		exact := exactRadauPoolIntegral(p, T)
		absErr := math.Abs(usage - exact)
		if absErr > 1e-9 {
			analyticOK = false
		}
		if absErr > maxAbsErr {
			maxAbsErr = absErr
		}

		uniformEv := 512
		spend := math.Round(usage*p.UnitPriceUSD*100.0) / 100.0
		totalSpend += spend
		totalPanels += panels
		totalShared += shEv
		totalUnshared += unEv
		totalUniform += uniformEv

		results = append(results, RadauPoolResult{
			PoolName:             p.PoolName,
			IntegratedUsageUnits: math.Round(usage*10000.0) / 10000.0,
			SettledSpendUSD:      spend,
			PinnedInitialRateR0:  math.Round(fInit*1000.0) / 1000.0,
			EmbeddedR5R3EstErr:   estErr,
			AnalyticAbsError:     absErr,
			PanelsAccepted:       panels,
			SharedRadauEvals:     shEv,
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

	spendUtil := math.Round((totalSpend/capUSD)*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(spendUtil))))

	verdict := "CERTIFIED_GAUSS_RADAU_LEFT_PINNED_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !polyExactOK || !leftPinReuseOK || !analyticOK || totalSpend > capUSD {
		verdict = "BREACH_GAUSS_RADAU_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if spendUtil >= 75.0 {
		verdict = "WARN_GAUSS_RADAU_SPEND_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	canon := fmt.Sprintf("gaussradau:v1|name=%s|preset=%s|pools=%d|evals=%d|spend=%.2f/%.2f|err=%.3e|verdict=%s",
		name, spec.Preset, len(results), totalShared, totalSpend, capUSD, maxAbsErr, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Gauss-Radau R5/R3 %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d left-pinned evals vs %d uniform, max abs err=%.2e.",
		verdict, name, totalSpend, capUSD, spendUtil, totalShared, totalUniform, maxAbsErr)

	return &GaussRadauReport{
		PlanID:                    "grd_" + digestHex[:12],
		IntegratorName:            name,
		Preset:                    spec.Preset,
		PoolsCount:                len(results),
		HorizonHoursT:             T,
		TotalPanelsAccepted:       totalPanels,
		TotalSharedRadauEvals:     totalShared,
		UnsharedSeparatePairEvals: totalUnshared,
		TotalUniformRectEvals:     totalUniform,
		SavedEvalsVsUniform:       max(0, totalUniform-totalShared),
		TotalSettledSpendUSD:      totalSpend,
		WindowBudgetCapUSD:        capUSD,
		MaxAnalyticAbsError:       maxAbsErr,
		SpendUtilizationPct:       spendUtil,
		ClampedSpendRingPct:       clampedRing,
		Degree4And8ExactOK:        polyExactOK,
		LeftEndpointPinnedReuseOK: leftPinReuseOK,
		AnalyticExactAgreementOK:  analyticOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		PoolResults:               results,
		Verdict:                   verdict,
		GateGaussRadauSafe:        gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
