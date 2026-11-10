package main

import "testing"

func TestKripkeShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.AllPropertiesHold || !res.AllDualitiesVerified || !res.TotalTransitionRelation {
		t.Fatalf("unexpected Kripke showcase result: %+v", res)
	}
}
