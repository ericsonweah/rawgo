package badkobehruns_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/badkobehruns"
)

func TestExhaustiveBinary4092AndFibonacciWords(t *testing.T) {
	count := 0
	for length := 2; length <= 11; length++ {
		limit := 1 << uint(length)
		buf := make([]byte, length)
		for mask := 0; mask < limit; mask++ {
			for bit := 0; bit < length; bit++ {
				if (mask>>uint(bit))&1 == 1 {
					buf[bit] = 'b'
				} else {
					buf[bit] = 'a'
				}
			}
			count++
			cert := badkobehruns.CertifyString(string(buf))
			if !cert.RunsLessThanNHolds || !cert.DistinctSquaresAtMostNHolds || !cert.EveryRunMinSquareAndLRootOK || !cert.OracleExactMatchOK {
				t.Fatalf("invariant failed on %q: %+v", string(buf), cert)
			}
		}
	}
	if count != 4092 {
		t.Fatalf("expected 4092 binary words, tested %d", count)
	}

	// Fibonacci words F_3 .. F_11
	fPrev, fCur := "b", "a"
	for k := 3; k <= 11; k++ {
		fPrev, fCur = fCur, fCur+fPrev
		cert := badkobehruns.CertifyString(fCur)
		if !cert.RunsLessThanNHolds || !cert.DistinctSquaresAtMostNHolds || !cert.EveryRunMinSquareAndLRootOK || !cert.OracleExactMatchOK {
			t.Fatalf("Fibonacci F_%d invariant failed: %+v", k, cert)
		}
	}
}

func TestPresetsAndScanReports(t *testing.T) {
	clean, err := badkobehruns.ScanBadkobehRuns(badkobehruns.PresetBadkobehRunsSpec("clean_badkobeh_minsquare_traces", "test-clean"))
	if err != nil || clean.Verdict != "PASS" || !clean.GateBadkobehRunsSafe || clean.PrimitiveOrdinal != 567 || clean.TotalMaximalRunsCount != 0 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}

	warn, err := badkobehruns.ScanBadkobehRuns(badkobehruns.PresetBadkobehRunsSpec("warn_badkobeh_square_oscillation", "test-warn"))
	if err != nil || warn.Verdict != "WARN_BADKOBEHRUNS_SQUARE_DRIFT" || !warn.GateBadkobehRunsSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	storm, err := badkobehruns.ScanBadkobehRuns(badkobehruns.PresetBadkobehRunsSpec("storm_badkobeh_minsquare_cascade", "test-storm"))
	if err != nil || storm.Verdict != "BLOCK_BADKOBEHRUNS_SQUARE_STORM" || storm.GateBadkobehRunsSafe {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
