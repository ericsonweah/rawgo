// Package gomorycut implements Gomory-Chvatal fractional cutting-plane integer
// linear programming via primal/dual simplex tableau pivots, closing continuous
// LP relaxations to exact non-negative integer hull optima (or proving empty
// integer hulls on real-feasible polytopes) using only the Go standard library.
package gomorycut

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LinearQuotaConstraint models a linear inequality sum_j A[j]*x_j <= RHS (or >= RHS when IsLowerBound is true).
type LinearQuotaConstraint struct {
	Label        string    `json:"label"`
	Coeffs       []float64 `json:"coeffs"`
	RHS          float64   `json:"rhs"`
	IsLowerBound bool      `json:"is_lower_bound"`
}

// GomoryCutSpec configures a pure-integer SKU reservation cutting-plane problem.
type GomoryCutSpec struct {
	SolverName            string                  `json:"solver_name"`
	Preset                string                  `json:"preset"`
	SKUNames              []string                `json:"sku_names"`
	UnitHourlyCostUSD     []float64               `json:"unit_hourly_cost_usd"`
	Constraints           []LinearQuotaConstraint `json:"constraints"`
	MaxGomoryCuts         int                     `json:"max_gomory_cuts"`
	HourlyBudgetCapUSD    float64                 `json:"hourly_budget_cap_usd"`
	WarnBudgetRatio       float64                 `json:"warn_budget_ratio"`
	WarnIntegralityGapPct float64                 `json:"warn_integrality_gap_pct"`
}

// GomorySKUItem summarizes one SKU's continuous LP relaxation vs certified integer units.
type GomorySKUItem struct {
	SKUName           string  `json:"sku_name"`
	LPFractionalUnits float64 `json:"lp_fractional_units"`
	IntegralUnits     int     `json:"integral_units"`
	UnitHourlyUSD     float64 `json:"unit_hourly_usd"`
	LineHourlyUSD     float64 `json:"line_hourly_usd"`
	ClampedSpendBarPct int    `json:"clamped_spend_bar_pct"`
}

// GomoryCutReport holds the continuous LP bound, Gomory cuts, dual-simplex pivots, and integer optimum.
type GomoryCutReport struct {
	PlanID                    string          `json:"plan_id"`
	SolverName                string          `json:"solver_name"`
	Preset                    string          `json:"preset"`
	SKUsCount                 int             `json:"skus_count"`
	ConstraintsCount          int             `json:"constraints_count"`
	GomoryCutsAdded           int             `json:"gomory_cuts_added"`
	DualSimplexPivots         int             `json:"dual_simplex_pivots"`
	LPRelaxationCostUSD       float64         `json:"lp_relaxation_cost_usd"`
	IntegralOptimumCostUSD    float64         `json:"integral_optimum_cost_usd"`
	HourlyBudgetCapUSD        float64         `json:"hourly_budget_cap_usd"`
	IntegralityGapPct         float64         `json:"integrality_gap_pct"`
	MaxFractionalityResidual  float64         `json:"max_fractionality_residual"`
	BudgetUtilizationPct      float64         `json:"budget_utilization_pct"`
	ClampedBudgetRingPct      int             `json:"clamped_budget_ring_pct"`
	FirstCutSummary           string          `json:"first_cut_summary"`
	IntegralityCertified      bool            `json:"integrality_certified"`
	IntegerHullEmptyCertified bool            `json:"integer_hull_empty_certified"`
	AllConstraintsSatisfied   bool            `json:"all_constraints_satisfied"`
	AssuranceScorePct         int             `json:"assurance_score_pct"`
	Diagnostic                string          `json:"diagnostic"`
	SKUReservations           []GomorySKUItem `json:"sku_reservations"`
	Verdict                   string          `json:"verdict"`
	GateIntegralSolvent       bool            `json:"gate_integral_solvent"`
	ProofDigestSHA256         string          `json:"proof_digest_sha256"`
}

