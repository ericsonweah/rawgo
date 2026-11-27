package gomory

import (
	"errors"
	"math"
	"testing"
)

func TestChvatalGomoryPureRootCutClosure(t *testing.T) {
	req := BuildChvatalGomoryPolytopeBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve(ChvatalGomoryPolytope) failed: %v", err)
	}
	if !res.LPBoundTightenedVerified || !res.DualSimplexMonotoneBoundVerified ||
		!res.AllCutsValidForOptimumVerified || !res.GlobalIntegerOptimumVerified {
		t.Fatalf("expected all Gomory certificates true, got %+v", res)
	}
	if !res.SolvedPurelyByRootCuts || res.IntegralityGapClosedRatio < 0.999999 {
		t.Fatalf("expected pure root Gomory cuts to close 100%% of gap, got %+v", res)
	}

	// Cross-check classic "fractional" cut family reaches the exact same integer optimum!
	reqFrac := req
	reqFrac.CutFamily = "fractional"
	resFrac, err := Solve(reqFrac)
	if err != nil {
		t.Fatalf("Solve(fractional) failed: %v", err)
	}
	if math.Abs(resFrac.OptimalIntegerObjective-res.OptimalIntegerObjective) > 1e-6 ||
		!resFrac.AllCutsValidForOptimumVerified || !resFrac.GlobalIntegerOptimumVerified {
		t.Fatalf("fractional vs GMI mismatch: frac=%+v gmi=%+v", resFrac, res)
	}
}

func TestMixedIntegerFacilityLotSizingGMI(t *testing.T) {
	req := BuildMixedIntegerFacilityLotSizingBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve(MixedIntegerFacilityLotSizing) failed: %v", err)
	}
	if !res.LPBoundTightenedVerified || !res.DualSimplexMonotoneBoundVerified ||
		!res.AllCutsValidForOptimumVerified || !res.GlobalIntegerOptimumVerified || res.TotalCutsGenerated == 0 {
		t.Fatalf("unexpected MILP GMI result: %+v", res)
	}
	if res.RootCutBoundObjective <= res.InitialLPObjective+1e-5 {
		t.Fatalf("expected GMI root cuts to strictly raise minimization LP bound: init=%.4f root=%.4f", res.InitialLPObjective, res.RootCutBoundObjective)
	}
}

func TestGomoryInfeasibleAndValidationErrors(t *testing.T) {
	if _, err := Solve(SolveRequest{NumVars: 0}); !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel, got %v", err)
	}
	// 2*x_0 == 1 with x_0 integer is LP-feasible (x_0 = 0.5) yet integer-infeasible!
	_, err := Solve(SolveRequest{
		NumVars:     1,
		Objective:   []float64{1},
		IntegerVars: []int{0},
		Constraints: []LinearConstraint{
			{Coeffs: []float64{2}, Op: OpEQ, RHS: 1},
		},
	})
	if !errors.Is(err, ErrInfeasible) {
		t.Fatalf("expected ErrInfeasible on integer-empty parity constraint 2*x_0 == 1, got %v", err)
	}
}
