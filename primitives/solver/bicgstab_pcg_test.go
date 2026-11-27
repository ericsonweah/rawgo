package solver

import "testing"

func TestSolveILU0BiCGSTABNonSymmetric(t *testing.T) {
	n := 16
	a := make([][]float64, n)
	b := make([]float64, n)
	for i := 0; i < n; i++ {
		a[i] = make([]float64, n)
		a[i][i] = 4.5
		if i > 0 {
			a[i][i-1] = -1.4
		}
		if i+1 < n {
			a[i][i+1] = -0.6
		}
		b[i] = 1.0 + 0.2*float64(i)
	}
	rep, err := SolveILU0BiCGSTAB(a, b, 100, 1e-12)
	if err != nil {
		t.Fatalf("SolveILU0BiCGSTAB failed: %v", err)
	}
	if !rep.Converged || !rep.ZeroFillSparsityVerified || !rep.LocalMRStabilizationVerified {
		t.Fatalf("unexpected BiCGSTAB report: %+v", rep)
	}
}
