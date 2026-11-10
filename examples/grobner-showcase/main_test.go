package main

import "testing"

func TestGrobnerShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if len(res.ReducedBasis) != 2 || !res.InIdeal {
		t.Fatalf("unexpected Grobner basis summary: %+v", res)
	}
}
