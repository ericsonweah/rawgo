package cfrregret

import "testing"

func TestCFRRegretAllRegimes(t *testing.T) {
	repCert, err := SolveCFREquilibrium(PresetCFRRegretSpec("certified_honeytoken_cfr_nash_shield", "test-cfr-cert"))
	if err != nil {
		t.Fatalf("certified SolveCFREquilibrium failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_CFR_NASH_EQUILIBRIUM_SAFE" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_CFR_NASH_EQUILIBRIUM_SAFE, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.ExploitabilityConverged || !repCert.ZeroSumSaddleVerified || repCert.NashExploitability > 0.02 {
		t.Fatalf("expected tight Nash exploitability convergence: %+v", repCert)
	}
	if repCert.DeceptionAdvantageGain <= 0 {
		t.Fatalf("expected positive deception advantage over static uniform policy, got %.4f", repCert.DeceptionAdvantageGain)
	}

	repWarn, err := SolveCFREquilibrium(PresetCFRRegretSpec("coarse_signal_aliasing_mixed_bluff_warn", "test-cfr-warn"))
	if err != nil {
		t.Fatalf("warn SolveCFREquilibrium failed: %v", err)
	}
	if repWarn.Verdict != "WARN_INFORMATION_SET_ALIASING_EXPOSURE" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_INFORMATION_SET_ALIASING_EXPOSURE, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SolveCFREquilibrium(PresetCFRRegretSpec("unobservable_blind_pivot_exfiltration_breach", "test-cfr-bad"))
	if err != nil {
		t.Fatalf("breach SolveCFREquilibrium failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_NASH_EXFILTRATION_RISK_BREACH" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_NASH_EXFILTRATION_RISK_BREACH & !GateSafe, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}
}