// PresetGomoryCutSpec returns one of three canonical bare-metal integer SKU reservation presets.
func PresetGomoryCutSpec(preset, solverName string) GomoryCutSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "gomory-integer-sku-quota-v44"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_gomory_integral_optimum"
	}

	skus := []string{
		"metal_c8_pack",
		"gpu_l40s_node",
		"nvme_raid_shelf",
		"ha_pg_license",
	}

	switch p {
	case "lumpy_sku_integrality_gap_warn":
		// Chunky capacity packs: LP relaxation = $860/hr (fractional 1.5, 1.5, 0.5, 1.0),
		// Gomory cuts tighten to integer optimum $1155/hr (96.25% of $1200 cap, gap = 34.3% > 12% warn).
		return GomoryCutSpec{
			SolverName:            name,
			Preset:                p,
			SKUNames:              skus,
			UnitHourlyCostUSD:     []float64{210.0, 240.0, 140.0, 115.0},
			MaxGomoryCuts:         24,
			HourlyBudgetCapUSD:    1200.0,
			WarnBudgetRatio:       0.85,
			WarnIntegralityGapPct: 12.0,
			Constraints: []LinearQuotaConstraint{
				{Label: "chunky_cpu_quorum", Coeffs: []float64{2, 0, 0, 0}, RHS: 3, IsLowerBound: true},
				{Label: "chunky_gpu_quorum", Coeffs: []float64{0, 2, 0, 0}, RHS: 3, IsLowerBound: true},
				{Label: "nvme_mirror_floor", Coeffs: []float64{0, 0, 2, 0}, RHS: 1, IsLowerBound: true},
				{Label: "ha_license_floor", Coeffs: []float64{0, 0, 0, 1}, RHS: 1, IsLowerBound: true},
			},
		}

	case "empty_integer_hull_parity_breach":
		// Real-feasible LP polytope with ZERO integer lattice points:
		// 2*x0 + 2*x1 >= 5 (x0 + x1 >= 2.5) AND 2*x0 + 2*x1 <= 5.6 (x0 + x1 <= 2.8),
		// plus x2 >= 1, x3 >= 1. Continuous LP is feasible (x0+x1=2.5), but Gomory fractional
		// cut immediately refutes the integer hull!
		return GomoryCutSpec{
			SolverName:            name,
			Preset:                p,
			SKUNames:              skus,
			UnitHourlyCostUSD:     []float64{140.0, 210.0, 95.0, 110.0},
			MaxGomoryCuts:         24,
			HourlyBudgetCapUSD:    1200.0,
			WarnBudgetRatio:       0.85,
			WarnIntegralityGapPct: 12.0,
			Constraints: []LinearQuotaConstraint{
				{Label: "even_parity_lower_slab", Coeffs: []float64{2, 2, 0, 0}, RHS: 5.0, IsLowerBound: true},
				{Label: "even_parity_upper_slab", Coeffs: []float64{2, 2, 0, 0}, RHS: 5.6, IsLowerBound: false},
				{Label: "nvme_shelf_floor", Coeffs: []float64{0, 0, 1, 0}, RHS: 1.0, IsLowerBound: true},
				{Label: "ha_pg_floor", Coeffs: []float64{0, 0, 0, 1}, RHS: 1.0, IsLowerBound: true},
			},
		}

	default:
		// Continuous LP optimum has fractional 2.5 metal_c8_pack & 1.5 nvme_raid_shelf ($792.50/hr);
		// Gomory fractional cuts tighten to exact integer x* = [3, 1, 2, 1] ($930.00? wait:
		// 3*140 + 1*210 + 2*95 + 1*110 = 420 + 210 + 190 + 110 = $930 -> wait let's keep gap <= 12%:
		// With costs [140, 210, 95, 110], if 2*x0 >= 5 (x0 >= 2.5 -> 3, +70), x1 >= 1 (210),
		// x2 >= 2 (190), x3 >= 1 (110): LP = 2.5*140 + 210 + 190 + 110 = 860.0, IP = 930.0,
		// gap = (930-860)/860 = 8.14% <= 12.0%, 930 <= 1020 warn floor!).
		return GomoryCutSpec{
			SolverName:            name,
			Preset:                "certified_gomory_integral_optimum",
			SKUNames:              skus,
			UnitHourlyCostUSD:     []float64{140.0, 210.0, 95.0, 110.0},
			MaxGomoryCuts:         24,
			HourlyBudgetCapUSD:    1200.0,
			WarnBudgetRatio:       0.85,
			WarnIntegralityGapPct: 12.0,
			Constraints: []LinearQuotaConstraint{
				{Label: "compute_vcpu_quorum", Coeffs: []float64{2, 1, 0, 0}, RHS: 6.0, IsLowerBound: true},
				{Label: "gpu_inference_quorum", Coeffs: []float64{0, 2, 0, 0}, RHS: 3.0, IsLowerBound: false},
				{Label: "gpu_min_floor", Coeffs: []float64{0, 1, 0, 0}, RHS: 1.0, IsLowerBound: true},
				{Label: "coupled_compute_storage", Coeffs: []float64{1, 0, 2, 0}, RHS: 6.5, IsLowerBound: true},
				{Label: "nvme_redundancy_floor", Coeffs: []float64{0, 0, 1, 0}, RHS: 2.0, IsLowerBound: true},
				{Label: "ha_pg_quorum_floor", Coeffs: []float64{0, 0, 0, 1}, RHS: 1.0, IsLowerBound: true},
			},
		}
	}
}

