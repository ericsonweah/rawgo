package hott_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/hott"
)

func TestCubicalHigherInductivePushoutMergeVerifier(t *testing.T) {
	okRep, err := hott.VerifyHigherInductivePushoutMerge(hott.HoTTPushoutMergeSpec{
		MergeName: "prod-diamond-merge",
		Preset:    "commuting_cubical_pushout_diamond",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_CONTRACTIBLE_PUSHOUT_MERGE" || !okRep.GatePassed || !okRep.KanSquareFillable || !okRep.DeMorganLawsVerified || !okRep.GroupoidLawsVerified {
		t.Fatalf("expected CERTIFIED_CONTRACTIBLE_PUSHOUT_MERGE, got %+v", okRep)
	}

	obsRep, err := hott.VerifyHigherInductivePushoutMerge(hott.HoTTPushoutMergeSpec{
		MergeName: "port-conflict-drill",
		Preset:    "non_commuting_port_protocol_obstruction",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obsRep.Verdict != "BLOCKED_HOMOTOPY_OBSTRUCTION_LOOP" || obsRep.GatePassed || obsRep.KanSquareFillable || obsRep.HolonomyLoopWitness == "" {
		t.Fatalf("expected BLOCKED_HOMOTOPY_OBSTRUCTION_LOOP, got %+v", obsRep)
	}

	vortexRep, err := hott.VerifyHigherInductivePushoutMerge(hott.HoTTPushoutMergeSpec{
		MergeName: "three-region-holonomy-drill",
		Preset:    "cyclic_three_region_holonomy_vortex",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if vortexRep.Verdict != "BLOCKED_NON_TRIVIAL_PI1_HOLONOMY" || vortexRep.GatePassed || vortexRep.TrivialPi1Holonomy {
		t.Fatalf("expected BLOCKED_NON_TRIVIAL_PI1_HOLONOMY, got %+v", vortexRep)
	}
}
