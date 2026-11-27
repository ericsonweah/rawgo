package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/provenance"
)

func TestProvenanceShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	evalRes := rep["evaluation"].(*provenance.EvaluationResult)
	df, ok := evalRes.Facts["can_execute(alice,deploy)"]
	if !ok {
		t.Fatalf("expected can_execute(alice,deploy)")
	}
	if df.HowPolynomial != "p_eng_deploy*r_alice_eng + p_sre_deploy*r_alice_sre" {
		t.Fatalf("unexpected polynomial: %s", df.HowPolynomial)
	}
	cfRes := rep["counterfactual"].(*provenance.CounterfactualReport)
	surv, ok := cfRes.SurvivingFacts["can_execute(alice,deploy)"]
	if !ok || surv.HowPolynomial != "p_sre_deploy*r_alice_sre" {
		t.Fatalf("expected surviving SRE path after revoking r_alice_eng, got %+v", surv)
	}
}
