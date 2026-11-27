// Package filonquad implements Filon's (Proc. Roy. Soc. Edinburgh 1928) oscillatory
// trigonometric spectral quadrature (475th RawGo Primitive) with exact (alpha, beta, gamma)
// harmonic moment weights and Taylor-stabilized small-theta transitions in 100% Go stdlib.
package filonquad

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// FilonPoolSpec models a baseline + oscillatory diurnal/harmonic SLA tariff on [0, T]:
// r(t) = BaseRate + (EnvC0 + EnvC1*(t/T) + EnvC2*(t/T)^2) * cos(Omega*(t/T))
type FilonPoolSpec struct {
	PoolName      string  `json:"pool_name"`
	UnitPriceUSD  float64 `json:"unit_price_usd"`
	BaseRate      float64 `json:"base_rate"`
	EnvC0         float64 `json:"env_c0"`
	EnvC1         float64 `json:"env_c1"`
	EnvC2         float64 `json:"env_c2"`
	OmegaFreq     float64 `json:"omega_freq"`
	HalfPanelsM   int     `json:"half_panels_m"`
}

// FilonQuadSpec configures a multi-pool oscillatory Filon trigonometric SLA settlement.
type FilonQuadSpec struct {
	IntegratorName     string          `json:"integrator_name"`
	Preset             string          `json:"preset"`
	HorizonHoursT      float64         `json:"horizon_hours_t"`
	WindowBudgetCapUSD float64         `json:"window_budget_cap_usd"`
	Pools              []FilonPoolSpec `json:"pools"`
}

// FilonPoolResult captures per-pool Filon oscillatory integration vs naive Simpson cancellation error.
type FilonPoolResult struct {
	PoolName               string  `json:"pool_name"`
	OmegaFreq              float64 `json:"omega_freq"`
	IntegratedUsageUnits   float64 `json:"integrated_usage_units"`
	SettledSpendUSD        float64 `json:"settled_spend_usd"`
	FilonAnalyticAbsErr    float64 `json:"filon_analytic_abs_err"`
	NaiveSimpsonSameGridErr float64 `json:"naive_simpson_same_grid_err"`
	FilonNodesEvaluated    int     `json:"filon_nodes_evaluated"`
	ClampedSpendSharePct   int     `json:"clamped_spend_share_pct"`
}

// FilonQuadReport certifies quadratic-envelope oscillatory exactness, zero-theta Taylor limit, and SLA spend.
type FilonQuadReport struct {
	PlanID                     string            `json:"plan_id"`
	IntegratorName             string            `json:"integrator_name"`
	Preset                     string            `json:"preset"`
	PoolsCount                 int               `json:"pools_count"`
	HorizonHoursT              float64           `json:"horizon_hours_t"`
	TotalFilonNodesEvals       int               `json:"total_filon_nodes_evals"`
	FineGridSimpsonNeededEvals int               `json:"fine_grid_simpson_needed_evals"`
	SavedEvalsVsFineSimpson    int               `json:"saved_evals_vs_fine_simpson"`
	TotalSettledSpendUSD       float64           `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD         float64           `json:"window_budget_cap_usd"`
	MaxFilonAnalyticAbsErr     float64           `json:"max_filon_analytic_abs_err"`
	MaxNaiveSimpsonSameGridErr float64           `json:"max_naive_simpson_same_grid_err"`
	SpendUtilizationPct        float64           `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int               `json:"clamped_spend_ring_pct"`
	HighFreqQuadraticExactOK   bool              `json:"high_freq_quadratic_exact_ok"`
	ZeroThetaSimpsonLimitOK    bool              `json:"zero_theta_simpson_limit_ok"`
	BeatsNaiveSimpsonGridOK    bool              `json:"beats_naive_simpson_grid_ok"`
	AssuranceScorePct          int               `json:"assurance_score_pct"`
	Diagnostic                 string            `json:"diagnostic"`
	PoolResults                []FilonPoolResult `json:"pool_results"`
	Verdict                    string            `json:"verdict"`
	GateFilonQuadSafe          bool              `json:"gate_filon_quad_safe"`
	ProofDigestSHA256          string            `json:"proof_digest_sha256"`
}

