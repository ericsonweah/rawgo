package trustregion

import (
	"math"
	"testing"
)

func TestExactStationarySaddleEscapeAndSecondOrderOptimality(t *testing.T) {
	req := BuildSaddleRiddenQuarticBenchmark()
	res, err := Minimize(req)
	if err != nil {
		t.Fatalf("Minimize saddle_quartic failed: %v", err)
	}
	if res.NegativeCurvatureEscapes < 1 {
		t.Fatalf("expected >= 1 negative curvature escape from exact saddle x=0, got %d", res.NegativeCurvatureEscapes)
	}
	if res.FinalObjective >= -1.5 || res.FinalMinHessianEigenvalue <= 0.5 {
		t.Fatalf("expected strict local/global minimum with positive Hessian eigenvalues, got f=%v lambda_min=%v", res.FinalObjective, res.FinalMinHessianEigenvalue)
	}
	if !res.TrustRegionBoundVerified || !res.MonotoneAcceptedObjectiveVerif ||
		!res.FirstOrderStationaryVerified || !res.SecondOrderCurvatureVerified {
		t.Fatalf("saddle_quartic certificates failed: %+v", res)
	}
}

func TestChainedRosenbrockHessianFreeSteihaugAndDogleg(t *testing.T) {
	res, err := Minimize(BuildChainedRosenbrockTrustRegionBenchmark())
	if err != nil {
		t.Fatalf("Minimize chained_rosenbrock failed: %v", err)
	}
	if res.FinalObjective > 1e-18 || res.FinalGradNorm > 1e-9 {
		t.Fatalf("expected exact Rosenbrock minimum, got f=%e ||g||=%e", res.FinalObjective, res.FinalGradNorm)
	}
	for i, xi := range res.Solution {
		if math.Abs(xi-1.0) > 1e-7 {
			t.Fatalf("Solution[%d]=%v, want 1.0", i, xi)
		}
	}
	if !res.TrustRegionBoundVerified || !res.FirstOrderStationaryVerified || !res.SecondOrderCurvatureVerified {
		t.Fatalf("Rosenbrock certificates failed: %+v", res)
	}

	// Also verify Powell Dogleg on Himmelblau's multi-minima surface starting near saddle/ridge.
	dl, err := Minimize(MinimizeRequest{
		Subproblem:    "dogleg",
		Objective:     "himmelblau",
		InitialX:      []float64{-0.27, -0.92}, // near local maximum (-0.270845, -0.923039) where H is negative definite!
		InitialRadius: 0.8,
		GradTol:       1e-11,
	})
	if err != nil {
		t.Fatalf("Dogleg himmelblau failed: %v", err)
	}
	if dl.FinalObjective > 1e-18 || !dl.FirstOrderStationaryVerified || !dl.SecondOrderCurvatureVerified {
		t.Fatalf("Dogleg failed to escape negative-definite hilltop to global zero minimum: %+v", dl)
	}
}
