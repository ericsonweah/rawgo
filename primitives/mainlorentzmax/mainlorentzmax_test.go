package mainlorentzmax_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mainlorentzmax"
)

func TestMainLorentzMaxPresets(t *testing.T) {
	clean, err := mainlorentzmax.ScanMainLorentzMax(
		mainlorentzmax.PresetMainLorentzMaxSpec("clean_mainlorentz_run_free", "test-clean-611"),
	)
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if !clean.GateMainLorentzMaxSafe || clean.Verdict != "MAIN_LORENTZ_1984_RUN_FREE" || clean.MaximalRunsFound != 0 || clean.PrimitiveOrdinal != 611 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := mainlorentzmax.ScanMainLorentzMax(
		mainlorentzmax.PresetMainLorentzMaxSpec("drift_mainlorentz_tandem_warn", "test-warn-611"),
	)
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.GateMainLorentzMaxSafe || warn.Verdict != "MAIN_LORENTZ_1984_RUN_WARN" || warn.MaximalRunsFound < 1 {
		t.Fatalf("unexpected warn report: %+v", warn)
	}

	storm, err := mainlorentzmax.ScanMainLorentzMax(
		mainlorentzmax.PresetMainLorentzMaxSpec("storm_mainlorentz_fibonacci_breach", "test-storm-611"),
	)
	if err != nil {
		t.Fatalf("storm preset failed: %v", err)
	}
	if storm.GateMainLorentzMaxSafe || storm.Verdict != "MAIN_LORENTZ_1984_STORM_BREACH" || storm.MaximalRunsFound <= storm.TraceCount {
		t.Fatalf("unexpected storm report: %+v", storm)
	}
}

func TestMainLorentzMaxExhaustiveBinaryWords2To12AndFibonacciVsOracle(t *testing.T) {
	// Exhaustive verification across all 8,188 binary strings of lengths n = 2..12!
	for n := 2; n <= 12; n++ {
		totalMasks := 1 << uint(n)
		buf := make([]byte, n)
		for mask := 0; mask < totalMasks; mask++ {
			for bit := 0; bit < n; bit++ {
				if (mask>>uint(bit))&1 == 1 {
					buf[bit] = '1'
				} else {
					buf[bit] = '0'
				}
			}
			got, _ := mainlorentzmax.EnumerateMaximalRuns(buf)
			want := mainlorentzmax.BruteForceMaximalRunsOracle(buf)
			if len(got) != len(want) {
				t.Fatalf("n=%d word=%q run count mismatch: got=%d want=%d\ngot=%+v\nwant=%+v", n, string(buf), len(got), len(want), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("n=%d word=%q idx=%d mismatch: got=%+v want=%+v", n, string(buf), i, got[i], want[i])
				}
			}
		}
	}

	// Fibonacci words F_3 .. F_11 vs exact brute-force oracle!
	f0, f1 := "b", "a"
	for k := 2; k <= 11; k++ {
		f0, f1 = f1, f1+f0
		if k < 3 {
			continue
		}
		b := []byte(f1)
		got, _ := mainlorentzmax.EnumerateMaximalRuns(b)
		want := mainlorentzmax.BruteForceMaximalRunsOracle(b)
		if len(got) != len(want) {
			t.Fatalf("Fibonacci F_%d (len=%d) run count mismatch: got=%d want=%d", k, len(b), len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("Fibonacci F_%d idx=%d mismatch: got=%+v want=%+v", k, i, got[i], want[i])
			}
		}
	}
}
