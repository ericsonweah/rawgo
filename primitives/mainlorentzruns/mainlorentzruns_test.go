package mainlorentzruns_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
)

func TestMainLorentzRunsExhaustiveBinaryAndFibonacci(t *testing.T) {
	// Exhaustive check on all binary words of lengths 2..11 (4092 words)
	for length := 2; length <= 11; length++ {
		total := 1 << length
		for mask := 0; mask < total; mask++ {
			buf := make([]byte, length)
			for b := 0; b < length; b++ {
				if (mask>>b)&1 == 1 {
					buf[b] = 'b'
				} else {
					buf[b] = 'a'
				}
			}
			rep, err := mainlorentzruns.ScanMainLorentzRuns(mainlorentzruns.MainLorentzRunsSpec{
				ScannerName: "exhaust",
				Preset:      "custom",
				Streams:     []mainlorentzruns.TraceStreamSpec{{StreamID: "s", Trace: string(buf), Severity: "info"}},
			})
			if err != nil || !rep.DivideConquerOracleExact {
				t.Fatalf("word %q failed Z-array bijection: %+v err=%v", string(buf), rep, err)
			}
		}
	}

	// Fibonacci words F_7..F_10
	f0, f1 := "b", "a"
	for k := 0; k < 9; k++ {
		f0, f1 = f1, f1+f0
		if len(f1) >= 8 {
			rep, err := mainlorentzruns.ScanMainLorentzRuns(mainlorentzruns.MainLorentzRunsSpec{
				ScannerName: "fib",
				Preset:      "custom",
				Streams:     []mainlorentzruns.TraceStreamSpec{{StreamID: "fib", Trace: f1, Severity: "info"}},
			})
			if err != nil || !rep.DivideConquerOracleExact {
				t.Fatalf("Fibonacci len=%d failed: %+v err=%v", len(f1), rep, err)
			}
		}
	}
}

func TestMainLorentzRunsPresets(t *testing.T) {
	clean, err := mainlorentzruns.ScanMainLorentzRuns(mainlorentzruns.PresetMainLorentzRunsSpec("clean_squarefree_thuemorse", "test-clean"))
	if err != nil || !clean.GateMainLorentzRunsSafe || clean.Verdict != "PASS" || clean.PrimitiveOrdinal != 555 || clean.TotalTandemSquaresCount != 0 {
		t.Fatalf("clean preset failed: %+v err=%v", clean, err)
	}
	warn, err := mainlorentzruns.ScanMainLorentzRuns(mainlorentzruns.PresetMainLorentzRunsSpec("warn_tandem_retry_square", "test-warn"))
	if err != nil || warn.GateMainLorentzRunsSafe || warn.Verdict != "WARN_MAINLORENTZ_TANDEM_SQUARE" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	storm, err := mainlorentzruns.ScanMainLorentzRuns(mainlorentzruns.PresetMainLorentzRunsSpec("storm_cascading_square_burst", "test-storm"))
	if err != nil || storm.GateMainLorentzRunsSafe || storm.Verdict != "BLOCK_MAINLORENTZ_TANDEM_STORM" {
		t.Fatalf("storm preset failed: %+v err=%v", storm, err)
	}
}
