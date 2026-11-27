package neldermead

import "testing"

func TestOptimizeNelderMeadTunerPresets(t *testing.T) {
	t.Run("certified_nelder_mead_simplex_optimal", func(t *testing.T) {
		spec := PresetNelderMeadSpec("certified_nelder_mead_simplex_optimal", "prod-4knob-nm")
		rep, err := OptimizeNelderMeadTuner(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_NELDER_MEAD_SIMPLEX_OPTIMAL" || !rep.GateTunerSafe {
			t.Fatalf("expected CERTIFIED_NELDER_MEAD_SIMPLEX_OPTIMAL, got %+v", rep)
		}
		if !rep.SimplexDiameterConverged || !rep.CompassStationaryVerified || !rep.LatencySLASatisfiedOK {
			t.Fatalf("expected simplex diameter, compass stationarity, and SLA verified: %+v", rep)
		}
	})

	t.Run("narrow_valley_shrink_or_budget_warn", func(t *testing.T) {
		spec := PresetNelderMeadSpec("narrow_valley_shrink_or_budget_warn", "valley-warn-nm")
		rep, err := OptimizeNelderMeadTuner(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_SHRINK_STEPS_OR_BUDGET_TIGHT" || !rep.GateTunerSafe {
			t.Fatalf("expected WARN_SHRINK_STEPS_OR_BUDGET_TIGHT, got %+v", rep)
		}
	})

	t.Run("sla_cliff_stagnation_or_budget_breach", func(t *testing.T) {
		spec := PresetNelderMeadSpec("sla_cliff_stagnation_or_budget_breach", "cliff-breach-nm")
		rep, err := OptimizeNelderMeadTuner(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_SIMPLEX_STAGNATION_OR_SLA_CLIFF" || rep.GateTunerSafe {
			t.Fatalf("expected VIOLATED_SIMPLEX_STAGNATION_OR_SLA_CLIFF, got %+v", rep)
		}
	})
}
