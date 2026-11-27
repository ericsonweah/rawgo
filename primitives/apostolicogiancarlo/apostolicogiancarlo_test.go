package apostolicogiancarlo

import (
	"strings"
	"testing"
)

func TestApostolicoGiancarloExhaustive1092TernaryAndAdversarialPeriodic2NBound(t *testing.T) {
	var sb strings.Builder
	alphabet := []byte{'a', 'b', 'c'}
	for i := 0; i < 90; i++ {
		sb.WriteByte(alphabet[(i*5+2)%3])
		sb.WriteByte(alphabet[(i/3)%3])
		sb.WriteByte(alphabet[(i*i+2)%3])
	}
	sb.WriteString("aaaaaaabaaaaaaabcccccccababababcbcbcaaaa")
	corpus := []byte(sb.String())

	tested := 0
	var gen func(prefix []byte, targetLen int)
	gen = func(prefix []byte, targetLen int) {
		if len(prefix) == targetLen {
			tested++
			patStr := string(prefix)
			comp, err := CompilePattern(patStr)
			if err != nil {
				t.Fatalf("CompilePattern(%q): %v", patStr, err)
			}
			if !comp.VerifySuffTable() {
				t.Fatalf("VerifySuffTable failed on %q", patStr)
			}
			got, _, _, _, comps := comp.Search(corpus)
			want := bruteForceOffsets(corpus, prefix)
			if !sameSlice(got, want) {
				t.Fatalf("pattern %q mismatch: got=%v want=%v", patStr, got, want)
			}
			if comps > 2*len(corpus) {
				t.Fatalf("pattern %q violated <=2N bound: comps=%d 2N=%d", patStr, comps, 2*len(corpus))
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
	if tested != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", tested)
	}

	// Adversarial periodic case ((ab)^14 in (ab)^1000) where plain Boyer-Moore takes 27,636 comparisons
	// while AG memorizes skip[j+27]=28 and takes only 2,000 <= 2N comparisons with 986 memorized jumps!
	advText := []byte(strings.Repeat("ab", 1000))
	advPat := strings.Repeat("ab", 14)
	compAdv, err := CompilePattern(advPat)
	if err != nil {
		t.Fatalf("CompilePattern(adv): %v", err)
	}
	matches, _, memJumps, memBytes, comps := compAdv.Search(advText)
	if len(matches) != 1000-14+1 || comps > 2*len(advText) || memJumps < 900 || memBytes < 20000 {
		t.Fatalf("expected <=2N comparisons with active skip memorization on (ab)^14 in (ab)^1000, got matches=%d comps=%d memJumps=%d memBytes=%d",
			len(matches), comps, memJumps, memBytes)
	}

	// Unary all-'a' pattern in all-'a' text (overlapping full matches)
	unaryText := []byte(strings.Repeat("a", 2000))
	compUnary, _ := CompilePattern(strings.Repeat("a", 16))
	uMatches, _, _, _, uComps := compUnary.Search(unaryText)
	if len(uMatches) != 2000-16+1 || uComps > 2*len(unaryText) {
		t.Fatalf("unary match/bound failed: matches=%d comps=%d", len(uMatches), uComps)
	}
}

func TestApostolicoGiancarloPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetApostolicoGiancarloSpec("clean_host_kmod_table", "ag-kmod-01")
	passRep, err := CertifyApostolicoGiancarlo(passSpec)
	if err != nil {
		t.Fatalf("CertifyApostolicoGiancarlo(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 525 || passRep.Verdict != "PASS" || !passRep.GateApostolicoGiancarloSafe {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := CertifyApostolicoGiancarlo(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := CertifyApostolicoGiancarlo(PresetApostolicoGiancarloSpec("warn_unsigned_dkms_drift", "ag-kmod-warn"))
	if err != nil || warnRep.Verdict != "WARN_AG_UNSIGNED_DRIFT" || !warnRep.GateApostolicoGiancarloSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breachRep, err := CertifyApostolicoGiancarlo(PresetApostolicoGiancarloSpec("breach_hidden_lkm_hook", "ag-kmod-breach"))
	if err != nil || breachRep.Verdict != "BLOCK_AG_COMPROMISED_KMOD" || breachRep.GateApostolicoGiancarloSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breachRep, err)
	}
}
