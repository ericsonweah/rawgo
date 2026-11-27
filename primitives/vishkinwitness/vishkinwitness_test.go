package vishkinwitness_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
)

func TestVishkinWitnessExhaustiveTernaryAndZeroAlloc(t *testing.T) {
	f0, f1 := "b", "a"
	for len(f1) < 89 {
		f0, f1 = f1, f1+f0
	}
	corpus := f1 + "aaaaabcaaaaabbaaaaaabccababcababcabab" + strings.Repeat("abcab", 10)
	n := len(corpus)

	alphabet := []byte{'a', 'b', 'c'}
	checked := 0
	var gen func(cur []byte, maxLen int)
	gen = func(cur []byte, maxLen int) {
		if len(cur) > 0 {
			pat := string(cur)
			cs, err := vishkinwitness.CompileVishkinSample(pat)
			if err != nil {
				t.Fatalf("CompileVishkinSample(%q): %v", pat, err)
			}
			if !cs.SampleTreeSoundOK {
				t.Fatalf("sample tree soundness failed for %q", pat)
			}
			var got []int
			mCnt, _, _, _, probes := cs.ScanZeroAlloc(corpus, func(pos int) {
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

	csAlloc, _ := vishkinwitness.CompileVishkinSample("abcabca")
	allocs := testing.AllocsPerRun(50, func() {
		_, _, _, _, _ = csAlloc.ScanZeroAlloc(corpus, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 scan heap allocations, got %v", allocs)
	}
}

func TestVishkinWitnessPresets(t *testing.T) {
	clean, err := vishkinwitness.CertifyVishkinWitness(vishkinwitness.PresetVishkinWitnessSpec("clean_deterministic_sample_lsm", "test-clean"))
	if err != nil || !clean.GateVishkinWitnessSafe || clean.Verdict != "PASS" || clean.PrimitiveOrdinal != 553 {
		t.Fatalf("clean preset failed: %+v err=%v", clean, err)
	}
	warn, err := vishkinwitness.CertifyVishkinWitness(vishkinwitness.PresetVishkinWitnessSpec("warn_bpf_probe_write_sample", "test-warn"))
	if err != nil || warn.GateVishkinWitnessSafe || warn.Verdict != "WARN_VISHKINWITNESS_BPF_DRIFT" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	breach, err := vishkinwitness.CertifyVishkinWitness(vishkinwitness.PresetVishkinWitnessSpec("breach_ptrace_pid1_escape", "test-breach"))
	if err != nil || breach.GateVishkinWitnessSafe || breach.Verdict != "BLOCK_VISHKINWITNESS_PTRACE_ESCAPE" {
		t.Fatalf("breach preset failed: %+v err=%v", breach, err)
	}
}
