package crochemoreriposta

import (
	"bytes"
	"strings"
	"testing"
)

func TestExhaustiveTernaryPatternsObeyThreeHalvesBoundAndOracle(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	texts := [][]byte{
		[]byte(strings.Repeat("aba", 65)),
		[]byte(strings.Repeat("aaab", 50)),
		[]byte(strings.Repeat("baaa", 50)),
		[]byte(strings.Repeat("a", 200)),
		[]byte(strings.Repeat("ab", 100)),
		[]byte("abacabaabacabbaabacabaabacabbaabacabaabacabba"),
	}
	f0, f1 := "b", "a"
	for i := 0; i < 10; i++ {
		f0, f1 = f1, f1+f0
	}
	texts = append(texts, []byte(f1))

	var gen func(cur []byte, maxLen int)
	tested := 0
	gen = func(cur []byte, maxLen int) {
		if len(cur) > 0 {
			tested++
			ca, err := Compile(cur)
			if err != nil {
				t.Fatalf("Compile(%q): %v", string(cur), err)
			}
			if !ca.VerifyStrongBorderTable() {
				t.Fatalf("strong border verification failed for %q", string(cur))
			}
			for _, txt := range texts {
				got, comps, _, _ := ca.Scan(txt)
				want := bruteForceMatches(txt, cur)
				if len(got) != len(want) {
					t.Fatalf("pattern %q on len=%d: got=%d want=%d", string(cur), len(txt), len(got), len(want))
				}
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("pattern %q match[%d]=%d want=%d", string(cur), i, got[i], want[i])
					}
				}
				if 2*comps > 3*len(txt) {
					t.Fatalf("3/2*N bound violated for %q: comps=%d N=%d", string(cur), comps, len(txt))
				}
			}
		}
		if len(cur) == maxLen {
			return
		}
		for _, ch := range alpha {
			gen(append(cur, ch), maxLen)
		}
	}
	gen(nil, 6)
	if tested != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", tested)
	}
}

func TestPresetsAndZeroScanHeapAllocs(t *testing.T) {
	pass, err := CertifyCrochemoreRiposta(PresetCrochemoreRipostaSpec("clean_apparmor_lsm_stream", "clean-537"))
	if err != nil || pass.Verdict != "PASS" || !pass.GateCrochemoreRipostaSafe || pass.PrimitiveOrdinal != 537 {
		t.Fatalf("unexpected pass report: %+v err=%v", pass, err)
	}
	warn, err := CertifyCrochemoreRiposta(PresetCrochemoreRipostaSpec("warn_cap_sys_admin_probe", "warn-537"))
	if err != nil || warn.Verdict != "WARN_CROCHEMORERIPOSTA_CAP_DRIFT" || !warn.GateCrochemoreRipostaSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := CertifyCrochemoreRiposta(PresetCrochemoreRipostaSpec("breach_kernel_module_load", "breach-537"))
	if err != nil || breach.Verdict != "BLOCK_CROCHEMORERIPOSTA_UNSIGNED_KO" || breach.GateCrochemoreRipostaSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}

	ca, _ := Compile([]byte("SYS_finit_module:UNSIGNED_KO"))
	stream := bytes.Repeat([]byte("AAA_PROFILE=svcwork:enforce|"), 64)
	allocs := testing.AllocsPerRun(50, func() {
		m, c, _, _ := ca.Scan(stream)
		if len(m) != 0 || 2*c > 3*len(stream) {
			t.Fatalf("unexpected scan m=%v c=%d", m, c)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs during mismatch scan, got %.1f", allocs)
	}
}
