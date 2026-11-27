package bendersdecomp

import (
	"testing"
)

func TestPlanBendersFailoverPresetsAndCuts(t *testing.T) {
	optRep, err := PlanBendersFailover(PresetBendersDecompSpec("certified_benders_stochastic_failover_optimal", "failover-opt"))
	if err != nil {
		t.Fatalf("PlanBendersFailover optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_BENDERS_RECOURSE_CONVERGED" || !optRep.GateResilient {
		t.Fatalf("expected CERTIFIED_BENDERS_RECOURSE_CONVERGED, got %+v", optRep)
	}
	if !optRep.MasterSubproblemConvergedOK || !optRep.SubproblemStrongDualityOK || !optRep.ZeroOutageDeficitVerified {
		t.Fatalf("expected exact Benders convergence and strong duality, got %+v", optRep)
	}
	if optRep.FarkasFeasibilityCutsAdded < 1 || optRep.OptimalityCutsAdded < 1 {
		t.Fatalf("expected both Farkas feasibility and Benders optimality cuts, got feas=%d opt=%d",
			optRep.FarkasFeasibilityCutsAdded, optRep.OptimalityCutsAdded)
	}

	warnRep, err := PlanBendersFailover(PresetBendersDecompSpec("tight_recourse_surge_near_budget_warn", "failover-warn"))
	if err != nil {
		t.Fatalf("PlanBendersFailover warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BENDERS_RECOURSE_NEAR_BUDGET" || !warnRep.GateResilient {
		t.Fatalf("expected WARN_BENDERS_RECOURSE_NEAR_BUDGET, got %+v", warnRep)
	}

	brkRep, err := PlanBendersFailover(PresetBendersDecompSpec("farkas_unrecoverable_double_az_outage_breach", "failover-breach"))
	if err != nil {
		t.Fatalf("PlanBendersFailover breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_BENDERS_FARKAS_OUTAGE_DEFICIT" || brkRep.GateResilient {
		t.Fatalf("expected VIOLATED_BENDERS_FARKAS_OUTAGE_DEFICIT, got %+v", brkRep)
	}
	if brkRep.PeakUnservedShedKRPS <= 0 {
		t.Fatalf("expected positive unserved outage shed on Farkas breach, got %.4f", brkRep.PeakUnservedShedKRPS)
	}
}
