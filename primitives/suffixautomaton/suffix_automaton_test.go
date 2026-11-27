package suffixautomaton

import "testing"

func TestScanSuffixAutomatonPresets(t *testing.T) {
	okRep, err := ScanSuffixAutomaton(PresetSuffixAutomatonSpec("certified_suffix_automaton_dawg_clean", "prod-sam"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SUFFIX_AUTOMATON_DAWG_CLEAN" || !okRep.GateSAMSafe || !okRep.StateAndEdgeLinearBoundOK || !okRep.DistinctSubstringsExactOK || !okRep.FactorEndposOracleOK {
		t.Fatalf("expected CERTIFIED_SUFFIX_AUTOMATON_DAWG_CLEAN, got %+v", okRep)
	}

	warnRep, err := ScanSuffixAutomaton(PresetSuffixAutomatonSpec("repetitive_factor_churn_near_cap_warn", "warn-sam"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SAM_REPETITIVE_FACTOR_NEAR_CAP" || !warnRep.GateSAMSafe || !warnRep.DistinctSubstringsExactOK {
		t.Fatalf("expected WARN_SAM_REPETITIVE_FACTOR_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := ScanSuffixAutomaton(PresetSuffixAutomatonSpec("critical_cascade_factor_burst_breach", "breach-sam"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SAM_CASCADE_FACTOR_BREACH" || brkRep.GateSAMSafe {
		t.Fatalf("expected VIOLATED_SAM_CASCADE_FACTOR_BREACH, got %+v", brkRep)
	}
}
