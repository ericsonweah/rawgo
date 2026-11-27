package kasai

import "testing"

func TestKasaiLinearLCPDistinctSubstringsAndPresets(t *testing.T) {
	clean, err := ScanKasaiLCP(PresetKasaiSpec("certified_kasai_lcp_telemetry_clean", "test-kasai"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if clean.Verdict != "CERTIFIED_KASAI_LCP_LINEAR_CLEAN" || !clean.GateKasaiSafe || !clean.LinearTwoNBoundOK || !clean.DistinctSubstringsOracleOK || !clean.LCPAndPatternOracleOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := ScanKasaiLCP(PresetKasaiSpec("repeated_retry_burst_lcp_near_cap_warn", "warn-kasai"))
	if err != nil || warnRep.Verdict != "WARN_KASAI_REPEAT_LCP_NEAR_CAP" || !warnRep.GateKasaiSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := ScanKasaiLCP(PresetKasaiSpec("critical_cascade_repeat_storm_breach", "breach-kasai"))
	if err != nil || breachRep.Verdict != "BREACH_KASAI_CASCADE_REPEAT_CAP" || breachRep.GateKasaiSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}
}
