package raita

import "testing"

func TestRaitaPresetsAndExhaustiveTernaryOracle(t *testing.T) {
	t.Parallel()

	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_raita_lfm_clean", "CERTIFIED_RAITA_LFM_CLEAN", true},
		{"elevated_raita_guard_warn", "WARN_RAITA_SIGNATURE_DRIFT", true},
		{"critical_raita_breach", "CRITICAL_RAITA_SIGNATURE_BREACH", false},
	}

	for _, tc := range cases {
		rep, err := CertifyRaita(PresetRaitaSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("CertifyRaita(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.wantVerdict || rep.GateRaitaSafe != tc.wantSafe {
			t.Fatalf("preset %s: got verdict=%s safe=%v (risk=%d), want verdict=%s safe=%v",
				tc.preset, rep.Verdict, rep.GateRaitaSafe, rep.WeightedRiskScore, tc.wantVerdict, tc.wantSafe)
		}
		if !rep.ThreeGuardOrderSoundOK || !rep.SublinearStrideSavedOK || !rep.BruteForceOracleExactOK {
			t.Fatalf("preset %s failed invariants: %+v", tc.preset, rep)
		}
		if len(rep.ProofDigestSHA256) != 64 {
			t.Fatalf("expected 64-hex SHA256 digest, got %q", rep.ProofDigestSHA256)
		}
	}

	// Exhaustively verify all 1,092 ternary patterns of lengths 1..6 against a rich de Bruijn-style ternary corpus.
	corpus := []byte("001020001112220120210022110101212020112001221021200021120102201210")
	alpha := []byte{'0', '1', '2'}
	totalChecked := 0
	var gen func(cur []byte, targetLen int)
	gen = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			totalChecked++
			got, st, err := SearchRaita(corpus, cur)
			if err != nil {
				t.Fatalf("SearchRaita(%q): %v", cur, err)
			}
			want := BruteForceOffsets(corpus, cur)
			if !equalIntSlices(got, want) {
				t.Fatalf("pattern %q mismatch: got %v, want %v", cur, got, want)
			}
			if targetLen >= 3 {
				sum := st.RejectedAtLastGuard + st.RejectedAtFirstGuard + st.RejectedAtMidGuard + st.InteriorScansCount
				if sum != st.WindowsAligned {
					t.Fatalf("pattern %q guard accounting mismatch: %d != %d", cur, sum, st.WindowsAligned)
				}
			}
			return
		}
		for _, ch := range alpha {
			gen(append(cur, ch), targetLen)
		}
	}
	for m := 1; m <= 6; m++ {
		gen(nil, m)
	}
	if totalChecked != 1092 {
		t.Fatalf("expected 1092 ternary patterns checked, got %d", totalChecked)
	}
}