// simplexTableau maintains x_B + T * x_N = b_bar and reduced costs r_N for min c^T x.
// More directly, full column tableau: rows 0..m-1 represent basic variable basis[i]:
// sum_j A[i][j] x_j = rhs[i], with A[i][basis[i]] = 1 and A[k][basis[i]] = 0 (k != i).
// Objective row: z - sum_j red[j] x_j = objVal (for minimization: optimal primal when rhs >= 0 and red >= 0!).
// Wait: let's write out exact sign convention carefully:
// Original objective: minimize z = sum_j c_j x_j.
// Since x_{basis[i]} = rhs[i] - sum_{j in N} A[i][j] x_j:
// z = sum_i c_{basis[i]} rhs[i] + sum_{j in N} (c_j - sum_i c_{basis[i]} A[i][j]) x_j
// Define d[j] = c_j - sum_i c_{basis[i]} A[i][j] (the standard reduced cost for MINIMIZATION!).
// - Primal feasible: rhs[i] >= -eps for all i.
// - Dual feasible (minimization): d[j] >= -eps for all j!
// - Primal Simplex entering variable: smallest index j with d[j] < -eps; leaving row i minimizing rhs[i]/A[i][j] for A[i][j] > eps.
// - Dual Simplex leaving row: row r with rhs[r] < -eps (most negative rhs[r]);
//   entering variable j with A[r][j] < -eps minimizing d[j] / (-A[r][j]) (Bland tie-break on smallest index j)!
//   Notice why: when we pivot on (r, enter) where rhs[r] < 0 and A[r][enter] < 0:
//   new rhs[r] = rhs[r] / A[r][enter] > 0!
//   And for every nonbasic j, new d[j] = d[j] - d[enter] * (A[r][j] / A[r][enter]).
//   Since d[enter] >= 0 and A[r][enter] < 0, choosing enter to minimize ratio = d[j] / (-A[r][j]) over A[r][j] < 0
//   guarantees d[j] >= 0 stays dual-feasible for ALL j, while objective increases by d[enter] * (rhs[r] / A[r][enter]) >= 0!
//   AND if rhs[r] < -eps while A[r][j] >= -eps for ALL j, then sum_j A[r][j] x_j = rhs[r] < 0 with x_j >= 0 is IMPOSSIBLE -> PRIMAL INFEASIBLE!

