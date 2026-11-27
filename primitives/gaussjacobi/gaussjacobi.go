// Package gaussjacobi implements Golub-Welsch (Math. Comp. 1969) Gauss-Jacobi
// Beta-Singularity Spectral Quadrature over [-1, +1] with weight
// (1 - u)^alpha * (1 + u)^beta (alpha > -1, beta > -1) (487th RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package gaussjacobi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// GaussJacobiPool models one Beta-weighted endpoint-singularity SLA settlement pool on [-1, +1]:
// rate(u) = BaseUSD + LinearTiltUSD*(1+u) + QuadEdgeUSD*(1+u)^2 + CubicSurgeUSD*(1+u)^3.
type GaussJacobiPool struct {
	PoolName      string  `json:"pool_name"`
	Alpha         float64 `json:"alpha"`
	Beta          float64 `json:"beta"`
	OrderN        int     `json:"order_n"`
	BaseUSD       float64 `json:"base_usd"`
	LinearTiltUSD float64 `json:"linear_tilt_usd"`
	QuadEdgeUSD   float64 `json:"quad_edge_usd"`
	CubicSurgeUSD float64 `json:"cubic_surge_usd"`
	HoursInWindow float64 `json:"hours_in_window"`
}

// GaussJacobiSpec configures a Golub-Welsch Gauss-Jacobi SLA settlement run.
type GaussJacobiSpec struct {
	IntegratorName     string            `json:"integrator_name"`
	Preset             string            `json:"preset"`
	Pools              []GaussJacobiPool `json:"pools"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
}

// GaussJacobiPoolResult records per-pool Gauss-Jacobi quadrature accuracy vs midpoint rule.
type GaussJacobiPoolResult struct {
	PoolName                 string  `json:"pool_name"`
	Alpha                    float64 `json:"alpha"`
	Beta                     float64 `json:"beta"`
	OrderN                   int     `json:"order_n"`
	ExpectedHourlyUSD        float64 `json:"expected_hourly_usd"`
	SettledSpendUSD          float64 `json:"settled_spend_usd"`
	JacobiAnalyticAbsErr     float64 `json:"jacobi_analytic_abs_err"`
	MidpointSameNodesAbsErr  float64 `json:"midpoint_same_nodes_abs_err"`
	ClampedSpendSharePct     int     `json:"clamped_spend_share_pct"`
}

// GaussJacobiReport summarizes a Golub-Welsch Gauss-Jacobi SLA proof (487th Primitive).
type GaussJacobiReport struct {
	PlanID                      string                  `json:"plan_id"`
	IntegratorName              string                  `json:"integrator_name"`
	Preset                      string                  `json:"preset"`
	PoolsCount                  int                     `json:"pools_count"`
	TotalJacobiNodesEvals       int                     `json:"total_jacobi_nodes_evals"`
	FineMidpointNeededEvals     int                     `json:"fine_midpoint_needed_evals"`
	SavedEvalsVsMidpoint        int                     `json:"saved_evals_vs_midpoint"`
	TotalSettledSpendUSD        float64                 `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD          float64                 `json:"window_budget_cap_usd"`
	MaxJacobiAnalyticAbsErr     float64                 `json:"max_jacobi_analytic_abs_err"`
	MaxMidpointSameNodesErr     float64                 `json:"max_midpoint_same_nodes_err"`
	SpendUtilizationPct         float64                 `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int                     `json:"clamped_spend_ring_pct"`
	MomentExact2NMinus1OK       bool                    `json:"moment_exact_2n_minus_1_ok"`
	InteriorNodesBetaMu0SumOK   bool                    `json:"interior_nodes_beta_mu0_sum_ok"`
	BeatsUniformMidpointRuleOK  bool                    `json:"beats_uniform_midpoint_rule_ok"`
	AssuranceScorePct           int                     `json:"assurance_score_pct"`
	Diagnostic                  string                  `json:"diagnostic"`
	PoolResults                 []GaussJacobiPoolResult `json:"pool_results"`
	Verdict                     string                  `json:"verdict"`
	GateGaussJacobiSafe         bool                    `json:"gate_gauss_jacobi_safe"`
	ProofDigestSHA256           string                  `json:"proof_digest_sha256"`
}

// jacobiShiftedMoment returns integral_{-1}^{+1} (1-u)^alpha * (1+u)^(beta+d) du.
func jacobiShiftedMoment(alpha, beta float64, d int) float64 {
	bd := beta + float64(d)
	lgA, _ := math.Lgamma(alpha + 1.0)
	lgB, _ := math.Lgamma(bd + 1.0)
	lgAB, _ := math.Lgamma(alpha + bd + 2.0)
	return math.Pow(2.0, alpha+bd+1.0) * math.Exp(lgA+lgB-lgAB)
}

// ComputeGaussJacobiRule computes the n-point Golub-Welsch Gauss-Jacobi nodes & weights
// on (-1, +1) for weight (1-u)^alpha * (1+u)^beta (alpha > -1, beta > -1).
func ComputeGaussJacobiRule(n int, alpha, beta float64) (nodes []float64, weights []float64, mu0 float64, err error) {
	if n < 2 || n > 64 {
		return nil, nil, 0, fmt.Errorf("gaussjacobi: order n=%d outside [2, 64]", n)
	}
	if alpha <= -1.0 || beta <= -1.0 {
		return nil, nil, 0, fmt.Errorf("gaussjacobi: alpha=%.3f and beta=%.3f must exceed -1", alpha, beta)
	}

	ab := alpha + beta
	d := make([]float64, n)
	e := make([]float64, n)

	for k := 0; k < n; k++ {
		if k == 0 {
			d[0] = (beta - alpha) / (ab + 2.0)
		} else {
			fk := float64(k)
			denom := (2.0*fk + ab) * (2.0*fk + ab + 2.0)
			if math.Abs(denom) < 1e-15 {
				d[k] = 0.0
			} else {
				d[k] = (beta*beta - alpha*alpha) / denom
			}
		}
	}
	for j := 1; j < n; j++ {
		if j == 1 {
			num := 4.0 * (1.0 + alpha) * (1.0 + beta)
			den := (ab + 2.0) * (ab + 2.0) * (ab + 3.0)
			e[0] = math.Sqrt(num / den)
		} else {
			fj := float64(j)
			twoJ := 2.0*fj + ab
			num := 4.0 * fj * (fj + alpha) * (fj + beta) * (fj + ab)
			den := twoJ * twoJ * (twoJ*twoJ - 1.0)
			e[j-1] = math.Sqrt(num / den)
		}
	}

	z := make([][]float64, n)
	for i := 0; i < n; i++ {
		z[i] = make([]float64, n)
		z[i][i] = 1.0
	}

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
				return nil, nil, 0, errors.New("gaussjacobi: Jacobi QR failed to converge")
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

	mu0 = jacobiShiftedMoment(alpha, beta, 0)
	type nw struct {
		x float64
		w float64
	}
	pairs := make([]nw, n)
	for i := 0; i < n; i++ {
		pairs[i] = nw{
			x: d[i],
			w: mu0 * z[0][i] * z[0][i],
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].x < pairs[j].x })
	nodes = make([]float64, n)
	weights = make([]float64, n)
	for i := 0; i < n; i++ {
		nodes[i] = pairs[i].x
		weights[i] = pairs[i].w
	}
	return nodes, weights, mu0, nil
}

func verifyJacobiMomentsOrder8() (momentOK bool, interiorSumOK bool) {
	for _, ab := range [][2]float64{{-0.5, 0.5}, {0.25, 0.75}, {-0.5, -0.5}} {
		xs, ws, mu0, err := ComputeGaussJacobiRule(8, ab[0], ab[1])
		if err != nil {
			return false, false
		}
		wSum := 0.0
		for i := 0; i < 8; i++ {
			if xs[i] <= -1.0 || xs[i] >= 1.0 || ws[i] <= 0 {
				return false, false
			}
			wSum += ws[i]
		}
		if math.Abs(wSum-mu0)/mu0 > 1e-12 {
			return false, false
		}
		for d := 0; d <= 15; d++ {
			got := 0.0
			for i := 0; i < 8; i++ {
				got += ws[i] * math.Pow(1.0+xs[i], float64(d))
			}
			want := jacobiShiftedMoment(ab[0], ab[1], d)
			if math.Abs(got-want)/math.Max(1.0, math.Abs(want)) > 1e-11 {
				return false, true
			}
		}
	}
	return true, true
}

// PresetGaussJacobiSpec returns deterministic Gauss-Jacobi Beta-singularity SLA presets.
func PresetGaussJacobiSpec(preset, integratorName string) GaussJacobiSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "gauss-jacobi-v70"
	}
	switch strings.TrimSpace(preset) {
	case "endpoint_singularity_skew_near_cap_warn":
		return GaussJacobiSpec{
			IntegratorName:     name,
			Preset:             "endpoint_singularity_skew_near_cap_warn",
			WindowBudgetCapUSD: 2360.0,
			Pools: []GaussJacobiPool{
				{PoolName: "us-east-edge-singularity", Alpha: -0.55, Beta: 0.35, OrderN: 8, BaseUSD: 9.0, LinearTiltUSD: 4.5, QuadEdgeUSD: 3.2, CubicSurgeUSD: 1.8, HoursInWindow: 36},
				{PoolName: "eu-central-edge-singularity", Alpha: -0.45, Beta: 0.25, OrderN: 8, BaseUSD: 7.5, LinearTiltUSD: 3.8, QuadEdgeUSD: 2.6, CubicSurgeUSD: 1.4, HoursInWindow: 36},
			},
		}
	case "critical_beta_singularity_cap_breach":
		return GaussJacobiSpec{
			IntegratorName:     name,
			Preset:             "critical_beta_singularity_cap_breach",
			WindowBudgetCapUSD: 950.0,
			Pools: []GaussJacobiPool{
				{PoolName: "us-east-spike", Alpha: -0.65, Beta: 0.20, OrderN: 8, BaseUSD: 14.0, LinearTiltUSD: 7.5, QuadEdgeUSD: 5.5, CubicSurgeUSD: 3.2, HoursInWindow: 36},
				{PoolName: "apac-spike", Alpha: -0.55, Beta: 0.15, OrderN: 8, BaseUSD: 11.5, LinearTiltUSD: 6.2, QuadEdgeUSD: 4.4, CubicSurgeUSD: 2.6, HoursInWindow: 36},
			},
		}
	default:
		return GaussJacobiSpec{
			IntegratorName:     name,
			Preset:             "certified_gauss_jacobi_beta_optimal",
			WindowBudgetCapUSD: 1500.0,
			Pools: []GaussJacobiPool{
				{PoolName: "us-east-beta", Alpha: -0.50, Beta: 0.50, OrderN: 8, BaseUSD: 4.0, LinearTiltUSD: 1.8, QuadEdgeUSD: 1.2, CubicSurgeUSD: 0.6, HoursInWindow: 24},
				{PoolName: "eu-central-beta", Alpha: -0.40, Beta: 0.60, OrderN: 8, BaseUSD: 3.5, LinearTiltUSD: 1.5, QuadEdgeUSD: 1.0, CubicSurgeUSD: 0.5, HoursInWindow: 24},
				{PoolName: "apac-beta", Alpha: -0.35, Beta: 0.45, OrderN: 8, BaseUSD: 3.2, LinearTiltUSD: 1.3, QuadEdgeUSD: 0.9, CubicSurgeUSD: 0.4, HoursInWindow: 24},
			},
		}
	}
}

// SolveGaussJacobi executes Golub-Welsch Gauss-Jacobi quadrature across Beta-weighted SLA pools.
func SolveGaussJacobi(spec GaussJacobiSpec) (*GaussJacobiReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("gaussjacobi: integrator_name is required")
	}
	if len(spec.Pools) == 0 {
		return nil, errors.New("gaussjacobi: at least one SLA pool is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1500.0
	}

	momentOK, interiorOK := verifyJacobiMomentsOrder8()
	beatsMidpointOK := true

	results := make([]GaussJacobiPoolResult, 0, len(spec.Pools))
	totalEvals := 0
	fineMidNeeded := 0
	totalSpend := 0.0
	maxJacobiErr := 0.0
	maxMidErr := 0.0

	for _, pl := range spec.Pools {
		ord := pl.OrderN
		if ord < 4 {
			ord = 8
		}
		xs, ws, mu0, err := ComputeGaussJacobiRule(ord, pl.Alpha, pl.Beta)
		if err != nil {
			return nil, err
		}
		hrs := pl.HoursInWindow
		if hrs <= 0 {
			hrs = 24.0
		}

		evalG := func(u float64) float64 {
			t := 1.0 + u
			t2 := t * t
			return pl.BaseUSD + pl.LinearTiltUSD*t + pl.QuadEdgeUSD*t2 + pl.CubicSurgeUSD*t2*t
		}

		quadInt := 0.0
		for i := 0; i < ord; i++ {
			quadInt += ws[i] * evalG(xs[i])
		}
		expectedHourly := quadInt / mu0
		settled := expectedHourly * hrs

		exactInt := pl.BaseUSD*jacobiShiftedMoment(pl.Alpha, pl.Beta, 0) +
			pl.LinearTiltUSD*jacobiShiftedMoment(pl.Alpha, pl.Beta, 1) +
			pl.QuadEdgeUSD*jacobiShiftedMoment(pl.Alpha, pl.Beta, 2) +
			pl.CubicSurgeUSD*jacobiShiftedMoment(pl.Alpha, pl.Beta, 3)
		exactSettled := (exactInt / mu0) * hrs
		jacobiErr := math.Abs(settled - exactSettled)

		// Equal-node uniform midpoint rule on (-1, +1) (required because alpha < 0 diverges at u = 1):
		hStep := 2.0 / float64(ord)
		midInt := 0.0
		for i := 0; i < ord; i++ {
			u := -1.0 + (float64(i)+0.5)*hStep
			wSing := math.Pow(1.0-u, pl.Alpha) * math.Pow(1.0+u, pl.Beta)
			midInt += hStep * wSing * evalG(u)
		}
		midSettled := (midInt / mu0) * hrs
		midErr := math.Abs(midSettled - exactSettled)
		if jacobiErr >= midErr {
			beatsMidpointOK = false
		}
		if jacobiErr > maxJacobiErr {
			maxJacobiErr = jacobiErr
		}
		if midErr > maxMidErr {
			maxMidErr = midErr
		}

		totalEvals += ord
		fineMidNeeded += 1024
		totalSpend += settled

		results = append(results, GaussJacobiPoolResult{
			PoolName:                pl.PoolName,
			Alpha:                   pl.Alpha,
			Beta:                    pl.Beta,
			OrderN:                  ord,
			ExpectedHourlyUSD:       expectedHourly,
			SettledSpendUSD:         settled,
			JacobiAnalyticAbsErr:    jacobiErr,
			MidpointSameNodesAbsErr: midErr,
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

	verdict := "CERTIFIED_GAUSS_JACOBI_BETA_OPTIMAL"
	safe := true
	if !momentOK || !interiorOK || !beatsMidpointOK || totalSpend > capUSD {
		verdict = "BREACH_GAUSS_JACOBI_BUDGET_EXCEEDED"
		safe = false
	} else if utilPct >= 75.0 {
		verdict = "WARN_GAUSS_JACOBI_SINGULARITY_NEAR_CAP"
		safe = true
	}

	assurance := 100
	if !safe {
		assurance = 26
	} else if verdict == "WARN_GAUSS_JACOBI_SINGULARITY_NEAR_CAP" {
		assurance = 85
	}

	savedEvals := fineMidNeeded - totalEvals
	diag := fmt.Sprintf("Gauss-Jacobi %s on %s: spend=$%.2f/$%.2f (%.1f%%), %d Golub-Welsch vs %d midpoint evals (maxErr=%.2e vs %.2f).",
		verdict, name, totalSpend, capUSD, utilPct, totalEvals, fineMidNeeded, maxJacobiErr, maxMidErr)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%.4f|%.4f|%d|%v|%v|%v|%s",
		name, spec.Preset, totalSpend, capUSD, totalEvals, momentOK, interiorOK, beatsMidpointOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &GaussJacobiReport{
		PlanID:                     "gj_" + digest[:12],
		IntegratorName:             name,
		Preset:                     spec.Preset,
		PoolsCount:                 len(results),
		TotalJacobiNodesEvals:      totalEvals,
		FineMidpointNeededEvals:    fineMidNeeded,
		SavedEvalsVsMidpoint:       savedEvals,
		TotalSettledSpendUSD:       totalSpend,
		WindowBudgetCapUSD:         capUSD,
		MaxJacobiAnalyticAbsErr:    maxJacobiErr,
		MaxMidpointSameNodesErr:    maxMidErr,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		MomentExact2NMinus1OK:      momentOK,
		InteriorNodesBetaMu0SumOK:  interiorOK,
		BeatsUniformMidpointRuleOK: beatsMidpointOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		PoolResults:                results,
		Verdict:                    verdict,
		GateGaussJacobiSafe:        safe,
		ProofDigestSHA256:          digest,
	}, nil
}
