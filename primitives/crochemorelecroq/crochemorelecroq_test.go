package crochemorelecroq_test

import (
	"slices"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
)

func generateTernaryPatterns(maxLen int) [][]byte {
	alpha := []byte{'a', 'b', 'c'}
	var out [][]byte
	for length := 1; length <= maxLen; length++ {
		total := 1
		for i := 0; i < length; i++ {
			total *= len(alpha)
		}
		for mask := 0; mask < total; mask++ {
			p := make([]byte, length)
			v := mask
			for idx := length - 1; idx >= 0; idx-- {
				p[idx] = alpha[v%len(alpha)]
				v /= len(alpha)
			}
			out = append(out, p)
		}
	}
	return out
}

func TestExhaustive1092TernaryCriticalFactorizationBoundAndZeroAlloc(t *testing.T) {
	patterns := generateTernaryPatterns(6)
	if len(patterns) != 1092 {
		t.Fatalf("expected 1092 ternary patterns for m=1..6, got %d", len(patterns))
	}

	corpus := []byte("abacababcabcbacbabaaabbbcccabababcbacabcbbacaaabacababcabcbacbabaaabbbccc")
	for _, pat := range patterns {
		aut, err := crochemorelecroq.CompileTwoWay(pat)
		if err != nil {
			t.Fatalf("CompileTwoWay(%q): %v", string(pat), err)
		}
		if aut.HeapWorkspaceBytes() != 0 {
			t.Fatalf("expected 0B heap workspace, got %d", aut.HeapWorkspaceBytes())
		}
		ell, _, _ := crochemorelecroq.CriticalFactorization(pat)
		globalP := crochemorelecroq.ExactGlobalPeriod(pat)
		localR := crochemorelecroq.ExactLocalPeriodAt(pat, ell)
		if ell >= globalP || localR != globalP {
			t.Fatalf("critical factorization theorem violated for %q: ell=%d globalP=%d localR=%d",
				string(pat), ell, globalP, localR)
		}

		var got []int
		cnt, comps := aut.ScanCallback(corpus, func(pos int) {
			got = append(got, pos)
		})
		want := crochemorelecroq.NaiveFindAll(corpus, pat)
		if cnt != len(want) || !slices.Equal(got, want) {
			t.Fatalf("mismatch for pattern %q: got=%v want=%v", string(pat), got, want)
		}
		capComps := 2*len(corpus) - len(pat) + 1
		if comps > capComps {
			t.Fatalf("comparison bound exceeded for %q: comps=%d > cap=%d", string(pat), comps, capComps)
		}
	}

	longPat := []byte("abacababc")
	aut, err := crochemorelecroq.CompileTwoWay(longPat)
	if err != nil {
		t.Fatalf("CompileTwoWay: %v", err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		_, _ = aut.ScanCallback(corpus, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations during ScanCallback, got %v", allocs)
	}
}

func TestPresetsAndOrdinal585(t *testing.T) {
	if crochemorelecroq.PrimitiveOrdinal != 585 {
		t.Fatalf("expected ordinal 585, got %d", crochemorelecroq.PrimitiveOrdinal)
	}

	cases := []struct {
		preset   string
		verdict  string
		gateSafe bool
	}{
		{"clean_crochemore_lecroq_critical_lsm", "OPTIMAL", true},
		{"degraded_crochemore_lecroq_mount_drift", "DEGRADED_DRIFT", true},
		{"adversarial_crochemore_lecroq_ptrace_breach", "BREACH_DETECTED", false},
	}
	for _, tc := range cases {
		rep, err := crochemorelecroq.CertifyCrochemoreLecroq(
			crochemorelecroq.PresetCrochemoreLecroqSpec(tc.preset, "test-"+tc.preset),
		)
		if err != nil {
			t.Fatalf("CertifyCrochemoreLecroq(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateCrochemoreLecroqSafe != tc.gateSafe {
			t.Fatalf("preset %s: got verdict=%s safe=%v, want %s/%v",
				tc.preset, rep.Verdict, rep.GateCrochemoreLecroqSafe, tc.verdict, tc.gateSafe)
		}
		if !rep.CriticalFactorizationAllOK || !rep.TwoNComparisonBoundAllOK || !rep.OracleExactMatchAllOK {
			t.Fatalf("preset %s failed mathematical invariants: %+v", tc.preset, rep)
		}
	}
}
