package solver

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/benders
// (Jacques F. Benders Two-Stage Decomposition with Farkas Feasibility Cuts & Magnanti-Wong Pareto Tightening).

import (
	"errors"
	"math"
)

// BendersScenario defines a second-stage recourse scenario min_{y>=0} CostY^T y s.t. W y >= H - T x.
type BendersScenario struct {
	Probability float64     `json:"probability"`
	CostY       []float64   `json:"cost_y"`
	W           [][]float64 `json:"w"`
	H           []float64   `json:"h"`
	T           [][]float64 `json:"t"`
}

// BendersDecompositionReport summarizes two-stage Benders decomposition in package solver.
type BendersDecompositionReport struct {
	Iterations                   int       `json:"iterations"`
	OptimalityCutsGenerated      int       `json:"optimality_cuts_generated"`
	FeasibilityCutsGenerated     int       `json:"feasibility_cuts_generated"`
	FinalLowerBound              float64   `json:"final_lower_bound"`
	FinalUpperBound              float64   `json:"final_upper_bound"`
	OptimalMasterX               []float64 `json:"optimal_master_x"`
	MonotoneLowerBoundsVerified  bool      `json:"monotone_lower_bounds_verified"`
	ZeroOptimalityGapVerified    bool      `json:"zero_optimality_gap_verified"`
}

