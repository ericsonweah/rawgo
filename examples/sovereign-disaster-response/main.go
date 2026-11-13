package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/geo"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/queueing"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// DisasterResponseReport summarizes the multi-domain disaster response verification pipeline.
type DisasterResponseReport struct {
	IncidentID                string   `json:"incident_id"`
	ShelterCount              int      `json:"shelter_count"`
	DelaunayTriangleCount     int      `json:"delaunay_triangle_count"`
	VoronoiEdgeCount          int      `json:"voronoi_edge_count"`
	ConvexHullVertices        int      `json:"convex_hull_vertices"`
	EmptyCircleVerified       bool     `json:"empty_circle_verified"`
	NearestVoronoiShelter     string   `json:"nearest_voronoi_shelter"`
	NearestShelterDistanceKm  float64  `json:"nearest_shelter_distance_km"`
	FloodZoneRayCastContained bool     `json:"flood_zone_ray_cast_contained"`
	GeohashPrecision8         string   `json:"geohash_precision_8"`
	TriageServers             int      `json:"triage_servers"`
	TriageUtilizationRho      float64  `json:"triage_utilization_rho"`
	ErlangCWaitProb           float64  `json:"erlang_c_wait_prob"`
	ExpectedTriageWaitMinutes float64  `json:"expected_triage_wait_minutes"`
	EvacClearanceHowPoly      string   `json:"evac_clearance_how_poly"`
	BridgeCollapseInvalidated []string `json:"bridge_collapse_invalidated"`
	SurvivingEvacCorridors    []string `json:"surviving_evac_corridors"`
	SatComBlocksK             int      `json:"satcom_blocks_k"`
	SatComPeelSteps           int      `json:"satcom_peel_steps"`
	SatComGaussSteps          int      `json:"satcom_gauss_steps"`
	SatComRecoveredExact      bool     `json:"satcom_recovered_exact"`
	HammingCorrectedSyndrome  uint8    `json:"hamming_corrected_syndrome"`
	ImportMapCSPHash          string   `json:"import_map_csp_hash"`
}

