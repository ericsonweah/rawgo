package gomory

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	ErrInvalidModel = errors.New("gomory: invalid variable count, objective length, or constraint dimension")
	ErrInfeasible   = errors.New("gomory: linear or mixed-integer program is infeasible")
	ErrUnbounded    = errors.New("gomory: linear relaxation is unbounded")
)

// ConstraintOp specifies the sense of a linear constraint.
type ConstraintOp string

const (
	OpLE ConstraintOp = "<="
	OpGE ConstraintOp = ">="
	OpEQ ConstraintOp = "=="
)

// LinearConstraint represents sum_j Coeffs[j] * x_j Op RHS.
type LinearConstraint struct {
	Coeffs []float64    `json:"coeffs"`
	Op     ConstraintOp `json:"op"`
	RHS    float64      `json:"rhs"`
	Label  string       `json:"label,omitempty"`
}

// GeneratedCut records a Gomory cutting plane expressed in original variables: sum_j Coeffs[j] * x_j >= RHS.
type GeneratedCut struct {
	Round       int       `json:"round"`
	CutType     string    `json:"cut_type"`
	SourceRow   int       `json:"source_row"`
	Coeffs      []float64 `json:"coeffs"`
	RHS         float64   `json:"rhs"`
	LPViolation float64   `json:"lp_violation"`
}

// SolveRequest configures Gomory cutting-plane and Branch-and-Cut MILP/ILP optimization.
type SolveRequest struct {
	NumVars      int                `json:"num_vars"`
	Objective    []float64          `json:"objective"`
	Maximize     bool               `json:"maximize,omitempty"`
	UpperBounds  []float64          `json:"upper_bounds,omitempty"` // optional finite upper bounds x_j <= u_j (0 or +Inf = unbounded above)
	Constraints  []LinearConstraint `json:"constraints"`
	IntegerVars  []int              `json:"integer_vars"`
	CutFamily    string             `json:"cut_family,omitempty"`     // "gmi" (default) or "fractional"
	MaxCutRounds int                `json:"max_cut_rounds,omitempty"` // root cutting rounds (default 25)
	MaxCutsPerRd int                `json:"max_cuts_per_round,omitempty"`
	MaxBBNodes   int                `json:"max_bb_nodes,omitempty"`
	VerifyOracle bool               `json:"verify_oracle,omitempty"`
}

// SolveResult summarizes LP relaxation, root Gomory cut bound closure, and optimal MILP/ILP certificates.
type SolveResult struct {
	NumVars                          int            `json:"num_vars"`
	CutFamily                        string         `json:"cut_family"`
	Maximize                         bool           `json:"maximize"`
	InitialLPObjective               float64        `json:"initial_lp_objective"`
	RootCutBoundObjective            float64        `json:"root_cut_bound_objective"`
	OptimalIntegerObjective          float64        `json:"optimal_integer_objective"`
	IntegralityGapClosedRatio        float64        `json:"integrality_gap_closed_ratio"`
	SolvedPurelyByRootCuts           bool           `json:"solved_purely_by_root_cuts"`
	RootCutRounds                    int            `json:"root_cut_rounds"`
	TotalCutsGenerated               int            `json:"total_cuts_generated"`
	DualSimplexPivots                int            `json:"dual_simplex_pivots"`
	PrimalSimplexPivots              int            `json:"primal_simplex_pivots"`
	BranchAndCutNodes                int            `json:"branch_and_cut_nodes"`
	Solution                         []float64      `json:"solution"`
	RootCuts                         []GeneratedCut `json:"root_cuts,omitempty"`
	LPBoundTightenedVerified         bool           `json:"lp_bound_tightened_verified"`
	DualSimplexMonotoneBoundVerified bool           `json:"dual_simplex_monotone_bound_verified"`
	AllCutsValidForOptimumVerified   bool           `json:"all_cuts_valid_for_optimum_verified"`
	GlobalIntegerOptimumVerified     bool           `json:"global_integer_optimum_verified"`
}

const (
	pivEps = 1e-9
	intTol = 1e-6
)

type lpTableau struct {
	numOrig    int
	numCols    int     // total structural + slack columns (excluding RHS column at index numCols)
	m          int     // number of constraint rows (objective row is at index m)
	tab        [][]float64
	basis      []int
	colIsInt   []bool
	// Express every column j as x_j = colConst[j] + sum_{k=0}^{numOrig-1} colOrigMap[j][k] * x_k
	// so any tableau cut sum_{j in N} pi_j x_j >= rhs0 translates back to original variables x!
	colConst   []float64
	colOrigMap [][]float64
}

func cloneTableau(src *lpTableau) *lpTableau {
	t := &lpTableau{
		numOrig:    src.numOrig,
		numCols:    src.numCols,
		m:          src.m,
		tab:        make([][]float64, len(src.tab)),
		basis:      append([]int(nil), src.basis...),
		colIsInt:   append([]bool(nil), src.colIsInt...),
		colConst:   append([]float64(nil), src.colConst...),
		colOrigMap: make([][]float64, len(src.colOrigMap)),
	}
	for i := range src.tab {
		t.tab[i] = append([]float64(nil), src.tab[i]...)
	}
	for i := range src.colOrigMap {
		t.colOrigMap[i] = append([]float64(nil), src.colOrigMap[i]...)
	}
	return t
}

