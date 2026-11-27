package jeuring

import "testing"

func TestJeuringOnlineExhaustive3279TernaryStringsN1To7(t *testing.T) {
	alphabet := []byte{'a', 'b', 'c'}
	tested := 0

	var gen func(buf []byte, targetLen int)
	gen = func(buf []byte, targetLen int) {
		if len(buf) == targetLen {
			tested++
			s := string(buf)
			got := ScanOnline(s)
			wantSuf, wantPref, wantCenters := bruteForceJeuringOracle(s)
			if !eqInts(got.LongestPalSuffixByPos, wantSuf) {
				t.Fatalf("string %q online suffix mismatch: got=%v want=%v", s, got.LongestPalSuffixByPos, wantSuf)
			}
			if got.LongestPalPrefixLen != wantPref {
				t.Fatalf("string %q longest pal prefix mismatch: got=%d want=%d", s, got.LongestPalPrefixLen, wantPref)
			}
			if !eqInts(got.CenterLengths, wantCenters) {
				t.Fatalf("string %q centers mismatch: got=%v want=%v", s, got.CenterLengths, wantCenters)
			}
			if !got.LinearBound3NSatisfiedOK {
				t.Fatalf("string %q exceeded 3N online comparison bound: comps=%d N=%d", s, got.ByteComparisons, got.LengthN)
			}
			return
		}
		for _, ch := range alphabet {
			gen(append(buf, ch), targetLen)
		}
	}

	for n := 1; n <= 7; n++ {
		gen(make([]byte, 0, n), n)
	}
	if tested != 3279 {
		t.Fatalf("expected 3279 ternary strings (3^1..3^7), tested %d", tested)
	}
}

func TestJeuringPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetJeuringSpec("acyclic_trace_pipeline", "trace-guard-01")
	passRep, err := ScanJeuring(passSpec)
	if err != nil {
		t.Fatalf("ScanJeuring(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 523 || passRep.Verdict != "PASS" || !passRep.GateJeuringSafe {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	if !passRep.AllStreamsLinear3NOK || !passRep.OnlinePrefixSuffixExactOK || !passRep.AllCentersMaximalExactOK {
		t.Fatalf("pass invariants failed: %+v", passRep)
	}
	passRep2, _ := ScanJeuring(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := ScanJeuring(PresetJeuringSpec("warn_retry_mirror_bounce", "trace-guard-warn"))
	if err != nil {
		t.Fatalf("ScanJeuring(warn): %v", err)
	}
	if warnRep.Verdict != "WARN_JEURING_SYMMETRY_DRIFT" || !warnRep.GateJeuringSafe || warnRep.WarnLoopsCount < 1 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	stormRep, err := ScanJeuring(PresetJeuringSpec("storm_palindromic_rollback_loop", "trace-guard-storm"))
	if err != nil {
		t.Fatalf("ScanJeuring(storm): %v", err)
	}
	if stormRep.Verdict != "BLOCK_JEURING_ROLLBACK_STORM" || stormRep.GateJeuringSafe || stormRep.CriticalLoopsCount < 2 {
		t.Fatalf("unexpected storm report: %+v", stormRep)
	}
}
