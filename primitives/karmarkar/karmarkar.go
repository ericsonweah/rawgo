// Package karmarkar implements Karmarkar-Nesterov self-concordant logarithmic
// barrier interior-point linear optimization min c^T x s.t. Ax <= b via Phase-I
// strict interior centering, damped Newton central-path steps, exact dual
// certificate recovery y_i = 1/(t s_i), and complementary-slackness duality gap
// verification y^T s = m/t -> 0 using only the Go standard library.
package karmarkar

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// BarrierHalfspace models one linear inequality a_i^T x <= b_i in the spend polytope.
type BarrierHalfspace struct {
	Label  string    `json:"label"`
	Coeffs []float64 `json:"coeffs"`
	RHS    float64   `json:"rhs"`
}

// KarmarkarSpec configures a central-path logarithmic-barrier interior-point allocation.
type KarmarkarSpec struct {
	AllocatorName      string             `json:"allocator_name"`
	Preset             string             `json:"preset"`
	PoolNames          []string           `json:"pool_names"`
	UnitCostUSD        []float64          `json:"unit_cost_usd"`
	LowerBounds        []float64          `json:"lower_bounds"`
	UpperBounds        []float64          `json:"upper_bounds"`
	PolytopeHalfspaces []BarrierHalfspace `json:"polytope_halfspaces"`
	HourlyBudgetCapUSD float64            `json:"hourly_budget_cap_usd"`
	WarnBudgetRatio    float64            `json:"warn_budget_ratio"`
}

