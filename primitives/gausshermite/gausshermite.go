// Package gausshermite implements Golub-Welsch (Math. Comp. 1969) Physicist's
// Gauss-Hermite Two-Sided Gaussian-Shock Spectral Quadrature over (-inf, +inf)
// with exp(-u^2) weight (483rd standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package gausshermite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// GaussHermitePool models one two-sided Gaussian demand/volatility SLA shock pool:
// cost(u) = BaseUSD + LinearSkewUSD*u + QuadShockUSD*u^2 + QuarticTailUSD*u^4 under exp(-u^2)/sqrt(pi).
type GaussHermitePool struct {
	PoolName       string  `json:"pool_name"`
	SigmaScale     float64 `json:"sigma_scale"`
	OrderN         int     `json:"order_n"`
	BaseUSD        float64 `json:"base_usd"`
	LinearSkewUSD  float64 `json:"linear_skew_usd"`
	QuadShockUSD   float64 `json:"quad_shock_usd"`
	QuarticTailUSD float64 `json:"quartic_tail_usd"`
	HoursInWindow  float64 `json:"hours_in_window"`
}

// GaussHermiteSpec configures a Golub-Welsch Gauss-Hermite two-sided shock SLA settlement run.
type GaussHermiteSpec struct {
	IntegratorName     string             `json:"integrator_name"`
	Preset             string             `json:"preset"`
	Pools              []GaussHermitePool `json:"pools"`
	WindowBudgetCapUSD float64            `json:"window_budget_cap_usd"`
}

// GaussHermitePoolResult records per-pool Gauss-Hermite quadrature accuracy vs truncated trapezoid.
type GaussHermitePoolResult struct {
	PoolName                  string  `json:"pool_name"`
	SigmaScale                float64 `json:"sigma_scale"`
	OrderN                    int     `json:"order_n"`
	ExpectedHourlyUSD         float64 `json:"expected_hourly_usd"`
	SettledSpendUSD           float64 `json:"settled_spend_usd"`
	HermiteAnalyticAbsErr     float64 `json:"hermite_analytic_abs_err"`
	TruncatedTrapSameNodesErr float64 `json:"truncated_trap_same_nodes_err"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
}

// GaussHermiteReport summarizes a Golub-Welsch Gauss-Hermite SLA settlement proof (483rd Primitive).
type GaussHermiteReport struct {
	PlanID                        string                   `json:"plan_id"`
	IntegratorName                string                   `json:"integrator_name"`
	Preset                        string                   `json:"preset"`
	PoolsCount                    int                      `json:"pools_count"`
	TotalHermiteNodesEvals        int                      `json:"total_hermite_nodes_evals"`
	FineTruncatedTrapNeededEvals  int                      `json:"fine_truncated_trap_needed_evals"`
	SavedEvalsVsTruncatedTrap     int                      `json:"saved_evals_vs_truncated_trap"`
	TotalSettledSpendUSD          float64                  `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD            float64                  `json:"window_budget_cap_usd"`
	MaxHermiteAnalyticAbsErr      float64                  `json:"max_hermite_analytic_abs_err"`
	MaxTruncatedTrapErr           float64                  `json:"max_truncated_trap_err"`
	SpendUtilizationPct           float64                  `json:"spend_utilization_pct"`
	ClampedSpendRingPct           int                      `json:"clamped_spend_ring_pct"`
	MomentExact2NMinus1OK         bool                     `json:"moment_exact_2n_minus_1_ok"`
	SymmetricNodesWeightsSqrtPiOK bool                     `json:"symmetric_nodes_weights_sqrt_pi_ok"`
	BeatsTruncatedGaussianTrapOK  bool                     `json:"beats_truncated_gaussian_trap_ok"`
	AssuranceScorePct             int                      `json:"assurance_score_pct"`
	Diagnostic                    string                   `json:"diagnostic"`
	PoolResults                   []GaussHermitePoolResult `json:"pool_results"`
	Verdict                       string                   `json:"verdict"`
	GateGaussHermiteSafe          bool                     `json:"gate_gauss_hermite_safe"`
	ProofDigestSHA256             string                   `json:"proof_digest_sha256"`
}

