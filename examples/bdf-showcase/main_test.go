package main

import "testing"

func TestBDFShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if !res.GearOrderConditionsVerified || !res.DahlquistWedgeVerified ||
		!res.NonlinearNewtonConvergedVerified || !res.MassOrAnalyticalInvariantVerified {
		t.Fatalf("expected all 4 Gear BDF certificates true, got %+v", res)
	}
}
