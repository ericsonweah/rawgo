package karpmillerrosenberg

import "testing"

func TestKMRExhaustive3279TernaryStringsN1To7(t *testing.T) {
	alphabet := []byte{'a', 'b', 'c'}
	tested := 0

	var gen func(buf []byte, targetLen int)
	gen = func(buf []byte, targetLen int) {
		if len(buf) == targetLen {
			tested++
			s := string(buf)
			kmr := BuildKMR(s)
			if !kmr.VerifyBijection() {
				t.Fatalf("VerifyBijection failed on %q", s)
			}
			gotL, _, _ := kmr.LongestRepeatedSubstring()
			wantL := bruteForceLongestRepeatLen(s)
			if gotL != wantL {
				t.Fatalf("string %q LongestRepeatedSubstring got=%d want=%d", s, gotL, wantL)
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
		t.Fatalf("expected 3279 ternary strings, tested %d", tested)
	}
}

func TestKMRPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetKarpMillerRosenbergSpec("unique_span_correlation", "kmr-pass")
	passRep, err := ScanKarpMillerRosenberg(passSpec)
	if err != nil {
		t.Fatalf("ScanKarpMillerRosenberg(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 527 || passRep.Verdict != "PASS" || !passRep.GateKMRSafe {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := ScanKarpMillerRosenberg(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := ScanKarpMillerRosenberg(PresetKarpMillerRosenbergSpec("warn_repeated_poll_motif", "kmr-warn"))
	if err != nil || warnRep.Verdict != "WARN_KMR_REPEATED_MOTIF" || !warnRep.GateKMRSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	stormRep, err := ScanKarpMillerRosenberg(PresetKarpMillerRosenbergSpec("storm_livelock_trace_cycle", "kmr-storm"))
	if err != nil || stormRep.Verdict != "BLOCK_KMR_LIVELOCK_CYCLE" || stormRep.GateKMRSafe {
		t.Fatalf("unexpected storm report: %+v err=%v", stormRep, err)
	}
}
