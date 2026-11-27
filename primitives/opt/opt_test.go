package opt

import (
	"math"
	"testing"
)

func TestHungarianAssignmentSimplexQPBoxQPAndLogBarrierInteriorPoint(t *testing.T) {
	// 1. Kuhn-Munkres Hungarian 4x4 assignment
	cost := [][]float64{
		{90, 75, 75, 80},
		{35, 85, 55, 65},
		{125, 95, 90, 105},
		{45, 110, 95, 115},
	}
	// Optimal matching:
	// Worker 0 -> Task 3 (80) or Task 1 (75)
	// Let's check exact minimum cost = 75 (W0->T1) + 65 (W1->T3) + 90 (W2->T2) + 45 (W3->T0) = 275
	res, err := SolveHungarianAssignment(cost)
	if err != nil {
		t.Fatalf("SolveHungarianAssignment: %v", err)
	}
	if math.Abs(res.TotalCost-275.0) > 1e-9 {
		t.Fatalf("expected optimal assignment cost 275, got %f (assign=%v)", res.TotalCost, res.Assignment)
	}

	// 2. Duchi Simplex Projection & Simplex QP
	// Minimize 0.5 * (x0^2 + x1^2 + x2^2) - (0.8*x0 + 0.2*x1 + 0.0*x2) s.t. x >= 0, sum(x)=1
	// Equivalently: project v = [0.8, 0.2, 0.0] onto the unit simplex -> [0.8, 0.2, 0.0]
	q := [][]float64{
		{1, 0, 0},
		{0, 1, 0},
		{0, 0, 1},
	}
	c := []float64{-0.8, -0.2, 0.0}
	qpRes, err := SolveSimplexQP(q, c, 300, 1e-10)
	if err != nil {
		t.Fatalf("SolveSimplexQP: %v", err)
	}
	if math.Abs(qpRes.X[0]-0.8) > 1e-5 || math.Abs(qpRes.X[1]-0.2) > 1e-5 || math.Abs(qpRes.X[2]) > 1e-5 {
		t.Fatalf("unexpected SimplexQP solution: %+v", qpRes)
	}

	// 3. Box-Constrained QP: minimize 0.5*(x0-3)^2 + 0.5*(x1+2)^2 over [0, 2] x [-1, 1]
	// Unconstrained minimum is (3, -2); clamped onto box is (2, -1).
	qBox := [][]float64{{1, 0}, {0, 1}}
	cBox := []float64{-3, 2}
	boxRes, err := SolveBoxQP(qBox, cBox, []float64{0, -1}, []float64{2, 1}, 200, 1e-10)
	if err != nil {
		t.Fatalf("SolveBoxQP: %v", err)
	}
	if math.Abs(boxRes.X[0]-2.0) > 1e-6 || math.Abs(boxRes.X[1]-(-1.0)) > 1e-6 {
		t.Fatalf("unexpected BoxQP solution: %+v", boxRes)
	}

	// 4. Logarithmic-Barrier Interior-Point Solver:
	// Minimize 0.5*(x0^2 + x1^2) - 2*x0 - 2*x1 subject to x0 + x1 <= 2, -x0 <= 0, -x1 <= 0
	// Unconstrained minimum is (2, 2); active boundary x0 + x1 = 2 gives symmetric optimum (1, 1).
	aIneq := [][]float64{
		{1, 1},
		{-1, 0},
		{0, -1},
	}
	bIneq := []float64{2, 0, 0}
	ipRes, err := SolveLogBarrierQP(
		[][]float64{{1, 0}, {0, 1}},
		[]float64{-2, -2},
		aIneq,
		bIneq,
		[]float64{0.5, 0.5},
	)
	if err != nil {
		t.Fatalf("SolveLogBarrierQP: %v", err)
	}
	if math.Abs(ipRes.X[0]-1.0) > 0.02 || math.Abs(ipRes.X[1]-1.0) > 0.02 {
		t.Fatalf("expected interior-point solution near (1, 1), got %+v", ipRes)
	}
}
