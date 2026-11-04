package access

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestReBAC_ResourceParentHierarchyAndGroupMembership(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: true,
	})

	// Configure relation schema:
	// - "folder": viewer -> ["folder.read", "document.read"], editor -> ["folder.*", "document.*"]
	// - "document": viewer -> ["document.read"], editor -> ["document.*"], parent relation "parent"
	if err := eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "folder",
			RelationPermissions: map[string][]string{
				"viewer": {"folder.read", "document.read"},
				"editor": {"folder.*", "document.*"},
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "document",
			RelationPermissions: map[string][]string{
				"viewer": {"document.read"},
				"editor": {"document.*"},
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}

		// Hierarchy: folder:root <- parent folder:eng <- parent document:design-spec
		if err := tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "folder",
			ResourceID:   "eng",
			Relation:     "parent",
			SubjectType:  "folder",
			SubjectID:    "root",
		}); err != nil {
			return err
		}
		if err := tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "document",
			ResourceID:   "design-spec",
			Relation:     "parent",
			SubjectType:  "folder",
			SubjectID:    "eng",
		}); err != nil {
			return err
		}

		// Group membership: user "usr_diana" is a member of group "eng-leads",
		// and group "eng-leads" is an "editor" of "folder:root".
		if err := tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "group",
			ResourceID:   "eng-leads",
			Relation:     "member",
			SubjectType:  "user",
			SubjectID:    "usr_diana",
		}); err != nil {
			return err
		}
		if err := tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "folder",
			ResourceID:   "root",
			Relation:     "editor",
			SubjectType:  "group",
			SubjectID:    "eng-leads",
		}); err != nil {
			return err
		}

		// User "usr_evan" is a direct "viewer" on "folder:eng".
		return tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "folder",
			ResourceID:   "eng",
			Relation:     "viewer",
			SubjectType:  "user",
			SubjectID:    "usr_evan",
		})
	}); err != nil {
		t.Fatalf("Transact failed: %v", err)
	}

	diana := Subject{ID: "usr_diana", TenantID: "acme"}
	evan := Subject{ID: "usr_evan", TenantID: "acme"}
	doc := Resource{Type: "document", ID: "design-spec", TenantID: "acme"}

	// Diana inherits editor from group:eng-leads -> folder:root -> folder:eng -> document:design-spec
	decRead := eng.Evaluate(ctx, Request{Subject: diana, Action: "document.read", Resource: doc})
	if !decRead.Allowed || decRead.Reason != ReasonAllowedByReBAC {
		t.Fatalf("expected Diana allowed by ReBAC for read, got dec=%+v", decRead)
	}
	decWrite := eng.Evaluate(ctx, Request{Subject: diana, Action: "document.write", Resource: doc})
	if !decWrite.Allowed || decWrite.Reason != ReasonAllowedByReBAC {
		t.Fatalf("expected Diana allowed by ReBAC for write, got dec=%+v", decWrite)
	}

	// Evan is viewer on folder:eng -> can read document:design-spec, cannot write
	evanRead := eng.Evaluate(ctx, Request{Subject: evan, Action: "document.read", Resource: doc})
	if !evanRead.Allowed || evanRead.Reason != ReasonAllowedByReBAC {
		t.Fatalf("expected Evan allowed by ReBAC for read, got dec=%+v", evanRead)
	}
	evanWrite := eng.Evaluate(ctx, Request{Subject: evan, Action: "document.write", Resource: doc})
	if evanWrite.Allowed || !errors.Is(evanWrite.Err, ErrAccessDenied) {
		t.Fatalf("expected Evan denied write, got dec=%+v", evanWrite)
	}

	// Remove Diana from group:eng-leads -> immediate revocation on document.write
	if err := eng.DeleteTuple(ctx, RelationshipTuple{
		TenantID:     "acme",
		ResourceType: "group",
		ResourceID:   "eng-leads",
		Relation:     "member",
		SubjectType:  "user",
		SubjectID:    "usr_diana",
	}); err != nil {
		t.Fatalf("DeleteTuple failed: %v", err)
	}
	decAfterRevoke := eng.Evaluate(ctx, Request{Subject: diana, Action: "document.write", Resource: doc})
	if decAfterRevoke.Allowed || !errors.Is(decAfterRevoke.Err, ErrAccessDenied) {
		t.Fatalf("expected Diana denied after group removal, got dec=%+v", decAfterRevoke)
	}
}

