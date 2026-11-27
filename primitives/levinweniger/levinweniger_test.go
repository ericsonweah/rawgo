package levinweniger_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/levinweniger"
)

func TestWenigerDeltaPrecisionAndOrdinal588(t *testing.T) {
	if levinweniger.PrimitiveOrdinal != 588 {
		t.Fatalf("expected ordinal 588, got %d", levinweniger.PrimitiveOrdinal)
	}

	cases := []struct {
		preset   string
		verdict  string
		gateSafe bool
	}{
		{"levin_weniger_delta_equilibrium", "EQUILIBRIUM_CERTIFIED", true},
		{"levin_weniger_delta_elevated_warn", "ELEVATED_SERIES_WARN", true},
		{"levin_weniger_delta_overcap_breach", "BUDGET_CAP_BREACH", false},
	}
	for _, tc := range cases {
		rep, err := levinweniger.SolveLevinWeniger(
			levinweniger.PresetLevinWenigerSpec(tc.preset, "test-"+tc.preset),
		)
		if err != nil {
			t.Fatalf("SolveLevinWeniger(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateLevinWenigerSafe != tc.gateSafe {
			t.Fatalf("preset %s: got %s/%v, want %s/%v",
				tc.preset, rep.Verdict, rep.GateLevinWenigerSafe, tc.verdict, tc.gateSafe)
		}
		if !rep.PosterioriBoundsAllOK || !rep.WenigerOutperformsAllOK {
			t.Fatalf("preset %s failed mathematical invariants: %+v", tc.preset, rep)
		}
		if rep.MaxWenigerAbsErr > 1e-12 {
			t.Fatalf("expected MaxWenigerAbsErr <= 1e-12, got %.3e", rep.MaxWenigerAbsErr)
		}
		if rep.MinGainOverPartialSumRatio < 1e8 {
			t.Fatalf("expected MinGainOverPartialSumRatio >= 1e8, got %.3e", rep.MinGainOverPartialSumRatio)
		}
	}
}
