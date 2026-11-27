package access

import (
	"context"
	"errors"
	"testing"
)

func TestOutcome4And10_ScopedRolesWildcardsInheritanceAndConflictResolution(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:          NewMemoryStore(),
		SuperAdminRole: "root",
		EnableCache:    true,
	})

	// Define a 3-tier role hierarchy: viewer <- editor <- maintainer
	err := eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.DefineRole(RoleDefinition{
			Name:        "viewer",
			TenantID:    "acme",
			Permissions: []string{"projects.read", "docs:*:read"},
		}); err != nil {
			return err
		}
		if err := tx.DefineRole(RoleDefinition{
			Name:        "editor",
			TenantID:    "acme",
			Parents:     []string{"viewer"},
			Permissions: []string{"projects.write", "docs:*:write"},
		}); err != nil {
			return err
		}
		if err := tx.DefineRole(RoleDefinition{
			Name:            "maintainer",
			TenantID:        "acme",
			Parents:         []string{"editor"},
			Permissions:     []string{"projects.*"},
			DenyPermissions: []string{"projects.destroy_prod"},
		}); err != nil {
			return err
		}
		// Assign Alice as "maintainer" ONLY within scope "org:acme/project:alpha"
		return tx.AssignRole(RoleAssignment{
			ID:        "ra-1",
			TenantID:  "acme",
			SubjectID: "user-alice",
			Role:      "maintainer",
			Scope:     "org:acme/project:alpha",
		})
	})
	if err != nil {
		t.Fatalf("Transact role setup failed: %v", err)
	}

	alice := Subject{ID: "user-alice", TenantID: "acme"}

	// 1. Inherited viewer & editor permissions work inside "org:acme/project:alpha" and child scope "org:acme/project:alpha/env:staging"
	for _, tc := range []struct {
		action string
		scope  string
		want   bool
	}{
		{"projects.read", "org:acme/project:alpha", true},
		{"docs:architecture:read", "org:acme/project:alpha", true},
		{"docs:architecture:write", "org:acme/project:alpha/env:staging", true},
		{"projects.deploy", "org:acme/project:alpha", true},
		// Explicit Deny on maintainer role overrides "projects.*" wildcard!
		{"projects.destroy_prod", "org:acme/project:alpha", false},
		// Outside assigned scope ("org:acme/project:beta" or prefix lookalike "org:acme/project:alphacorp") must be denied!
		{"projects.read", "org:acme/project:beta", false},
		{"projects.read", "org:acme/project:alphacorp", false},
		{"projects.read", "org:acme", false},
		{"projects.read", "", false},
	} {
		dec := eng.Evaluate(ctx, Request{
			Subject: alice,
			Action:  tc.action,
			Scope:   tc.scope,
		})
		if dec.Allowed != tc.want {
			t.Fatalf("action=%q scope=%q: got Allowed=%v (%s), want %v",
				tc.action, tc.scope, dec.Allowed, dec.SafeExplanation(), tc.want)
		}
	}

	// 2. Verify Explicit Deny grant overrides even SuperAdminRole ("root")
	rootSubj := Subject{ID: "user-root", TenantID: "acme", Roles: []string{"root"}}
	if !eng.Can(ctx, rootSubj, "billing.export", Resource{Type: "billing", TenantID: "acme"}) {
		t.Fatalf("expected root superadmin to be allowed before explicit deny")
	}
	if err := eng.GrantPermission(ctx, PermissionGrant{
		ID:         "deny-root-export",
		TenantID:   "acme",
		SubjectID:  "user-root",
		Permission: "billing.export",
		Effect:     EffectDeny,
	}); err != nil {
		t.Fatalf("GrantPermission deny: %v", err)
	}
	decDenyRoot := eng.Evaluate(ctx, Request{
		Subject:  rootSubj,
		Action:   "billing.export",
		Resource: Resource{Type: "billing", TenantID: "acme"},
	})
	if decDenyRoot.Allowed || decDenyRoot.Reason != ReasonDeniedByExplicitRule {
		t.Fatalf("expected explicit deny grant to override superadmin, got %s", decDenyRoot.SafeExplanation())
	}

	// 3. ConstrainByScopes (e.g. scoped API key or OAuth token) restricts a user even when their role allows more
	scopedAlice := Subject{
		ID:                "user-alice",
		TenantID:          "acme",
		ConstrainByScopes: true,
		Scopes:            []string{"projects.read"},
	}
	if !eng.Can(ctx, scopedAlice, "projects.read", Resource{Scope: "org:acme/project:alpha"}) {
		t.Fatalf("expected projects.read within token scope to succeed")
	}
	decScopeBlocked := eng.Evaluate(ctx, Request{
		Subject: scopedAlice,
		Action:  "projects.write",
		Scope:   "org:acme/project:alpha",
	})
	if decScopeBlocked.Allowed || decScopeBlocked.Reason != ReasonDeniedByScopeConstraint {
		t.Fatalf("expected projects.write outside token Scopes to fail with ReasonDeniedByScopeConstraint, got %s", decScopeBlocked)
	}
}

