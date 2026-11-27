package cvares

import (
	"encoding/json"
	"testing"
)

func TestOptimizeCoherentCVaRCapacityPresets(t *testing.T) {
	cert, err := OptimizeCoherentCVaRCapacity(PresetCVaRPlanningSpec("certified_coherent_cvar_hedged_commitment", "cvar-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedCoherentCVaR || !cert.GateStable || !cert.CoherentSubadditivityProved {
		t.Fatalf("expected %s stable, got %s (cvar=%.2f diag=%s)",
			VerdictCertifiedCoherentCVaR, cert.Verdict, cert.OptimalCVaRCents, cert.Diagnostic)
	}
	if cert.OptimalCVaRCents >= cert.UnhedgedCVaRCents {
		t.Fatalf("expected hedged CVaR < unhedged CVaR, got %.2f vs %.2f", cert.OptimalCVaRCents, cert.UnhedgedCVaRCents)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	warnRep, err := OptimizeCoherentCVaRCapacity(PresetCVaRPlanningSpec("near_cap_heavy_tail_spillover_warning", "cvar-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != VerdictWarnTailSpilloverNearCap || !warnRep.GateStable {
		t.Fatalf("expected %s warn-stable, got %s (cvar=%.2f cap=%.2f diag=%s)",
			VerdictWarnTailSpilloverNearCap, warnRep.Verdict, warnRep.OptimalCVaRCents, warnRep.TailBudgetCapCents, warnRep.Diagnostic)
	}
	if _, jErr := json.Marshal(warnRep); jErr != nil {
		t.Fatalf("json.Marshal(warnRep): %v", jErr)
	}

	blk, err := OptimizeCoherentCVaRCapacity(PresetCVaRPlanningSpec("unhedged_spot_spike_shortfall_breach", "cvar-blk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if blk.Verdict != VerdictBlockedShortfallBreach || blk.GateStable || blk.BudgetCapSatisfied {
		t.Fatalf("expected %s blocked, got %s (cvar=%.2f cap=%.2f diag=%s)",
			VerdictBlockedShortfallBreach, blk.Verdict, blk.OptimalCVaRCents, blk.TailBudgetCapCents, blk.Diagnostic)
	}
	if _, jErr := json.Marshal(blk); jErr != nil {
		t.Fatalf("json.Marshal(blk): %v", jErr)
	}
}
