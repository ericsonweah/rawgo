package apostolico

import "testing"

func TestApostolicoThreeHalvesBoundExhaustiveBinaryAndPresets(t *testing.T) {
	repOK, err := CertifyApostolico(PresetApostolicoSpec("certified_apostolico_three_halves_clean", "clean-apc"))
	if err != nil || !repOK.GateApostolicoSafe || repOK.Verdict != "CERTIFIED_APOSTOLICO_3N2_BOUND_CLEAN" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.ThreeHalvesNBoundOK || !repOK.TaggedKMPTableValidOK || !repOK.NaiveOracleAgreementOK {
		t.Fatalf("expected all Apostolico-Crochemore invariants true, got %+v", repOK)
	}

	repWarn, err := CertifyApostolico(PresetApostolicoSpec("unary_border_retry_near_cap_warn", "warn-apc"))
	if err != nil || !repWarn.GateApostolicoSafe || repWarn.Verdict != "WARN_APOSTOLICO_BORDER_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := CertifyApostolico(PresetApostolicoSpec("critical_tamper_apostolico_breach", "breach-apc"))
	if err != nil || repBreach.GateApostolicoSafe || repBreach.Verdict != "BREACH_APOSTOLICO_CRITICAL_TAMPER" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}

	// Exhaustive verification over all binary patterns of length 1..6 against worst-case Fibonacci/periodic text
	fibA, fibB := "b", "a"
	for len(fibB) < 89 {
		fibA, fibB = fibB, fibB+fibA
	}
	text := []byte(fibB + "aaaaaaaabaabaaab")
	bound := (3*len(text) + 1) / 2
	for m := 1; m <= 6; m++ {
		for mask := 0; mask < (1 << m); mask++ {
			pat := make([]byte, m)
			for bit := 0; bit < m; bit++ {
				if (mask>>bit)&1 == 1 {
					pat[bit] = 'b'
				} else {
					pat[bit] = 'a'
				}
			}
			got, comps, _, tOK, sErr := SearchApostolicoCrochemore(text, pat)
			if sErr != nil || !tOK || comps > bound {
				t.Fatalf("failed for %q: comps=%d bound=%d tOK=%v err=%v", string(pat), comps, bound, tOK, sErr)
			}
			want := naiveOffsets(text, pat)
			if len(got) != len(want) {
				t.Fatalf("count mismatch for %q: got %v want %v", string(pat), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("offset mismatch at %d for %q: got %d want %d", i, string(pat), got[i], want[i])
				}
			}
		}
	}
}
