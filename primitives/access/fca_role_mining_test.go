package access

import "testing"

func TestMineRBACRoleConceptsInAccess(t *testing.T) {
	users := []string{"u1", "u2", "u3"}
	perms := []string{"read", "write", "admin"}
	matrix := [][]bool{
		{true, false, false},
		{true, true, false},
		{true, true, true},
	}
	roles := MineRBACRoleConcepts(users, perms, matrix)
	if len(roles) != 3 {
		t.Fatalf("expected 3 nested closed role concepts, got %d (%+v)", len(roles), roles)
	}
	if len(roles[0].Members) != 3 || len(roles[2].Permissions) != 3 {
		t.Fatalf("unexpected FCA role hierarchy: %+v", roles)
	}
}
