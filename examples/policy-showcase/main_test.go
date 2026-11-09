package main

import "testing"

func TestPolicyShowcase(t *testing.T) {
	res, err := runPolicyShowcase()
	if err != nil {
		t.Fatalf("runPolicyShowcase: %v", err)
	}
	if !res.Allowed || len(res.Explanations) == 0 {
		t.Fatalf("expected allowed with explanations, got %+v", res)
	}
}
