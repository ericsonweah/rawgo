package zhutakaoka_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

func TestZhuTakaokaExhaustive1092TernaryPatterns(t *testing.T) {
	rng := rand.New(rand.NewSource(509_1987))
	alpha := []byte{'a', 'b', 'c'}
	texts := make([][]byte, 8)
	for ti := range texts {
		buf := make([]byte, 90+ti*17)
		for i := range buf {
			buf[i] = alpha[rng.Intn(3)]
		}
		texts[ti] = buf
	}
	texts = append(texts, []byte("aaaaabaaaaabaaaaabcccbaaaab"), []byte("abcabcabcabcbacbacba"))

	totalPatterns := 0
	var gen func(cur []byte, maxLen int)
	gen = func(cur []byte, maxLen int) {
		if len(cur) > 0 {
			totalPatterns++
			tbl, err := zhutakaoka.BuildZhuTakaokaTable(cur)
			if err != nil {
				t.Fatalf("BuildZhuTakaokaTable(%q): %v", string(cur), err)
			}
			for _, txt := range texts {
				sr := zhutakaoka.SearchZhuTakaoka(txt, tbl)
				// Brute-force check
				var want []int
				for i := 0; i <= len(txt)-len(cur); i++ {
					ok := true
					for j := 0; j < len(cur); j++ {
						if txt[i+j] != cur[j] {
							ok = false
							break
						}
					}
					if ok {
						want = append(want, i)
					}
				}
				if len(sr.Matches) != len(want) {
					t.Fatalf("pattern=%q text=%q got=%v want=%v", string(cur), string(txt), sr.Matches, want)
				}
				for k := range want {
					if sr.Matches[k] != want[k] {
						t.Fatalf("pattern=%q text=%q idx=%d got=%d want=%d", string(cur), string(txt), k, sr.Matches[k], want[k])
					}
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
}

func TestCertifyZhuTakaokaPresets(t *testing.T) {
	clean, err := zhutakaoka.CertifyZhuTakaoka(zhutakaoka.PresetZhuTakaokaSpec("certified_zhutakaoka_clean", "zt-clean"))
	if err != nil || !clean.GateZhuTakaokaSafe || clean.Verdict != "CERTIFIED_ZHUTAKAOKA_2BYTEBM_CLEAN" || clean.PrimitiveOrdinal != 509 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	if !clean.TwoByteBCBoundsSoundOK || !clean.GoodSuffixBoundsSoundOK || !clean.BruteForceOracleExactOK {
		t.Fatalf("clean invariants failed: %+v", clean)
	}

	warn, err := zhutakaoka.CertifyZhuTakaoka(zhutakaoka.PresetZhuTakaokaSpec("elevated_zhutakaoka_warn", "zt-warn"))
	if err != nil || !warn.GateZhuTakaokaSafe || warn.Verdict != "WARN_ZHUTAKAOKA_DRIFT" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	crit, err := zhutakaoka.CertifyZhuTakaoka(zhutakaoka.PresetZhuTakaokaSpec("critical_zhutakaoka_breach", "zt-crit"))
	if err != nil || crit.GateZhuTakaokaSafe || crit.Verdict != "CRITICAL_ZHUTAKAOKA_BREACH" {
		t.Fatalf("unexpected critical report: %+v err=%v", crit, err)
	}
}
