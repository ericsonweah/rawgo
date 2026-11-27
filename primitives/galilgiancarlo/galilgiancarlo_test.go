package galilgiancarlo

import (
	"bytes"
	"strings"
	"testing"
)

func TestGalilGiancarloExhaustiveTernary1092And4N3Bound(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("aaabaaabaaacaaabaaacaaaacaaabaaabaaabbbbaaaaccccaaabaaac")
	fibA, fibB := "a", "ab"
	for range 8 {
		fibA, fibB = fibB, fibB+fibA
	}
	sb.WriteString(fibB)
	sb.WriteString("abacabadabacabaeabacabadabacabafaaabaaabaaabaaacbbbcbbbc")
	text := []byte(sb.String())
	n := len(text)
	cap43 := (4 * n) / 3

	alphabet := []byte{'a', 'b', 'c'}
	tested := 0
	var rec func(cur []byte, targetLen int)
	rec = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			tested++
			got, comps := SearchGalilGiancarlo(cur, text)
			want := naiveMatches(cur, text)
			if len(got) != len(want) {
				t.Fatalf("pattern %q: got %v matches, want %v", string(cur), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("pattern %q match[%d]: got %d, want %d", string(cur), i, got[i], want[i])
				}
			}
			if comps > cap43 {
				t.Fatalf("pattern %q exceeded (4/3)N bound: comps=%d > %d (N=%d)", string(cur), comps, cap43, n)
			}
			return
		}
		for _, ch := range alphabet {
			rec(append(cur, ch), targetLen)
		}
	}
	for m := 1; m <= 6; m++ {
		rec(nil, m)
	}
	if tested != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", tested)
	}

	// Tight adversarial periodic stream "aac"*60 (N=180) vs "aab" => exact (4/3)N = 240 ceiling!
	advText := bytes.Repeat([]byte("aac"), 60)
	gotAdv, compsAdv := SearchGalilGiancarlo([]byte("aab"), advText)
	wantAdv := naiveMatches([]byte("aab"), advText)
	if len(gotAdv) != len(wantAdv) || compsAdv > (4*len(advText))/3 {
		t.Fatalf("adversarial aab on aac*60 failed: matches=%d/%d comps=%d cap=%d", len(gotAdv), len(wantAdv), compsAdv, (4*len(advText))/3)
	}
}

func TestGalilGiancarloPresetsAndDeterminism(t *testing.T) {
	clean, err := CertifyGalilGiancarlo(PresetGalilGiancarloSpec("certified_galil_giancarlo_4n3_clean", "gg-clean"))
	if err != nil {
		t.Fatalf("clean preset error: %v", err)
	}
	if !clean.GateGalilGiancarloSafe || clean.Verdict != "CERTIFIED_GALIL_GIANCARLO_4N3_CLEAN" || !clean.FourThirdsBoundVerifiedOK || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}
	clean2, _ := CertifyGalilGiancarlo(PresetGalilGiancarloSpec("certified_galil_giancarlo_4n3_clean", "gg-clean"))
	if clean.ProofDigestSHA256 != clean2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", clean.ProofDigestSHA256, clean2.ProofDigestSHA256)
	}

	warn, err := CertifyGalilGiancarlo(PresetGalilGiancarloSpec("lead_run_reentry_near_cap_warn", "gg-warn"))
	if err != nil {
		t.Fatalf("warn preset error: %v", err)
	}
	if !warn.GateGalilGiancarloSafe || warn.Verdict != "WARN_GALIL_GIANCARLO_LEAD_RUN_NEAR_CAP" || warn.ClampedRiskRingPct < 75 || warn.ClampedRiskRingPct >= 100 {
		t.Fatalf("unexpected warn report: verdict=%s safe=%v ring=%d", warn.Verdict, warn.GateGalilGiancarloSafe, warn.ClampedRiskRingPct)
	}

	breach, err := CertifyGalilGiancarlo(PresetGalilGiancarloSpec("critical_tamper_galil_giancarlo_breach", "gg-breach"))
	if err != nil {
		t.Fatalf("breach preset error: %v", err)
	}
	if breach.GateGalilGiancarloSafe || breach.Verdict != "BREACH_GALIL_GIANCARLO_CRITICAL_TAMPER" || breach.ClampedRiskRingPct != 100 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
