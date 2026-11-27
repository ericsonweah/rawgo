package smythrun

import (
	"testing"
)

func TestFibonacciThueMorseAndExhaustiveBinaryWordsMatchOracleAndRunsTheorem(t *testing.T) {
	// 1. Fibonacci words F_3..F_12 (rich in maximal periodicities, approaching ~0.944*N runs!)
	f0, f1 := "b", "a"
	for k := 0; k < 10; k++ {
		f0, f1 = f1, f1+f0
		b := []byte(f1)
		got, _ := ComputeMaximalRuns(b)
		want := BruteForceMaximalRuns(b)
		if len(got) >= len(b) {
			t.Fatalf("Runs Theorem violated on Fibonacci len=%d: got %d runs", len(b), len(got))
		}
		if len(got) != len(want) {
			t.Fatalf("Fibonacci len=%d: got %d runs, want %d", len(b), len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("Fibonacci mismatch at %d: got %+v want %+v", i, got[i], want[i])
			}
		}
	}

	// 2. Thue-Morse overlap-free word (every run has exponent <= 2.0!)
	tm := []byte{'a'}
	for step := 0; step < 8; step++ {
		curLen := len(tm)
		for i := 0; i < curLen; i++ {
			if tm[i] == 'a' {
				tm = append(tm, 'b')
			} else {
				tm = append(tm, 'a')
			}
		}
	}
	tmRuns, _ := ComputeMaximalRuns(tm)
	tmWant := BruteForceMaximalRuns(tm)
	if len(tmRuns) != len(tmWant) || len(tmRuns) >= len(tm) {
		t.Fatalf("Thue-Morse mismatch got=%d want=%d len=%d", len(tmRuns), len(tmWant), len(tm))
	}
	for _, rn := range tmRuns {
		if rn.Exponent > 2.000001 {
			t.Fatalf("Thue-Morse word should be overlap-free (exponent <= 2), got %+v", rn)
		}
	}

	// 3. Exhaustive check over all binary strings of lengths 2..11 (4,092 strings)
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
			got, _ := ComputeMaximalRuns(buf)
			want := BruteForceMaximalRuns(buf)
			if len(got) >= length || len(got) != len(want) {
				t.Fatalf("word %q: got=%d want=%d", string(buf), len(got), len(want))
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("word %q run[%d]: got=%+v want=%+v", string(buf), i, got[i], want[i])
				}
			}
		}
	}
}

func TestPresetsCleanWarnAndStorm(t *testing.T) {
	clean, err := ScanSmythRun(PresetSmythRunSpec("clean_aperiodic_span_trace", "clean-535"))
	if err != nil || clean.Verdict != "PASS" || !clean.GateSmythRunSafe || clean.PrimitiveOrdinal != 535 || !clean.RunsTheoremRhoLtNProvenOK {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}

	warn, err := ScanSmythRun(PresetSmythRunSpec("warn_retry_run_echo", "warn-535"))
	if err != nil || warn.Verdict != "WARN_SMYTHRUN_RETRY_ECHO" || !warn.GateSmythRunSafe || warn.WarnStreamsCount == 0 {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	storm, err := ScanSmythRun(PresetSmythRunSpec("storm_runaway_lyndon_cascade", "storm-535"))
	if err != nil || storm.Verdict != "BLOCK_SMYTHRUN_PERIODIC_STORM" || storm.GateSmythRunSafe || storm.CriticalStreamsCount == 0 {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
