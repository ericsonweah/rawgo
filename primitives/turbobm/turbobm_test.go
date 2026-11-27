package turbobm_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/turbobm"
)

func TestTurboBMExhaustiveTernaryTwoNBoundAndOracle(t *testing.T) {
	// Build periodic, Fibonacci, and Thue-Morse stress texts
	fibA, fibB := "a", "ab"
	for len(fibB) < 240 {
		fibA, fibB = fibB, fibB+fibA
	}
	texts := []string{
		strings.Repeat("a", 96),
		strings.Repeat("ab", 64),
		strings.Repeat("abaab", 42),
		strings.Repeat("abcabac", 36),
		fibB,
	}

	alpha := []byte{'a', 'b', 'c'}
	tested := 0
	for m := 1; m <= 6; m++ {
		total := 1
		for range m {
			total *= 3
		}
		buf := make([]byte, m)
		for mask := 0; mask < total; mask++ {
			x := mask
			for pos := 0; pos < m; pos++ {
				buf[pos] = alpha[x%3]
				x /= 3
			}
			pat := string(buf)
			cp, err := turbobm.Compile(pat)
			if err != nil {
				t.Fatalf("Compile(%q): %v", pat, err)
			}
			for _, txt := range texts {
				got, comps, _, _ := cp.Search(txt)
				if comps > 2*len(txt) {
					t.Fatalf("pattern %q on len=%d violated <=2N bound: comps=%d > %d", pat, len(txt), comps, 2*len(txt))
				}
				var want []int
				for i := 0; i <= len(txt)-len(pat); i++ {
					if txt[i:i+len(pat)] == pat {
						want = append(want, i)
					}
				}
				if len(got) != len(want) {
					t.Fatalf("pattern %q match count mismatch: got %v want %v", pat, got, want)
				}
				for k := range got {
					if got[k] != want[k] {
						t.Fatalf("pattern %q match[%d] mismatch: got %v want %v", pat, k, got, want)
					}
				}
			}
			tested++
		}
	}
	if tested != 1092 {
		t.Fatalf("expected 1092 ternary patterns tested, got %d", tested)
	}
}

func TestCertifyTurboBMPresets(t *testing.T) {
	clean, err := turbobm.CertifyTurboBM(turbobm.PresetTurboBMSpec("certified_turbo_bm_2n_clean", "host-tbm-clean"))
	if err != nil {
		t.Fatalf("clean preset: %v", err)
	}
	if !clean.GateTurboBMSafe || clean.Verdict != "CERTIFIED_TURBO_BM_2N_CLEAN" || !clean.TwoNBoundVerifiedOK || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := turbobm.CertifyTurboBM(turbobm.PresetTurboBMSpec("turbo_shift_overlap_near_cap_warn", "host-tbm-warn"))
	if err != nil {
		t.Fatalf("warn preset: %v", err)
	}
	if !warnRep.GateTurboBMSafe || warnRep.Verdict != "WARN_TURBO_BM_SHIFT_NEAR_CAP" {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := turbobm.CertifyTurboBM(turbobm.PresetTurboBMSpec("critical_tamper_turbo_bm_breach", "host-tbm-breach"))
	if err != nil {
		t.Fatalf("breach preset: %v", err)
	}
	if breach.GateTurboBMSafe || breach.Verdict != "BREACH_TURBO_BM_CRITICAL_TAMPER" || breach.CriticalMatchesCount == 0 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
