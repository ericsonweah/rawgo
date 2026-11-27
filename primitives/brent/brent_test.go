package brent

import "testing"

func TestSolveBrentEquilibriumPresets(t *testing.T) {
	t.Run("certified_brent_parabolic_equilibrium_optimal", func(t *testing.T) {
		spec := PresetBrentSpec("certified_brent_parabolic_equilibrium_optimal", "prod-4tier-brent")
		rep, err := SolveBrentEquilibrium(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_BRENT_SUPERLINEAR_OPTIMAL" || !rep.GateBrentSafe {
			t.Fatalf("expected CERTIFIED_BRENT_SUPERLINEAR_OPTIMAL, got %+v", rep)
		}
		if rep.TotalParabolicSteps <= rep.TotalGoldenSectionSteps || !rep.DekkerZeroinVerified || !rep.StationarityVerified {
			t.Fatalf("expected parabolic steps > golden steps and Dekker-Brent root verified, got %+v", rep)
		}
	})

	t.Run("cusp_golden_fallback_tight_budget_warn", func(t *testing.T) {
		spec := PresetBrentSpec("cusp_golden_fallback_tight_budget_warn", "warn-cusp-brent")
		rep, err := SolveBrentEquilibrium(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_GOLDEN_FALLBACKS_OR_CAP_TIGHT" || !rep.GateBrentSafe {
			t.Fatalf("expected WARN_GOLDEN_FALLBACKS_OR_CAP_TIGHT, got %+v", rep)
		}
	})

	t.Run("surge_tariff_unbracketed_or_cap_breach", func(t *testing.T) {
		spec := PresetBrentSpec("surge_tariff_unbracketed_or_cap_breach", "breach-surge-brent")
		rep, err := SolveBrentEquilibrium(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_BRENT_BUDGET_OR_BRACKET_BREACH" || rep.GateBrentSafe {
			t.Fatalf("expected VIOLATED_BRENT_BUDGET_OR_BRACKET_BREACH, got %+v", rep)
		}
	})
}
