package crochemoreroutine

import "testing"

func bruteForcePrimitiveSquares(s string) []PrimitiveSquare {
	var out []PrimitiveSquare
	n := len(s)
	for i := 0; i < n; i++ {
		for p := 1; i+2*p <= n; p++ {
			root := s[i : i+p]
			if root == s[i+p:i+2*p] && isPrimitiveWord(root) {
				out = append(out, PrimitiveSquare{
					Offset: i,
					Period: p,
					Length: 2 * p,
					Root:   root,
				})
			}
		}
	}
	return out
}

func TestCrochemoreRoutineExhaustive8188BinaryWordsAndFibonacci(t *testing.T) {
	checked := 0
	for n := 2; n <= 12; n++ {
		limit := 1 << n
		buf := make([]byte, n)
		for mask := 0; mask < limit; mask++ {
			for b := 0; b < n; b++ {
				if (mask>>b)&1 == 1 {
					buf[b] = '1'
				} else {
					buf[b] = '0'
				}
			}
			word := string(buf)
			got, _ := FindAllPrimitiveSquares(word)
			want := bruteForcePrimitiveSquares(word)
			if len(got) != len(want) {
				t.Fatalf("word %q (len=%d): got %+v want %+v", word, n, got, want)
			}
			for k := range got {
				if got[k].Offset != want[k].Offset || got[k].Period != want[k].Period {
					t.Fatalf("word %q idx %d: got %+v want %+v", word, k, got[k], want[k])
				}
			}
			checked++
		}
	}
	if checked != 8188 {
		t.Fatalf("expected 8188 binary words checked, got %d", checked)
	}

	// Fibonacci words F_3 .. F_11 (dense overlapping primitive squares)
	fPrev, fCur := "b", "a"
	for k := 3; k <= 11; k++ {
		fPrev, fCur = fCur, fCur+fPrev
		got, _ := FindAllPrimitiveSquares(fCur)
		want := bruteForcePrimitiveSquares(fCur)
		if len(got) != len(want) {
			t.Fatalf("Fibonacci F_%d (len=%d): got %d want %d", k, len(fCur), len(got), len(want))
		}
	}

	clean, err := ScanCrochemoreRoutine(PresetCrochemoreRoutineSpec("clean_crochemore_square_free", "unit-clean"))
	if err != nil || !clean.GateCrochemoreRoutineSafe || clean.PrimitiveSquaresFound != 0 || clean.Verdict != "CROCHEMORE_1981_SQUARE_FREE" {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := ScanCrochemoreRoutine(PresetCrochemoreRoutineSpec("drift_crochemore_tandem_warn", "unit-warn"))
	if err != nil || warn.GateCrochemoreRoutineSafe || warn.Verdict != "CROCHEMORE_1981_TANDEM_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	storm, err := ScanCrochemoreRoutine(PresetCrochemoreRoutineSpec("storm_crochemore_retry_breach", "unit-storm"))
	if err != nil || storm.GateCrochemoreRoutineSafe || storm.Verdict != "CROCHEMORE_1981_STORM_BREACH" {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
