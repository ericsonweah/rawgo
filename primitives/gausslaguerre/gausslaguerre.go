// Package gausslaguerre implements Golub-Welsch Gauss-Laguerre spectral quadrature
// over [0, +infinity) with weight e^{-u} (479th RawGo Primitive, exact algebraic degree 2n-1)
// for unbounded exponential-tail SLA drain & cooldown settlement in 100% Go stdlib.
package gausslaguerre

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// LaguerrePoolSpec models an unbounded exponential-decay SLA drain tariff on [0, +infinity):
// r(t) = exp(-DecayLambda * t) * (PolyC0 + PolyC1*t + PolyC2*t^2 + PolyC3*t^3)
type LaguerrePoolSpec struct {
	PoolName     string  `json:"pool_name"`
	UnitPriceUSD float64 `json:"unit_price_usd"`
	DecayLambda  float64 `json:"decay_lambda"`
	PolyC0       float64 `json:"poly_c0"`
	PolyC1       float64 `json:"poly_c1"`
	PolyC2       float64 `json:"poly_c2"`
	PolyC3       float64 `json:"poly_c3"`
	OrderN       int     `json:"order_n"`
}

// GaussLaguerreSpec configures a multi-pool Gauss-Laguerre exponential-tail SLA settlement.
type GaussLaguerreSpec struct {
	IntegratorName     string             `json:"integrator_name"`
	Preset             string             `json:"preset"`
	WindowBudgetCapUSD float64            `json:"window_budget_cap_usd"`
	Pools              []LaguerrePoolSpec `json:"pools"`
}

// LaguerrePoolResult captures per-pool Gauss-Laguerre unbounded integral vs truncated trapezoid error.
type LaguerrePoolResult struct {
	PoolName                  string  `json:"pool_name"`
	DecayLambda               float64 `json:"decay_lambda"`
	OrderN                    int     `json:"order_n"`
	IntegratedTailUnits       float64 `json:"integrated_tail_units"`
	SettledSpendUSD           float64 `json:"settled_spend_usd"`
	LaguerreAnalyticAbsErr    float64 `json:"laguerre_analytic_abs_err"`
	TruncatedTrapSameNodesErr float64 `json:"truncated_trap_same_nodes_err"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
}

// GaussLaguerreReport certifies degree-(2n-1) moment exactness, Golub-Welsch positivity, and SLA spend.
type GaussLaguerreReport struct {
	PlanID                     string               `json:"plan_id"`
	IntegratorName             string               `json:"integrator_name"`
	Preset                     string               `json:"preset"`
	PoolsCount                 int                  `json:"pools_count"`
	TotalLaguerreNodesEvals    int                  `json:"total_laguerre_nodes_evals"`
	FineCutoffTrapNeededEvals  int                  `json:"fine_cutoff_trap_needed_evals"`
	SavedEvalsVsCutoffTrap     int                  `json:"saved_evals_vs_cutoff_trap"`
	TotalSettledSpendUSD       float64              `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD         float64              `json:"window_budget_cap_usd"`
	MaxLaguerreAnalyticAbsErr  float64              `json:"max_laguerre_analytic_abs_err"`
	MaxTruncatedTrapErr        float64              `json:"max_truncated_trap_err"`
	SpendUtilizationPct        float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                  `json:"clamped_spend_ring_pct"`
	MomentExact2NMinus1OK      bool                 `json:"moment_exact_2n_minus_1_ok"`
	PositiveNodesWeightsSumOK  bool                 `json:"positive_nodes_weights_sum_ok"`
	BeatsTruncatedTrapezoidOK  bool                 `json:"beats_truncated_trapezoid_ok"`
	AssuranceScorePct          int                  `json:"assurance_score_pct"`
	Diagnostic                 string               `json:"diagnostic"`
	PoolResults                []LaguerrePoolResult `json:"pool_results"`
	Verdict                    string               `json:"verdict"`
	GateGaussLaguerreSafe      bool                 `json:"gate_gauss_laguerre_safe"`
	ProofDigestSHA256          string               `json:"proof_digest_sha256"`
}

