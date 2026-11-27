package gmres

import "testing"

func TestSolveGMRESArnoldiPresets(t *testing.T) {
	cert, err := SolveGMRESArnoldi(PresetGMRESSpec("certified_gmres_arnoldi_non_symmetric", "test-gmres-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_GMRES_ARNOLDI_CONVERGED" || !cert.GateConverged {
		t.Fatalf("expected CERTIFIED_GMRES_ARNOLDI_CONVERGED, got %+v", cert)
	}
	if !cert.ArnoldiOrthonormalityVerified || !cert.CoerciveFieldOfValuesOK || !cert.ResidualConvergedOK {
		t.Fatalf("expected Arnoldi orthonormality, coercive FOV, and residual convergence, got %+v", cert)
	}
	if cert.RestartCyclesUsed != 1 || cert.NonSymmetryRatioPct < 10.0 {
		t.Fatalf("expected 1 cycle and genuine non-symmetry, got %+v", cert)
	}

	warn, err := SolveGMRESArnoldi(PresetGMRESSpec("convective_skew_multi_restart_warn", "test-gmres-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.Verdict != "WARN_RESTART_CYCLES_ELEVATED" || !warn.GateConverged || warn.RestartCyclesUsed < 2 {
		t.Fatalf("expected WARN_RESTART_CYCLES_ELEVATED with >=2 restarts, got %+v", warn)
	}

	breach, err := SolveGMRESArnoldi(PresetGMRESSpec("stagnated_indefinite_arnoldi_breach", "test-gmres-breach"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR" || breach.GateConverged {
		t.Fatalf("expected VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR, got %+v", breach)
	}
}

func TestSolveGMRESValidationAndDeterminism(t *testing.T) {
	if _, err := SolveGMRESArnoldi(GMRESSpec{DriftMatrixA: [][]float64{{1}}}); err == nil {
		t.Fatal("expected error for <2 dimension")
	}
	a, err := SolveGMRESArnoldi(PresetGMRESSpec("", "det-gmres"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := SolveGMRESArnoldi(PresetGMRESSpec("", "det-gmres"))
	if err != nil {
		t.Fatal(err)
	}
	if a.ProofDigestSHA256 != b.ProofDigestSHA256 || a.ScanID != b.ScanID {
		t.Fatalf("non-deterministic digest: %s vs %s", a.ProofDigestSHA256, b.ProofDigestSHA256)
	}
}
