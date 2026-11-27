package graggbulirsch

import "testing"

func TestGraggBulirschMachinePrecisionAnd580Milestone(t *testing.T) {
	eq, err := SolveGraggBulirsch(PresetGraggBulirschSpec("gragg_bulirsch_stoer_580th_equilibrium", "eq-580"))
	if err != nil {
		t.Fatalf("SolveGraggBulirsch failed: %v", err)
	}
	if eq.PrimitiveOrdinal != 580 || !eq.Milestone580Reached || !eq.GateGraggBulirschSafe || eq.Verdict != "EQUILIBRIUM_CERTIFIED" {
		t.Fatalf("unexpected 580th equilibrium report: %+v", eq)
	}
	if !eq.EvenH2ParityAllOK || !eq.BulirschOutperformsRK4AllOK {
		t.Fatalf("parity or RK4 dominance failed: %+v", eq)
	}
	if eq.MaxBulirschAbsErr > 1e-12 {
		t.Fatalf("expected < 1e-12 machine precision error at K=7, got %e", eq.MaxBulirschAbsErr)
	}
	if eq.MinGainOverRK4Ratio < 1e5 {
		t.Fatalf("expected > 1e5x accuracy gain over RK4, got %v", eq.MinGainOverRK4Ratio)
	}

	warn, err := SolveGraggBulirsch(PresetGraggBulirschSpec("gragg_bulirsch_elevated_utilization_warn", "warn-580"))
	if err != nil || !warn.GateGraggBulirschSafe || warn.Verdict != "ELEVATED_HORIZON_WARN" {
		t.Fatalf("expected ELEVATED_HORIZON_WARN, got %+v err=%v", warn, err)
	}

	breach, err := SolveGraggBulirsch(PresetGraggBulirschSpec("gragg_bulirsch_horizon_cap_breach", "breach-580"))
	if err != nil || breach.GateGraggBulirschSafe || breach.Verdict != "BUDGET_CAP_BREACH" {
		t.Fatalf("expected BUDGET_CAP_BREACH, got %+v err=%v", breach, err)
	}
}
