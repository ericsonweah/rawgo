package gausschebyshev

import (
	"math"
	"testing"
)

func TestGaussChebyshevFirstAndSecondKindMomentsAndPresets(t *testing.T) {
	for _, kind := range []int{1, 2} {
		xs, ws, err := ChebyshevNodesAndWeights(kind, 10)
		if err != nil {
			t.Fatalf("kind=%d error: %v", kind, err)
		}
		for d := 0; d <= 19; d++ {
			got := 0.0
			for k := range xs {
				got += ws[k] * math.Pow(xs[k], float64(d))
			}
			want := exactChebyshevMoment(kind, d)
			if math.Abs(got-want) > 1e-11 {
				t.Fatalf("kind=%d d=%d moment mismatch: got %.15f want %.15f", kind, d, got, want)
			}
		}
	}

	opt, err := SolveGaussChebyshev(PresetGaussChebyshevSpec("certified_gauss_chebyshev_arcsine_optimal", "gc-opt"))
	if err != nil {
		t.Fatalf("opt error: %v", err)
	}
	if !opt.GateGaussChebyshevSafe || opt.Verdict != "CERTIFIED_GAUSS_CHEBYSHEV_ARCSINE_OPTIMAL" || !opt.MomentExact2NMinus1OK || !opt.InteriorNodesPiWeightSumOK || !opt.BeatsUniformMidpointRuleOK {
		t.Fatalf("unexpected opt report: %+v", opt)
	}

	warn, err := SolveGaussChebyshev(PresetGaussChebyshevSpec("arcsine_endpoint_surge_near_cap_warn", "gc-warn"))
	if err != nil {
		t.Fatalf("warn error: %v", err)
	}
	if !warn.GateGaussChebyshevSafe || warn.Verdict != "WARN_GAUSS_CHEBYSHEV_ENDPOINT_NEAR_CAP" || warn.ClampedSpendRingPct < 75 || warn.ClampedSpendRingPct >= 100 {
		t.Fatalf("unexpected warn report: verdict=%s safe=%v ring=%d (spend=%.2f/%.2f)", warn.Verdict, warn.GateGaussChebyshevSafe, warn.ClampedSpendRingPct, warn.TotalSettledSpendUSD, warn.WindowBudgetCapUSD)
	}

	breach, err := SolveGaussChebyshev(PresetGaussChebyshevSpec("critical_chebyshev_arcsine_cap_breach", "gc-breach"))
	if err != nil {
		t.Fatalf("breach error: %v", err)
	}
	if breach.GateGaussChebyshevSafe || breach.Verdict != "BREACH_GAUSS_CHEBYSHEV_BUDGET_EXCEEDED" || breach.ClampedSpendRingPct != 100 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
