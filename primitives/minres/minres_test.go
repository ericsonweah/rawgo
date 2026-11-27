package minres

import "testing"

func TestScanMINRESSaddlePresets(t *testing.T) {
	t.Run("certified_minres_indefinite_saddle_converged", func(t *testing.T) {
		spec := PresetMINRESSpec("certified_minres_indefinite_saddle_converged", "prod-6kkt-minres")
		rep, err := ScanMINRESSaddle(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_MINRES_SADDLE_CONVERGED" || !rep.GateMINRESSafe {
			t.Fatalf("expected CERTIFIED_MINRES_SADDLE_CONVERGED, got %+v", rep)
		}
		if !rep.IndefiniteSaddleConfirmed || !rep.MonotoneResidualVerified || !rep.ResidualConvergedVerified {
			t.Fatalf("expected indefinite signature, monotone residuals & tight convergence, got %+v", rep)
		}
	})

	t.Run("ill_conditioned_saddle_slow_lanczos_warn", func(t *testing.T) {
		spec := PresetMINRESSpec("ill_conditioned_saddle_slow_lanczos_warn", "warn-kappa-minres")
		rep, err := ScanMINRESSaddle(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_INDEFINITE_HIGH_CONDITION_NUMBER" || !rep.GateMINRESSafe {
			t.Fatalf("expected WARN_INDEFINITE_HIGH_CONDITION_NUMBER, got %+v", rep)
		}
	})

	t.Run("rank_deficient_nullspace_inconsistent_breach", func(t *testing.T) {
		spec := PresetMINRESSpec("rank_deficient_nullspace_inconsistent_breach", "breach-singular-minres")
		rep, err := ScanMINRESSaddle(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_SINGULAR_SADDLE_OR_STAGNATION" || rep.GateMINRESSafe || rep.ZeroNullEigenCount < 1 {
			t.Fatalf("expected VIOLATED_SINGULAR_SADDLE_OR_STAGNATION with null eigenvalue, got %+v", rep)
		}
	})
}
