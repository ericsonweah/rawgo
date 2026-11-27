package apostolicobreslauer_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/apostolicobreslauer"
)

func TestApostolicoBreslauerPresetsAndOrdinal603(t *testing.T) {
	if apostolicobreslauer.PrimitiveOrdinal != 603 {
		t.Fatalf("expected PrimitiveOrdinal 603, got %d", apostolicobreslauer.PrimitiveOrdinal)
	}

	clean, err := apostolicobreslauer.ScanApostolicoBreslauer(apostolicobreslauer.PresetApostolicoBreslauerSpec("clean_apostolico_breslauer_square_free", "abr-clean"))
	if err != nil {
		t.Fatalf("ScanApostolicoBreslauer(clean): %v", err)
	}
	if clean.Verdict != "APOSTOLICO_BRESLAUER_SQUARE_FREE" || !clean.GateApostolicoBreslauerSafe || clean.TotalPrimitiveSquares != 0 || !clean.WitnessDuelConsistentOK || !clean.BruteForceOracleMatched {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := apostolicobreslauer.ScanApostolicoBreslauer(apostolicobreslauer.PresetApostolicoBreslauerSpec("drift_apostolico_breslauer_warn", "abr-warn"))
	if err != nil || warn.Verdict != "APOSTOLICO_BRESLAUER_TANDEM_WARN" || warn.GateApostolicoBreslauerSafe || !warn.BruteForceOracleMatched {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := apostolicobreslauer.ScanApostolicoBreslauer(apostolicobreslauer.PresetApostolicoBreslauerSpec("storm_apostolico_breslauer_breach", "abr-breach"))
	if err != nil || breach.Verdict != "APOSTOLICO_BRESLAUER_STORM_BREACH" || breach.GateApostolicoBreslauerSafe || !breach.BruteForceOracleMatched {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestApostolicoBreslauerAll8188BinaryWordsAndFibonacci(t *testing.T) {
	totalChecked := 0
	for length := 2; length <= 12; length++ {
		limit := 1 << length
		buf := make([]byte, length)
		for mask := 0; mask < limit; mask++ {
			for b := 0; b < length; b++ {
				if (mask>>b)&1 == 1 {
					buf[b] = 'b'
				} else {
					buf[b] = 'a'
				}
			}
			got, _, _, witOK := apostolicobreslauer.FindAllPrimitiveSquares(buf)
			want := apostolicobreslauer.BruteForcePrimitiveSquaresOracle(buf)
			if !witOK || len(got) != len(want) {
				t.Fatalf("binary word %q mismatch: witOK=%v got=%v want=%v", string(buf), witOK, got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("binary word %q idx %d: got=%v want=%v", string(buf), i, got[i], want[i])
				}
			}
			totalChecked++
		}
	}
	if totalChecked != 8188 {
		t.Fatalf("expected 8188 binary words, checked %d", totalChecked)
	}

	// Fibonacci words F_3 .. F_11 (maximally square-dense Sturmian words!)
	fPrev, fCur := "b", "a"
	for k := 2; k <= 11; k++ {
		fPrev, fCur = fCur, fCur+fPrev
		if k < 3 {
			continue
		}
		raw := []byte(fCur)
		got, _, _, witOK := apostolicobreslauer.FindAllPrimitiveSquares(raw)
		want := apostolicobreslauer.BruteForcePrimitiveSquaresOracle(raw)
		if !witOK || len(got) != len(want) {
			t.Fatalf("Fibonacci F_%d (len=%d) mismatch: got=%d want=%d", k, len(raw), len(got), len(want))
		}
	}
}