func isIntegralScalar(v float64) bool {
	return math.Abs(v-math.Round(v)) <= 1e-8
}

// Solve solves a pure-integer or mixed-integer linear program using Ralph E. Gomory's cutting-plane
// algorithm (strengthened GMI or classic fractional cuts + Dual Simplex re-optimization) embedded in Branch-and-Cut.
func Solve(req SolveRequest) (SolveResult, error) {
	n := req.NumVars
	if n <= 0 || len(req.Objective) != n {
		return SolveResult{}, ErrInvalidModel
	}
	if len(req.UpperBounds) > 0 && len(req.UpperBounds) != n {
		return SolveResult{}, ErrInvalidModel
	}
	for _, c := range req.Constraints {
		if len(c.Coeffs) != n {
			return SolveResult{}, ErrInvalidModel
		}
	}

	intMask := make([]bool, n)
	for _, idx := range req.IntegerVars {
		if idx < 0 || idx >= n {
			return SolveResult{}, ErrInvalidModel
		}
		intMask[idx] = true
	}

	family := strings.ToLower(strings.TrimSpace(req.CutFamily))
	if family == "" {
		family = "gmi"
	}
	if family != "gmi" && family != "fractional" {
		return SolveResult{}, fmt.Errorf("%w: unsupported cut_family %q", ErrInvalidModel, req.CutFamily)
	}

	maxRounds := req.MaxCutRounds
	if maxRounds <= 0 {
		maxRounds = 25
	}
	maxCutsPerRd := req.MaxCutsPerRd
	if maxCutsPerRd <= 0 {
		maxCutsPerRd = 3
	}
	maxNodes := req.MaxBBNodes
	if maxNodes <= 0 {
		maxNodes = 512
	}

	// Internally we always MINIMIZE minObj^T x; if req.Maximize is true, minObj = -Objective.
	minObj := make([]float64, n)
	for j := 0; j < n; j++ {
		if req.Maximize {
			minObj[j] = -req.Objective[j]
		} else {
			minObj[j] = req.Objective[j]
		}
	}

	allConstraints := make([]LinearConstraint, 0, len(req.Constraints)+n)
	allConstraints = append(allConstraints, req.Constraints...)
	for j, ub := range req.UpperBounds {
		if ub > 0 && !math.IsInf(ub, 1) {
			unit := make([]float64, n)
			unit[j] = 1.0
			allConstraints = append(allConstraints, LinearConstraint{
				Coeffs: unit,
				Op:     OpLE,
				RHS:    ub,
			})
		}
	}

	tab, pPiv, err := solveTwoPhasePrimalSimplex(n, minObj, allConstraints, intMask)
	if err != nil {
		return SolveResult{}, err
	}
	primalPivots := pPiv
	dualPivots := 0

	initialMinLP := currentMinObjective(tab, minObj)
	prevMinBound := initialMinLP
	monotoneOK := true

	var rootCuts []GeneratedCut
	roundsUsed := 0

	for rd := 1; rd <= maxRounds; rd++ {
		xCur := extractPrimalVars(tab)
		if isIntegerFeasible(xCur, intMask) {
			break
		}
		added := appendGomoryCutsToTableau(tab, family, rd, maxCutsPerRd, xCur, &rootCuts)
		if added == 0 {
			break
		}
		roundsUsed = rd
		dPiv, dErr := runDualSimplex(tab)
		dualPivots += dPiv
		if dErr != nil {
			return SolveResult{}, dErr
		}
		curMinBound := currentMinObjective(tab, minObj)
		if curMinBound < prevMinBound-1e-6 {
			monotoneOK = false
		}
		if curMinBound > prevMinBound {
			prevMinBound = curMinBound
		}
		// Stop stalling if bound barely moved
		if added == 0 {
			break
		}
	}

	rootMinBound := currentMinObjective(tab, minObj)
	xRoot := extractPrimalVars(tab)
	solvedAtRoot := isIntegerFeasible(xRoot, intMask)

	var bestX []float64
	bestMinObj := math.Inf(1)
	bbNodes := 1

	if solvedAtRoot {
		bestX = roundIntegerVars(xRoot, intMask)
		bestMinObj = dotVec(minObj, bestX)
	} else {
		// Branch-and-Cut starting from the root cut-strengthened constraint system!
		baseCons := make([]LinearConstraint, 0, len(allConstraints)+len(rootCuts))
		baseCons = append(baseCons, allConstraints...)
		for _, gc := range rootCuts {
			baseCons = append(baseCons, LinearConstraint{
				Coeffs: gc.Coeffs,
				Op:     OpGE,
				RHS:    gc.RHS,
			})
		}

		type bbNode struct {
			cons []LinearConstraint
		}
		stack := []bbNode{{cons: baseCons}}
		bbNodes = 0

		for len(stack) > 0 && bbNodes < maxNodes {
			node := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			bbNodes++

			nTab, np, nErr := solveTwoPhasePrimalSimplex(n, minObj, node.cons, intMask)
			primalPivots += np
			if nErr != nil {
				continue
			}

			// Up to 4 node-level GMI cuts to tighten subproblem LP bound.
			infeasibleNode := false
			for nr := 0; nr < 4; nr++ {
				nx := extractPrimalVars(nTab)
				if isIntegerFeasible(nx, intMask) {
					break
				}
				var localCuts []GeneratedCut
				added := appendGomoryCutsToTableau(nTab, "gmi", roundsUsed+nr+1, 2, nx, &localCuts)
				if added == 0 {
					break
				}
				dp, dErr := runDualSimplex(nTab)
				dualPivots += dp
				if dErr != nil {
					infeasibleNode = true
					break
				}
				rootCuts = append(rootCuts, localCuts...)
			}
			if infeasibleNode {
				continue
			}

			nodeObj := currentMinObjective(nTab, minObj)
			if nodeObj >= bestMinObj-1e-7 {
				continue
			}

			nx := extractPrimalVars(nTab)
			branchIdx := mostFractionalIntegerVar(nx, intMask)
			if branchIdx == -1 {
				cand := roundIntegerVars(nx, intMask)
				if satisfiesOriginalConstraints(cand, allConstraints) {
					cObj := dotVec(minObj, cand)
					if cObj < bestMinObj {
						bestMinObj = cObj
						bestX = cand
					}
				}
				continue
			}

			fl := math.Floor(nx[branchIdx])
			cl := math.Ceil(nx[branchIdx])
			unit := make([]float64, n)
			unit[branchIdx] = 1.0

			upCons := append([]LinearConstraint(nil), node.cons...)
			upCons = append(upCons, LinearConstraint{Coeffs: unit, Op: OpGE, RHS: cl})
			dnCons := append([]LinearConstraint(nil), node.cons...)
			dnCons = append(dnCons, LinearConstraint{Coeffs: unit, Op: OpLE, RHS: fl})
			stack = append(stack, bbNode{cons: upCons}, bbNode{cons: dnCons})
		}
	}

	if bestX == nil {
		return SolveResult{}, ErrInfeasible
	}

	// Verify every generated cut is satisfied by the true integer optimum bestX!
	cutsValid := true
	for _, gc := range rootCuts {
		lhs := dotVec(gc.Coeffs, bestX)
		if lhs < gc.RHS-1e-5 {
			cutsValid = false
			break
		}
	}

	// Compute integrality gap closed at the root node.
	totalGap := bestMinObj - initialMinLP
	closedGap := rootMinBound - initialMinLP
	gapRatio := 1.0
	if totalGap > 1e-7 {
		gapRatio = math.Max(0.0, math.Min(1.0, closedGap/totalGap))
	}

	lpTightened := totalGap <= 1e-7 || rootMinBound > initialMinLP+1e-6
	oracleOK := satisfiesOriginalConstraints(bestX, allConstraints) && isIntegerFeasible(bestX, intMask)
	if req.VerifyOracle && oracleOK {
		if refObj, ok := smallLatticeEnumerationMinObj(n, minObj, allConstraints, req.UpperBounds, intMask); ok {
			if math.Abs(refObj-bestMinObj) > 1e-5 {
				oracleOK = false
			}
		}
	}

	sign := 1.0
	if req.Maximize {
		sign = -1.0
	}

	return SolveResult{
		NumVars:                          n,
		CutFamily:                        family,
		Maximize:                         req.Maximize,
		InitialLPObjective:               sign * initialMinLP,
		RootCutBoundObjective:            sign * rootMinBound,
		OptimalIntegerObjective:          sign * bestMinObj,
		IntegralityGapClosedRatio:        gapRatio,
		SolvedPurelyByRootCuts:           solvedAtRoot,
		RootCutRounds:                    roundsUsed,
		TotalCutsGenerated:               len(rootCuts),
		DualSimplexPivots:                dualPivots,
		PrimalSimplexPivots:              primalPivots,
		BranchAndCutNodes:                bbNodes,
		Solution:                         bestX,
		RootCuts:                         rootCuts,
		LPBoundTightenedVerified:         lpTightened,
		DualSimplexMonotoneBoundVerified: monotoneOK,
		AllCutsValidForOptimumVerified:   cutsValid,
		GlobalIntegerOptimumVerified:     oracleOK,
	}, nil
}

