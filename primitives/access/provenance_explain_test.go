package access

import "testing"

func TestExplainAccessDecisionProvenanceInAccess(t *testing.T) {
	bindings := []AccessFactBinding{
		{Subject: "alice", Role: "eng", Permission: "prod:write", RoleToken: "t_role_eng", PermToken: "t_perm_eng"},
		{Subject: "alice", Role: "oncall", Permission: "prod:write", RoleToken: "t_role_oncall", PermToken: "t_perm_oncall"},
	}

	exp := ExplainAccessDecisionProvenance("alice", "prod:write", bindings, []string{"t_role_eng"})
	if !exp.Granted || !exp.SurvivesAfterRevoke {
		t.Fatalf("expected access granted and surviving after single role revocation: %+v", exp)
	}
	if exp.HowPolynomial != "t_perm_eng*t_role_eng + t_perm_oncall*t_role_oncall" {
		t.Fatalf("unexpected HowPolynomial: %s", exp.HowPolynomial)
	}
	if exp.PostRevokePolynomial != "t_perm_oncall*t_role_oncall" {
		t.Fatalf("unexpected PostRevokePolynomial: %s", exp.PostRevokePolynomial)
	}
}
