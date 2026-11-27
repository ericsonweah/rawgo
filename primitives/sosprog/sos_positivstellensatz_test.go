package sosprog

import (
	"encoding/json"
	"testing"
)

func TestCertifySOSPolynomialBarrierPresets(t *testing.T) {
	cert, err := CertifySOSPolynomialBarrier(PresetBarrierPolynomialSpec("certified_sos_gram_psd_barrier", "sos-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert) failed: %v", jErr)
	}
	if cert.Verdict != VerdictCertifiedSOSGramPSD || !cert.GateCertified {
		t.Fatalf("expected %s certified, got %s (diag=%s)", VerdictCertifiedSOSGramPSD, cert.Verdict, cert.Diagnostic)
	}
	if !cert.GramPSDVerified || !cert.CholeskySucceeded || cert.MinGramEigenvalue < 0.05 || cert.ReconstructionMaxErr > 1e-8 {
		t.Fatalf("expected strict PSD Gram + Cholesky + exact reconstruction, got minEig=%.6f chol=%v err=%.2e",
			cert.MinGramEigenvalue, cert.CholeskySucceeded, cert.ReconstructionMaxErr)
	}

	nearRep, err := CertifySOSPolynomialBarrier(PresetBarrierPolynomialSpec("near_singular_boundary_gram_margin", "sos-near"))
	if err != nil {
		t.Fatalf("near-singular preset failed: %v", err)
	}
	if nearRep.Verdict != VerdictDegradedNearSingularGram || !nearRep.GateCertified {
		t.Fatalf("expected %s certified, got %s (minEig=%.6f, diag=%s)",
			VerdictDegradedNearSingularGram, nearRep.Verdict, nearRep.MinGramEigenvalue, nearRep.Diagnostic)
	}
	if nearRep.MinGramEigenvalue <= 0 || nearRep.MinGramEigenvalue >= 0.05 {
		t.Fatalf("expected minEig in (0, 0.05), got %.6f", nearRep.MinGramEigenvalue)
	}

	blk, err := CertifySOSPolynomialBarrier(PresetBarrierPolynomialSpec("indefinite_thermal_runaway_counterexample", "sos-blk"))
	if err != nil {
		t.Fatalf("counterexample preset failed: %v", err)
	}
	if blk.Verdict != VerdictBlockedCounterexample || blk.GateCertified {
		t.Fatalf("expected %s blocked, got %s (diag=%s)", VerdictBlockedCounterexample, blk.Verdict, blk.Diagnostic)
	}
	if blk.CounterexampleValue >= -0.5 {
		t.Fatalf("expected negative counterexample witness < -0.5, got %.6f at (%.2f, %.2f)",
			blk.CounterexampleValue, blk.CounterexampleX1, blk.CounterexampleX2)
	}
	if _, jErr := json.Marshal(blk); jErr != nil {
		t.Fatalf("json.Marshal(blk) failed: %v", jErr)
	}
}
