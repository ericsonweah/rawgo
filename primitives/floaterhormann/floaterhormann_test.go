package floaterhormann

import (
	"math"
	"testing"
)

func TestFloaterHormannOrderHPlusOneConvergenceAndExactPolynomialReproduction(t *testing.T) {
	// 1. Exact reproduction of degree <= d polynomials on arbitrary non-uniform nodes!
	nonUniform := []float64{-1.0, -0.73, -0.31, 0.04, 0.48, 0.79, 1.0}
	d := 3
	w, err := ComputeFloaterHormannWeights(nonUniform, d)
	if err != nil {
		t.Fatalf("ComputeFloaterHormannWeights: %v", err)
	}
	poly := func(x float64) float64 { return 2.5*x*x*x - 1.7*x*x + 0.9*x - 4.2 }
	vals := make([]float64, len(nonUniform))
	for i, x := range nonUniform {
		vals[i] = poly(x)
	}
	for j := 0; j <= 200; j++ {
		x := -1.0 + 2.0*float64(j)/200.0
		got := EvalBarycentric(nonUniform, vals, w, x)
		if math.Abs(got-poly(x)) > 1e-12 {
			t.Fatalf("expected exact cubic reproduction at x=%f: got %.15f want %.15f", x, got, poly(x))
		}
	}

	// 2. O(h^{d+1}) convergence on Runge function 1/(1 + 25x^2) on equispaced nodes as N doubles (16 -> 32 -> 64)
	runge := func(x float64) float64 { return 1.0 / (1.0 + 25.0*x*x) }
	var errs []float64
	for _, n := range []int{16, 32, 64} {
		nodes := make([]float64, n+1)
		fvals := make([]float64, n+1)
		for k := 0; k <= n; k++ {
			x := -1.0 + 2.0*float64(k)/float64(n)
			nodes[k] = x
			fvals[k] = runge(x)
		}
		fw, err := ComputeFloaterHormannWeights(nodes, 3)
		if err != nil {
			t.Fatalf("weights n=%d: %v", n, err)
		}
		maxE := 0.0
		for j := 0; j <= 1000; j++ {
			x := -1.0 + 2.0*float64(j)/1000.0
			maxE = max(maxE, math.Abs(runge(x)-EvalBarycentric(nodes, fvals, fw, x)))
		}
		errs = append(errs, maxE)
	}
	if !(errs[1] < errs[0]/5.0 && errs[2] < errs[1]/10.0) {
		t.Fatalf("expected rapid O(h^4) decay on equispaced Runge grid, got errs=%v", errs)
	}
}

func TestSolveFloaterHormannPresets(t *testing.T) {
	optRep, err := SolveFloaterHormann(PresetFloaterHormannSpec("certified_floaterhormann_polefree_optimal", "fh-finops-01"))
	if err != nil || optRep.Verdict != "CERTIFIED_FLOATERHORMANN_POLEFREE_OPTIMAL" || !optRep.GateFloaterHormannSafe || optRep.PrimitiveOrdinal != 508 {
		t.Fatalf("unexpected optimal report: %+v err=%v", optRep, err)
	}
	if !optRep.StrictlyAlternatingWeightsOK || !optRep.GuaranteedPoleFreeRealLineOK || !optRep.HighOrderRungeDefeatedOK || optRep.MinRungeSuppressionRatio < 10.0 {
		t.Fatalf("expected strong Runge suppression & pole-free invariants: %+v", optRep)
	}

	warnRep, err := SolveFloaterHormann(PresetFloaterHormannSpec("elevated_floaterhormann_margin_warn", "fh-finops-warn"))
	if err != nil || warnRep.Verdict != "WARN_FLOATERHORMANN_BUDGET_MARGIN" || !warnRep.GateFloaterHormannSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := SolveFloaterHormann(PresetFloaterHormannSpec("critical_floaterhormann_overcap", "fh-finops-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_FLOATERHORMANN_BUDGET_EXCEEDED" || critRep.GateFloaterHormannSafe {
		t.Fatalf("unexpected critical report: %+v err=%v", critRep, err)
	}
}
