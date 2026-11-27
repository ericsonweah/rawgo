package datalog

import "testing"

func TestEvaluateDeductiveAuthzProvenance(t *testing.T) {
	allowRep, err := EvaluateDeductiveAuthzProvenance(DeductiveAuthzSpec{
		Preset: "transitive_jit_delegation_allow",
	})
	if err != nil {
		t.Fatalf("transitive_jit_delegation_allow: %v", err)
	}
	if !allowRep.Authorized || allowRep.Verdict != "ALLOW_PROVENANCE_CERTIFIED" ||
		len(allowRep.MinimalWitnessSets) != 2 || len(allowRep.MinimalRevocationCuts) == 0 {
		t.Fatalf("expected 2 independent witness sets and non-empty Berge minimal revocation cuts, got %+v", allowRep)
	}

	suspRep, err := EvaluateDeductiveAuthzProvenance(DeductiveAuthzSpec{
		Preset: "suspended_principal_stratified_deny",
	})
	if err != nil {
		t.Fatalf("suspended_principal_stratified_deny: %v", err)
	}
	if suspRep.Authorized || suspRep.Verdict != "DENY_STRATIFIED_NEGATION" || len(suspRep.BlockingNegationReasons) == 0 {
		t.Fatalf("expected DENY_STRATIFIED_NEGATION, got %+v", suspRep)
	}

	sodRep, err := EvaluateDeductiveAuthzProvenance(DeductiveAuthzSpec{
		Preset: "sod_toxic_combination_block",
	})
	if err != nil {
		t.Fatalf("sod_toxic_combination_block: %v", err)
	}
	if sodRep.Authorized || sodRep.Verdict != "DENY_SOD_CONFLICT" || len(sodRep.BlockingNegationReasons) == 0 {
		t.Fatalf("expected DENY_SOD_CONFLICT, got %+v", sodRep)
	}
}
