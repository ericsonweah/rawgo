package levinson

import "testing"

func TestScanLevinsonToeplitzPresets(t *testing.T) {
	t.Run("certified_levinson_schur_minimum_phase", func(t *testing.T) {
		spec := PresetLevinsonSpec("certified_levinson_schur_minimum_phase", "prod-ar6-levinson")
		rep, err := ScanLevinsonToeplitz(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_LEVINSON_SCHUR_MINIMUM_PHASE" || !rep.GateSchurStable {
			t.Fatalf("expected CERTIFIED_LEVINSON_SCHUR_MINIMUM_PHASE, got %+v", rep)
		}
		if !rep.ToeplitzPositiveDefiniteOK || !rep.SchurMinimumPhaseVerified || !rep.YuleWalkerSolvedVerified {
			t.Fatalf("expected Toeplitz PD, Schur stability, and Yule-Walker residual verified: %+v", rep)
		}
	})

	t.Run("near_unit_circle_persistent_ring_warn", func(t *testing.T) {
		spec := PresetLevinsonSpec("near_unit_circle_persistent_ring_warn", "persistent-ar6-levinson")
		rep, err := ScanLevinsonToeplitz(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_REFLECTION_POLE_NEAR_UNIT_CIRCLE" || !rep.GateSchurStable {
			t.Fatalf("expected WARN_REFLECTION_POLE_NEAR_UNIT_CIRCLE, got %+v", rep)
		}
	})

	t.Run("non_pd_toeplitz_schur_unstable_breach", func(t *testing.T) {
		spec := PresetLevinsonSpec("non_pd_toeplitz_schur_unstable_breach", "unstable-ar6-levinson")
		rep, err := ScanLevinsonToeplitz(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_NON_POSITIVE_TOEPLITZ_OR_UNSTABLE" || rep.GateSchurStable {
			t.Fatalf("expected VIOLATED_NON_POSITIVE_TOEPLITZ_OR_UNSTABLE, got %+v", rep)
		}
	})
}
