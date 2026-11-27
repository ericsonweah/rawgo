package policy

import (
	"slices"
	"testing"
)

func sampleTreasuryEntities() []CedarEntity {
	grpDealers := NewCedarUID("Group", "treasury-dealers")
	deskFX := NewCedarUID("Desk", "fx-spot")
	alice := NewCedarUID("User", "alice")
	bob := NewCedarUID("User", "bob")
	mallory := NewCedarUID("User", "mallory")

	tier1Folder := NewCedarUID("AccountFolder", "tier1")
	emeaSub := NewCedarUID("AccountFolder", "emea-tier1")
	acctEUR := NewCedarUID("Account", "nostro-eur-01")
	acctSandbox := NewCedarUID("Account", "sandbox-01")

	return []CedarEntity{
		{UID: grpDealers},
		{UID: deskFX, Parents: []CedarEntityUID{grpDealers}},
		{
			UID:     alice,
			Parents: []CedarEntityUID{deskFX}, // 2-hop transitive member of Group::"treasury-dealers"
			Attributes: map[string]any{
				"clearance": 4,
				"region":    "EMEA",
			},
		},
		{
			UID:     bob,
			Parents: []CedarEntityUID{grpDealers},
			Attributes: map[string]any{
				"clearance": 4,
				"region":    "EMEA",
				"sanctions": true,
			},
		},
		{
			UID: mallory,
			Attributes: map[string]any{
				"clearance": 2,
				"region":    "APAC",
			},
		},
		{UID: tier1Folder},
		{UID: emeaSub, Parents: []CedarEntityUID{tier1Folder}},
		{
			UID:     acctEUR,
			Parents: []CedarEntityUID{emeaSub}, // 2-hop transitive child of AccountFolder::"tier1"
			Attributes: map[string]any{
				"region": "EMEA",
			},
		},
		{
			UID: acctSandbox,
			Attributes: map[string]any{
				"region": "EMEA",
			},
		},
		{UID: NewCedarUID("Action", "wire:create")},
		{UID: NewCedarUID("Action", "wire:approve")},
		{UID: NewCedarUID("Action", "wire:delete")},
	}
}

func TestCedarABACEntityHierarchyGuardsDefaultDenyAndForbidOverridesPermit(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected policy.Version = v0.2.0, got %q", Version)
	}

	entities := sampleTreasuryEntities()
	grpDealers := NewCedarUID("Group", "treasury-dealers")
	tier1Folder := NewCedarUID("AccountFolder", "tier1")
	actCreate := NewCedarUID("Action", "wire:create")
	actApprove := NewCedarUID("Action", "wire:approve")
	actDelete := NewCedarUID("Action", "wire:delete")

	ps := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "permit-treasury-tier1-wires",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionIn:    []CedarEntityUID{actCreate, actApprove},
				ResourceIn:  &tier1Folder,
				When: []CedarCondition{
					{Target: "principal", Attribute: "clearance", Op: ">=", Value: 3},
					{Target: "principal", Attribute: "region", Op: "==", Value: CedarAttrRef{Target: "resource", Attribute: "region"}},
					{Target: "context", Attribute: "mfa", Op: "has", Value: true},
					{Target: "context", Attribute: "mfa", Op: "==", Value: true},
					{Target: "context", Attribute: "amount", Op: "<=", Value: 50000},
					{Target: "context", Attribute: "scopes", Op: "contains", Value: "swift:execute"},
				},
				Unless: []CedarCondition{
					{Target: "context", Attribute: "ip_zone", Op: "==", Value: "tor-exit"},
				},
			},
			{
				ID:     "forbid-sanctioned-principals",
				Effect: CedarForbid,
				When: []CedarCondition{
					{Target: "principal", Attribute: "sanctions", Op: "==", Value: true},
				},
			},
			{
				ID:     "forbid-weekend-freeze",
				Effect: CedarForbid,
				When: []CedarCondition{
					{Target: "context", Attribute: "market_closed", Op: "==", Value: true},
				},
			},
		},
	}

	validCtx := map[string]any{
		"mfa":           true,
		"amount":        25000,
		"scopes":        []string{"swift:read", "swift:execute"},
		"ip_zone":       "corp-mTLS",
		"market_closed": false,
	}

	// 1. Alice (transitive dealer) on nostro-eur-01 (transitive tier1) -> Permit
	decAlice := EvaluateCedar(ps, entities, CedarRequest{
		Principal: NewCedarUID("User", "alice"),
		Action:    actApprove,
		Resource:  NewCedarUID("Account", "nostro-eur-01"),
		Context:   validCtx,
	})
	if !decAlice.Allowed || decAlice.ExplicitlyForbidden || !slices.Equal(decAlice.DeterminingPolicyIDs, []string{"permit-treasury-tier1-wires"}) {
		t.Fatalf("expected Alice permitted by permit-treasury-tier1-wires, got %+v", decAlice)
	}

	// 2. Bob matches permit-treasury-tier1-wires, BUT forbid-sanctioned-principals overrides permit!
	decBob := EvaluateCedar(ps, entities, CedarRequest{
		Principal: NewCedarUID("User", "bob"),
		Action:    actApprove,
		Resource:  NewCedarUID("Account", "nostro-eur-01"),
		Context:   validCtx,
	})
	if decBob.Allowed || !decBob.ExplicitlyForbidden || !slices.Equal(decBob.DeterminingPolicyIDs, []string{"forbid-sanctioned-principals"}) {
		t.Fatalf("expected explicit forbid-overrides-permit for Bob, got %+v", decBob)
	}

	// 3. Alice during market_closed=true -> explicit forbid-weekend-freeze overrides permit
	weekendCtx := map[string]any{
		"mfa":           true,
		"amount":        1000,
		"scopes":        []string{"swift:execute"},
		"ip_zone":       "corp-mTLS",
		"market_closed": true,
	}
	decFreeze := EvaluateCedar(ps, entities, CedarRequest{
		Principal: NewCedarUID("User", "alice"),
		Action:    actCreate,
		Resource:  NewCedarUID("Account", "nostro-eur-01"),
		Context:   weekendCtx,
	})
	if decFreeze.Allowed || !decFreeze.ExplicitlyForbidden || !slices.Contains(decFreeze.DeterminingPolicyIDs, "forbid-weekend-freeze") {
		t.Fatalf("expected forbid-weekend-freeze, got %+v", decFreeze)
	}

	// 4. Default-deny on unmatched action `wire:delete` (no permit, no forbid)
	decDelete := EvaluateCedar(ps, entities, CedarRequest{
		Principal: NewCedarUID("User", "alice"),
		Action:    actDelete,
		Resource:  NewCedarUID("Account", "nostro-eur-01"),
		Context:   validCtx,
	})
	if decDelete.Allowed || decDelete.ExplicitlyForbidden || len(decDelete.DeterminingPolicyIDs) != 0 {
		t.Fatalf("expected default-deny with zero determining policies, got %+v", decDelete)
	}
}

