package delaunay

import "testing"

func TestComputeCentroidalVoronoiTessellation(t *testing.T) {
	sites := []Point2D{
		{X: 0.1, Y: 0.1}, {X: 0.2, Y: 0.15}, {X: 0.15, Y: 0.25},
		{X: 0.85, Y: 0.15}, {X: 0.85, Y: 0.85}, {X: 0.15, Y: 0.85},
	}
	rep, err := ComputeCentroidalVoronoiTessellation(sites, 0, 1, 0, 1, 25)
	if err != nil {
		t.Fatalf("ComputeCentroidalVoronoiTessellation failed: %v", err)
	}
	if !rep.PartitionAreaConservationVerified || !rep.LloydMonotonicEnergyDescentVerified || rep.FinalGershoEnergy >= rep.InitialGershoEnergy {
		t.Fatalf("expected CVT energy reduction & area conservation: %+v", rep)
	}
}
