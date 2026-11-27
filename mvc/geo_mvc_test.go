package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/geo"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

type mvcFleetVehicle struct {
	ID              string         `db:"id,primary" json:"id"`
	TenantID        string         `db:"tenant_id,rls" json:"tenant_id"`
	Callsign        string         `db:"callsign,required" json:"callsign"`
	Location        store.GeoPoint `db:"location,geo,geohash=location_geohash" json:"location"`
	LocationGeohash string         `db:"location_geohash,index" json:"location_geohash"`
}

func (mvcFleetVehicle) TableName() string { return "fleet_vehicles" }

func TestMVCGeospatialRTreeEloquentGeoQueriesAndLiveGeofenceTransitionsAcrossHTTP_WS_TCP_UDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo Geo MVC Test")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	if err := store.AutoMigrate[mvcFleetVehicle](ctx, app.DB); err != nil {
		t.Fatalf("AutoMigrate[mvcFleetVehicle]: %v", err)
	}
	if err := mvc.ObserveGeo[mvcFleetVehicle](app); err != nil {
		t.Fatalf("ObserveGeo[mvcFleetVehicle]: %v", err)
	}

	addr := app.UnifiedServer.Addr()
	baseURL := "http://" + addr
	wsLiveURL := "ws://" + addr + "/ws/live"
	wsUnifiedURL := "ws://" + addr + "/ws"

	// 1. Register a circular geofence over HTTP POST /api/geo/geofences
	circleFenceBody, _ := json.Marshal(map[string]any{
		"id":            "fence_ferry_circle",
		"name":          "SF Ferry Plaza 1km Zone",
		"kind":          "circle",
		"lat":           37.7955,
		"lon":           -122.3937,
		"radius_meters": 1000.0,
	})
	resp, err := http.Post(baseURL+"/api/geo/geofences", "application/json", bytes.NewReader(circleFenceBody))
	if err != nil {
		t.Fatalf("POST /api/geo/geofences: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK registering circle geofence, got %d", resp.StatusCode)
	}

	// 2. Register a polygonal geofence over TCP Envelope v1 (GEO.GEOFENCE.REGISTER)
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer func() { _ = tcpClient.Close() }()

	var tcpFenceReply struct {
		Geofence geo.Geofence `json:"geofence"`
		Total    int          `json:"total"`
	}
	if _, err := tcpClient.CallJSON(ctx, "GEO.GEOFENCE.REGISTER", map[string]any{
		"id":   "fence_downtown_poly",
		"name": "SF Downtown Polygon",
		"kind": "polygon",
		"polygon": [][2]float64{
			{37.8050, -122.4150},
			{37.8050, -122.3850},
			{37.7850, -122.3850},
			{37.7850, -122.4150},
		},
	}, &tcpFenceReply); err != nil {
		t.Fatalf("TCP GEO.GEOFENCE.REGISTER: %v", err)
	}
	if tcpFenceReply.Total != 2 {
		t.Fatalf("expected 2 total registered geofences, got %d", tcpFenceReply.Total)
	}

	// 3. Connect a WebSocket client to /ws/live to receive real-time geofence enter/exit transitions
	liveWS, err := realtime.DialWebSocket(ctx, wsLiveURL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live: %v", err)
	}
	defer func() { _ = liveWS.Close() }()

	liveEventsCh := make(chan geo.GeofenceTransition, 16)
	go func() {
		for {
			var env struct {
				Type    string `json:"type"`
				Payload struct {
					Event   string                 `json:"event"`
					Payload geo.GeofenceTransition `json:"payload"`
				} `json:"payload"`
			}
			if rerr := liveWS.ReadJSON(&env); rerr != nil {
				return
			}
			if env.Type == "event" && (env.Payload.Event == "geofence.enter" || env.Payload.Event == "geofence.exit") {
				liveEventsCh <- env.Payload.Payload
			}
		}
	}()

	acmeCtx := store.WithTenant(ctx, "acme")

	// 4. Create vehicle veh_1 outside the geofences (Daly City: 37.7050, -122.4619)
	veh1 := mvcFleetVehicle{
		ID:       "veh_1",
		Callsign: "ALPHA-1",
		Location: store.NewGeoPoint(37.7050, -122.4619),
	}
	if err := store.Model[mvcFleetVehicle](app.DB).Create(acmeCtx, &veh1); err != nil {
		t.Fatalf("Create veh_1: %v", err)
	}
	if !strings.HasPrefix(veh1.LocationGeohash, "9q8") {
		t.Fatalf("expected auto-computed geohash starting with 9q8 on veh_1, got %q", veh1.LocationGeohash)
	}

	// 5. Update veh_1 via Eloquent into the SF Ferry Building geofence (37.7955, -122.3937)
	// This commits to store.DB -> fires ModelEvents AfterCommit -> updates app.Geo R-Tree -> triggers geofence.enter over /ws/live!
	if _, err := store.Model[mvcFleetVehicle](app.DB).Update(acmeCtx, "veh_1", map[string]any{
		"location": store.NewGeoPoint(37.7955, -122.3937),
	}); err != nil {
		t.Fatalf("Update veh_1 into geofence: %v", err)
	}

	var enterEv geo.GeofenceTransition
	select {
	case enterEv = <-liveEventsCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for real-time geofence.enter event over /ws/live")
	}
	if enterEv.Transition != "enter" || enterEv.EntityID != "veh_1" {
		t.Fatalf("expected enter transition for veh_1 over /ws/live, got %+v", enterEv)
	}

	// 6. Update veh_1 via Eloquent outside the SF geofences to Oakland (37.7952, -122.2791) -> triggers geofence.exit over /ws/live!
	if _, err := store.Model[mvcFleetVehicle](app.DB).Update(acmeCtx, "veh_1", map[string]any{
		"location": store.NewGeoPoint(37.7952, -122.2791),
	}); err != nil {
		t.Fatalf("Update veh_1 out of geofence: %v", err)
	}

	var exitEv geo.GeofenceTransition
	deadline := time.After(3 * time.Second)
	for exitEv.Transition != "exit" {
		select {
		case ev := <-liveEventsCh:
			if ev.Transition == "exit" && ev.EntityID == "veh_1" {
				exitEv = ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for real-time geofence.exit event over /ws/live")
		}
	}

	// 7. Insert more vehicles and test Eloquent WhereWithinRadius, WhereInPolygon, and OrderByDistance
	moreVehicles := []mvcFleetVehicle{
		{ID: "veh_2", Callsign: "BRAVO-2", Location: store.NewGeoPoint(37.7950, -122.3940)},   // SF Ferry
		{ID: "veh_3", Callsign: "CHARLIE-3", Location: store.NewGeoPoint(37.7785, -122.4056)}, // SF SoMa
		{ID: "veh_4", Callsign: "DELTA-4", Location: store.NewGeoPoint(37.3639, -121.9289)},   // San Jose
	}
	for i := range moreVehicles {
		if err := store.Model[mvcFleetVehicle](app.DB).Create(acmeCtx, &moreVehicles[i]); err != nil {
			t.Fatalf("Create %s: %v", moreVehicles[i].ID, err)
		}
	}

	sfNearby, err := store.Model[mvcFleetVehicle](app.DB).
		WhereWithinRadius("location", 37.7955, -122.3937, 5000).
		OrderByDistance("location", 37.7955, -122.3937).
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("Eloquent WhereWithinRadius + OrderByDistance: %v", err)
	}
	if len(sfNearby) != 2 || sfNearby[0].ID != "veh_2" || sfNearby[1].ID != "veh_3" {
		t.Fatalf("expected [veh_2, veh_3] within 5km of SF Ferry Building, got %+v", sfNearby)
	}

	// 8. Verify WebSocket UnifiedServer actions (geo.search.knn)
	wsClient, err := rawunified.DialWS(ctx, wsUnifiedURL, rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS /ws: %v", err)
	}
	defer func() { _ = wsClient.Close(rawunified.CloseNormalClosure, "done") }()

	wsEnv, err := wsClient.Call(ctx, "geo.search.knn", map[string]any{
		"lat":               37.7955,
		"lon":               -122.3937,
		"k":                 2,
		"max_radius_meters": 25000,
	})
	if err != nil {
		t.Fatalf("wsClient.Call geo.search.knn: %v", err)
	}
	var knnPayload struct {
		Hits  []geo.SpatialDistanceHit `json:"hits"`
		Total int                      `json:"total"`
	}
	if err := json.Unmarshal(wsEnv.Payload, &knnPayload); err != nil || knnPayload.Total != 2 {
		t.Fatalf("expected 2 K-nearest hits over WS, got total=%d err=%v", knnPayload.Total, err)
	}
	if knnPayload.Hits[0].Item.ID != "veh_2" {
		t.Fatalf("expected nearest hit veh_2, got %s", knnPayload.Hits[0].Item.ID)
	}

	// 9. Verify TCP GEO.SEARCH.RADIUS (with Vincenty ellipsoid) and GEO.ENCODE
	var tcpRadiusReply struct {
		Hits  []geo.SpatialDistanceHit `json:"hits"`
		Total int                      `json:"total"`
	}
	if _, err := tcpClient.CallJSON(ctx, "GEO.SEARCH.RADIUS", map[string]any{
		"lat":           37.7955,
		"lon":           -122.3937,
		"radius_meters": 15000,
		"vincenty":      true,
	}, &tcpRadiusReply); err != nil {
		t.Fatalf("TCP GEO.SEARCH.RADIUS: %v", err)
	}
	if tcpRadiusReply.Total != 3 { // veh_2 (Ferry), veh_3 (SoMa), veh_1 (Oakland)
		t.Fatalf("expected 3 vehicles within 15km Vincenty radius over TCP, got %d", tcpRadiusReply.Total)
	}

	var tcpEncodeReply struct {
		Point             geo.Point `json:"point"`
		Geohash           string    `json:"geohash"`
		GeohashNeighbors  [8]string `json:"geohash_neighbors"`
		S2CellID          uint64    `json:"s2_cell_id"`
		S2Token           string    `json:"s2_token"`
		S2Level           int       `json:"s2_level"`
		S2Face            int       `json:"s2_face"`
		S2Center          geo.Point `json:"s2_center"`
		HaversineMeters   float64   `json:"haversine_meters"`
		VincentyMeters    float64   `json:"vincenty_meters"`
		InitialBearingDeg float64   `json:"initial_bearing_deg"`
	}
	if _, err := tcpClient.CallJSON(ctx, "GEO.ENCODE", map[string]any{
		"lat":        37.7955,
		"lon":        -122.3937,
		"precision":  9,
		"level":      16,
		"target_lat": 37.7785,
		"target_lon": -122.4056,
	}, &tcpEncodeReply); err != nil {
		t.Fatalf("TCP GEO.ENCODE: %v", err)
	}
	if !strings.HasPrefix(tcpEncodeReply.Geohash, "9q8z") || tcpEncodeReply.S2CellID == 0 || tcpEncodeReply.VincentyMeters < 1500 {
		t.Fatalf("unexpected TCP GEO.ENCODE response: %+v", tcpEncodeReply)
	}

	// 10. Verify UDP Envelope v1 (GEO.TRACK)
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpClient.Close() }()

	var udpTrackReply struct {
		Item        geo.SpatialItem          `json:"item"`
		Transitions []geo.GeofenceTransition `json:"transitions"`
	}
	if _, err := udpClient.CallJSON(ctx, "GEO.TRACK", map[string]any{
		"id":  "drone_udp_1",
		"lat": 37.7955,
		"lon": -122.3937,
		"meta": map[string]any{
			"altitude_m": 120,
		},
	}, &udpTrackReply); err != nil {
		t.Fatalf("UDP GEO.TRACK: %v", err)
	}
	if udpTrackReply.Item.ID != "drone_udp_1" || len(udpTrackReply.Transitions) < 1 {
		t.Fatalf("expected drone_udp_1 to enter geofences over UDP GEO.TRACK, got %+v", udpTrackReply)
	}
}
