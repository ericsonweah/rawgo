package hinfinity_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/hinfinity"
)

func TestHInfinityMinimaxGAREController(t *testing.T) {
	okRep, err := hinfinity.SynthesizeHostHInfinityController(hinfinity.HostHInfinitySpec{
		SynthesizerName: "prod-hinf-shield",
		Preset:          "sub_gamma_minimax_burst_shield",
		GammaBudget:     1.35,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_HINF_MINIMAX_ATTENUATED" || !okRep.GateAllowed || !okRep.GAREStabilizingVerified || !okRep.ClosedLoopHurwitzStable || okRep.PeakTransferGainHInf > okRep.OptimalGammaStar+1e-3 {
		t.Fatalf("expected CERTIFIED_HINF_MINIMAX_ATTENUATED, got %+v", okRep)
	}

	breachRep, err := hinfinity.SynthesizeHostHInfinityController(hinfinity.HostHInfinitySpec{
		SynthesizerName: "resonance-breach-drill",
		Preset:          "destabilizing_adversarial_resonance_breach",
		GammaBudget:     1.35,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if breachRep.Verdict != "UNSTABLE_GARE_BREAKDOWN_EXCEEDED" || breachRep.GateAllowed {
		t.Fatalf("expected UNSTABLE_GARE_BREAKDOWN_EXCEEDED, got %+v", breachRep)
	}
}
