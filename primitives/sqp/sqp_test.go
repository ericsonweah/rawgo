package sqp

import (
	"errors"
	"math"
	"testing"
)

func TestHockSchittkowski71Benchmark(t *testing.T) {
	req := BuildHockSchittkowski71Benchmark()
	res, err := Optimize(req)
	if err != nil {
		t.Fatalf("Optimize(hs71) failed: %v (res=%+v)", err, res)
	}
	if !res.HessianSPDVerified || !res.PrimalDualFeasibleVerified ||
		!res.ComplementarySlacknessVerified || !res.KKTStationarityVerified || !res.LICQVerified {
		t.Fatalf("expected all HS71 SQP certificates true, got %+v", res)
	}
	if math.Abs(res.FinalObjective-17.014017289) > 1e-6 {
		t.Fatalf("expected HS71 optimal objective ~17.014017289, got %.9f", res.FinalObjective)
	}
	expected := []float64{1.0, 4.74299964, 3.82114998, 1.37940829}
	for i, ex := range expected {
		if math.Abs(res.Solution[i]-ex) > 1e-5 {
			t.Fatalf("HS71 solution[%d]=%.8f != %.8f", i, res.Solution[i], ex)
		}
	}
}

func TestCurvedManifoldRosenbrockAndFiniteDiffOracle(t *testing.T) {
	req := BuildCurvedManifoldRosenbrockSQPBenchmark()
	res, err := Optimize(req)
	if err != nil {
		t.Fatalf("Optimize(rosenbrock_circle) failed: %v", err)
	}
	if !res.HessianSPDVerified || !res.PrimalDualFeasibleVerified ||
		!res.KKTStationarityVerified || !res.LICQVerified || res.FinalObjective > 1e-12 {
		t.Fatalf("expected global optimum (1, 1) on curved circle manifold, got %+v", res)
	}

	// Also verify finite-difference derivative fallback on custom equality+inequality NLP!
	fdRes, err := OptimizeOracle(ConstrainedOracle{
		Eval: func(x []float64) float64 { return (x[0]-2.0)*(x[0]-2.0) + (x[1]-1.0)*(x[1]-1.0) },
		Eq:   func(x []float64) []float64 { return []float64{x[0] + x[1] - 2.0} },
		Ineq: func(x []float64) []float64 { return []float64{x[0]*x[0] - x[1] - 0.25} },
	}, OptimizeRequest{
		Problem:  "custom_fd",
		InitialX: []float64{0.2, 0.2},
		KKTTol:   1e-7,
	})
	if err != nil {
		t.Fatalf("custom FD OptimizeOracle failed: %v", err)
	}
	if !fdRes.KKTStationarityVerified || !fdRes.PrimalDualFeasibleVerified {
		t.Fatalf("unexpected FD SQP result: %+v", fdRes)
	}
}

func TestSQPValidationErrors(t *testing.T) {
	if _, err := Optimize(OptimizeRequest{Problem: "unknown_nlp", InitialX: []float64{1}}); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem, got %v", err)
	}
	if _, err := OptimizeOracle(ConstrainedOracle{}, OptimizeRequest{}); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem for nil oracle, got %v", err)
	}
}
