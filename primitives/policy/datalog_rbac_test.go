package policy

import "testing"

func TestDatalogRBACReasonerInPolicy(t *testing.T) {
	rbac := NewDatalogRBACReasoner()
	rbac.GrantPermission("viewer", "metrics:read")
	rbac.GrantPermission("operator", "deployments:restart")
	rbac.GrantPermission("sre-lead", "cluster:drain")

	rbac.InheritRole("operator", "viewer")
	rbac.InheritRole("sre-lead", "operator")

	rbac.AssignRole("alice", "sre-lead")
	rbac.AssignRole("bob", "sre-lead")
	rbac.RevokeUser("bob")

	alicePerms := rbac.EffectivePermissions("alice")
	if len(alicePerms) != 3 {
		t.Fatalf("expected 3 transitive permissions for alice, got %v", alicePerms)
	}
	if bobPerms := rbac.EffectivePermissions("bob"); len(bobPerms) != 0 {
		t.Fatalf("expected 0 permissions for revoked user bob, got %v", bobPerms)
	}
}
