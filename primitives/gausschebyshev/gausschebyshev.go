// Package gausschebyshev implements closed-form Gauss-Chebyshev First & Second Kind
// (T_n arcsine singular 1/sqrt(1-u^2) and U_n semicircular sqrt(1-u^2)) spectral quadrature
// with degree 2n-1 moment exactness (d=0..15) and SLA settlement verification (491st RawGo Primitive).
package gausschebyshev

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ChebyshevPool defines one regional billing pool integrated under Chebyshev First or Second Kind weights.
type ChebyshevPool struct {
	PoolName      string    `json:"pool_name"`
	ChebyshevKind int       `json:"chebyshev_kind"` // 1 => (1-u^2)^(-1/2), 2 => (1-u^2)^(+1/2)
	OrderN        int       `json:"order_n"`
	BaseHourlyUSD float64   `json:"base_hourly_usd"`
	PolyCoeffs    []float64 `json:"poly_coeffs"` // smooth modulation sum_{d} c_d u^d on [-1, 1]
	WindowHours   float64   `json:"window_hours"`
}

// GaussChebyshevSpec configures a Gauss-Chebyshev SLA settlement run.
type GaussChebyshevSpec struct {
	IntegratorName     string          `json:"integrator_name"`
	Preset             string          `json:"preset"`
	Pools              []ChebyshevPool `json:"pools"`
	WindowBudgetCapUSD float64         `json:"window_budget_cap_usd"`
}

// ChebyshevPoolResult summarizes per-pool Gauss-Chebyshev quadrature vs exact moments and uniform midpoint.
type ChebyshevPoolResult struct {
	PoolName                string  `json:"pool_name"`
	ChebyshevKind           int     `json:"chebyshev_kind"`
	OrderN                  int     `json:"order_n"`
	ExpectedHourlyUSD       float64 `json:"expected_hourly_usd"`
	SettledSpendUSD         float64 `json:"settled_spend_usd"`
	ChebyshevAnalyticAbsErr float64 `json:"chebyshev_analytic_abs_err"`
	MidpointSameNodesAbsErr float64 `json:"midpoint_same_nodes_abs_err"`
	ClampedSpendSharePct    int     `json:"clamped_spend_share_pct"`
}