// KarmarkarPoolItem summarizes one cloud commitment pool's central-path primal/slack state.
type KarmarkarPoolItem struct {
	PoolName           string  `json:"pool_name"`
	OptimalUnits       float64 `json:"optimal_units"`
	UnitCostUSD        float64 `json:"unit_cost_usd"`
	PoolHourlyUSD      float64 `json:"pool_hourly_usd"`
	MinBoxSlack        float64 `json:"min_box_slack"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// KarmarkarReport holds the central-path primal/dual optima, barrier stages, and complementarity proof.
type KarmarkarReport struct {
	PlanID                    string              `json:"plan_id"`
	AllocatorName             string              `json:"allocator_name"`
	Preset                    string              `json:"preset"`
	PoolsCount                int                 `json:"pools_count"`
	TotalHalfspacesM          int                 `json:"total_halfspaces_m"`
	BarrierStagesRun          int                 `json:"barrier_stages_run"`
	NewtonStepsTotal          int                 `json:"newton_steps_total"`
	PrimalObjectiveUSD        float64             `json:"primal_objective_usd"`
	DualLowerBoundUSD         float64             `json:"dual_lower_bound_usd"`
	HourlyBudgetCapUSD        float64             `json:"hourly_budget_cap_usd"`
	ComplementaryDualityGap   float64             `json:"complementary_duality_gap"`
	TerminalBarrierMu         float64             `json:"terminal_barrier_mu"`
	Phase1StrictSlackAlpha    float64             `json:"phase1_strict_slack_alpha"`
	BudgetUtilizationPct      float64             `json:"budget_utilization_pct"`
	ClampedBudgetRingPct      int                 `json:"clamped_budget_ring_pct"`
	StrictInteriorFound       bool                `json:"strict_interior_found"`
	PrimalInfeasibleCertified bool                `json:"primal_infeasible_certified"`
	ZeroDualityGapVerified    bool                `json:"zero_duality_gap_verified"`
	AssuranceScorePct         int                 `json:"assurance_score_pct"`
	Diagnostic                string              `json:"diagnostic"`
	PoolAllocations           []KarmarkarPoolItem `json:"pool_allocations"`
	Verdict                   string              `json:"verdict"`
	GateCentralSafe           bool                `json:"gate_central_safe"`
	ProofDigestSHA256         string              `json:"proof_digest_sha256"`
}

// PresetKarmarkarSpec returns one of three canonical multi-cloud barrier allocation presets.
func PresetKarmarkarSpec(preset, allocatorName string) KarmarkarSpec {
	name := strings.TrimSpace(allocatorName)
	if name == "" {
		name = "karmarkar-central-path-v45"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_karmarkar_central_path_optimal"
	}

	pools := []string{
		"aws_ri_pool",
		"gcp_cud_pool",
		"azure_sp_pool",
		"direct_ix_pool",
	}
	costs := []float64{75.0, 85.0, 95.0, 55.0}
	lo := []float64{1.0, 1.0, 1.0, 1.0}
	hi := []float64{5.0, 5.0, 5.0, 5.0}

	switch p {
	case "tight_barrier_boundary_graze_warn":
		// Exact LP global minimum at [4.0, 1.5, 5.0, 2.5] => $1040.00/hr in [$935.00, $1100.00] warn band (94.5% of cap)
		return KarmarkarSpec{
			AllocatorName:      name,
			Preset:             p,
			PoolNames:          pools,
			UnitCostUSD:        costs,
			LowerBounds:        lo,
			UpperBounds:        hi,
			HourlyBudgetCapUSD: 1100.0,
			WarnBudgetRatio:    0.85,
			PolytopeHalfspaces: []BarrierHalfspace{
				{Label: "tri_cloud_compute_demand", Coeffs: []float64{-1, -1, -1, 0}, RHS: -10.5},
				{Label: "ha_failover_pair_demand", Coeffs: []float64{0, -1, -1, 0}, RHS: -6.5},
				{Label: "egress_peering_demand", Coeffs: []float64{0, 0, -1, -1}, RHS: -7.5},
			},
		}

	case "infeasible_quota_central_path_breach":
		// Requires x0+x1+x2 >= 16.5 while each x_j <= 5.0 (max sum = 15.0) -> Phase-I alpha* > 0!
		return KarmarkarSpec{
			AllocatorName:      name,
			Preset:             p,
			PoolNames:          pools,
			UnitCostUSD:        costs,
			LowerBounds:        lo,
			UpperBounds:        hi,
			HourlyBudgetCapUSD: 1100.0,
			WarnBudgetRatio:    0.85,
			PolytopeHalfspaces: []BarrierHalfspace{
				{Label: "impossible_tri_cloud_surge", Coeffs: []float64{-1, -1, -1, 0}, RHS: -16.5},
				{Label: "egress_peering_demand", Coeffs: []float64{0, 0, -1, -1}, RHS: -6.0},
			},
		}

	default:
		// Optimum [4.0, 2.5, 1.0, 3.5] => $800.00/hr <= $935.00/hr (72.7% of $1100 cap)
		return KarmarkarSpec{
			AllocatorName:      name,
			Preset:             "certified_karmarkar_central_path_optimal",
			PoolNames:          pools,
			UnitCostUSD:        costs,
			LowerBounds:        lo,
			UpperBounds:        hi,
			HourlyBudgetCapUSD: 1100.0,
			WarnBudgetRatio:    0.85,
			PolytopeHalfspaces: []BarrierHalfspace{
				{Label: "tri_cloud_compute_demand", Coeffs: []float64{-1, -1, -1, 0}, RHS: -7.5},
				{Label: "ha_failover_pair_demand", Coeffs: []float64{0, -1, -1, 0}, RHS: -3.5},
				{Label: "egress_peering_demand", Coeffs: []float64{0, 0, -1, -1}, RHS: -4.5},
			},
		}
	}
}

// AllocateKarmarkarBarrier runs Phase-I + Phase-II self-concordant logarithmic barrier optimization.
func AllocateKarmarkarBarrier(spec KarmarkarSpec) (*KarmarkarReport, error) {
	n := len(spec.PoolNames)
	if n < 2 {
		return nil, errors.New("karmarkar: at least 2 pools required")
	}
	if len(spec.UnitCostUSD) != n || len(spec.LowerBounds) != n || len(spec.UpperBounds) != n {
		return nil, errors.New("karmarkar: UnitCostUSD, LowerBounds, and UpperBounds must match PoolNames length")
	}
	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1100.0
	}
	warnRatio := spec.WarnBudgetRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.85
	}

	// Assemble full system Ax <= b including box bounds (-x_j <= -lo_j, x_j <= hi_j)
	var A [][]float64
	var b []float64
	xMid := make([]float64, n)

	for j := 0; j < n; j++ {
		if spec.UpperBounds[j] <= spec.LowerBounds[j]+1e-6 {
			return nil, fmt.Errorf("karmarkar: upper bound must exceed lower bound at pool %d", j)
		}
		xMid[j] = 0.5 * (spec.LowerBounds[j] + spec.UpperBounds[j])

		loRow := make([]float64, n)
		loRow[j] = -1.0
		A = append(A, loRow)
		b = append(b, -spec.LowerBounds[j])

		hiRow := make([]float64, n)
		hiRow[j] = 1.0
		A = append(A, hiRow)
		b = append(b, spec.UpperBounds[j])
	}

	for _, hs := range spec.PolytopeHalfspaces {
		if len(hs.Coeffs) != n {
			return nil, fmt.Errorf("karmarkar: halfspace %q coeffs length mismatch", hs.Label)
		}
		A = append(A, append([]float64(nil), hs.Coeffs...))
		b = append(b, hs.RHS)
	}
	m := len(A)

	// Check if xMid is already strictly interior; otherwise run Phase-I barrier min alpha s.t. Ax - alpha*1 <= b
	maxViol := -1e9
	for i := 0; i < m; i++ {
		ax := dotVec(A[i], xMid)
		if ax-b[i] > maxViol {
			maxViol = ax - b[i]
		}
	}

	x := append([]float64(nil), xMid...)
	phase1Alpha := maxViol
	totalNewton := 0
	infeasible := false

	if maxViol >= -1e-4 {
		// Phase-I in R^{n+1}: z = (x, alpha), minimize alpha s.t. a_i^T x - alpha <= b_i and -alpha <= 50.0, alpha <= 1e4
		dim1 := n + 1
		A1 := make([][]float64, m+2)
		b1 := make([]float64, m+2)
		for i := 0; i < m; i++ {
			row := make([]float64, dim1)
			copy(row[:n], A[i])
			row[n] = -1.0
			A1[i] = row
			b1[i] = b[i]
		}
		rLo := make([]float64, dim1)
		rLo[n] = -1.0
		A1[m] = rLo
		b1[m] = 50.0

		rHi := make([]float64, dim1)
		rHi[n] = 1.0
		A1[m+1] = rHi
		b1[m+1] = 1000.0

		c1 := make([]float64, dim1)
		c1[n] = 1.0

		z := make([]float64, dim1)
		copy(z[:n], xMid)
		z[n] = math.Max(0, maxViol) + 2.0

		t1 := 1.0
		for stage := 0; stage < 10; stage++ {
			steps := barrierCentering(dim1, A1, b1, c1, z, t1)
			totalNewton += steps
			phase1Alpha = z[n]
			if phase1Alpha < -1e-2 {
				copy(x, z[:n])
				break
			}
			if float64(m+2)/t1 <= 1e-6 {
				break
			}
			t1 *= 8.0
		}
		if phase1Alpha >= -1e-5 {
			infeasible = true
		} else {
			copy(x, z[:n])
		}
	}

	stages := 0
	t := 1.0
	var yDual []float64
	primalObj := 0.0
	dualObj := 0.0
	gap := 0.0
	mu := 1.0

	if !infeasible {
		costScale := 1.0
		for _, cj := range spec.UnitCostUSD {
			if math.Abs(cj) > costScale {
				costScale = math.Abs(cj)
			}
		}
		cScaled := make([]float64, n)
		for j, cj := range spec.UnitCostUSD {
			cScaled[j] = cj / costScale
		}

		for stage := 0; stage < 14; stage++ {
			stages = stage + 1
			steps := barrierCentering(n, A, b, cScaled, x, t)
			totalNewton += steps
			mu = costScale / t
			if (costScale*float64(m))/t <= 5e-4 {
				break
			}
			t *= 4.0
		}

		s := make([]float64, m)
		yDual = make([]float64, m)
		dualObj = 0.0
		for i := 0; i < m; i++ {
			si := math.Max(1e-14, b[i]-dotVec(A[i], x))
			s[i] = si
			yDual[i] = costScale / (t * si)
			dualObj -= b[i] * yDual[i]
		}
		primalObj = dotVec(spec.UnitCostUSD, x)
		gap = math.Abs(primalObj - dualObj)
	}

	poolsOut := make([]KarmarkarPoolItem, n)
	for j := 0; j < n; j++ {
		uj := x[j]
		if infeasible {
			uj = 0
		}
		lineUSD := uj * spec.UnitCostUSD[j]
		boxSlack := math.Min(uj-spec.LowerBounds[j], spec.UpperBounds[j]-uj)
		if infeasible {
			boxSlack = 0
		}
		barPct := clampInt(int(math.Round(100.0*lineUSD/math.Max(1.0, capUSD*0.4))), 4, 100)
		if infeasible {
			barPct = 100
		}
		poolsOut[j] = KarmarkarPoolItem{
			PoolName:           spec.PoolNames[j],
			OptimalUnits:       roundTo(uj, 3),
			UnitCostUSD:        roundTo(spec.UnitCostUSD[j], 2),
			PoolHourlyUSD:      roundTo(lineUSD, 2),
			MinBoxSlack:        roundTo(math.Max(0, boxSlack), 4),
			ClampedSpendBarPct: barPct,
		}
	}

	relGap := gap / math.Max(1.0, math.Abs(primalObj))
	zeroGapOK := !infeasible && relGap <= 1e-5
	utilPct := 100.0 * primalObj / capUSD
	if infeasible {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case infeasible || !zeroGapOK || primalObj > capUSD:
		verdict = "VIOLATED_PRIMAL_DUAL_INFEASIBLE"
		gateOK = false
		score = 15
		if infeasible {
			diag = fmt.Sprintf("Phase-I barrier centering certified EMPTY quota polytope (min slack alpha*=+%.2f > 0 after %d Newton steps).",
				phase1Alpha, totalNewton)
		} else {
			diag = fmt.Sprintf("Central-path spend $%.2f/hr breached $%.2f/hr budget cap (gap=$%.2e).",
				primalObj, capUSD, gap)
		}
	case primalObj >= warnRatio*capUSD:
		verdict = "WARN_BARRIER_SLACK_NEAR_BOUNDARY"
		gateOK = true
		score = 80
		diag = fmt.Sprintf("Central path converged (p*=$%.2f/hr, d*=$%.2f/hr, gap=%.1e in %d stages), but spend grazes $%.2f/hr cap.",
			primalObj, dualObj, gap, stages, capUSD)
	default:
		verdict = "CERTIFIED_CENTRAL_PATH_ZERO_GAP"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Karmarkar-Nesterov central-path optimum: p*=$%.2f/hr <= $%.2f/hr (d*=$%.2f/hr, gap=%.1e, mu=%.1e, %d Newton steps).",
			primalObj, capUSD, dualObj, gap, mu, totalNewton)
	}

	rep := &KarmarkarReport{
		AllocatorName:             strings.TrimSpace(spec.AllocatorName),
		Preset:                    strings.TrimSpace(spec.Preset),
		PoolsCount:                n,
		TotalHalfspacesM:          m,
		BarrierStagesRun:          stages,
		NewtonStepsTotal:          totalNewton,
		PrimalObjectiveUSD:        roundTo(primalObj, 2),
		DualLowerBoundUSD:         roundTo(dualObj, 2),
		HourlyBudgetCapUSD:        roundTo(capUSD, 2),
		ComplementaryDualityGap:   gap,
		TerminalBarrierMu:         mu,
		Phase1StrictSlackAlpha:    roundTo(phase1Alpha, 4),
		BudgetUtilizationPct:      roundTo(utilPct, 2),
		ClampedBudgetRingPct:      ringPct,
		StrictInteriorFound:       !infeasible,
		PrimalInfeasibleCertified: infeasible,
		ZeroDualityGapVerified:    zeroGapOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		PoolAllocations:           poolsOut,
		Verdict:                   verdict,
		GateCentralSafe:           gateOK,
	}
	if rep.AllocatorName == "" {
		rep.AllocatorName = "karmarkar-central-path-v45"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.PlanID = "kmk_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func barrierCentering(n int, A [][]float64, b, c, x []float64, t float64) int {
	m := len(A)
	evalPhi := func(pt []float64) (float64, bool) {
		val := t * dotVec(c, pt)
		for i := 0; i < m; i++ {
			si := b[i] - dotVec(A[i], pt)
			if si <= 0 {
				return math.Inf(1), false
			}
			val -= math.Log(si)
		}
		return val, true
	}

	steps := 0
	for iter := 0; iter < 60; iter++ {
		s := make([]float64, m)
		for i := 0; i < m; i++ {
			si := b[i] - dotVec(A[i], x)
			if si <= 1e-15 {
				return steps
			}
			s[i] = si
		}
		grad := make([]float64, n)
		H := make([][]float64, n)
		for j := 0; j < n; j++ {
			grad[j] = t * c[j]
			H[j] = make([]float64, n)
		}
		for i := 0; i < m; i++ {
			invS := 1.0 / s[i]
			invS2 := invS * invS
			ai := A[i]
			for j := 0; j < n; j++ {
				grad[j] += ai[j] * invS
				for k := 0; k < n; k++ {
					H[j][k] += ai[j] * ai[k] * invS2
				}
			}
		}
		negGrad := make([]float64, n)
		for j := 0; j < n; j++ {
			negGrad[j] = -grad[j]
		}
		dx, ok := solveLinearDense(H, negGrad)
		if !ok {
			break
		}
		// Newton decrement squared = -grad^T dx
		lambda2 := -dotVec(grad, dx)
		steps++
		if 0.5*lambda2 <= 1e-14 {
			break
		}

		f0, _ := evalPhi(x)
		stepLen := 1.0
		cand := make([]float64, n)
		for ls := 0; ls < 40; ls++ {
			for j := 0; j < n; j++ {
				cand[j] = x[j] + stepLen*dx[j]
			}
			fCand, inside := evalPhi(cand)
			if inside && fCand <= f0-0.01*stepLen*lambda2 {
				copy(x, cand)
				break
			}
			stepLen *= 0.5
		}
	}
	return steps
}

func solveLinearDense(M [][]float64, rhs []float64) ([]float64, bool) {
	n := len(rhs)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], M[i])
		aug[i][n] = rhs[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		best := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(aug[r][col]); v > best {
				best = v
				piv = r
			}
		}
		if best <= 1e-15 {
			return nil, false
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			if math.Abs(f) <= 1e-16 {
				continue
			}
			for j := col; j <= n; j++ {
				aug[r][j] -= f * aug[col][j]
			}
		}
	}
	sol := make([]float64, n)
	for i := 0; i < n; i++ {
		sol[i] = aug[i][n]
	}
	return sol, true
}

func dotVec(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
