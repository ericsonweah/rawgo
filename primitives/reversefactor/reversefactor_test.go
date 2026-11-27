package reversefactor_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/reversefactor"
)

func TestReverseFactorExhaustive1092TernaryZeroAllocAndLinearBound(t *testing.T) {
	if reversefactor.PrimitiveOrdinal != 593 {
		t.Fatalf("expected PrimitiveOrdinal=593, got %d", reversefactor.PrimitiveOrdinal)
	}

	// Build periodic + Fibonacci + Thue-Morse stress corpus.
	fibA, fibB := "a", "ab"
	for len(fibB) < 220 {
		fibA, fibB = fibB, fibB+fibA
	}
	corpus := []byte(strings.Repeat("a", 80) + strings.Repeat("abaab", 32) + fibB + "cbacbcabacabcbabcacbabcbacbcab")
	n := len(corpus)

	alpha := []byte{'a', 'b', 'c'}
	tested := 0
	var rec func(cur []byte, targetLen int)
	rec = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			tested++
			pat := string(cur)
			mt, err := reversefactor.CompileReverseFactor(pat)
			if err != nil {
				t.Fatalf("CompileReverseFactor(%q): %v", pat, err)
			}
			cnt, firstOff, insp := mt.ScanZeroAlloc(corpus)
			if insp > n {
				t.Fatalf("pattern %q exceeded <= N byte-inspection bound: insp=%d > n=%d", pat, insp, n)
			}

			// Independent naive check
			wantCnt := 0
			wantFirst := -1
			for i := 0; i <= n-len(cur); i++ {
				match := true
				for j := 0; j < len(cur); j++ {
					if corpus[i+j] != cur[j] {
						match = false
						break
					}
				}
				if match {
					if wantCnt == 0 {
						wantFirst = i
					}
					wantCnt++
				}
			}
			if cnt != wantCnt || firstOff != wantFirst {
				t.Fatalf("pattern %q mismatch: got (cnt=%d, first=%d), want (cnt=%d, first=%d)",
					pat, cnt, firstOff, wantCnt, wantFirst)
			}
			return
		}
		for _, ch := range alpha {
			rec(append(cur, ch), targetLen)
		}
	}

	for m := 1; m <= 6; m++ {
		rec(nil, m)
	}
	if tested != 1092 {
		t.Fatalf("expected 1092 ternary patterns tested, got %d", tested)
	}

	// Zero heap allocations during ScanZeroAlloc
	mt, err := reversefactor.CompileReverseFactor("abaababa")
	if err != nil {
		t.Fatalf("CompileReverseFactor: %v", err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		_, _, _ = mt.ScanZeroAlloc(corpus)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs during ScanZeroAlloc, got %.2f", allocs)
	}

	// Verify all 3 presets
	clean, err := reversefactor.CertifyReverseFactor(reversefactor.PresetReverseFactorSpec("clean_reverse_factor_dawg_lsm", "rf-clean"))
	if err != nil || !clean.GateReverseFactorSafe || clean.Verdict != "REVERSE_FACTOR_VERIFIED" {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := reversefactor.CertifyReverseFactor(reversefactor.PresetReverseFactorSpec("drift_reverse_factor_sysctl_warn", "rf-warn"))
	if err != nil || !warn.GateReverseFactorSafe || warn.Verdict != "REVERSE_FACTOR_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := reversefactor.CertifyReverseFactor(reversefactor.PresetReverseFactorSpec("breach_reverse_factor_rootkit_critical", "rf-breach"))
	if err != nil || breach.GateReverseFactorSafe || breach.Verdict != "REVERSE_FACTOR_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
