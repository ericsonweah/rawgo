package main

import "testing"

func TestOLAPShowcase(t *testing.T) {
	rows, plan, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if len(rows) < 4 || plan.EstimatedCost <= 0 {
		t.Fatalf("unexpected OLAP showcase result: rows=%d cost=%.1f", len(rows), plan.EstimatedCost)
	}
}