func TestDiffCedarPoliciesSymbolicEquivalenceAndPrivilegeEscalationSynthesis(t *testing.T) {
	entities := sampleTreasuryEntities()
	grpDealers := NewCedarUID("Group", "treasury-dealers")
	tier1Folder := NewCedarUID("AccountFolder", "tier1")
	actApprove := NewCedarUID("Action", "wire:approve")

	// P_old: single permit up to amount <= 50000 with mfa == true, unless embargoed
	oldSet := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "old-permit",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When: []CedarCondition{
					{Target: "context", Attribute: "amount", Op: "<=", Value: 50000},
					{Target: "context", Attribute: "mfa", Op: "==", Value: true},
				},
			},
			{
				ID:     "old-forbid-sanctions",
				Effect: CedarForbid,
				When: []CedarCondition{
					{Target: "principal", Attribute: "sanctions", Op: "==", Value: true},
				},
			},
		},
	}

	// P_refactored: syntactically split into 2 interval rules (< 10000 and [10000..50000])
	// and De Morgan `has mfa` + `unless mfa == false` + inline `unless sanctions == true`!
	// Semantically 100% identical to oldSet!
	refactoredSet := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "refactored-low-value",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When: []CedarCondition{
					{Target: "context", Attribute: "amount", Op: "<", Value: 10000},
					{Target: "context", Attribute: "mfa", Op: "has", Value: true},
				},
				Unless: []CedarCondition{
					{Target: "context", Attribute: "mfa", Op: "==", Value: false},
					{Target: "principal", Attribute: "sanctions", Op: "==", Value: true},
				},
			},
			{
				ID:          "refactored-mid-value",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When: []CedarCondition{
					{Target: "context", Attribute: "amount", Op: ">=", Value: 10000},
					{Target: "context", Attribute: "amount", Op: "<=", Value: 50000},
					{Target: "context", Attribute: "mfa", Op: "==", Value: true},
				},
				Unless: []CedarCondition{
					{Target: "principal", Attribute: "sanctions", Op: "==", Value: true},
				},
			},
		},
	}

	eqReport, err := DiffCedarPoliciesSymbolic(oldSet, refactoredSet, entities)
	if err != nil {
		t.Fatalf("DiffCedarPoliciesSymbolic(equivalent): %v", err)
	}
	if !eqReport.Equivalent || eqReport.OldRootNode != eqReport.NewRootNode || !eqReport.CrossVerified {
		t.Fatalf("expected O(1) canonical ROBDD equivalence (OldRoot == NewRoot), got %+v", eqReport)
	}

	// P_escalated:
	//   1) Raises wire limit from 50000 -> 100000 AND drops sanctions forbid (Privilege Escalation: NewlyPermitted!)
	//   2) Adds mandatory `amount >= 1000` floor (Regression for micro-wires < 1000: NewlyRevoked!)
	escalatedSet := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "new-permit-wider-ceiling",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When: []CedarCondition{
					{Target: "context", Attribute: "amount", Op: ">=", Value: 1000},
					{Target: "context", Attribute: "amount", Op: "<=", Value: 100000},
					{Target: "context", Attribute: "mfa", Op: "==", Value: true},
				},
			},
		},
	}

	diffReport, err := DiffCedarPoliciesSymbolic(oldSet, escalatedSet, entities)
	if err != nil {
		t.Fatalf("DiffCedarPoliciesSymbolic(escalated): %v", err)
	}
	if diffReport.Equivalent {
		t.Fatalf("expected non-equivalent PolicyDiffReport, got Equivalent=true")
	}
	if !diffReport.CrossVerified || len(diffReport.NewlyPermitted) == 0 || len(diffReport.NewlyRevoked) == 0 {
		t.Fatalf("expected cross-verified NewlyPermitted and NewlyRevoked witnesses, got %+v", diffReport)
	}

	for _, w := range diffReport.NewlyPermitted {
		if !w.CrossVerified || w.OldAllowed || !w.NewAllowed {
			t.Fatalf("invalid NewlyPermitted witness: %+v", w)
		}
		if EvaluateCedar(oldSet, entities, w.Request).Allowed || !EvaluateCedar(escalatedSet, entities, w.Request).Allowed {
			t.Fatalf("independent EvaluateCedar re-check failed on NewlyPermitted witness: %+v", w)
		}
	}
	for _, w := range diffReport.NewlyRevoked {
		if !w.CrossVerified || !w.OldAllowed || w.NewAllowed {
			t.Fatalf("invalid NewlyRevoked witness: %+v", w)
		}
		if !EvaluateCedar(oldSet, entities, w.Request).Allowed || EvaluateCedar(escalatedSet, entities, w.Request).Allowed {
			t.Fatalf("independent EvaluateCedar re-check failed on NewlyRevoked witness: %+v", w)
		}
	}
}