// ComputeGaussLaguerreRule computes n-point Gauss-Laguerre nodes x_k > 0 and weights w_k > 0
// via Golub-Welsch symmetric tridiagonal QR iteration (d_k = 2k+1, e_k = k+1).
func ComputeGaussLaguerreRule(n int) (nodes, weights []float64) {
	if n < 1 {
		n = 8
	}
	d := make([]float64, n)
	e := make([]float64, n)
	z := make([]float64, n) // first row of orthogonal eigenvector matrix
	for k := 0; k < n; k++ {
		d[k] = float64(2*k + 1)
		if k < n-1 {
			e[k] = float64(k + 1)
		}
	}
	z[0] = 1.0

	// Implicit QL iteration with Wilkinson shift (Golub-Welsch)
	for l := 0; l < n; l++ {
		iter := 0
		for {
			m := l
			for ; m < n-1; m++ {
				dd := math.Abs(d[m]) + math.Abs(d[m+1])
				if math.Abs(e[m])+dd == dd {
					break
				}
			}
			if m == l {
				break
			}
			iter++
			if iter > 80 {
				break
			}
			g := (d[l+1] - d[l]) / (2.0 * e[l])
			r := math.Hypot(g, 1.0)
			if g >= 0 {
				g = d[m] - d[l] + e[l]/(g+r)
			} else {
				g = d[m] - d[l] + e[l]/(g-r)
			}
			s, c, p := 1.0, 1.0, 0.0
			for i := m - 1; i >= l; i-- {
				f := s * e[i]
				b := c * e[i]
				r = math.Hypot(f, g)
				e[i+1] = r
				if r == 0.0 {
					d[i+1] -= p
					e[m] = 0.0
					break
				}
				s = f / r
				c = g / r
				g = d[i+1] - p
				r = (d[i]-g)*s + 2.0*c*b
				p = s * r
				d[i+1] = g + p
				g = c*r - b
				// Update first row of eigenvector matrix
				f = z[i+1]
				z[i+1] = s*z[i] + c*f
				z[i] = c*z[i] - s*f
			}
			if r == 0.0 && e[m] == 0.0 {
				continue
			}
			d[l] -= p
			e[l] = g
			e[m] = 0.0
		}
	}

	type pair struct{ x, w float64 }
	pairs := make([]pair, n)
	for k := 0; k < n; k++ {
		pairs[k] = pair{x: d[k], w: z[k] * z[k]}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].x < pairs[j].x })
	nodes = make([]float64, n)
	weights = make([]float64, n)
	for k, p := range pairs {
		nodes[k] = p.x
		weights[k] = p.w
	}
	return nodes, weights
}

func truncatedTrapezoidOnCutoff(fn func(float64) float64, cutoff float64, evals int) float64 {
	if evals < 2 {
		evals = 8
	}
	h := cutoff / float64(evals-1)
	sum := 0.5 * (fn(0.0) + fn(cutoff))
	for i := 1; i < evals-1; i++ {
		sum += fn(float64(i) * h)
	}
	return sum * h
}

