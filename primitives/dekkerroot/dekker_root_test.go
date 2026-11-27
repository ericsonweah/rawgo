package dekkerroot

import "testing"

func TestSolveDekkerRootTariffPresets(t *testing.T) {
	cert, err := SolveDekkerRootTariff(PresetDekkerRootSpec("certified_dekker_contrapoint_secant_optimal", "prod-dekker"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_DEKKER_CONTRAPOINT_SECANT_OPTIMAL" || !cert.GateDekkerSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if !cert.ContrapointInvariantOK || !cert.SuperlinearGainVerified || cert.SavedEvalsVsBisection <= 0 {
		t.Fatalf("expected Dekker contrapoint method to beat pure bisection: %+v", cert)
	}

	warnRep, err := SolveDekkerRootTariff(PresetDekkerRootSpec("contrapoint_stall_fallback_near_cap_warn", "warn-dekker"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_CONTRAPOINT_STALL_FALLBACK_NEAR_CAP" || !warnRep.GateDekkerSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}
	if warnRep.SpendUtilizationPct < 85.0 || warnRep.SpendUtilizationPct > 100.0 {
		t.Fatalf("expected warn spend utilization in [85, 100], got %.2f", warnRep.SpendUtilizationPct)
	}

	breach, err := SolveDekkerRootTariff(PresetDekkerRootSpec("dekker_unbracketed_or_surge_cap_breach", "breach-dekker"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_DEKKER_BRACKET_OR_BUDGET_BREACH" || breach.GateDekkerSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
}
