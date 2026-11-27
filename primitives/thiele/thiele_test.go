package thiele_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/thiele"
)

func TestThieleExactDegree2RationalReproductionAndWallisParity(t *testing.T) {
	// Exact rational r(x) = (3 + 2x + 5x^2) / (2 - 0.5x + x^2) has rational type (2,2),
	// so Thiele's continued fraction must reproduce r(x) to machine precision in <= 5 support nodes!
	exactR := func(x float64) float64 {
		return (3.0 + 2.0*x + 5.0*x*x) / (2.0 - 0.5*x + x*x)
	}
	xs := make([]float64, 41)
	ys := make([]float64, 41)
	for i := range xs {
		xs[i] = -1.0 + 2.0*float64(i)/40.0
		ys[i] = exactR(xs[i])
	}

	cf, err := thiele.FitGreedyThiele(xs, ys, 7, 1e-13)
	if err != nil {
		t.Fatalf("FitGreedyThiele: %v", err)
	}
	if len(cf.Coeffs) > 5 {
		t.Fatalf("expected exact type-(2,2) rational reproduction in <= 5 nodes, used %d", len(cf.Coeffs))
	}
	for s := 0; s <= 100; s++ {
		x := -1.0 + 2.0*float64(s)/100.0
		vw, nd := cf.EvalWallis(x)
		vb := cf.EvalBackward(x)
		want := exactR(x)
		if math.Abs(vw-want) > 1e-11 || math.Abs(vb-want) > 1e-11 || nd <= 0.05 {
			t.Fatalf("x=%.3f: vw=%.12f vb=%.12f want=%.12f normDenom=%.4f", x, vw, vb, want, nd)
		}
	}
}

func TestThielePresetsAndDeterminism(t *testing.T) {
	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_thiele_optimal", "CERTIFIED_THIELE_CONTFAC_OPTIMAL", true},
		{"elevated_thiele_margin_warn", "WARN_THIELE_BUDGET_MARGIN", false},
		{"critical_thiele_overcap", "CRITICAL_THIELE_BUDGET_EXCEEDED", false},
	}
	for _, tc := range cases {
		spec := thiele.PresetThieleSpec(tc.preset, "plan-"+tc.preset)
		r1, err := thiele.SolveThiele(spec)
		if err != nil {
			t.Fatalf("SolveThiele(%s): %v", tc.preset, err)
		}
		r2, err := thiele.SolveThiele(spec)
		if err != nil {
			t.Fatalf("SolveThiele(%s) replay: %v", tc.preset, err)
		}
		if r1.Verdict != tc.wantVerdict || r1.GateThieleSafe != tc.wantSafe {
			t.Fatalf("%s: got verdict=%s safe=%v (spend=%.2f/%.2f util=%.1f%%), want %s/%v",
				tc.preset, r1.Verdict, r1.GateThieleSafe, r1.TotalSettledSpendUSD, r1.WindowBudgetCapUSD, r1.SpendUtilizationPct, tc.wantVerdict, tc.wantSafe)
		}
		if !r1.SupportInterpolationExactOK || !r1.WallisContinuantsExactOK || !r1.DenominatorPoleFreeAllOK {
			t.Fatalf("%s: expected all Thiele mathematical proof flags true: %+v", tc.preset, r1)
		}
		if r1.MinGainRatioOverPoly <= 5.0 {
			t.Fatalf("%s: expected continued fraction to beat uniform Newton polynomial significantly, minGain=%.2f", tc.preset, r1.MinGainRatioOverPoly)
		}
		if r1.ProofDigestSHA256 != r2.ProofDigestSHA256 || r1.PrimitiveOrdinal != 516 {
			t.Fatalf("%s: non-deterministic digest or wrong ordinal: %+v", tc.preset, r1)
		}
	}
}
