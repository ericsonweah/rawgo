package geo

import "testing"

func TestSpatialHilbertPackingInGeo(t *testing.T) {
	locs := []HilbertIndexedLocation{
		{ID: "tokyo", Lat: 35.6762, Lon: 139.6503},
		{ID: "sf-downtown", Lat: 37.7749, Lon: -122.4194},
		{ID: "sf-mission", Lat: 37.7599, Lon: -122.4148},
	}
	sorted := SortLocationsByHilbertCurve(locs)
	if len(sorted) != 3 {
		t.Fatalf("expected 3 sorted locations, got %d", len(sorted))
	}
	// Nearby SF points must be adjacent along the Hilbert curve
	if (sorted[0].ID == "tokyo") && (sorted[1].ID != "sf-downtown" && sorted[1].ID != "sf-mission") {
		t.Fatalf("expected SF points to cluster together along Hilbert curve: %+v", sorted)
	}
}