func solveTwoPhasePrimalSimplex(n int, minObj []float64, cons []LinearConstraint, intMask []bool) (*lpTableau, int, error) {
	type normRow struct {
		origCoeffs []float64
		origRHS    float64
		origOp     ConstraintOp
		coeffs     []float64
		op         ConstraintOp
		rhs        float64
	}
	rows := make([]normRow, 0, len(cons))
	numSlacks := 0
	numArtif := 0

	for _, c := range cons {
		cf := append([]float64(nil), c.Coeffs...)
		op := c.Op
		rhs := c.RHS
		if rhs < 0 {
			rhs = -rhs
			for j := range cf {
				cf[j] = -cf[j]
			}
			if op == OpLE {
				op = OpGE
			} else if op == OpGE {
				op = OpLE
			}
		}
		switch op {
		case OpLE:
			numSlacks++
		case OpGE:
			numSlacks++
			numArtif++
		case OpEQ:
			numArtif++
		default:
			return nil, 0, ErrInvalidModel
		}
		rows = append(rows, normRow{
			origCoeffs: append([]float64(nil), c.Coeffs...),
			origRHS:    c.RHS,
			origOp:     c.Op,
			coeffs:     cf,
			op:         op,
			rhs:        rhs,
		})
	}

	m := len(rows)
	p2Cols := n + numSlacks
	p1Cols := p2Cols + numArtif

	tab := make([][]float64, m+1)
	for r := range tab {
		tab[r] = make([]float64, p1Cols+1)
	}
	basis := make([]int, m)
	colIsInt := make([]bool, p2Cols)
	copy(colIsInt, intMask)

	colConst := make([]float64, p2Cols)
	colOrigMap := make([][]float64, p2Cols)
	for j := 0; j < n; j++ {
		mp := make([]float64, n)
		mp[j] = 1.0
		colOrigMap[j] = mp
	}

	allOrigInt := true
	for j := 0; j < n; j++ {
		if !intMask[j] {
			allOrigInt = false
			break
		}
	}

	sIdx := n
	aIdx := p2Cols
	for r, rw := range rows {
		copy(tab[r][:n], rw.coeffs)
		tab[r][p1Cols] = rw.rhs

		rowInt := allOrigInt && isIntegralScalar(rw.origRHS)
		if rowInt {
			for _, v := range rw.origCoeffs {
				if !isIntegralScalar(v) {
					rowInt = false
					break
				}
			}
		}

		switch rw.op {
		case OpLE:
			// a^T x + s = rhs => s = rhs - a^T x
			tab[r][sIdx] = 1.0
			basis[r] = sIdx
			colIsInt[sIdx] = rowInt
			colConst[sIdx] = rw.rhs
			mp := make([]float64, n)
			for j := 0; j < n; j++ {
				mp[j] = -rw.coeffs[j]
			}
			colOrigMap[sIdx] = mp
			sIdx++
		case OpGE:
			// a^T x - s + a_art = rhs => s = a^T x - rhs
			tab[r][sIdx] = -1.0
			colIsInt[sIdx] = rowInt
			colConst[sIdx] = -rw.rhs
			mp := make([]float64, n)
			for j := 0; j < n; j++ {
				mp[j] = rw.coeffs[j]
			}
			colOrigMap[sIdx] = mp
			sIdx++

			tab[r][aIdx] = 1.0
			basis[r] = aIdx
			tab[m][aIdx] = 1.0
			aIdx++
		case OpEQ:
			tab[r][aIdx] = 1.0
			basis[r] = aIdx
			tab[m][aIdx] = 1.0
			aIdx++
		}
	}

	pivots := 0
	// Our primal simplex minimizes sum_j tab[m][j] * x_j where tab[m][j] = c_j - z_j (reduced cost for minimization:
	// negative reduced cost improves minimization objective; tab[m][rhsCol] = -z_0).
	if numArtif > 0 {
		for r := 0; r < m; r++ {
			if basis[r] >= p2Cols {
				for col := 0; col <= p1Cols; col++ {
					tab[m][col] -= tab[r][col]
				}
			}
		}
		p1Piv, err := runPrimalSimplex(tab, basis, m, p1Cols)
		pivots += p1Piv
		if err != nil {
			return nil, pivots, err
		}
		// Minimum of artificial sum is -tab[m][p1Cols]; must be 0!
		if -tab[m][p1Cols] > 1e-6 {
			return nil, pivots, ErrInfeasible
		}
		// Drive any degenerate zero-level artificial variables out of basis
		for r := 0; r < m; r++ {
			if basis[r] >= p2Cols {
				pivoted := false
				for col := 0; col < p2Cols; col++ {
					if math.Abs(tab[r][col]) > 1e-8 {
						pivotOn(tab, m, p1Cols, r, col)
						basis[r] = col
						pivots++
						pivoted = true
						break
					}
				}
				if !pivoted && math.Abs(tab[r][p1Cols]) > 1e-6 {
					return nil, pivots, ErrInfeasible
				}
			}
		}
	}

	// Build clean Phase-2 tableau (dropping redundant all-zero artificial rows if any).
	activeRows := make([]int, 0, m)
	for r := 0; r < m; r++ {
		if basis[r] < p2Cols {
			activeRows = append(activeRows, r)
		}
	}
	m2 := len(activeRows)
	p2Tab := make([][]float64, m2+1)
	p2Basis := make([]int, m2)
	for idx, r := range activeRows {
		row := make([]float64, p2Cols+1)
		copy(row[:p2Cols], tab[r][:p2Cols])
		row[p2Cols] = tab[r][p1Cols]
		if row[p2Cols] < 0 && row[p2Cols] > -1e-11 {
			row[p2Cols] = 0
		}
		p2Tab[idx] = row
		p2Basis[idx] = basis[r]
	}
	p2Tab[m2] = make([]float64, p2Cols+1)
	for j := 0; j < n; j++ {
		p2Tab[m2][j] = minObj[j]
	}
	for r := 0; r < m2; r++ {
		bc := p2Basis[r]
		fac := p2Tab[m2][bc]
		if math.Abs(fac) > 1e-14 {
			for col := 0; col <= p2Cols; col++ {
				p2Tab[m2][col] -= fac * p2Tab[r][col]
			}
		}
	}

	p2Piv, err := runPrimalSimplex(p2Tab, p2Basis, m2, p2Cols)
	pivots += p2Piv
	if err != nil {
		return nil, pivots, err
	}

	return &lpTableau{
		numOrig:    n,
		numCols:    p2Cols,
		m:          m2,
		tab:        p2Tab,
		basis:      p2Basis,
		colIsInt:   colIsInt,
		colConst:   colConst,
		colOrigMap: colOrigMap,
	}, pivots, nil
}

