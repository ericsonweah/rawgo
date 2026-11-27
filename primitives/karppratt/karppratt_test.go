package karppratt

import (
	"bytes"
	"testing"
)

func genTernaryPatterns(maxLen int) [][]byte {
	alpha := []byte{'a', 'b', 'c'}
	var out [][]byte
	for length := 1; length <= maxLen; length++ {
		cur := make([]byte, length)
		var rec func(pos int)
		rec = func(pos int) {
			if pos == length {
				cp := make([]byte, length)
				copy(cp, cur)
				out = append(out, cp)
				return
			}
			for _, ch := range alpha {
				cur[pos] = ch
				rec(pos + 1)
			}
		}
		rec(0)
	}
	return out
}

func TestExhaustiveTernaryPatternsAndZeroScanAllocs(t *testing.T) {
	patterns := genTernaryPatterns(6) // 3 + 9 + 27 + 81 + 243 + 729 = 1,092 patterns
	if len(patterns) != 1092 {
		t.Fatalf("expected 1092 ternary patterns, got %d", len(patterns))
	}

	corpus := bytes.Repeat([]byte("abacababcabacababcbacabcbaaaabbbcccabababac"), 3)
	dst := make([]int, len(corpus))

	for _, pat := range patterns {
		m, err := Compile(pat)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pat, err)
		}
		cnt, st := m.ScanInto(corpus, dst)
		if st.HeapWorkspaceBytes != 0 {
			t.Fatalf("expected 0B heap workspace for %q, got %d", pat, st.HeapWorkspaceBytes)
		}
		if st.MaxStepsPerByte > 1 || st.RealTimeTransSteps != len(corpus) {
			t.Fatalf("real-time unit-step invariant violated for %q: %+v", pat, st)
		}
		if st.StrongKMPComparisons > 2*len(corpus) {
			t.Fatalf("strong KMP 2N comparison bound violated for %q: %d > %d", pat, st.StrongKMPComparisons, 2*len(corpus))
		}
		got := dst[:cnt]
		want := naiveOffsets(corpus, pat)
		kmrGot, _ := FindKMRPatternOffsets(corpus, pat)
		if !equalInts(got, want) || !equalInts(got, kmrGot) {
			t.Fatalf("mismatch for %q: got=%v kmr=%v want=%v", pat, got, kmrGot, want)
		}
	}

	fibPat := []byte("abaababaabaab")
	matcher, err := Compile(fibPat)
	if err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(200, func() {
		_, _ = matcher.ScanInto(corpus, dst)
	})
	if allocs != 0 {
		t.Fatalf("expected strictly 0 heap allocations in ScanInto, got %v", allocs)
	}
}

func TestKMRSubwordEqualityAndPresets(t *testing.T) {
	s := []byte("mississippi_mississippi_abacaba")
	kmr := BuildKMRDoublingIndex(s)
	for i := 0; i < len(s); i++ {
		for j := i; j < len(s); j++ {
			for l := 1; j+l <= len(s); l++ {
				got := kmr.SubwordsEqual(i, j, l)
				want := bytes.Equal(s[i:i+l], s[j:j+l])
				if got != want {
					t.Fatalf("KMR SubwordsEqual(%d,%d,%d)=%v want=%v", i, j, l, got, want)
				}
			}
		}
	}

	clean, err := CertifyKarpPratt(PresetKarpPrattSpec("clean_karp_pratt_realtime_lsm", "test-clean"))
	if err != nil || !clean.GateKarpPrattSafe || clean.Verdict != "OPTIMAL" || clean.PrimitiveOrdinal != 577 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	drift, err := CertifyKarpPratt(PresetKarpPrattSpec("degraded_karp_pratt_sqpoll_drift", "test-drift"))
	if err != nil || !drift.GateKarpPrattSafe || drift.Verdict != "DEGRADED_DRIFT" {
		t.Fatalf("unexpected drift report: %+v err=%v", drift, err)
	}
	breach, err := CertifyKarpPratt(PresetKarpPrattSpec("adversarial_karp_pratt_escape_breach", "test-breach"))
	if err != nil || breach.GateKarpPrattSafe || breach.Verdict != "BREACH_DETECTED" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
