package access

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCaveatTypesOperatorsThreeValuedKleeneAndEngineEvaluate(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 16, 14, 30, 0, 0, time.UTC)

	eng := NewEngine(Config{
		Store: NewMemoryStore(),
		Clock: func() time.Time { return now },
	})

	// Register a comprehensive caveat exercising all 7 parameter types & all AST operators:
	// string, int64, float64, bool, timestamp, ip_cidr, string_slice
	// ==, !=, <, <=, >, >=, in, starts_with, ip_in_cidr, &&, ||, !
	err := eng.RegisterCaveat(CaveatDefinition{
		Name: "zero_trust_posture",
		ParamTypes: map[string]CaveatParamType{
			"client_ip":      CaveatParamIPCIDR,
			"allowed_cidr":   CaveatParamIPCIDR,
			"env_region":     CaveatParamString,
			"allowed_regions": CaveatParamStringSlice,
			"resource_path":  CaveatParamString,
			"path_prefix":    CaveatParamString,
			"clearance":      CaveatParamInt64,
			"min_clearance":  CaveatParamInt64,
			"risk_score":     CaveatParamFloat64,
			"max_risk":       CaveatParamFloat64,
			"mfa_verified":   CaveatParamBool,
			"now":            CaveatParamTimestamp,
			"expires_at":     CaveatParamTimestamp,
			"break_glass":    CaveatParamString,
		},
		Expression: `(ip_in_cidr(client_ip, allowed_cidr) && env_region in allowed_regions && starts_with(resource_path, path_prefix) && clearance >= min_clearance && clearance > 0 && risk_score <= max_risk && risk_score < 1.0 && mfa_verified == true && !(env_region == "embargoed") && now < expires_at && break_glass != "disabled")`,
	})
	if err != nil {
		t.Fatalf("RegisterCaveat(zero_trust_posture) failed: %v", err)
	}

	viewRule, err := ParseRewriteExpression("(viewer | backup_viewer) - suspended")
	if err != nil {
		t.Fatalf("ParseRewriteExpression: %v", err)
	}

	err = eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.RegisterCaveat(CaveatDefinition{
			Name:     "suspended_window",
			TenantID: "acme",
			ParamTypes: map[string]CaveatParamType{
				"freeze_active": CaveatParamBool,
			},
			Expression: `freeze_active == true`,
		}); err != nil {
			return err
		}

		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "secret_doc",
			Relations: map[string]RewriteRule{
				"viewer":        This(),
				"backup_viewer": This(),
				"suspended":     This(),
			},
			ComputedPermissions: map[string]RewriteRule{
				"read": viewRule,
			},
		}); err != nil {
			return err
		}

		return tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "secret_doc",
			ResourceID:   "vault-1",
			Relation:     "viewer",
			SubjectType:  "user",
			SubjectID:    "alice",
			CaveatName:   "zero_trust_posture",
			CaveatContext: map[string]any{
				"allowed_cidr":    "10.40.0.0/16",
				"allowed_regions": []string{"us-east", "eu-central"},
				"path_prefix":     "/prod/vault/",
				"min_clearance":   int64(3),
				"max_risk":        0.35,
				"expires_at":      now.Add(2 * time.Hour).Format(time.RFC3339),
			},
		})
	})
	if err != nil {
		t.Fatalf("Transact setup failed: %v", err)
	}

	// 1. Missing runtime attributes -> CaveatConditional with sorted MissingParams!
	condDec, err := eng.EvaluateCaveatedZanzibar(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "secret_doc",
		ResourceID:   "vault-1",
		Relation:     "read",
		SubjectID:    "alice",
		Context: map[string]any{
			"client_ip":  "10.40.12.9",
			"env_region": "us-east",
			// missing: resource_path, clearance, risk_score, mfa_verified, now, break_glass
		},
	})
	if err != nil {
		t.Fatalf("EvaluateCaveatedZanzibar conditional error: %v", err)
	}
	if condDec.Status != CaveatConditional || condDec.Allowed || !condDec.Conditional {
		t.Fatalf("expected CaveatConditional, got %+v", condDec)
	}
	for _, expectedMissing := range []string{"break_glass", "clearance", "mfa_verified", "now", "resource_path", "risk_score"} {
		if !slices.Contains(condDec.MissingParams, expectedMissing) {
			t.Fatalf("expected missing param %q in %v", expectedMissing, condDec.MissingParams)
		}
	}

	// Engine.Evaluate MUST fail closed when caveat is CaveatConditional!
	evalMissing := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "alice", TenantID: "acme"},
		Action:   "read",
		Resource: Resource{Type: "secret_doc", ID: "vault-1", TenantID: "acme"},
		Context: map[string]string{
			"client_ip":  "10.40.12.9",
			"env_region": "us-east",
		},
	})
	if evalMissing.Allowed {
		t.Fatalf("expected Engine.Evaluate to fail closed on CaveatConditional, got %+v", evalMissing)
	}

	// 2. Kleene short-circuit falsity: wrong IP (`192.168.1.5`) + missing other params -> CaveatFalse (no MissingParams!)
	falseShortCircuit, err := eng.EvaluateCaveatedZanzibar(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "secret_doc",
		ResourceID:   "vault-1",
		Relation:     "read",
		SubjectID:    "alice",
		Context: map[string]any{
			"client_ip": "192.168.1.5",
		},
	})
	if err != nil || falseShortCircuit.Status != CaveatFalse || len(falseShortCircuit.MissingParams) != 0 {
		t.Fatalf("expected Kleene short-circuit CaveatFalse with 0 missing params, got %+v (err=%v)", falseShortCircuit, err)
	}

	// 3. Security invariant: caller CANNOT override tuple-bound `allowed_cidr` via runtime Environment/Context!
	spoofDec := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "alice", TenantID: "acme"},
		Action:   "read",
		Resource: Resource{Type: "secret_doc", ID: "vault-1", TenantID: "acme"},
		Environment: map[string]any{
			"client_ip":     "203.0.113.7",
			"allowed_cidr":  "0.0.0.0/0", // attempted override of tuple's 10.40.0.0/16!
			"env_region":    "us-east",
			"resource_path": "/prod/vault/keys",
			"clearance":     int64(4),
			"risk_score":    0.10,
			"mfa_verified":  true,
			"break_glass":   "ready",
		},
	})
	if spoofDec.Allowed {
		t.Fatalf("expected tuple-bound CaveatContext to prevent caller parameter spoofing, got %+v", spoofDec)
	}

	// 4. Full valid runtime attributes via Request.Context (string coercion) + Request.Environment -> Allowed!
	validDec := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "alice", TenantID: "acme"},
		Action:   "read",
		Resource: Resource{Type: "secret_doc", ID: "vault-1", TenantID: "acme"},
		Context: map[string]string{
			"client_ip":     "10.40.8.42",
			"env_region":    "eu-central",
			"resource_path": "/prod/vault/keys",
			"clearance":     "5",
			"mfa_verified":  "true",
			"break_glass":   "ok",
		},
		Environment: map[string]any{
			"risk_score": 0.12,
		},
	})
	if !validDec.Allowed || validDec.Reason != ReasonAllowedByReBAC {
		t.Fatalf("expected Engine.Evaluate allowed when caveat is satisfied, got %+v", validDec)
	}

	// 5. Conditional Exclusion (`- suspended[suspended_window]`):
	// Add caveated exclusion tuple on `suspended`. When `freeze_active` is omitted, exclusion is conditional!
	if err := eng.WriteTuple(ctx, RelationshipTuple{
		TenantID:     "acme",
		ResourceType: "secret_doc",
		ResourceID:   "vault-1",
		Relation:     "suspended",
		SubjectType:  "user",
		SubjectID:    "alice",
		CaveatName:   "suspended_window",
	}); err != nil {
		t.Fatalf("WriteTuple(suspended) failed: %v", err)
	}
	// Add unconditional `backup_viewer` so base of `(viewer | backup_viewer)` is unconditionally CaveatTrue!
	_ = eng.WriteTupleString(ctx, "acme", "secret_doc:vault-1#backup_viewer@user:alice")

	exclCond, err := eng.EvaluateCaveatedZanzibar(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "secret_doc",
		ResourceID:   "vault-1",
		Relation:     "read",
		SubjectID:    "alice",
	})
	if err != nil || exclCond.Status != CaveatConditional || !slices.Equal(exclCond.MissingParams, []string{"freeze_active"}) {
		t.Fatalf("expected CaveatConditional([freeze_active]) from caveated exclusion, got %+v (err=%v)", exclCond, err)
	}

	// When freeze_active=true -> excluded -> CaveatFalse!
	exclActive, _ := eng.EvaluateCaveatedZanzibar(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "secret_doc",
		ResourceID:   "vault-1",
		Relation:     "read",
		SubjectID:    "alice",
		Context:      map[string]any{"freeze_active": true},
	})
	if exclActive.Status != CaveatFalse {
		t.Fatalf("expected CaveatFalse when freeze_active=true, got %+v", exclActive)
	}

	// When freeze_active=false -> not excluded -> CaveatTrue!
	exclInactive, _ := eng.EvaluateCaveatedZanzibar(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "secret_doc",
		ResourceID:   "vault-1",
		Relation:     "read",
		SubjectID:    "alice",
		Context:      map[string]any{"freeze_active": false},
	})
	if exclInactive.Status != CaveatTrue || !exclInactive.Allowed {
		t.Fatalf("expected CaveatTrue when freeze_active=false, got %+v", exclInactive)
	}

	// 6. Verify JSON & FileStore backward compatibility + round-trip
	rawJSON, err := json.Marshal(RelationshipTuple{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "d1",
		Relation:     "viewer",
		SubjectType:  "user",
		SubjectID:    "bob",
	})
	if err != nil {
		t.Fatalf("json.Marshal tuple: %v", err)
	}
	var decoded RelationshipTuple
	if err := json.Unmarshal(rawJSON, &decoded); err != nil || decoded.CaveatName != "" || decoded.CaveatContext != nil {
		t.Fatalf("backward-compatible JSON unmarshal failed: %+v (err=%v)", decoded, err)
	}

	tmpFile := filepath.Join(t.TempDir(), "access_v030.json")
	fs, err := OpenFileStore(tmpFile)
	if err != nil {
		t.Fatalf("OpenFileStore: %v", err)
	}
	fsEng := NewEngine(Config{Store: fs})
	if err := fsEng.RegisterCaveat(CaveatDefinition{
		Name:       "dept_match",
		TenantID:   "acme",
		ParamTypes: map[string]CaveatParamType{"dept": CaveatParamString},
		Expression: `dept == "security"`,
	}); err != nil {
		t.Fatalf("fsEng.RegisterCaveat: %v", err)
	}
	if err := fsEng.WriteTupleString(ctx, "acme", `doc:runbook#viewer@user:sara[dept_match]`); err != nil {
		t.Fatalf("fsEng.WriteTupleString: %v", err)
	}

	// Reload from disk in a fresh FileStore instance
	fs2, err := OpenFileStore(tmpFile)
	if err != nil {
		t.Fatalf("reopen FileStore: %v", err)
	}
	fsEng2 := NewEngine(Config{Store: fs2})
	reloadedCheck, err := fsEng2.EvaluateCaveatedZanzibar(ctx, CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "runbook",
		Relation:     "viewer",
		SubjectID:    "sara",
		Context:      map[string]any{"dept": "security"},
	})
	if err != nil || reloadedCheck.Status != CaveatTrue {
		t.Fatalf("expected reloaded FileStore caveated tuple to evaluate CaveatTrue, got %+v (err=%v)", reloadedCheck, err)
	}
}

