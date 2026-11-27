package myersbitvector

import (
	"math/rand"
	"testing"
)

func TestPresetsAndSellersOracle(t *testing.T) {
	clean, err := CertifyMyersBitVector(PresetMyersBitVectorSpec("clean_myers_levenshtein_bitvector", "test-clean"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if !clean.GateMyersSafe || clean.Verdict != VerdictMyersVerified || !clean.SellersOracleExactOK || clean.PrimitiveOrdinal != 613 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := CertifyMyersBitVector(PresetMyersBitVectorSpec("drift_myers_indel_warn", "test-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.GateMyersSafe || warnRep.Verdict != VerdictMyersAdvisoryWarn || warnRep.WarnMatches == 0 || !warnRep.SellersOracleExactOK {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := CertifyMyersBitVector(PresetMyersBitVectorSpec("breach_myers_ldaudit_critical", "test-breach"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.GateMyersSafe || breach.Verdict != VerdictMyersCriticalBreach || breach.CriticalMatches == 0 || !breach.SellersOracleExactOK {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}

func TestRandomizedMultiLength64BitMyersVsSellersDP(t *testing.T) {
	rng := rand.New(rand.NewSource(6131999))
	alpha := []byte("abcd")

	for trial := 0; trial < 350; trial++ {
		ruleCnt := 1 + rng.Intn(4)
		rules := make([]SignatureRule, ruleCnt)
		for r := 0; r < ruleCnt; r++ {
			m := 1 + rng.Intn(64)
			if trial%25 == 0 {
				m = 64
			}
			pat := make([]byte, m)
			for i := range pat {
				pat[i] = alpha[rng.Intn(len(alpha))]
			}
			maxK := rng.Intn(min(6, m+1))
			rules[r] = SignatureRule{
				Pattern:  string(pat),
				MaxEdits: maxK,
				Severity: "info",
			}
		}

		textLen := 1 + rng.Intn(140)
		text := make([]byte, textLen)
		for i := range text {
			text[i] = alpha[rng.Intn(len(alpha))]
		}

		mt, err := Compile(rules)
		if err != nil {
			t.Fatalf("trial %d Compile: %v", trial, err)
		}

		var got []MatchHit
		mt.ScanZeroAlloc(text, func(h MatchHit) {
			got = append(got, h)
		})

		var want []MatchHit
		for rIdx, r := range rules {
			scores := SellersOracleColumnScores([]byte(r.Pattern), text)
			for j, sc := range scores {
				if sc <= r.MaxEdits {
					want = append(want, MatchHit{
						RuleIndex:    rIdx,
						RuleID:       mt.rules[rIdx].rule.RuleID,
						EndOffset:    j,
						EditDistance: sc,
						Severity:     "info",
					})
				}
			}
		}

		if len(got) != len(want) {
			t.Fatalf("trial %d hit count mismatch: got=%d want=%d", trial, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("trial %d hit[%d] mismatch: got=%+v want=%+v", trial, i, got[i], want[i])
			}
		}
	}
}

func TestScanZeroAllocGuarantee(t *testing.T) {
	spec := PresetMyersBitVectorSpec("clean_myers_levenshtein_bitvector", "alloc-check")
	mt, err := Compile(spec.Rules)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	payload := []byte(spec.Streams[0])
	hits := 0
	allocs := testing.AllocsPerRun(100, func() {
		mt.ScanZeroAlloc(payload, func(_ MatchHit) {
			hits++
		})
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations on ScanZeroAlloc, got %v", allocs)
	}
	if hits == 0 {
		t.Fatalf("expected exact baseline hits during zero-alloc scan")
	}
}