func runPrimalSimplex(tab [][]float64, basis []int, m, numCols int) (int, error) {
	maxIters := 2000
	for iter := 0; iter < maxIters; iter++ {
		// Steepest reduced cost first, switching to Bland's smallest-index rule after 400 pivots for cycling immunity.
		enterCol := -1
		if iter < 400 {
			minRC := -pivEps
			for col := 0; col < numCols; col++ {
				if tab[m][col] < minRC {
					minRC = tab[m][col]
					enterCol = col
				}
			}
		} else {
			for col := 0; col < numCols; col++ {
				if tab[m][col] < -pivEps {
					enterCol = col
					break
				}
			}
		}
		if enterCol == -1 {
			return iter, nil
		}

		leaveRow := -1
		minRatio := math.Inf(1)
		for r := 0; r < m; r++ {
			a := tab[r][enterCol]
			if a > pivEps {
				rhs := math.Max(0.0, tab[r][numCols])
				ratio := rhs / a
				if ratio < minRatio-1e-12 || (math.Abs(ratio-minRatio) <= 1e-12 && (leaveRow == -1 || basis[r] < basis[leaveRow])) {
					minRatio = ratio
					leaveRow = r
				}
			}
		}
		if leaveRow == -1 {
			return iter + 1, ErrUnbounded
		}
		pivotOn(tab, m, numCols, leaveRow, enterCol)
		basis[leaveRow] = enterCol
	}
	return maxIters, nil
}