// ComputeGaussHermiteRule computes the n-point Golub-Welsch Physicist's Gauss-Hermite nodes & weights
// for weight exp(-u^2) over (-inf, +inf) via symmetric Jacobi tridiagonal QR iteration.
func ComputeGaussHermiteRule(n int) (nodes []float64, weights []float64, err error) {
	if n < 2 || n > 64 {
		return nil, nil, fmt.Errorf("gausshermite: order n=%d outside [2, 64]", n)
	}
	// Symmetric Jacobi matrix for monic Hermite polynomials: diag d[i] = 0, off-diag e[i] = sqrt((i+1)/2).
	d := make([]float64, n)
	e := make([]float64, n)
	for i := 0; i < n-1; i++ {
		e[i] = math.Sqrt(float64(i+1) / 2.0)
	}
	z := make([][]float64, n)
	for i := 0; i < n; i++ {
		z[i] = make([]float64, n)
		z[i][i] = 1.0
	}

	// Implicit QL/QR algorithm with Wilkinson shift on symmetric tridiagonal (d, e).
	for l := 0; l < n; l++ {
		iter := 0
		for {
			m := l
			for m < n-1 {
				dd := math.Abs(d[m]) + math.Abs(d[m+1])
				if math.Abs(e[m])+dd == dd {
					break
				}
				m++
			}
			if m == l {
				break
			}
			iter++
			if iter > 120 {
				return nil, nil, errors.New("gausshermite: Jacobi QR failed to converge")
			}
			g := (d[l+1] - d[l]) / (2.0 * e[l])
			r := math.Hypot(g, 1.0)
			if g >= 0 {
				g = d[m] - d[l] + e[l]/(g+r)
			} else {
				g = d[m] - d[l] + e[l]/(g-r)
			}
			s := 1.0
			c := 1.0
			p := 0.0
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
				for k := 0; k < n; k++ {
					f = z[k][i+1]
					z[k][i+1] = s*z[k][i] + c*f
					z[k][i] = c*z[k][i] - s*f
				}
			}
			if r == 0.0 && iter > 0 {
				continue
			}
			d[l] -= p
			e[l] = g
			e[m] = 0.0
		}
	}

	type nw struct {
		x float64
		w float64
	}
	sqrtPi := math.Sqrt(math.Pi)
	pairs := make([]nw, n)
	for i := 0; i < n; i++ {
		pairs[i] = nw{
			x: d[i],
			w: sqrtPi * z[0][i] * z[0][i],
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].x < pairs[j].x })
	nodes = make([]float64, n)
	weights = make([]float64, n)
	for i := 0; i < n; i++ {
		nodes[i] = pairs[i].x
		weights[i] = pairs[i].w
	}
	return nodes, weights, nil
}

// exactHermiteMoment returns integral_{-inf}^{+inf} u^d exp(-u^2) du.
func exactHermiteMoment(d int) float64 {
	if d%2 != 0 {
		return 0.0
	}
	m := d / 2
	// Gamma(m + 1/2) = ((2m-1)!! / 2^m) * sqrt(pi)
	val := math.Sqrt(math.Pi)
	for k := 1; k <= m; k++ {
		val *= (float64(2*k-1) / 2.0)
	}
	return val
}

func verifyHermiteMomentsOrder8() (momentOK bool, symOK bool) {
	xs, ws, err := ComputeGaussHermiteRule(8)
	if err != nil {
		return false, false
	}
	sqrtPi := math.Sqrt(math.Pi)
	wSum := 0.0
	for i := 0; i < 8; i++ {
		if ws[i] <= 0 {
			return false, false
		}
		if math.Abs(xs[i]+xs[7-i]) > 1e-12 || math.Abs(ws[i]-ws[7-i]) > 1e-12 {
			return false, false
		}
		wSum += ws[i]
	}
	if math.Abs(wSum-sqrtPi) > 1e-12 {
		return false, false
	}
	for d := 0; d <= 15; d++ {
		got := 0.0
		for i := 0; i < 8; i++ {
			got += ws[i] * math.Pow(xs[i], float64(d))
		}
		want := exactHermiteMoment(d)
		scale := math.Max(1.0, math.Abs(want))
		if math.Abs(got-want)/scale > 1e-11 {
			return false, true
		}
	}
	return true, true
}