func TestLookupResourcesAndLookupSubjectsAcrossRBACOwnershipReBACCaveatsAndPagination(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(Config{Store: NewMemoryStore()})

	if err := eng.AllowOwnerActions("doc", "view", "edit"); err != nil {
		t.Fatalf("AllowOwnerActions: %v", err)
	}
	if err := eng.RegisterCaveat(CaveatDefinition{
		Name: "ip_guard",
		ParamTypes: map[string]CaveatParamType{
			"client_ip": CaveatParamIPCIDR,
			"cidr":      CaveatParamIPCIDR,
		},
		Expression: `client_ip ip_in_cidr cidr`,
	}); err != nil {
		t.Fatalf("RegisterCaveat: %v", err)
	}

	viewRule, _ := ParseRewriteExpression("(this | owner | (editor & approved) | parent->viewer) - blocked")
	folderViewer, _ := ParseRewriteExpression("this | parent->viewer")

	err := eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "folder",
			Relations: map[string]RewriteRule{
				"viewer": folderViewer,
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "doc",
			Relations: map[string]RewriteRule{
				"owner":    This(),
				"editor":   This(),
				"approved": This(),
				"blocked":  This(),
			},
			ComputedPermissions: map[string]RewriteRule{
				"view": viewRule,
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}

		// Nested group: user:alice -> group:sub-eng -> group:eng -> folder:platform#viewer -> doc:d2, doc:d3
		for _, ts := range []string{
			"group:sub-eng#member@user:alice",
			"group:eng#member@group:sub-eng#member",
			"folder:platform#viewer@group:eng#member",
			"doc:d1#owner@user:alice",
			"doc:d2#parent@folder:platform",
			"doc:d3#parent@folder:platform",
			"doc:d3#blocked@user:alice", // Exclusion removes d3!
			// Intersection on d4: editor & approved
			"doc:d4#editor@user:alice",
			"doc:d4#approved@user:alice",
			// Incomplete intersection on d5 (missing approved)
			"doc:d5#editor@user:alice",
			// Unrelated doc d7
			"doc:d7#owner@user:mallory",
		} {
			if err := tx.WriteTupleString("acme", ts); err != nil {
				return err
			}
		}

		// Caveated tuple on d6: requires client_ip in 10.10.0.0/16
		if err := tx.WriteTuple(RelationshipTuple{
			TenantID:      "acme",
			ResourceType:  "doc",
			ResourceID:    "d6",
			Relation:      "view",
			SubjectType:   "user",
			SubjectID:     "alice",
			CaveatName:    "ip_guard",
			CaveatContext: map[string]any{"cidr": "10.10.0.0/16"},
		}); err != nil {
			return err
		}

		// Also add bob & mallory on d2 so we can test LookupSubjects with Exclusion & Caveats!
		_ = tx.WriteTupleString("acme", "doc:d2#owner@user:bob")
		_ = tx.WriteTupleString("acme", "doc:d2#owner@user:mallory")
		_ = tx.WriteTupleString("acme", "doc:d2#blocked@user:mallory")
		return tx.WriteTuple(RelationshipTuple{
			TenantID:      "acme",
			ResourceType:  "doc",
			ResourceID:    "d2",
			Relation:      "view",
			SubjectType:   "user",
			SubjectID:     "temp_contractor",
			CaveatName:    "ip_guard",
			CaveatContext: map[string]any{"cidr": "172.16.0.0/12"},
		})
	})
	if err != nil {
		t.Fatalf("Transact failed: %v", err)
	}

	alice := Subject{ID: "alice", TenantID: "acme"}

	// 1. LookupResources WITHOUT client_ip context, plus ownership on CandidateResources (`d0` owned by alice):
	// Expected unconditional: [d0, d1, d2, d4] (d3 excluded by blocked, d5 missing approved, d6 conditional!)
	pageNoIP, err := eng.LookupResources(ctx, LookupResourcesRequest{
		TenantID:           "acme",
		Subject:            alice,
		Action:             "view",
		ResourceType:       "doc",
		IncludeConditional: true,
		CandidateIDs:       []string{"d0", "d1", "d2", "d3", "d4", "d5", "d6", "d7"},
		CandidateResources: []Resource{
			{Type: "doc", ID: "d0", TenantID: "acme", OwnerID: "alice"},
		},
	})
	if err != nil {
		t.Fatalf("LookupResources(no IP) failed: %v", err)
	}
	wantUncond := []string{"d0", "d1", "d2", "d4"}
	if !slices.Equal(pageNoIP.ResourceIDs, wantUncond) {
		t.Fatalf("LookupResources(no IP) = %v, want %v", pageNoIP.ResourceIDs, wantUncond)
	}
	condD6, hasD6 := pageNoIP.ConditionalCaveats["d6"]
	if !hasD6 || condD6.CaveatName != "ip_guard" || !slices.Equal(condD6.MissingParams, []string{"client_ip"}) {
		t.Fatalf("expected ConditionalCaveats[d6] missing [client_ip], got %+v", pageNoIP.ConditionalCaveats)
	}

	// 2. LookupResources WITH matching client_ip="10.10.5.9" and Cursor Pagination (Limit=2)!
	// Full sorted list in store (without d0 transient resource): [d1, d2, d4, d6]
	p1, err := eng.LookupResources(ctx, LookupResourcesRequest{
		TenantID:     "acme",
		Subject:      alice,
		Action:       "view",
		ResourceType: "doc",
		Context:      map[string]any{"client_ip": "10.10.5.9"},
		Limit:        2,
	})
	if err != nil || !slices.Equal(p1.ResourceIDs, []string{"d1", "d2"}) || p1.NextCursor != "d2" {
		t.Fatalf("unexpected page 1: %+v (err=%v)", p1, err)
	}
	p2, err := eng.LookupResources(ctx, LookupResourcesRequest{
		TenantID:     "acme",
		Subject:      alice,
		Action:       "view",
		ResourceType: "doc",
		Context:      map[string]any{"client_ip": "10.10.5.9"},
		Limit:        2,
		Cursor:       p1.NextCursor,
	})
	if err != nil || !slices.Equal(p2.ResourceIDs, []string{"d4", "d6"}) || p2.NextCursor != "" {
		t.Fatalf("unexpected page 2: %+v (err=%v)", p2, err)
	}

	// 3. LookupSubjects on doc:d2#view:
	// - alice (via nested group -> folder:platform#viewer) -> CaveatTrue
	// - bob (via direct owner) -> CaveatTrue
	// - mallory (owner, BUT blocked via Exclusion!) -> Excluded!
	// - temp_contractor -> CaveatConditional without client_ip, CaveatTrue when client_ip="172.16.1.1"!
	subResCond, err := eng.LookupSubjects(ctx, LookupSubjectsRequest{
		TenantID:           "acme",
		Resource:           Resource{Type: "doc", ID: "d2", TenantID: "acme"},
		Relation:           "view",
		SubjectType:        "user",
		IncludeConditional: true,
	})
	if err != nil {
		t.Fatalf("LookupSubjects(d2) failed: %v", err)
	}
	if !slices.Equal(subResCond.SubjectIDs, []string{"alice", "bob"}) {
		t.Fatalf("expected unconditional SubjectIDs=[alice bob], got %v", subResCond.SubjectIDs)
	}
	if len(subResCond.Subjects) != 3 {
		t.Fatalf("expected 3 ResolvedSubjects (alice, bob + conditional temp_contractor), got %+v", subResCond.Subjects)
	}

	resolvedWithIP, err := eng.LookupResolvedSubjects(ctx, LookupSubjectsRequest{
		TenantID:    "acme",
		Resource:    Resource{Type: "doc", ID: "d2", TenantID: "acme"},
		Relation:    "view",
		SubjectType: "user",
		Context:     map[string]any{"client_ip": "172.16.10.20"},
	})
	if err != nil || len(resolvedWithIP) != 3 {
		t.Fatalf("expected 3 unconditional ResolvedSubjects with matching IP, got %+v (err=%v)", resolvedWithIP, err)
	}
}

