package barycentric

import (
	"math"
	"testing"
)

func TestBarycentric500thMilestonePresetsLebesgueAndSpectralExactness(t *testing.T) {
	t.Parallel()

	if MilestoneOrdinal != 500 {
		t.Fatalf("expected MilestoneOrdinal == 500, got %d", MilestoneOrdinal)
	}

	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"milestone500_barycentric_spectral_optimal", "MILESTONE_500_BARYCENTRIC_OPTIMAL", true},
		{"elevated_barycentric_elasticity_warn", "WARN_BARYCENTRIC_ELASTICITY_DRIFT", true},
		{"critical_barycentric_runge_cap", "CRITICAL_BARYCENTRIC_CAP_EXCEEDED", false},
	}

	for _, tc := range cases {
		rep, err := SolveBarycentric(PresetBarycentricSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("SolveBarycentric(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.wantVerdict || rep.GateBarycentricSafe != tc.wantSafe {
			t.Fatalf("preset %s: got verdict=%s safe=%v (spend=%.2f/%.2f), want verdict=%s safe=%v",
				tc.preset, rep.Verdict, rep.GateBarycentricSafe, rep.TotalSettledSpendUSD, rep.WindowBudgetCapUSD, tc.wantVerdict, tc.wantSafe)
		}
		if !rep.PartitionOfUnityExactOK || !rep.LogarithmicLebesgueBoundOK || !rep.RungePhenomenonDefeatedOK || !rep.SpectralDiffMatrixExactPolyOK {
			t.Fatalf("preset %s failed Barycentric invariants: %+v", tc.preset, rep)
		}
		if rep.RungeSuppressionFactor < 5.0 {
			t.Fatalf("expected >= 5x Runge error suppression vs equispaced, got %.2fx", rep.RungeSuppressionFactor)
		}
	}

	// Verify spectral interpolation & Clenshaw-Curtis integration accuracy to machine precision on smooth exp(x)*cos(2x) over [-1, 1]
	smoothFn := func(x float64) float64 { return math.Exp(x) * math.Cos(2*x) }
	ci, err := NewChebyshevInterpolant(24, -1.0, 1.0, smoothFn)
	if err != nil {
		t.Fatalf("NewChebyshevInterpolant: %v", err)
	}
	for s := 0; s <= 100; s++ {
		x := -1.0 + 2.0*float64(s)/100.0
		if diff := math.Abs(ci.Eval(x) - smoothFn(x)); diff > 1e-13 {
			t.Fatalf("smooth spectral interpolation error %.3e at x=%.2f exceeded 1e-13", diff, x)
		}
	}
	// Exact integral of e^x cos(2x) dx = e^x (cos(2x) + 2 sin(2x)) / 5
	anti := func(x float64) float64 { return math.Exp(x) * (math.Cos(2*x) + 2*math.Sin(2*x)) / 5.0 }
	wantInt := anti(1.0) - anti(-1.0)
	if errInt := math.Abs(ci.ClenshawCurtisIntegral() - wantInt); errInt > 1e-13 {
		t.Fatalf("Clenshaw-Curtis spectral integral error %.3e exceeded 1e-13", errInt)
	}
}
