package karkkainensanders

import "testing"

func TestKarkkainenSandersDC7CoverAndPresets(t *testing.T) {
	fib := []byte("abaababaabaababaababaabaababaababaabaababaababaabaab")
	sa, rk, _, _, _, maxD, coverOK := BuildDC7SuffixArray(fib)
	if !coverOK || maxD > 6 {
		t.Fatalf("expected valid DC7 cover with maxDelta<=6, got coverOK=%v maxDelta=%d", coverOK, maxD)
	}
	want := directDC7Oracle(fib)
	for i := range sa {
		if sa[i] != want[i] || sa[rk[i]] != i {
			t.Fatalf("DC7 SA mismatch at %d: got=%v want=%v", i, sa, want)
		}
	}

	clean, err := ScanKarkkainenSanders(PresetKarkkainenSandersSpec("certified_dc7_karkkainen_sanders_clean", "dc7-clean"))
	if err != nil {
		t.Fatalf("ScanKarkkainenSanders clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_DC7_DIFFERENCE_COVER_CLEAN" || !clean.GateKarkkainenSandersSafe || !clean.DifferenceCoverMod7ValidOK || !clean.ConstantDeltaCompareOK || !clean.DirectSuffixOracleExactOK {
		t.Fatalf("unexpected clean DC7 report: %+v", clean)
	}

	warnRep, err := ScanKarkkainenSanders(PresetKarkkainenSandersSpec("dc7_recursive_tie_near_cap_warn", "dc7-warn"))
	if err != nil {
		t.Fatalf("ScanKarkkainenSanders warn: %v", err)
	}
	if warnRep.Verdict != "WARN_DC7_RECURSIVE_TIE_NEAR_CAP" || !warnRep.GateKarkkainenSandersSafe {
		t.Fatalf("unexpected warn DC7 report: %+v", warnRep)
	}

	brkRep, err := ScanKarkkainenSanders(PresetKarkkainenSandersSpec("critical_dc7_cascade_storm_breach", "dc7-breach"))
	if err != nil {
		t.Fatalf("ScanKarkkainenSanders breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_DC7_DIFFERENCE_COVER_CAP" || brkRep.GateKarkkainenSandersSafe {
		t.Fatalf("unexpected breach DC7 report: %+v", brkRep)
	}
}
