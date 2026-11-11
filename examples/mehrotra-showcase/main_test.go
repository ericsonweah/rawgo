package main

import "testing"

func TestMehrotraShowcase(t *testing.T) {
	s, err := buildSummary()
	if err != nil {
		t.Fatalf("buildSummary failed: %v", err)
	}
	if s["lp_strong_duality_ok"] != true || s["qp_strong_duality_ok"] != true || s["complementary_slack_ok"] != true {
		t.Fatalf("unexpected mehrotra showcase summary: %+v", s)
	}
}
