package solver

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/gomory
// (Ralph E. Gomory Mixed-Integer GMI Cutting-Plane & Dual-Simplex Branch-and-Cut MILP solver).

import "math"

// GomoryCutReport summarizes Gomory Mixed-Integer (GMI) cutting-plane + Dual-Simplex Branch-and-Cut in package solver.
type GomoryCutReport struct {
	LPSolution
	InitialLPObjective               float64 `json:"initial_lp_objective"`
	RootCutBoundObjective            float64 `json:"root_cut_bound_objective"`
	CutsGenerated                    int     `json:"cuts_generated"`
	DualSimplexPivots                int     `json:"dual_simplex_pivots"`
	SolvedPurelyByRootCuts           bool    `json:"solved_purely_by_root_cuts"`
	LPBoundTightenedVerified         bool    `json:"lp_bound_tightened_verified"`
	DualSimplexMonotoneBoundVerified bool    `json:"dual_simplex_monotone_bound_verified"`
}

// SolveGomoryBranchAndCut solves an LPModel with integer variables using Gomory Mixed-Integer (GMI)
// cutting planes + Dual-Simplex warm-start re-optimization followed by Branch-and-Cut if needed.
func SolveGomoryBranchAndCut(model LPModel, maxCutRounds int) (GomoryCutReport, error) {
	if len(model.IntegerVars) == 0 {
		sol, err := SolveLP(model)
		if err != nil {
			return GomoryCutReport{}, err
		}
		return GomoryCutReport{
			LPSolution:                       sol,
			InitialLPObjective:               sol.ObjectiveValue,
			RootCutBoundObjective:            sol.ObjectiveValue,
			SolvedPurelyByRootCuts:           true,
			LPBoundTightenedVerified:         true,
			DualSimplexMonotoneBoundVerified: true,
		}, nil
	}
	if maxCutRounds <= 0 {
		maxCutRounds = 20
	}

	n := model.NumVars
	if n <= 0 || len(model.Objective) != n {
		return GomoryCutReport{}, ErrInfeasible
	}
	intMask := make([]bool, n)
	for _, v := range model.IntegerVars {
		if v < 0 || v >= n {
			return GomoryCutReport{}, ErrInfeasible
		}
		intMask[v] = true
	}

	minObj := make([]float64, n)
	for j := 0; j < n; j++ {
		if model.Maximize {
			minObj[j] = -model.Objective[j]
		} else {
			minObj[j] = model.Objective[j]
		}
	}

	tab, basis, colIsInt, colConst, colOrig, m, numCols, pPiv, err := gomoryBuildPhase2Tableau(n, minObj, model.Constraints, intMask)
	if err != nil {
		return GomoryCutReport{}, err
	}
	totalIters := pPiv
	dualPivots := 0

	extractX := func(tb [][]float64, bs []int, rows, cols int) []float64 {
		x := make([]float64, n)
		for r := 0; r < rows; r++ {
			if bs[r] >= 0 && bs[r] < n {
				val := tb[r][cols]
				if val < 0 && val > -1e-9 {
					val = 0
				}
				x[bs[r]] = val
			}
		}
		return x
	}
	dotP := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	isIntOK := func(x []float64) bool {
		for j, v := range x {
			if v < -1e-6 {
				return false
			}
			if intMask[j] && math.Abs(v-math.Round(v)) > 1e-5 {
				return false
			}
		}
		return true
	}

	initMinLP := dotP(minObj, extractX(tab, basis, m, numCols))
	prevMin := initMinLP
	monotone := true
	var generatedCons []LinearConstraint

	for rd := 0; rd < maxCutRounds; rd++ {
		xCur := extractX(tab, basis, m, numCols)
		if isIntOK(xCur) {
			break
		}
		// Pick most fractional integer basic row
		bestRow := -1
		bestDist := -1.0
		for r := 0; r < m; r++ {
			bc := basis[r]
			if bc < len(colIsInt) && colIsInt[bc] {
				bv := tab[r][numCols]
				f0 := bv - math.Floor(bv)
				if f0 > 1e-5 && f0 < 1.0-1e-5 {
					d := 0.5 - math.Abs(f0-0.5)
					if d > bestDist {
						bestDist = d
						bestRow = r
					}
				}
			}
		}
		if bestRow == -1 {
			break
		}

		isBasic := make([]bool, numCols)
		for _, b := range basis {
			if b >= 0 && b < numCols {
				isBasic[b] = true
			}
		}
		bVal := tab[bestRow][numCols]
		f0 := bVal - math.Floor(bVal)
		pi := make([]float64, numCols)
		maxPi := 0.0
		for j := 0; j < numCols; j++ {
			if isBasic[j] || math.Abs(tab[bestRow][j]) <= 1e-13 {
				continue
			}
			arj := tab[bestRow][j]
			var coeff float64
			if colIsInt[j] {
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
		if maxPi <= 1e-9 || maxPi > 1e5 {
			break
		}

		origCoeffs := make([]float64, n)
		origRHS := 1.0
		for j := 0; j < numCols; j++ {
			if pi[j] == 0 {
				continue
			}
			origRHS -= pi[j] * colConst[j]
			for k := 0; k < n; k++ {
				origCoeffs[k] += pi[j] * colOrig[j][k]
			}
		}

		newCol := numCols
		for r := 0; r <= m; r++ {
			oldRHS := tab[r][newCol]
			tab[r][newCol] = 0.0
			tab[r] = append(tab[r], oldRHS)
		}
		cutRow := make([]float64, newCol+2)
		for j := 0; j < newCol; j++ {
			cutRow[j] = -pi[j]
		}
		cutRow[newCol] = 1.0
		cutRow[newCol+1] = -1.0

		objRow := tab[m]
		tab[m] = cutRow
		tab = append(tab, objRow)
		basis = append(basis, newCol)
		colIsInt = append(colIsInt, false)
		colConst = append(colConst, -origRHS)
		colOrig = append(colOrig, origCoeffs)
		numCols++
		m++

		generatedCons = append(generatedCons, LinearConstraint{
			Coeffs: origCoeffs,
			Op:     OpGE,
			RHS:    origRHS,
		})

		dp, dErr := gomoryDualSimplex(tab, basis, m, numCols)
		dualPivots += dp
		totalIters += dp
		if dErr != nil {
			return GomoryCutReport{}, dErr
		}
		curMin := dotP(minObj, extractX(tab, basis, m, numCols))
		if curMin < prevMin-1e-6 {
			monotone = false
		}
		if curMin > prevMin {
			prevMin = curMin
		}
	}

	xRoot := extractX(tab, basis, m, numCols)
	rootMin := dotP(minObj, xRoot)
	solvedRoot := isIntOK(xRoot)

	var finalVars []float64
	var finalObj float64
	if solvedRoot {
		finalVars = make([]float64, n)
		copy(finalVars, xRoot)
		for _, idx := range model.IntegerVars {
			finalVars[idx] = math.Round(finalVars[idx])
		}
		finalObj = dotP(model.Objective, finalVars)
	} else {
		tightModel := model
		tightModel.Constraints = append(append([]LinearConstraint(nil), model.Constraints...), generatedCons...)
		milpSol, mErr := SolveMILP(tightModel)
		if mErr != nil {
			return GomoryCutReport{}, mErr
		}
		totalIters += milpSol.Iterations
		finalVars = milpSol.Variables
		finalObj = milpSol.ObjectiveValue
	}

	sign := 1.0
	if model.Maximize {
		sign = -1.0
	}
	bestMin := sign * finalObj
	gapTotal := bestMin - initMinLP
	tightOK := gapTotal <= 1e-7 || rootMin > initMinLP+1e-6

	return GomoryCutReport{
		LPSolution: LPSolution{
			Optimal:        true,
			ObjectiveValue: finalObj,
			Variables:      finalVars,
			Iterations:     totalIters,
		},
		InitialLPObjective:               sign * initMinLP,
		RootCutBoundObjective:            sign * rootMin,
		CutsGenerated:                    len(generatedCons),
		DualSimplexPivots:                dualPivots,
		SolvedPurelyByRootCuts:           solvedRoot,
		LPBoundTightenedVerified:         tightOK,
		DualSimplexMonotoneBoundVerified: monotone,
	}, nil
}

func gomoryBuildPhase2Tableau(n int, minObj []float64, cons []LinearConstraint, intMask []bool) ([][]float64, []int, []bool, []float64, [][]float64, int, int, int, error) {
	type nCon struct {
		cf  []float64
		op  ConstraintOp
		rhs float64
	}
	rows := make([]nCon, 0, len(cons))
	numSlacks, numArtif := 0, 0
	for _, c := range cons {
		if len(c.Coeffs) != n {
			return nil, nil, nil, nil, nil, 0, 0, 0, ErrInfeasible
		}
		cf := append([]float64(nil), c.Coeffs...)
		op := c.Op
		rhs := c.RHS
		if rhs < 0 {
			rhs = -rhs
			for i := range cf {
				cf[i] = -cf[i]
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
		}
		rows = append(rows, nCon{cf: cf, op: op, rhs: rhs})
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
	colOrig := make([][]float64, p2Cols)
	for j := 0; j < n; j++ {
		mp := make([]float64, n)
		mp[j] = 1.0
		colOrig[j] = mp
	}
	allInt := true
	for _, b := range intMask {
		if !b {
			allInt = false
			break
		}
	}

	sIdx, aIdx := n, p2Cols
	for r, rw := range rows {
		copy(tab[r][:n], rw.cf)
		tab[r][p1Cols] = rw.rhs
		rowInt := allInt && math.Abs(rw.rhs-math.Round(rw.rhs)) <= 1e-8
		if rowInt {
			for _, v := range rw.cf {
				if math.Abs(v-math.Round(v)) > 1e-8 {
					rowInt = false
					break
				}
			}
		}
		switch rw.op {
		case OpLE:
			tab[r][sIdx] = 1.0
			basis[r] = sIdx
			colIsInt[sIdx] = rowInt
			colConst[sIdx] = rw.rhs
			mp := make([]float64, n)
			for j := 0; j < n; j++ {
				mp[j] = -rw.cf[j]
			}
			colOrig[sIdx] = mp
			sIdx++
		case OpGE:
			tab[r][sIdx] = -1.0
			colIsInt[sIdx] = rowInt
			colConst[sIdx] = -rw.rhs
			mp := make([]float64, n)
			for j := 0; j < n; j++ {
				mp[j] = rw.cf[j]
			}
			colOrig[sIdx] = mp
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

	pivs := 0
	if numArtif > 0 {
		for r := 0; r < m; r++ {
			if basis[r] >= p2Cols {
				for c := 0; c <= p1Cols; c++ {
					tab[m][c] -= tab[r][c]
				}
			}
		}
		p1, err := runSimplexPivots(tab, basis, m, p1Cols)
		pivs += p1
		if err != nil || -tab[m][p1Cols] > 1e-6 {
			return nil, nil, nil, nil, nil, 0, 0, pivs, ErrInfeasible
		}
		for r := 0; r < m; r++ {
			if basis[r] >= p2Cols {
				for c := 0; c < p2Cols; c++ {
					if math.Abs(tab[r][c]) > 1e-8 {
						pivotTableau(tab, m, p1Cols, r, c)
						basis[r] = c
						pivs++
						break
					}
				}
			}
		}
	}

	p2Tab := make([][]float64, m+1)
	for r := 0; r <= m; r++ {
		p2Tab[r] = make([]float64, p2Cols+1)
		if r < m {
			copy(p2Tab[r][:p2Cols], tab[r][:p2Cols])
			p2Tab[r][p2Cols] = tab[r][p1Cols]
		}
	}
	copy(p2Tab[m][:n], minObj)
	for r := 0; r < m; r++ {
		bc := basis[r]
		if bc < p2Cols && math.Abs(p2Tab[m][bc]) > 1e-12 {
			fac := p2Tab[m][bc]
			for c := 0; c <= p2Cols; c++ {
				p2Tab[m][c] -= fac * p2Tab[r][c]
			}
		}
	}
	p2, err := runSimplexPivots(p2Tab, basis, m, p2Cols)
	pivs += p2
	if err != nil {
		return nil, nil, nil, nil, nil, 0, 0, pivs, err
	}
	return p2Tab, basis, colIsInt, colConst, colOrig, m, p2Cols, pivs, nil
}

func gomoryDualSimplex(tab [][]float64, basis []int, m, numCols int) (int, error) {
	for iter := 0; iter < 500; iter++ {
		leaveRow := -1
		mostNeg := -1e-9
		for r := 0; r < m; r++ {
			if tab[r][numCols] < mostNeg {
				mostNeg = tab[r][numCols]
				leaveRow = r
			}
		}
		if leaveRow == -1 {
			return iter, nil
		}
		enterCol := -1
		bestRatio := math.MaxFloat64
		for j := 0; j < numCols; j++ {
			a := tab[leaveRow][j]
			if a < -1e-9 {
				rc := math.Max(0.0, tab[m][j])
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
		pivotTableau(tab, m, numCols, leaveRow, enterCol)
		basis[leaveRow] = enterCol
	}
	return 500, nil
}
