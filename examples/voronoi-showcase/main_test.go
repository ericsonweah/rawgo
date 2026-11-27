package main

import "testing"

func TestVoronoiShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["partition_area_conservation_verified"] != true ||
		summary["lloyd_monotonic_energy_descent_verified"] != true ||
		summary["sibson_linear_reproduction_ok"] != true {
		t.Fatalf("expected Voronoi CVT & Sibson showcase certificates verified, got %+v", summary)
	}
}
