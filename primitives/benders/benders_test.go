package benders

import (
	"errors"
	"math"
	"testing"
)

func TestStochasticCapacitatedFacilityFarkasAndMagnantiWong(t *testing.T) {
	req := BuildStochasticCapacitatedFacilityBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve(facility) failed: %v", err)
	}
	if res.FeasibilityCutsGenerated == 0 || res.OptimalityCutsGenerated == 0 {
		t.Fatalf("expected both Farkas feasibility cuts and optimality cuts, got feas=%d opt=%d",
			res.FeasibilityCutsGenerated, res.OptimalityCutsGenerated)
	}
	if !res.MonotoneLowerBoundsVerified || !res.ZeroOptimalityGapVerified ||
		!res.AllCutsValidAtOptimumVerified || !res.MonolithicEquivalenceVerified {
		t.Fatalf("unexpected facility Benders certificates: %+v", res)
	}

	// Single-cut mode must converge to the exact same global MILP optimum.
	scReq := req
	scReq.CutMode = "singlecut"
	scRes, err := Solve(scReq)
	if err != nil {
		t.Fatalf("Solve(singlecut) failed: %v", err)
	}
	if math.Abs(scRes.FinalUpperBound-res.FinalUpperBound) > 1e-5 {
		t.Fatalf("singlecut objective %.6f != multicut objective %.6f", scRes.FinalUpperBound, res.FinalUpperBound)
	}
}

func TestMultiScenarioGridDispatchBenders(t *testing.T) {
	req := BuildMultiScenarioGridDispatchBendersBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve(grid_dispatch) failed: %v", err)
	}
	if !res.MonotoneLowerBoundsVerified || !res.ZeroOptimalityGapVerified ||
		!res.AllCutsValidAtOptimumVerified || !res.MonolithicEquivalenceVerified {
		t.Fatalf("unexpected grid dispatch Benders certificates: %+v", res)
	}
}

func TestBendersValidationErrors(t *testing.T) {
	if _, err := Solve(SolveRequest{}); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem, got %v", err)
	}
}
