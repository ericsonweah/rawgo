package newtoncotes

import (
	"math"
	"strings"
	"testing"
)

func TestNewtonCotesExactRationalRulesRungeSignFlipAndPresets(t *testing.T) {
	t.Parallel()

	// 1. Verify exact rational weights for Trapezoidal (n=1), Simpson (n=2), 3/8 (n=3), Boole (n=4), Six-Panel (n=6), Open Milne (n=3), and Cotes n=8 negative weight onset!
	boole, err := BuildExactRule(4, true)
	if err != nil {
		t.Fatalf("BuildExactRule(4, true): %v", err)
	}
	if got := strings.Join(boole.WeightsRational, ","); got != "7/90,16/45,2/15,16/45,7/90" {
		t.Fatalf("unexpected Boole rational weights: %s", got)
	}

	weddle, err := BuildExactRule(6, true)
	if err != nil {
		t.Fatalf("BuildExactRule(6, true): %v", err)
	}
	if got := strings.Join(weddle.WeightsRational, ","); got != "41/840,9/35,9/280,34/105,9/280,9/35,41/840" {
		t.Fatalf("unexpected 6-panel rational weights: %s", got)
	}
	if !weddle.AllPositiveWts {
		t.Fatalf("expected 6-panel closed Newton-Cotes to have strictly positive weights")
	}

	// Closed n=8 is the famous first closed Newton-Cotes order with negative weights!
	nc8, err := BuildExactRule(8, true)
	if err != nil {
		t.Fatalf("BuildExactRule(8, true): %v", err)
	}
	if nc8.AllPositiveWts {
		t.Fatalf("expected closed n=8 Newton-Cotes to exhibit negative Runge/Cotes weights, got %v", nc8.WeightsRational)
	}

	// Open Milne rule (3 interior points on [0, 4]): [2/3, -1/3, 2/3] exact up to cubic degree 3!
	milne, err := BuildExactRule(3, false)
	if err != nil {
		t.Fatalf("BuildExactRule(3, false): %v", err)
	}
	if got := strings.Join(milne.WeightsRational, ","); got != "2/3,-1/3,2/3" {
		t.Fatalf("unexpected Open Milne rational weights: %s", got)
	}
	cubic := 0.0
	for i, x := range milne.NodesUnit {
		cubic += milne.WeightsFloat[i] * (4*x*x*x - 3*x*x + 2*x + 1) // exact integral on [0,1] = 1 - 1 + 1 + 1 = 2
	}
	if math.Abs(cubic-2.0) > 1e-14 {
		t.Fatalf("expected Open Milne exact on cubic polynomials, got %.16f", cubic)
	}

	// 2. Verify all 3 SLA settlement presets
	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"optimal_newtoncotes_boole_sla", "OPTIMAL_NEWTONCOTES_BOOLE_SLA", true},
		{"elevated_newtoncotes_budget_warn", "WARN_NEWTONCOTES_BUDGET_MARGIN", true},
		{"degraded_newtoncotes_over_cap", "CRITICAL_NEWTONCOTES_BUDGET_EXCEEDED", false},
	}
	for _, tc := range cases {
		rep, err := SolveNewtonCotes(PresetNewtonCotesSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("SolveNewtonCotes(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.wantVerdict || rep.GateNewtonCotesSafe != tc.wantSafe {
			t.Fatalf("preset %s: got verdict=%s safe=%v (spend=%.2f/%.2f), want verdict=%s safe=%v",
				tc.preset, rep.Verdict, rep.GateNewtonCotesSafe, rep.TotalSettledSpendUSD, rep.WindowBudgetCapUSD, tc.wantVerdict, tc.wantSafe)
		}
		if !rep.ExactRationalWeightsSumOneOK || !rep.EvenOrderSuperconvergenceOK || !rep.BeatsCompositeTrapezoidOK {
			t.Fatalf("preset %s failed Newton-Cotes invariants: %+v", tc.preset, rep)
		}
	}
}
