package breslauercolussimignosi

import (
	"strings"
	"testing"
)

func TestBCMExhaustive1092TernaryFibonacciAnd2NConstantSpaceBound(t *testing.T) {
	var sb strings.Builder
	alphabet := []byte{'a', 'b', 'c'}
	for i := 0; i < 95; i++ {
		sb.WriteByte(alphabet[(i*7+1)%3])
		sb.WriteByte(alphabet[(i/2)%3])
		sb.WriteByte(alphabet[(i*i+1)%3])
	}
	sb.WriteString("abaababaabaababaabccccccaaaaaabaaaaaaab")
	corpus := []byte(sb.String())

	tested := 0
	var gen func(prefix []byte, targetLen int)
	gen = func(prefix []byte, targetLen int) {
		if len(prefix) == targetLen {
			tested++
			patStr := string(prefix)
			comp, err := CompilePattern(patStr)
			if err != nil {
				t.Fatalf("CompilePattern(%q): %v", patStr, err)
			}
			if !comp.VerifyCriticalFactorization() {
				t.Fatalf("VerifyCriticalFactorization failed on %q (ell=%d period=%d periodic=%v)",
					patStr, comp.ell, comp.period, comp.periodic)
			}
			got, _, _, comps, _ := comp.Search(corpus)
			want := bruteForceOffsets(corpus, prefix)
			if !sameInts(got, want) {
				t.Fatalf("pattern %q mismatch: got=%v want=%v (ell=%d p=%d per=%v)",
					patStr, got, want, comp.ell, comp.period, comp.periodic)
			}
			if comps > 2*len(corpus) {
				t.Fatalf("pattern %q violated <=2N bound: comps=%d 2N=%d", patStr, comps, 2*len(corpus))
			}
			return
		}
		for _, ch := range alphabet {
			gen(append(prefix, ch), targetLen)
		}
	}
	for m := 1; m <= 6; m++ {
		gen(make([]byte, 0, m), m)
	}
	if tested != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", tested)
	}

	// Periodic & Fibonacci adversarial cases in O(1) extra space with <= 2N comparisons
	perText := []byte(strings.Repeat("ab", 1000))
	perComp, _ := CompilePattern(strings.Repeat("ab", 15))
	matches, _, skips, comps, _ := perComp.Search(perText)
	if len(matches) != 1000-15+1 || comps > 2*len(perText) || skips < 900 {
		t.Fatalf("periodic BCM failed: matches=%d comps=%d skips=%d", len(matches), comps, skips)
	}

	uText := []byte(strings.Repeat("a", 2000))
	uComp, _ := CompilePattern(strings.Repeat("a", 18))
	uMatches, _, _, uComps, _ := uComp.Search(uText)
	if len(uMatches) != 2000-18+1 || uComps > 2*len(uText) {
		t.Fatalf("unary BCM failed: matches=%d comps=%d", len(uMatches), uComps)
	}
}

func TestBCMPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetBreslauerColussiMignosiSpec("clean_constant_space_elf", "bcm-01")
	passRep, err := CertifyBreslauerColussiMignosi(passSpec)
	if err != nil {
		t.Fatalf("CertifyBreslauerColussiMignosi(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 529 || passRep.Verdict != "PASS" || !passRep.GateBreslauerColussiMignosiSafe || passRep.AuxHeapBytesAllocated != 0 {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := CertifyBreslauerColussiMignosi(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := CertifyBreslauerColussiMignosi(PresetBreslauerColussiMignosiSpec("warn_rwx_segment_drift", "bcm-warn"))
	if err != nil || warnRep.Verdict != "WARN_BCM_RWX_DRIFT" || !warnRep.GateBreslauerColussiMignosiSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breachRep, err := CertifyBreslauerColussiMignosi(PresetBreslauerColussiMignosiSpec("breach_got_plt_hijack", "bcm-breach"))
	if err != nil || breachRep.Verdict != "BLOCK_BCM_COMPROMISED_ELF" || breachRep.GateBreslauerColussiMignosiSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breachRep, err)
	}
}
