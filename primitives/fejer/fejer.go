// Package fejer implements Leopold Fejér's (Math. Z., 1933) First and Second positive-weight
// open trigonometric spectral quadrature rules on (-1, 1) with strictly positive weights
// summing to 2, zero endpoint evaluations, and exact integration of degree <= n-1 polynomials.
package fejer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PoolSpec configures one cloud billing pool settled via Fejér First or Second quadrature.
type PoolSpec struct {
	PoolName      string  `json:"pool_name"`
	FejerKind     int     `json:"fejer_kind"` // 1 (Chebyshev-I zeros) or 2 (interior Chebyshev-II zeros)
	OrderN        int     `json:"order_n"`
	BaseHourlyUSD float64 `json:"base_hourly_usd"`
	SurgeScaleUSD float64 `json:"surge_scale_usd"`
	DecayAlpha    float64 `json:"decay_alpha"`
	WindowHours   float64 `json:"window_hours"`
}

// FejerSpec configures a multi-pool Fejér spectral SLA settlement window.
type FejerSpec struct {
	IntegratorName     string     `json:"integrator_name"`
	Preset             string     `json:"preset"`
	Pools              []PoolSpec `json:"pools"`
	WindowBudgetCapUSD float64    `json:"window_budget_cap_usd"`
}

// PoolSettlement summarizes Fejér spectral accuracy against exact closed-form integrals and midpoint rules.
type PoolSettlement struct {
	PoolName                string  `json:"pool_name"`
	FejerKind               int     `json:"fejer_kind"`
	OrderN                  int     `json:"order_n"`
	ExpectedHourlyUSD       float64 `json:"expected_hourly_usd"`
	SettledSpendUSD         float64 `json:"settled_spend_usd"`
	FejerAnalyticAbsErr     float64 `json:"fejer_analytic_abs_err"`
	MidpointSameNodesAbsErr float64 `json:"midpoint_same_nodes_abs_err"`
	ClampedSpendSharePct    int     `json:"clamped_spend_share_pct"`
}

// FejerReport records the certified Fejér First & Second positive-weight SLA plan.
type FejerReport struct {
	PlanID                      string           `json:"plan_id"`
	IntegratorName              string           `json:"integrator_name"`
	Preset                      string           `json:"preset"`
	PoolsCount                  int              `json:"pools_count"`
	TotalFejerNodesEvals        int              `json:"total_fejer_nodes_evals"`
	FineMidpointNeededEvals     int              `json:"fine_midpoint_needed_evals"`
	SavedEvalsVsMidpoint        int              `json:"saved_evals_vs_midpoint"`
	TotalSettledSpendUSD        float64          `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD          float64          `json:"window_budget_cap_usd"`
	MaxFejerAnalyticAbsErr      float64          `json:"max_fejer_analytic_abs_err"`
	MaxMidpointSameNodesErr     float64          `json:"max_midpoint_same_nodes_err"`
	SpendUtilizationPct         float64          `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int              `json:"clamped_spend_ring_pct"`
	MomentExactDegreeNMinus1OK  bool             `json:"moment_exact_degree_n_minus_1_ok"`
	StrictlyPositiveOpenNodesOK bool             `json:"strictly_positive_open_nodes_ok"`
	BeatsUniformMidpointRuleOK  bool             `json:"beats_uniform_midpoint_rule_ok"`
	AssuranceScorePct           int              `json:"assurance_score_pct"`
	Diagnostic                  string           `json:"diagnostic"`
	PoolResults                 []PoolSettlement `json:"pool_results"`
	Verdict                     string           `json:"verdict"`
	GateFejerSafe               bool             `json:"gate_fejer_safe"`
	ProofDigestSHA256           string           `json:"proof_digest_sha256"`
}

