package franeksmyth

import (
	"testing"
)

func TestExhaustiveBinaryWordsObeyCubicHalfAndFraenkelSimpsonTwoSquaresLemma(t *testing.T) {
	// Exhaustive verification across all 4,092 binary strings of lengths 2..11
	for length := 2; length <= 11; length++ {
		buf := make([]byte, length)
		for mask := 0; mask < (1 << length); mask++ {
			for bit := 0; bit < length; bit++ {
				if (mask>>bit)&1 == 1 {
					buf[bit] = 'b'
				} else {
					buf[bit] = 'a'
				}
			}
			_, cubic, sq, maxLastAtPos := AnalyzeCubicRunsAndSquares(buf)
			wantCubic, wantSq := BruteForceCubicAndSquares(buf)
			if cubic != wantCubic || sq != wantSq {
				t.Fatalf("word %q: got cubic=%d sq=%d, want cubic=%d sq=%d", string(buf), cubic, sq, wantCubic, wantSq)
			}
			if 2*cubic > length {
				t.Fatalf("word %q violated cubic <= N/2: cubic=%d N=%d", string(buf), cubic, length)
			}
			if maxLastAtPos > 2 || sq >= 2*length {
				t.Fatalf("word %q violated Fraenkel-Simpson: maxLast=%d sq=%d N=%d", string(buf), maxLastAtPos, sq, length)
			}
		}
	}

	// Franek-Simpson-Smyth / Fibonacci run-rich words
	f0, f1 := "b", "a"
	for i := 0; i < 9; i++ {
		f0, f1 = f1, f1+f0
	}
	_, cubicF, sqF, maxLastF := AnalyzeCubicRunsAndSquares([]byte(f1))
	wCubicF, wSqF := BruteForceCubicAndSquares([]byte(f1))
	if cubicF != wCubicF || sqF != wSqF || maxLastF > 2 {
		t.Fatalf("Fibonacci mismatch cubic=%d/%d sq=%d/%d maxLast=%d", cubicF, wCubicF, sqF, wSqF, maxLastF)
	}
}

func TestPresetsPassWarnAndStorm(t *testing.T) {
	pass, err := ScanFranekSmyth(PresetFranekSmythSpec("clean_subcubic_spans", "pass-539"))
	if err != nil || pass.Verdict != "PASS" || !pass.GateFranekSmythSafe || pass.PrimitiveOrdinal != 539 {
		t.Fatalf("unexpected pass report: %+v err=%v", pass, err)
	}
	warn, err := ScanFranekSmyth(PresetFranekSmythSpec("warn_cubic_backoff_burst", "warn-539"))
	if err != nil || warn.Verdict != "WARN_FRANEKSMYTH_CUBIC_ECHO" || !warn.GateFranekSmythSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	storm, err := ScanFranekSmyth(PresetFranekSmythSpec("storm_cubic_square_saturation", "storm-539"))
	if err != nil || storm.Verdict != "BLOCK_FRANEKSMYTH_CUBIC_STORM" || storm.GateFranekSmythSafe {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
