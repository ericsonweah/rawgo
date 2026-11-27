package main

import "testing"

func TestFVMShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.MassConserved || !res.TVDVerified || res.MassDefect > 1e-12 {
		t.Fatalf("unexpected FVM showcase result: %+v", res)
	}
}