func TestReBAC_CycleDetectionAndMaxTraversalLimit(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	eng := NewEngine(Config{
		Store:             store,
		MaxTraversalSteps: 3,
	})

	if err := eng.SetRelationSchema(ctx, "acme", RelationSchema{
		ResourceType: "folder",
		RelationPermissions: map[string][]string{
			"viewer": {"folder.read"},
		},
		ParentRelations: []string{"parent"},
	}); err != nil {
		t.Fatalf("SetRelationSchema failed: %v", err)
	}

	// f1 -> parent f2 -> parent f3
	_ = eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "folder", ResourceID: "f1", Relation: "parent", SubjectType: "folder", SubjectID: "f2",
	})
	_ = eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "folder", ResourceID: "f2", Relation: "parent", SubjectType: "folder", SubjectID: "f3",
	})

	// Attempting f3 -> parent f1 must fail with ErrCycleDetected
	err := eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "folder", ResourceID: "f3", Relation: "parent", SubjectType: "folder", SubjectID: "f1",
	})
	if !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on parent cycle, got %v", err)
	}

	// Build a chain deeper than MaxTraversalSteps=3 (chain of 6 folders)
	for i := 3; i < 8; i++ {
		if err := eng.WriteTuple(ctx, RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "folder",
			ResourceID:   fmt.Sprintf("f%d", i),
			Relation:     "parent",
			SubjectType:  "folder",
			SubjectID:    fmt.Sprintf("f%d", i+1),
		}); err != nil {
			t.Fatalf("WriteTuple f%d failed: %v", i, err)
		}
	}
	_ = eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "folder", ResourceID: "f8", Relation: "viewer", SubjectType: "user", SubjectID: "usr_deep",
	})

	dec := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "usr_deep", TenantID: "acme"},
		Action:   "folder.read",
		Resource: Resource{Type: "folder", ID: "f1", TenantID: "acme"},
	})
	if dec.Allowed || !errors.Is(dec.Err, ErrDepthExceeded) || dec.Reason != ReasonEvaluationError {
		t.Fatalf("expected ErrDepthExceeded, got dec=%+v", dec)
	}
}

