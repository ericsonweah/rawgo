package policy_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/policy"
)

func FuzzCedarAndPolicyEvaluate(f *testing.F) {
	f.Add(
		`role("alice", "ops"). allow(S, "read", R) :- role(S, "ops").`,
		"alice",
		"read",
		"doc-1",
		"==",
		"EMEA",
	)
	f.Add(
		`p(X) :- r(X), not q(X). q(X) :- r(X), not p(X).`,
		"bob",
		"write",
		"acct",
		"contains",
		"swift",
	)
	f.Add(
		`allow if { 10 >= 5 }`,
		"",
		"!=",
		"x",
		"<=",
		"99",
	)

	f.Fuzz(func(t *testing.T, programSrc, subj, act, res, op, attrVal string) {
		if len(programSrc) <= 2048 {
			eng := policy.NewEngine()
			if err := eng.LoadPolicy(programSrc); err == nil {
				_, _ = eng.Evaluate(policy.DecisionRequest{
					Subject:  subj,
					Action:   act,
					Resource: res,
					Attributes: map[string]any{
						"attr": attrVal,
					},
				})
			}
		}

		grp := policy.NewCedarUID("Group", "g1")
		pUID := policy.NewCedarUID("User", subj)
		aUID := policy.NewCedarUID("Action", act)
		rUID := policy.NewCedarUID("Resource", res)
		entities := []policy.CedarEntity{
			{UID: grp},
			{
				UID:     pUID,
				Parents: []policy.CedarEntityUID{grp},
				Attributes: map[string]any{
					"region": attrVal,
					"tags":   []string{"a", attrVal},
				},
			},
			{UID: aUID},
			{UID: rUID, Attributes: map[string]any{"region": attrVal}},
		}
		ps := policy.CedarPolicySet{
			Policies: []policy.CedarPolicy{
				{
					ID:          "p-fuzz",
					Effect:      policy.CedarPermit,
					PrincipalIn: &grp,
					ActionEq:    &aUID,
					When: []policy.CedarCondition{
						{Target: "principal", Attribute: "region", Op: op, Value: attrVal},
						{Target: "context", Attribute: "val", Op: op, Value: attrVal},
					},
				},
			},
		}
		_ = policy.EvaluateCedar(ps, entities, policy.CedarRequest{
			Principal: pUID,
			Action:    aUID,
			Resource:  rUID,
			Context:   map[string]any{"val": attrVal},
		})
	})
}

func BenchmarkDatalogRBACCheckAccessCached(b *testing.B) {
	rbac := policy.NewDatalogRBACReasoner()
	rbac.GrantPermission("viewer", "metrics:read")
	rbac.GrantPermission("operator", "deployments:restart")
	rbac.GrantPermission("sre-lead", "cluster:drain")
	rbac.AddRoleInheritance("operator", "viewer")
	rbac.AddRoleInheritance("sre-lead", "operator")
	rbac.AssignRole("alice", "sre-lead")

	// Prime cache
	if !rbac.CheckAccess("alice", "metrics:read") {
		b.Fatal("expected alice to have metrics:read")
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if !rbac.CheckAccess("alice", "metrics:read") {
				b.Fatal("expected true")
			}
		}
	})
}

func TestDatalogRBACConcurrentInvalidationAndCheckAccess(t *testing.T) {
	rbac := policy.NewDatalogRBACReasoner()
	rbac.AddFact(policy.Fact{Predicate: "role_permission", Values: []string{"base", "read"}})
	rbac.AddFact(policy.Fact{Predicate: "inherits_role", Values: []string{"lead", "base"}})
	rbac.AddFact(policy.Fact{Predicate: "has_role", Values: []string{"alice", "lead"}})

	if !rbac.CheckAccess("alice", "read") {
		t.Fatal("expected alice to have read")
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if id == 0 && i%40 == 0 {
					rbac.GrantPermission("lead", "write")
				}
				if !rbac.CheckAccess("alice", "read") {
					t.Errorf("expected alice to retain read")
				}
				_ = rbac.EffectivePermissions("alice")
			}
		}(g)
	}
	wg.Wait()
}

func TestPolicyCLISelfTestJSON(t *testing.T) {
	var out, errBuf strings.Builder
	code := policy.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI exit=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
