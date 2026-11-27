package simonstrings

import "testing"

func TestSimonAutomatonExhaustiveTernaryAndPresets(t *testing.T) {
	text := []byte("abacabadabacabacbabacabadabacabaabacabcbabacaba")
	alpha := []byte{'a', 'b', 'c'}
	for m := 1; m <= 6; m++ {
		total := 1
		for i := 0; i < m; i++ {
			total *= 3
		}
		for code := 0; code < total; code++ {
			pat := make([]byte, m)
			tmp := code
			for i := 0; i < m; i++ {
				pat[i] = alpha[tmp%3]
				tmp /= 3
			}
			aut := BuildSimonAutomaton(pat)
			if aut.elevatedBackCount > m-1 {
				t.Fatalf("Simon sparse bound violated on pat=%q: elevated=%d > m-1=%d", string(pat), aut.elevatedBackCount, m-1)
			}
			got, insp := aut.Search(text)
			if insp > 2*len(text)-1 {
				t.Fatalf("Hancart 2N-1 bound violated on pat=%q: insp=%d > %d", string(pat), insp, 2*len(text)-1)
			}
			want := naiveSimonPositions(text, pat)
			if len(got) != len(want) {
				t.Fatalf("match mismatch on pat=%q: got=%v want=%v", string(pat), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("index mismatch on pat=%q: got=%v want=%v", string(pat), got, want)
				}
			}
		}
	}

	clean, err := CertifySimonStrings(PresetSimonSpec("certified_simon_sparse_automaton_clean", "sim-484-clean"))
	if err != nil {
		t.Fatalf("CertifySimonStrings clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_SIMON_SPARSE_AUTOMATON_CLEAN" || !clean.GateSimonSafe || !clean.SparseBackEdgeBoundMOK || !clean.HancartDelayTwoNMinus1OK || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean Simon report: %+v", clean)
	}

	warnRep, err := CertifySimonStrings(PresetSimonSpec("back_edge_reentry_near_cap_warn", "sim-484-warn"))
	if err != nil {
		t.Fatalf("CertifySimonStrings warn: %v", err)
	}
	if warnRep.Verdict != "WARN_SIMON_BACK_EDGE_NEAR_CAP" || !warnRep.GateSimonSafe {
		t.Fatalf("unexpected warn Simon report: %+v", warnRep)
	}

	brkRep, err := CertifySimonStrings(PresetSimonSpec("critical_tamper_simon_breach", "sim-484-breach"))
	if err != nil {
		t.Fatalf("CertifySimonStrings breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_SIMON_CRITICAL_TAMPER" || brkRep.GateSimonSafe {
		t.Fatalf("unexpected breach Simon report: %+v", brkRep)
	}
}
