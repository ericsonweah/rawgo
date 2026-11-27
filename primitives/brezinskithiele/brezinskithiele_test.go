package brezinskithiele

import "testing"

func TestWave87BrezinskiThielePresetsAndGainOverAitken(t *testing.T) {
	eq, err := CertifyFinOpsThieleHorizon("brezinski_thiele_rational_equilibrium")
	if err != nil {
		t.Fatalf("equilibrium preset failed: %v", err)
	}
	if eq.PrimitiveOrdinal != 572 || !eq.GateBrezinskiThieleSafe || eq.Verdict != "PASS" {
		t.Fatalf("unexpected equilibrium report: %+v", eq)
	}
	if !eq.InterpolationNodesAllOK || !eq.ThieleOutperformsAitkenOK || eq.MinGainOverAitkenRatio < 1000.0 || eq.MaxThieleAbsErr > 1e-6 {
		t.Fatalf("expected high-order Thiele rational gain over Aitken, got minGain=%.2fx maxErr=%e", eq.MinGainOverAitkenRatio, eq.MaxThieleAbsErr)
	}

	warn, err := CertifyFinOpsThieleHorizon("warn_brezinski_thiele_margin")
	if err != nil || warn.GateBrezinskiThieleSafe || warn.Verdict != "WARN_BREZINSKITHIELE_BUDGET_MARGIN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	overcap, err := CertifyFinOpsThieleHorizon("overcap_brezinski_thiele_breach")
	if err != nil || overcap.GateBrezinskiThieleSafe || overcap.Verdict != "BLOCK_BREZINSKITHIELE_CAP_BREACH" {
		t.Fatalf("unexpected overcap report: %+v err=%v", overcap, err)
	}
}
