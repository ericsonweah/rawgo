package geo_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/geo"
)

func TestGeodesicHaversineVincentyGeohashS2CellIDAndRTreeGeofences(t *testing.T) {
	// 1. Haversine & WGS-84 Vincenty distance between San Francisco and New York
	sf := geo.Point{Lat: 37.7749, Lon: -122.4194}
	ny := geo.Point{Lat: 40.7128, Lon: -74.0060}

	hav := geo.HaversineMeters(sf, ny)
	vin, initBrng, finalBrng := geo.VincentyInverse(sf, ny)
	if hav < 4120000 || hav > 4140000 {
		t.Fatalf("unexpected Haversine SF->NY distance: %f m", hav)
	}
	if vin < 4125000 || vin > 4145000 {
		t.Fatalf("unexpected Vincenty SF->NY distance: %f m (initBearing=%f finalBearing=%f)", vin, initBrng, finalBrng)
	}
	// Ellipsoidal and spherical distances at mid-latitudes differ by ~0.2%
	if math.Abs(hav-vin) > 15000 {
		t.Fatalf("expected Haversine and Vincenty within 15km, got hav=%f vin=%f", hav, vin)
	}

	// DestinationPoint round-trip
	dest := geo.DestinationPoint(sf, 1000.0, 90.0)
	if math.Abs(geo.HaversineMeters(sf, dest)-1000.0) > 1.0 {
		t.Fatalf("expected DestinationPoint 1000m east, got %f m", geo.HaversineMeters(sf, dest))
	}

	// 2. Geohash encode, decode & 8-neighbor ring
	gh := geo.EncodeGeohash(sf.Lat, sf.Lon, 9)
	if !hasPrefix(gh, "9q8yy") {
		t.Fatalf("expected SF geohash prefix 9q8yy, got %q", gh)
	}
	decodedPt, bbox, err := geo.DecodeGeohash(gh)
	if err != nil {
		t.Fatalf("DecodeGeohash: %v", err)
	}
	if !bbox.Contains(sf) || geo.HaversineMeters(sf, decodedPt) > 10.0 {
		t.Fatalf("expected decoded geohash center within 10m of SF, got %+v (bbox=%+v)", decodedPt, bbox)
	}
	neighbors, err := geo.GeohashNeighbors(gh)
	if err != nil {
		t.Fatalf("GeohashNeighbors: %v", err)
	}
	for i, nb := range neighbors {
		if len(nb) != 9 || nb == gh {
			t.Fatalf("invalid neighbor[%d]=%q for %q", i, nb, gh)
		}
	}

	// 3. S2-style 64-bit Hilbert curve CellID hierarchy
	cell16 := geo.PointToCellID(sf, 16)
	if cell16.Level() != 16 {
		t.Fatalf("expected CellID level 16, got %d", cell16.Level())
	}
	parent8 := cell16.Parent(8)
	if parent8.Level() != 8 {
		t.Fatalf("expected parent CellID level 8, got %d", parent8.Level())
	}
	if cell16 < parent8.RangeMin() || cell16 > parent8.RangeMax() {
		t.Fatalf("expected child cell16 (%x) within parent8 range [%x, %x]", cell16, parent8.RangeMin(), parent8.RangeMax())
	}
	cellCenter := geo.CellIDToPoint(cell16)
	if geo.HaversineMeters(sf, cellCenter) > 500.0 {
		t.Fatalf("expected level-16 cell center within 500m of SF, got %f m (%+v)", geo.HaversineMeters(sf, cellCenter), cellCenter)
	}

	// 4. 2D R-Tree with >100 points triggering node splits, radius search, k-nearest, and polygon containment with hole exclusion
	eng := geo.NewEngine()
	for i := 0; i < 120; i++ {
		lat := 37.70 + float64(i%12)*0.01
		lon := -122.50 + float64(i/12)*0.01
		if err := eng.Tree.Upsert(geo.SpatialItem{
			ID:       fmt.Sprintf("node_%03d", i),
			Point:    geo.Point{Lat: lat, Lon: lon},
			TenantID: "tenant-sf",
		}); err != nil {
			t.Fatalf("Upsert node_%03d: %v", i, err)
		}
	}
	if eng.Tree.Count() != 120 {
		t.Fatalf("expected 120 items in R-Tree, got %d", eng.Tree.Count())
	}

	// Insert explicit landmarks in SF
	ferryBuilding := geo.Point{Lat: 37.7955, Lon: -122.3937}
	unionSquare := geo.Point{Lat: 37.7879, Lon: -122.4075}
	goldenGate := geo.Point{Lat: 37.8199, Lon: -122.4783}

	_ = eng.Tree.Upsert(geo.SpatialItem{ID: "ferry_building", Point: ferryBuilding, TenantID: "tenant-sf"})
	_ = eng.Tree.Upsert(geo.SpatialItem{ID: "union_square", Point: unionSquare, TenantID: "tenant-sf"})
	_ = eng.Tree.Upsert(geo.SpatialItem{ID: "golden_gate", Point: goldenGate, TenantID: "tenant-sf"})

	nearFerry := eng.Tree.SearchRadius(ferryBuilding, 2000.0, true, "tenant-sf")
	if len(nearFerry) < 2 || nearFerry[0].Item.ID != "ferry_building" {
		t.Fatalf("expected ferry_building as closest hit within 2km, got %+v", nearFerry)
	}
	foundUnion := false
	for _, h := range nearFerry {
		if h.Item.ID == "union_square" {
			foundUnion = true
		}
		if h.Item.ID == "golden_gate" {
			t.Fatalf("did not expect golden_gate (~8km away) inside 2km radius of ferry_building")
		}
	}
	if !foundUnion {
		t.Fatalf("expected union_square (~1.48km away) inside 2km radius of ferry_building")
	}

	// Polygon with an exclusion hole around union_square
	poly := geo.Polygon{
		Exterior: []geo.Point{
			{Lat: 37.7800, Lon: -122.4200},
			{Lat: 37.8050, Lon: -122.4200},
			{Lat: 37.8050, Lon: -122.3850},
			{Lat: 37.7800, Lon: -122.3850},
		},
		Holes: [][]geo.Point{
			{
				{Lat: 37.7860, Lon: -122.4100},
				{Lat: 37.7900, Lon: -122.4100},
				{Lat: 37.7900, Lon: -122.4050},
				{Lat: 37.7860, Lon: -122.4050},
			},
		},
	}
	polyHits := eng.Tree.SearchPolygon(poly, "tenant-sf")
	hasFerryInPoly := false
	for _, it := range polyHits {
		if it.ID == "ferry_building" {
			hasFerryInPoly = true
		}
		if it.ID == "union_square" {
			t.Fatalf("expected union_square to be excluded by polygon interior hole!")
		}
	}
	if !hasFerryInPoly {
		t.Fatalf("expected ferry_building inside exterior polygon")
	}

	// 5. Real-Time Geofence Enter & Exit Transitions
	var transitions []geo.GeofenceTransition
	eng.OnGeofenceTransition(func(tr geo.GeofenceTransition) {
		transitions = append(transitions, tr)
	})
	if err := eng.RegisterGeofence(geo.Geofence{
		ID:           "gf_downtown",
		Name:         "Downtown Delivery Zone",
		TenantID:     "tenant-sf",
		Kind:         "circle",
		Center:       ferryBuilding,
		RadiusMeters: 1000.0,
	}); err != nil {
		t.Fatalf("RegisterGeofence: %v", err)
	}

	// Step A: Vehicle starts outside geofence (at Golden Gate) -> 0 transitions
	tr1, err := eng.TrackPosition("courier_1", goldenGate, "tenant-sf", map[string]any{"speed_kmh": 45})
	if err != nil || len(tr1) != 0 {
		t.Fatalf("expected 0 transitions when starting outside geofence, got %+v (err=%v)", tr1, err)
	}

	// Step B: Vehicle moves inside geofence (at Ferry Building) -> "enter" transition!
	tr2, err := eng.TrackPosition("courier_1", ferryBuilding, "tenant-sf", map[string]any{"speed_kmh": 15})
	if err != nil || len(tr2) != 1 || tr2[0].Transition != "enter" || tr2[0].GeofenceID != "gf_downtown" {
		t.Fatalf("expected 1 'enter' transition into gf_downtown, got %+v (err=%v)", tr2, err)
	}

	// Step C: Vehicle moves back outside geofence (to Union Square, ~1.48km > 1000m) -> "exit" transition!
	tr3, err := eng.TrackPosition("courier_1", unionSquare, "tenant-sf", map[string]any{"speed_kmh": 30})
	if err != nil || len(tr3) != 1 || tr3[0].Transition != "exit" || tr3[0].GeofenceID != "gf_downtown" {
		t.Fatalf("expected 1 'exit' transition from gf_downtown, got %+v (err=%v)", tr3, err)
	}
	if len(transitions) != 2 || transitions[0].Transition != "enter" || transitions[1].Transition != "exit" {
		t.Fatalf("expected listener to receive [enter, exit], got %+v", transitions)
	}
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}