func TestDelegation_ConstrainedGrantLiveDelegatorCheckAndRevocation(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	store := NewMemoryStore()

	eng := NewEngine(Config{
		Store:              store,
		MaxDelegationDepth: 2,
		Clock:              func() time.Time { return now },
	})

	// Define role "incident-commander" with "incident.resolve" and "incident.ack"
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "incident-commander",
		TenantID:    "acme",
		Permissions: []string{"incident.resolve", "incident.ack"},
	})
	// Assign to Alice in tenant "acme"
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-alice",
		TenantID:  "acme",
		SubjectID: "usr_alice",
		Role:      "incident-commander",
	})

	bob := Subject{ID: "usr_bob", TenantID: "acme"}
	charlie := Subject{ID: "usr_charlie", TenantID: "acme"}
	inc42 := Resource{Type: "incident", ID: "inc_42", TenantID: "acme"}
	inc99 := Resource{Type: "incident", ID: "inc_99", TenantID: "acme"}

	// 1. Bob cannot delegate what Bob does not have
	err := eng.Delegate(ctx, DelegationGrant{
		ID:           "del_unauthorized",
		TenantID:     "acme",
		DelegatorID:  "usr_bob",
		DelegateeID:  "usr_charlie",
		ResourceType: "incident",
		ResourceID:   "inc_42",
		Permissions:  []string{"incident.resolve"},
		ExpiresAt:    now.Add(1 * time.Hour),
	})
	if !errors.Is(err, ErrDelegationInvalid) {
		t.Fatalf("expected ErrDelegationInvalid when unauthorized user delegates, got %v", err)
	}

	// 2. Alice cannot delegate wildcard '*'
	err = eng.Delegate(ctx, DelegationGrant{
		ID:           "del_wildcard",
		TenantID:     "acme",
		DelegatorID:  "usr_alice",
		DelegateeID:  "usr_bob",
		ResourceType: "incident",
		ResourceID:   "inc_42",
		Permissions:  []string{"*"},
		ExpiresAt:    now.Add(1 * time.Hour),
	})
	if !errors.Is(err, ErrDelegationInvalid) {
		t.Fatalf("expected ErrDelegationInvalid on wildcard '*' delegation, got %v", err)
	}

	// 3. Alice delegates "incident.resolve" on SPECIFIC resource "inc_42" to Bob for 30 minutes
	err = eng.Delegate(ctx, DelegationGrant{
		ID:           "del_alice_bob_42",
		TenantID:     "acme",
		DelegatorID:  "usr_alice",
		DelegateeID:  "usr_bob",
		ResourceType: "incident",
		ResourceID:   "inc_42",
		Permissions:  []string{"incident.resolve"},
		Depth:        1,
		MaxDepth:     1,
		CreatedAt:    now,
		ExpiresAt:    now.Add(30 * time.Minute),
	})
	if err != nil {
		t.Fatalf("valid Delegate failed: %v", err)
	}

	// Bob can now resolve inc_42
	decBob42 := eng.Evaluate(ctx, Request{
		Subject:  bob,
		Action:   "incident.resolve",
		Resource: inc42,
	})
	if !decBob42.Allowed || decBob42.Reason != ReasonAllowedByDelegation {
		t.Fatalf("expected Bob allowed via delegation on inc_42, got dec=%+v", decBob42)
	}

	// Bob CANNOT resolve inc_99 (delegation was constrained to inc_42)
	decBob99 := eng.Evaluate(ctx, Request{
		Subject:  bob,
		Action:   "incident.resolve",
		Resource: inc99,
	})
	if decBob99.Allowed || !errors.Is(decBob99.Err, ErrAccessDenied) {
		t.Fatalf("expected Bob denied on inc_99, got dec=%+v", decBob99)
	}

	// 4. Bob tries to sub-delegate to Charlie with Depth=2 exceeding MaxDepth=1
	err = eng.Transact(ctx, func(tx *MutationTx) error {
		return tx.AddDelegation(DelegationGrant{
			ID:           "del_bob_charlie_42",
			TenantID:     "acme",
			DelegatorID:  "usr_bob",
			DelegateeID:  "usr_charlie",
			ResourceType: "incident",
			ResourceID:   "inc_42",
			Permissions:  []string{"incident.resolve"},
			Depth:        2,
			MaxDepth:     1,
			ExpiresAt:    now.Add(15 * time.Minute),
		})
	})
	if !errors.Is(err, ErrDepthExceeded) {
		t.Fatalf("expected ErrDepthExceeded when delegation depth exceeds MaxDepth, got %v", err)
	}
	decCharlie := eng.Evaluate(ctx, Request{
		Subject:  charlie,
		Action:   "incident.resolve",
		Resource: inc42,
	})
	if decCharlie.Allowed {
		t.Fatalf("expected Charlie denied, got dec=%+v", decCharlie)
	}

	// 5. If Alice loses her "incident-commander" role, Bob's delegated access must immediately fail even before expiration!
	if err := eng.RevokeRole(ctx, "acme", "usr_alice", "incident-commander", "*"); err != nil {
		t.Fatalf("RevokeRole failed: %v", err)
	}
	decBobAfterAliceRevoked := eng.Evaluate(ctx, Request{
		Subject:  bob,
		Action:   "incident.resolve",
		Resource: inc42,
	})
	if decBobAfterAliceRevoked.Allowed || !errors.Is(decBobAfterAliceRevoked.Err, ErrAccessDenied) {
		t.Fatalf("expected Bob denied when delegator Alice loses underlying permission, got dec=%+v", decBobAfterAliceRevoked)
	}

	// Restore Alice's role, then advance clock past expiration
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-alice-2",
		TenantID:  "acme",
		SubjectID: "usr_alice",
		Role:      "incident-commander",
	})
	now = now.Add(31 * time.Minute)
	decBobExpired := eng.Evaluate(ctx, Request{
		Subject:  bob,
		Action:   "incident.resolve",
		Resource: inc42,
	})
	if decBobExpired.Allowed || !errors.Is(decBobExpired.Err, ErrAccessDenied) {
		t.Fatalf("expected Bob denied after delegation expiration, got dec=%+v", decBobExpired)
	}
}

