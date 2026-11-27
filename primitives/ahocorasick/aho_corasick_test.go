package ahocorasick

import "testing"

func TestCertifyAhoCorasickPresets(t *testing.T) {
	okRep, err := CertifyAhoCorasick(PresetAhoCorasickSpec("certified_aho_corasick_clean_audit_stream", "prod-ac"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_AHO_CORASICK_LINEAR_CLEAN" || !okRep.GateAhoCorasickSafe || !okRep.ZeroBacktrackingVerified || !okRep.NaiveSubstringAgreementOK || okRep.DictSuffixHitsCount < 1 {
		t.Fatalf("expected CERTIFIED_AHO_CORASICK_LINEAR_CLEAN with dictLink suffix hit, got %+v", okRep)
	}

	warnRep, err := CertifyAhoCorasick(PresetAhoCorasickSpec("elevated_suspicious_probe_near_cap_warn", "warn-ac"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_AHO_CORASICK_SUSPICIOUS_SUFFIX_NEAR_CAP" || !warnRep.GateAhoCorasickSafe || !warnRep.NaiveSubstringAgreementOK {
		t.Fatalf("expected WARN_AHO_CORASICK_SUSPICIOUS_SUFFIX_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyAhoCorasick(PresetAhoCorasickSpec("critical_ioc_multi_pattern_intrusion_breach", "breach-ac"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_AHO_CORASICK_CRITICAL_IOC_BREACH" || brkRep.GateAhoCorasickSafe || brkRep.CriticalIOCMatches < 3 {
		t.Fatalf("expected VIOLATED_AHO_CORASICK_CRITICAL_IOC_BREACH, got %+v", brkRep)
	}
}
