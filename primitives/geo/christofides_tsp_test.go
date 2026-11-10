package geo

import (
	"math"
	"testing"
)

func TestOptimizeWaypointTourChristofides(t *testing.T) {
	rep, err := OptimizeWaypointTourChristofides([]GeoWaypoint2D{
		{ID: "wp-0", X: 0, Y: 0},
		{ID: "wp-1", X: 3, Y: 0},
		{ID: "wp-2", X: 6, Y: 0},
		{ID: "wp-3", X: 6, Y: 3},
		{ID: "wp-4", X: 6, Y: 6},
		{ID: "wp-5", X: 3, Y: 6},
		{ID: "wp-6", X: 0, Y: 6},
		{ID: "wp-7", X: 0, Y: 3},
	})
	if err != nil {
		t.Fatalf("OptimizeWaypointTourChristofides failed: %v", err)
	}
	if !rep.ThreeHalvesBoundVerified || math.Abs(rep.TwoOptCostKm-24.0) > 1e-6 {
		t.Fatalf("expected optimal 24.0 km perimeter tour with 3/2 bound verified, got %+v", rep)
	}
}
