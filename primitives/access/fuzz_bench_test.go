package access

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func FuzzParsePolicyDocument(f *testing.F) {
	f.Add([]byte(`{"version":"2026-11","tenant_id":"acme","rules":[{"id":"r1","effect":"allow","actions":["doc.read"],"resource_types":["doc"]}]}`))
	f.Add([]byte(`{"version":"2026-11","tenant_id":"acme","rules":[{"id":"r2","effect":"deny","actions":["*"],"resource_types":["*"],"conditions":[{"op":"is_owner"}]}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`invalid json`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		doc, err := ParsePolicyDocument(raw)
		if err == nil && doc == nil {
			t.Fatalf("expected non-nil doc when err is nil")
		}
	})
}

func FuzzMatchPermissionAndScope(f *testing.F) {
	f.Add("invoice.*", "invoice.read", "org:acme", "org:acme/project:alpha")
	f.Add("billing:invoice:read", "billing:invoice:write", "*", "org:acme")
	f.Add("", "doc.read", "org:acme", "org:acme_evil")

	f.Fuzz(func(t *testing.T, pattern, action, grantedScope, targetScope string) {
		_ = MatchPermission(pattern, action)
		_ = MatchScope(grantedScope, targetScope)
	})
}

func FuzzEngineEvaluate(f *testing.F) {
	f.Add("usr_alice", "acme", "org:acme/project:alpha", "doc.read", "doc", "doc_1", "acme", "org:acme/project:alpha", "usr_alice")
	f.Add("", "acme", "", "doc.delete", "doc", "doc_1", "globex", "", "usr_bob")
	f.Add("usr_bob", "acme", "org:acme", "invoice.approve", "invoice", "inv_99", "acme", "org:acme", "usr_alice")

	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: true,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "viewer",
		TenantID:    "acme",
		Permissions: []string{"doc.read"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-alice",
		TenantID:  "acme",
		SubjectID: "usr_alice",
		Role:      "viewer",
		Scope:     "org:acme",
	})
	_ = eng.AllowOwnerActions("doc", "doc.read", "doc.write")

	f.Fuzz(func(t *testing.T, subID, subTenant, reqScope, action, resType, resID, resTenant, resScope, ownerID string) {
		req := Request{
			Subject: Subject{
				ID:       subID,
				TenantID: subTenant,
			},
			Action: action,
			Scope:  reqScope,
			Resource: Resource{
				Type:     resType,
				ID:       resID,
				TenantID: resTenant,
				Scope:    resScope,
				OwnerID:  ownerID,
			},
		}
		dec := eng.Evaluate(ctx, req)
		if dec.Allowed && dec.Err != nil {
			t.Fatalf("allowed decision must not carry error: %v", dec.Err)
		}
		if dec.Reason == "" {
			t.Fatalf("decision must always carry a ReasonCode")
		}
	})
}

func BenchmarkEvaluate_Allowed_Cached(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:           NewMemoryStore(),
		EnableCache:     true,
		CacheTTL:        5 * time.Minute,
		CacheMaxEntries: 4096,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "editor",
		TenantID:    "acme",
		Permissions: []string{"doc.read", "doc.write"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-bench",
		TenantID:  "acme",
		SubjectID: "usr_bench",
		Role:      "editor",
	})

	req := Request{
		Subject:  Subject{ID: "usr_bench", TenantID: "acme"},
		Action:   "doc.write",
		Resource: Resource{Type: "doc", ID: "doc_100", TenantID: "acme"},
	}
	_ = eng.Evaluate(ctx, req)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := eng.Evaluate(ctx, req)
		if !dec.Allowed {
			b.Fatalf("expected allowed")
		}
	}
}

func BenchmarkEvaluate_Allowed_Uncached_RBAC(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: false,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "viewer",
		TenantID:    "acme",
		Permissions: []string{"doc.read"},
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "editor",
		TenantID:    "acme",
		Permissions: []string{"doc.write"},
		Parents:     []string{"viewer"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-bench",
		TenantID:  "acme",
		SubjectID: "usr_bench",
		Role:      "editor",
		Scope:     "org:acme",
	})

	req := Request{
		Subject:  Subject{ID: "usr_bench", TenantID: "acme"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "doc_100", TenantID: "acme", Scope: "org:acme/project:1"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := eng.Evaluate(ctx, req)
		if !dec.Allowed {
			b.Fatalf("expected allowed")
		}
	}
}

func BenchmarkEvaluate_Denied_Uncached(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: false,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "viewer",
		TenantID:    "acme",
		Permissions: []string{"doc.read"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-bench",
		TenantID:  "acme",
		SubjectID: "usr_bench",
		Role:      "viewer",
	})

	req := Request{
		Subject:  Subject{ID: "usr_bench", TenantID: "acme"},
		Action:   "doc.delete",
		Resource: Resource{Type: "doc", ID: "doc_100", TenantID: "acme"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := eng.Evaluate(ctx, req)
		if dec.Allowed {
			b.Fatalf("expected denied")
		}
	}
}

func BenchmarkEvaluate_LargePolicyAndRoleSet(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: false,
	})

	_ = eng.Transact(ctx, func(tx *MutationTx) error {
		for i := 0; i < 100; i++ {
			roleName := fmt.Sprintf("role_%d", i)
			if err := tx.DefineRole(RoleDefinition{
				Name:        roleName,
				TenantID:    "acme",
				Permissions: []string{fmt.Sprintf("service_%d.read", i), fmt.Sprintf("service_%d.write", i)},
			}); err != nil {
				return err
			}
			if i%5 == 0 {
				if err := tx.AssignRole(RoleAssignment{
					ID:        fmt.Sprintf("ra_%d", i),
					TenantID:  "acme",
					SubjectID: "usr_large",
					Role:      roleName,
				}); err != nil {
					return err
				}
			}
		}
		rules := make([]PolicyRule, 0, 50)
		for i := 0; i < 50; i++ {
			rules = append(rules, PolicyRule{
				ID:            fmt.Sprintf("rule_%d", i),
				Effect:        EffectAllow,
				Actions:       []string{fmt.Sprintf("custom_%d.exec", i)},
				ResourceTypes: []string{"custom"},
				Conditions: []Condition{
					{Field: "subject.mfa", Op: OpEquals, Value: "true"},
				},
			})
		}
		return tx.SetPolicyDocument(PolicyDocument{
			Version:  "2026-11",
			TenantID: "acme",
			Rules:    rules,
		})
	})

	req := Request{
		Subject:  Subject{ID: "usr_large", TenantID: "acme", Attributes: map[string]string{"mfa": "true"}},
		Action:   "service_95.write",
		Resource: Resource{Type: "service_95", ID: "srv_1", TenantID: "acme"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := eng.Evaluate(ctx, req)
		if !dec.Allowed {
			b.Fatalf("expected allowed")
		}
	}
}

func BenchmarkEvaluate_ReBACHierarchy(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: false,
	})

	_ = eng.SetRelationSchema(ctx, "acme", RelationSchema{
		ResourceType: "folder",
		RelationPermissions: map[string][]string{
			"viewer": {"folder.read", "document.read"},
		},
		ParentRelations: []string{"parent"},
	})
	_ = eng.SetRelationSchema(ctx, "acme", RelationSchema{
		ResourceType: "document",
		RelationPermissions: map[string][]string{
			"viewer": {"document.read"},
		},
		ParentRelations: []string{"parent"},
	})
	_ = eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "folder", ResourceID: "sub", Relation: "parent", SubjectType: "folder", SubjectID: "root",
	})
	_ = eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "document", ResourceID: "doc_1", Relation: "parent", SubjectType: "folder", SubjectID: "sub",
	})
	_ = eng.WriteTuple(ctx, RelationshipTuple{
		TenantID: "acme", ResourceType: "folder", ResourceID: "root", Relation: "viewer", SubjectType: "user", SubjectID: "usr_rebac",
	})

	req := Request{
		Subject:  Subject{ID: "usr_rebac", TenantID: "acme"},
		Action:   "document.read",
		Resource: Resource{Type: "document", ID: "doc_1", TenantID: "acme"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := eng.Evaluate(ctx, req)
		if !dec.Allowed {
			b.Fatalf("expected allowed")
		}
	}
}

func BenchmarkEvaluate_ConcurrentParallel(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:           NewMemoryStore(),
		EnableCache:     true,
		CacheTTL:        5 * time.Minute,
		CacheMaxEntries: 4096,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "editor",
		TenantID:    "acme",
		Permissions: []string{"doc.read", "doc.write"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-par",
		TenantID:  "acme",
		SubjectID: "usr_parallel",
		Role:      "editor",
	})

	req := Request{
		Subject:  Subject{ID: "usr_parallel", TenantID: "acme"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "doc_1", TenantID: "acme"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			dec := eng.Evaluate(ctx, req)
			if !dec.Allowed {
				b.Fatalf("expected allowed")
			}
		}
	})
}

func BenchmarkPolicyUpdateAndRevocation(b *testing.B) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: true,
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "editor",
		TenantID:    "acme",
		Permissions: []string{"doc.read"},
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = eng.AssignRole(ctx, RoleAssignment{
			ID:        "ra-revoke",
			TenantID:  "acme",
			SubjectID: "usr_revoke",
			Role:      "editor",
		})
		_ = eng.RevokeRole(ctx, "acme", "usr_revoke", "editor", "*")
	}
}
