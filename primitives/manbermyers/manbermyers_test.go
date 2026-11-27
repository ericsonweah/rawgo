package manbermyers

import "testing"

func TestManberMyersBucketPromotionLCPAccelAndPresets(t *testing.T) {
	fib := "abaababaabaababaababaabaab"
	pos, prm, lcp, _, _, singleOK := BuildManberMyers([]byte(fib))
	if !singleOK {
		t.Fatalf("expected all buckets singleton on Fibonacci string")
	}
	oracle := directLexSuffixArray([]byte(fib))
	for i := range pos {
		if pos[i] != oracle[i] || pos[prm[i]] != i {
			t.Fatalf("SA mismatch at %d: got=%v want=%v", i, pos, oracle)
		}
	}
	mid := buildLCPMidTree(lcp)
	for l := 0; l < len(fib); l++ {
		for r := l + 1; r <= len(fib); r++ {
			sub := []byte(fib[l:r])
			lo, hi, _ := SearchLCPInterval([]byte(fib), pos, mid, sub)
			if hi <= lo {
				t.Fatalf("expected non-empty interval for existing substring %q", string(sub))
			}
		}
	}

	clean, err := ScanManberMyers(PresetManberMyersSpec("certified_manber_myers_bucket_lcp_clean", "mm-clean"))
	if err != nil {
		t.Fatalf("ScanManberMyers clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_MANBER_MYERS_BUCKET_CLEAN" || !clean.GateManberMyersSafe || !clean.AllBucketsSingletonOK || !clean.DirectSuffixOracleExactOK || !clean.LCPAccelIntervalExactOK {
		t.Fatalf("unexpected clean ManberMyers report: %+v", clean)
	}

	warnRep, err := ScanManberMyers(PresetManberMyersSpec("deep_lcp_bucket_promotion_near_cap_warn", "mm-warn"))
	if err != nil {
		t.Fatalf("ScanManberMyers warn: %v", err)
	}
	if warnRep.Verdict != "WARN_MANBER_MYERS_PROMOTION_NEAR_CAP" || !warnRep.GateManberMyersSafe {
		t.Fatalf("unexpected warn ManberMyers report: %+v", warnRep)
	}

	brkRep, err := ScanManberMyers(PresetManberMyersSpec("critical_manber_myers_storm_breach", "mm-breach"))
	if err != nil {
		t.Fatalf("ScanManberMyers breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_MANBER_MYERS_ANOMALY_CAP" || brkRep.GateManberMyersSafe {
		t.Fatalf("unexpected breach ManberMyers report: %+v", brkRep)
	}
}
