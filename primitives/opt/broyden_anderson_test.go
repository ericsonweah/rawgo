package opt

import (
	"math"
	"testing"
)

func TestSolveNonlinearBroydenAndersonCompanion(t *testing.T) {
	rep, err := SolveNonlinearBroydenAnderson(
		[]float64{0.5, 0.5, 0.5},
		func(x []float64) []float64 {
			return []float64{
				0.35*math.Cos(x[1]*x[2]) + 0.5,
				0.25*math.Sin(x[0]+x[2]) + 0.4,
				0.30*math.Exp(-x[0]*x[1]) + 0.2,
			}
		},
		4,
		1e-11,
	)
	if err != nil {
		t.Fatalf("SolveNonlinearBroydenAnderson: %v", err)
	}
	if !rep.InverseSecantVerified || !rep.SolutionsAgreeVerified {
		t.Fatalf("unexpected companion Broyden/Anderson report: %+v", rep)
	}
}