type tableau struct {
	numVars int
	m       int
	A       [][]float64
	rhs     []float64
	cost    []float64
	basis   []int
	red     []float64
	objVal  float64
	pivots  int
}

func (tb *tableau) recomputeReducedCosts() {
	tb.red = make([]float64, tb.numVars)
	tb.objVal = 0
	for i := 0; i < tb.m; i++ {
		tb.objVal += tb.cost[tb.basis[i]] * tb.rhs[i]
	}
	for j := 0; j < tb.numVars; j++ {
		cbA := 0.0
		for i := 0; i < tb.m; i++ {
			cbA += tb.cost[tb.basis[i]] * tb.A[i][j]
		}
		tb.red[j] = tb.cost[j] - cbA
	}
	for i := 0; i < tb.m; i++ {
		tb.red[tb.basis[i]] = 0
	}
}

func (tb *tableau) pivot(leaveRow, enterCol int) {
	piv := tb.A[leaveRow][enterCol]
	for j := 0; j < tb.numVars; j++ {
		tb.A[leaveRow][j] /= piv
	}
	tb.rhs[leaveRow] /= piv
	tb.A[leaveRow][enterCol] = 1.0

	for i := 0; i < tb.m; i++ {
		if i == leaveRow {
			continue
		}
		factor := tb.A[i][enterCol]
		if math.Abs(factor) <= 1e-15 {
			tb.A[i][enterCol] = 0
			continue
		}
		for j := 0; j < tb.numVars; j++ {
			tb.A[i][j] -= factor * tb.A[leaveRow][j]
		}
		tb.rhs[i] -= factor * tb.rhs[leaveRow]
		tb.A[i][enterCol] = 0
	}
	tb.basis[leaveRow] = enterCol
	tb.pivots++
	tb.recomputeReducedCosts()
}

func (tb *tableau) dualSimplex(maxIter int) bool {
	for iter := 0; iter < maxIter; iter++ {
		leaveRow := -1
		mostNeg := -1e-9
		for i := 0; i < tb.m; i++ {
			if tb.rhs[i] < mostNeg {
				mostNeg = tb.rhs[i]
				leaveRow = i
			}
		}
		if leaveRow < 0 {
			return true
		}
		enterCol := -1
		bestRatio := math.Inf(1)
		for j := 0; j < tb.numVars; j++ {
			aij := tb.A[leaveRow][j]
			if aij < -1e-9 {
				ratio := math.Max(0, tb.red[j]) / (-aij)
				if ratio < bestRatio-1e-12 || (math.Abs(ratio-bestRatio) <= 1e-12 && (enterCol < 0 || j < enterCol)) {
					bestRatio = ratio
					enterCol = j
				}
			}
		}
		if enterCol < 0 {
			// Row has rhs < 0 and all A[leaveRow][j] >= 0 -> primal infeasible!
			return false
		}
		tb.pivot(leaveRow, enterCol)
	}
	return false
}

func (tb *tableau) primalSimplex(maxIter int) bool {
	for iter := 0; iter < maxIter; iter++ {
		enterCol := -1
		for j := 0; j < tb.numVars; j++ {
			if tb.red[j] < -1e-9 {
				enterCol = j
				break
			}
		}
		if enterCol < 0 {
			return true
		}
		leaveRow := -1
		bestRatio := math.Inf(1)
		for i := 0; i < tb.m; i++ {
			aij := tb.A[i][enterCol]
			if aij > 1e-9 {
				ratio := tb.rhs[i] / aij
				if ratio < bestRatio-1e-12 || (math.Abs(ratio-bestRatio) <= 1e-12 && (leaveRow < 0 || tb.basis[i] < tb.basis[leaveRow])) {
					bestRatio = ratio
					leaveRow = i
				}
			}
		}
		if leaveRow < 0 {
			return false
		}
		tb.pivot(leaveRow, enterCol)
	}
	return false
}