// RunDisasterResponsePipeline executes the sovereign disaster response and emergency triage pipeline.
func RunDisasterResponsePipeline() (*DisasterResponseReport, error) {
	// 1. Geospatial Emergency Shelter Network & Bowyer-Watson Delaunay / Voronoi Mesh
	shelters := []geo.GeoSite2D{
		{ID: "SHELTER-ALPHA-NORTH", X: -122.2712, Y: 37.8044},
		{ID: "SHELTER-BRAVO-CENTRAL", X: -122.4194, Y: 37.7749},
		{ID: "SHELTER-CHARLIE-EAST", X: -122.1800, Y: 37.7510},
		{ID: "SHELTER-DELTA-SOUTH", X: -122.4702, Y: 37.6879},
		{ID: "SHELTER-ECHO-WEST", X: -122.5000, Y: 37.7600},
		{ID: "SHELTER-FOXTROT-BAY", X: -122.3700, Y: 37.8270},
		{ID: "SHELTER-GULF-HILLS", X: -122.3100, Y: 37.7200},
	}
	incidentQuery := geo.GeoSite2D{
		ID: "INCIDENT-ZONE-EPICENTER",
		X:  -122.4100,
		Y:  37.7790,
	}

	voronoiReport := geo.BuildGeoDelaunayVoronoiMesh(shelters, incidentQuery)

	// Full Delaunay + Dual Voronoi edge and Convex Hull decomposition via `primitives/delaunay`
	delaunayPts := make([]delaunay.Point2D, len(shelters))
	for i, s := range shelters {
		delaunayPts[i] = delaunay.Point2D{ID: s.ID, X: s.X, Y: s.Y}
	}
	delRes, err := delaunay.TriangulateBowyerWatson(delaunayPts)
	if err != nil {
		return nil, fmt.Errorf("delaunay triangulation failed: %w", err)
	}

	// Great-circle Haversine distance (km) from incident epicenter to nearest Voronoi shelter
	nearestDistKm := geo.HaversineMeters(
		geo.Point{Lat: incidentQuery.Y, Lon: incidentQuery.X},
		geo.Point{Lat: 37.7749, Lon: -122.4194},
	) / 1000.0
	geohash8 := geo.EncodeGeohash(incidentQuery.Y, incidentQuery.X, 8)

	// 2. Flood-Zone Containment Check via Exact Jordan Curve Ray-Casting (`delaunay.PointInPolygon`)
	floodPolygon := []delaunay.Point2D{
		{X: -122.4500, Y: 37.7500},
		{X: -122.3800, Y: 37.7500},
		{X: -122.3800, Y: 37.8000},
		{X: -122.4500, Y: 37.8000},
	}
	inFloodZone := delaunay.PointInPolygon(delaunay.Point2D{
		X: incidentQuery.X,
		Y: incidentQuery.Y,
	}, floodPolygon)

	// 3. Emergency Medical Triage Surge Capacity via Erlang-C M/M/c Queueing (`primitives/queueing`)
	// Arrival rate: 42 casualties/hour (0.70/min); Service rate per surgical trauma team: 0.12/min; c = 8 teams
	mmcMetrics, err := queueing.EvaluateMMcQueue(0.70, 0.12, 8)
	if err != nil {
		return nil, fmt.Errorf("triage M/M/c evaluation failed: %w", err)
	}

	// 4. Stratified Datalog Provenance & Counterfactual Bridge-Collapse Auditing (`primitives/provenance`)
	baseFacts := []provenance.BaseFact{
		{Predicate: "corridor_open", Args: []string{"sector_a", "bridge_bay_1"}, Token: "sensor_bridge_bay1"},
		{Predicate: "road_clear", Args: []string{"bridge_bay_1", "shelter_bravo_central"}, Token: "drone_recon_bravo"},
		{Predicate: "corridor_open", Args: []string{"sector_a", "causeway_north"}, Token: "sensor_causeway_north"},
		{Predicate: "road_clear", Args: []string{"causeway_north", "shelter_bravo_central"}, Token: "sat_sar_north"},
		{Predicate: "hazard_alert", Args: []string{"bridge_old_pier"}, Token: "seismic_gauge_9"},
	}
	rules := []provenance.Rule{
		{
			ID:   "r_evac_route",
			Head: provenance.Atom{Predicate: "evac_route", Args: []string{"?sector", "?hub", "?shelter"}},
			Body: []provenance.Literal{
				{Predicate: "corridor_open", Args: []string{"?sector", "?hub"}},
				{Predicate: "road_clear", Args: []string{"?hub", "?shelter"}},
				{Predicate: "hazard_alert", Args: []string{"?hub"}, Negated: true},
			},
		},
		{
			ID:   "r_evac_clearance",
			Head: provenance.Atom{Predicate: "evac_clearance", Args: []string{"?sector", "?shelter"}},
			Body: []provenance.Literal{
				{Predicate: "evac_route", Args: []string{"?sector", "?hub", "?shelter"}},
			},
		},
	}

	provRes, err := provenance.EvaluateStratifiedWithProvenance(baseFacts, rules)
	if err != nil {
		return nil, fmt.Errorf("provenance evaluation failed: %w", err)
	}
	clearanceFact := provRes.Facts["evac_clearance(sector_a,shelter_bravo_central)"]

	// Counterfactual: What if bridge_bay_1 collapses (token "sensor_bridge_bay1" revoked)?
	cfBridgeCollapse := provenance.EvaluateCounterfactualDeletion(provRes, []string{"sensor_bridge_bay1"})

	// 5. Rateless Luby Transform (LT) Fountain SatCom Telemetry Broadcast over Lossy Link (`primitives/fountain`)
	satPayload := []byte("EOC-DIRECTIVE-2026: EVACUATE SECTOR-A TO SHELTER-BRAVO-CENTRAL VIA CAUSEWAY-NORTH; TRAUMA TEAMS=8 ONLINE.")
	ltEnc, err := fountain.NewLTEncoder(satPayload, 16, 0.1, 0.05)
	if err != nil {
		return nil, fmt.Errorf("fountain LT encoder failed: %w", err)
	}
	ltDec, err := fountain.NewLTDecoder(ltEnc.K, ltEnc.BlockSize, ltEnc.OrigLen)
	if err != nil {
		return nil, fmt.Errorf("fountain LT decoder failed: %w", err)
	}

	// Simulate 33% packet erasure over geostationary satellite link
	for seq := uint64(1); seq <= 80; seq++ {
		drop := ltEnc.NextDroplet(seq)
		if seq%3 == 0 {
			continue // 33% packet drop
		}
		if ltDec.Absorb(drop) {
			break
		}
	}
	recoveredBytes, err := ltDec.Reconstruct()
	if err != nil {
		return nil, fmt.Errorf("fountain LT decode failed: %w", err)
	}

	// Hamming(7,4) beacon header single-bit error correction check
	cw := fountain.Hamming74Encode(0x0B)
	corrupted := cw ^ (1 << 3) // flip bit 4 (1-indexed)
	_, syndrome, _ := fountain.Hamming74DecodeWithSyndrome(corrupted)

	return &DisasterResponseReport{
		IncidentID:                "EOC-QUAKE-2026-SFBAY",
		ShelterCount:              len(shelters),
		DelaunayTriangleCount:     voronoiReport.TriangleCount,
		VoronoiEdgeCount:          len(delRes.VoronoiEdges),
		ConvexHullVertices:        len(delRes.ConvexHull.Vertices),
		EmptyCircleVerified:       voronoiReport.EmptyCircleVerified && delRes.EmptyCircleVerified,
		NearestVoronoiShelter:     voronoiReport.NearestSiteID,
		NearestShelterDistanceKm:  nearestDistKm,
		FloodZoneRayCastContained: inFloodZone,
		GeohashPrecision8:         geohash8,
		TriageServers:             mmcMetrics.Servers,
		TriageUtilizationRho:      mmcMetrics.Utilization,
		ErlangCWaitProb:           mmcMetrics.ErlangC,
		ExpectedTriageWaitMinutes: mmcMetrics.MeanWaitTime,
		EvacClearanceHowPoly:      clearanceFact.HowPolynomial,
		BridgeCollapseInvalidated: cfBridgeCollapse.InvalidatedKeys,
		SurvivingEvacCorridors:    cfBridgeCollapse.SurvivingKeys,
		SatComBlocksK:             ltEnc.K,
		SatComPeelSteps:           ltDec.PeelSteps,
		SatComGaussSteps:          ltDec.GaussSteps,
		SatComRecoveredExact:      string(recoveredBytes) == string(satPayload),
		HammingCorrectedSyndrome:  syndrome,
		ImportMapCSPHash:          view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewDisasterResponseRouter builds the HTTP router for the Sovereign Geospatial Disaster Response Center.
func NewDisasterResponseRouter() *router.Router {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "sovereign-disaster-response",
		})
	})

	r.Get("/api/v1/disaster/status", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunDisasterResponsePipeline()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/dashboard", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunDisasterResponsePipeline()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign Geospatial Disaster Response &amp; Voronoi Evacuation Command</title></head>
<body>
  <h1>Sovereign Geospatial Disaster Response &amp; Voronoi Evacuation Command</h1>
  <section id="voronoi-mesh">
    <h2>Bowyer-Watson Delaunay Triangulation &amp; Dual Voronoi Evacuation Mesh</h2>
    <p>Incident: <strong>%s</strong> (Geohash: <code>%s</code> | CSP: <code>%s</code>)</p>
    <p>Triangles: %d | Voronoi Edges: %d | Empty Circumcircle Verified: %v</p>
    <p>Nearest Voronoi Shelter: <strong>%s</strong> (%.3f km) | Flood Polygon Contained: %v</p>
  </section>
  <section id="triage-provenance">
    <h2>Erlang-C Trauma Triage &amp; Provenance Semiring Evacuation Audit</h2>
    <p>Trauma Servers: %d | Erlang-C Wait Prob: %.4f | Mean Queue Wait: %.2f min</p>
    <p>Evacuation Clearance How-Polynomial: <code>%s</code></p>
  </section>
</body>
</html>`,
			rep.IncidentID,
			rep.GeohashPrecision8,
			rep.ImportMapCSPHash[:18],
			rep.DelaunayTriangleCount,
			rep.VoronoiEdgeCount,
			rep.EmptyCircleVerified,
			rep.NearestVoronoiShelter,
			rep.NearestShelterDistanceKm,
			rep.FloodZoneRayCastContained,
			rep.TriageServers,
			rep.ErlangCWaitProb,
			rep.ExpectedTriageWaitMinutes,
			rep.EvacClearanceHowPoly,
		)
	})

	return r
}

func main() {
	rep, err := RunDisasterResponsePipeline()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