// NodesAndWeights computes n-point Fejér First Rule (kind=1) or Fejér Second Rule (kind=2)
// interior nodes u_k in (-1, 1) and strictly positive weights w_k > 0 with sum(w_k) = 2.
func NodesAndWeights(kind, n int) ([]float64, []float64, error) {
	if kind != 1 && kind != 2 {
		return nil, nil, fmt.Errorf("fejer: kind must be 1 or 2 (got %d)", kind)
	}
	if n < 1 || n > 512 {
		return nil, nil, fmt.Errorf("fejer: order n must be in 1..512 (got %d)", n)
	}
	nodes := make([]float64, n)
	weights := make([]float64, n)

	if kind == 1 {
		half := (n - 1) / 2
		for k := 0; k < n; k++ {
			theta := float64(2*k+1) * math.Pi / float64(2*n)
			nodes[k] = math.Cos(theta)
			sum := 0.0
			for m := 1; m <= half; m++ {
				sum += math.Cos(float64(2*m)*theta) / float64(4*m*m-1)
			}
			weights[k] = (2.0 / float64(n)) * (1.0 - 2.0*sum)
		}
		return nodes, weights, nil
	}

	limit := (n + 1) / 2
	for idx := 0; idx < n; idx++ {
		k := idx + 1
		theta := float64(k) * math.Pi / float64(n+1)
		nodes[idx] = math.Cos(theta)
		sum := 0.0
		for m := 1; m <= limit; m++ {
			odd := float64(2*m - 1)
			sum += math.Sin(odd*theta) / odd
		}
		weights[idx] = (4.0 * math.Sin(theta) / float64(n+1)) * sum
	}
	return nodes, weights, nil
}

func verifyRuleInvariants(kind, n int) (momentOK bool, positiveOpenOK bool) {
	nodes, weights, err := NodesAndWeights(kind, n)
	if err != nil {
		return false, false
	}
	wSum := 0.0
	for i := 0; i < n; i++ {
		if nodes[i] <= -1.0 || nodes[i] >= 1.0 || weights[i] <= 0 {
			return false, false
		}
		wSum += weights[i]
	}
	if math.Abs(wSum-2.0) > 1e-12 {
		return false, false
	}

	maxDeg := n - 1
	if n%2 == 1 {
		maxDeg = n
	}
	for d := 0; d <= maxDeg; d++ {
		got := 0.0
		for i := 0; i < n; i++ {
			got += weights[i] * math.Pow(nodes[i], float64(d))
		}
		want := 0.0
		if d%2 == 0 {
			want = 2.0 / float64(d+1)
		}
		if math.Abs(got-want) > 1e-11 {
			return false, true
		}
	}
	return true, true
}

// Smooth exponential + quadratic SLA rate curve f(u) = base + surge * exp(alpha * u) + 0.5*surge*u^2 on [-1, 1],
// whose exact average (1/2) * \int_{-1}^1 f(u) du = base + surge * sinh(alpha)/alpha + surge/6.
func evalSLARate(p PoolSpec, u float64) float64 {
	return p.BaseHourlyUSD + p.SurgeScaleUSD*math.Exp(p.DecayAlpha*u) + 0.5*p.SurgeScaleUSD*u*u
}

func exactAverageSLARate(p PoolSpec) float64 {
	sinhOverA := 1.0
	if math.Abs(p.DecayAlpha) > 1e-9 {
		sinhOverA = math.Sinh(p.DecayAlpha) / p.DecayAlpha
	}
	return p.BaseHourlyUSD + p.SurgeScaleUSD*sinhOverA + p.SurgeScaleUSD/6.0
}

func midpointAverageSLARate(p PoolSpec, m int) float64 {
	h := 2.0 / float64(m)
	sum := 0.0
	for i := 0; i < m; i++ {
		u := -1.0 + (float64(i)+0.5)*h
		sum += evalSLARate(p, u)
	}
	return (sum * h) / 2.0
}

