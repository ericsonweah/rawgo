package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/evt"
)

func TestEVTShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	gpd := rep["gpd"].(*evt.GPDModel)
	if gpd.ExpectedShortfall <= gpd.VaR {
		t.Fatalf("expected ES > VaR, got %+v", gpd)
	}
	gev := rep["gev"].(*evt.GEVModel)
	if gev.ReturnLevel <= gev.LocationMu {
		t.Fatalf("expected ReturnLevel > LocationMu, got %+v", gev)
	}
}