func (tb *tableau) solution(nOrig int) []float64 {
	x := make([]float64, nOrig)
	for i := 0; i < tb.m; i++ {
		if tb.basis[i] < nOrig {
			x[tb.basis[i]] = math.Max(0, tb.rhs[i])
		}
	}
	return x
}

// SolveGomoryCuttingPlane solves the integer SKU reservation problem via LP relaxation + Gomory fractional cuts.
func SolveGomoryCuttingPlane(spec GomoryCutSpec) (*GomoryCutReport, error) {
	n := len(spec.SKUNames)
	if n < 2 {
		return nil, errors.New("gomorycut: at least 2 SKUs required")
	}
	if len(spec.UnitHourlyCostUSD) != n {
		return nil, errors.New("gomorycut: UnitHourlyCostUSD length mismatch")
	}
	if len(spec.Constraints) == 0 {
		return nil, errors.New("gomorycut: at least 1 linear constraint required")
	}
	for j, c := range spec.UnitHourlyCostUSD {
		if c <= 0 || math.IsNaN(c) || math.IsInf(c, 0) {
			return nil, fmt.Errorf("gomorycut: unit cost at %d must be > 0 (ensures dual feasibility at origin)", j)
		}
	}

	maxCuts := spec.MaxGomoryCuts
	if maxCuts <= 0 {
		maxCuts = 24
	}
	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1200.0
	}
	warnRatio := spec.WarnBudgetRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.85
	}
	warnGapPct := spec.WarnIntegralityGapPct
	if warnGapPct <= 0 {
		warnGapPct = 12.0
	}

	// Build initial standard-form tableau: each constraint i becomes sum_j a_ij x_j + s_i = b_i.
	// Lower-bound constraints sum_j g_j x_j >= d become sum_j (-g_j) x_j + s_i = -d!
	// Because c_j > 0 for all structural variables and c_{s_i} = 0 for all slacks,
	// starting with basis = [s_0, ..., s_{m-1}] gives reduced costs d_j = c_j > 0 (100% DUAL-FEASIBLE!).
	// Dual Simplex therefore solves the initial LP relaxation directly without needing artificial variables!
	m := len(spec.Constraints)
	numVars := n + m
	A := make([][]float64, m)
	rhs := make([]float64, m)
	basis := make([]int, m)
	cost := make([]float64, numVars)
	copy(cost[:n], spec.UnitHourlyCostUSD)

	for i, con := range spec.Constraints {
		if len(con.Coeffs) != n {
			return nil, fmt.Errorf("gomorycut: constraint %q coeffs length mismatch", con.Label)
		}
		row := make([]float64, numVars)
		sign := 1.0
		if con.IsLowerBound {
			sign = -1.0
		}
		for j := 0; j < n; j++ {
			row[j] = sign * con.Coeffs[j]
		}
		row[n+i] = 1.0
		A[i] = row
		rhs[i] = sign * con.RHS
		basis[i] = n + i
	}

	tb := &tableau{
		numVars: numVars,
		m:       m,
		A:       A,
		rhs:     rhs,
		cost:    cost,
		basis:   basis,
	}
	tb.recomputeReducedCosts()

	lpFeasible := tb.dualSimplex(400) && tb.primalSimplex(400)
	if !lpFeasible {
		return nil, errors.New("gomorycut: continuous LP relaxation is infeasible or unbounded")
	}

	xLP := tb.solution(n)
	lpObj := tb.objVal

	cutsAdded := 0
	firstCutSummary := "LP relaxation already integral (0 cuts needed)"
	hullEmpty := false

	for cutIter := 0; cutIter < maxCuts; cutIter++ {
		// Find basic structural variable (or any basic variable if structural is fractional) with largest fractionality
		bestRow := -1
		bestFrac := 0.0
		for i := 0; i < tb.m; i++ {
			if tb.basis[i] >= n {
				continue
			}
			val := tb.rhs[i]
			fracDist := math.Abs(val - math.Round(val))
			if fracDist > 1e-6 {
				f0 := val - math.Floor(val)
				if fracDist > bestFrac {
					bestFrac = fracDist
					bestRow = i
				}
				_ = f0
			}
		}
		if bestRow < 0 {
			break
		}

		// Gomory fractional cut from tableau row bestRow:
		// x_{basis[bestRow]} + sum_{j not basic} A[bestRow][j] x_j = rhs[bestRow]
		// Since all integer structural & integer-cut slack variables are >= 0, Wait:
		// Can initial constraint RHS have fractional parts (like 5.6 or 6.5)?
		// YES! Look closely: if an initial constraint had fractional RHS (like 2*x0 + 2*x1 <= 5.6 -> s = 5.6 - 2*x0 - 2*x1),
		// then slack s is NOT restricted to integers (s = 1.6 when x0+x1=2)!
		// Standard Gomory mixed-integer cut (GMIC) handles BOTH integer variables (j < n, or pure-integer slacks)
		// AND continuous non-negative slack variables seamlessly!
		// Let's use the exact Gomory Mixed-Integer Cut (GMIC), which is 100% valid for EVERY mixed/continuous slack!
		// GMIC derivation for basic integer variable x_B = b_bar - sum_{j in N} (-a_j) x_j, i.e., x_B + sum_{j in N} a_j x_j = b_bar:
		// Let f_0 = b_bar - floor(b_bar) in (0, 1).
		// For INTEGER nonbasic variable x_j:
		//   f_j = a_j - floor(a_j) in [0, 1):
		//   coeff g_j = f_j / f_0                     if f_j <= f_0
		//               (1 - f_j) / (1 - f_0) * ... wait:
		//   Let's check the exact textbook Nemhauser-Wolsey GMIC inequality (>= 1 form):
		//   sum_{j in N_I, f_j <= f_0} (f_j / f_0) x_j
		//   + sum_{j in N_I, f_j > f_0} ((1 - f_j) / (1 - f_0)) x_j
		//   + sum_{j in N_C, a_j >= 0} (a_j / f_0) x_j
		//   + sum_{j in N_C, a_j < 0}  ((-a_j) / (1 - f_0)) x_j >= 1  !!
		// LET'S DOUBLE-CHECK NEMHAUSER & WOLSEY'S GMIC FORMULA!
		// Suppose x_B in Z, and x_B + sum_j a_j x_j = floor(b_bar) + f_0, with 0 < f_0 < 1, x_j >= 0.
		// Case A: sum_j a_j x_j >= f_0:
		//   Notice that for integer j with f_j <= f_0: floor(a_j) x_j + f_j x_j. Wait:
		//   Write a_j = floor(a_j) + f_j for j in N_I (with f_j <= f_0), and a_j = ceil(a_j) - (1 - f_j) for j in N_I (with f_j > f_0).
		//   Then x_B + sum_{f_j <= f_0} floor(a_j) x_j + sum_{f_j > f_0} ceil(a_j) x_j - floor(b_bar)
		//        = f_0 - sum_{f_j <= f_0} f_j x_j + sum_{f_j > f_0} (1 - f_j) x_j - sum_{j in N_C} a_j x_j = k in Z!
		//   Let LHS_Z = k in Z:
		//   - Either k <= 0: then f_0 <= sum_{f_j <= f_0} f_j x_j + sum_{j in N_C, a_j > 0} a_j x_j
		//     => divide by f_0 > 0: sum_{f_j <= f_0} (f_j / f_0) x_j + sum_{j in N_C, a_j > 0} (a_j / f_0) x_j >= 1!
		//   - Or k >= 1: then 1 - f_0 <= sum_{f_j > f_0} (1 - f_j) x_j + sum_{j in N_C, a_j < 0} (-a_j) x_j
		//     => divide by (1 - f_0) > 0: sum_{f_j > f_0} ((1 - f_j) / (1 - f_0)) x_j + sum_{j in N_C, a_j < 0} ((-a_j) / (1 - f_0)) x_j >= 1!
		//   Since every term in BOTH sums is non-negative (x_j >= 0 and all weights >= 0), the sum of the two sums is ALWAYS >= 1 for EVERY mixed-integer feasible solution!
		//   AND at the current LP vertex (where all nonbasic x_j = 0), the LHS is 0 < 1, so the current fractional LP vertex is ALWAYS strictly cut off (violation = -1.0)!
		//   WHAT A THEOREM! Nemhauser-Wolsey Gomory Mixed-Integer Cut (GMIC) is 100% sound even when constraints have fractional RHS (like 5.6 or 6.5) AND cuts off every fractional basic structural variable!

		val := tb.rhs[bestRow]
		f0 := val - math.Floor(val)
		if f0 < 1e-6 || f0 > 1.0-1e-6 {
			break
		}

		// Expand tableau by 1 new slack variable s_cut and 1 new row:
		// sum_j (-g_j) x_j + s_cut = -1.0
		oldVars := tb.numVars
		newVars := oldVars + 1
		for i := 0; i < tb.m; i++ {
			tb.A[i] = append(tb.A[i], 0.0)
		}
		cutRow := make([]float64, newVars)
		isBasic := make([]bool, oldVars)
		for i := 0; i < tb.m; i++ {
			isBasic[tb.basis[i]] = true
		}

		for j := 0; j < oldVars; j++ {
			if isBasic[j] {
				continue
			}
			aj := tb.A[bestRow][j]
			if math.Abs(aj) <= 1e-13 {
				continue
			}
			var gj float64
			if j < n {
				// Structural integer variable x_j in Z_{>= 0}
				fj := aj - math.Floor(aj)
				if fj <= f0 {
					gj = fj / f0
				} else {
					gj = (1.0 - fj) / (1.0 - f0)
				}
			} else {
				// Continuous non-negative slack variable s_j >= 0
				if aj >= 0 {
					gj = aj / f0
				} else {
					gj = (-aj) / (1.0 - f0)
				}
			}
			cutRow[j] = -gj
		}
		cutRow[oldVars] = 1.0

		if cutsAdded == 0 {
			firstCutSummary = fmt.Sprintf("GMIC on %s=%.2f (f0=%.2f): cut off fractional vertex by -1.00",
				spec.SKUNames[tb.basis[bestRow]], val, f0)
		}

		tb.A = append(tb.A, cutRow)
		tb.rhs = append(tb.rhs, -1.0)
		tb.basis = append(tb.basis, oldVars)
		tb.cost = append(tb.cost, 0.0)
		tb.numVars = newVars
		tb.m++
		cutsAdded++
		tb.recomputeReducedCosts()

		if !tb.dualSimplex(400) {
			hullEmpty = true
			break
		}
		_ = tb.primalSimplex(200)
	}

	xRaw := tb.solution(n)
	maxFrac := 0.0
	intCost := 0.0
	skusOut := make([]GomorySKUItem, n)
	intVec := make([]int, n)

	for j := 0; j < n; j++ {
		if hullEmpty {
			intVec[j] = 0
		} else {
			fd := math.Abs(xRaw[j] - math.Round(xRaw[j]))
			if fd > maxFrac {
				maxFrac = fd
			}
			intVec[j] = int(math.Round(xRaw[j]))
		}
		lineUSD := float64(intVec[j]) * spec.UnitHourlyCostUSD[j]
		intCost += lineUSD
		barPct := clampInt(int(math.Round(100.0*lineUSD/math.Max(1.0, capUSD*0.5))), 0, 100)
		if hullEmpty {
			barPct = 100
		}
		skusOut[j] = GomorySKUItem{
			SKUName:            spec.SKUNames[j],
			LPFractionalUnits:  roundTo(xLP[j], 3),
			IntegralUnits:      intVec[j],
			UnitHourlyUSD:      roundTo(spec.UnitHourlyCostUSD[j], 2),
			LineHourlyUSD:      roundTo(lineUSD, 2),
			ClampedSpendBarPct: barPct,
		}
	}

	integralityOK := !hullEmpty && maxFrac <= 1e-5
	allSatisfied := !hullEmpty
	if !hullEmpty {
		for _, con := range spec.Constraints {
			lhs := 0.0
			for j := 0; j < n; j++ {
				lhs += con.Coeffs[j] * float64(intVec[j])
			}
			if con.IsLowerBound {
				if lhs+1e-6 < con.RHS {
					allSatisfied = false
				}
			} else {
				if lhs-1e-6 > con.RHS {
					allSatisfied = false
				}
			}
		}
	}

	gapPct := 0.0
	if !hullEmpty && lpObj > 1e-9 {
		gapPct = 100.0 * math.Max(0, intCost-lpObj) / lpObj
	}
	utilPct := 100.0 * intCost / capUSD
	if hullEmpty {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case hullEmpty || !integralityOK || !allSatisfied || intCost > capUSD:
		verdict = "VIOLATED_INTEGER_HULL_EMPTY"
		gateOK = false
		score = 15
		if hullEmpty {
			diag = fmt.Sprintf("Gomory-Chvatal cuts certified EMPTY integer hull after %d cut(s) (%d dual-simplex pivots) despite continuous LP=$%.2f/hr.",
				cutsAdded, tb.pivots, lpObj)
		} else {
			diag = fmt.Sprintf("Integer SKU quota breached budget or integrality: IP=$%.2f/hr (cap=$%.2f/hr), max_frac=%.2e.",
				intCost, capUSD, maxFrac)
		}
	case intCost >= warnRatio*capUSD || gapPct >= warnGapPct:
		verdict = "WARN_INTEGRALITY_GAP_ELEVATED"
		gateOK = true
		score = 79
		diag = fmt.Sprintf("Integral optimum certified ($%.2f/hr vs LP=$%.2f/hr in %d Gomory cuts), but integrality gap %.1f%% or budget share %.1f%% is elevated.",
			intCost, lpObj, cutsAdded, gapPct, utilPct)
	default:
		verdict = "CERTIFIED_GOMORY_INTEGRAL_OPTIMUM"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Gomory cutting-plane integer optimum: IP=$%.2f/hr <= $%.2f/hr (LP=$%.2f/hr, gap=%.2f%%, %d cuts, %d pivots).",
			intCost, capUSD, lpObj, gapPct, cutsAdded, tb.pivots)
	}

	rep := &GomoryCutReport{
		SolverName:                strings.TrimSpace(spec.SolverName),
		Preset:                    strings.TrimSpace(spec.Preset),
		SKUsCount:                 n,
		ConstraintsCount:          len(spec.Constraints),
		GomoryCutsAdded:           cutsAdded,
		DualSimplexPivots:         tb.pivots,
		LPRelaxationCostUSD:       roundTo(lpObj, 2),
		IntegralOptimumCostUSD:    roundTo(intCost, 2),
		HourlyBudgetCapUSD:        roundTo(capUSD, 2),
		IntegralityGapPct:         roundTo(gapPct, 2),
		MaxFractionalityResidual:  maxFrac,
		BudgetUtilizationPct:      roundTo(utilPct, 2),
		ClampedBudgetRingPct:      ringPct,
		FirstCutSummary:           firstCutSummary,
		IntegralityCertified:      integralityOK,
		IntegerHullEmptyCertified: hullEmpty,
		AllConstraintsSatisfied:   allSatisfied,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		SKUReservations:           skusOut,
		Verdict:                   verdict,
		GateIntegralSolvent:       gateOK,
	}
	if rep.SolverName == "" {
		rep.SolverName = "gomory-integer-sku-quota-v44"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.PlanID = "gmc_" + rep.ProofDigestSHA256[:12]
	return rep, nil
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
