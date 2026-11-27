package simonautomaton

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

func TestExhaustiveTernarySimonSparsityHancartBoundAndZeroAllocs(t *testing.T) {
	patterns := genTernaryPatterns(6) // 1,092 patterns
	if len(patterns) != 1092 {
		t.Fatalf("expected 1092 patterns, got %d", len(patterns))
	}

	corpus := bytes.Repeat([]byte("abacababcabacababcbacabcbaaaabbbcccabababac"), 3)
	dst := make([]int, len(corpus))

	for _, pat := range patterns {
		m, err := Compile(pat)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pat, err)
		}
		if m.BackwardArcsCount() > len(pat) {
			t.Fatalf("Simon sparse backward-arc bound |E_back| <= m violated on %q: %d > %d", pat, m.BackwardArcsCount(), len(pat))
		}
		cnt, st := m.ScanInto(corpus, dst)
		if st.HeapWorkspaceBytes != 0 {
			t.Fatalf("expected 0B scan heap workspace, got %d", st.HeapWorkspaceBytes)
		}
		bound := HancartComparisonBound(len(corpus), len(pat))
		if st.ByteComparisons > bound {
			t.Fatalf("Hancart (2 - 1/m)N bound violated on %q: comps=%d > bound=%d", pat, st.ByteComparisons, bound)
		}
		got := dst[:cnt]
		want := naiveOffsets(corpus, pat)
		if !equalInts(got, want) {
			t.Fatalf("mismatch on %q: got=%v want=%v", pat, got, want)
		}
	}

	// Adversary word for Hancart bound: P = a b^{m-1} on text (a b^{m-2})^k
	advPat := []byte("abbbbbb")
	advTxt := bytes.Repeat([]byte("abbbbb"), 40)
	advM, _ := Compile(advPat)
	_, advSt := advM.ScanInto(advTxt, make([]int, len(advTxt)))
	if advSt.ByteComparisons > HancartComparisonBound(len(advTxt), len(advPat)) {
		t.Fatalf("Hancart adversary exceeded bound: %d > %d", advSt.ByteComparisons, HancartComparisonBound(len(advTxt), len(advPat)))
	}

	allocs := testing.AllocsPerRun(200, func() {
		_, _ = advM.ScanInto(corpus, dst)
	})
	if allocs != 0 {
		t.Fatalf("expected strictly 0 heap allocations in ScanInto, got %v", allocs)
	}
}

func TestPresetsWave90SimonAutomaton(t *testing.T) {
	clean, err := CertifySimonAutomaton(PresetSimonAutomatonSpec("clean_simon_hancart_sparse_lsm", "clean-581"))
	if err != nil || !clean.GateSimonAutomatonSafe || clean.Verdict != "OPTIMAL" || clean.PrimitiveOrdinal != 581 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	drift, err := CertifySimonAutomaton(PresetSimonAutomatonSpec("degraded_simon_overlayfs_mount_drift", "drift-581"))
	if err != nil || !drift.GateSimonAutomatonSafe || drift.Verdict != "DEGRADED_DRIFT" {
		t.Fatalf("unexpected drift report: %+v err=%v", drift, err)
	}
	breach, err := CertifySimonAutomaton(PresetSimonAutomatonSpec("adversarial_simon_kexec_escape_breach", "breach-581"))
	if err != nil || breach.GateSimonAutomatonSafe || breach.Verdict != "BREACH_DETECTED" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
