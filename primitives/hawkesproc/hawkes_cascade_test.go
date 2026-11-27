package hawkesproc

import (
	"encoding/json"
	"testing"
)

func TestAnalyzeHawkesCascadePresets(t *testing.T) {
	sub, err := AnalyzeHawkesCascade(PresetHawkesSpec("subcritical_damped_backoff_mesh", "hk-sub"))
	if err != nil {
		t.Fatalf("subcritical preset failed: %v", err)
	}
	if sub.Verdict != VerdictCertifiedSubcriticalHawkes || !sub.GateHealthy || !sub.SubcriticalStationary {
		t.Fatalf("expected %s healthy, got %s (rho=%.4f, diag=%s)", VerdictCertifiedSubcriticalHawkes, sub.Verdict, sub.SpectralRadiusRho, sub.Diagnostic)
	}
	if sub.SpectralRadiusRho >= 0.60 || sub.TotalStationaryPerSec <= sub.TotalBaseRatePerSec {
		t.Fatalf("expected rho < 0.60 and stationary > base, got rho=%.4f base=%.2f stat=%.2f",
			sub.SpectralRadiusRho, sub.TotalBaseRatePerSec, sub.TotalStationaryPerSec)
	}
	if _, jErr := json.Marshal(sub); jErr != nil {
		t.Fatalf("json.Marshal(sub): %v", jErr)
	}

	nearRep, err := AnalyzeHawkesCascade(PresetHawkesSpec("near_critical_webhook_fanout_amplification", "hk-near"))
	if err != nil {
		t.Fatalf("near-critical preset failed: %v", err)
	}
	if nearRep.Verdict != VerdictWarnNearCriticalBranching || !nearRep.GateHealthy {
		t.Fatalf("expected %s warn-healthy, got %s (rho=%.4f, diag=%s)", VerdictWarnNearCriticalBranching, nearRep.Verdict, nearRep.SpectralRadiusRho, nearRep.Diagnostic)
	}
	if nearRep.SpectralRadiusRho < 0.78 || nearRep.SpectralRadiusRho >= 1.0 {
		t.Fatalf("expected rho in [0.78, 1.0), got %.4f", nearRep.SpectralRadiusRho)
	}
	if _, jErr := json.Marshal(nearRep); jErr != nil {
		t.Fatalf("json.Marshal(nearRep): %v", jErr)
	}

	sup, err := AnalyzeHawkesCascade(PresetHawkesSpec("supercritical_retry_storm_explosion", "hk-sup"))
	if err != nil {
		t.Fatalf("supercritical preset failed: %v", err)
	}
	if sup.Verdict != VerdictCriticalSupercriticalStorm || sup.GateHealthy || sup.SubcriticalStationary {
		t.Fatalf("expected %s rejected, got %s (rho=%.4f, diag=%s)", VerdictCriticalSupercriticalStorm, sup.Verdict, sup.SpectralRadiusRho, sup.Diagnostic)
	}
	if sup.SpectralRadiusRho < 1.0 {
		t.Fatalf("expected supercritical rho >= 1.0, got %.4f", sup.SpectralRadiusRho)
	}
	if _, jErr := json.Marshal(sup); jErr != nil {
		t.Fatalf("json.Marshal(sup): %v", jErr)
	}
}
