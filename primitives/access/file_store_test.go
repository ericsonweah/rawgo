package access_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/access"
)

func TestFileStoreDurabilityTenantIsolationAndTeardown(t *testing.T) {
	ctx := context.Background()
	policyPath := filepath.Join(t.TempDir(), "access_policy.json")

	st1, err := access.OpenFileStore(policyPath)
	if err != nil {
		t.Fatalf("OpenFileStore st1: %v", err)
	}
	eng1 := access.NewEngine(access.Config{Store: st1})
	if err := eng1.DefineRole(ctx, access.RoleDefinition{
		TenantID:    "tenant-alpha",
		Name:        "deployer",
		Permissions: []string{"env:deploy", "env:read"},
	}); err != nil {
		t.Fatalf("DefineRole: %v", err)
	}
	if err := eng1.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra-1",
		TenantID:  "tenant-alpha",
		SubjectID: "user-alice",
		Role:      "deployer",
	}); err != nil {
		t.Fatalf("AssignRole: %v", err)
	}

	// Reopen from disk and evaluate via Engine
	st2, err := access.OpenFileStore(policyPath)
	if err != nil {
		t.Fatalf("OpenFileStore st2: %v", err)
	}
	eng2 := access.NewEngine(access.Config{Store: st2})

	decAllow := eng2.Evaluate(ctx, access.Request{
		Subject:  access.Subject{ID: "user-alice", TenantID: "tenant-alpha"},
		Action:   "env:deploy",
		Resource: access.Resource{Type: "environment", ID: "prod", TenantID: "tenant-alpha"},
	})
	if !decAllow.Allowed {
		t.Fatalf("expected user-alice allowed in tenant-alpha after restart, got %+v", decAllow)
	}

	// Cross-tenant check must be denied
	decCross := eng2.Evaluate(ctx, access.Request{
		Subject:  access.Subject{ID: "user-alice", TenantID: "tenant-alpha"},
		Action:   "env:deploy",
		Resource: access.Resource{Type: "environment", ID: "prod", TenantID: "tenant-beta"},
	})
	if decCross.Allowed {
		t.Fatalf("SECURITY FAILURE: cross-tenant authorization allowed")
	}

	// Teardown tenant-alpha and verify immediate denial across restart
	if _, err := st2.DeleteTenant(ctx, "tenant-alpha"); err != nil {
		t.Fatalf("DeleteTenant: %v", err)
	}
	st3, err := access.OpenFileStore(policyPath)
	if err != nil {
		t.Fatalf("OpenFileStore st3: %v", err)
	}
	eng3 := access.NewEngine(access.Config{Store: st3})
	if eng3.Evaluate(ctx, access.Request{
		Subject:  access.Subject{ID: "user-alice", TenantID: "tenant-alpha"},
		Action:   "env:deploy",
		Resource: access.Resource{Type: "environment", ID: "prod", TenantID: "tenant-alpha"},
	}).Allowed {
		t.Fatalf("expected tenant-alpha permissions purged after DeleteTenant")
	}
}
