package main

import "testing"

func TestBEMShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.GaussFluxConserved || res.InteriorL2Error > 0.01 {
		t.Fatalf("unexpected BEM showcase result: %+v", res)
	}
}