// FilonWeights computes exact trigonometric moment weights (alpha, beta, gamma) for theta = omega*h,
// switching smoothly to 7th-order Taylor series when |theta| < 1e-2 to prevent 0/theta^3 cancellation.
func FilonWeights(theta float64) (alpha, beta, gamma float64) {
	t2 := theta * theta
	if math.Abs(theta) < 1e-2 {
		t3 := t2 * theta
		t4 := t2 * t2
		t5 := t4 * theta
		t6 := t4 * t2
		t7 := t6 * theta
		alpha = 2.0*t3/45.0 - 2.0*t5/315.0 + 2.0*t7/4725.0
		beta = 2.0/3.0 + 2.0*t2/15.0 - 4.0*t4/105.0 + 2.0*t6/567.0
		gamma = 4.0/3.0 - 2.0*t2/15.0 + t4/210.0 - t6/11340.0
		return alpha, beta, gamma
	}
	s := math.Sin(theta)
	c := math.Cos(theta)
	t3 := t2 * theta
	alpha = (t2 + theta*s*c - 2.0*s*s) / t3
	beta = 2.0 * (theta*(1.0+c*c) - 2.0*s*c) / t3
	gamma = 4.0 * (s - theta*c) / t3
	return alpha, beta, gamma
}

// IntegrateFilonCosine integrates \int_a^b envFn(u) * cos(omega * u) du over 2*M subintervals (2*M+1 nodes).
func IntegrateFilonCosine(envFn func(float64) float64, a, b, omega float64, halfPanelsM int) (filonVal, naiveSimpsonVal float64, evals int) {
	if halfPanelsM < 1 {
		halfPanelsM = 2
	}
	nSub := 2 * halfPanelsM
	h := (b - a) / float64(nSub)
	theta := omega * h
	alpha, beta, gamma := FilonWeights(theta)

	fa := envFn(a)
	fb := envFn(b)
	c2m := 0.5 * (fa*math.Cos(omega*a) + fb*math.Cos(omega*b))
	c2m1 := 0.0

	simpSum := fa*math.Cos(omega*a) + fb*math.Cos(omega*b)
	evals = 2

	for k := 1; k <= halfPanelsM; k++ {
		uOdd := a + float64(2*k-1)*h
		vOdd := envFn(uOdd) * math.Cos(omega*uOdd)
		evals++
		c2m1 += vOdd
		simpSum += 4.0 * vOdd

		if k < halfPanelsM {
			uEven := a + float64(2*k)*h
			vEven := envFn(uEven) * math.Cos(omega*uEven)
			evals++
			c2m += vEven
			simpSum += 2.0 * vEven
		}
	}

	filonVal = h * (alpha*(fb*math.Sin(omega*b)-fa*math.Sin(omega*a)) + beta*c2m + gamma*c2m1)
	naiveSimpsonVal = (h / 3.0) * simpSum
	return filonVal, naiveSimpsonVal, evals
}

func exactQuadraticCosIntegralOnUnit(c0, c1, c2, omega float64) float64 {
	if math.Abs(omega) < 1e-12 {
		return c0 + c1/2.0 + c2/3.0
	}
	antideriv := func(u float64) float64 {
		p := c0 + c1*u + c2*u*u
		dp := c1 + 2.0*c2*u
		ddp := 2.0 * c2
		w2 := omega * omega
		w3 := w2 * omega
		return (p*math.Sin(omega*u))/omega + (dp*math.Cos(omega*u))/w2 - (ddp*math.Sin(omega*u))/w3
	}
	return antideriv(1.0) - antideriv(0.0)
}

