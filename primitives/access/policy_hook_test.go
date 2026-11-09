package access

import (
	"context"
	"strings"
	"testing"
)

func TestAccessExportPolicyFactsAndDeclarativePolicyHook(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	_, err := store.Update(ctx, func(tx *MutationTx) error {
		if err := tx.DefineRole(RoleDefinition{
			Name:        "platform_admin",
			TenantID:    "acme",
			Permissions: []string{"cluster:deploy"},
		}); err != nil {
			return err
		}
		if err := tx.AssignRole(RoleAssignment{
			ID:        "assign-1",
			TenantID:  "acme",
			SubjectID: "user:alice",
			Role:      "platform_admin",
		}); err != nil {
			return err
		}
		return tx.WriteTuple(RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "service",
			ResourceID:   "payments",
			Relation:     "maintainer",
			SubjectType:  "user",
			SubjectID:    "alice",
		})
	})
	if err != nil {
		t.Fatalf("store update failed: %v", err)
	}

	eng := NewEngine(Config{Store: store, EnableCache: false})
	facts, datalogSrc, err := eng.ExportPolicyFacts(ctx, "acme")
	if err != nil {
		t.Fatalf("ExportPolicyFacts failed: %v", err)
	}
	if len(facts) < 3 {
		t.Fatalf("expected at least 3 exported facts, got %d", len(facts))
	}
	if !strings.Contains(datalogSrc, `rebac_tuple("service:payments", "maintainer", "user:alice").`) {
		t.Fatalf("expected rebac_tuple in datalog output, got:\n%s", datalogSrc)
	}

	eng.RegisterDeclarativePolicyHook(func(ctx context.Context, req Request, exported []ExportedPolicyFact) (Effect, string, error) {
		for _, f := range exported {
			if f.Predicate == "rebac_tuple" && len(f.Args) == 3 &&
				f.Args[0] == "service:payments" && f.Args[1] == "maintainer" && f.Args[2] == "user:alice" &&
				req.Context["mfa"] == "verified" {
				return EffectAllow, "datalog:maintainer_mfa_allow", nil
			}
		}
		return EffectDeny, "datalog:mfa_required_deny", nil
	})

	decAllow := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "user:alice", TenantID: "acme"},
		Action:   "service:restart",
		Resource: Resource{Type: "service", ID: "payments", TenantID: "acme"},
		Context:  map[string]string{"mfa": "verified"},
	})
	if !decAllow.Allowed || decAllow.MatchedRule != "datalog:maintainer_mfa_allow" {
		t.Fatalf("expected declarative policy hook allow, got %+v", decAllow)
	}

	decDeny := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "user:alice", TenantID: "acme"},
		Action:   "cluster:deploy",
		Resource: Resource{Type: "service", ID: "payments", TenantID: "acme"},
		Context:  map[string]string{"mfa": "missing"},
	})
	if decDeny.Allowed || decDeny.MatchedRule != "datalog:mfa_required_deny" {
		t.Fatalf("expected declarative policy hook explicit deny to override role, got %+v", decDeny)
	}
}
