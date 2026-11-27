package policy

import (
	"errors"
	"testing"
)

func TestPolicyDatalogRegoEvaluatorStratifiedNegationSignedBundlesAndExplanationTrees(t *testing.T) {
	eng := NewEngine()
	secret := []byte("rawgo-policy-bundle-signing-key-32b")

	policySource := `
		# Base role & clearance facts
		role("user:alice", "engineer").
		role("user:bob", "engineer").
		suspended("user:bob").
		clearance("user:alice", 4).
		clearance("user:bob", 5).
		resource_min_clearance("service:prod-payments", 3).

		# Recursive group hierarchy
		member_of("user:alice", "group:sre").
		parent_group("group:sre", "group:platform").
		in_group(U, G) :- member_of(U, G).
		in_group(U, Parent) :- in_group(U, Child), parent_group(Child, Parent).

		# Stratified negation + numeric comparison rule
		allow(Subj, "deploy", Res) :-
			in_group(Subj, "group:platform"),
			not suspended(Subj),
			clearance(Subj, Lvl),
			resource_min_clearance(Res, MinLvl),
			Lvl >= MinLvl.

		# Explicit deny rule with reason
		deny(Subj, Action, Res, "account is suspended") :-
			request(Subj, Action, Res),
			suspended(Subj).
	`

	bundle := SignBundle(Bundle{
		ID:      "prod-admission-v1",
		Version: "1.0.0",
		Source:  policySource,
	}, secret)

	if err := eng.VerifyAndLoadBundle(bundle, secret); err != nil {
		t.Fatalf("VerifyAndLoadBundle: %v", err)
	}

	// Tampered bundle signature must be rejected
	tampered := bundle
	tampered.Source += "\nallow(\"user:mallory\", \"deploy\", \"service:prod-payments\")."
	if err := eng.VerifyAndLoadBundle(tampered, secret); !errors.Is(err, ErrInvalidBundleSignature) {
		t.Fatalf("expected ErrInvalidBundleSignature for tampered bundle, got %v", err)
	}

	// 1. Evaluate Alice -> Allowed with recursive proof tree
	aliceDec, err := eng.Evaluate(DecisionRequest{
		Subject:  "user:alice",
		Action:   "deploy",
		Resource: "service:prod-payments",
	})
	if err != nil {
		t.Fatalf("Evaluate Alice: %v", err)
	}
	if !aliceDec.Allowed || aliceDec.Denied || len(aliceDec.Explanations) == 0 || len(aliceDec.Explanations[0].Children) == 0 {
		t.Fatalf("expected Alice allowed with non-empty derivation proof tree, got %+v", aliceDec)
	}

	// 2. Evaluate Bob -> Denied by stratified negation & explicit deny rule ("account is suspended")
	bobDec, err := eng.Evaluate(DecisionRequest{
		Subject:  "user:bob",
		Action:   "deploy",
		Resource: "service:prod-payments",
	})
	if err != nil {
		t.Fatalf("Evaluate Bob: %v", err)
	}
	if bobDec.Allowed || !bobDec.Denied || len(bobDec.DenyReasons) == 0 || bobDec.DenyReasons[0] != "account is suspended" {
		t.Fatalf("expected Bob denied with 'account is suspended', got %+v", bobDec)
	}

	// 3. Unstratifiable negative cycle must be rejected at parse time
	_, err = ParseProgram(`
		p(X) :- r(X), not q(X).
		q(X) :- r(X), not p(X).
	`)
	if !errors.Is(err, ErrUnstratifiableNegation) {
		t.Fatalf("expected ErrUnstratifiableNegation for negative cycle, got %v", err)
	}
}