// PresetFilonQuadSpec returns deterministic Filon oscillatory trigonometric SLA scenarios (475th Primitive).
func PresetFilonQuadSpec(preset, integratorName string) FilonQuadSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "filon-trig-475-v67"
	}
	switch strings.TrimSpace(preset) {
	case "high_freq_harmonic_burst_near_cap_warn", "harmonic_warn":
		return FilonQuadSpec{
			IntegratorName:     name,
			Preset:             "high_freq_harmonic_burst_near_cap_warn",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1200.0,
			Pools: []FilonPoolSpec{
				{PoolName: "us-east-harmonic", UnitPriceUSD: 2.05, BaseRate: 11.4, EnvC0: 1.5, EnvC1: 1.2, EnvC2: 0.9, OmegaFreq: 36.0, HalfPanelsM: 4},
				{PoolName: "eu-central-harmonic", UnitPriceUSD: 1.85, BaseRate: 10.6, EnvC0: 1.3, EnvC1: 1.0, EnvC2: 0.8, OmegaFreq: 42.0, HalfPanelsM: 4},
			},
		}
	case "sustained_oscillatory_budget_cap_breach", "budget_breach":
		return FilonQuadSpec{
			IntegratorName:     name,
			Preset:             "sustained_oscillatory_budget_cap_breach",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1000.0,
			Pools: []FilonPoolSpec{
				{PoolName: "us-east-overcap", UnitPriceUSD: 2.55, BaseRate: 13.8, EnvC0: 2.0, EnvC1: 1.5, EnvC2: 1.2, OmegaFreq: 48.0, HalfPanelsM: 4},
				{PoolName: "eu-central-overcap", UnitPriceUSD: 2.35, BaseRate: 12.6, EnvC0: 1.8, EnvC1: 1.4, EnvC2: 1.0, OmegaFreq: 54.0, HalfPanelsM: 4},
			},
		}
	default:
		return FilonQuadSpec{
			IntegratorName:     name,
			Preset:             "certified_filon_oscillatory_optimal",
			HorizonHoursT:      24.0,
			WindowBudgetCapUSD: 1500.0,
			Pools: []FilonPoolSpec{
				{PoolName: "us-east-core", UnitPriceUSD: 1.25, BaseRate: 8.5, EnvC0: 1.2, EnvC1: 0.8, EnvC2: 0.6, OmegaFreq: 32.0, HalfPanelsM: 4},
				{PoolName: "eu-central-core", UnitPriceUSD: 1.15, BaseRate: 7.8, EnvC0: 1.0, EnvC1: 0.7, EnvC2: 0.5, OmegaFreq: 40.0, HalfPanelsM: 4},
				{PoolName: "ap-northeast-core", UnitPriceUSD: 1.05, BaseRate: 6.6, EnvC0: 0.9, EnvC1: 0.6, EnvC2: 0.4, OmegaFreq: 48.0, HalfPanelsM: 4},
			},
		}
	}
}