func TestLeopardGroupIndex12HopDeepHierarchyAndZeroStaleEpochInvalidation(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: false,
	})

	// Build a 12-hop nested group chain:
	// doc:arch#viewer@group:g0#member
	// group:g0#member@group:g1#member -> ... -> group:g11#member@group:g12#member -> group:g12#member@user:deep_user
	err := eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "doc",
			RelationPermissions: map[string][]string{
				"viewer": {"doc.read"},
			},
		}); err != nil {
			return err
		}
		if err := tx.WriteTupleString("acme", "doc:arch#viewer@group:g0#member"); err != nil {
			return err
		}
		for hop := 0; hop < 12; hop++ {
			ts := fmt.Sprintf("group:g%d#member@group:g%d#member", hop, hop+1)
			if err := tx.WriteTupleString("acme", ts); err != nil {
				return err
			}
		}
		return tx.WriteTupleString("acme", "group:g12#member@user:deep_user")
	})
	if err != nil {
		t.Fatalf("Transact 12-hop setup failed: %v", err)
	}

	idx1, err := eng.LeopardIndex(ctx, "acme")
	if err != nil {
		t.Fatalf("LeopardIndex failed: %v", err)
	}
	if !idx1.CheckGroupTransitive("user", "deep_user", "g0") {
		t.Fatalf("expected CheckGroupTransitive(deep_user, g0) == true across 12 hops")
	}
	if idx1.CheckGroupTransitive("user", "outsider", "g0") {
		t.Fatalf("expected CheckGroupTransitive(outsider, g0) == false")
	}
	if len(idx1.TransitiveGroupsForMember("user", "deep_user")) != 13 {
		t.Fatalf("expected deep_user in 13 groups (g0..g12), got %v", idx1.TransitiveGroupsForMember("user", "deep_user"))
	}

	// Verify Engine.Evaluate and Check succeed via Leopard index
	decBefore := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "deep_user", TenantID: "acme"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "arch", TenantID: "acme"},
	})
	if !decBefore.Allowed || decBefore.Reason != ReasonAllowedByReBAC {
		t.Fatalf("expected deep_user allowed on doc:arch before link removal, got %+v", decBefore)
	}

	// Break hop 6 (`group:g6#member@group:g7#member`) in a MutationTx -> Epoch bumps & Leopard invalidates immediately!
	if err := eng.DeleteTupleString(ctx, "acme", "group:g6#member@group:g7#member"); err != nil {
		t.Fatalf("DeleteTupleString(g6->g7) failed: %v", err)
	}

	idx2, err := eng.LeopardIndex(ctx, "acme")
	if err != nil {
		t.Fatalf("LeopardIndex after mutation failed: %v", err)
	}
	if idx2.Epoch() <= idx1.Epoch() {
		t.Fatalf("expected epoch bump (%d -> %d)", idx1.Epoch(), idx2.Epoch())
	}
	if idx2.CheckGroupTransitive("user", "deep_user", "g0") {
		t.Fatalf("expected zero-stale invalidation: deep_user must NOT be in g0 after breaking g6->g7")
	}
	if !idx2.CheckGroupTransitive("user", "deep_user", "g7") {
		t.Fatalf("expected deep_user still in g7..g12")
	}

	decAfter := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "deep_user", TenantID: "acme"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "arch", TenantID: "acme"},
	})
	if decAfter.Allowed {
		t.Fatalf("expected deep_user immediately denied on doc:arch after middle-hop revocation, got %+v", decAfter)
	}
}

