package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/geo"
)

type GeoShowcaseReport struct {
	SFToNYHaversineMeters float64                  `json:"sf_to_ny_haversine_meters"`
	SFToNYVincentyMeters  float64                  `json:"sf_to_ny_vincenty_meters"`
	SFGeohash             string                   `json:"sf_geohash"`
	SFCellToken           string                   `json:"sf_cell_token"`
	RadiusHits            int                      `json:"radius_hits"`
	GeofenceTransitions   []geo.GeofenceTransition `json:"geofence_transitions"`
}

func RunShowcase() (*GeoShowcaseReport, error) {
	sf := geo.Point{Lat: 37.7749, Lon: -122.4194}
	ny := geo.Point{Lat: 40.7128, Lon: -74.0060}

	eng := geo.NewEngine()
	_ = eng.Tree.Upsert(geo.SpatialItem{ID: "hub_sf", Point: sf})
	_ = eng.Tree.Upsert(geo.SpatialItem{ID: "hub_mission", Point: geo.Point{Lat: 37.7599, Lon: -122.4148}})

	if err := eng.RegisterGeofence(geo.Geofence{
		ID:           "gf_sf_core",
		Name:         "SF Core Hub",
		Kind:         "circle",
		Center:       sf,
		RadiusMeters: 1500.0,
	}); err != nil {
		return nil, err
	}

	var allTransitions []geo.GeofenceTransition
	tr1, _ := eng.TrackPosition("van_1", geo.Point{Lat: 37.7000, Lon: -122.4500}, "", nil)
	allTransitions = append(allTransitions, tr1...)
	tr2, _ := eng.TrackPosition("van_1", sf, "", nil)
	allTransitions = append(allTransitions, tr2...)
	tr3, _ := eng.TrackPosition("van_1", geo.Point{Lat: 37.7000, Lon: -122.4500}, "", nil)
	allTransitions = append(allTransitions, tr3...)

	hits := eng.Tree.SearchRadius(sf, 5000.0, true)
	return &GeoShowcaseReport{
		SFToNYHaversineMeters: geo.HaversineMeters(sf, ny),
		SFToNYVincentyMeters:  geo.VincentyMeters(sf, ny),
		SFGeohash:             geo.EncodeGeohash(sf.Lat, sf.Lon, 9),
		SFCellToken:           geo.PointToCellID(sf, 16).Token(),
		RadiusHits:            len(hits),
		GeofenceTransitions:   allTransitions,
	}, nil
}

func main() {
	rep, err := RunShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "geo-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
