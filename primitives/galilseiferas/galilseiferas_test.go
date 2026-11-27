package galilseiferas

import (
	"strings"
	"testing"
)

func TestGalilSeiferasDecompositionOracleParityAndPresets(t *testing.T) {
	repOK, err := CertifyGalilSeiferas(PresetGalilSeiferasSpec("certified_galil_seiferas_constant_space_clean", "clean-gs"))
	if err != nil || !repOK.GateGalilSeiferasSafe || repOK.Verdict != "CERTIFIED_GALIL_SEIFERAS_CONSTANT_SPACE_CLEAN" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.ConstantSpaceZeroAllocOK || !repOK.FourPowerFreeSuffixOK || !repOK.NaiveOracleAgreementOK || repOK.MaxAuxScalarWords != 5 {
		t.Fatalf("expected O(1) space and 4-power-free suffix invariants true, got %+v", repOK)
	}

	repWarn, err := CertifyGalilSeiferas(PresetGalilSeiferasSpec("periodic_prefix_churn_near_cap_warn", "warn-gs"))
	if err != nil || !repWarn.GateGalilSeiferasSafe || repWarn.Verdict != "WARN_GALIL_SEIFERAS_PERIODIC_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := CertifyGalilSeiferas(PresetGalilSeiferasSpec("critical_tamper_galil_seiferas_breach", "breach-gs"))
	if err != nil || repBreach.GateGalilSeiferasSafe || repBreach.Verdict != "BREACH_GALIL_SEIFERAS_CRITICAL_TAMPER" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}

	// Exhaustive periodic, overlapping, and stacked k-power patterns
	text := []byte(strings.Repeat("aaaaaaaaabaaab_abababababc_xyz", 6))
	for _, patStr := range []string{
		"aaaa",
		"aaaaaa",
		"aaaaab",
		"ababababab",
		"ababababc",
		"aabaaab",
		"a",
		strings.Repeat("xy", 20) + "z",
	} {
		got, _, splitS, pfOK, sErr := SearchGalilSeiferas(text, []byte(patStr))
		if sErr != nil || !pfOK {
			t.Fatalf("SearchGalilSeiferas(%q) failed: s=%d pfOK=%v err=%v", patStr, splitS, pfOK, sErr)
		}
		want := naiveOffsets(text, []byte(patStr))
		if len(got) != len(want) {
			t.Fatalf("count mismatch for %q: got %v want %v", patStr, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("offset mismatch at %d for %q: got %d want %d", i, patStr, got[i], want[i])
			}
		}
	}
}
