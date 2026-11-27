package colussigalil

import (
	"bytes"
	"strings"
	"testing"
)

func TestExhaustiveTernaryPatternsObeyFourThirdsBoundAndOracle(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	texts := [][]byte{
		[]byte(strings.Repeat("aba", 60)),
		[]byte(strings.Repeat("abac", 50)),
		[]byte(strings.Repeat("bbabba", 35)),
		[]byte(strings.Repeat("aab", 60)),
		[]byte(strings.Repeat("baa", 60)),
		[]byte(strings.Repeat("a", 180)),
		[]byte(strings.Repeat("ab", 90)),
		[]byte("abacabaabacabbaabacabaabacabbaabacabaabacabba"),
	}
	// Fibonacci word F_11 (144 bytes)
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
			cp, err := Compile(cur)
			if err != nil {
				t.Fatalf("Compile(%q): %v", string(cur), err)
			}
			if !cp.VerifyPartitionBijection() {
				t.Fatalf("partition bijection failed for %q", string(cur))
			}
			for _, txt := range texts {
				got, comps, _, _ := cp.Scan(txt)
				want := bruteForceMatches(txt, cur)
				if len(got) != len(want) {
					t.Fatalf("pattern %q on len=%d: got %d matches, want %d", string(cur), len(txt), len(got), len(want))
				}
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("pattern %q match[%d]=%d, want %d", string(cur), i, got[i], want[i])
					}
				}
				if 2*comps > 3*len(txt) {
					t.Fatalf("Colussi 3/2*N bound violated for %q: comps=%d N=%d", string(cur), comps, len(txt))
				}
				if len(txt) >= len(cur) && 3*comps > 4*len(txt) {
					t.Fatalf("Galil-Giancarlo 4/3*N bound violated for %q: comps=%d N=%d (%.4f comps/B)",
						string(cur), comps, len(txt), float64(comps)/float64(len(txt)))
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
		t.Fatalf("expected 1092 ternary patterns (lengths 1..6), tested %d", tested)
	}
}

func TestPresetsPassWarnAndBlockAndZeroScanHeapAllocs(t *testing.T) {
	clean, err := CertifyColussiGalil(PresetColussiGalilSpec("clean_seccomp_bpf_audit", "test-clean"))
	if err != nil || clean.Verdict != "PASS" || !clean.GateColussiGalilSafe || !clean.GalilFourThirdsProvenOK || clean.PrimitiveOrdinal != 533 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}

	warn, err := CertifyColussiGalil(PresetColussiGalilSpec("warn_ptrace_drift_audit", "test-warn"))
	if err != nil || warn.Verdict != "WARN_COLUSSIGALIL_PTRACE_DRIFT" || !warn.GateColussiGalilSafe || warn.WarnMatchesCount == 0 {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := CertifyColussiGalil(PresetColussiGalilSpec("breach_compromised_syscall_audit", "test-breach"))
	if err != nil || breach.Verdict != "BLOCK_COLUSSIGALIL_COMPROMISED_SYSCALL" || breach.GateColussiGalilSafe || breach.CriticalMatchesCount == 0 {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}

	// Verify zero heap allocations during mismatch-only scan (when matches == nil).
	cp, _ := Compile([]byte("SYS_memfd_create+execveat:RWX"))
	stream := bytes.Repeat([]byte("BPF_RET+ALLOW:read,write,futex|"), 64)
	allocs := testing.AllocsPerRun(50, func() {
		m, c, _, _ := cp.Scan(stream)
		if len(m) != 0 || 3*c > 4*len(stream) {
			t.Fatalf("unexpected scan result m=%v c=%d", m, c)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations during mismatch scan, got %.1f", allocs)
	}
}
