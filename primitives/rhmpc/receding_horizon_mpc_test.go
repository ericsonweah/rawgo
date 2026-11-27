package rhmpc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/rhmpc"
)

func TestRecedingHorizonRiccatiADMMOptimizer(t *testing.T) {
	optRep, err := rhmpc.OptimizeRecedingHorizonMPC(rhmpc.HostMPCSpec{
		ControllerName: "prod-mpc-prewarm",
		Preset:         "anticipation_spike_smooth_prewarm",
		HorizonSteps:   8,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if optRep.Verdict != "OPTIMAL_RECEDING_HORIZON_CERTIFIED" || !optRep.GateAllowed || !optRep.ADMMConverged || !optRep.SlewConstraintsRespected || !optRep.StateCorridorSafe {
		t.Fatalf("expected OPTIMAL_RECEDING_HORIZON_CERTIFIED, got %+v", optRep)
	}

	slewRep, err := rhmpc.OptimizeRecedingHorizonMPC(rhmpc.HostMPCSpec{
		ControllerName: "slew-clamped-mpc",
		Preset:         "tight_slew_thermal_corridor_clamp",
		HorizonSteps:   8,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if slewRep.Verdict != "FEASIBLE_SLEW_ACTIVE_TRAJECTORY" || !slewRep.GateAllowed || !slewRep.SlewConstraintsRespected {
		t.Fatalf("expected FEASIBLE_SLEW_ACTIVE_TRAJECTORY, got %+v", slewRep)
	}

	breachRep, err := rhmpc.OptimizeRecedingHorizonMPC(rhmpc.HostMPCSpec{
		ControllerName: "shock-breach-drill",
		Preset:         "uncontrollable_shock_corridor_breach",
		HorizonSteps:   8,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if breachRep.Verdict != "INFEASIBLE_STATE_CORRIDOR_BREACH" || breachRep.GateAllowed || breachRep.StateCorridorSafe {
		t.Fatalf("expected INFEASIBLE_STATE_CORRIDOR_BREACH, got %+v", breachRep)
	}
}
