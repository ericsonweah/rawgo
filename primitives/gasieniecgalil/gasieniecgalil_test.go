package gasieniecgalil_test

import (
	"bytes"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
)

func naiveOffsets(text, pat []byte) []int {
	var res []int
	for i := 0; i <= len(text)-len(pat); i++ {
		if bytes.Equal(text[i:i+len(pat)], pat) {
			res = append(res, i)
		}
	}
	return res
}

func TestExhaustiveTernaryPatternsAndZeroAllocs(t *testing.T) {
	// Build a rich periodic + Fibonacci + de Bruijn-like ternary test text of length ~420
	f0, f1 := "a", "ab"
	for len(f1) < 180 {
		f0, f1 = f1, f1+f0
	}
	text := []byte(f1 + "cabcabcabcabaaabaaabaaabccbaabcabccb" + f1)
	dst := make([]int, len(text))

	totalPatterns := 0
	var gen func(cur []byte, targetLen int)
	gen = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			totalPatterns++
			m, err := gasieniecgalil.Compile(cur)
			if err != nil {
				t.Fatalf("Compile(%q): %v", cur, err)
			}
			if m.HeapWorkspaceBytes() != 0 {
				t.Fatalf("expected 0B heap workspace, got %d", m.HeapWorkspaceBytes())
			}
			cnt, st := m.ScanInto(text, dst)
			if st.ByteComparisons > 2*len(text) {
				t.Fatalf("pattern %q exceeded 2N comparison bound: comps=%d > %d", cur, st.ByteComparisons, 2*len(text))
			}
			want := naiveOffsets(text, cur)
			if cnt != len(want) {
				t.Fatalf("pattern %q count mismatch: got %d, want %d", cur, cnt, len(want))
			}
			for i := 0; i < cnt; i++ {
				if dst[i] != want[i] {
					t.Fatalf("pattern %q match[%d] mismatch: got %d, want %d", cur, i, dst[i], want[i])
				}
			}
			return
		}
		for _, ch := range []byte{'a', 'b', 'c'} {
			gen(append(cur, ch), targetLen)
		}
	}

	for length := 1; length <= 6; length++ {
		gen(make([]byte, 0, length), length)
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1,092 ternary patterns, checked %d", totalPatterns)
	}

	// Verify 0 heap allocations during ScanInto, including k-approximate prefix + periodic suffix pattern!
	kPat := []byte("ccababababab")
	km, err := gasieniecgalil.Compile(kPat)
	if err != nil {
		t.Fatalf("Compile(kPat): %v", err)
	}
	if km.DecompSplit() != 2 {
		t.Fatalf("expected Galil-Seiferas k=4 decomposition split s=2 on %q, got %d", kPat, km.DecompSplit())
	}
	allocs := testing.AllocsPerRun(100, func() {
		_, _ = km.ScanInto(text, dst)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs in ScanInto, got %v", allocs)
	}
}

func TestPresetsAndCertification(t *testing.T) {
	clean, err := gasieniecgalil.CertifyGasieniecGalil(
		gasieniecgalil.PresetGasieniecGalilSpec("clean_gasieniecgalil_kperiod_lsm", "test-clean"),
	)
	if err != nil || clean.Verdict != "PASS" || !clean.GateGasieniecGalilSafe || clean.PrimitiveOrdinal != 573 {
		t.Fatalf("clean preset failed: %+v err=%v", clean, err)
	}

	warn, err := gasieniecgalil.CertifyGasieniecGalil(
		gasieniecgalil.PresetGasieniecGalilSpec("warn_gasieniecgalil_ptrace_drift", "test-warn"),
	)
	if err != nil || warn.Verdict != "WARN_GASIENIECGALIL_PTRACE_DRIFT" || warn.GateGasieniecGalilSafe {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}

	breach, err := gasieniecgalil.CertifyGasieniecGalil(
		gasieniecgalil.PresetGasieniecGalilSpec("breach_gasieniecgalil_userns_escape", "test-breach"),
	)
	if err != nil || breach.Verdict != "BLOCK_GASIENIECGALIL_USERNS_ESCAPE" || breach.GateGasieniecGalilSafe {
		t.Fatalf("breach preset failed: %+v err=%v", breach, err)
	}
}