// PresetGaussHermiteSpec returns deterministic Gauss-Hermite two-sided shock SLA presets.
func PresetGaussHermiteSpec(preset, integratorName string) GaussHermiteSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "gauss-hermite-v69"
	}
	switch strings.TrimSpace(preset) {
	case "two_sided_volatility_near_cap_warn":
		return GaussHermiteSpec{
			IntegratorName:     name,
			Preset:             "two_sided_volatility_near_cap_warn",
			WindowBudgetCapUSD: 2330.0,
			Pools: []GaussHermitePool{
				{PoolName: "us-east-shock", SigmaScale: 1.35, OrderN: 8, BaseUSD: 8.5, LinearSkewUSD: 1.4, QuadShockUSD: 5.8, QuarticTailUSD: 4.2, HoursInWindow: 48},
				{PoolName: "eu-central-shock", SigmaScale: 1.25, OrderN: 8, BaseUSD: 7.2, LinearSkewUSD: -1.1, QuadShockUSD: 4.6, QuarticTailUSD: 3.4, HoursInWindow: 48},
			},
		}
	case "extreme_gaussian_shock_cap_breach":
		return GaussHermiteSpec{
			IntegratorName:     name,
			Preset:             "extreme_gaussian_shock_cap_breach",
			WindowBudgetCapUSD: 1000.0,
			Pools: []GaussHermitePool{
				{PoolName: "us-east-burst", SigmaScale: 1.65, OrderN: 8, BaseUSD: 14.0, LinearSkewUSD: 2.0, QuadShockUSD: 9.5, QuarticTailUSD: 7.6, HoursInWindow: 48},
				{PoolName: "apac-burst", SigmaScale: 1.50, OrderN: 8, BaseUSD: 11.0, LinearSkewUSD: -1.8, QuadShockUSD: 7.8, QuarticTailUSD: 6.2, HoursInWindow: 48},
			},
		}
	default:
		return GaussHermiteSpec{
			IntegratorName:     name,
			Preset:             "certified_gauss_hermite_shock_optimal",
			WindowBudgetCapUSD: 1500.0,
			Pools: []GaussHermitePool{
				{PoolName: "us-east-hedged", SigmaScale: 1.10, OrderN: 8, BaseUSD: 4.2, LinearSkewUSD: 0.8, QuadShockUSD: 2.1, QuarticTailUSD: 1.4, HoursInWindow: 24},
				{PoolName: "eu-central-hedged", SigmaScale: 1.00, OrderN: 8, BaseUSD: 3.6, LinearSkewUSD: -0.6, QuadShockUSD: 1.8, QuarticTailUSD: 1.2, HoursInWindow: 24},
				{PoolName: "apac-hedged", SigmaScale: 0.95, OrderN: 8, BaseUSD: 3.1, LinearSkewUSD: 0.5, QuadShockUSD: 1.5, QuarticTailUSD: 1.0, HoursInWindow: 24},
			},
		}
	}
}

