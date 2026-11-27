package berryravindran

import (
	"slices"
	"testing"
)

func TestBerryRavindranExhaustiveTernary1092Patterns(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	text := make([]byte, 0, 190)
	var x uint64 = 0x517cc1b727220a95
	for len(text) < 155 {
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		v := x * 0x2545F4914F6CDD1D
		text = append(text, alpha[v%3])
	}
	text = append(text, []byte("aaabbbcccabababcacabacbaaaacccbbba")...)

	totalPatterns := 0
	mPlus2Observed := 0

	for m := 1; m <= 6; m++ {
		total := 1
		for range m {
			total *= 3
		}
		pat := make([]byte, m)
		for mask := 0; mask < total; mask++ {
			tmp := mask
			for pos := m - 1; pos >= 0; pos-- {
				pat[pos] = alpha[tmp%3]
				tmp /= 3
			}
			totalPatterns++

			got, err := BerryRavindranIndexAll(text, pat)
			if err != nil {
				t.Fatalf("BerryRavindranIndexAll(%q): %v", string(pat), err)
			}
			want := naiveIndexAll(text, pat)
			if !slices.Equal(got.Matches, want) {
				t.Fatalf("pattern %q mismatch: got %v want %v", string(pat), got.Matches, want)
			}
			if !got.ShiftBoundsSoundOK {
				t.Fatalf("pattern %q failed ShiftBoundsSoundOK", string(pat))
			}
			mPlus2Observed += got.MaxMPlus2Jumps
		}
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", totalPatterns)
	}
	if mPlus2Observed == 0 {
		t.Fatalf("expected full m+2 two-character jumps to occur across corpus")
	}
}

func TestCertifyBerryRavindranPresets(t *testing.T) {
	clean, err := CertifyBerryRavindran(PresetBerryRavindranSpec("certified_berryravindran_clean", "br-edge-01"))
	if err != nil || clean.Verdict != "CERTIFIED_BERRYRAVINDRAN_2CHAR_CLEAN" || !clean.GateBerryRavindranSafe || clean.PrimitiveOrdinal != 505 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	if !clean.TwoCharShiftBoundsSoundOK || !clean.SublinearMPlus2StrideOK || !clean.BruteForceOracleExactOK || clean.TotalMPlus2MaxJumps == 0 {
		t.Fatalf("missing Berry-Ravindran invariants: %+v", clean)
	}

	warnRep, err := CertifyBerryRavindran(PresetBerryRavindranSpec("elevated_berryravindran_warn", "br-edge-warn"))
	if err != nil || warnRep.Verdict != "WARN_BERRYRAVINDRAN_DRIFT" || !warnRep.GateBerryRavindranSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := CertifyBerryRavindran(PresetBerryRavindranSpec("critical_berryravindran_breach", "br-edge-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_BERRYRAVINDRAN_BREACH" || critRep.GateBerryRavindranSafe || critRep.CriticalMatchesCount < 2 {
		t.Fatalf("unexpected critical report: %+v err=%v", critRep, err)
	}
}
