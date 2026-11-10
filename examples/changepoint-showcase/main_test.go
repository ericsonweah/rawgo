package main

import "testing"

func TestChangepointShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if len(res.Changepoints) != 2 || res.Changepoints[0] != 8 || res.Changepoints[1] != 16 {
		t.Fatalf("unexpected PELT changepoints: %+v", res)
	}
}
