package stoerneville

import "testing"

func TestStoerNevilleMachinePrecisionAndPosterioriBounds(t *testing.T) {
	eq, err := SolveStoerNeville(PresetStoerNevilleSpec("stoer_neville_quadrature_equilibrium", "eq-584"))
	if err != nil {
		t.Fatalf("SolveStoerNeville failed: %v", err)
	}
	if eq.PrimitiveOrdinal != 584 || !eq.GateStoerNevilleSafe || eq.Verdict != "EQUILIBRIUM_CERTIFIED" {
		t.Fatalf("unexpected 584th equilibrium report: %+v", eq)
	}
	if !eq.PosterioriBoundsAllOK || !eq.NevilleOutperformsAllOK {
		t.Fatalf("posteriori bound or Simpson dominance failed: %+v", eq)
	}
	if eq.MaxNevilleAbsErr > 1e-12 {
		t.Fatalf("expected < 1e-12 quadrature error at M=8, got %e", eq.MaxNevilleAbsErr)
	}
	if eq.MinGainOverSimpsonRatio < 1e6 {
		t.Fatalf("expected > 1e6x gain over Simpson baseline, got %v", eq.MinGainOverSimpsonRatio)
	}

	warn, err := SolveStoerNeville(PresetStoerNevilleSpec("stoer_neville_quadrature_elevated_warn", "warn-584"))
	if err != nil || !warn.GateStoerNevilleSafe || warn.Verdict != "ELEVATED_QUADRATURE_WARN" {
		t.Fatalf("expected ELEVATED_QUADRATURE_WARN, got %+v err=%v", warn, err)
	}

	breach, err := SolveStoerNeville(PresetStoerNevilleSpec("stoer_neville_quadrature_overcap_breach", "breach-584"))
	if err != nil || breach.GateStoerNevilleSafe || breach.Verdict != "BUDGET_CAP_BREACH" {
		t.Fatalf("expected BUDGET_CAP_BREACH, got %+v err=%v", breach, err)
	}
}
