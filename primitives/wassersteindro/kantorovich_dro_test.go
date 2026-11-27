package wassersteindro

import (
	"encoding/json"
	"testing"
)

func TestOptimizeWassersteinDROPresets(t *testing.T) {
	cert, err := OptimizeWassersteinDRO(PresetWassersteinDROSpec("certified_kantorovich_ball_hedged", "dro-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedWassersteinDRO || !cert.GateStable || !cert.StrongDualityVerified {
		t.Fatalf("expected %s stable, got %s (wc=%.2f diag=%s)",
			VerdictCertifiedWassersteinDRO, cert.Verdict, cert.WorstCaseDROCostCents, cert.Diagnostic)
	}
	if cert.WorstCaseDROCostCents > cert.NaiveSAAWorstCaseCents+1e-6 {
		t.Fatalf("expected DRO worst-case <= SAA worst-case, got %.2f vs %.2f", cert.WorstCaseDROCostCents, cert.NaiveSAAWorstCaseCents)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	prem, err := OptimizeWassersteinDRO(PresetWassersteinDROSpec("wide_wasserstein_radius_ambiguity_premium", "dro-prem"))
	if err != nil {
		t.Fatalf("premium preset failed: %v", err)
	}
	if prem.Verdict != VerdictWarnWassersteinPremium || !prem.GateStable {
		t.Fatalf("expected %s warn-stable, got %s (wc=%.2f cap=%.2f diag=%s)",
			VerdictWarnWassersteinPremium, prem.Verdict, prem.WorstCaseDROCostCents, prem.BudgetCapCents, prem.Diagnostic)
	}
	if _, jErr := json.Marshal(prem); jErr != nil {
		t.Fatalf("json.Marshal(prem): %v", jErr)
	}

	blk, err := OptimizeWassersteinDRO(PresetWassersteinDROSpec("adversarial_shift_dro_budget_breach", "dro-blk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if blk.Verdict != VerdictBlockedDROBudgetBreach || blk.GateStable || blk.BudgetCapSatisfied {
		t.Fatalf("expected %s blocked, got %s (wc=%.2f cap=%.2f diag=%s)",
			VerdictBlockedDROBudgetBreach, blk.Verdict, blk.WorstCaseDROCostCents, blk.BudgetCapCents, blk.Diagnostic)
	}
	if _, jErr := json.Marshal(blk); jErr != nil {
		t.Fatalf("json.Marshal(blk): %v", jErr)
	}
}
