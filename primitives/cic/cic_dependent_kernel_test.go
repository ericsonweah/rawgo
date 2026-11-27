package cic

import "testing"

func TestVerifyDependentGovernanceProof(t *testing.T) {
	okRep, err := VerifyDependentGovernanceProof(DependentGovernanceSpec{
		CertificateLabel: "prod-quorum-pcc",
		Preset:           "certified_dependent_quorum_witness",
	})
	if err != nil {
		t.Fatalf("certified_dependent_quorum_witness failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_DEPENDENT_PROOF_TERM" || !okRep.GatePassed || !okRep.BidirectionalTypeValid || !okRep.StrictPositivityValid {
		t.Fatalf("expected CERTIFIED_DEPENDENT_PROOF_TERM, got %+v", okRep)
	}

	forgedRep, err := VerifyDependentGovernanceProof(DependentGovernanceSpec{
		CertificateLabel: "forged-self-approval",
		Preset:           "ill_typed_self_approval_forgery",
	})
	if err != nil {
		t.Fatalf("ill_typed_self_approval_forgery failed: %v", err)
	}
	if forgedRep.Verdict != "REJECTED_DEPENDENT_TYPE_MISMATCH" || forgedRep.GatePassed || forgedRep.BidirectionalTypeValid || forgedRep.RejectionDiagnostic == "" {
		t.Fatalf("expected REJECTED_DEPENDENT_TYPE_MISMATCH, got %+v", forgedRep)
	}

	paradoxRep, err := VerifyDependentGovernanceProof(DependentGovernanceSpec{
		CertificateLabel: "russell-loop-policy",
		Preset:           "non_positive_impredicative_paradox",
	})
	if err != nil {
		t.Fatalf("non_positive_impredicative_paradox failed: %v", err)
	}
	if paradoxRep.Verdict != "REJECTED_NON_POSITIVE_PARADOX" || paradoxRep.StrictPositivityValid || paradoxRep.GatePassed {
		t.Fatalf("expected REJECTED_NON_POSITIVE_PARADOX, got %+v", paradoxRep)
	}
}
