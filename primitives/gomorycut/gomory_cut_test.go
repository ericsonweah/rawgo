package gomorycut

import "testing"

func TestGomoryCutPresetsAndIntegerHullInvariants(t *testing.T) {
	okRep, err := SolveGomoryCuttingPlane(PresetGomoryCutSpec("certified_gomory_integral_optimum", "test-gmc-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GOMORY_INTEGRAL_OPTIMUM" || !okRep.GateIntegralSolvent || !okRep.IntegralityCertified || !okRep.AllConstraintsSatisfied || okRep.GomoryCutsAdded < 1 {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := SolveGomoryCuttingPlane(PresetGomoryCutSpec("lumpy_sku_integrality_gap_warn", "test-gmc-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_INTEGRALITY_GAP_ELEVATED" || !warnRep.GateIntegralSolvent || !warnRep.IntegralityCertified {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := SolveGomoryCuttingPlane(PresetGomoryCutSpec("empty_integer_hull_parity_breach", "test-gmc-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_INTEGER_HULL_EMPTY" || brkRep.GateIntegralSolvent || !brkRep.IntegerHullEmptyCertified {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
