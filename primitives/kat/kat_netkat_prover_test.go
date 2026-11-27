package kat

import "testing"

func TestVerifyPacketPipelineNetKAT(t *testing.T) {
	eqRep, err := VerifyPacketPipelineNetKAT(NetKATPipelineSpec{
		PipelineName: "prod-vlan-refactor",
		Preset:       "equivalent_zero_trust_vlan_refactoring",
	})
	if err != nil {
		t.Fatalf("equivalent_zero_trust_vlan_refactoring failed: %v", err)
	}
	if eqRep.Verdict != "EQUIVALENT_LOOP_FREE_CERTIFIED" || !eqRep.BisimilarEquivalent || !eqRep.LoopFree || !eqRep.WaypointIsolated || !eqRep.GatePassed {
		t.Fatalf("expected EQUIVALENT_LOOP_FREE_CERTIFIED, got %+v", eqRep)
	}
	for _, law := range eqRep.AlgebraicLaws {
		if !law.Verified {
			t.Fatalf("expected KAT law %s to hold, got %+v", law.LawName, law)
		}
	}

	bypassRep, err := VerifyPacketPipelineNetKAT(NetKATPipelineSpec{
		PipelineName: "grpc-guest-bypass-drill",
		Preset:       "shadowed_egress_bypass_inequivalence",
	})
	if err != nil {
		t.Fatalf("shadowed_egress_bypass_inequivalence failed: %v", err)
	}
	if bypassRep.Verdict != "INEQUIVALENT_PACKET_WITNESS_FOUND" || bypassRep.BisimilarEquivalent || bypassRep.WaypointIsolated || len(bypassRep.WitnessTrace) == 0 {
		t.Fatalf("expected INEQUIVALENT_PACKET_WITNESS_FOUND with witness trace, got %+v", bypassRep)
	}

	loopRep, err := VerifyPacketPipelineNetKAT(NetKATPipelineSpec{
		PipelineName: "vlan-hairpin-loop-drill",
		Preset:       "cyclic_vlan_hairpin_routing_loop",
	})
	if err != nil {
		t.Fatalf("cyclic_vlan_hairpin_routing_loop failed: %v", err)
	}
	if loopRep.Verdict != "BLOCKED_FORWARDING_LOOP_DETECTED" || loopRep.LoopFree || loopRep.GatePassed || len(loopRep.WitnessTrace) == 0 {
		t.Fatalf("expected BLOCKED_FORWARDING_LOOP_DETECTED with cycle trace, got %+v", loopRep)
	}
}
