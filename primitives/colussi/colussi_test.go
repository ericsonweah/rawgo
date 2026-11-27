package colussi

import "testing"

func TestColussiPartitionExhaustiveBinaryAndPresets(t *testing.T) {
	repOK, err := CertifyColussi(PresetColussiSpec("certified_colussi_partition_bound_clean", "clean-col"))
	if err != nil || !repOK.GateColussiSafe || repOK.Verdict != "CERTIFIED_COLUSSI_PARTITION_BOUND_CLEAN" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.PartitionBijectionOK || !repOK.ThreeHalvesFloorBoundOK || !repOK.NaiveOracleAgreementOK {
		t.Fatalf("expected all Colussi invariants true: %+v", repOK)
	}

	repWarn, err := CertifyColussi(PresetColussiSpec("hole_shift_retry_near_cap_warn", "warn-col"))
	if err != nil || !repWarn.GateColussiSafe || repWarn.Verdict != "WARN_COLUSSI_HOLE_SHIFT_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBrk, err := CertifyColussi(PresetColussiSpec("critical_tamper_colussi_breach", "brk-col"))
	if err != nil || repBrk.GateColussiSafe || repBrk.Verdict != "BREACH_COLUSSI_CRITICAL_TAMPER" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBrk)
	}

	// Exhaustive binary pattern check for m = 1..7 against periodic & De Bruijn-like binary text
	text := []byte("00010011010111100001010100111011001010101110001101")
	n := len(text)
	floor3N2 := (3 * n) / 2
	for m := 1; m <= 7; m++ {
		pat := make([]byte, m)
		for mask := 0; mask < (1 << m); mask++ {
			for b := 0; b < m; b++ {
				if (mask>>b)&1 == 1 {
					pat[b] = '1'
				} else {
					pat[b] = '0'
				}
			}
			got, comps, _, bijOK, sErr := SearchColussi(text, pat)
			if sErr != nil || !bijOK {
				t.Fatalf("m=%d pat=%s: sErr=%v bijOK=%v", m, string(pat), sErr, bijOK)
			}
			if m >= 2 && comps > floor3N2 {
				t.Fatalf("m=%d pat=%s exceeded floor(3N/2)=%d: comps=%d", m, string(pat), floor3N2, comps)
			}
			want := naiveOffsets(text, pat)
			if len(got) != len(want) {
				t.Fatalf("m=%d pat=%s len mismatch: got=%v want=%v", m, string(pat), got, want)
			}
			for k := range got {
				if got[k] != want[k] {
					t.Fatalf("m=%d pat=%s idx %d mismatch: got=%v want=%v", m, string(pat), k, got, want)
				}
			}
		}
	}
}