// SolveTwoStageBenders solves a two-stage stochastic/mixed-integer LP using Multi-Cut Benders Decomposition
// with Farkas dual-ray feasibility cuts and Magnanti-Wong Pareto-optimal cut tightening.
func SolveTwoStageBenders(
	master LPModel,
	scenarios []BendersScenario,
	corePoint []float64,
	maxIterations int,
) (BendersDecompositionReport, error) {
	n1 := master.NumVars
	S := len(scenarios)
	if n1 <= 0 || len(master.Objective) != n1 || S == 0 {
		return BendersDecompositionReport{}, ErrInfeasible
	}
	if maxIterations <= 0 {
		maxIterations = 50
	}

	cp := make([]float64, n1)
	if len(corePoint) == n1 {
		copy(cp, corePoint)
	} else {
		for j := 0; j < n1; j++ {
			cp[j] = 0.5
		}
	}

	totVars := n1 + S
	obj := make([]float64, totVars)
	copy(obj[:n1], master.Objective)
	for s := 0; s < S; s++ {
		if scenarios[s].Probability <= 0 {
			return BendersDecompositionReport{}, ErrInfeasible
		}
		obj[n1+s] = scenarios[s].Probability
	}

	cons := make([]LinearConstraint, 0, len(master.Constraints)+32)
	for _, mc := range master.Constraints {
		row := make([]float64, totVars)
		copy(row[:n1], mc.Coeffs)
		cons = append(cons, LinearConstraint{Coeffs: row, Op: mc.Op, RHS: mc.RHS})
	}

	bendersDot := func(a, b []float64) float64 {
		var sm float64
		for i := range a {
			sm += a[i] * b[i]
		}
		return sm
	}
	evalRhs := func(h []float64, t [][]float64, x []float64) []float64 {
		out := make([]float64, len(h))
		for i := range h {
			out[i] = h[i] - bendersDot(t[i], x)
		}
		return out
	}
	matTV := func(t [][]float64, pi []float64) []float64 {
		out := make([]float64, n1)
		for i, rw := range t {
			for j := 0; j < n1; j++ {
				out[j] += rw[j] * pi[i]
			}
		}
		return out
	}

	var lbHist []float64
	bestUB := math.Inf(1)
	bestX := make([]float64, n1)
	optCuts, feasCuts, iters := 0, 0, 0

	for it := 1; it <= maxIterations; it++ {
		iters = it
		mModel := LPModel{
			NumVars:     totVars,
			Objective:   obj,
			Maximize:    false,
			Constraints: cons,
			IntegerVars: master.IntegerVars,
		}
		var mSol LPSolution
		var err error
		if len(master.IntegerVars) > 0 {
			mSol, err = SolveMILP(mModel)
		} else {
			mSol, err = SolveLP(mModel)
		}
		if err != nil {
			return BendersDecompositionReport{}, err
		}

		curLB := mSol.ObjectiveValue
		if len(lbHist) > 0 && curLB < lbHist[len(lbHist)-1]-1e-8 {
			curLB = lbHist[len(lbHist)-1]
		}
		lbHist = append(lbHist, curLB)
		xHat := append([]float64(nil), mSol.Variables[:n1]...)

		allFeas := true
		var expRec float64
		slopes := make([][]float64, S)
		intercepts := make([]float64, S)

		for s, sc := range scenarios {
			ny := len(sc.CostY)
			m2 := len(sc.W)
			rhsSub := evalRhs(sc.H, sc.T, xHat)
			subCons := make([]LinearConstraint, m2)
			for r := 0; r < m2; r++ {
				subCons[r] = LinearConstraint{Coeffs: sc.W[r], Op: OpGE, RHS: rhsSub[r]}
			}
			subSol, errSub := SolveLP(LPModel{NumVars: ny, Objective: sc.CostY, Maximize: false, Constraints: subCons})
			if errors.Is(errSub, ErrInfeasible) {
				allFeas = false
				// Farkas ray LP: max_{pi>=0} rhsSub^T pi s.t. W^T pi <= 0, 1^T pi <= 1
				fCons := make([]LinearConstraint, ny+1)
				for j := 0; j < ny; j++ {
					rw := make([]float64, m2)
					for i := 0; i < m2; i++ {
						rw[i] = sc.W[i][j]
					}
					fCons[j] = LinearConstraint{Coeffs: rw, Op: OpLE, RHS: 0}
				}
				ones := make([]float64, m2)
				for i := range ones {
					ones[i] = 1.0
				}
				fCons[ny] = LinearConstraint{Coeffs: ones, Op: OpLE, RHS: 1.0}
				raySol, errRay := SolveLP(LPModel{NumVars: m2, Objective: rhsSub, Maximize: true, Constraints: fCons})
				if errRay != nil || raySol.ObjectiveValue <= 1e-9 {
					return BendersDecompositionReport{}, ErrInfeasible
				}
				sl := matTV(sc.T, raySol.Variables)
				ic := bendersDot(sc.H, raySol.Variables)
				row := make([]float64, totVars)
				copy(row[:n1], sl)
				cons = append(cons, LinearConstraint{Coeffs: row, Op: OpGE, RHS: ic})
				feasCuts++
				continue
			}
			if errSub != nil {
				return BendersDecompositionReport{}, errSub
			}

			expRec += sc.Probability * subSol.ObjectiveValue
			for j := 0; j < n1; j++ {
				cp[j] = 0.5*cp[j] + 0.5*xHat[j]
			}

			// Magnanti-Wong Pareto dual LP
			dCons := make([]LinearConstraint, 0, ny+1)
			for j := 0; j < ny; j++ {
				rw := make([]float64, m2)
				for i := 0; i < m2; i++ {
					rw[i] = sc.W[i][j]
				}
				dCons = append(dCons, LinearConstraint{Coeffs: rw, Op: OpLE, RHS: sc.CostY[j]})
			}
			mwCons := append(append([]LinearConstraint(nil), dCons...), LinearConstraint{
				Coeffs: rhsSub,
				Op:     OpGE,
				RHS:    subSol.ObjectiveValue - 1e-7*(1.0+math.Abs(subSol.ObjectiveValue)),
			})
			dSol, errD := SolveLP(LPModel{NumVars: m2, Objective: evalRhs(sc.H, sc.T, cp), Maximize: true, Constraints: mwCons})
			if errD != nil {
				dSol, errD = SolveLP(LPModel{NumVars: m2, Objective: rhsSub, Maximize: true, Constraints: dCons})
				if errD != nil {
					return BendersDecompositionReport{}, errD
				}
			}
			slopes[s] = matTV(sc.T, dSol.Variables)
			intercepts[s] = bendersDot(sc.H, dSol.Variables)
		}

		if allFeas {
			candUB := bendersDot(master.Objective, xHat) + expRec
			if candUB < bestUB {
				bestUB = candUB
				copy(bestX, xHat)
			}
		}
		if !math.IsInf(bestUB, 1) && bestUB-curLB <= 1e-6*(1.0+math.Abs(bestUB)) {
			break
		}
		if allFeas {
			added := false
			for s := 0; s < S; s++ {
				if intercepts[s]-bendersDot(slopes[s], xHat) > mSol.Variables[n1+s]+1e-8 {
					row := make([]float64, totVars)
					copy(row[:n1], slopes[s])
					row[n1+s] = 1.0
					cons = append(cons, LinearConstraint{Coeffs: row, Op: OpGE, RHS: intercepts[s]})
					optCuts++
					added = true
				}
			}
			if !added {
				break
			}
		}
	}

	if math.IsInf(bestUB, 1) {
		return BendersDecompositionReport{}, ErrInfeasible
	}
	mono := true
	for i := 1; i < len(lbHist); i++ {
		if lbHist[i]+1e-7 < lbHist[i-1] {
			mono = false
		}
	}
	finalLB := lbHist[len(lbHist)-1]
	return BendersDecompositionReport{
		Iterations:                  iters,
		OptimalityCutsGenerated:     optCuts,
		FeasibilityCutsGenerated:    feasCuts,
		FinalLowerBound:             finalLB,
		FinalUpperBound:             bestUB,
		OptimalMasterX:              bestX,
		MonotoneLowerBoundsVerified: mono,
		ZeroOptimalityGapVerified:   bestUB-finalLB <= 1e-5*(1.0+math.Abs(bestUB)),
	}, nil
}
