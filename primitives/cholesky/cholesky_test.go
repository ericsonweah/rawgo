package cholesky

import "testing"

func TestCertifyCholeskyInertiaPresets(t *testing.T) {
	t.Run("certified_cholesky_spd_inertia_positive", func(t *testing.T) {
		spec := PresetCholeskySpec("certified_cholesky_spd_inertia_positive", "prod-5numa-cholesky")
		rep, err := CertifyCholeskyInertia(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_CHOLESKY_SPD_INERTIA_POSITIVE" || !rep.GateSPDInertiaSafe {
			t.Fatalf("expected CERTIFIED_CHOLESKY_SPD_INERTIA_POSITIVE, got %+v", rep)
		}
		if rep.InertiaPositivePlus != 5 || rep.InertiaNegativeMinus != 0 || rep.InertiaZeroNull != 0 {
			t.Fatalf("expected Sylvester inertia (5,0,0), got (%d,%d,%d)", rep.InertiaPositivePlus, rep.InertiaNegativeMinus, rep.InertiaZeroNull)
		}
		if !rep.LLTReconstructionVerified || !rep.TriangularSolveVerified || rep.LDLTBackwardRelErr > 1e-11 {
			t.Fatalf("expected tight LLT, LDLT & solve residuals, got %+v", rep)
		}
	})

	t.Run("near_semidefinite_high_kappa_warn", func(t *testing.T) {
		spec := PresetCholeskySpec("near_semidefinite_high_kappa_warn", "weak-chain-cholesky")
		rep, err := CertifyCholeskyInertia(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_NEAR_SEMIDEFINITE_HIGH_KAPPA" || !rep.GateSPDInertiaSafe {
			t.Fatalf("expected WARN_NEAR_SEMIDEFINITE_HIGH_KAPPA, got %+v", rep)
		}
	})

	t.Run("indefinite_saddle_inertia_breach", func(t *testing.T) {
		spec := PresetCholeskySpec("indefinite_saddle_inertia_breach", "saddle-indef-cholesky")
		rep, err := CertifyCholeskyInertia(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_INDEFINITE_SYLVESTER_INERTIA" || rep.GateSPDInertiaSafe {
			t.Fatalf("expected VIOLATED_INDEFINITE_SYLVESTER_INERTIA, got %+v", rep)
		}
		if rep.InertiaNegativeMinus < 1 || rep.LDLTBackwardRelErr > 1e-11 {
			t.Fatalf("expected negative Sylvester inertia eigenvalue with exact LDLT reconstruction, got %+v", rep)
		}
	})
}
