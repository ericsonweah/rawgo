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

func TestZanzibarTupleGraphUsersetRewritesUnionIntersectionExclusionTupleToUsersetCheckExpandAndLookup(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: true,
	})

	editRule, err := ParseRewriteExpression("owner | (editor & nda_signed) - suspended")
	if err != nil {
		t.Fatalf("ParseRewriteExpression(edit) failed: %v", err)
	}
	viewRule, err := ParseRewriteExpression("(this | owner | edit | parent->viewer) - blocked")
	if err != nil {
		t.Fatalf("ParseRewriteExpression(view) failed: %v", err)
	}
	folderViewerRule, err := ParseRewriteExpression("this | editor | parent->viewer")
	if err != nil {
		t.Fatalf("ParseRewriteExpression(folder viewer) failed: %v", err)
	}

	if err := eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "folder",
			Relations: map[string]RewriteRule{
				"editor": This(),
				"viewer": folderViewerRule,
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "doc",
			Relations: map[string]RewriteRule{
				"owner":      This(),
				"editor":     This(),
				"nda_signed": This(),
				"suspended":  This(),
				"blocked":    This(),
			},
			ComputedPermissions: map[string]RewriteRule{
				"edit": editRule,
				"view": viewRule,
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}

		tuples := []string{
			// Multi-hop userset chain: user:bob -> team:core#lead -> group:platform#member -> folder:eng#viewer
			"team:core#lead@user:bob",
			"group:platform#member@team:core#lead",
			"folder:eng#viewer@group:platform#member",
			// Document hierarchy: doc:spec#parent@folder:eng, doc:roadmap#parent@folder:eng
			"doc:spec#parent@folder:eng",
			"doc:roadmap#parent@folder:eng",
			// Direct ownership & editor relations
			"doc:spec#owner@user:alice",
			"doc:roadmap#owner@user:alice",
			"doc:secret#owner@user:alice",
			"doc:spec#editor@user:carol",
		}
		for _, ts := range tuples {
			if err := tx.WriteTupleString("acme", ts); err != nil {
				return fmt.Errorf("WriteTupleString(%q): %w", ts, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Transact setup failed: %v", err)
	}

	// Verify canonical TupleString round-trip
	parsedUserset, err := ParseTupleString("acme", "folder:eng#viewer@group:platform#member")
	if err != nil {
		t.Fatalf("ParseTupleString failed: %v", err)
	}
	if parsedUserset.TupleString() != "folder:eng#viewer@group:platform#member" || parsedUserset.SubjectRelation != "member" {
		t.Fatalf("unexpected TupleString round-trip: %+v (%s)", parsedUserset, parsedUserset.TupleString())
	}

	// 1. Alice (owner) can edit and view doc:spec
	aliceEdit, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "edit",
		SubjectID:    "alice",
	})
	if err != nil || !aliceEdit.Allowed || len(aliceEdit.ResolutionPath) == 0 || aliceEdit.Zookie == "" {
		t.Fatalf("expected alice allowed to edit doc:spec, got %+v (err=%v)", aliceEdit, err)
	}

	// 2. Bob has view on doc:spec via multi-hop userset + parent->viewer TupleToUserset, but NOT edit
	bobView, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "view",
		SubjectID:    "bob",
		MinZookie:    aliceEdit.Zookie,
	})
	if err != nil || !bobView.Allowed {
		t.Fatalf("expected bob allowed to view doc:spec via parent->viewer + userset chain, got %+v (err=%v)", bobView, err)
	}
	bobEdit, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "edit",
		SubjectID:    "bob",
	})
	if err != nil || bobEdit.Allowed {
		t.Fatalf("expected bob denied edit on doc:spec, got %+v (err=%v)", bobEdit, err)
	}

	// 3. Carol is editor on doc:spec, but has NOT signed NDA -> Intersection (editor & nda_signed) denies edit & view
	carolEditBeforeNDA, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "edit",
		SubjectID:    "carol",
	})
	if err != nil || carolEditBeforeNDA.Allowed {
		t.Fatalf("expected carol denied edit before nda_signed, got %+v (err=%v)", carolEditBeforeNDA, err)
	}

	// Grant doc:spec#nda_signed@user:carol -> Intersection now succeeds!
	if err := eng.WriteTupleString(ctx, "acme", "doc:spec#nda_signed@user:carol"); err != nil {
		t.Fatalf("WriteTupleString nda_signed failed: %v", err)
	}
	carolEditAfterNDA, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "edit",
		SubjectID:    "carol",
	})
	if err != nil || !carolEditAfterNDA.Allowed {
		t.Fatalf("expected carol allowed edit after nda_signed, got %+v (err=%v)", carolEditAfterNDA, err)
	}
	carolViewAfterNDA, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "view",
		SubjectID:    "carol",
	})
	if err != nil || !carolViewAfterNDA.Allowed {
		t.Fatalf("expected carol allowed view after nda_signed, got %+v (err=%v)", carolViewAfterNDA, err)
	}

	// 4. LookupResources & LookupSubjects before exclusions
	bobResources, err := eng.LookupResources(ctx, LookupResourcesRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		Relation:     "view",
		SubjectID:    "bob",
	})
	if err != nil || len(bobResources.ResourceIDs) != 2 || bobResources.ResourceIDs[0] != "roadmap" || bobResources.ResourceIDs[1] != "spec" {
		t.Fatalf("expected bob LookupResources=[roadmap spec], got %+v (err=%v)", bobResources, err)
	}

	specViewers, err := eng.LookupSubjects(ctx, LookupSubjectsRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "view",
		SubjectType:  "user",
	})
	if err != nil || len(specViewers.SubjectIDs) != 3 {
		t.Fatalf("expected 3 viewers [alice bob carol] on doc:spec, got %+v (err=%v)", specViewers, err)
	}

	// 5. Exclusion (- blocked and - suspended)
	if err := eng.WriteTupleString(ctx, "acme", "doc:spec#blocked@user:bob"); err != nil {
		t.Fatalf("WriteTupleString blocked failed: %v", err)
	}
	bobViewBlocked, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "view",
		SubjectID:    "bob",
	})
	if err != nil || bobViewBlocked.Allowed {
		t.Fatalf("expected bob denied view on doc:spec after exclusion blocked, got %+v (err=%v)", bobViewBlocked, err)
	}
	// Bob can still view doc:roadmap
	bobResourcesAfterBlock, err := eng.LookupResources(ctx, LookupResourcesRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		Relation:     "view",
		SubjectID:    "bob",
	})
	if err != nil || len(bobResourcesAfterBlock.ResourceIDs) != 1 || bobResourcesAfterBlock.ResourceIDs[0] != "roadmap" {
		t.Fatalf("expected bob LookupResources=[roadmap] after block on spec, got %+v (err=%v)", bobResourcesAfterBlock, err)
	}

	// Suspend Carol on doc:spec -> edit & view denied
	if err := eng.WriteTupleString(ctx, "acme", "doc:spec#suspended@user:carol"); err != nil {
		t.Fatalf("WriteTupleString suspended failed: %v", err)
	}
	carolEditSuspended, err := eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "edit",
		SubjectID:    "carol",
	})
	if err != nil || carolEditSuspended.Allowed {
		t.Fatalf("expected carol denied edit when suspended, got %+v (err=%v)", carolEditSuspended, err)
	}

	// 6. Expand userset tree
	tree, err := eng.Expand(ctx, "acme", "doc", "spec", "view")
	if err != nil || tree == nil || tree.Type != string(RewriteExclusion) || len(tree.Children) != 2 {
		t.Fatalf("expected exclusion root in Expand(doc:spec#view), got %+v (err=%v)", tree, err)
	}

	// 7. Engine.Evaluate integration with Zanzibar computed permissions
	decAlice := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "alice", TenantID: "acme"},
		Action:   "view",
		Resource: Resource{Type: "doc", ID: "spec", TenantID: "acme"},
	})
	if !decAlice.Allowed || decAlice.Reason != ReasonAllowedByReBAC {
		t.Fatalf("expected Engine.Evaluate allowed for alice via Zanzibar computed permission, got %+v", decAlice)
	}
	decBobBlocked := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "bob", TenantID: "acme"},
		Action:   "view",
		Resource: Resource{Type: "doc", ID: "spec", TenantID: "acme"},
	})
	if decBobBlocked.Allowed {
		t.Fatalf("expected Engine.Evaluate denied for blocked bob, got %+v", decBobBlocked)
	}

	// 8. Zookie validation on future epoch or tenant mismatch
	_, err = eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "view",
		SubjectID:    "alice",
		MinZookie:    FormatZookie("acme", 999999),
	})
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("expected ErrStoreUnavailable on future MinZookie epoch, got %v", err)
	}
	_, err = eng.Check(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec",
		Relation:     "view",
		SubjectID:    "alice",
		MinZookie:    FormatZookie("other-tenant", 1),
	})
	if !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch on cross-tenant MinZookie, got %v", err)
	}
}
