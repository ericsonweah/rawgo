package control

import "testing"

func TestSolveInfiniteHorizonLQRCARE(t *testing.T) {
	a := [][]float64{
		{0, 1},
		{4.0, -0.2}, // open-loop unstable
	}
	b := [][]float64{{0}, {1.0}}
	q := [][]float64{{10, 0}, {0, 2}}
	r := [][]float64{{0.5}}
	rep, err := SolveInfiniteHorizonLQRCARE(a, b, q, r)
	if err != nil {
		t.Fatalf("SolveInfiniteHorizonLQRCARE failed: %v", err)
	}
	if !rep.RiccatiResidualVerified || !rep.ClosedLoopHurwitzVerified {
		t.Fatalf("expected CARE residual & Hurwitz closed-loop certificates: %+v", rep)
	}
}
