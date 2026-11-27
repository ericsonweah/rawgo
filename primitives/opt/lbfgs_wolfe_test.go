package opt

import (
	"math"
	"testing"
)

func TestMinimizeChainedRosenbrockLBFGS(t *testing.T) {
	rep, err := MinimizeChainedRosenbrockLBFGS(6, 8)
	if err != nil {
		t.Fatalf("MinimizeChainedRosenbrockLBFGS failed: %v", err)
	}
	if !rep.SecantCurvatureVerified || !rep.StrongWolfeVerified || !rep.StationarityVerified || rep.FinalObjective > 1e-14 {
		t.Fatalf("unexpected L-BFGS Wolfe report: %+v", rep)
	}
	for i, xi := range rep.X {
		if math.Abs(xi-1.0) > 1e-6 {
			t.Fatalf("expected X[%d] = 1.0, got %.10f", i, xi)
		}
	}
}
