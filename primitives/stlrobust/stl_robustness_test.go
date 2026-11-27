package stlrobust

import (
	"encoding/json"
	"testing"
)

func TestEvaluateSTLRobustnessPresets(t *testing.T) {
	cert, err := EvaluateSTLRobustness(PresetSTLSpec("certified_wide_robustness_sla_trace", "stl-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedSTLPositiveMargin || !cert.GateHealthy || !cert.BooleanSatisfied || !cert.SoundnessTheoremOK {
		t.Fatalf("expected %s healthy, got %s (rho=%.4f, diag=%s)", VerdictCertifiedSTLPositiveMargin, cert.Verdict, cert.RootRobustnessRho, cert.Diagnostic)
	}
	if cert.RootRobustnessRho < 0.15 {
		t.Fatalf("expected wide positive rho >= 0.15, got %.4f", cert.RootRobustnessRho)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	graze, err := EvaluateSTLRobustness(PresetSTLSpec("razor_thin_near_zero_sla_graze", "stl-graze"))
	if err != nil {
		t.Fatalf("graze preset failed: %v", err)
	}
	if graze.Verdict != VerdictWarnRazorThinHeadroom || !graze.GateHealthy || !graze.BooleanSatisfied || !graze.SoundnessTheoremOK {
		t.Fatalf("expected %s warn-healthy, got %s (rho=%.4f, diag=%s)", VerdictWarnRazorThinHeadroom, graze.Verdict, graze.RootRobustnessRho, graze.Diagnostic)
	}
	if graze.RootRobustnessRho <= 0 || graze.RootRobustnessRho >= 0.08 {
		t.Fatalf("expected razor-thin rho in (0, 0.08), got %.4f", graze.RootRobustnessRho)
	}
	if _, jErr := json.Marshal(graze); jErr != nil {
		t.Fatalf("json.Marshal(graze): %v", jErr)
	}

	viol, err := EvaluateSTLRobustness(PresetSTLSpec("violated_unrecovered_latency_burst_until", "stl-viol"))
	if err != nil {
		t.Fatalf("violated preset failed: %v", err)
	}
	if viol.Verdict != VerdictViolatedNegativeMargin || viol.GateHealthy || viol.BooleanSatisfied || !viol.SoundnessTheoremOK {
		t.Fatalf("expected %s violated, got %s (rho=%.4f, diag=%s)", VerdictViolatedNegativeMargin, viol.Verdict, viol.RootRobustnessRho, viol.Diagnostic)
	}
	if viol.RootRobustnessRho >= 0 {
		t.Fatalf("expected negative rho < 0, got %.4f", viol.RootRobustnessRho)
	}
	if _, jErr := json.Marshal(viol); jErr != nil {
		t.Fatalf("json.Marshal(viol): %v", jErr)
	}
}
