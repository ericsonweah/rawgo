package simplex

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// VariableSpec defines a non-negative decision variable 0 <= x_j <= UpperBound (0 means +inf if UnboundedUpper is true).
type VariableSpec struct {
	Name           string  `json:"name"`
	UnitCostUSD    float64 `json:"unit_cost_usd"`
	UpperBound     float64 `json:"upper_bound"`
	UnboundedUpper bool    `json:"unbounded_upper,omitempty"`
}

// ConstraintSpec defines one linear constraint RowCoeffs^T x {<=, >=, =} RHS.
type ConstraintSpec struct {
	Name      string    `json:"name"`
	Sense     string    `json:"sense"` // "<=", ">=", or "="
	RowCoeffs []float64 `json:"row_coeffs"`
	RHS       float64   `json:"rhs"`
}

// SimplexSpec configures a Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling solver run.
type SimplexSpec struct {
	PlacementName           string           `json:"placement_name"`
	Preset                  string           `json:"preset"`
	Variables               []VariableSpec   `json:"variables"`
	Constraints             []ConstraintSpec `json:"constraints"`
	HourlyBudgetCapUSD      float64          `json:"hourly_budget_cap_usd"`
	MaxPivots               int              `json:"max_pivots"`
	DegenerateWarnThreshold int              `json:"degenerate_warn_threshold"`
}

