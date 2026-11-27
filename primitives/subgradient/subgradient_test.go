package subgradient

import "testing"

func TestOptimizeSubgradientPolyakPresets(t *testing.T) {
	t.Run("certified_polyak_subgradient_optimal", func(t *testing.T) {
		spec := PresetSubgradientSpec("certified_polyak_subgradient_optimal", "prod-polyak-spend")
		rep, err := OptimizeSubgradientPolyak(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_POLYAK_SUBGRADIENT_OPTIMAL" || !rep.GateSubgradSafe {
			t.Fatalf("expected CERTIFIED_POLYAK_SUBGRADIENT_OPTIMAL, got %+v", rep)
		}
		if !rep.DualLowerBoundVerified || !rep.PolyakGapConverged || !rep.CreaseEquilibriumVerified {
			t.Fatalf("expected dual lower bound, Polyak gap, and crease equilibrium verified: %+v", rep)
		}
	})

	t.Run("kink_zigzag_tight_cap_warn", func(t *testing.T) {
		spec := PresetSubgradientSpec("kink_zigzag_tight_cap_warn", "tight-polyak-spend")
		rep, err := OptimizeSubgradientPolyak(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_KINK_OSCILLATION_OR_CAP_TIGHT" || !rep.GateSubgradSafe {
			t.Fatalf("expected WARN_KINK_OSCILLATION_OR_CAP_TIGHT, got %+v", rep)
		}
	})

	t.Run("surge_surcharge_cap_breach", func(t *testing.T) {
		spec := PresetSubgradientSpec("surge_surcharge_cap_breach", "surge-polyak-spend")
		rep, err := OptimizeSubgradientPolyak(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_SUBGRADIENT_CAP_BREACH" || rep.GateSubgradSafe {
			t.Fatalf("expected VIOLATED_SUBGRADIENT_CAP_BREACH, got %+v", rep)
		}
	})
}
