package breslauerduel_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
)

func TestExhaustiveTernaryPatternsColussiAndTournamentBounds(t *testing.T) {
	alphabet := []byte{'a', 'b', 'c'}
	rng := rand.New(rand.NewSource(561085))
	texts := make([][]byte, 12)
	for i := range texts {
		buf := make([]byte, 36+i*5)
		for j := range buf {
			buf[j] = alphabet[rng.Intn(len(alphabet))]
		}
		texts[i] = buf
	}
	// Periodic adversarial texts
	texts = append(texts,
		[]byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		[]byte("abababababababababababababababababababab"),
		[]byte("abaabaabaabaabaabaabaabaabaabaabaabaabaa"),
	)

	totalPatterns := 0
	for m := 1; m <= 6; m++ {
		total := 1
		for k := 0; k < m; k++ {
			total *= 3
		}
		pat := make([]byte, m)
		for mask := 0; mask < total; mask++ {
			v := mask
			for k := 0; k < m; k++ {
				pat[k] = alphabet[v%3]
				v /= 3
			}
			totalPatterns++
			comp, err := breslauerduel.Compile(pat)
			if err != nil {
				t.Fatalf("Compile(%q): %v", string(pat), err)
			}
			if !comp.WitnessSoundOK {
				t.Fatalf("witness soundness failed for %q", string(pat))
			}
			for _, txt := range texts {
				aud := comp.AuditDuel(txt)
				if !aud.EnginesAndOracleMatch {
					t.Fatalf("oracle mismatch for pat=%q text=%q: %+v", string(pat), string(txt), aud)
				}
				if !aud.ColussiThreeHalfNOK {
					t.Fatalf("Colussi <= 1.5N bound violated for pat=%q N=%d comps=%d", string(pat), len(txt), aud.ColussiComparisons)
				}
				if !aud.DuelTwoNBoundOK {
					t.Fatalf("Duel <= 2N bound violated for pat=%q N=%d probes=%d", string(pat), len(txt), aud.DuelTotalProbes)
				}
				cntZ, compsZ := comp.CountZeroAlloc(txt)
				if cntZ != aud.MatchCount || compsZ != aud.ColussiComparisons {
					t.Fatalf("CountZeroAlloc mismatch: got (%d,%d) want (%d,%d)", cntZ, compsZ, aud.MatchCount, aud.ColussiComparisons)
				}
			}
		}
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", totalPatterns)
	}
}

func TestZeroAllocHotScanAndPresets(t *testing.T) {
	comp, err := breslauerduel.Compile([]byte("commit_creds(prepare_kernel_cred)"))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	stream := []byte("sys_enter_read->ok;commit_creds(prepare_kernel_cred);sys_enter_write->ok;")
	allocs := testing.AllocsPerRun(100, func() {
		m, _ := comp.CountZeroAlloc(stream)
		if m != 1 {
			t.Fatalf("expected 1 match, got %d", m)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs on CountZeroAlloc, got %.2f", allocs)
	}

	clean, err := breslauerduel.CertifyBreslauerDuel(breslauerduel.PresetBreslauerDuelSpec("clean_breslauer_colussi_lsm", "test-clean"))
	if err != nil || clean.Verdict != "PASS" || !clean.GateBreslauerDuelSafe || clean.PrimitiveOrdinal != 561 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := breslauerduel.CertifyBreslauerDuel(breslauerduel.PresetBreslauerDuelSpec("warn_breslauer_sqpoll_drift", "test-warn"))
	if err != nil || warn.Verdict != "WARN_BRESLAUERDUEL_SQPOLL_DRIFT" || !warn.GateBreslauerDuelSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := breslauerduel.CertifyBreslauerDuel(breslauerduel.PresetBreslauerDuelSpec("breach_breslauer_cred_escape", "test-breach"))
	if err != nil || breach.Verdict != "BLOCK_BRESLAUERDUEL_CRED_ESCAPE" || breach.GateBreslauerDuelSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