// PresetGaussLaguerreSpec returns deterministic Gauss-Laguerre exponential-tail SLA scenarios.
func PresetGaussLaguerreSpec(preset, integratorName string) GaussLaguerreSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "gauss-laguerre-v68"
	}
	switch strings.TrimSpace(preset) {
	case "long_tail_drain_surge_near_cap_warn", "tail_warn":
		return GaussLaguerreSpec{
			IntegratorName:     name,
			Preset:             "long_tail_drain_surge_near_cap_warn",
			WindowBudgetCapUSD: 1680.0,
			Pools: []LaguerrePoolSpec{
				{PoolName: "us-east-drain", UnitPriceUSD: 2.15, DecayLambda: 0.35, PolyC0: 38.0, PolyC1: 14.0, PolyC2: 2.2, PolyC3: 0.25, OrderN: 8},
				{PoolName: "eu-central-drain", UnitPriceUSD: 1.95, DecayLambda: 0.40, PolyC0: 34.0, PolyC1: 12.0, PolyC2: 1.8, PolyC3: 0.20, OrderN: 8},
			},
		}
	case "sustained_exponential_tail_cap_breach", "budget_breach":
		return GaussLaguerreSpec{
			IntegratorName:     name,
			Preset:             "sustained_exponential_tail_cap_breach",
			WindowBudgetCapUSD: 900.0,
			Pools: []LaguerrePoolSpec{
				{PoolName: "us-east-overcap", UnitPriceUSD: 2.85, DecayLambda: 0.30, PolyC0: 44.0, PolyC1: 16.0, PolyC2: 2.6, PolyC3: 0.30, OrderN: 8},
				{PoolName: "eu-central-overcap", UnitPriceUSD: 2.55, DecayLambda: 0.32, PolyC0: 40.0, PolyC1: 15.0, PolyC2: 2.4, PolyC3: 0.28, OrderN: 8},
			},
		}
	default:
		return GaussLaguerreSpec{
			IntegratorName:     name,
			Preset:             "certified_gauss_laguerre_tail_optimal",
			WindowBudgetCapUSD: 1400.0,
			Pools: []LaguerrePoolSpec{
				{PoolName: "us-east-cooldown", UnitPriceUSD: 1.35, DecayLambda: 0.50, PolyC0: 30.0, PolyC1: 10.0, PolyC2: 1.5, PolyC3: 0.15, OrderN: 8},
				{PoolName: "eu-central-cooldown", UnitPriceUSD: 1.25, DecayLambda: 0.55, PolyC0: 28.0, PolyC1: 9.0, PolyC2: 1.3, PolyC3: 0.12, OrderN: 8},
				{PoolName: "ap-northeast-cooldown", UnitPriceUSD: 1.15, DecayLambda: 0.60, PolyC0: 25.0, PolyC1: 8.0, PolyC2: 1.1, PolyC3: 0.10, OrderN: 8},
			},
		}
	}
}