// -----------------------------------------------------------------------------
// Benchmarks (`primitives/access v0.3.0`)
// -----------------------------------------------------------------------------

func BenchmarkCaveatEvaluation(b *testing.B) {
	now := time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC)
	def, err := (CaveatDefinition{
		Name: "prod_network_and_posture",
		ParamTypes: map[string]CaveatParamType{
			"client_ip":    CaveatParamIPCIDR,
			"allowed_cidr": CaveatParamIPCIDR,
			"region":       CaveatParamString,
			"regions":      CaveatParamStringSlice,
			"clearance":    CaveatParamInt64,
			"mfa":          CaveatParamBool,
			"now":          CaveatParamTimestamp,
			"expires_at":   CaveatParamTimestamp,
		},
		Expression: `ip_in_cidr(client_ip, allowed_cidr) && region in regions && clearance >= 3 && mfa == true && now < expires_at`,
	}).Compile()
	if err != nil {
		b.Fatalf("Compile: %v", err)
	}

	tupleCtx := map[string]any{
		"allowed_cidr": "10.128.0.0/16",
		"regions":      []string{"us-east", "us-west", "eu-central"},
		"expires_at":   now.Add(4 * time.Hour),
	}
	runtimeCtx := map[string]any{
		"client_ip": "10.128.42.19",
		"region":    "us-west",
		"clearance": int64(4),
		"mfa":       true,
		"now":       now,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := EvaluateCaveat(def, tupleCtx, runtimeCtx)
		if err != nil || res.Status != CaveatTrue {
			b.Fatalf("unexpected caveat result: %+v (err=%v)", res, err)
		}
	}
}

