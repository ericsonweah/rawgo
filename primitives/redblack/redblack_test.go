package redblack_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/redblack"
)

func TestRedBlackCLRSInvariantsAndPresets(t *testing.T) {
	clean, err := redblack.CertifyRedBlack(redblack.PresetRedBlackSpec("certified_redblack_interpop_balanced", "test-rb-clean"))
	if err != nil {
		t.Fatalf("CertifyRedBlack(clean): %v", err)
	}
	if !clean.GateRedBlackSafe || clean.Verdict != "CERTIFIED_REDBLACK_BLACKHEIGHT_OPTIMAL" || !clean.RootBlackAndNoRedRedOK || !clean.UniformBlackHeightOK || !clean.LogarithmicHeightBoundOK || !clean.SortedInorderExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := redblack.CertifyRedBlack(redblack.PresetRedBlackSpec("monotonic_route_burst_recolor_near_cap_warn", "test-rb-warn"))
	if err != nil {
		t.Fatalf("CertifyRedBlack(warn): %v", err)
	}
	if !warnRep.GateRedBlackSafe || warnRep.Verdict != "WARN_REDBLACK_FIXUP_CHURN_NEAR_CAP" || !warnRep.UniformBlackHeightOK {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := redblack.CertifyRedBlack(redblack.PresetRedBlackSpec("excessive_fixup_rotation_cap_breach", "test-rb-breach"))
	if err != nil {
		t.Fatalf("CertifyRedBlack(breach): %v", err)
	}
	if breach.GateRedBlackSafe || breach.Verdict != "BREACH_REDBLACK_FIXUP_CAP_EXCEEDED" || !breach.UniformBlackHeightOK {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
