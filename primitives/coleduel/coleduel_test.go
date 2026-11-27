package coleduel_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/coleduel"
)

func TestColeDuelExhaustiveTernaryZeroAllocAndBounds(t *testing.T) {
	if coleduel.PrimitiveOrdinal != 557 {
		t.Fatalf("expected PrimitiveOrdinal=557, got %d", coleduel.PrimitiveOrdinal)
	}

	// Build deterministic rich ternary text of length 180
	alpha := []byte{'a', 'b', 'c'}
	buf := make([]byte, 180)
	state := uint32(0x9E3779B9)
	for i := range buf {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		buf[i] = alpha[state%3]
	}
	copy(buf[24:], "ababababab")
	copy(buf[90:], "aaaaaaaaaa")
	text := string(buf)

	totalPatterns := 0
	var gen func(cur []byte, maxLen int)
	gen = func(cur []byte, maxLen int) {
		if len(cur) > 0 {
			totalPatterns++
			pat := string(cur)
			cp, err := coleduel.CompilePattern(pat)
			if err != nil || !cp.WitnessSoundOK {
				t.Fatalf("CompilePattern(%q) failed: cp=%+v err=%v", pat, cp, err)
			}
			var got []int
			cnt, _, _, probes := cp.ScanZeroAlloc(text, func(pos int) {
				got = append(got, pos)
			})
			bmGot, bmComps, _ := cp.ScanBoyerMooreCole(text)
			if bmComps > 3*len(text) {
				t.Fatalf("Cole <=3N violated on pat=%q: bmComps=%d > 3*%d", pat, bmComps, len(text))
			}
			if probes > 2*len(text)-len(pat) {
				t.Fatalf("Duel <=2N-m violated on pat=%q: probes=%d > %d", pat, probes, 2*len(text)-len(pat))
			}
			// Verify exact match against naive scan
			var want []int
			for i := 0; i <= len(text)-len(pat); i++ {
				if text[i:i+len(pat)] == pat {
					want = append(want, i)
				}
			}
			if cnt != len(want) || len(bmGot) != len(want) {
				t.Fatalf("match count mismatch for pat=%q: duel=%d bm=%d want=%d", pat, cnt, len(bmGot), len(want))
			}
			for i := range want {
				if got[i] != want[i] || bmGot[i] != want[i] {
					t.Fatalf("match pos mismatch at %d for pat=%q", i, pat)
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
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", totalPatterns)
	}

	cpAlloc, _ := coleduel.CompilePattern("abacabacaba")
	allocs := testing.AllocsPerRun(50, func() {
		cpAlloc.ScanZeroAlloc(text, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations during ScanZeroAlloc, got %v", allocs)
	}

	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"clean_cole_harmonic_lsm", "PASS", true},
		{"warn_io_uring_sqpoll_drift", "WARN_COLEDUEL_IOURING_DRIFT", true},
		{"breach_kprobe_cred_escape", "BLOCK_COLEDUEL_CRED_ESCAPE", false},
	} {
		rep, err := coleduel.CertifyColeDuel(coleduel.PresetColeDuelSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("CertifyColeDuel(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateColeDuelSafe != tc.safe || !rep.ColeThreeNBoundAllOK || !rep.DuelTwoNBoundAllOK || !rep.BruteForceOracleExactOK {
			t.Fatalf("unexpected report for %s: %+v", tc.preset, rep)
		}
	}
}