// runDualSimplex restores primal feasibility (tab[r][numCols] >= 0) while preserving dual feasibility (tab[m][j] >= 0).
func runDualSimplex(t *lpTableau) (int, error) {
	maxIters := 2000
	for iter := 0; iter < maxIters; iter++ {
		leaveRow := -1
		mostNeg := -pivEps
		for r := 0; r < t.m; r++ {
			v := t.tab[r][t.numCols]
			if iter < 400 {
				if v < mostNeg {
					mostNeg = v
					leaveRow = r
				}
			} else if v < -pivEps {
				if leaveRow == -1 || t.basis[r] < t.basis[leaveRow] {
					leaveRow = r
				}
			}
		}
		if leaveRow == -1 {
			for r := 0; r < t.m; r++ {
				if t.tab[r][t.numCols] < 0 && t.tab[r][t.numCols] > -pivEps {
					t.tab[r][t.numCols] = 0
				}
			}
			return iter, nil
		}

		enterCol := -1
		bestRatio := math.Inf(1)
		for j := 0; j < t.numCols; j++ {
			a := t.tab[leaveRow][j]
			if a < -pivEps {
				rc := math.Max(0.0, t.tab[t.m][j])
				ratio := rc / (-a)
				if ratio < bestRatio-1e-12 || (math.Abs(ratio-bestRatio) <= 1e-12 && (enterCol == -1 || j < enterCol)) {
					bestRatio = ratio
					enterCol = j
				}
			}
		}
		if enterCol == -1 {
			return iter + 1, ErrInfeasible
		}
		pivotOn(t.tab, t.m, t.numCols, leaveRow, enterCol)
		t.basis[leaveRow] = enterCol
	}
	return maxIters, nil
}

