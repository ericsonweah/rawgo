package mainlorentzsquares

import (
	"testing"
)

func TestExhaustiveBinaryWords8188AndFibonacciExactOracle(t *testing.T) {
	tested := 0
	for n := 2; n <= 12; n++ {
		limit := 1 << n
		buf := make([]byte, n)
		for mask := 0; mask < limit; mask++ {
			for b := 0; b < n; b++ {
				if (mask>>b)&1 == 1 {
					buf[b] = 'b'
				} else {
					buf[b] = 'a'
				}
			}
			tested++
			blocks, _ := FindMainLorentzBlocks(buf)
			got, disjointOK := ExpandBlocksToSquares(blocks)
			if !disjointOK {
				t.Fatalf("duplicate square emitted on word %q: blocks=%+v", string(buf), blocks)
			}
			want := BruteForceSquaresOracle(buf)
			if len(got) != len(want) {
				t.Fatalf("square count mismatch on %q: got=%v want=%v", string(buf), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("square[%d] mismatch on %q: got=%+v want=%+v", i, string(buf), got[i], want[i])
				}
			}
		}
	}
	if tested != 8188 {
		t.Fatalf("expected 8188 binary words for n=2..12, tested %d", tested)
	}

	// Verify Fibonacci words F_3..F_11 (lengths 2..144) which maximize periodic repetitions.
	fPrev, fCur := []byte("b"), []byte("ab")
	for k := 3; k <= 11; k++ {
		blocks, _ := FindMainLorentzBlocks(fCur)
		got, disjointOK := ExpandBlocksToSquares(blocks)
		want := BruteForceSquaresOracle(fCur)
		if !disjointOK || len(got) != len(want) {
			t.Fatalf("Fibonacci F_%d (len=%d) mismatch: disjoint=%v got=%d want=%d", k, len(fCur), disjointOK, len(got), len(want))
		}
		next := make([]byte, 0, len(fCur)+len(fPrev))
		next = append(next, fCur...)
		next = append(next, fPrev...)
		fPrev, fCur = fCur, next
	}
}

func TestPresetsAndOrdinal591(t *testing.T) {
	if PrimitiveOrdinal != 591 {
		t.Fatalf("expected PrimitiveOrdinal=591, got %d", PrimitiveOrdinal)
	}
	clean, err := ScanMainLorentzSquares(PresetMainLorentzSquaresSpec("clean_main_lorentz_square_free_traces", "test-591"))
	if err != nil {
		t.Fatalf("ScanMainLorentzSquares clean: %v", err)
	}
	if !clean.GateMainLorentzSquaresSafe || clean.TotalTandemSquares != 0 || clean.SquareFreeStreamsCount != 3 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := ScanMainLorentzSquares(PresetMainLorentzSquaresSpec("drift_main_lorentz_tandem_warn", "test-591"))
	if err != nil || warnRep.GateMainLorentzSquaresSafe || warnRep.Verdict != "MAIN_LORENTZ_TANDEM_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	storm, err := ScanMainLorentzSquares(PresetMainLorentzSquaresSpec("storm_main_lorentz_square_critical", "test-591"))
	if err != nil || storm.GateMainLorentzSquaresSafe || storm.Verdict != "MAIN_LORENTZ_TANDEM_STORM" {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