func BenchmarkEvaluateCedarHierarchyABAC(b *testing.B) {
	entities := sampleTreasuryEntities()
	grpDealers := NewCedarUID("Group", "treasury-dealers")
	tier1Folder := NewCedarUID("AccountFolder", "tier1")
	actApprove := NewCedarUID("Action", "wire:approve")
	ps := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "permit-dealers",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When: []CedarCondition{
					{Target: "context", Attribute: "amount", Op: "<=", Value: 50000},
					{Target: "context", Attribute: "mfa", Op: "==", Value: true},
				},
			},
			{
				ID:     "forbid-sanctions",
				Effect: CedarForbid,
				When: []CedarCondition{
					{Target: "principal", Attribute: "sanctions", Op: "==", Value: true},
				},
			},
		},
	}
	req := CedarRequest{
		Principal: NewCedarUID("User", "alice"),
		Action:    actApprove,
		Resource:  NewCedarUID("Account", "nostro-eur-01"),
		Context:   map[string]any{"amount": 15000, "mfa": true},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := EvaluateCedar(ps, entities, req)
		if !dec.Allowed {
			b.Fatal("unexpected deny")
		}
	}
}

func BenchmarkDiffCedarPoliciesSymbolicROBDD(b *testing.B) {
	entities := sampleTreasuryEntities()
	grpDealers := NewCedarUID("Group", "treasury-dealers")
	tier1Folder := NewCedarUID("AccountFolder", "tier1")
	actApprove := NewCedarUID("Action", "wire:approve")

	oldSet := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "p1",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When:        []CedarCondition{{Target: "context", Attribute: "amount", Op: "<=", Value: 50000}},
			},
		},
	}
	newSet := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "p2",
				Effect:      CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actApprove,
				ResourceIn:  &tier1Folder,
				When:        []CedarCondition{{Target: "context", Attribute: "amount", Op: "<=", Value: 75000}},
			},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := DiffCedarPoliciesSymbolic(oldSet, newSet, entities)
		if err != nil || !rep.CrossVerified {
			b.Fatalf("DiffCedarPoliciesSymbolic failed: %v", err)
		}
	}
}