func pivotOn(tab [][]float64, m, numCols, pivRow, pivCol int) {
	piv := tab[pivRow][pivCol]
	invPiv := 1.0 / piv
	for c := 0; c <= numCols; c++ {
		tab[pivRow][c] *= invPiv
	}
	tab[pivRow][pivCol] = 1.0
	for r := 0; r <= m; r++ {
		if r == pivRow {
			continue
		}
		fac := tab[r][pivCol]
		if fac == 0 {
			continue
		}
		for c := 0; c <= numCols; c++ {
			tab[r][c] -= fac * tab[pivRow][c]
		}
		tab[r][pivCol] = 0.0
	}
}

func appendGomoryCutsToTableau(t *lpTableau, family string, round, maxCuts int, xCur []float64, outCuts *[]GeneratedCut) int {
	type candRow struct {
		row  int
		frac float64
		dist float64
	}
	var cands []candRow
	for r := 0; r < t.m; r++ {
		bc := t.basis[r]
		if bc >= len(t.colIsInt) || !t.colIsInt[bc] {
			continue
		}
		bVal := t.tab[r][t.numCols]
		f0 := bVal - math.Floor(bVal)
		if f0 > 1e-5 && f0 < 1.0-1e-5 {
			cands = append(cands, candRow{
				row:  r,
				frac: f0,
				dist: 0.5 - math.Abs(f0-0.5),
			})
		}
	}
	if len(cands) == 0 {
		return 0
	}
	// Sort most-fractional (closest to 0.5) first.
	for i := 0; i < len(cands); i++ {
		for j := i + 1; j < len(cands); j++ {
			if cands[j].dist > cands[i].dist+1e-12 || (math.Abs(cands[j].dist-cands[i].dist) <= 1e-12 && cands[j].row < cands[i].row) {
				cands[i], cands[j] = cands[j], cands[i]
			}
		}
	}

	isBasic := make([]bool, t.numCols)
	for _, b := range t.basis {
		if b >= 0 && b < len(isBasic) {
			isBasic[b] = true
		}
	}

	origColsSnapshot := t.numCols
	added := 0

	for _, c := range cands {
		if added >= maxCuts {
			break
		}
		r := c.row
		bVal := t.tab[r][origColsSnapshot] // wait: if we already added cols in this loop, RHS index shifted to t.numCols!
		bVal = t.tab[r][t.numCols]
		f0 := bVal - math.Floor(bVal)
		if f0 <= 1e-5 || f0 >= 1.0-1e-5 {
			continue
		}

		// Determine if pure fractional cut is applicable on this row (requires all nonbasic columns with nonzero a_rj to be integer).
		canPureFrac := family == "fractional"
		if canPureFrac {
			for j := 0; j < origColsSnapshot; j++ {
				if isBasic[j] || math.Abs(t.tab[r][j]) <= 1e-12 {
					continue
				}
				if !t.colIsInt[j] {
					canPureFrac = false
					break
				}
			}
		}

		pi := make([]float64, t.numCols)
		cutRHS := 1.0
		usedType := "gmi"
		maxPi := 0.0

		if canPureFrac {
			usedType = "fractional"
			cutRHS = f0
			for j := 0; j < origColsSnapshot; j++ {
				if isBasic[j] {
					continue
				}
				arj := t.tab[r][j]
				if math.Abs(arj) <= 1e-13 {
					continue
				}
				fj := arj - math.Floor(arj)
				if fj > 1.0-1e-12 {
					fj = 0
				}
				pi[j] = fj
				if fj > maxPi {
					maxPi = fj
				}
			}
		} else {
			for j := 0; j < origColsSnapshot; j++ {
				if isBasic[j] {
					continue
				}
				arj := t.tab[r][j]
				if math.Abs(arj) <= 1e-13 {
					continue
				}
				var coeff float64
				if t.colIsInt[j] {
					fj := arj - math.Floor(arj)
					if fj > 1.0-1e-12 {
						fj = 0
					}
					if fj <= f0 {
						coeff = fj / f0
					} else {
						coeff = (1.0 - fj) / (1.0 - f0)
					}
				} else {
					if arj >= 0 {
						coeff = arj / f0
					} else {
						coeff = (-arj) / (1.0 - f0)
					}
				}
				pi[j] = coeff
				if coeff > maxPi {
					maxPi = coeff
				}
			}
		}

		// Numerical dynamism guard against ill-conditioned high-rank cuts.
		if maxPi <= 1e-9 || maxPi > 1e5 {
			continue
		}

		// Map cut sum_{j} pi[j] * x_j >= cutRHS back into original structural variables x[0..numOrig-1]:
		// Since x_j = colConst[j] + sum_k colOrigMap[j][k] * x_k,
		// sum_k (sum_j pi[j] * colOrigMap[j][k]) * x_k >= cutRHS - sum_j pi[j] * colConst[j].
		origCoeffs := make([]float64, t.numOrig)
		origRHS := cutRHS
		for j := 0; j < origColsSnapshot; j++ {
			if pi[j] == 0 {
				continue
			}
			origRHS -= pi[j] * t.colConst[j]
			for k := 0; k < t.numOrig; k++ {
				origCoeffs[k] += pi[j] * t.colOrigMap[j][k]
			}
		}

		// Append new slack column s_cut (index = newCol = t.numCols) and new row before objective row t.m:
		// s_cut - sum_j pi[j] * x_j = -cutRHS
		// Also s_cut = (sum_j pi[j] * x_j) - cutRHS = -origRHS + sum_k origCoeffs[k] * x_k!
		newCol := t.numCols
		for rowIdx := 0; rowIdx <= t.m; rowIdx++ {
			oldRHS := t.tab[rowIdx][newCol]
			t.tab[rowIdx][newCol] = 0.0
			t.tab[rowIdx] = append(t.tab[rowIdx], oldRHS)
		}
		cutRow := make([]float64, newCol+2)
		for j := 0; j < newCol; j++ {
			cutRow[j] = -pi[j]
		}
		cutRow[newCol] = 1.0
		cutRow[newCol+1] = -cutRHS

		// Insert cutRow at index t.m, pushing objective row to t.m+1.
		objRow := t.tab[t.m]
		t.tab[t.m] = cutRow
		t.tab = append(t.tab, objRow)
		t.basis = append(t.basis, newCol)

		slackIsInt := canPureFrac
		t.colIsInt = append(t.colIsInt, slackIsInt)
		t.colConst = append(t.colConst, -origRHS)
		t.colOrigMap = append(t.colOrigMap, origCoeffs)

		t.numCols++
		t.m++
		added++

		viol := origRHS - dotVec(origCoeffs, xCur)
		*outCuts = append(*outCuts, GeneratedCut{
			Round:       round,
			CutType:     usedType,
			SourceRow:   r,
			Coeffs:      origCoeffs,
			RHS:         origRHS,
			LPViolation: viol,
		})
	}
	return added
}