func TestMemoryStore_TransactionalRollbackOnError(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	_, _ = store.Update(ctx, func(tx *MutationTx) error {
		return tx.DefineRole(RoleDefinition{
			Name:        "viewer",
			TenantID:    "acme",
			Permissions: []string{"doc.read"},
		})
	})
	epochBefore, _ := store.Epoch(ctx)

	// Run a transaction that adds a role and then introduces a cycle error
	_, err := store.Update(ctx, func(tx *MutationTx) error {
		if err := tx.DefineRole(RoleDefinition{
			Name:        "editor",
			TenantID:    "acme",
			Permissions: []string{"doc.write"},
			Parents:     []string{"viewer"},
		}); err != nil {
			return err
		}
		// Now attempt to make viewer inherit from editor (cycle!)
		return tx.DefineRole(RoleDefinition{
			Name:        "viewer",
			TenantID:    "acme",
			Permissions: []string{"doc.read"},
			Parents:     []string{"editor"},
		})
	})
	if !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected from transaction, got %v", err)
	}

	// Verify "editor" was NOT committed and Epoch did not change
	epochAfter, _ := store.Epoch(ctx)
	if epochAfter != epochBefore {
		t.Fatalf("expected epoch unchanged (%d) after failed transaction, got %d", epochBefore, epochAfter)
	}
	snap, _, _ := store.Snapshot(ctx, "acme")
	if _, exists := snap.Roles["editor"]; exists {
		t.Fatalf("expected rolled-back role 'editor' not to exist in store")
	}
}

func TestConcurrency_ParallelEvaluationAndLiveMutations(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	eng := NewEngine(Config{
		Store:           store,
		EnableCache:     true,
		CacheTTL:        5 * time.Second,
		CacheMaxEntries: 1024,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "reader",
		TenantID:    "acme",
		Permissions: []string{"item.read"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-conc",
		TenantID:  "acme",
		SubjectID: "usr_concurrent",
		Role:      "reader",
	})

	var wg sync.WaitGroup
	// 8 reader goroutines continuously evaluating permissions
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for j := 0; j < 250; j++ {
				req := Request{
					Subject:  Subject{ID: "usr_concurrent", TenantID: "acme"},
					Action:   "item.read",
					Resource: Resource{Type: "item", ID: fmt.Sprintf("item_%d", j%16), TenantID: "acme"},
				}
				dec := eng.Evaluate(ctx, req)
				if dec.Reason == "" {
					t.Errorf("worker %d got empty reason", workerID)
					return
				}
			}
		}(i)
	}

	// 2 writer goroutines toggling explicit deny grants
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(writerID int) {
			defer wg.Done()
			grantID := fmt.Sprintf("temp_deny_%d", writerID)
			for j := 0; j < 60; j++ {
				_ = eng.GrantPermission(ctx, PermissionGrant{
					ID:         grantID,
					TenantID:   "acme",
					SubjectID:  "usr_concurrent",
					Permission: "item.read",
					Effect:     EffectDeny,
				})
				_ = eng.RevokePermission(ctx, "acme", "usr_concurrent", grantID)
			}
		}(w)
	}

	wg.Wait()
}
