package patriciatrie

import "testing"

func TestPatriciaTrieCritBitAndLPMPresets(t *testing.T) {
	opt, err := CertifyPatriciaTrie(PresetPatriciaSpec("certified_patricia_critbit_lpm_optimal", "test-patricia"))
	if err != nil {
		t.Fatalf("optimal preset failed: %v", err)
	}
	if opt.Verdict != "CERTIFIED_PATRICIA_CRITBIT_LPM_OPTIMAL" || !opt.GatePatriciaSafe || !opt.StrictCritBitMonotoneOK || !opt.ZeroUnaryBranchNodesOK || !opt.LinearOracleLPMAgreementOK {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}
	if opt.ProbeStats[0].MatchedCIDR != "10.24.8.32/28" {
		t.Fatalf("expected /28 longest prefix match for 10.24.8.42, got %+v", opt.ProbeStats[0])
	}

	warnRep, err := CertifyPatriciaTrie(PresetPatriciaSpec("deep_nested_cidr_split_near_cap_warn", "warn-patricia"))
	if err != nil || warnRep.Verdict != "WARN_PATRICIA_BITTEST_DEPTH_NEAR_CAP" || !warnRep.GatePatriciaSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := CertifyPatriciaTrie(PresetPatriciaSpec("excessive_prefix_split_budget_breach", "breach-patricia"))
	if err != nil || breachRep.Verdict != "BREACH_PATRICIA_SPLIT_BUDGET_EXCEEDED" || breachRep.GatePatriciaSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}
}
