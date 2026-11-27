package crochemoreperrin

import (
	"testing"
)

func TestCrochemorePerrinExhaustiveCriticalFactorizationAndPresets(t *testing.T) {
	text := []byte("abaabababbaaaababacabacabaabababbaaababaababa")
	for m := 1; m <= 8; m++ {
		total := 1 << m
		for mask := 0; mask < total; mask++ {
			pat := make([]byte, m)
			for b := 0; b < m; b++ {
				if (mask>>b)&1 == 1 {
					pat[b] = 'b'
				} else {
					pat[b] = 'a'
				}
			}
			got, comps, cut, localR, globalP, _ := SearchTwoWay(text, pat)
			want := naiveMatchPositions(text, pat)
			if localR != globalP {
				t.Fatalf("Critical Factorization Theorem violated on pat=%q (cut=%d): localR=%d != globalP=%d",
					string(pat), cut, localR, globalP)
			}
			if comps > 2*len(text) {
				t.Fatalf("Two-Way linear bound violated on pat=%q: comps=%d > %d", string(pat), comps, 2*len(text))
			}
			if len(got) != len(want) {
				t.Fatalf("match count mismatch on pat=%q: got=%v want=%v", string(pat), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("match index mismatch on pat=%q at %d: got=%v want=%v", string(pat), i, got, want)
				}
			}
		}
	}

	clean, err := CertifyCrochemorePerrin(PresetCrochemorePerrinSpec("certified_crochemore_perrin_twoway_clean", "cp-480-clean"))
	if err != nil {
		t.Fatalf("CertifyCrochemorePerrin clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_CROCHEMORE_PERRIN_TWOWAY_CLEAN" || !clean.GateCrochemorePerrinSafe || !clean.CriticalFactTheoremOK || !clean.LinearTwoNBoundOK || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := CertifyCrochemorePerrin(PresetCrochemorePerrinSpec("critical_factor_shift_near_cap_warn", "cp-480-warn"))
	if err != nil {
		t.Fatalf("CertifyCrochemorePerrin warn: %v", err)
	}
	if warnRep.Verdict != "WARN_CROCHEMORE_PERRIN_SHIFT_NEAR_CAP" || !warnRep.GateCrochemorePerrinSafe {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := CertifyCrochemorePerrin(PresetCrochemorePerrinSpec("critical_tamper_twoway_breach", "cp-480-breach"))
	if err != nil {
		t.Fatalf("CertifyCrochemorePerrin breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_CROCHEMORE_PERRIN_TAMPER" || brkRep.GateCrochemorePerrinSafe {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
