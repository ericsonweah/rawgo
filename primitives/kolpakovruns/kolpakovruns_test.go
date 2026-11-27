package kolpakovruns_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
)

func TestKolpakovRunsExhaustiveBinaryWordsAndFibonacci(t *testing.T) {
	// Test all binary words of length 4..11
	checked := 0
	for length := 4; length <= 11; length++ {
		total := 1 << uint(length)
		buf := make([]byte, length)
		for mask := 0; mask < total; mask++ {
			for b := 0; b < length; b++ {
				if (mask & (1 << uint(b))) != 0 {
					buf[b] = 'b'
				} else {
					buf[b] = 'a'
				}
			}
			rep, err := kolpakovruns.ScanKolpakovRuns(kolpakovruns.KolpakovRunsSpec{
				ScannerName:     "exhaustive",
				Preset:          "custom",
				MinGap:          1,
				MaxGap:          3,
				MinArmLen:       2,
				AnomalyScoreCap: 100,
				Streams: []kolpakovruns.TraceStreamSpec{
					{StreamID: "bin", Trace: string(buf), Severity: "info", Weight: 0},
				},
			})
			if err != nil {
				t.Fatalf("ScanKolpakovRuns(%q): %v", string(buf), err)
			}
			if !rep.RunsTheoremLessThanNOK || !rep.ExponentSumUnder3NOK || !rep.GappedOracleExactOK {
				t.Fatalf("theorem/oracle failure on %q: %+v", string(buf), rep)
			}
			checked++
		}
	}
	if checked != 4080 {
		t.Fatalf("expected 4080 binary words (lengths 4..11), checked %d", checked)
	}
}

func TestKolpakovRunsPresets(t *testing.T) {
	clean, err := kolpakovruns.ScanKolpakovRuns(kolpakovruns.PresetKolpakovRunsSpec("clean_aperiodic_gapped_traces", "clean-551"))
	if err != nil || !clean.GateKolpakovRunsSafe || clean.Verdict != "PASS" || clean.PrimitiveOrdinal != 551 {
		t.Fatalf("clean preset failed: %+v err=%v", clean, err)
	}
	warn, err := kolpakovruns.ScanKolpakovRuns(kolpakovruns.PresetKolpakovRunsSpec("warn_gapped_retry_echo", "warn-551"))
	if err != nil || warn.GateKolpakovRunsSafe || warn.Verdict != "WARN_KOLPAKOVRUNS_GAPPED_ECHO" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	storm, err := kolpakovruns.ScanKolpakovRuns(kolpakovruns.PresetKolpakovRunsSpec("storm_periodic_gapped_cascade", "storm-551"))
	if err != nil || storm.GateKolpakovRunsSafe || storm.Verdict != "BLOCK_KOLPAKOVRUNS_PERIODIC_STORM" {
		t.Fatalf("storm preset failed: %+v err=%v", storm, err)
	}
}