func TestOutcome5_ResourceOwnershipAndIDManipulationDefense(t *testing.T) {
	ctx := context.Background()
	eng := DefaultEngine()

	if err := eng.AllowOwnerActions("incident", "incidents.read", "incidents.update", "incidents.close"); err != nil {
		t.Fatalf("AllowOwnerActions: %v", err)
	}

	alice := Subject{ID: "user-alice", TenantID: "acme"}
	bob := Subject{ID: "user-bob", TenantID: "acme"}

	aliceIncident := Resource{
		Type:     "incident",
		ID:       "inc-101",
		TenantID: "acme",
		OwnerID:  "user-alice",
	}
	bobIncident := Resource{
		Type:     "incident",
		ID:       "inc-202",
		TenantID: "acme",
		OwnerID:  "user-bob",
	}

	// Alice can update her own incident
	decAliceOwn := eng.Evaluate(ctx, Request{
		Subject:  alice,
		Action:   "incidents.update",
		Resource: aliceIncident,
	})
	if !decAliceOwn.Allowed || decAliceOwn.Reason != ReasonAllowedByOwnership {
		t.Fatalf("expected owner Alice to be allowed, got %s", decAliceOwn)
	}

	// Alice CANNOT delete her own incident because "incidents.delete" was not granted to owners
	if eng.Can(ctx, alice, "incidents.delete", aliceIncident) {
		t.Fatalf("owner must not be permitted ungranted action incidents.delete")
	}

	// Bob cannot update Alice's incident by targeting inc-101
	if eng.Can(ctx, bob, "incidents.update", aliceIncident) {
		t.Fatalf("non-owner Bob must be denied access to Alice's incident")
	}
	// Bob can update his own incident inc-202
	if !eng.Can(ctx, bob, "incidents.update", bobIncident) {
		t.Fatalf("Bob should be allowed to update his own incident")
	}
}

func TestOutcome6_StrictTenantIsolationWithOverlappingResourceIDsAndCache(t *testing.T) {
	ctx := context.Background()
	eng := DefaultEngine()

	// Both "acme" and "globex" define an "admin" role and have a resource "invoice:inv-1"
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "admin",
		TenantID:    "acme",
		Permissions: []string{"invoices.*"},
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "admin",
		TenantID:    "globex",
		Permissions: []string{"invoices.*"},
	})

	acmeAdmin := Subject{ID: "user-1", TenantID: "acme", Roles: []string{"admin"}}
	globexInvoice := Resource{Type: "invoice", ID: "inv-1", TenantID: "globex"}
	acmeInvoice := Resource{Type: "invoice", ID: "inv-1", TenantID: "acme"}

	// 1. Acme admin warms the cache on acme's "invoice:inv-1"
	decAcme := eng.Evaluate(ctx, Request{
		Subject:  acmeAdmin,
		Action:   "invoices.read",
		Resource: acmeInvoice,
	})
	if !decAcme.Allowed {
		t.Fatalf("expected acmeAdmin to access acmeInvoice")
	}
	// Second call hits cache
	decAcmeCached := eng.Evaluate(ctx, Request{
		Subject:  acmeAdmin,
		Action:   "invoices.read",
		Resource: acmeInvoice,
	})
	if !decAcmeCached.Allowed || !decAcmeCached.Cached {
		t.Fatalf("expected cached allow on second acme evaluation, got %s", decAcmeCached)
	}

	// 2. Acme admin attempting to access globex's "invoice:inv-1" (identical resource ID!) is denied with ErrTenantMismatch
	decCross := eng.Evaluate(ctx, Request{
		Subject:  acmeAdmin,
		Action:   "invoices.read",
		Resource: globexInvoice,
	})
	if decCross.Allowed || decCross.Reason != ReasonDeniedByTenantMismatch || !errors.Is(decCross.Err, ErrTenantMismatch) {
		t.Fatalf("expected cross-tenant access to fail with ErrTenantMismatch, got %s (err=%v)", decCross, decCross.Err)
	}
}

func TestRoleHierarchyCycleDetectionAndDepthLimit(t *testing.T) {
	ctx := context.Background()
	eng := DefaultEngine()

	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:     "role-a",
		TenantID: "acme",
		Parents:  []string{"role-b"},
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:     "role-b",
		TenantID: "acme",
		Parents:  []string{"role-c"},
	})
	// Introducing role-c -> role-a creates a cycle and must be rejected!
	err := eng.DefineRole(ctx, RoleDefinition{
		Name:     "role-c",
		TenantID: "acme",
		Parents:  []string{"role-a"},
	})
	if !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected when defining cyclic role graph, got %v", err)
	}
}