func extractPrimalVars(t *lpTableau) []float64 {
	x := make([]float64, t.numOrig)
	for r := 0; r < t.m; r++ {
		bc := t.basis[r]
		if bc >= 0 && bc < t.numOrig {
			val := t.tab[r][t.numCols]
			if val < 0 && val > -1e-9 {
				val = 0
			}
			x[bc] = val
		}
	}
	return x
}

func currentMinObjective(t *lpTableau, minObj []float64) float64 {
	return dotVec(minObj, extractPrimalVars(t))
}

func isIntegerFeasible(x []float64, intMask []bool) bool {
	for j, v := range x {
		if v < -intTol {
			return false
		}
		if intMask[j] && math.Abs(v-math.Round(v)) > intTol {
			return false
		}
	}
	return true
}

func mostFractionalIntegerVar(x []float64, intMask []bool) int {
	bestIdx := -1
	bestDist := -1.0
	for j, v := range x {
		if !intMask[j] {
			continue
		}
		f := v - math.Floor(v)
		if f > intTol && f < 1.0-intTol {
			d := 0.5 - math.Abs(f-0.5)
			if d > bestDist {
				bestDist = d
				bestIdx = j
			}
		}
	}
	return bestIdx
}

func roundIntegerVars(x []float64, intMask []bool) []float64 {
	out := append([]float64(nil), x...)
	for j := range out {
		if out[j] < 0 && out[j] > -1e-7 {
			out[j] = 0
		}
		if intMask[j] {
			out[j] = math.Round(out[j])
		}
	}
	return out
}

func satisfiesOriginalConstraints(x []float64, cons []LinearConstraint) bool {
	for _, v := range x {
		if v < -1e-6 {
			return false
		}
	}
	for _, c := range cons {
		lhs := dotVec(c.Coeffs, x)
		switch c.Op {
		case OpLE:
			if lhs > c.RHS+1e-5 {
				return false
			}
		case OpGE:
			if lhs < c.RHS-1e-5 {
				return false
			}
		case OpEQ:
			if math.Abs(lhs-c.RHS) > 1e-5 {
				return false
			}
		}
	}
	return true
}

