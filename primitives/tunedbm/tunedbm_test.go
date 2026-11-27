package tunedbm

import (
	"strings"
	"testing"
)

func TestTunedBMExhaustive1092TernaryPatternsAndPeriodicStrings(t *testing.T) {
	// Build a rich ternary De Bruijn-like + periodic corpus covering overlapping runs.
	var sb strings.Builder
	alphabet := []byte{'a', 'b', 'c'}
	for i := 0; i < 90; i++ {
		sb.WriteByte(alphabet[(i*7+3)%3])
		sb.WriteByte(alphabet[(i/3)%3])
		sb.WriteByte(alphabet[(i*i+1)%3])
	}
	sb.WriteString("aaaaaabaaaaaabccccccababababcbcbcaaa")
	corpus := []byte(sb.String())

	totalPatterns := 0
	var gen func(prefix []byte, targetLen int)
	gen = func(prefix []byte, targetLen int) {
		if len(prefix) == targetLen {
			totalPatterns++
			patStr := string(prefix)
			comp, err := CompilePattern(patStr)
			if err != nil {
				t.Fatalf("CompilePattern(%q): %v", patStr, err)
			}
			sentOK, md2OK := comp.VerifyInvariants()
			if !sentOK || !md2OK {
				t.Fatalf("pattern %q failed invariants: sentinel=%v md2=%v (md2=%d)", patStr, sentOK, md2OK, comp.MD2)
			}
			got, _, _, _ := comp.Search(corpus)
			want := bruteForceOffsets(corpus, prefix)
			if !sameInts(got, want) {
				t.Fatalf("pattern %q mismatch: got=%v want=%v (md2=%d)", patStr, got, want, comp.MD2)
			}
			return
		}
		for _, ch := range alphabet {
			gen(append(prefix, ch), targetLen)
		}
	}

	for m := 1; m <= 6; m++ {
		gen(make([]byte, 0, m), m)
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1092 exhaustive ternary patterns (3^1..3^6), tested %d", totalPatterns)
	}

	// Unary and Fibonacci word periodic stress tests
	unaryText := []byte(strings.Repeat("a", 64))
	for m := 1; m <= 8; m++ {
		pat := strings.Repeat("a", m)
		comp, err := CompilePattern(pat)
		if err != nil {
			t.Fatalf("CompilePattern(unary %d): %v", m, err)
		}
		if comp.MD2 != 1 && m > 1 {
			t.Fatalf("expected md2=1 for unary pattern len=%d, got %d", m, comp.MD2)
		}
		got, _, _, _ := comp.Search(unaryText)
		if len(got) != 64-m+1 {
			t.Fatalf("unary len=%d expected %d matches, got %d", m, 64-m+1, len(got))
		}
	}
}

func TestTunedBMPresetsAndDigestDeterminism(t *testing.T) {
	cleanSpec := PresetTunedBMSpec("clean_elf_fleet", "fleet-elf-01")
	cleanRep, err := CertifyTunedBM(cleanSpec)
	if err != nil {
		t.Fatalf("CertifyTunedBM(clean): %v", err)
	}
	if cleanRep.PrimitiveOrdinal != 521 || cleanRep.Verdict != "PASS" || !cleanRep.GateTunedBMSafe {
		t.Fatalf("unexpected clean report: %+v", cleanRep)
	}
	if !cleanRep.SentinelZeroInvariantOK || !cleanRep.MD2ShiftExactOK || !cleanRep.BruteForceOracleExactOK {
		t.Fatalf("clean invariants failed: %+v", cleanRep)
	}
	if cleanRep.SavedVsNaiveComps <= 0 || cleanRep.OverallMeanStrideLength <= 2.0 {
		t.Fatalf("expected sublinear skip savings, got saved=%d stride=%.2f", cleanRep.SavedVsNaiveComps, cleanRep.OverallMeanStrideLength)
	}

	cleanRep2, _ := CertifyTunedBM(cleanSpec)
	if cleanRep.ProofDigestSHA256 != cleanRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic ProofDigestSHA256: %s vs %s", cleanRep.ProofDigestSHA256, cleanRep2.ProofDigestSHA256)
	}

	warnRep, err := CertifyTunedBM(PresetTunedBMSpec("warn_legacy_rpath_drift", "fleet-elf-warn"))
	if err != nil {
		t.Fatalf("CertifyTunedBM(warn): %v", err)
	}
	if warnRep.Verdict != "WARN_TUNEDBM_SIGNATURE_DRIFT" || !warnRep.GateTunedBMSafe || warnRep.WarnMatchesCount < 2 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breachRep, err := CertifyTunedBM(PresetTunedBMSpec("breach_compromised_ld_preload", "fleet-elf-breach"))
	if err != nil {
		t.Fatalf("CertifyTunedBM(breach): %v", err)
	}
	if breachRep.Verdict != "BLOCK_TUNEDBM_COMPROMISED_BINARY" || breachRep.GateTunedBMSafe || breachRep.CriticalMatchesCount < 2 {
		t.Fatalf("unexpected breach report: %+v", breachRep)
	}
}
