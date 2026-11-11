package fem

import "testing"

func TestSolveNodalDiscontinuousGalerkin1D(t *testing.T) {
	sol, err := SolveNodalDiscontinuousGalerkin1D(16, 3, 1.0, 0.5)
	if err != nil {
		t.Fatalf("SolveNodalDiscontinuousGalerkin1D: %v", err)
	}
	if !sol.OperatorsExactVerified || !sol.ConservationVerified || !sol.HighAccuracyVerified {
		t.Fatalf("unexpected NodalDG1DSolution: %+v", sol)
	}
}
