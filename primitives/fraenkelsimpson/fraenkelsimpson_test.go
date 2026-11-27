package fraenkelsimpson

import (
	"sort"
	"testing"
)

func bruteForceDistinctSquares(s string) []DistinctSquare {
	n := len(s)
	type bd struct{ first, last, h int }
	m := make(map[string]bd)
	for pos := 0; pos < n; pos++ {
		for h := 1; pos+2*h <= n; h++ {
			if s[pos:pos+h] == s[pos+h:pos+2*h] {
				fac := s[pos : pos+2*h]
				if cur, ok := m[fac]; !ok {
					m[fac] = bd{first: pos, last: pos, h: h}
				} else {
					if pos < cur.first {
						cur.first = pos
					}
					if pos > cur.last {
						cur.last = pos
					}
					m[fac] = cur
				}
			}
		}
	}
	out := make([]DistinctSquare, 0, len(m))
	for fac, b := range m {
		out = append(out, DistinctSquare{
			HalfLen:      b.h,
			SquareLen:    2 * b.h,
			FirstPos:     b.first,
			RightmostPos: b.last,
			Factor:       fac,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RightmostPos != out[j].RightmostPos {
			return out[i].RightmostPos < out[j].RightmostPos
		}
		return out[i].HalfLen < out[j].HalfLen
	})
	return out
}

func TestPresetsAndThreeSquareLemma(t *testing.T) {
	clean, err := ScanFraenkelSimpson(PresetFraenkelSimpsonSpec("clean_fraenkelsimpson_square_free", "test-clean"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if !clean.GateFraenkelSimpsonSafe || clean.Verdict != VerdictFraenkelSimpsonSquareFree || clean.DistinctSquaresFound != 0 || clean.PrimitiveOrdinal != 615 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := ScanFraenkelSimpson(PresetFraenkelSimpsonSpec("drift_fraenkelsimpson_warn", "test-warn"))
	if err != nil || warnRep.Verdict != VerdictFraenkelSimpsonDriftWarn || warnRep.GateFraenkelSimpsonSafe || !warnRep.RightmostTwoLemmaVerified {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	storm, err := ScanFraenkelSimpson(PresetFraenkelSimpsonSpec("storm_fraenkelsimpson_fibonacci_breach", "test-storm"))
	if err != nil || storm.Verdict != VerdictFraenkelSimpsonStorm || storm.GateFraenkelSimpsonSafe || !storm.RightmostTwoLemmaVerified {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}

func TestExhaustiveBinaryWords2To12AndFibonacciMatchBruteForce(t *testing.T) {
	totalWords := 0
	for length := 2; length <= 12; length++ {
		limit := 1 << uint(length)
		buf := make([]byte, length)
		for mask := 0; mask < limit; mask++ {
			for i := 0; i < length; i++ {
				if (mask>>uint(i))&1 == 1 {
					buf[i] = 'b'
				} else {
					buf[i] = 'a'
				}
			}
			word := string(buf)
			got, maxR, rOK, bOK, _ := AnalyzeDistinctSquares(word)
			if !rOK || !bOK || maxR > 2 {
				t.Fatalf("Fraenkel-Simpson invariant violated on %q: maxR=%d rOK=%v bOK=%v", word, maxR, rOK, bOK)
			}
			want := bruteForceDistinctSquares(word)
			if len(got) != len(want) {
				t.Fatalf("word %q distinct square count mismatch: got=%d want=%d", word, len(got), len(want))
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("word %q square[%d] mismatch: got=%+v want=%+v", word, i, got[i], want[i])
				}
			}
			totalWords++
		}
	}
	if totalWords != 8188 {
		t.Fatalf("expected 8188 exhaustive binary words, tested %d", totalWords)
	}

	for k := 3; k <= 11; k++ {
		fw := fibonacciWord(k)
		got, maxR, rOK, bOK, _ := AnalyzeDistinctSquares(fw)
		want := bruteForceDistinctSquares(fw)
		if !rOK || !bOK || maxR > 2 || len(got) != len(want) {
			t.Fatalf("Fibonacci F_%d failed: maxR=%d rOK=%v bOK=%v got=%d want=%d", k, maxR, rOK, bOK, len(got), len(want))
		}
	}
}
