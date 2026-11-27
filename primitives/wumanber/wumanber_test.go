package wumanber_test

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/wumanber"
)

func TestWuManberPresetsAndOrdinal601(t *testing.T) {
	if wumanber.PrimitiveOrdinal != 601 {
		t.Fatalf("expected PrimitiveOrdinal 601, got %d", wumanber.PrimitiveOrdinal)
	}

	clean, err := wumanber.CertifyWuManber(wumanber.PresetWuManberSpec("clean_wumanber_block_hash", "wm-clean"))
	if err != nil {
		t.Fatalf("CertifyWuManber(clean): %v", err)
	}
	if clean.Verdict != "WU_MANBER_MULTI_VERIFIED" || !clean.GateWuManberSafe || !clean.NaiveOracleMatched || !clean.SublinearShiftVerified || clean.AverageInspectionRatio >= 0.40 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := wumanber.CertifyWuManber(wumanber.PresetWuManberSpec("drift_wumanber_sysctl_warn", "wm-warn"))
	if err != nil || warn.Verdict != "WU_MANBER_ADVISORY_WARN" || warn.GateWuManberSafe || !warn.NaiveOracleMatched {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := wumanber.CertifyWuManber(wumanber.PresetWuManberSpec("breach_wumanber_rootkit_critical", "wm-breach"))
	if err != nil || breach.Verdict != "WU_MANBER_CRITICAL_BREACH" || breach.GateWuManberSafe || breach.CriticalHits < 2 {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestWuManberRandomAndCollisionDictionariesMatchOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(6011994))
	alphabets := [][]byte{
		[]byte("ab"),
		[]byte("abcd"),
		[]byte("0123456789abcdef"),
	}

	for trial := 0; trial < 350; trial++ {
		alpha := alphabets[trial%len(alphabets)]
		k := 1 + rng.Intn(18)
		pats := make([][]byte, k)
		for i := 0; i < k; i++ {
			plen := 1 + rng.Intn(11)
			if trial%5 != 0 && plen < 2 {
				plen = 2 + rng.Intn(9)
			}
			p := make([]byte, plen)
			for j := range p {
				p[j] = alpha[rng.Intn(len(alpha))]
			}
			pats[i] = p
		}

		// Force shared 2-byte suffixes on a subset of trials to exercise HASH + PREFIX collision filtering!
		if trial%3 == 0 && k >= 3 && len(pats[0]) >= 3 && len(pats[1]) >= 3 {
			pats[1][len(pats[1])-2] = pats[0][len(pats[0])-2]
			pats[1][len(pats[1])-1] = pats[0][len(pats[0])-1]
		}

		tlen := rng.Intn(260)
		txt := make([]byte, tlen)
		for i := range txt {
			txt[i] = alpha[rng.Intn(len(alpha))]
		}

		sc, err := wumanber.NewScanner(pats)
		if err != nil {
			t.Fatalf("trial %d NewScanner: %v", trial, err)
		}
		got, _, _ := sc.ScanMulti(txt)
		want := wumanber.NaiveMultiSearchOracle(pats, txt)
		if len(got) != len(want) {
			t.Fatalf("trial %d match count mismatch: got=%d want=%d", trial, len(got), len(want))
		}
		cnt, _, _ := sc.ScanMultiCount(txt)
		if cnt != len(want) {
			t.Fatalf("trial %d ScanMultiCount=%d != %d", trial, cnt, len(want))
		}
	}
}

func TestWuManberZeroHeapAllocsOnScan(t *testing.T) {
	spec := wumanber.PresetWuManberSpec("clean_wumanber_block_hash", "alloc-test")
	pats := make([][]byte, len(spec.Rules))
	for i, r := range spec.Rules {
		pats[i] = []byte(r.PatternASCII)
	}
	sc, err := wumanber.NewScanner(pats)
	if err != nil {
		t.Fatal(err)
	}
	stream := bytes.Repeat([]byte(spec.Streams[0].StreamASCII), 8)

	allocs := testing.AllocsPerRun(200, func() {
		hits, _, _ := sc.ScanMultiCount(stream)
		if hits != 0 {
			t.Fatalf("expected 0 hits, got %d", hits)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs during ScanMultiCount, got %v", allocs)
	}
}
