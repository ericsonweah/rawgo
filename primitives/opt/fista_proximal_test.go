package opt

import (
	"math"
	"testing"
)

func TestSolveCompositeFISTAVsADMMLasso(t *testing.T) {
	const m, n = 24, 12
	a := make([][]float64, m)
	for i := 0; i < m; i++ {
		a[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			a[i][j] = math.Cos(float64((i+1)*(j+2))*0.33) / math.Sqrt(float64(m))
		}
	}
	b := make([]float64, m)
	for i := 0; i < m; i++ {
		b[i] = 1.8*a[i][2] - 1.3*a[i][8]
	}
	rep, err := SolveCompositeFISTA(a, b, 0.05, 1500, 1e-10)
	if err != nil {
		t.Fatalf("SolveCompositeFISTA failed: %v", err)
	}
	if !rep.QuadraticMajorantVerified || !rep.SubdifferentialKKTVerified {
		t.Fatalf("unexpected FISTA companion report: %+v", rep)
	}
	admmRep, err := SolveLassoADMM(a, b, 0.05, 1500)
	if err != nil {
		t.Fatalf("SolveLassoADMM failed: %v", err)
	}
	if math.Abs(rep.FinalObjective-admmRep.FinalObjective) > 1e-4 {
		t.Fatalf("FISTA objective %g diverged from ADMM %g", rep.FinalObjective, admmRep.FinalObjective)
	}
}
