package radoszewskiruns_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/radoszewskiruns"
)

func TestExhaustiveBinaryWordsAndFibonacciCubicRunsBound(t *testing.T) {
	checked := 0
	for n := 2; n <= 12; n++ {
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
			checked++
			_, _, cubicOK, runsOK, apOK, oracleOK := radoszewskiruns.VerifyWordCubicAndInternalInvariants(buf)
			if !cubicOK || !runsOK || !apOK || !oracleOK {
				t.Fatalf("word %q failed Radoszewski-Rytter invariants: cubicOK=%v runsOK=%v apOK=%v oracleOK=%v",
					buf, cubicOK, runsOK, apOK, oracleOK)
			}
		}
	}
	if checked != 8188 {
		t.Fatalf("expected 8,188 binary words (n=2..12), checked %d", checked)
	}

	// Verify Fibonacci words F_3 .. F_11
	f0, f1 := "b", "ab"
	for k := 3; k <= 11; k++ {
		f0, f1 = f1, f1+f0
		_, _, cubicOK, runsOK, apOK, oracleOK := radoszewskiruns.VerifyWordCubicAndInternalInvariants([]byte(f1))
		if !cubicOK || !runsOK || !apOK || !oracleOK {
			t.Fatalf("Fibonacci word F_%d (len=%d) failed invariants", k, len(f1))
		}
	}
}

func TestPresetsAndOrdinal(t *testing.T) {
	clean, err := radoszewskiruns.CertifyPreset("clean_radoszewski_cubic_free_traces")
	if err != nil || clean.Verdict != "PASS" || !clean.GateRadoszewskiRunsSafe || clean.PrimitiveOrdinal != 575 || clean.TotalCubicRuns != 0 {
		t.Fatalf("clean preset failed: %+v err=%v", clean, err)
	}

	warn, err := radoszewskiruns.CertifyPreset("warn_radoszewski_internal_period_drift")
	if err != nil || warn.Verdict != "WARN_RADOSZEWSKIRUNS_PERIOD_DRIFT" || warn.GateRadoszewskiRunsSafe {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}

	storm, err := radoszewskiruns.CertifyPreset("storm_radoszewski_cubic_cascade")
	if err != nil || storm.Verdict != "BLOCK_RADOSZEWSKIRUNS_CUBIC_STORM" || storm.GateRadoszewskiRunsSafe || storm.TotalCubicRuns < 2 {
		t.Fatalf("storm preset failed: %+v err=%v", storm, err)
	}
}