// GaussChebyshevReport summarizes a verified Gauss-Chebyshev First/Second Kind quadrature run.
type GaussChebyshevReport struct {
	PlanID                     string                `json:"plan_id"`
	IntegratorName             string                `json:"integrator_name"`
	Preset                     string                `json:"preset"`
	PoolsCount                 int                   `json:"pools_count"`
	TotalChebyshevNodesEvals   int                   `json:"total_chebyshev_nodes_evals"`
	FineMidpointNeededEvals    int                   `json:"fine_midpoint_needed_evals"`
	SavedEvalsVsMidpoint       int                   `json:"saved_evals_vs_midpoint"`
	TotalSettledSpendUSD       float64               `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD         float64               `json:"window_budget_cap_usd"`
	MaxChebyshevAnalyticAbsErr float64               `json:"max_chebyshev_analytic_abs_err"`
	MaxMidpointSameNodesErr    float64               `json:"max_midpoint_same_nodes_err"`
	SpendUtilizationPct        float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                   `json:"clamped_spend_ring_pct"`
	MomentExact2NMinus1OK      bool                  `json:"moment_exact_2n_minus_1_ok"`
	InteriorNodesPiWeightSumOK bool                  `json:"interior_nodes_pi_weight_sum_ok"`
	BeatsUniformMidpointRuleOK bool                  `json:"beats_uniform_midpoint_rule_ok"`
	AssuranceScorePct          int                   `json:"assurance_score_pct"`
	Diagnostic                 string                `json:"diagnostic"`
	PoolResults                []ChebyshevPoolResult `json:"pool_results"`
	Verdict                    string                `json:"verdict"`
	GateGaussChebyshevSafe     bool                  `json:"gate_gauss_chebyshev_safe"`
	ProofDigestSHA256          string                `json:"proof_digest_sha256"`
}

// ChebyshevNodesAndWeights returns ascending nodes x[0..n-1] in (-1, 1) and positive weights w[0..n-1]
// for Chebyshev First Kind (kind=1, weight (1-u^2)^(-1/2), sum w_k = pi) or Second Kind
// (kind=2, weight (1-u^2)^(+1/2), sum w_k = pi/2).
func ChebyshevNodesAndWeights(kind, n int) ([]float64, []float64, error) {
	if n < 2 || n > 128 {
		return nil, nil, fmt.Errorf("gausschebyshev: order_n %d out of supported range [2..128]", n)
	}
	if kind != 1 && kind != 2 {
		return nil, nil, fmt.Errorf("gausschebyshev: chebyshev_kind must be 1 or 2, got %d", kind)
	}
	xs := make([]float64, n)
	ws := make([]float64, n)
	if kind == 1 {
		w := math.Pi / float64(n)
		for k := 1; k <= n; k++ {
			// Ascending order: j = n - k + 1 maps theta from near pi to near 0.
			theta := float64(2*(n-k)+1) * math.Pi / float64(2*n)
			xs[k-1] = math.Cos(theta)
			ws[k-1] = w
		}
	} else {
		scale := math.Pi / float64(n+1)
		for k := 1; k <= n; k++ {
			theta := float64(n-k+1) * math.Pi / float64(n+1)
			s := math.Sin(theta)
			xs[k-1] = math.Cos(theta)
			ws[k-1] = scale * s * s
		}
	}
	return xs, ws, nil
}

// exactChebyshevMoment computes int_{-1}^{+1} u^d * w_kind(u) du analytically.
func exactChebyshevMoment(kind, d int) float64 {
	if d%2 != 0 {
		return 0.0
	}
	m := d / 2
	// Ratio (2m)! / (4^m * (m!)^2) computed stably via multiplicative product prod_{j=1..m} (2j-1)/(2j).
	prod := 1.0
	for j := 1; j <= m; j++ {
		prod *= float64(2*j-1) / float64(2*j)
	}
	if kind == 1 {
		return math.Pi * prod
	}
	return (math.Pi / 2.0) * (prod / float64(m+1))
}

func evalPoly(coeffs []float64, u float64) float64 {
	acc := 0.0
	for i := len(coeffs) - 1; i >= 0; i-- {
		acc = acc*u + coeffs[i]
	}
	return acc
}

func uniformMidpointWeighted(kind, n int, coeffs []float64) float64 {
	h := 2.0 / float64(n)
	sum := 0.0
	for k := 0; k < n; k++ {
		u := -1.0 + (float64(k)+0.5)*h
		oneMinusU2 := max(1e-12, 1.0-u*u)
		var wt float64
		if kind == 1 {
			wt = 1.0 / math.Sqrt(oneMinusU2)
		} else {
			wt = math.Sqrt(oneMinusU2)
		}
		sum += h * wt * evalPoly(coeffs, u)
	}
	return sum
}

// PresetGaussChebyshevSpec returns one of the three canonical Gauss-Chebyshev SLA presets.
func PresetGaussChebyshevSpec(preset, integratorName string) GaussChebyshevSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "gauss-chebyshev-v71"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_gauss_chebyshev_arcsine_optimal"
	}

	basePools := []ChebyshevPool{
		{
			PoolName:      "us-east-arcsine",
			ChebyshevKind: 1,
			OrderN:        8,
			BaseHourlyUSD: 14.50,
			PolyCoeffs:    []float64{1.0, 0.15, 0.45, -0.08, 0.22, 0.0, 0.12},
			WindowHours:   24.0,
		},
		{
			PoolName:      "eu-central-semicircle",
			ChebyshevKind: 2,
			OrderN:        8,
			BaseHourlyUSD: 16.00,
			PolyCoeffs:    []float64{1.0, -0.10, 0.38, 0.05, 0.26, 0.0, 0.14},
			WindowHours:   24.0,
		},
		{
			PoolName:      "ap-south-arcsine",
			ChebyshevKind: 1,
			OrderN:        8,
			BaseHourlyUSD: 11.20,
			PolyCoeffs:    []float64{1.0, 0.12, 0.40, 0.04, 0.18, 0.0, 0.10},
			WindowHours:   24.0,
		},
	}

	switch p {
	case "arcsine_endpoint_surge_near_cap_warn":
		warnPools := []ChebyshevPool{
			{
				PoolName:      "us-east-edge-arcsine",
				ChebyshevKind: 1,
				OrderN:        8,
				BaseHourlyUSD: 28.50,
				PolyCoeffs:    []float64{1.0, 0.18, 0.62, 0.05, 0.34, 0.0, 0.18},
				WindowHours:   24.0,
			},
			{
				PoolName:      "eu-central-edge-arcsine",
				ChebyshevKind: 1,
				OrderN:        8,
				BaseHourlyUSD: 22.00,
				PolyCoeffs:    []float64{1.0, -0.12, 0.55, 0.04, 0.28, 0.0, 0.15},
				WindowHours:   24.0,
			},
		}
		return GaussChebyshevSpec{
			IntegratorName:     name,
			Preset:             p,
			Pools:              warnPools,
			WindowBudgetCapUSD: 2280.00,
		}
	case "critical_chebyshev_arcsine_cap_breach":
		breachPools := []ChebyshevPool{
			{
				PoolName:      "us-east-surge-breach",
				ChebyshevKind: 1,
				OrderN:        8,
				BaseHourlyUSD: 44.00,
				PolyCoeffs:    []float64{1.0, 0.20, 0.75, 0.05, 0.42, 0.0, 0.22},
				WindowHours:   24.0,
			},
			{
				PoolName:      "eu-central-surge-breach",
				ChebyshevKind: 1,
				OrderN:        8,
				BaseHourlyUSD: 36.00,
				PolyCoeffs:    []float64{1.0, -0.15, 0.68, 0.04, 0.36, 0.0, 0.18},
				WindowHours:   24.0,
			},
		}
		return GaussChebyshevSpec{
			IntegratorName:     name,
			Preset:             p,
			Pools:              breachPools,
			WindowBudgetCapUSD: 980.00,
		}
	default:
		return GaussChebyshevSpec{
			IntegratorName:     name,
			Preset:             "certified_gauss_chebyshev_arcsine_optimal",
			Pools:              basePools,
			WindowBudgetCapUSD: 1950.00,
		}
	}
}

// SolveGaussChebyshev evaluates all pools via closed-form Gauss-Chebyshev First/Second Kind quadrature,
// certifies degree 2n-1 moment exactness (d=0..15) and interior node/weight invariants, and signs a SHA-256 digest.
func SolveGaussChebyshev(spec GaussChebyshevSpec) (*GaussChebyshevReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("gausschebyshev: integrator_name is required")
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("gausschebyshev: at least one pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1950.00
	}

	results := make([]ChebyshevPoolResult, 0, len(spec.Pools))
	totalNodes := 0
	fineMidEvals := 0
	totalSpend := 0.0
	maxChebErr := 0.0
	maxMidErr := 0.0
	momentOK := true
	interiorWeightOK := true
	beatsMidOK := true

	rawSpends := make([]float64, len(spec.Pools))

	for idx, pl := range spec.Pools {
		xs, ws, err := ChebyshevNodesAndWeights(pl.ChebyshevKind, pl.OrderN)
		if err != nil {
			return nil, err
		}
		// 1. Check interior nodes (-1 < x_0 < ... < x_{n-1} < 1), symmetry x_k + x_{n-1-k} == 0, and weight sum == mu_0.
		wSum := 0.0
		for k := 0; k < pl.OrderN; k++ {
			if xs[k] <= -1.0 || xs[k] >= 1.0 || ws[k] <= 0 {
				interiorWeightOK = false
			}
			if k > 0 && xs[k] <= xs[k-1] {
				interiorWeightOK = false
			}
			if math.Abs(xs[k]+xs[pl.OrderN-1-k]) > 1e-12 {
				interiorWeightOK = false
			}
			wSum += ws[k]
		}
		wantMu0 := exactChebyshevMoment(pl.ChebyshevKind, 0)
		if math.Abs(wSum-wantMu0) > 1e-12 {
			interiorWeightOK = false
		}

		// 2. Verify exact degree 2n - 1 polynomial moments (up to d=15 when n >= 8).
		maxDeg := 2*pl.OrderN - 1
		for d := 0; d <= maxDeg; d++ {
			qMom := 0.0
			for k := 0; k < pl.OrderN; k++ {
				qMom += ws[k] * math.Pow(xs[k], float64(d))
			}
			eMom := exactChebyshevMoment(pl.ChebyshevKind, d)
			if math.Abs(qMom-eMom) > 1e-11 {
				momentOK = false
			}
		}

		// 3. Quadrature vs analytic polynomial moment integral vs uniform midpoint rule on same node count.
		quadIntegral := 0.0
		for k := 0; k < pl.OrderN; k++ {
			quadIntegral += ws[k] * evalPoly(pl.PolyCoeffs, xs[k])
		}
		analyticIntegral := 0.0
		for d, c := range pl.PolyCoeffs {
			analyticIntegral += c * exactChebyshevMoment(pl.ChebyshevKind, d)
		}
		midIntegral := uniformMidpointWeighted(pl.ChebyshevKind, pl.OrderN, pl.PolyCoeffs)

		// Normalize by mu_0 so normalized expectation equals 1.0 when PolyCoeffs == [1.0].
		normQuad := quadIntegral / wantMu0
		normAnalytic := analyticIntegral / wantMu0
		normMid := midIntegral / wantMu0

		hrs := pl.WindowHours
		if hrs <= 0 {
			hrs = 24.0
		}
		expectedHourly := pl.BaseHourlyUSD * normQuad
		settled := expectedHourly * hrs
		chebErr := math.Abs(pl.BaseHourlyUSD*hrs*normQuad - pl.BaseHourlyUSD*hrs*normAnalytic)
		midErr := math.Abs(pl.BaseHourlyUSD*hrs*normMid - pl.BaseHourlyUSD*hrs*normAnalytic)

		if chebErr > maxChebErr {
			maxChebErr = chebErr
		}
		if midErr > maxMidErr {
			maxMidErr = midErr
		}
		if chebErr >= midErr {
			beatsMidOK = false
		}

		rawSpends[idx] = settled
		totalSpend += settled
		totalNodes += pl.OrderN
		fineMidEvals += pl.OrderN * 128

		results = append(results, ChebyshevPoolResult{
			PoolName:                pl.PoolName,
			ChebyshevKind:           pl.ChebyshevKind,
			OrderN:                  pl.OrderN,
			ExpectedHourlyUSD:       math.Round(expectedHourly*100) / 100,
			SettledSpendUSD:         math.Round(settled*100) / 100,
			ChebyshevAnalyticAbsErr: chebErr,
			MidpointSameNodesAbsErr: math.Round(midErr*10000) / 10000,
		})
	}

	for i := range results {
		share := 0
		if totalSpend > 0 {
			share = int(math.Round((rawSpends[i] / totalSpend) * 100))
		}
		if share < 0 {
			share = 0
		}
		if share > 100 {
			share = 100
		}
		results[i].ClampedSpendSharePct = share
	}

	totalSpendRounded := math.Round(totalSpend*100) / 100
	utilPct := math.Round((totalSpendRounded/capUSD)*10000) / 100
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_GAUSS_CHEBYSHEV_ARCSINE_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !momentOK || !interiorWeightOK || !beatsMidOK || totalSpendRounded > capUSD {
		verdict = "BREACH_GAUSS_CHEBYSHEV_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 24
	} else if utilPct >= 75.0 {
		verdict = "WARN_GAUSS_CHEBYSHEV_ENDPOINT_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	diag := fmt.Sprintf(
		"Gauss-Chebyshev (491st) %s on %s: %d pools, spend=$%.2f/$%.2f (%.1f%%), %d Chebyshev vs %d midpoint evals, maxErr=%.2e vs mid $%.2f, moment15=%v, piSum=%v",
		verdict, name, len(results), totalSpendRounded, capUSD, utilPct, totalNodes, fineMidEvals, maxChebErr, maxMidErr, momentOK, interiorWeightOK,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gc491|%s|%s|%d|%d|%.2f|%.2f|%v|%v|%v|%s",
		name, spec.Preset, len(results), totalNodes, totalSpendRounded, capUSD, momentOK, interiorWeightOK, beatsMidOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &GaussChebyshevReport{
		PlanID:                     "gc_" + digest[:12],
		IntegratorName:             name,
		Preset:                     spec.Preset,
		PoolsCount:                 len(results),
		TotalChebyshevNodesEvals:   totalNodes,
		FineMidpointNeededEvals:    fineMidEvals,
		SavedEvalsVsMidpoint:       max(0, fineMidEvals-totalNodes),
		TotalSettledSpendUSD:       totalSpendRounded,
		WindowBudgetCapUSD:         capUSD,
		MaxChebyshevAnalyticAbsErr: maxChebErr,
		MaxMidpointSameNodesErr:    math.Round(maxMidErr*10000) / 10000,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		MomentExact2NMinus1OK:      momentOK,
		InteriorNodesPiWeightSumOK: interiorWeightOK,
		BeatsUniformMidpointRuleOK: beatsMidOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		PoolResults:                results,
		Verdict:                    verdict,
		GateGaussChebyshevSafe:     gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
