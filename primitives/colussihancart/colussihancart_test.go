package colussihancart

import (
	"testing"
)

func buildFibonacciBytes(steps int) []byte {
	a, b := []byte("b"), []byte("a")
	for i := 0; i < steps; i++ {
		next := make([]byte, 0, len(b)+len(a))
		next = append(next, b...)
		next = append(next, a...)
		a, b = b, next
	}
	return b
}

func TestExhaustiveTernary1092PatternsColussiBoundAndZeroAllocs(t *testing.T) {
	alphabet := []byte{'a', 'b', 'c'}
	fibText := buildFibonacciBytes(9) // length 89
	periodicText := []byte("aaaaaabaaaaaabaaaaaababcabcaaaabaaaaaababcabcabaabaabaaab")
	texts := [][]byte{
		fibText,
		periodicText,
		[]byte("abacabadabacabaabacabadabacaba"),
		[]byte("cbacbacbabcbacbacbacbabcbacba"),
	}

	dst := make([]int, 0, 128)
	totalPatterns := 0

	var gen func(cur []byte, targetLen int)
	gen = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			totalPatterns++
			prog, err := CompileColussi(cur)
			if err != nil {
				t.Fatalf("CompileColussi(%q): %v", string(cur), err)
			}
			if !prog.VerifyPartitionInvariants() {
				t.Fatalf("partition bijection failed for %q", string(cur))
			}
			for _, txt := range texts {
				dst = dst[:0]
				got, comps := prog.Scan(txt, dst)
				want := NaiveSlidingOracle(cur, txt)
				if 2*comps > 3*len(txt) {
					t.Fatalf("Colussi 3/2 N bound violated on pat=%q len(txt)=%d: comps=%d > 1.5*%d",
						string(cur), len(txt), comps, len(txt))
				}
				if len(got) != len(want) {
					t.Fatalf("match count mismatch for pat=%q on %q: got=%v want=%v",
						string(cur), string(txt), got, want)
				}
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("match[%d] mismatch for pat=%q: got=%d want=%d", i, string(cur), got[i], want[i])
					}
				}
			}
			return
		}
		for _, ch := range alphabet {
			gen(append(cur, ch), targetLen)
		}
	}

	buf := make([]byte, 0, 6)
	for m := 1; m <= 6; m++ {
		gen(buf[:0], m)
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 ternary patterns for m=1..6, tested %d", totalPatterns)
	}

	prog, err := CompileColussi([]byte("abaababa"))
	if err != nil {
		t.Fatalf("CompileColussi: %v", err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		dst = dst[:0]
		_, _ = prog.Scan(fibText, dst)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations during Colussi Scan, got %v", allocs)
	}
}

func TestPresetsAndOrdinal589(t *testing.T) {
	if PrimitiveOrdinal != 589 {
		t.Fatalf("expected PrimitiveOrdinal=589, got %d", PrimitiveOrdinal)
	}
	clean, err := CertifyColussiHancart(PresetColussiHancartSpec("clean_colussi_hancart_partition_lsm", "test-589"))
	if err != nil {
		t.Fatalf("CertifyColussiHancart clean: %v", err)
	}
	if !clean.GateColussiHancartSafe || clean.Verdict != "COLUSSI_HANCART_VERIFIED" || clean.TotalHeapWorkspaceBytes != 0 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := CertifyColussiHancart(PresetColussiHancartSpec("drift_colussi_hancart_sysctl_warn", "test-589"))
	if err != nil || warnRep.GateColussiHancartSafe || warnRep.Verdict != "COLUSSI_HANCART_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breach, err := CertifyColussiHancart(PresetColussiHancartSpec("breach_colussi_hancart_rootkit_critical", "test-589"))
	if err != nil || breach.GateColussiHancartSafe || breach.Verdict != "COLUSSI_HANCART_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