// PresetFejerSpec returns deterministic clean, surge-warn, or budget-breach Fejér presets.
func PresetFejerSpec(preset, integratorName string) FejerSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "fejer-quadrature-v72"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_fejer_positive_open_optimal"
	}

	switch p {
	case "fejer_open_endpoint_surge_near_cap_warn":
		return FejerSpec{
			IntegratorName:     name,
			Preset:             p,
			WindowBudgetCapUSD: 2450.0,
			Pools: []PoolSpec{
				{PoolName: "us-east-fejer1-edge", FejerKind: 1, OrderN: 10, BaseHourlyUSD: 28.0, SurgeScaleUSD: 14.5, DecayAlpha: 1.4, WindowHours: 24.0},
				{PoolName: "eu-central-fejer2-open", FejerKind: 2, OrderN: 10, BaseHourlyUSD: 22.0, SurgeScaleUSD: 11.0, DecayAlpha: 1.3, WindowHours: 24.0},
			},
		}
	case "critical_fejer_budget_cap_breach":
		return FejerSpec{
			IntegratorName:     name,
			Preset:             p,
			WindowBudgetCapUSD: 960.0,
			Pools: []PoolSpec{
				{PoolName: "us-east-surge-breach", FejerKind: 1, OrderN: 10, BaseHourlyUSD: 44.0, SurgeScaleUSD: 22.0, DecayAlpha: 1.5, WindowHours: 24.0},
				{PoolName: "eu-central-surge-breach", FejerKind: 2, OrderN: 10, BaseHourlyUSD: 36.0, SurgeScaleUSD: 18.0, DecayAlpha: 1.4, WindowHours: 24.0},
			},
		}
	default:
		return FejerSpec{
			IntegratorName:     name,
			Preset:             "certified_fejer_positive_open_optimal",
			WindowBudgetCapUSD: 2350.0,
			Pools: []PoolSpec{
				{PoolName: "us-east-fejer1-core", FejerKind: 1, OrderN: 10, BaseHourlyUSD: 16.0, SurgeScaleUSD: 6.5, DecayAlpha: 1.2, WindowHours: 24.0},
				{PoolName: "eu-west-fejer2-open", FejerKind: 2, OrderN: 10, BaseHourlyUSD: 13.5, SurgeScaleUSD: 5.5, DecayAlpha: 1.1, WindowHours: 24.0},
				{PoolName: "ap-northeast-fejer1", FejerKind: 1, OrderN: 10, BaseHourlyUSD: 11.0, SurgeScaleUSD: 4.5, DecayAlpha: 1.0, WindowHours: 24.0},
			},
		}
	}
}

