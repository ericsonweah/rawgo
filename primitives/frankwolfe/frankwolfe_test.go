package frankwolfe

import (
	"math"
	"testing"
)

func TestFrankWolfeSimplexAwayStepL1LassoAndTraceBallCompletion(t *testing.T) {
	// 1. Simplex QP via Away-Step Frank-Wolfe (boundary face optimum -> linear convergence to < 1e-10 gap!)
	Q, c := BuildPortfolioSimplexBenchmark()
	simRes, err := Solve(OptimizeRequest{
		Domain:        "simplex",
		Variant:       "away",
		Radius:        1.0,
		QuadraticQ:    Q,
		LinearC:       c,
		Tolerance:     1e-10,
		MaxIterations: 200,
	})
	if err != nil {
		t.Fatalf("simplex Away-Step FW failed: %v", err)
	}
	if !simRes.DomainFeasibilityVerified || !simRes.LinearOracleExactnessVerified || !simRes.JaggiDualityGapVerified || !simRes.MonotoneDescentVerified {
		t.Fatalf("expected all simplex FW certificates true, got %+v", simRes)
	}
	if simRes.FrankWolfeGap > 1e-10 || simRes.ActiveAtomsCount != 2 {
		t.Fatalf("expected sparse 2-atom boundary solution with FW gap <= 1e-10, got %+v", simRes)
	}

	// 2. L1-Ball Projection-Free Lasso Regression
	A := [][]float64{
		{1.0, 0.2, -0.1, 0.0},
		{0.3, 1.1, 0.0, 0.2},
		{-0.2, 0.4, 1.0, -0.1},
		{0.5, -0.3, 0.2, 1.2},
		{0.8, 0.1, -0.4, 0.3},
	}
	b := []float64{2.0, -1.5, 0.1, 0.05, 1.6}
	l1Res, err := Solve(OptimizeRequest{
		Domain:        "l1_ball",
		Variant:       "away",
		Radius:        2.5,
		DesignA:       A,
		TargetB:       b,
		Tolerance:     1e-9,
		MaxIterations: 300,
	})
	if err != nil {
		t.Fatalf("l1_ball Away-Step FW failed: %v", err)
	}
	if !l1Res.DomainFeasibilityVerified || !l1Res.LinearOracleExactnessVerified || !l1Res.JaggiDualityGapVerified || l1Res.FrankWolfeGap > 1e-9 {
		t.Fatalf("unexpected l1_ball FW result: %+v", l1Res)
	}

	// 3. Nuclear-Norm Trace-Ball Low-Rank Matrix Completion
	uTrue := []float64{1.0, -0.5, 0.8, 1.2}
	vTrue := []float64{0.7, 1.1, -0.6, 0.9}
	M := make([][]float64, 4)
	mask := make([][]bool, 4)
	for i := 0; i < 4; i++ {
		M[i] = make([]float64, 4)
		mask[i] = make([]bool, 4)
		for j := 0; j < 4; j++ {
			M[i][j] = uTrue[i] * vTrue[j]
			mask[i][j] = !(i == 1 && j == 2) && !(i == 3 && j == 0)
		}
	}
	_, sTrue, _ := thinJacobiSVD(M)
	traceRes, err := Solve(OptimizeRequest{
		Domain:        "trace_ball",
		Radius:        sTrue[0],
		TargetMatrix:  M,
		ObservedMask:  mask,
		Tolerance:     1e-8,
		MaxIterations: 500,
	})
	if err != nil {
		t.Fatalf("trace_ball FW failed: %v", err)
	}
	if !traceRes.DomainFeasibilityVerified || !traceRes.LinearOracleExactnessVerified || !traceRes.JaggiDualityGapVerified || !traceRes.MonotoneDescentVerified {
		t.Fatalf("expected trace_ball certificates true, got %+v", traceRes)
	}
	if traceRes.RecoveredRank != 1 || math.Abs(traceRes.SolutionMatrix[1][2]-M[1][2]) > 1e-2 {
		t.Fatalf("expected rank-1 recovery of missing entry M[1][2]=%v, got rank=%d pred=%v", M[1][2], traceRes.RecoveredRank, traceRes.SolutionMatrix[1][2])
	}

	// 4. Negative check
	if _, err := Solve(OptimizeRequest{Domain: "unknown"}); err == nil {
		t.Fatalf("expected error on unsupported domain")
	}
}
