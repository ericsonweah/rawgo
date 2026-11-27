package smithsearch

import (
	"slices"
	"testing"
)

func TestSmithExhaustiveTernary1092Patterns(t *testing.T) {
	// Construct a rich 180-byte ternary corpus with runs, overlaps, quasi-periods, and borders.
	alpha := []byte{'a', 'b', 'c'}
	text := make([]byte, 0, 180)
	var x uint64 = 0x9e3779b97f4a7c15
	for len(text) < 150 {
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		v := x * 0x2545F4914F6CDD1D
		text = append(text, alpha[v%3])
	}
	text = append(text, []byte("aaabbbcccabababcacabacbaaaacccbbb")...)

	totalPatterns := 0
	var bmhWinsObserved, qsWinsObserved int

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

			got, err := SmithIndexAll(text, pat)
			if err != nil {
				t.Fatalf("SmithIndexAll(%q): %v", string(pat), err)
			}
			want := naiveIndexAll(text, pat)
			if !slices.Equal(got.Matches, want) {
				t.Fatalf("pattern %q mismatch: got %v want %v", string(pat), got.Matches, want)
			}
			if !got.DualDominanceSoundOK {
				t.Fatalf("pattern %q failed DualDominanceSoundOK", string(pat))
			}
			bmhWinsObserved += got.BMHWonCount
			qsWinsObserved += got.QSWonCount
		}
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", totalPatterns)
	}
	if bmhWinsObserved == 0 || qsWinsObserved == 0 {
		t.Fatalf("expected both BMH and QS shift tables to strictly win across corpus: bmhWins=%d qsWins=%d", bmhWinsObserved, qsWinsObserved)
	}
}

func TestCertifySmithSearchPresetsAndDualTableWinCase(t *testing.T) {
	// Explicit witness where BMH[T[i+m-1]] > QS[T[i+m]]:
	// Pattern = "abca" (m=4):
	//   BMH['a'] = 4 - 1 - 0 = 3 (since j=0 is the only interior 'a' in P[0..2]="abc"!)
	//   QS['a']  = 4 - 3 = 1     (since P[3]='a' is at index m-1!)
	// For text "xxaa........" at i=0: window "xxaa" ends with 'a' (BMH=3) and lookahead T[4]='a' (QS=1) -> BMH wins (3 > 1)!
	res, err := SmithIndexAll([]byte("xxaaaabca"), []byte("abca"))
	if err != nil {
		t.Fatalf("SmithIndexAll witness: %v", err)
	}
	if res.BMHWonCount < 1 || !slices.Equal(res.Matches, []int{5}) {
		t.Fatalf("expected BMH win and match at [5], got %+v", res)
	}

	clean, err := CertifySmithSearch(PresetSmithSearchSpec("certified_smith_dualstride_clean", "edge-smith-01"))
	if err != nil {
		t.Fatalf("CertifySmithSearch clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_SMITH_DUALSTRIDE_CLEAN" || !clean.GateSmithSafe || !clean.DualMaxDominanceSoundOK || !clean.SublinearStrideSavedOK || !clean.BruteForceOracleExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}
	if clean.PrimitiveOrdinal != 501 {
		t.Fatalf("expected PrimitiveOrdinal=501, got %d", clean.PrimitiveOrdinal)
	}

	warnRep, err := CertifySmithSearch(PresetSmithSearchSpec("elevated_smith_stride_warn", "edge-smith-warn"))
	if err != nil || warnRep.Verdict != "WARN_SMITH_SIGNATURE_DRIFT" || !warnRep.GateSmithSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := CertifySmithSearch(PresetSmithSearchSpec("critical_smith_signature_breach", "edge-smith-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_SMITH_SIGNATURE_BREACH" || critRep.GateSmithSafe || critRep.CriticalMatchesCount < 2 {
		t.Fatalf("unexpected critical report: %+v err=%v", critRep, err)
	}
}