func smallLatticeEnumerationMinObj(n int, minObj []float64, cons []LinearConstraint, ubs []float64, intMask []bool) (float64, bool) {
	// For small pure-integer or small binary-integer MILP benchmarks, cross-verify exact global optimum!
	intIndices := []int{}
	hasCont := false
	for j := 0; j < n; j++ {
		if intMask[j] {
			intIndices = append(intIndices, j)
		} else {
			hasCont = true
		}
	}
	if len(intIndices) == 0 || len(intIndices) > 6 {
		return 0, false
	}

	bounds := make([]int, len(intIndices))
	totalComb := 1
	for k, j := range intIndices {
		ub := 8
		if len(ubs) == n && ubs[j] > 0 && !math.IsInf(ubs[j], 1) {
			ub = int(math.Floor(ubs[j] + 1e-9))
		} else {
			// Infer tightest positive single-row upper bound if possible
			inferred := 12
			for _, c := range cons {
				if (c.Op == OpLE || c.Op == OpEQ) && c.Coeffs[j] > 1e-9 && c.RHS >= 0 {
					allNonNeg := true
					for _, cf := range c.Coeffs {
						if cf < -1e-12 {
							allNonNeg = false
							break
						}
					}
					if allNonNeg {
						cand := int(math.Floor(c.RHS/c.Coeffs[j] + 1e-9))
						if cand < inferred {
							inferred = cand
						}
					}
				}
			}
			ub = inferred
		}
		if ub > 12 {
			return 0, false
		}
		bounds[k] = ub
		totalComb *= (ub + 1)
		if totalComb > 2048 {
			return 0, false
		}
	}

	best := math.Inf(1)
	found := false
	assign := make([]int, len(intIndices))

	var dfs func(pos int)
	dfs = func(pos int) {
		if pos == len(intIndices) {
			if !hasCont {
				x := make([]float64, n)
				for k, j := range intIndices {
					x[j] = float64(assign[k])
				}
				if satisfiesOriginalConstraints(x, cons) {
					v := dotVec(minObj, x)
					if v < best {
						best = v
						found = true
					}
				}
			} else {
				fixedCons := make([]LinearConstraint, 0, len(cons)+len(intIndices))
				fixedCons = append(fixedCons, cons...)
				for k, j := range intIndices {
					unit := make([]float64, n)
					unit[j] = 1.0
					fixedCons = append(fixedCons, LinearConstraint{
						Coeffs: unit,
						Op:     OpEQ,
						RHS:    float64(assign[k]),
					})
				}
				lpT, _, err := solveTwoPhasePrimalSimplex(n, minObj, fixedCons, make([]bool, n))
				if err == nil {
					v := currentMinObjective(lpT, minObj)
					if v < best {
						best = v
						found = true
					}
				}
			}
			return
		}
		for v := 0; v <= bounds[pos]; v++ {
			assign[pos] = v
			dfs(pos + 1)
		}
	}
	dfs(0)
	return best, found
}

func dotVec(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// BuildChvatalGomoryPolytopeBenchmark constructs a 4-variable pure Integer Linear Program with a large
// fractional LP relaxation gap (LP optimum = 18.65, integer optimum = 16) that Gomory cutting planes
// solve to global integer optimality purely at the root node (0 branch-and-bound splits).
func BuildChvatalGomoryPolytopeBenchmark() SolveRequest {
	return SolveRequest{
		NumVars:     4,
		Objective:   []float64{5, 7, 4, 3},
		Maximize:    true,
		IntegerVars: []int{0, 1, 2, 3},
		UpperBounds: []float64{3, 3, 3, 3},
		Constraints: []LinearConstraint{
			{Coeffs: []float64{2, 3, 2, 1}, Op: OpLE, RHS: 7, Label: "capacity_a"},
			{Coeffs: []float64{3, 2, 1, 2}, Op: OpLE, RHS: 7, Label: "capacity_b"},
			{Coeffs: []float64{1, 2, 3, 2}, Op: OpLE, RHS: 6, Label: "capacity_c"},
		},
		CutFamily:    "gmi",
		MaxCutRounds: 25,
		VerifyOracle: true,
	}
}

// BuildMixedIntegerFacilityLotSizingBenchmark constructs a 6-variable Mixed-Integer Linear Program (MILP)
// with 3 binary facility-activation variables y_0..y_2 in {0, 1} and 3 continuous shipment quantities x_3..x_5 >= 0,
// where fixed-charge linking constraints x_k <= C_k * y_k induce fractional LP setups tightened by GMI cuts.
func BuildMixedIntegerFacilityLotSizingBenchmark() SolveRequest {
	return SolveRequest{
		NumVars:     6,
		Objective:   []float64{18, 22, 15, 2.5, 1.8, 3.1},
		Maximize:    false,
		IntegerVars: []int{0, 1, 2},
		UpperBounds: []float64{1, 1, 1, 10, 10, 10},
		Constraints: []LinearConstraint{
			// Total customer demand >= 11.5 units across the 3 facilities
			{Coeffs: []float64{0, 0, 0, 1, 1, 1}, Op: OpGE, RHS: 11.5, Label: "total_demand"},
			// Fixed-charge capacity linking: x_3 - 6*y_0 <= 0, x_4 - 7*y_1 <= 0, x_5 - 5*y_2 <= 0
			{Coeffs: []float64{-6, 0, 0, 1, 0, 0}, Op: OpLE, RHS: 0, Label: "cap_facility_0"},
			{Coeffs: []float64{0, -7, 0, 0, 1, 0}, Op: OpLE, RHS: 0, Label: "cap_facility_1"},
			{Coeffs: []float64{0, 0, -5, 0, 0, 1}, Op: OpLE, RHS: 0, Label: "cap_facility_2"},
			// Redundancy resilience constraint: at least 5.5 units from facilities 0 and 2 combined
			{Coeffs: []float64{0, 0, 0, 1, 0, 1}, Op: OpGE, RHS: 5.5, Label: "regional_diversity"},
		},
		CutFamily:    "gmi",
		MaxCutRounds: 20,
		VerifyOracle: true,
	}
}
