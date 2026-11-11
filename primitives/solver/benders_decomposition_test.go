package solver

import (
	"math"
	"testing"
)

func TestSolveTwoStageBendersMatchesExtensiveMILP(t *testing.T) {
	master := LPModel{
		NumVars:     3,
		Objective:   []float64{15, 18, 22},
		Maximize:    false,
		IntegerVars: []int{0, 1, 2},
		Constraints: []LinearConstraint{
			{Coeffs: []float64{1, 0, 0}, Op: OpLE, RHS: 1},
			{Coeffs: []float64{0, 1, 0}, Op: OpLE, RHS: 1},
			{Coeffs: []float64{0, 0, 1}, Op: OpLE, RHS: 1},
		},
	}
	caps := []float64{10, 12, 14}
	demands := []float64{11, 18}
	probs := []float64{0.4, 0.6}
	scens := make([]BendersScenario, 2)
	for s, d := range demands {
		scens[s] = BendersScenario{
			Probability: probs[s],
			CostY:       []float64{2.0, 3.0, 1.5},
			W: [][]float64{
				{1, 1, 1},
				{-1, 0, 0},
				{0, -1, 0},
				{0, 0, -1},
			},
			H: []float64{d, 0, 0, 0},
			T: [][]float64{
				{0, 0, 0},
				{caps[0], 0, 0},
				{0, caps[1], 0},
				{0, 0, caps[2]},
			},
		}
	}

	rep, err := SolveTwoStageBenders(master, scens, []float64{0.8, 0.8, 0.8}, 40)
	if err != nil {
		t.Fatalf("SolveTwoStageBenders failed: %v", err)
	}
	if rep.FeasibilityCutsGenerated == 0 || !rep.MonotoneLowerBoundsVerified || !rep.ZeroOptimalityGapVerified {
		t.Fatalf("unexpected Benders companion report: %+v", rep)
	}

	// Cross-verify against monolithic SolveMILP (3 binary x + 6 continuous y).
	extObj := []float64{15, 18, 22, 0.4 * 2.0, 0.4 * 3.0, 0.4 * 1.5, 0.6 * 2.0, 0.6 * 3.0, 0.6 * 1.5}
	extCons := []LinearConstraint{
		{Coeffs: []float64{1, 0, 0, 0, 0, 0, 0, 0, 0}, Op: OpLE, RHS: 1},
		{Coeffs: []float64{0, 1, 0, 0, 0, 0, 0, 0, 0}, Op: OpLE, RHS: 1},
		{Coeffs: []float64{0, 0, 1, 0, 0, 0, 0, 0, 0}, Op: OpLE, RHS: 1},
		{Coeffs: []float64{0, 0, 0, 1, 1, 1, 0, 0, 0}, Op: OpGE, RHS: 11},
		{Coeffs: []float64{10, 0, 0, -1, 0, 0, 0, 0, 0}, Op: OpGE, RHS: 0},
		{Coeffs: []float64{0, 12, 0, 0, -1, 0, 0, 0, 0}, Op: OpGE, RHS: 0},
		{Coeffs: []float64{0, 0, 14, 0, 0, -1, 0, 0, 0}, Op: OpGE, RHS: 0},
		{Coeffs: []float64{0, 0, 0, 0, 0, 0, 1, 1, 1}, Op: OpGE, RHS: 18},
		{Coeffs: []float64{10, 0, 0, 0, 0, 0, -1, 0, 0}, Op: OpGE, RHS: 0},
		{Coeffs: []float64{0, 12, 0, 0, 0, 0, 0, -1, 0}, Op: OpGE, RHS: 0},
		{Coeffs: []float64{0, 0, 14, 0, 0, 0, 0, 0, -1}, Op: OpGE, RHS: 0},
	}
	extSol, err := SolveMILP(LPModel{NumVars: 9, Objective: extObj, Constraints: extCons, IntegerVars: []int{0, 1, 2}})
	if err != nil {
		t.Fatalf("SolveMILP extensive form failed: %v", err)
	}
	if math.Abs(rep.FinalUpperBound-extSol.ObjectiveValue) > 1e-5 {
		t.Fatalf("Benders %.6f != Extensive MILP %.6f", rep.FinalUpperBound, extSol.ObjectiveValue)
	}
}
