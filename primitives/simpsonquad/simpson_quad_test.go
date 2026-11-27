package simpsonquad

import "testing"

func TestSolveSimpsonQuadPresets(t *testing.T) {
	okRep, err := SolveSimpsonQuad(PresetSimpsonQuadSpec("certified_lyness_adaptive_simpson_optimal", "prod-simpson"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_LYNESS_ADAPTIVE_SIMPSON_OPTIMAL" || !okRep.GateSimpsonSafe || !okRep.AnalyticLorentzExactOK || !okRep.AdaptiveMeshGainVerified {
		t.Fatalf("expected CERTIFIED_LYNESS_ADAPTIVE_SIMPSON_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := SolveSimpsonQuad(PresetSimpsonQuadSpec("sharp_localized_burst_spike_near_cap_warn", "warn-simpson"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SIMPSON_SHARP_SPIKE_NEAR_CAP" || !warnRep.GateSimpsonSafe || !warnRep.AnalyticLorentzExactOK {
		t.Fatalf("expected WARN_SIMPSON_SHARP_SPIKE_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := SolveSimpsonQuad(PresetSimpsonQuadSpec("extreme_spike_surge_budget_cap_breach", "breach-simpson"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SIMPSON_SPIKE_BUDGET_BREACH" || brkRep.GateSimpsonSafe {
		t.Fatalf("expected VIOLATED_SIMPSON_SPIKE_BUDGET_BREACH, got %+v", brkRep)
	}
}