func setup12HopGroupStore(b *testing.B) *MemoryStore {
	b.Helper()
	ctx := context.Background()
	store := NewMemoryStore()
	_, err := store.Update(ctx, func(tx *MutationTx) error {
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "doc",
			Relations:    map[string]RewriteRule{"viewer": This()},
		}); err != nil {
			return err
		}
		if err := tx.WriteTupleString("acme", "doc:spec-12hop#viewer@group:g0#member"); err != nil {
			return err
		}
		for hop := 0; hop < 12; hop++ {
			// Add distractors at each level so unindexed DFS does realistic branching work
			for branch := 0; branch < 3; branch++ {
				_ = tx.WriteTupleString("acme", fmt.Sprintf("group:g%d#member@user:distractor_%d_%d", hop, hop, branch))
			}
			if err := tx.WriteTupleString("acme", fmt.Sprintf("group:g%d#member@group:g%d#member", hop, hop+1)); err != nil {
				return err
			}
		}
		return tx.WriteTupleString("acme", "group:g12#member@user:alice")
	})
	if err != nil {
		b.Fatalf("setup12HopGroupStore: %v", err)
	}
	return store
}

func BenchmarkLeopardDeepGroupCheck(b *testing.B) {
	ctx := context.Background()
	store := setup12HopGroupStore(b)

	indexedEng := NewEngine(Config{
		Store:               store,
		EnableCache:         false,
		DisableLeopardIndex: false,
	})
	unindexedEng := NewEngine(Config{
		Store:               store,
		EnableCache:         false,
		DisableLeopardIndex: true,
	})

	checkReq := CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "spec-12hop",
		Relation:     "viewer",
		SubjectID:    "alice",
	}

	// Warm epoch Leopard index once before timing steady-state reads
	if _, err := indexedEng.Check(ctx, checkReq); err != nil {
		b.Fatalf("warmup indexed check: %v", err)
	}
	idx, _ := indexedEng.LeopardIndex(ctx, "acme")

	b.Run("DirectBitset_12Hops", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if !idx.CheckGroupTransitive("user", "alice", "g0") {
				b.Fatal("expected true")
			}
		}
	})

	b.Run("ZanzibarCheck_LeopardIndexed_12Hops", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := indexedEng.Check(ctx, checkReq)
			if err != nil || !res.Allowed {
				b.Fatalf("expected allowed, got %+v (err=%v)", res, err)
			}
		}
	})

	b.Run("ZanzibarCheck_UnindexedDFS_12Hops", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := unindexedEng.Check(ctx, checkReq)
			if err != nil || !res.Allowed {
				b.Fatalf("expected allowed, got %+v (err=%v)", res, err)
			}
		}
	})
}

