package deolindalyndon_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
)

func TestDeolindaLyndonAllBinaryWordsAndFibonacci(t *testing.T) {
	if deolindalyndon.PrimitiveOrdinal != 543 {
		t.Fatalf("expected ordinal 543, got %d", deolindalyndon.PrimitiveOrdinal)
	}

	// Exhaustively verify all 4,092 binary words of length N=2..11.
	checked := 0
	for n := 2; n <= 11; n++ {
		total := 1 << n
		buf := make([]byte, n)
		for mask := 0; mask < total; mask++ {
			for bit := 0; bit < n; bit++ {
				if (mask>>bit)&1 == 1 {
					buf[bit] = 'b'
				} else {
					buf[bit] = 'a'
				}
			}
			rep, err := deolindalyndon.ScanDeolindaLyndon(deolindalyndon.DeolindaLyndonSpec{
				ScannerName:     "bin-exhaustive",
				Preset:          "custom",
				AnomalyScoreCap: 100,
				Streams: []deolindalyndon.TraceStreamSpec{
					{StreamID: "w", Trace: string(buf), Severity: "info", Weight: 0},
				},
			})
			if err != nil {
				t.Fatalf("ScanDeolindaLyndon(%q): %v", string(buf), err)
			}
			if !rep.CFLTheoremProvenOK || !rep.StandardRightSplitProvenOK || !rep.RunsTheoremLessThanNOK || !rep.BruteForceOracleExactOK {
				t.Fatalf("word %q failed Lyndon/Runs invariants: %+v", string(buf), rep)
			}
			checked++
		}
	}
	if checked != 4092 {
		t.Fatalf("expected 4092 binary words checked, got %d", checked)
	}

	// Verify Fibonacci words F_6..F_10 (classic rich-runs words).
	fPrev, fCur := "b", "a"
	for k := 2; k <= 10; k++ {
		fPrev, fCur = fCur, fCur+fPrev
		if len(fCur) >= 3 {
			rep, err := deolindalyndon.ScanDeolindaLyndon(deolindalyndon.DeolindaLyndonSpec{
				ScannerName:     "fib",
				Preset:          "custom",
				AnomalyScoreCap: 100,
				Streams:         []deolindalyndon.TraceStreamSpec{{StreamID: "fib", Trace: fCur, Severity: "info"}},
			})
			if err != nil || !rep.BruteForceOracleExactOK || !rep.RunsTheoremLessThanNOK || !rep.CFLTheoremProvenOK {
				t.Fatalf("Fibonacci k=%d failed: rep=%+v err=%v", k, rep, err)
			}
		}
	}
}

func TestDeolindaLyndonPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"clean_lyndon_tree_traces", "PASS", true},
		{"warn_lyndon_right_split_echo", "WARN_DEOLINDALYNDON_SPLIT_ECHO", false},
		{"storm_lyndon_tree_cascade", "BLOCK_DEOLINDALYNDON_RUN_STORM", false},
	} {
		rep, err := deolindalyndon.ScanDeolindaLyndon(deolindalyndon.PresetDeolindaLyndonSpec(tc.preset, "dln-"+tc.preset))
		if err != nil {
			t.Fatalf("ScanDeolindaLyndon(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateDeolindaLyndonSafe != tc.safe || !rep.BruteForceOracleExactOK {
			t.Fatalf("unexpected report for %s: %+v", tc.preset, rep)
		}
	}
}