// SimplexVarAllocation reports optimal primal allocation and reduced cost for one decision variable.
type SimplexVarAllocation struct {
	VarIndex           int     `json:"var_index"`
	VarName            string  `json:"var_name"`
	OptimalUnits       float64 `json:"optimal_units"`
	UpperBound         float64 `json:"upper_bound"`
	UnitCostUSD        float64 `json:"unit_cost_usd"`
	LineHourlyUSD      float64 `json:"line_hourly_usd"`
	ReducedCost        float64 `json:"reduced_cost"`
	InFinalBasis       bool    `json:"in_final_basis"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// SimplexReport captures Two-Phase Revised Simplex & Bland anti-cycling certification results.
type SimplexReport struct {
	ProofID                       string                 `json:"proof_id"`
	PlacementName                 string                 `json:"placement_name"`
	Preset                        string                 `json:"preset"`
	StructuralVarsCount           int                    `json:"structural_vars_count"`
	StandardRowsCount             int                    `json:"standard_rows_count"`
	StandardColsCount             int                    `json:"standard_cols_count"`
	Phase1Pivots                  int                    `json:"phase1_pivots"`
	Phase2Pivots                  int                    `json:"phase2_pivots"`
	TotalBlandPivots              int                    `json:"total_bland_pivots"`
	DegenerateZeroPivots          int                    `json:"degenerate_zero_pivots"`
	DegenerateWarnThreshold       int                    `json:"degenerate_warn_threshold"`
	Phase1ArtificialSum           float64                `json:"phase1_artificial_sum"`
	PrimalObjectiveUSD            float64                `json:"primal_objective_usd"`
	DualObjectiveUSD              float64                `json:"dual_objective_usd"`
	HourlyBudgetCapUSD            float64                `json:"hourly_budget_cap_usd"`
	StrongDualityGap              float64                `json:"strong_duality_gap"`
	MaxPrimalFeasibilityViolation float64                `json:"max_primal_feasibility_violation"`
	MinReducedCost                float64                `json:"min_reduced_cost"`
	MaxComplementarySlacknessErr  float64                `json:"max_complementary_slackness_err"`
	FarkasWitnessDotB             float64                `json:"farkas_witness_dot_b"`
	BudgetUtilizationPct          float64                `json:"budget_utilization_pct"`
	ClampedBudgetRingPct          int                    `json:"clamped_budget_ring_pct"`
	Status                        string                 `json:"status"` // OPTIMAL, INFEASIBLE, UNBOUNDED, PIVOT_EXHAUSTED
	PrimalFeasibleVerified        bool                   `json:"primal_feasible_verified"`
	DualOptimalityVerified        bool                   `json:"dual_optimality_verified"`
	ZeroDualityGapVerified        bool                   `json:"zero_duality_gap_verified"`
	FarkasRayVerified             bool                   `json:"farkas_ray_verified"`
	UnboundedRayVerified          bool                   `json:"unbounded_ray_verified"`
	BlandAntiCyclingActive        bool                   `json:"bland_anti_cycling_active"`
	AssuranceScorePct             int                    `json:"assurance_score_pct"`
	Diagnostic                    string                 `json:"diagnostic"`
	Allocations                   []SimplexVarAllocation `json:"allocations"`
	Verdict                       string                 `json:"verdict"`
	GateVertexSafe                bool                   `json:"gate_vertex_safe"`
	ProofDigestSHA256             string                 `json:"proof_digest_sha256"`
}

// PresetSimplexSpec returns deterministic Two-Phase Revised Simplex host placement presets.
func PresetSimplexSpec(preset, placementName string) SimplexSpec {
	name := strings.TrimSpace(placementName)
	if name == "" {
		name = "simplex-host-placement-v47"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_simplex_vertex_optimal"
	}

	switch p {
	case "bland_degenerate_vertex_stall_warn":
		// Degenerate vertex intersection: multiple active bounds/slacks pass through identical basic vertices,
		// causing Bland's smallest-subscript rule to traverse degenerate theta=0 pivots cleanly without cycling.
		return SimplexSpec{
			PlacementName: name,
			Preset:        p,
			Variables: []VariableSpec{
				{Name: "c7g_arm_blade", UnitCostUSD: 38.0, UpperBound: 6.0},
				{Name: "m7i_nvme_blade", UnitCostUSD: 44.0, UpperBound: 6.0},
				{Name: "r7iz_mem_blade", UnitCostUSD: 52.0, UpperBound: 6.0},
				{Name: "i4i_io_blade", UnitCostUSD: 61.0, UpperBound: 6.0},
			},
			Constraints: []ConstraintSpec{
				{Name: "vcpu_floor", Sense: ">=", RowCoeffs: []float64{64, 64, 32, 64}, RHS: 576},
				{Name: "ram_gib_floor", Sense: ">=", RowCoeffs: []float64{128, 256, 256, 192}, RHS: 1920},
				{Name: "nvme_kiops_floor", Sense: ">=", RowCoeffs: []float64{60, 120, 80, 160}, RHS: 960},
				{Name: "degenerate_origin_tie_a", Sense: "<=", RowCoeffs: []float64{1, -1, 1, 0}, RHS: 0.0},
				{Name: "degenerate_origin_tie_b", Sense: "<=", RowCoeffs: []float64{0, -1, 2, 1}, RHS: 0.0},
				{Name: "rack_tie_plane_c", Sense: "<=", RowCoeffs: []float64{1, 1, 1, 0}, RHS: 12.0},
			},
			HourlyBudgetCapUSD:      430.0,
			MaxPivots:               200,
			DegenerateWarnThreshold: 1,
		}

	case "farkas_contradictory_quota_breach":
		// Contradictory bare-metal placement floor vs rack power & chassis caps:
		// max deliverable vCPU under upper bounds is 4*64 + 3*64 + 2*32 = 512 < 680 required.
		return SimplexSpec{
			PlacementName: name,
			Preset:        p,
			Variables: []VariableSpec{
				{Name: "c7g_arm_blade", UnitCostUSD: 38.0, UpperBound: 4.0},
				{Name: "m7i_nvme_blade", UnitCostUSD: 44.0, UpperBound: 3.0},
				{Name: "r7iz_mem_blade", UnitCostUSD: 52.0, UpperBound: 2.0},
				{Name: "i4i_io_blade", UnitCostUSD: 61.0, UpperBound: 0.0},
			},
			Constraints: []ConstraintSpec{
				{Name: "impossible_vcpu_floor", Sense: ">=", RowCoeffs: []float64{64, 64, 32, 64}, RHS: 680},
				{Name: "ram_gib_floor", Sense: ">=", RowCoeffs: []float64{128, 256, 256, 192}, RHS: 1600},
				{Name: "rack_power_kw_cap", Sense: "<=", RowCoeffs: []float64{1.2, 1.5, 1.6, 1.8}, RHS: 9.5},
			},
			HourlyBudgetCapUSD:      500.0,
			MaxPivots:               200,
			DegenerateWarnThreshold: 4,
		}

	default:
		return SimplexSpec{
			PlacementName: name,
			Preset:        "certified_simplex_vertex_optimal",
			Variables: []VariableSpec{
				{Name: "c7g_arm_blade", UnitCostUSD: 36.0, UpperBound: 8.0},
				{Name: "m7i_nvme_blade", UnitCostUSD: 45.0, UpperBound: 8.0},
				{Name: "r7iz_mem_blade", UnitCostUSD: 54.0, UpperBound: 6.0},
				{Name: "i4i_io_blade", UnitCostUSD: 62.0, UpperBound: 6.0},
			},
			Constraints: []ConstraintSpec{
				{Name: "vcpu_floor", Sense: ">=", RowCoeffs: []float64{64, 64, 32, 64}, RHS: 512},
				{Name: "ram_gib_floor", Sense: ">=", RowCoeffs: []float64{128, 256, 384, 192}, RHS: 1792},
				{Name: "nvme_kiops_floor", Sense: ">=", RowCoeffs: []float64{50, 120, 60, 180}, RHS: 840},
				{Name: "rack_power_kw_cap", Sense: "<=", RowCoeffs: []float64{1.0, 1.3, 1.4, 1.6}, RHS: 18.0},
			},
			HourlyBudgetCapUSD:      620.0,
			MaxPivots:               200,
			DegenerateWarnThreshold: 4,
		}
	}
}

type luBasis struct {
	m   int
	lu  []float64
	piv []int
}

func factorBasis(m int, cols [][]float64, basis []int) (*luBasis, error) {
	lu := make([]float64, m*m)
	piv := make([]int, m)
	for i := 0; i < m; i++ {
		piv[i] = i
		col := cols[basis[i]]
		for r := 0; r < m; r++ {
			lu[r*m+i] = col[r]
		}
	}

	for k := 0; k < m; k++ {
		bestRow := k
		bestAbs := math.Abs(lu[k*m+k])
		for r := k + 1; r < m; r++ {
			if v := math.Abs(lu[r*m+k]); v > bestAbs {
				bestAbs = v
				bestRow = r
			}
		}
		if bestAbs < 1e-13 {
			return nil, errors.New("singular basis matrix")
		}
		if bestRow != k {
			piv[k], piv[bestRow] = piv[bestRow], piv[k]
			for c := 0; c < m; c++ {
				lu[k*m+c], lu[bestRow*m+c] = lu[bestRow*m+c], lu[k*m+c]
			}
		}
		pivVal := lu[k*m+k]
		for r := k + 1; r < m; r++ {
			mult := lu[r*m+k] / pivVal
			lu[r*m+k] = mult
			for c := k + 1; c < m; c++ {
				lu[r*m+c] -= mult * lu[k*m+c]
			}
		}
	}
	return &luBasis{m: m, lu: lu, piv: piv}, nil
}

// solveForward solves B x = rhs via P B = L U => L U x = P rhs.
func (f *luBasis) solveForward(rhs []float64) []float64 {
	m := f.m
	x := make([]float64, m)
	for i := 0; i < m; i++ {
		x[i] = rhs[f.piv[i]]
	}
	for i := 0; i < m; i++ {
		sum := x[i]
		for j := 0; j < i; j++ {
			sum -= f.lu[i*m+j] * x[j]
		}
		x[i] = sum
	}
	for i := m - 1; i >= 0; i-- {
		sum := x[i]
		for j := i + 1; j < m; j++ {
			sum -= f.lu[i*m+j] * x[j]
		}
		x[i] = sum / f.lu[i*m+i]
	}
	return x
}

// solveTranspose solves B^T y = cB via U^T L^T P y = cB => let w = P y, U^T z = cB, L^T w = z, y[piv[i]] = w[i].
func (f *luBasis) solveTranspose(cB []float64) []float64 {
	m := f.m
	z := make([]float64, m)
	for i := 0; i < m; i++ {
		sum := cB[i]
		for j := 0; j < i; j++ {
			sum -= f.lu[j*m+i] * z[j]
		}
		z[i] = sum / f.lu[i*m+i]
	}
	w := make([]float64, m)
	for i := m - 1; i >= 0; i-- {
		sum := z[i]
		for j := i + 1; j < m; j++ {
			sum -= f.lu[j*m+i] * w[j]
		}
		w[i] = sum
	}
	y := make([]float64, m)
	for i := 0; i < m; i++ {
		y[f.piv[i]] = w[i]
	}
	return y
}

// CertifySimplexPlacement solves the LP via Dantzig Two-Phase Revised Simplex with Bland's anti-cycling rule.
func CertifySimplexPlacement(spec SimplexSpec) (*SimplexReport, error) {
	n := len(spec.Variables)
	if n == 0 {
		return nil, errors.New("simplex: at least one decision variable is required")
	}
	if len(spec.Constraints) == 0 {
		return nil, errors.New("simplex: at least one constraint is required")
	}
	maxPivots := spec.MaxPivots
	if maxPivots <= 0 {
		maxPivots = 300
	}
	degWarn := spec.DegenerateWarnThreshold
	if degWarn <= 0 {
		degWarn = 4
	}
	name := strings.TrimSpace(spec.PlacementName)
	if name == "" {
		name = "simplex-host-placement-v47"
	}

	type stdRow struct {
		coeffs []float64
		sense  string
		rhs    float64
	}
	var rows []stdRow
	for idx, con := range spec.Constraints {
		if len(con.RowCoeffs) != n {
			return nil, fmt.Errorf("simplex: constraint %d (%s) has %d coeffs, want %d", idx, con.Name, len(con.RowCoeffs), n)
		}
		s := strings.TrimSpace(con.Sense)
		if s != "<=" && s != ">=" && s != "=" {
			return nil, fmt.Errorf("simplex: invalid constraint sense %q", con.Sense)
		}
		rc := make([]float64, n)
		copy(rc, con.RowCoeffs)
		rhs := con.RHS
		if rhs < 0 {
			rhs = -rhs
			for j := range rc {
				rc[j] = -rc[j]
			}
			if s == "<=" {
				s = ">="
			} else if s == ">=" {
				s = "<="
			}
		}
		rows = append(rows, stdRow{coeffs: rc, sense: s, rhs: rhs})
	}
	for j, v := range spec.Variables {
		if !v.UnboundedUpper {
			if v.UpperBound < 0 {
				return nil, fmt.Errorf("simplex: negative upper bound on variable %s", v.Name)
			}
			rc := make([]float64, n)
			rc[j] = 1.0
			rows = append(rows, stdRow{coeffs: rc, sense: "<=", rhs: v.UpperBound})
		}
	}

	m := len(rows)
	var cols [][]float64
	// Structural columns 0..n-1
	for j := 0; j < n; j++ {
		col := make([]float64, m)
		for i := 0; i < m; i++ {
			col[i] = rows[i].coeffs[j]
		}
		cols = append(cols, col)
	}

	// Slack & surplus columns
	basis := make([]int, m)
	for i := range basis {
		basis[i] = -1
	}
	for i := 0; i < m; i++ {
		switch rows[i].sense {
		case "<=":
			col := make([]float64, m)
			col[i] = 1.0
			basis[i] = len(cols)
			cols = append(cols, col)
		case ">=":
			col := make([]float64, m)
			col[i] = -1.0
			cols = append(cols, col)
		}
	}

	nonArtCols := len(cols)
	// Artificial columns for ">=" and "=" rows
	for i := 0; i < m; i++ {
		if basis[i] < 0 {
			col := make([]float64, m)
			col[i] = 1.0
			basis[i] = len(cols)
			cols = append(cols, col)
		}
	}
	totalCols := len(cols)

	bStd := make([]float64, m)
	for i := 0; i < m; i++ {
		bStd[i] = rows[i].rhs
	}

	runPhase := func(cost []float64, allowedCols []bool, pivotBudget int) (pivots, degPivots int, status string, xFull, yDual, unbRay []float64, err error) {
		inBasis := make([]bool, totalCols)
		for _, bi := range basis {
			inBasis[bi] = true
		}

		for piv := 0; piv < pivotBudget; piv++ {
			fac, fErr := factorBasis(m, cols, basis)
			if fErr != nil {
				return pivots, degPivots, "NUMERICAL_ERROR", nil, nil, nil, fErr
			}
			xB := fac.solveForward(bStd)
			for i := range xB {
				if xB[i] < 0 && xB[i] > -1e-11 {
					xB[i] = 0
				}
			}
			cB := make([]float64, m)
			for i, bi := range basis {
				cB[i] = cost[bi]
			}
			y := fac.solveTranspose(cB)

			// Bland Rule 1: smallest column subscript j with negative reduced cost
			enterCol := -1
			for j := 0; j < totalCols; j++ {
				if !allowedCols[j] || inBasis[j] {
					continue
				}
				dot := 0.0
				col := cols[j]
				for i := 0; i < m; i++ {
					dot += y[i] * col[i]
				}
				rc := cost[j] - dot
				if rc < -1e-9 {
					enterCol = j
					break
				}
			}

			if enterCol < 0 {
				xOut := make([]float64, totalCols)
				for i, bi := range basis {
					xOut[bi] = xB[i]
				}
				return pivots, degPivots, "OPTIMAL", xOut, y, nil, nil
			}

			d := fac.solveForward(cols[enterCol])
			leavePos := -1
			bestTheta := math.Inf(1)
			for i := 0; i < m; i++ {
				if d[i] > 1e-10 {
					num := xB[i]
					if num < 0 {
						num = 0
					}
					theta := num / d[i]
					if leavePos < 0 || theta < bestTheta-1e-12 || (math.Abs(theta-bestTheta) <= 1e-12 && basis[i] < basis[leavePos]) {
						bestTheta = theta
						leavePos = i
					}
				}
			}

			if leavePos < 0 {
				// Unbounded ray r: r[enterCol]=1, r[basis[i]] = -d[i] >= 0
				ray := make([]float64, totalCols)
				ray[enterCol] = 1.0
				for i, bi := range basis {
					if -d[i] > 0 {
						ray[bi] = -d[i]
					}
				}
				xOut := make([]float64, totalCols)
				for i, bi := range basis {
					xOut[bi] = xB[i]
				}
				return pivots, degPivots, "UNBOUNDED", xOut, y, ray, nil
			}

			if bestTheta <= 1e-12 {
				degPivots++
			}
			inBasis[basis[leavePos]] = false
			basis[leavePos] = enterCol
			inBasis[enterCol] = true
			pivots++
		}
		return pivots, degPivots, "PIVOT_EXHAUSTED", nil, nil, nil, nil
	}

	// Phase I: minimize sum of artificial variables
	phase1Pivots := 0
	degTotal := 0
	phase1ArtSum := 0.0
	farkasVerified := false
	farkasDotB := 0.0

	if totalCols > nonArtCols {
		c1 := make([]float64, totalCols)
		allow1 := make([]bool, totalCols)
		for j := 0; j < totalCols; j++ {
			allow1[j] = true
			if j >= nonArtCols {
				c1[j] = 1.0
			}
		}
		p1, d1, st1, x1, y1, _, err := runPhase(c1, allow1, maxPivots)
		if err != nil {
			return nil, err
		}
		phase1Pivots = p1
		degTotal += d1
		if st1 != "OPTIMAL" {
			return buildInfeasibleOrUnboundedReport(spec, name, m, nonArtCols, phase1Pivots, 0, degTotal, degWarn, 1.0, st1, false, 0, false), nil
		}
		for j := nonArtCols; j < totalCols; j++ {
			phase1ArtSum += x1[j]
		}
		if phase1ArtSum > 1e-7 {
			// Verify Farkas witness f = -y1: A_nonArt^T f >= -1e-7 and b^T f = -phase1ArtSum < 0
			farkasOK := true
			for j := 0; j < nonArtCols; j++ {
				dot := 0.0
				for i := 0; i < m; i++ {
					dot += (-y1[i]) * cols[j][i]
				}
				if dot < -1e-7 {
					farkasOK = false
					break
				}
			}
			for i := 0; i < m; i++ {
				farkasDotB += (-y1[i]) * bStd[i]
			}
			if farkasDotB >= -1e-7 {
				farkasOK = false
			}
			farkasVerified = farkasOK
			return buildInfeasibleOrUnboundedReport(spec, name, m, nonArtCols, phase1Pivots, 0, degTotal, degWarn, phase1ArtSum, "INFEASIBLE", farkasVerified, farkasDotB, false), nil
		}

		// Drive out any artificial variables remaining in basis at zero level
		inB := make([]bool, totalCols)
		for _, bi := range basis {
			inB[bi] = true
		}
		for pos := 0; pos < m; pos++ {
			if basis[pos] >= nonArtCols {
				fac, fErr := factorBasis(m, cols, basis)
				if fErr != nil {
					break
				}
				for j := 0; j < nonArtCols; j++ {
					if inB[j] {
						continue
					}
					d := fac.solveForward(cols[j])
					if math.Abs(d[pos]) > 1e-9 {
						inB[basis[pos]] = false
						basis[pos] = j
						inB[j] = true
						phase1Pivots++
						break
					}
				}
			}
		}
	}

	// Phase II: minimize structural objective c^T x
	c2 := make([]float64, totalCols)
	allow2 := make([]bool, totalCols)
	for j := 0; j < nonArtCols; j++ {
		allow2[j] = true
	}
	for j := 0; j < n; j++ {
		c2[j] = spec.Variables[j].UnitCostUSD
	}
	// Keep any residual zero-level artificial variable pinned (disallowed from entering, zero cost)
	p2, d2, st2, x2, y2, unbRay, err := runPhase(c2, allow2, maxPivots)
	if err != nil {
		return nil, err
	}
	degTotal += d2

	if st2 == "UNBOUNDED" {
		// Verify extreme ray: A * ray == 0, ray >= 0, c^T ray < 0
		rayOK := len(unbRay) == totalCols
		if rayOK {
			maxRes := 0.0
			for i := 0; i < m; i++ {
				sum := 0.0
				for j := 0; j < nonArtCols; j++ {
					sum += cols[j][i] * unbRay[j]
				}
				if math.Abs(sum) > maxRes {
					maxRes = math.Abs(sum)
				}
			}
			cDotR := 0.0
			for j := 0; j < n; j++ {
				cDotR += c2[j] * unbRay[j]
			}
			rayOK = maxRes <= 1e-7 && cDotR < -1e-8
		}
		return buildInfeasibleOrUnboundedReport(spec, name, m, nonArtCols, phase1Pivots, p2, degTotal, degWarn, phase1ArtSum, "UNBOUNDED", false, 0, rayOK), nil
	}
	if st2 != "OPTIMAL" {
		return buildInfeasibleOrUnboundedReport(spec, name, m, nonArtCols, phase1Pivots, p2, degTotal, degWarn, phase1ArtSum, st2, false, 0, false), nil
	}

	// Audit primal feasibility, reduced costs, strong duality, and complementary slackness
	primalObj := 0.0
	for j := 0; j < n; j++ {
		primalObj += c2[j] * x2[j]
	}
	dualObj := 0.0
	for i := 0; i < m; i++ {
		dualObj += bStd[i] * y2[i]
	}
	dualityGap := math.Abs(primalObj - dualObj)

	maxPrimalViol := 0.0
	for i := 0; i < m; i++ {
		lhs := 0.0
		for j := 0; j < totalCols; j++ {
			lhs += cols[j][i] * x2[j]
		}
		if diff := math.Abs(lhs - bStd[i]); diff > maxPrimalViol {
			maxPrimalViol = diff
		}
	}
	for j := 0; j < nonArtCols; j++ {
		if x2[j] < -maxPrimalViol {
			maxPrimalViol = -x2[j]
		}
	}

	reducedCosts := make([]float64, nonArtCols)
	minRC := 0.0
	maxCS := 0.0
	for j := 0; j < nonArtCols; j++ {
		dot := 0.0
		for i := 0; i < m; i++ {
			dot += y2[i] * cols[j][i]
		}
		rc := c2[j] - dot
		reducedCosts[j] = rc
		if rc < minRC {
			minRC = rc
		}
		if cs := math.Abs(x2[j] * rc); cs > maxCS {
			maxCS = cs
		}
	}

	inFinalB := make([]bool, totalCols)
	for _, bi := range basis {
		inFinalB[bi] = true
	}

	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = math.Max(1.0, primalObj*1.25)
	}
	allocs := make([]SimplexVarAllocation, n)
	for j := 0; j < n; j++ {
		lineUSD := x2[j] * c2[j]
		barPct := int(math.Round((lineUSD / capUSD) * 100.0))
		if barPct < 0 {
			barPct = 0
		}
		if barPct > 100 {
			barPct = 100
		}
		allocs[j] = SimplexVarAllocation{
			VarIndex:           j,
			VarName:            spec.Variables[j].Name,
			OptimalUnits:       x2[j],
			UpperBound:         spec.Variables[j].UpperBound,
			UnitCostUSD:        c2[j],
			LineHourlyUSD:      lineUSD,
			ReducedCost:        reducedCosts[j],
			InFinalBasis:       inFinalB[j],
			ClampedSpendBarPct: barPct,
		}
	}

	primalOK := maxPrimalViol <= 1e-7
	dualOK := minRC >= -1e-7
	gapOK := dualityGap <= 1e-7 && maxCS <= 1e-7
	utilPct := (primalObj / capUSD) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_SIMPLEX_VERTEX_OPTIMAL"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !primalOK || !dualOK || !gapOK || primalObj > capUSD+1e-7:
		verdict = "VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED"
		gateSafe = false
		score = 26
		diag = fmt.Sprintf("Placement %s breached hourly cap ($%.2f > $%.2f/hr) or primal-dual tolerance (gap=%.2e).",
			name, primalObj, capUSD, dualityGap)
	case degTotal >= degWarn || utilPct >= 85.0:
		verdict = "WARN_BLAND_DEGENERACY_STALLS_ELEVATED"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Bland anti-cycling escaped %d degenerate zero-step pivots on %s (p*=$%.2f/$%.2f/hr, gap=%.2e).",
			degTotal, name, primalObj, capUSD, dualityGap)
	default:
		diag = fmt.Sprintf("Certified vertex optimum on %s: p*=d*=$%.2f/hr (<= $%.2f/hr), %d Bland pivots, gap=%.2e.",
			name, primalObj, capUSD, phase1Pivots+p2, dualityGap)
	}

	rep := &SimplexReport{
		PlacementName:                 name,
		Preset:                        spec.Preset,
		StructuralVarsCount:           n,
		StandardRowsCount:             m,
		StandardColsCount:             nonArtCols,
		Phase1Pivots:                  phase1Pivots,
		Phase2Pivots:                  p2,
		TotalBlandPivots:              phase1Pivots + p2,
		DegenerateZeroPivots:          degTotal,
		DegenerateWarnThreshold:       degWarn,
		Phase1ArtificialSum:           phase1ArtSum,
		PrimalObjectiveUSD:            primalObj,
		DualObjectiveUSD:              dualObj,
		HourlyBudgetCapUSD:            capUSD,
		StrongDualityGap:              dualityGap,
		MaxPrimalFeasibilityViolation: maxPrimalViol,
		MinReducedCost:                minRC,
		MaxComplementarySlacknessErr:  maxCS,
		FarkasWitnessDotB:             0,
		BudgetUtilizationPct:          utilPct,
		ClampedBudgetRingPct:          ringPct,
		Status:                        "OPTIMAL",
		PrimalFeasibleVerified:        primalOK,
		DualOptimalityVerified:        dualOK,
		ZeroDualityGapVerified:        gapOK,
		FarkasRayVerified:             false,
		UnboundedRayVerified:          false,
		BlandAntiCyclingActive:        true,
		AssuranceScorePct:             score,
		Diagnostic:                    diag,
		Allocations:                   allocs,
		Verdict:                       verdict,
		GateVertexSafe:                gateSafe,
	}
	rep.ProofDigestSHA256 = computeSimplexDigest(rep)
	rep.ProofID = "spx_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func buildInfeasibleOrUnboundedReport(
	spec SimplexSpec,
	name string,
	m, nonArtCols, p1, p2, degTotal, degWarn int,
	artSum float64,
	status string,
	farkasOK bool,
	farkasDotB float64,
	unbOK bool,
) *SimplexReport {
	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 500.0
	}
	allocs := make([]SimplexVarAllocation, len(spec.Variables))
	for j, v := range spec.Variables {
		allocs[j] = SimplexVarAllocation{
			VarIndex:           j,
			VarName:            v.Name,
			UpperBound:         v.UpperBound,
			UnitCostUSD:        v.UnitCostUSD,
			ClampedSpendBarPct: 0,
		}
	}
	diag := fmt.Sprintf("Simplex %s on %s: Phase-I W*=%.2f, Farkas ray verified=%v (b^T f=%.2f), unbounded ray=%v.",
		status, name, artSum, farkasOK, farkasDotB, unbOK)
	rep := &SimplexReport{
		PlacementName:           name,
		Preset:                  spec.Preset,
		StructuralVarsCount:     len(spec.Variables),
		StandardRowsCount:       m,
		StandardColsCount:       nonArtCols,
		Phase1Pivots:            p1,
		Phase2Pivots:            p2,
		TotalBlandPivots:        p1 + p2,
		DegenerateZeroPivots:    degTotal,
		DegenerateWarnThreshold: degWarn,
		Phase1ArtificialSum:     artSum,
		HourlyBudgetCapUSD:      capUSD,
		FarkasWitnessDotB:       farkasDotB,
		BudgetUtilizationPct:    100.0,
		ClampedBudgetRingPct:    100,
		Status:                  status,
		FarkasRayVerified:       farkasOK,
		UnboundedRayVerified:    unbOK,
		BlandAntiCyclingActive:  true,
		AssuranceScorePct:       22,
		Diagnostic:              diag,
		Allocations:             allocs,
		Verdict:                 "VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED",
		GateVertexSafe:          false,
	}
	rep.ProofDigestSHA256 = computeSimplexDigest(rep)
	rep.ProofID = "spx_" + rep.ProofDigestSHA256[:12]
	return rep
}

func computeSimplexDigest(r *SimplexReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|status=%s|verdict=%s|p1=%d|p2=%d|deg=%d|pObj=%.8f|dObj=%.8f|gap=%.8e|farkas=%v|unb=%v|",
		r.PlacementName, r.Preset, r.Status, r.Verdict, r.Phase1Pivots, r.Phase2Pivots, r.DegenerateZeroPivots,
		r.PrimalObjectiveUSD, r.DualObjectiveUSD, r.StrongDualityGap, r.FarkasRayVerified, r.UnboundedRayVerified)
	for _, a := range r.Allocations {
		fmt.Fprintf(&b, "%s:%.8f:%.8f|", a.VarName, a.OptimalUnits, a.ReducedCost)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
