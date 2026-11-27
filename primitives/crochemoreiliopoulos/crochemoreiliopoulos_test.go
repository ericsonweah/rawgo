package crochemoreiliopoulos_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos"
)

func TestCrochemoreIliopoulosBinaryExhaustiveFibonacciAndPresets(t *testing.T) {
	if crochemoreiliopoulos.PrimitiveOrdinal != 559 {
		t.Fatalf("expected PrimitiveOrdinal=559, got %d", crochemoreiliopoulos.PrimitiveOrdinal)
	}

	// Exhaustive verification across all 4,092 non-empty binary words of length 2..11
	tested := 0
	for length := 2; length <= 11; length++ {
		limit := 1 << length
		for mask := 0; mask < limit; mask++ {
			b := make([]byte, length)
			for bit := 0; bit < length; bit++ {
				if (mask>>bit)&1 == 1 {
					b[bit] = 'b'
				} else {
					b[bit] = 'a'
				}
			}
			w := string(b)
			tested++
			got, _ := crochemoreiliopoulos.EnumerateLyndonMaximalRuns(w)
			want := crochemoreiliopoulos.BruteForceMaximalRunsOracle(w)
			if len(got) != len(want) || len(got) >= length {
				t.Fatalf("runs mismatch on %q: got=%d want=%d", w, len(got), len(want))
			}
			cubic := 0
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("run[%d] mismatch on %q: got=%+v want=%+v", i, w, got[i], want[i])
				}
				if got[i].IsCubicRun {
					cubic++
				}
			}
			if 2*cubic >= length {
				t.Fatalf("Cubic Runs Theorem (2*cubic < N) violated on %q: cubic=%d N=%d", w, cubic, length)
			}
		}
	}
	if tested != 4092 {
		t.Fatalf("expected 4092 binary words tested, got %d", tested)
	}

	// Fibonacci words f_6..f_9 (extremal run-rich Sturmian words)
	fPrev, fCur := "b", "a"
	for step := 2; step <= 9; step++ {
		fPrev, fCur = fCur, fCur+fPrev
		if len(fCur) >= 8 {
			got, _ := crochemoreiliopoulos.EnumerateLyndonMaximalRuns(fCur)
			want := crochemoreiliopoulos.BruteForceMaximalRunsOracle(fCur)
			if len(got) != len(want) {
				t.Fatalf("Fibonacci step %d mismatch: got=%d want=%d", step, len(got), len(want))
			}
		}
	}

	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"clean_lyndon_cubic_free_traces", "PASS", true},
		{"warn_cubic_retry_oscillation", "WARN_CROCHEMOREILIOPOULOS_CUBIC_DRIFT", true},
		{"storm_cubic_run_cascade", "BLOCK_CROCHEMOREILIOPOULOS_CUBIC_STORM", false},
	} {
		rep, err := crochemoreiliopoulos.ScanCrochemoreIliopoulos(crochemoreiliopoulos.PresetCrochemoreIliopoulosSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("ScanCrochemoreIliopoulos(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateCrochemoreIliopoulosSafe != tc.safe || !rep.CubicHalfNTheoremAllOK || !rep.LyndonOracleExactAllOK {
			t.Fatalf("unexpected preset %s report: %+v", tc.preset, rep)
		}
	}
}
