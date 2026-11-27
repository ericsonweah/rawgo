package linearlogic_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/linearlogic"
)

func TestGirardProofNetDanosRegnierVerifier(t *testing.T) {
	okRep, err := linearlogic.VerifyLinearResourceProofNet(linearlogic.LinearLogicSpec{
		PolicyName:     "prod-rotation-proofnet",
		Preset:         "certified_linear_rotation_handoff",
		StrictLinear1X: true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_DANOS_REGNIER_PROOF_NET" || !okRep.GatePassed || !okRep.AllSwitchingsAcyclic || !okRep.AllSwitchingsConnected || okRep.SwitchingsEvaluated != 4 {
		t.Fatalf("expected CERTIFIED_DANOS_REGNIER_PROOF_NET with 4 valid switchings, got %+v", okRep)
	}

	dblRep, err := linearlogic.VerifyLinearResourceProofNet(linearlogic.LinearLogicSpec{
		PolicyName: "double-spend-token-drill",
		Preset:     "illegal_contraction_double_spend_token",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dblRep.Verdict != "BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE" || dblRep.GatePassed || dblRep.AllSwitchingsAcyclic {
		t.Fatalf("expected BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE, got %+v", dblRep)
	}

	leakRep, err := linearlogic.VerifyLinearResourceProofNet(linearlogic.LinearLogicSpec{
		PolicyName: "weakening-leak-drill",
		Preset:     "unconsumed_ephemeral_key_weakening_leak",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if leakRep.Verdict != "BLOCKED_UNCONSUMED_LINEAR_RESOURCE_LEAK" || leakRep.GatePassed || leakRep.AllSwitchingsConnected {
		t.Fatalf("expected BLOCKED_UNCONSUMED_LINEAR_RESOURCE_LEAK, got %+v", leakRep)
	}
}