// SolveGaussLaguerre executes Gauss-Laguerre exponential-tail SLA quadrature and certifies degree-(2n-1) exactness.
func SolveGaussLaguerre(spec GaussLaguerreSpec) (*GaussLaguerreReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		name = "gauss-laguerre-v68"
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("gausslaguerre: at least one pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1400.0
	}

	// Verify n=8 Golub-Welsch positivity, sum(w)==1, and exactness on u^d * e^{-u} == d! for d=0..15
	nodes8, weights8 := ComputeGaussLaguerreRule(8)
	posOK := len(nodes8) == 8
	wSum := 0.0
	for k := 0; k < len(nodes8); k++ {
		if nodes8[k] <= 0 || weights8[k] <= 0 || (k > 0 && nodes8[k] <= nodes8[k-1]) {
			posOK = false
		}
		wSum += weights8[k]
	}
	if math.Abs(wSum-1.0) > 1e-13 {
		posOK = false
	}

	momentOK := true
	fact := 1.0
	for deg := 0; deg <= 15; deg++ {
		if deg > 1 {
			fact *= float64(deg)
		}
		quad := 0.0
		for k := range nodes8 {
			quad += weights8[k] * math.Pow(nodes8[k], float64(deg))
		}
		if math.Abs(quad-fact)/fact > 1e-11 {
			momentOK = false
			break
		}
	}

	beatsTrapOK := true
	totalEvals := 0
	fineNeededEvals := 0
	totalSpend := 0.0
	maxLagErr := 0.0
	maxTrapErr := 0.0

	results := make([]LaguerrePoolResult, 0, len(spec.Pools))
	for _, p := range spec.Pools {
		ord := p.OrderN
		if ord < 4 {
			ord = 8
		}
		lam := p.DecayLambda
		if lam <= 0 {
			lam = 0.5
		}
		xs, ws := ComputeGaussLaguerreRule(ord)

		// Change of variables u = lam*t => dt = du/lam
		lagUsage := 0.0
		for k := range xs {
			t := xs[k] / lam
			poly := p.PolyC0 + p.PolyC1*t + p.PolyC2*t*t + p.PolyC3*t*t*t
			lagUsage += ws[k] * poly / lam
		}
		// Exact analytical Laplace moments: \int_0^\infty t^m e^{-lam*t} dt = m! / lam^{m+1}
		lam2 := lam * lam
		lam3 := lam2 * lam
		lam4 := lam3 * lam
		exactUsage := p.PolyC0/lam + p.PolyC1/lam2 + 2.0*p.PolyC2/lam3 + 6.0*p.PolyC3/lam4

		// Compare against same-node-count truncated trapezoid on [0, 8/lam]
		trapUsage := truncatedTrapezoidOnCutoff(func(t float64) float64 {
			return math.Exp(-lam*t) * (p.PolyC0 + p.PolyC1*t + p.PolyC2*t*t + p.PolyC3*t*t*t)
		}, 8.0/lam, ord)

		lagErr := math.Abs(lagUsage - exactUsage)
		trapErr := math.Abs(trapUsage - exactUsage)
		if !(lagErr < 1e-10 && lagErr < trapErr) {
			beatsTrapOK = false
		}
		if lagErr > maxLagErr {
			maxLagErr = lagErr
		}
		if trapErr > maxTrapErr {
			maxTrapErr = trapErr
		}

		spend := math.Round(lagUsage*p.UnitPriceUSD*100.0) / 100.0
		totalSpend += spend
		totalEvals += ord
		fineNeededEvals += 512

		results = append(results, LaguerrePoolResult{
			PoolName:                  p.PoolName,
			DecayLambda:               lam,
			OrderN:                    ord,
			IntegratedTailUnits:       math.Round(lagUsage*10000.0) / 10000.0,
			SettledSpendUSD:           spend,
			LaguerreAnalyticAbsErr:    lagErr,
			TruncatedTrapSameNodesErr: math.Round(trapErr*10000.0) / 10000.0,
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

	verdict := "CERTIFIED_GAUSS_LAGUERRE_TAIL_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !posOK || !momentOK || !beatsTrapOK || totalSpend > capUSD {
		verdict = "BREACH_GAUSS_LAGUERRE_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if spendUtil >= 75.0 {
		verdict = "WARN_GAUSS_LAGUERRE_SPEND_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	canon := fmt.Sprintf("gausslaguerre:v1|name=%s|preset=%s|pools=%d|evals=%d|spend=%.2f/%.2f|lerr=%.3e|terr=%.3f|verdict=%s",
		name, spec.Preset, len(results), totalEvals, totalSpend, capUSD, maxLagErr, maxTrapErr, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Gauss-Laguerre Tail %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d Golub-Welsch evals vs %d cutoff-trap, err=%.2e vs %.2f.",
		verdict, name, totalSpend, capUSD, spendUtil, totalEvals, fineNeededEvals, maxLagErr, maxTrapErr)

	return &GaussLaguerreReport{
		PlanID:                    "glg_" + digestHex[:12],
		IntegratorName:            name,
		Preset:                    spec.Preset,
		PoolsCount:                len(results),
		TotalLaguerreNodesEvals:   totalEvals,
		FineCutoffTrapNeededEvals: fineNeededEvals,
		SavedEvalsVsCutoffTrap:    max(0, fineNeededEvals-totalEvals),
		TotalSettledSpendUSD:      totalSpend,
		WindowBudgetCapUSD:        capUSD,
		MaxLaguerreAnalyticAbsErr: maxLagErr,
		MaxTruncatedTrapErr:       math.Round(maxTrapErr*10000.0) / 10000.0,
		SpendUtilizationPct:       spendUtil,
		ClampedSpendRingPct:       clampedRing,
		MomentExact2NMinus1OK:     momentOK,
		PositiveNodesWeightsSumOK: posOK,
		BeatsTruncatedTrapezoidOK: beatsTrapOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		PoolResults:               results,
		Verdict:                   verdict,
		GateGaussLaguerreSafe:     gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
