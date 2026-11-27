package lbfgs

import (
	"math"
	"testing"
)

func TestUnconstrainedLBFGSStrongWolfeRosenbrock(t *testing.T) {
	req := BuildChainedRosenbrockBenchmark(6)
	res, err := Minimize(req)
	if err != nil {
		t.Fatalf("Minimize failed: %v", err)
	}
	if !res.Converged || !res.SecantCurvatureVerified || !res.StrongWolfeVerified || !res.DescentDirectionVerified || !res.KKTStationarityVerified {
		t.Fatalf("expected all L-BFGS certificates verified, got %+v", res)
	}
	if res.FinalObjective > 1e-14 {
		t.Fatalf("expected near-zero Rosenbrock objective, got %g", res.FinalObjective)
	}
	for i, xi := range res.SolutionX {
		if math.Abs(xi-1.0) > 1e-6 {
			t.Fatalf("expected x[%d] = 1.0, got %.10f", i, xi)
		}
	}
}

func TestBoxConstrainedLBFGSBActiveFaceAndLogistic(t *testing.T) {
	boxReq := BuildRosenbrockBoxBenchmark()
	res, err := Minimize(boxReq)
	if err != nil {
		t.Fatalf("L-BFGS-B failed: %v", err)
	}
	if res.Algorithm != "lbfgs_b" || !res.BoxFeasibilityVerified || !res.KKTStationarityVerified || !res.SecantCurvatureVerified {
		t.Fatalf("unexpected L-BFGS-B certificates: %+v", res)
	}
	if res.ActiveUpperBoundsCount < 1 || res.ProjectedGradientNormInf > 1e-6 {
		t.Fatalf("expected active upper bound and vanishing projected gradient, got activeHi=%d pgInf=%g", res.ActiveUpperBoundsCount, res.ProjectedGradientNormInf)
	}

	// L2-regularized logistic regression
	logRes, err := Minimize(MinimizeRequest{
		Objective: "logistic_l2",
		InitialX:  []float64{0, 0, 0},
		FeaturesX: [][]float64{
			{1, 2.0, 1.5},
			{1, 1.8, 2.2},
			{1, -1.9, -1.4},
			{1, -2.1, -2.0},
		},
		LabelsY:       []float64{1, 1, 0, 0},
		L2Lambda:      0.05,
		GradTolerance: 1e-9,
	})
	if err != nil {
		t.Fatalf("logistic_l2 failed: %v", err)
	}
	if !logRes.Converged || !logRes.StrongWolfeVerified || logRes.GradientNormL2 > 1e-8 {
		t.Fatalf("logistic_l2 did not converge cleanly: %+v", logRes)
	}
}
