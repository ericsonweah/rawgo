package inducedsa

import (
	"strings"
	"testing"
)

func TestInducedSALinearMultiLevelRecursionAndOracleParity(t *testing.T) {
	fibA, fibB := "a", "ab"
	for range 11 {
		fibA, fibB = fibB, fibB+fibA
	}
	corpora := []string{
		"mmiissiissiippii",
		"abracadabraabracadabra",
		strings.Repeat("abaababaabaab", 25),
		fibB,
		strings.Repeat("z", 128),
		"ba",
		"a",
	}
	for _, s := range corpora {
		raw := []byte(s)
		sa, _, _, lmsCnt, _ := BuildInducedSuffixArray(raw)
		lcp := BuildKasaiLCP(raw, sa)
		wantSA, wantLCP := directOracleSAAndLCP(raw)
		if len(sa) != len(wantSA) {
			t.Fatalf("len mismatch for N=%d: got %d want %d", len(raw), len(sa), len(wantSA))
		}
		for i := range sa {
			if sa[i] != wantSA[i] || lcp[i] != wantLCP[i] {
				t.Fatalf("SA/LCP mismatch at %d for N=%d: got (%d,%d) want (%d,%d)", i, len(raw), sa[i], lcp[i], wantSA[i], wantLCP[i])
			}
		}
		if lmsCnt > (len(raw)+1)/2 {
			t.Fatalf("LMS bound violated: lms=%d N=%d", lmsCnt, len(raw))
		}
	}
}

func TestInducedSAPresets490Milestone(t *testing.T) {
	clean, err := ScanInducedSA(PresetInducedSASpec("certified_induced_sa_lms_490_clean", "sais-490-clean"))
	if err != nil {
		t.Fatalf("clean error: %v", err)
	}
	if !clean.GateInducedSASafe || clean.Verdict != "CERTIFIED_INDUCED_SA_LMS_CLEAN" || !clean.DirectSuffixOracleExactOK || !clean.KasaiLCPOracleExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := ScanInducedSA(PresetInducedSASpec("lms_bucket_recursion_near_cap_warn", "sais-490-warn"))
	if err != nil {
		t.Fatalf("warn error: %v", err)
	}
	if !warn.GateInducedSASafe || warn.Verdict != "WARN_INDUCED_SA_LMS_TIE_NEAR_CAP" || warn.ClampedScoreRingPct < 75 || warn.ClampedScoreRingPct >= 100 {
		t.Fatalf("unexpected warn report: verdict=%s safe=%v ring=%d", warn.Verdict, warn.GateInducedSASafe, warn.ClampedScoreRingPct)
	}

	breach, err := ScanInducedSA(PresetInducedSASpec("critical_induced_sa_storm_breach", "sais-490-breach"))
	if err != nil {
		t.Fatalf("breach error: %v", err)
	}
	if breach.GateInducedSASafe || breach.Verdict != "BREACH_INDUCED_SA_ANOMALY_CAP" || breach.ClampedScoreRingPct != 100 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
