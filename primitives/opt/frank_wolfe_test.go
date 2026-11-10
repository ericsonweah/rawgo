package opt

import (
	"math"
	"testing"
)

func TestSolveFrankWolfeConditionalGradientVsSimplexQP(t *testing.T) {
	q := [][]float64{
		{4.0, 0.6, 0.2, 0.1},
		{0.6, 3.0, 0.4, 0.2},
		{0.2, 0.4, 5.0, 0.5},
		{0.1, 0.2, 0.5, 4.5},
	}
	c := []float64{-2.8, -2.5, -0.4, -0.2}

	fwRep, err := SolveFrankWolfeConditionalGradient("simplex", q, c, 1.0, 200, 1e-10)
	if err != nil {
		t.Fatalf("SolveFrankWolfeConditionalGradient failed: %v", err)
	}
	pgdRes, err := SolveSimplexQP(q, c, 500, 1e-10)
	if err != nil {
		t.Fatalf("SolveSimplexQP failed: %v", err)
	}
	if !fwRep.DomainFeasibilityVerified || !fwRep.LinearOracleExactnessVerified || !fwRep.JaggiDualityGapVerified {
		t.Fatalf("expected all Frank-Wolfe certificates true, got %+v", fwRep)
	}
	if math.Abs(fwRep.PrimalObjective-pgdRes.Objective) > 1e-7 {
		t.Fatalf("expected FW objective %v to match projected-GD objective %v", fwRep.PrimalObjective, pgdRes.Objective)
	}
}
