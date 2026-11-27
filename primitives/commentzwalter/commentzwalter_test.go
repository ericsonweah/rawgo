package commentzwalter

import (
	"math/rand"
	"testing"
)

func naiveMultiMatch(rules []PatternRule, text []byte) []Match {
	var out []Match
	s := string(text)
	for pid, r := range rules {
		p := r.Pattern
		for i := 0; i+len(p) <= len(s); i++ {
			if s[i:i+len(p)] == p {
				out = append(out, Match{
					PatternIndex: pid,
					Offset:       i,
					Length:       len(p),
				})
			}
		}
	}
	return out
}

func TestCommentzWalterAdversarialD2OverlapAndPresets(t *testing.T) {
	// Classic d2 ancestor-prefix trap: "zabc" (len 4) + "bcd" (len 3) on "yabcd"
	m, err := Compile([]PatternRule{
		{ID: "r1", Pattern: "zabc"},
		{ID: "r2", Pattern: "bcd"},
		{ID: "r3", Pattern: "ab"},
		{ID: "r4", Pattern: "bcab"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	for _, sample := range []string{"yabcd", "zabcd", "zzbcabzabcd", "ab", "b", ""} {
		got, _, _ := m.FindAll([]byte(sample))
		want := naiveMultiMatch(m.rules, []byte(sample))
		if len(got) != len(want) {
			t.Fatalf("sample %q: got %+v want %+v", sample, got, want)
		}
	}

	clean, err := CertifyCommentzWalter(PresetCommentzWalterSpec("clean_commentzwalter_reversed_trie", "unit-clean"))
	if err != nil || !clean.GateCommentzWalterSafe || clean.Verdict != "COMMENTZ_WALTER_VERIFIED" || clean.AverageInspectionRatio >= 0.65 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := CertifyCommentzWalter(PresetCommentzWalterSpec("drift_commentzwalter_sysctl_warn", "unit-warn"))
	if err != nil || warn.GateCommentzWalterSafe || warn.Verdict != "COMMENTZ_WALTER_ADVISORY_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := CertifyCommentzWalter(PresetCommentzWalterSpec("breach_commentzwalter_preload_critical", "unit-breach"))
	if err != nil || breach.GateCommentzWalterSafe || breach.Verdict != "COMMENTZ_WALTER_CRITICAL_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestCommentzWalterRandomizedOracleAndZeroAlloc(t *testing.T) {
	rng := rand.New(rand.NewSource(605_1979))
	alphabets := []string{"ab", "abc", "abcd"}
	for trial := 0; trial < 400; trial++ {
		alpha := alphabets[trial%len(alphabets)]
		k := 1 + rng.Intn(8)
		rules := make([]PatternRule, k)
		for i := 0; i < k; i++ {
			pLen := 1 + rng.Intn(7)
			buf := make([]byte, pLen)
			for j := range buf {
				buf[j] = alpha[rng.Intn(len(alpha))]
			}
			rules[i] = PatternRule{Pattern: string(buf)}
		}
		m, err := Compile(rules)
		if err != nil {
			t.Fatalf("trial %d Compile: %v", trial, err)
		}
		tLen := rng.Intn(140)
		text := make([]byte, tLen)
		for j := range text {
			text[j] = alpha[rng.Intn(len(alpha))]
		}
		got, _, _ := m.FindAll(text)
		cnt, _, _ := m.ScanCount(text)
		want := naiveMultiMatch(rules, text)
		if cnt != len(want) || len(got) != len(want) {
			t.Fatalf("trial %d mismatch on text=%q rules=%+v: got=%d cnt=%d want=%d", trial, string(text), rules, len(got), cnt, len(want))
		}
		gotSet := make(map[[2]int]bool, len(got))
		for _, g := range got {
			gotSet[[2]int{g.Offset, g.PatternIndex}] = true
		}
		for _, w := range want {
			if !gotSet[[2]int{w.Offset, w.PatternIndex}] {
				t.Fatalf("trial %d missing match (offset=%d pid=%d) on text=%q", trial, w.Offset, w.PatternIndex, string(text))
			}
		}
	}

	spec := PresetCommentzWalterSpec("clean_commentzwalter_reversed_trie", "alloc-check")
	m, _ := Compile(spec.Rules)
	payload := []byte(spec.Streams[0] + spec.Streams[1])
	allocs := testing.AllocsPerRun(200, func() {
		_, _, _ = m.ScanCount(payload)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations in ScanCount, got %v", allocs)
	}
}
