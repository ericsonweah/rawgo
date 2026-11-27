package eprocess

import "testing"

func TestEvaluateMartingaleCanaryGatePresets(t *testing.T) {
	safeRep, err := EvaluateMartingaleCanaryGate(PresetEProcessSpec("null_safe_optional_stopping_canary", "ep-safe"))
	if err != nil {
		t.Fatalf("safe preset failed: %v", err)
	}
	if safeRep.Verdict != VerdictCertifiedAnytimeSafe || !safeRep.GateHealthy {
		t.Fatalf("expected %s healthy, got %s (diag=%s)", VerdictCertifiedAnytimeSafe, safeRep.Verdict, safeRep.Diagnostic)
	}
	if safeRep.MaxWealthReached >= 3.5 || safeRep.FirstCrossingStep != 0 {
		t.Fatalf("expected bounded wealth < 3.5 and 0 crossings, got maxW=%.4f cross=%d",
			safeRep.MaxWealthReached, safeRep.FirstCrossingStep)
	}

	driftRep, err := EvaluateMartingaleCanaryGate(PresetEProcessSpec("accumulating_subthreshold_wealth_drift", "ep-drift"))
	if err != nil {
		t.Fatalf("drift preset failed: %v", err)
	}
	if driftRep.Verdict != VerdictWarnWealthAccumulating || !driftRep.GateHealthy {
		t.Fatalf("expected %s healthy-warn, got %s (maxW=%.4f, diag=%s)",
			VerdictWarnWealthAccumulating, driftRep.Verdict, driftRep.MaxWealthReached, driftRep.Diagnostic)
	}
	if driftRep.MaxWealthReached < 4.0 || driftRep.MaxWealthReached >= 20.0 {
		t.Fatalf("expected maxW in [4.0, 20.0), got %.4f", driftRep.MaxWealthReached)
	}

	rejRep, err := EvaluateMartingaleCanaryGate(PresetEProcessSpec("ville_threshold_crossed_canary_regression", "ep-rej"))
	if err != nil {
		t.Fatalf("reject preset failed: %v", err)
	}
	if rejRep.Verdict != VerdictRejectedVilleThreshold || rejRep.GateHealthy {
		t.Fatalf("expected %s rejected, got %s (maxW=%.4f, diag=%s)",
			VerdictRejectedVilleThreshold, rejRep.Verdict, rejRep.MaxWealthReached, rejRep.Diagnostic)
	}
	if rejRep.MaxWealthReached < 20.0 || rejRep.FirstCrossingStep <= 0 || rejRep.AnytimeValidPValue > 0.05 {
		t.Fatalf("expected Ville crossing >= 20.0 and p <= 0.05, got maxW=%.4f step=%d p=%.4f",
			rejRep.MaxWealthReached, rejRep.FirstCrossingStep, rejRep.AnytimeValidPValue)
	}
}
