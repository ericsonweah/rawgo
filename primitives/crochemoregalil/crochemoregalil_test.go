package crochemoregalil

import (
	"bytes"
	"testing"
)

func TestExhaustiveTernaryPatternsConstantSpaceAndTwoNBound(t *testing.T) {
	// Build a rich ternary test corpus containing periodic runs, overlaps, and borders.
	text := []byte("abacababacabcbabacababacabcacabcbababaaabbbcccababababcbcbcbcaabcaabcaab")
	var dst [256]int

	alpha := []byte{'a', 'b', 'c'}
	totalPatterns := 0
	var gen func(cur []byte, targetLen int)
	gen = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			totalPatterns++
			m, err := Compile(cur)
			if err != nil {
				t.Fatalf("Compile(%q): %v", string(cur), err)
			}
			cnt, st := m.ScanInto(text, dst[:])
			want := naiveMatchOffsets(text, cur)
			if cnt != len(want) {
				t.Fatalf("pattern %q: got %d matches, want %d", string(cur), cnt, len(want))
			}
			for i := 0; i < cnt; i++ {
				if dst[i] != want[i] {
					t.Fatalf("pattern %q match[%d]=%d, want %d", string(cur), i, dst[i], want[i])
				}
			}
			if st.HeapWorkspaceBytes != 0 {
				t.Fatalf("pattern %q allocated %d workspace bytes", string(cur), st.HeapWorkspaceBytes)
			}
			if st.ByteComparisons > 2*len(text) {
				t.Fatalf("pattern %q exceeded 2N comparisons: got %d > %d", string(cur), st.ByteComparisons, 2*len(text))
			}
			return
		}
		for _, ch := range alpha {
			gen(append(cur, ch), targetLen)
		}
	}

	for length := 1; length <= 6; length++ {
		gen(make([]byte, 0, length), length)
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 ternary patterns for m=1..6, tested %d", totalPatterns)
	}
}

func TestZeroScanHeapAllocationsAndFibonacciWords(t *testing.T) {
	fPrev, fCur := []byte("b"), []byte("a")
	for step := 0; step < 9; step++ {
		fPrev, fCur = fCur, append(append([]byte(nil), fCur...), fPrev...)
	}
	pat := fCur[:21]
	txt := bytes.Repeat(fCur, 4)

	m, err := Compile(pat)
	if err != nil {
		t.Fatalf("Compile(fib21): %v", err)
	}
	var dst [256]int
	allocs := testing.AllocsPerRun(50, func() {
		_, _ = m.ScanInto(txt, dst[:])
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations during ScanInto, got %v", allocs)
	}
}

func TestWave87PresetsAndVerdicts(t *testing.T) {
	clean, err := CertifyHostLSMStream("clean_crochemoregalil_sixrussian_lsm")
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if !clean.GateCrochemoreGalilSafe || clean.Verdict != "PASS" || clean.PrimitiveOrdinal != 569 || !clean.ConstantWorkspaceAllOK || !clean.TwoNComparisonAllOK || !clean.BruteForceOracleExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := CertifyHostLSMStream("warn_crochemoregalil_kprobe_drift")
	if err != nil || warn.GateCrochemoreGalilSafe || warn.Verdict != "WARN_CROCHEMOREGALIL_KPROBE_DRIFT" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := CertifyHostLSMStream("breach_crochemoregalil_io_uring_escape")
	if err != nil || breach.GateCrochemoreGalilSafe || breach.Verdict != "BLOCK_CROCHEMOREGALIL_IO_URING_ESCAPE" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
