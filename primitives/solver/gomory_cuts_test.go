package solver

import (
	"math"
	"testing"
)

func TestSolveGomoryBranchAndCutMatchesMILP(t *testing.T) {
	model := LPModel{
		NumVars:     4,
		Objective:   []float64{5, 7, 4, 3},
		Maximize:    true,
		IntegerVars: []int{0, 1, 2, 3},
		Constraints: []LinearConstraint{
			{Coeffs: []float64{2, 3, 2, 1}, Op: OpLE, RHS: 7},
			{Coeffs: []float64{3, 2, 1, 2}, Op: OpLE, RHS: 7},
			{Coeffs: []float64{1, 2, 3, 2}, Op: OpLE, RHS: 6},
			{Coeffs: []float64{1, 0, 0, 0}, Op: OpLE, RHS: 3},
			{Coeffs: []float64{0, 1, 0, 0}, Op: OpLE, RHS: 3},
			{Coeffs: []float64{0, 0, 1, 0}, Op: OpLE, RHS: 3},
			{Coeffs: []float64{0, 0, 0, 1}, Op: OpLE, RHS: 3},
		},
	}

	gomRes, err := SolveGomoryBranchAndCut(model, 25)
	if err != nil {
		t.Fatalf("SolveGomoryBranchAndCut failed: %v", err)
	}
	bbRes, err := SolveMILP(model)
	if err != nil {
		t.Fatalf("SolveMILP failed: %v", err)
	}
	if math.Abs(gomRes.ObjectiveValue-bbRes.ObjectiveValue) > 1e-6 {
		t.Fatalf("Gomory objective %.6f != MILP objective %.6f", gomRes.ObjectiveValue, bbRes.ObjectiveValue)
	}
	if !gomRes.SolvedPurelyByRootCuts || !gomRes.LPBoundTightenedVerified || !gomRes.DualSimplexMonotoneBoundVerified {
		t.Fatalf("unexpected Gomory companion report: %+v", gomRes)
	}
}
