package galilpark_test

import (
	"bytes"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/galilpark"
)

func generateTernaryPatterns(maxLen int) [][]byte {
	alpha := []byte{'a', 'b', 'c'}
	var out [][]byte
	var rec func(cur []byte, target int)
	rec = func(cur []byte, target int) {
		if len(cur) == target {
			cp := make([]byte, len(cur))
			copy(cp, cur)
			out = append(out, cp)
			return
		}
		for _, ch := range alpha {
			rec(append(cur, ch), target)
		}
	}
	for l := 1; l <= maxLen; l++ {
		rec(nil, l)
	}
	return out
}

func TestExhaustiveTernary1092WitnessFreeAndTwoNBound(t *testing.T) {
	patterns := generateTernaryPatterns(6)
	if len(patterns) != 1092 {
		t.Fatalf("expected 1092 ternary patterns, got %d", len(patterns))
	}

	streams := [][]byte{
		bytes.Repeat([]byte("abaababaabaab"), 7),
		bytes.Repeat([]byte("aaabaaabaaaba"), 7),
		bytes.Repeat([]byte("abcabacabcbac"), 7),
		bytes.Repeat([]byte("aaaaaaaaaaaaa"), 6),
		[]byte("cabcbacbcacbacabcbabcacbacabcbacbcacbacabcbabcacba"),
	}

	for _, pat := range patterns {
		comp, err := galilpark.Compile(pat)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pat, err)
		}
		if comp.WitnessTableBytes != 0 || !comp.CriticalTheoremOK {
			t.Fatalf("Compile(%q) violated witness-free / critical theorem: %+v", pat, comp)
		}
		for _, stream := range streams {
			aud := comp.AuditScan(stream)
			if !aud.OracleExactMatchOK {
				t.Fatalf("oracle mismatch on pattern=%q streamLen=%d: %+v", pat, len(stream), aud)
			}
			if !aud.TwoNComparisonBound || aud.TotalComparisons > 2*len(stream) {
				t.Fatalf("2N comparison bound violated on pattern=%q: comps=%d > 2N=%d", pat, aud.TotalComparisons, 2*len(stream))
			}
			hits, comps := comp.CountZeroAlloc(stream)
			if hits != aud.MatchCount || comps != aud.TotalComparisons {
				t.Fatalf("CountZeroAlloc mismatch on %q: got (%d,%d) want (%d,%d)", pat, hits, comps, aud.MatchCount, aud.TotalComparisons)
			}
		}
	}
}

func TestZeroHeapAllocationsOnScan(t *testing.T) {
	comp, err := galilpark.Compile([]byte("abaababaabaab"))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	stream := bytes.Repeat([]byte("abaababaabaab_seccomp=allow_subj=svcwork_"), 32)
	allocs := testing.AllocsPerRun(100, func() {
		hits, comps := comp.CountZeroAlloc(stream)
		if hits != 32 || comps == 0 {
			t.Fatalf("unexpected scan result hits=%d comps=%d", hits, comps)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations during CountZeroAlloc, got %v", allocs)
	}
}

func TestPresetsAndCertificates(t *testing.T) {
	clean, err := galilpark.CertifyGalilPark(galilpark.PresetGalilParkSpec("clean_galilpark_witnessfree_bpf", "test-clean"))
	if err != nil || clean.Verdict != "PASS" || !clean.GateGalilParkSafe || clean.PrimitiveOrdinal != 565 || clean.TotalWitnessTableBytes != 0 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}

	warn, err := galilpark.CertifyGalilPark(galilpark.PresetGalilParkSpec("warn_galilpark_ptrace_drift", "test-warn"))
	if err != nil || warn.Verdict != "WARN_GALILPARK_PTRACE_DRIFT" || !warn.GateGalilParkSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := galilpark.CertifyGalilPark(galilpark.PresetGalilParkSpec("breach_galilpark_userfaultfd_escape", "test-breach"))
	if err != nil || breach.Verdict != "BLOCK_GALILPARK_USERFAULTFD_ESCAPE" || breach.GateGalilParkSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