// SolveFilonQuad executes Filon oscillatory trigonometric quadrature and certifies exactness vs Simpson cancellation.
func SolveFilonQuad(spec FilonQuadSpec) (*FilonQuadReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		name = "filon-trig-475-v67"
	}
	T := spec.HorizonHoursT
	if T <= 0 {
		T = 24.0
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("filonquad: at least one pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1500.0
	}

	a0, b0, g0 := FilonWeights(0.0)
	zeroLimitOK := math.Abs(a0) < 1e-15 && math.Abs(b0-2.0/3.0) < 1e-14 && math.Abs(g0-4.0/3.0) < 1e-14
	highFreqExactOK := true
	beatsSimpsonOK := true

	totalEvals := 0
	fineNeededEvals := 0
	totalSpend := 0.0
	maxFilonErr := 0.0
	maxSimpErr := 0.0

	results := make([]FilonPoolResult, 0, len(spec.Pools))
	for _, p := range spec.Pools {
		mHalf := p.HalfPanelsM
		if mHalf < 2 {
			mHalf = 4
		}
		envFn := func(u float64) float64 {
			return p.EnvC0 + p.EnvC1*u + p.EnvC2*u*u
		}
		oscFilon, oscSimp, evals := IntegrateFilonCosine(envFn, 0.0, 1.0, p.OmegaFreq, mHalf)
		oscExact := exactQuadraticCosIntegralOnUnit(p.EnvC0, p.EnvC1, p.EnvC2, p.OmegaFreq)

		usage := T * (p.BaseRate + oscFilon)
		exactUsage := T * (p.BaseRate + oscExact)
		naiveSimpUsage := T * (p.BaseRate + oscSimp)

		filonErr := math.Abs(usage - exactUsage)
		simpErr := math.Abs(naiveSimpUsage - exactUsage)
		if filonErr > 1e-10 {
			highFreqExactOK = false
		}
		if p.OmegaFreq >= 20.0 && !(filonErr < simpErr) {
			beatsSimpsonOK = false
		}
		if filonErr > maxFilonErr {
			maxFilonErr = filonErr
		}
		if simpErr > maxSimpErr {
			maxSimpErr = simpErr
		}

		spend := math.Round(usage*p.UnitPriceUSD*100.0) / 100.0
		totalSpend += spend
		totalEvals += evals
		fineNeededEvals += 513

		results = append(results, FilonPoolResult{
			PoolName:                p.PoolName,
			OmegaFreq:               p.OmegaFreq,
			IntegratedUsageUnits:    math.Round(usage*10000.0) / 10000.0,
			SettledSpendUSD:         spend,
			FilonAnalyticAbsErr:     filonErr,
			NaiveSimpsonSameGridErr: math.Round(simpErr*10000.0) / 10000.0,
			FilonNodesEvaluated:     evals,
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

	verdict := "CERTIFIED_FILON_OSCILLATORY_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !zeroLimitOK || !highFreqExactOK || !beatsSimpsonOK || totalSpend > capUSD {
		verdict = "BREACH_FILON_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if spendUtil >= 75.0 {
		verdict = "WARN_FILON_SPEND_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	canon := fmt.Sprintf("filonquad:v1|name=%s|preset=%s|pools=%d|evals=%d|spend=%.2f/%.2f|ferr=%.3e|serr=%.3f|verdict=%s",
		name, spec.Preset, len(results), totalEvals, totalSpend, capUSD, maxFilonErr, maxSimpErr, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Filon Oscillatory %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d Filon evals vs %d fine-Simpson, Filon err=%.2e vs same-grid Simpson err=%.2f.",
		verdict, name, totalSpend, capUSD, spendUtil, totalEvals, fineNeededEvals, maxFilonErr, maxSimpErr)

	return &FilonQuadReport{
		PlanID:                     "flq_" + digestHex[:12],
		IntegratorName:             name,
		Preset:                     spec.Preset,
		PoolsCount:                 len(results),
		HorizonHoursT:              T,
		TotalFilonNodesEvals:       totalEvals,
		FineGridSimpsonNeededEvals: fineNeededEvals,
		SavedEvalsVsFineSimpson:    max(0, fineNeededEvals-totalEvals),
		TotalSettledSpendUSD:       totalSpend,
		WindowBudgetCapUSD:         capUSD,
		MaxFilonAnalyticAbsErr:     maxFilonErr,
		MaxNaiveSimpsonSameGridErr: math.Round(maxSimpErr*10000.0) / 10000.0,
		SpendUtilizationPct:        spendUtil,
		ClampedSpendRingPct:        clampedRing,
		HighFreqQuadraticExactOK:   highFreqExactOK,
		ZeroThetaSimpsonLimitOK:    zeroLimitOK,
		BeatsNaiveSimpsonGridOK:    beatsSimpsonOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		PoolResults:                results,
		Verdict:                    verdict,
		GateFilonQuadSafe:          gateSafe,
		ProofDigestSHA256:          digestHex,
	}, nil
}
