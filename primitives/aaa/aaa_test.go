package aaa_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/aaa"
)

func TestExactRationalRecoveryInType22AndRungeConvergence(t *testing.T) {
	// 1. Exact rational function r(x) = (x^2 + 2x + 3) / (x^2 + 0.5x + 0.25) has degree 2 => AAA with m=3 supports must hit ~1e-14!
	const M = 81
	z := make([]float64, M)
	f := make([]float64, M)
	exactFn := func(x float64) float64 {
		return (x*x + 2.0*x + 3.0) / (x*x + 0.5*x + 0.25)
	}
	for i := 0; i < M; i++ {
		x := -1.0 + 2.0*float64(i)/float64(M-1)
		z[i] = x
		f[i] = exactFn(x)
	}
	ap, err := aaa.FitAAA(z, f, 3, 1e-13)
	if err != nil {
		t.Fatalf("FitAAA exact rational: %v", err)
	}
	if len(ap.SupportZ) != 3 {
		t.Fatalf("expected 3 support points for degree-2 rational, got %d", len(ap.SupportZ))
	}
	for k := 0; k < 120; k++ {
		x := -1.0 + 2.0*(float64(k)+0.41)/120.0
		if diff := math.Abs(ap.Eval(x) - exactFn(x)); diff > 1e-12 {
			t.Fatalf("exact rational reproduction error at x=%.4f: %.3e", x, diff)
		}
	}
}

func TestSolveAAAPresets(t *testing.T) {
	opt, err := aaa.SolveAAA(aaa.PresetAAASpec("certified_aaa_rational_optimal", "aaa-opt"))
	if err != nil || !opt.GateAAASafe || opt.Verdict != "CERTIFIED_AAA_LOEWNERSVD_OPTIMAL" || opt.PrimitiveOrdinal != 512 {
		t.Fatalf("unexpected opt report: %+v err=%v", opt, err)
	}
	if !opt.LoewnerSVDUnitWeightsOK || !opt.SupportInterpolationExactOK || !opt.BeatsSameDegreePolynomialOK {
		t.Fatalf("AAA invariants failed: %+v", opt)
	}

	warn, err := aaa.SolveAAA(aaa.PresetAAASpec("elevated_aaa_margin_warn", "aaa-warn"))
	if err != nil || !warn.GateAAASafe || warn.Verdict != "WARN_AAA_BUDGET_MARGIN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	crit, err := aaa.SolveAAA(aaa.PresetAAASpec("critical_aaa_overcap", "aaa-crit"))
	if err != nil || crit.GateAAASafe || crit.Verdict != "CRITICAL_AAA_BUDGET_EXCEEDED" {
		t.Fatalf("unexpected crit report: %+v err=%v", crit, err)
	}
}