// SolveFejer settles multi-pool cloud SLA windows via Fejér's First & Second positive-weight rules.
func SolveFejer(spec FejerSpec) (*FejerReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("fejer: integrator_name is required")
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("fejer: at least one pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1980.0
	}

	momentAllOK := true
	posOpenAllOK := true
	beatsMidOK := true

	totalEvals := 0
	fineMidEvals := len(spec.Pools) * 1024
	totalSpend := 0.0
	maxFejerErr := 0.0
	maxMidErr := 0.0

	results := make([]PoolSettlement, 0, len(spec.Pools))
	for _, pl := range spec.Pools {
		kind := pl.FejerKind
		if kind != 1 && kind != 2 {
			kind = 1
		}
		orderN := pl.OrderN
		if orderN < 4 {
			orderN = 10
		}
		hours := pl.WindowHours
		if hours <= 0 {
			hours = 24.0
		}

		mOK, pOK := verifyRuleInvariants(kind, orderN)
		if !mOK {
			momentAllOK = false
		}
		if !pOK {
			posOpenAllOK = false
		}

		nodes, weights, err := NodesAndWeights(kind, orderN)
		if err != nil {
			return nil, err
		}
		quadSum := 0.0
		for i := 0; i < orderN; i++ {
			quadSum += weights[i] * evalSLARate(pl, nodes[i])
		}
		avgHourly := quadSum / 2.0
		settled := avgHourly * hours

		exactSpend := exactAverageSLARate(pl) * hours
		midSpend := midpointAverageSLARate(pl, orderN) * hours

		fErr := math.Abs(settled - exactSpend)
		mErr := math.Abs(midSpend - exactSpend)
		if fErr >= mErr {
			beatsMidOK = false
		}
		if fErr > maxFejerErr {
			maxFejerErr = fErr
		}
		if mErr > maxMidErr {
			maxMidErr = mErr
		}

		totalEvals += orderN
		totalSpend += settled
		results = append(results, PoolSettlement{
			PoolName:                pl.PoolName,
			FejerKind:               kind,
			OrderN:                  orderN,
			ExpectedHourlyUSD:       math.Round(avgHourly*100) / 100,
			SettledSpendUSD:         math.Round(settled*100) / 100,
			FejerAnalyticAbsErr:     fErr,
			MidpointSameNodesAbsErr: math.Round(mErr*10000) / 10000,
		})
	}

	for i := range results {
		if totalSpend > 0 {
			results[i].ClampedSpendSharePct = int(math.Round((results[i].SettledSpendUSD / totalSpend) * 100))
		}
	}

	totalSpend = math.Round(totalSpend*100) / 100
	utilPct := math.Round((totalSpend/capUSD)*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_FEJER_POSITIVE_OPEN_OPTIMAL"
	safe := momentAllOK && posOpenAllOK && beatsMidOK && totalSpend <= capUSD
	assurance := 100
	switch {
	case !momentAllOK || !posOpenAllOK || !beatsMidOK || totalSpend > capUSD:
		verdict = "BREACH_FEJER_BUDGET_EXCEEDED"
		safe = false
		assurance = 25
	case totalSpend >= capUSD*0.76:
		verdict = "WARN_FEJER_SURGE_NEAR_CAP"
		safe = true
		assurance = 84
	}

	diag := fmt.Sprintf(
		"Fejer %s on %s: spend=$%.2f/$%.2f across %d pools (%d Fejer vs %d midpoint evals), maxErr=%.2e.",
		verdict, name, totalSpend, capUSD, len(results), totalEvals, fineMidEvals, maxFejerErr,
	)

	digestMaterial := fmt.Sprintf("%s|%s|%d|%.2f|%.2f|%v|%v|%v|%s",
		name, spec.Preset, totalEvals, totalSpend, capUSD, momentAllOK, posOpenAllOK, beatsMidOK, verdict)
	sum := sha256.Sum256([]byte(digestMaterial))
	digestHex := hex.EncodeToString(sum[:])

	return &FejerReport{
		PlanID:                      "fej_" + digestHex[:12],
		IntegratorName:              name,
		Preset:                      spec.Preset,
		PoolsCount:                  len(results),
		TotalFejerNodesEvals:        totalEvals,
		FineMidpointNeededEvals:     fineMidEvals,
		SavedEvalsVsMidpoint:        fineMidEvals - totalEvals,
		TotalSettledSpendUSD:        totalSpend,
		WindowBudgetCapUSD:          capUSD,
		MaxFejerAnalyticAbsErr:      maxFejerErr,
		MaxMidpointSameNodesErr:     math.Round(maxMidErr*10000) / 10000,
		SpendUtilizationPct:         utilPct,
		ClampedSpendRingPct:         ringPct,
		MomentExactDegreeNMinus1OK:  momentAllOK,
		StrictlyPositiveOpenNodesOK: posOpenAllOK,
		BeatsUniformMidpointRuleOK:  beatsMidOK,
		AssuranceScorePct:           assurance,
		Diagnostic:                  diag,
		PoolResults:                 results,
		Verdict:                     verdict,
		GateFejerSafe:               safe,
		ProofDigestSHA256:           digestHex,
	}, nil
}
