package mehrotra

import (
	"errors"
	"math"
	"testing"
)

func TestMehrotraPredictorCorrectorLPAnalyticalOptimum(t *testing.T) {
	req := BuildKleeMintyAndResourceAllocationBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve LP failed: %v", err)
	}
	if !res.PrimalFeasibilityVerified || !res.DualFeasibilityVerified ||
		!res.ComplementarySlacknessVerified || !res.StrongDualityZeroGapVerified || !res.MonotonicMuReductionVerified {
		t.Fatalf("expected all LP KKT certificates true: %+v", res)
	}
	wantX := []float64{89.0 / 41.0, 50.0 / 41.0, 62.0 / 41.0}
	wantObj := -765.0 / 41.0
	if math.Abs(res.PrimalObjective-wantObj) > 1e-8 || math.Abs(res.DualObjective-wantObj) > 1e-8 {
		t.Fatalf("expected objective %.12f, got primal=%.12f dual=%.12f", wantObj, res.PrimalObjective, res.DualObjective)
	}
	for i, w := range wantX {
		if math.Abs(res.PrimalX[i]-w) > 1e-8 {
			t.Fatalf("x[%d] mismatch: got %.12f want %.12f", i, res.PrimalX[i], w)
		}
	}
	if res.Iterations > 20 {
		t.Fatalf("expected fast quadratic-like predictor-corrector convergence (<= 20 iters), got %d", res.Iterations)
	}
}

func TestMehrotraPredictorCorrectorConvexSimplexQP(t *testing.T) {
	req := BuildMarkowitzSimplexQPBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve QP failed: %v", err)
	}
	if !res.PrimalFeasibilityVerified || !res.DualFeasibilityVerified ||
		!res.ComplementarySlacknessVerified || !res.StrongDualityZeroGapVerified {
		t.Fatalf("expected all QP KKT certificates true: %+v", res)
	}
	sum := res.PrimalX[0] + res.PrimalX[1] + res.PrimalX[2]
	if math.Abs(sum-1.0) > 1e-10 {
		t.Fatalf("expected simplex weights summing to 1, got %.12f", sum)
	}
}

func TestKleeMinty3DCubeFastPolynomialConvergence(t *testing.T) {
	// Classic 3D Klee-Minty cube where Dantzig Simplex visits all 2^3 = 8 vertices,
	// whereas Mehrotra's predictor-corrector cuts straight through the interior!
	// max 4 x1 + 2 x2 + x3  <=>  min -4 x1 - 2 x2 - x3
	// s.t. x1 <= 5
	//      4 x1 + x2 <= 25
	//      8 x1 + 4 x2 + x3 <= 125
	//      x >= 0  => unique optimum x* = (0, 0, 125), obj = -125.
	res, err := Solve(SolveRequest{
		C: []float64{-4, -2, -1},
		AIneq: [][]float64{
			{1, 0, 0},
			{4, 1, 0},
			{8, 4, 1},
		},
		BIneq:         []float64{5, 25, 125},
		MaxIterations: 50,
		Tolerance:     1e-11,
	})
	if err != nil {
		t.Fatalf("Klee-Minty LP failed: %v", err)
	}
	if !res.StrongDualityZeroGapVerified || math.Abs(res.PrimalObjective - -125.0) > 1e-7 {
		t.Fatalf("expected Klee-Minty objective -125.0, got %.10f", res.PrimalObjective)
	}
}

func TestInvalidInputsAndInfeasibleLP(t *testing.T) {
	if _, err := Solve(SolveRequest{}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram, got %v", err)
	}
	// Contradictory equalities x1 + x2 = 1 and x1 + x2 = 2
	_, err := Solve(SolveRequest{
		C:   []float64{1, 1},
		AEq: [][]float64{{1, 1}, {1, 1}},
		BEq: []float64{1, 2},
	})
	if !errors.Is(err, ErrNonConvergent) {
		t.Fatalf("expected ErrNonConvergent on contradictory equalities, got %v", err)
	}
}
