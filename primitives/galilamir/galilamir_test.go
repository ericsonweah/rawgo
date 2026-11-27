package galilamir_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/galilamir"
)

func TestGalilAmirExhaustiveTernaryWitnessDuelsAndZeroAlloc(t *testing.T) {
	// Build Fibonacci + Thue-Morse + periodic test corpus
	f0, f1 := "b", "a"
	for len(f1) < 89 {
		f0, f1 = f1, f1+f0
	}
	corpus := f1 + "ccababcababcababaaacccbbbaaa" + strings.Repeat("aba", 14)
	n := len(corpus)

	alphabet := []byte{'a', 'b', 'c'}
	checked := 0
	var gen func(cur []byte, maxLen int)
	gen = func(cur []byte, maxLen int) {
		if len(cur) > 0 {
			pat := string(cur)
			cp, err := galilamir.CompileWitness(pat)
			if err != nil {
				t.Fatalf("CompileWitness(%q): %v", pat, err)
			}
			if !cp.WitnessSoundness {
				t.Fatalf("witness soundness failed for %q", pat)
			}
			var got []int
			mCnt, _, _, _, probes := cp.ScanZeroAlloc(corpus, func(pos int) {
				got = append(got, pos)
			})
			var want []int
			for i := 0; i+len(pat) <= n; i++ {
				if corpus[i:i+len(pat)] == pat {
					want = append(want, i)
				}
			}
			if mCnt != len(want) || !slices.Equal(got, want) {
				t.Fatalf("pattern %q mismatch: got=%v want=%v", pat, got, want)
			}
			if probes > 2*n {
				t.Fatalf("pattern %q exceeded 2N probe bound: probes=%d > 2*%d", pat, probes, n)
			}
			checked++
		}
		if len(cur) == maxLen {
			return
		}
		for _, ch := range alphabet {
			gen(append(cur, ch), maxLen)
		}
	}
	gen(nil, 6)
	if checked != 1092 {
		t.Fatalf("expected 1092 ternary patterns, checked %d", checked)
	}

	cpAlloc, _ := galilamir.CompileWitness("abaabaab")
	allocs := testing.AllocsPerRun(50, func() {
		_, _, _, _, _ = cpAlloc.ScanZeroAlloc(corpus, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 scan heap allocations, got %v", allocs)
	}
}

func TestGalilAmirPresets(t *testing.T) {
	clean, err := galilamir.CertifyGalilAmir(galilamir.PresetGalilAmirSpec("clean_witness_duel_lsm", "test-clean"))
	if err != nil || !clean.GateGalilAmirSafe || clean.Verdict != "PASS" || clean.PrimitiveOrdinal != 549 {
		t.Fatalf("clean preset failed: %+v err=%v", clean, err)
	}
	warn, err := galilamir.CertifyGalilAmir(galilamir.PresetGalilAmirSpec("warn_seccomp_notif_duel_drift", "test-warn"))
	if err != nil || warn.GateGalilAmirSafe || warn.Verdict != "WARN_GALILAMIR_SECCOMP_DRIFT" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	breach, err := galilamir.CertifyGalilAmir(galilamir.PresetGalilAmirSpec("breach_finit_module_escape", "test-breach"))
	if err != nil || breach.GateGalilAmirSafe || breach.Verdict != "BLOCK_GALILAMIR_MODULE_ESCAPE" {
		t.Fatalf("breach preset failed: %+v err=%v", breach, err)
	}
}
