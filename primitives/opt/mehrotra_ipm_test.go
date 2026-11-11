package opt

import (
	"math"
	"testing"
)

func TestSolveLinearProgramMehrotraIPMInOpt(t *testing.T) {
	rep, err := SolveLinearProgramMehrotraIPM(
		[]float64{-3, -5, -4},
		[][]float64{
			{2, 3, 0},
			{0, 2, 5},
			{3, 2, 4},
		},
		[]float64{8, 10, 15},
	)
	if err != nil {
		t.Fatalf("SolveLinearProgramMehrotraIPM failed: %v", err)
	}
	if !rep.ComplementarySlacknessVerified || !rep.StrongDualityZeroGapVerified || math.Abs(rep.PrimalObjective - -765.0/41.0) > 1e-8 {
		t.Fatalf("unexpected Mehrotra IPM report: %+v", rep)
	}
}
