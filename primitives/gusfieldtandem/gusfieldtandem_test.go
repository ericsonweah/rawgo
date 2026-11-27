package gusfieldtandem

import (
	"bytes"
	"testing"
)

func TestGusfieldTandemExhaustive3279TernaryStringsN1To7(t *testing.T) {
	alphabet := []byte{'a', 'b', 'c'}
	tested := 0

	var gen func(prefix []byte, targetLen int)
	gen = func(prefix []byte, targetLen int) {
		if len(prefix) == targetLen {
			tested++
			factors := ComputeLZSFactors(prefix)
			if !bytes.Equal(bytes.Join(factors, nil), prefix) {
				t.Fatalf("LZ s-factorization mismatch on %q", string(prefix))
			}
			gotVocab, primCnt, _ := ExtractTandemVocabulary(prefix)
			wantVocab := bruteForceTandemVocabulary(prefix)
			if !sameStrings(gotVocab, wantVocab) {
				t.Fatalf("string %q tandem vocab mismatch: got=%v want=%v", string(prefix), gotVocab, wantVocab)
			}
			if len(gotVocab) > len(prefix) || primCnt > len(gotVocab) {
				t.Fatalf("string %q violated |Vocab| <= |S|: vocab=%d prim=%d n=%d",
					string(prefix), len(gotVocab), primCnt, len(prefix))
			}
			return
		}
		for _, ch := range alphabet {
			gen(append(prefix, ch), targetLen)
		}
	}

	for n := 1; n <= 7; n++ {
		gen(make([]byte, 0, n), n)
	}
	if tested != 3279 {
		t.Fatalf("expected 3279 ternary strings, tested %d", tested)
	}
}

func TestGusfieldTandemPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetGusfieldTandemSpec("squarefree_span_pipeline", "gtd-pass")
	passRep, err := ScanGusfieldTandem(passSpec)
	if err != nil {
		t.Fatalf("ScanGusfieldTandem(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 531 || passRep.Verdict != "PASS" || !passRep.GateGusfieldTandemSafe {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := ScanGusfieldTandem(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := ScanGusfieldTandem(PresetGusfieldTandemSpec("warn_tandem_backoff_echo", "gtd-warn"))
	if err != nil || warnRep.Verdict != "WARN_GUSFIELD_TANDEM_ECHO" || !warnRep.GateGusfieldTandemSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	stormRep, err := ScanGusfieldTandem(PresetGusfieldTandemSpec("storm_tandem_cascade_loop", "gtd-storm"))
	if err != nil || stormRep.Verdict != "BLOCK_GUSFIELD_TANDEM_STORM" || stormRep.GateGusfieldTandemSafe {
		t.Fatalf("unexpected storm report: %+v err=%v", stormRep, err)
	}
}