func BenchmarkLookupResources1000Docs(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: false,
	})

	viewRule, _ := ParseRewriteExpression("(this | owner | parent->viewer) - blocked")
	err := eng.Transact(ctx, func(tx *MutationTx) error {
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType:    "folder",
			Relations:       map[string]RewriteRule{"viewer": This()},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}
		if err := tx.SetRelationSchema("acme", RelationSchema{
			ResourceType: "doc",
			Relations: map[string]RewriteRule{
				"owner":   This(),
				"blocked": This(),
			},
			ComputedPermissions: map[string]RewriteRule{
				"view": viewRule,
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}

		// Nested group for alice
		_ = tx.WriteTupleString("acme", "group:sre-leaf#member@user:alice")
		_ = tx.WriteTupleString("acme", "group:sre-root#member@group:sre-leaf#member")
		_ = tx.WriteTupleString("acme", "folder:sre-docs#viewer@group:sre-root#member")

		// Populate 1,000 documents:
		// - 40 docs in folder:sre-docs (5 of which block alice via Exclusion -> 35 allowed)
		// - 15 docs directly owned by alice (-> 15 allowed, total = 50 allowed out of 1,000!)
		// - 945 docs owned by other users in other folders
		for i := 0; i < 1000; i++ {
			docID := fmt.Sprintf("doc-%04d", i)
			switch {
			case i < 40:
				_ = tx.WriteTupleString("acme", fmt.Sprintf("doc:%s#parent@folder:sre-docs", docID))
				if i < 5 {
					_ = tx.WriteTupleString("acme", fmt.Sprintf("doc:%s#blocked@user:alice", docID))
				}
			case i < 55:
				_ = tx.WriteTupleString("acme", fmt.Sprintf("doc:%s#owner@user:alice", docID))
			default:
				_ = tx.WriteTupleString("acme", fmt.Sprintf("doc:%s#owner@user:other_%d", docID, i%50))
			}
		}
		return nil
	})
	if err != nil {
		b.Fatalf("Transact 1000 docs setup: %v", err)
	}

	lookupReq := LookupResourcesRequest{
		TenantID:     "acme",
		Subject:      Subject{ID: "alice", TenantID: "acme"},
		Action:       "view",
		ResourceType: "doc",
	}

	// Warm epoch reverse & Leopard index once
	warmPage, err := eng.LookupResources(ctx, lookupReq)
	if err != nil || len(warmPage.ResourceIDs) != 50 {
		b.Fatalf("expected 50 authorized docs out of 1000, got %d (err=%v)", len(warmPage.ResourceIDs), err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		page, err := eng.LookupResources(ctx, lookupReq)
		if err != nil || len(page.ResourceIDs) != 50 {
			b.Fatalf("LookupResources failed: len=%d err=%v", len(page.ResourceIDs), err)
		}
	}
}