// SolveGaussHermite executes Golub-Welsch Gauss-Hermite two-sided shock quadrature across SLA pools.
func SolveGaussHermite(spec GaussHermiteSpec) (*GaussHermiteReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("gausshermite: integrator_name is required")
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("gausshermite: at least one SLA shock pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1500.0
	}

	momentOK, symOK := verifyHermiteMomentsOrder8()
	beatsTrapOK := true
	sqrtPi := math.Sqrt(math.Pi)

	results := make([]GaussHermitePoolResult, 0, len(spec.Pools))
	totalEvals := 0
	fineTrapNeeded := 0
	totalSpend := 0.0
	maxHermiteErr := 0.0
	maxTrapErr := 0.0

	for _, pl := range spec.Pools {
		ord := pl.OrderN
		if ord < 4 {
			ord = 8
		}
		xs, ws, err := ComputeGaussHermiteRule(ord)
		if err != nil {
			return nil, err
		}
		sig := pl.SigmaScale
		if sig <= 0 {
			sig = 1.0
		}
		hrs := pl.HoursInWindow
		if hrs <= 0 {
			hrs = 24.0
		}

		// g(u) = Base + Linear*(sig*u) + Quad*(sig*u)^2 + Quartic*(sig*u)^4
		evalG := func(u float64) float64 {
			su := sig * u
			su2 := su * su
			return pl.BaseUSD + pl.LinearSkewUSD*su + pl.QuadShockUSD*su2 + pl.QuarticTailUSD*su2*su2
		}

		quadIntegral := 0.0
		for i := 0; i < ord; i++ {
			quadIntegral += ws[i] * evalG(xs[i])
		}
		expectedHourly := quadIntegral / sqrtPi
		settled := expectedHourly * hrs

		// Exact analytic expectation under (1/sqrt(pi)) * exp(-u^2):
		// E[1] = 1, E[u] = 0, E[u^2] = 1/2, E[u^4] = 3/4!
		s2 := sig * sig
		exactHourly := pl.BaseUSD + pl.QuadShockUSD*(0.5*s2) + pl.QuarticTailUSD*(0.75*s2*s2)
		exactSettled := exactHourly * hrs
		hermiteErr := math.Abs(settled - exactSettled)

		// Equal-node composite trapezoid on truncated [-2.2, +2.2]:
		a, b := -2.2, 2.2
		hStep := (b - a) / float64(ord-1)
		trapSum := 0.0
		for i := 0; i < ord; i++ {
			u := a + float64(i)*hStep
			wt := hStep
			if i == 0 || i == ord-1 {
				wt *= 0.5
			}
			trapSum += wt * math.Exp(-u*u) * evalG(u)
		}
		trapSettled := (trapSum / sqrtPi) * hrs
		trapErr := math.Abs(trapSettled - exactSettled)
		if hermiteErr >= trapErr {
			beatsTrapOK = false
		}
		if hermiteErr > maxHermiteErr {
			maxHermiteErr = hermiteErr
		}
		if trapErr > maxTrapErr {
			maxTrapErr = trapErr
		}

		totalEvals += ord
		fineTrapNeeded += 512
		totalSpend += settled

		results = append(results, GaussHermitePoolResult{
			PoolName:                  pl.PoolName,
			SigmaScale:                sig,
			OrderN:                    ord,
			ExpectedHourlyUSD:         expectedHourly,
			SettledSpendUSD:           settled,
			HermiteAnalyticAbsErr:     hermiteErr,
			TruncatedTrapSameNodesErr: trapErr,
		})
	}

	for i := range results {
		if totalSpend > 0 {
			pct := int((results[i].SettledSpendUSD*100.0)/totalSpend + 0.5)
			if pct < 0 {
				pct = 0
			} else if pct > 100 {
				pct = 100
			}
			results[i].ClampedSpendSharePct = pct
		}
	}

	utilPct := (totalSpend * 100.0) / capUSD
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_GAUSS_HERMITE_SHOCK_OPTIMAL"
	safe := true
	if !momentOK || !symOK || !beatsTrapOK || totalSpend > capUSD {
		verdict = "BREACH_GAUSS_HERMITE_BUDGET_EXCEEDED"
		safe = false
	} else if utilPct >= 75.0 {
		verdict = "WARN_GAUSS_HERMITE_VOLATILITY_NEAR_CAP"
		safe = true
	}

	assurance := 100
	if !safe {
		assurance = 26
	} else if verdict == "WARN_GAUSS_HERMITE_VOLATILITY_NEAR_CAP" {
		assurance = 85
	}

	savedEvals := fineTrapNeeded - totalEvals
	diag := fmt.Sprintf("Gauss-Hermite %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d Golub-Welsch vs %d trap evals (maxErr=%.2e vs %.2f).",
		verdict, name, totalSpend, capUSD, utilPct, totalEvals, fineTrapNeeded, maxHermiteErr, maxTrapErr)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%.4f|%.4f|%d|%v|%v|%v|%s",
		name, spec.Preset, totalSpend, capUSD, totalEvals, momentOK, symOK, beatsTrapOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &GaussHermiteReport{
		PlanID:                        "gh_" + digest[:12],
		IntegratorName:                name,
		Preset:                        spec.Preset,
		PoolsCount:                    len(results),
		TotalHermiteNodesEvals:        totalEvals,
		FineTruncatedTrapNeededEvals:  fineTrapNeeded,
		SavedEvalsVsTruncatedTrap:     savedEvals,
		TotalSettledSpendUSD:          totalSpend,
		WindowBudgetCapUSD:            capUSD,
		MaxHermiteAnalyticAbsErr:      maxHermiteErr,
		MaxTruncatedTrapErr:           maxTrapErr,
		SpendUtilizationPct:           utilPct,
		ClampedSpendRingPct:           ringPct,
		MomentExact2NMinus1OK:         momentOK,
		SymmetricNodesWeightsSqrtPiOK: symOK,
		BeatsTruncatedGaussianTrapOK:  beatsTrapOK,
		AssuranceScorePct:             assurance,
		Diagnostic:                    diag,
		PoolResults:                   results,
		Verdict:                       verdict,
		GateGaussHermiteSafe:          safe,
		ProofDigestSHA256:             digest,
	}, nil
}
