package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/geo"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// GeoModelMapping configures how an Eloquent model table maps to the MVC GeoEngine.
type GeoModelMapping struct {
	Table       string
	GeoColumn   string
	IDPrefix    string
	MetaColumns []string
}

// GeoObserveOption customizes ObserveGeo[T].
type GeoObserveOption func(*GeoModelMapping)

// WithGeoColumn overrides the coordinate column name for ObserveGeo[T].
func WithGeoColumn(column string) GeoObserveOption {
	return func(m *GeoModelMapping) {
		m.GeoColumn = strings.TrimSpace(column)
	}
}

// WithGeoIDPrefix sets an optional prefix (such as "vehicle:") prepended to model IDs in the R-Tree.
func WithGeoIDPrefix(prefix string) GeoObserveOption {
	return func(m *GeoModelMapping) {
		m.IDPrefix = strings.TrimSpace(prefix)
	}
}

// GeoEngine integrates primitives/geo (2D R-Tree, Geohash, S2 CellID, Haversine/Vincenty geodesic queries,
// and real-time Geofence enter/exit transitions) with Eloquent db:"geo" models, /ws/live WebSocket streaming,
// and the UnifiedServer across HTTP, WebSocket, TCP, and UDP.
type GeoEngine struct {
	app         *App
	Engine      *geo.Engine
	mu          sync.RWMutex
	mappings    map[string]GeoModelMapping
	transitions []geo.GeofenceTransition
	maxHistory  int
}

func (app *App) configureGeoIntegration() error {
	if app == nil {
		return nil
	}
	eng := &GeoEngine{
		app:         app,
		Engine:      geo.NewEngine(),
		mappings:    make(map[string]GeoModelMapping),
		transitions: make([]geo.GeofenceTransition, 0, 128),
		maxHistory:  512,
	}

	eng.Engine.OnGeofenceTransition(func(ev geo.GeofenceTransition) {
		eng.recordTransition(ev)
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_geo_geofence_transitions_total").Inc()
			app.Metrics.Counter("rawgo_geo_geofence_" + ev.Transition + "_total").Inc()
		}
		if app.Events != nil {
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:    "geo.geofence." + ev.Transition,
				Source:  "geo",
				Payload: ev,
				Metadata: map[string]any{
					"geofence_id":   ev.GeofenceID,
					"geofence_name": ev.GeofenceName,
					"entity_id":     ev.EntityID,
					"tenant_id":     ev.TenantID,
					"transition":    ev.Transition,
				},
			})
		}
		if app.Live != nil {
			app.Live.BroadcastEvent("geofence."+ev.Transition, ev)
			app.Live.BroadcastEvent("geofence.transition", ev)
			app.Live.BroadcastRoom("geo:geofences", "event", map[string]any{
				"event":   "geofence." + ev.Transition,
				"payload": ev,
			})
			if ev.GeofenceID != "" {
				app.Live.BroadcastRoom("geo:geofence:"+ev.GeofenceID, "event", map[string]any{
					"event":   "geofence." + ev.Transition,
					"payload": ev,
				})
			}
		}
		if app.Realtime != nil {
			_, _ = app.PublishLiveEnvelope(context.Background(), "geo:geofences", "geofence."+ev.Transition, ev.GeofenceID, ev)
			if ev.GeofenceID != "" {
				_, _ = app.PublishLiveEnvelope(context.Background(), "geo:geofence:"+ev.GeofenceID, "geofence."+ev.Transition, ev.GeofenceID, ev)
			}
		}
	})

	if app.DB != nil && app.DB.ModelEvents() != nil {
		app.DB.ModelEvents().Subscribe("eloquent.*", func(_ context.Context, mev store.ModelEvent) {
			eng.handleModelEvent(mev)
		})
	}

	app.Geo = eng

	// Register reusable MVC business operations
	app.RegisterOperation("geo.track", func(_ context.Context, a *App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		if id == "" {
			id, _ = input["entity_id"].(string)
		}
		if id == "" {
			id, _ = input["object_id"].(string)
		}
		lat := parseGeoFloat(input["lat"])
		lon := parseGeoFloat(input["lon"])
		meta, _ := input["meta"].(map[string]any)
		events, err := a.Geo.TrackPosition(id, lat, lon, meta)
		if err != nil {
			return nil, err
		}
		item, _ := a.Geo.Get(id)
		return map[string]any{
			"item":        item,
			"transitions": events,
		}, nil
	})
	app.RegisterOperation("geo.search.radius", func(_ context.Context, a *App, input map[string]any) (any, error) {
		lat := parseGeoFloat(input["lat"])
		lon := parseGeoFloat(input["lon"])
		radius := parseGeoFloat(input["radius_meters"])
		if radius <= 0 {
			radius = parseGeoFloat(input["radius"])
		}
		hits := a.Geo.SearchRadius(geo.Point{Lat: lat, Lon: lon}, radius)
		return map[string]any{
			"hits":  hits,
			"total": len(hits),
		}, nil
	})

	return nil
}

func (g *GeoEngine) recordTransition(ev geo.GeofenceTransition) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.transitions) >= g.maxHistory {
		copy(g.transitions, g.transitions[1:])
		g.transitions[len(g.transitions)-1] = ev
	} else {
		g.transitions = append(g.transitions, ev)
	}
}

func (g *GeoEngine) handleModelEvent(mev store.ModelEvent) {
	if g == nil || g.Engine == nil || mev.ModelID == "" {
		return
	}
	table := strings.TrimSpace(mev.Table)
	if strings.HasPrefix(table, "_rawgo_") {
		return
	}

	g.mu.RLock()
	mapping, hasMapping := g.mappings[table]
	g.mu.RUnlock()

	objID := mev.ModelID
	if hasMapping && mapping.IDPrefix != "" && !strings.HasPrefix(objID, mapping.IDPrefix) {
		objID = mapping.IDPrefix + objID
	}

	switch strings.ToLower(strings.TrimSpace(mev.Stage)) {
	case "deleted", "force_deleted":
		g.Delete(objID)
		return
	case "created", "updated", "restored":
		pt, ok := extractGeoPointFromModelMap(mev.Model, mapping.GeoColumn, hasMapping)
		if !ok || pt.IsZero() {
			return
		}
		meta := make(map[string]any, len(mev.Model)+2)
		for k, v := range mev.Model {
			meta[k] = v
		}
		meta["table"] = table
		if mev.TenantID != "" {
			meta["tenant_id"] = mev.TenantID
		}
		_, _ = g.TrackPosition(objID, pt.Lat, pt.Lon, meta)
	}
}

func extractGeoPointFromModelMap(m map[string]any, preferredCol string, hasMapping bool) (store.GeoPoint, bool) {
	if len(m) == 0 {
		return store.GeoPoint{}, false
	}
	if preferredCol != "" {
		if raw, ok := m[preferredCol]; ok && raw != nil {
			if pt, ok := store.ParseGeoPoint(raw); ok {
				return pt, true
			}
		}
	}
	for _, key := range []string{"location", "position", "coordinates", "coord", "point", "geo"} {
		if raw, ok := m[key]; ok && raw != nil {
			if pt, ok := store.ParseGeoPoint(raw); ok {
				return pt, true
			}
		}
	}
	if hasMapping {
		if pt, ok := store.ParseGeoPoint(m); ok {
			return pt, true
		}
	}
	return store.GeoPoint{}, false
}

// ObserveGeo registers model T with app.Geo so existing rows and all future Eloquent mutations on T
// automatically synchronize into the 2D R-Tree and evaluate real-time geofence transitions over /ws/live.
func ObserveGeo[T any](app *App, opts ...GeoObserveOption) error {
	if app == nil || app.Geo == nil || app.DB == nil {
		return nil
	}
	var zero T
	rt := reflect.TypeOf(zero)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	schema, err := store.BuildTableSchema[T]()
	if err != nil {
		return err
	}
	table := schema.Name
	geoCol := "location"
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		dbTag := sf.Tag.Get("db")
		if strings.Contains(strings.ToLower(dbTag), "geo") {
			parts := strings.Split(dbTag, ",")
			if col := strings.TrimSpace(parts[0]); col != "" && col != "geo" && !strings.Contains(col, "=") {
				geoCol = col
			} else {
				geoCol = strings.ToLower(sf.Name)
			}
			break
		}
	}
	mapping := GeoModelMapping{
		Table:     table,
		GeoColumn: geoCol,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&mapping)
		}
	}
	app.Geo.mu.Lock()
	app.Geo.mappings[table] = mapping
	app.Geo.mu.Unlock()

	// Backfill existing records from store.DB into the R-Tree
	ctx := store.WithRLSBypass(context.Background())
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if !tx.HasTable(table) {
			return nil
		}
		recs, err := tx.Query(table).All()
		if err != nil {
			return nil
		}
		for _, r := range recs {
			id := strings.TrimSpace(r.String("id"))
			if id == "" {
				continue
			}
			if mapping.IDPrefix != "" && !strings.HasPrefix(id, mapping.IDPrefix) {
				id = mapping.IDPrefix + id
			}
			pt, ok := extractGeoPointFromModelMap(map[string]any(r), mapping.GeoColumn, true)
			if !ok || pt.IsZero() {
				continue
			}
			meta := make(map[string]any, len(r)+1)
			for k, v := range r {
				meta[k] = v
			}
			meta["table"] = table
			_ = app.Geo.Upsert(geo.SpatialItem{
				ID:       id,
				Point:    geo.Point{Lat: pt.Lat, Lon: pt.Lon},
				TenantID: strings.TrimSpace(r.String("tenant_id")),
				Metadata: meta,
			})
		}
		return nil
	})
	return nil
}

// Upsert inserts or updates a SpatialItem in the 2D R-Tree.
func (g *GeoEngine) Upsert(item geo.SpatialItem) error {
	return g.Engine.Tree.Upsert(item)
}

// Delete removes a SpatialItem from the 2D R-Tree.
func (g *GeoEngine) Delete(id string) bool {
	return g.Engine.Tree.Delete(id)
}

// Get retrieves a SpatialItem by ID.
func (g *GeoEngine) Get(id string) (geo.SpatialItem, bool) {
	return g.Engine.Tree.Get(id)
}

// Count returns the number of indexed spatial items.
func (g *GeoEngine) Count() int {
	return g.Engine.Tree.Count()
}

// SearchBBox queries the 2D R-Tree for items within box.
func (g *GeoEngine) SearchBBox(box geo.BBox) []geo.SpatialItem {
	return g.Engine.Tree.SearchBBox(box)
}

// SearchRadius queries the 2D R-Tree for items within radiusMeters (Haversine) of center, sorted nearest-first.
func (g *GeoEngine) SearchRadius(center geo.Point, radiusMeters float64) []geo.SpatialDistanceHit {
	return g.Engine.Tree.SearchRadius(center, radiusMeters, false)
}

// SearchVincentyRadius queries the 2D R-Tree for items within radiusMeters (WGS-84 Vincenty ellipsoid) of center, sorted nearest-first.
func (g *GeoEngine) SearchVincentyRadius(center geo.Point, radiusMeters float64) []geo.SpatialDistanceHit {
	return g.Engine.Tree.SearchRadius(center, radiusMeters, true)
}

// SearchPolygon queries the 2D R-Tree for items inside poly.
func (g *GeoEngine) SearchPolygon(poly geo.Polygon) []geo.SpatialItem {
	return g.Engine.Tree.SearchPolygon(poly)
}

// KNearest returns the k closest items to center within maxRadiusMeters.
func (g *GeoEngine) KNearest(center geo.Point, k int, maxRadiusMeters float64) []geo.SpatialDistanceHit {
	return g.Engine.Tree.KNearest(center, k, maxRadiusMeters)
}

// RegisterGeofence registers a circular, polygonal, or bounding-box geofence.
func (g *GeoEngine) RegisterGeofence(fence geo.Geofence) error {
	return g.Engine.RegisterGeofence(fence)
}

// RemoveGeofence removes a registered geofence by ID.
func (g *GeoEngine) RemoveGeofence(id string) bool {
	return g.Engine.RemoveGeofence(id)
}

// ListGeofences returns all registered geofences.
func (g *GeoEngine) ListGeofences() []geo.Geofence {
	return g.Engine.ListGeofences()
}

// TrackPosition updates entityID's position in the 2D R-Tree and evaluates all geofences,
// emitting enter/exit transitions over /ws/live, SSE, and app.Events.
func (g *GeoEngine) TrackPosition(entityID string, lat, lon float64, meta map[string]any) ([]geo.GeofenceTransition, error) {
	var span *telemetry.Span
	if g.app != nil && g.app.Telemetry != nil {
		_, span = g.app.Telemetry.Start(context.Background(), "geo.track_position",
			telemetry.WithSpanKind(telemetry.SpanKindInternal),
			telemetry.WithAttributes(map[string]any{
				"geo.entity_id": entityID,
				"geo.lat":       lat,
				"geo.lon":       lon,
			}),
		)
	}
	tenantID := ""
	if meta != nil {
		if tid, ok := meta["tenant_id"].(string); ok {
			tenantID = strings.TrimSpace(tid)
		}
	}
	events, err := g.Engine.TrackPosition(entityID, geo.Point{Lat: lat, Lon: lon}, tenantID, meta)
	if span != nil {
		if err != nil {
			span.RecordError(err)
		} else {
			span.SetAttribute("geo.transitions_count", len(events))
			span.SetStatus(telemetry.StatusOK, "")
		}
		span.End()
	}
	return events, err
}

// RecentTransitions returns the most recent geofence enter/exit transitions (newest first).
func (g *GeoEngine) RecentTransitions(limit int) []geo.GeofenceTransition {
	g.mu.RLock()
	defer g.mu.RUnlock()
	n := len(g.transitions)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]geo.GeofenceTransition, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		out = append(out, g.transitions[i])
	}
	return out
}

// TransitionsForFence returns recent transitions for a specific geofence ID (newest first).
func (g *GeoEngine) TransitionsForFence(fenceID string, limit int) []geo.GeofenceTransition {
	fenceID = strings.TrimSpace(fenceID)
	g.mu.RLock()
	defer g.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	var out []geo.GeofenceTransition
	for i := len(g.transitions) - 1; i >= 0 && len(out) < limit; i-- {
		if g.transitions[i].GeofenceID == fenceID {
			out = append(out, g.transitions[i])
		}
	}
	return out
}

// TransitionsForObject returns recent transitions for a specific entity ID (newest first).
func (g *GeoEngine) TransitionsForObject(entityID string, limit int) []geo.GeofenceTransition {
	entityID = strings.TrimSpace(entityID)
	g.mu.RLock()
	defer g.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	var out []geo.GeofenceTransition
	for i := len(g.transitions) - 1; i >= 0 && len(out) < limit; i-- {
		if g.transitions[i].EntityID == entityID {
			out = append(out, g.transitions[i])
		}
	}
	return out
}

// Stats returns a diagnostic snapshot of the GeoEngine.
func (g *GeoEngine) Stats() map[string]any {
	if g == nil || g.Engine == nil {
		return map[string]any{"enabled": false}
	}
	fences := g.Engine.ListGeofences()
	g.mu.RLock()
	transCount := len(g.transitions)
	mappedTables := make([]string, 0, len(g.mappings))
	for k := range g.mappings {
		mappedTables = append(mappedTables, k)
	}
	g.mu.RUnlock()
	return map[string]any{
		"enabled":           true,
		"indexed_items":     g.Count(),
		"geofences_count":   len(fences),
		"transitions_count": transCount,
		"observed_tables":   mappedTables,
	}
}

// EncodeGeoDiagnostic computes Geohash, 8-neighbor geohashes, S2 CellID, S2 token, face, level, and optional distance to target.
func (g *GeoEngine) EncodeGeoDiagnostic(lat, lon float64, precision, level int, targetLat, targetLon *float64) map[string]any {
	if precision <= 0 {
		precision = 9
	}
	if level <= 0 {
		level = 16
	}
	pt := geo.Point{Lat: lat, Lon: lon}
	gh := geo.EncodeGeohash(lat, lon, precision)
	neighbors, _ := geo.GeohashNeighbors(gh)
	cell := geo.PointToCellID(pt, level)
	cellCenter := geo.CellIDToPoint(cell)
	res := map[string]any{
		"point":             pt,
		"geohash":           gh,
		"geohash_neighbors": neighbors,
		"s2_cell_id":        uint64(cell),
		"s2_token":          cell.Token(),
		"s2_level":          cell.Level(),
		"s2_face":           cell.Face(),
		"s2_center":         cellCenter,
	}
	if targetLat != nil && targetLon != nil {
		targetPt := geo.Point{Lat: *targetLat, Lon: *targetLon}
		res["haversine_meters"] = geo.HaversineMeters(pt, targetPt)
		res["vincenty_meters"] = geo.VincentyMeters(pt, targetPt)
		res["initial_bearing_deg"] = geo.InitialBearing(pt, targetPt)
	}
	return res
}

type geoTrackRequest struct {
	ID       string         `json:"id,omitempty"`
	EntityID string         `json:"entity_id,omitempty"`
	ObjectID string         `json:"object_id,omitempty"`
	Lat      float64        `json:"lat"`
	Lon      float64        `json:"lon"`
	Meta     map[string]any `json:"meta,omitempty"`
}

func (r geoTrackRequest) resolvedID() string {
	if id := strings.TrimSpace(r.ID); id != "" {
		return id
	}
	if id := strings.TrimSpace(r.EntityID); id != "" {
		return id
	}
	return strings.TrimSpace(r.ObjectID)
}

type geoRadiusSearchRequest struct {
	Lat          float64 `json:"lat"`
	Lon          float64 `json:"lon"`
	RadiusMeters float64 `json:"radius_meters,omitempty"`
	Radius       float64 `json:"radius,omitempty"`
	Vincenty     bool    `json:"vincenty,omitempty"`
}

type geoPolygonSearchRequest struct {
	Exterior [][2]float64   `json:"exterior,omitempty"`
	Polygon  [][2]float64   `json:"polygon,omitempty"`
	Holes    [][][2]float64 `json:"holes,omitempty"`
}

type geoBBoxSearchRequest struct {
	MinLat float64 `json:"min_lat"`
	MinLon float64 `json:"min_lon"`
	MaxLat float64 `json:"max_lat"`
	MaxLon float64 `json:"max_lon"`
}

type geoKNNSearchRequest struct {
	Lat             float64 `json:"lat"`
	Lon             float64 `json:"lon"`
	K               int     `json:"k"`
	MaxRadiusMeters float64 `json:"max_radius_meters,omitempty"`
}

type geoGeofenceRequest struct {
	ID           string         `json:"id"`
	Name         string         `json:"name,omitempty"`
	TenantID     string         `json:"tenant_id,omitempty"`
	Kind         string         `json:"kind,omitempty"`
	Lat          float64        `json:"lat,omitempty"`
	Lon          float64        `json:"lon,omitempty"`
	RadiusMeters float64        `json:"radius_meters,omitempty"`
	Polygon      [][2]float64   `json:"polygon,omitempty"`
	Meta         map[string]any `json:"meta,omitempty"`
}

func (r geoGeofenceRequest) toGeofence() geo.Geofence {
	f := geo.Geofence{
		ID:           strings.TrimSpace(r.ID),
		Name:         strings.TrimSpace(r.Name),
		TenantID:     strings.TrimSpace(r.TenantID),
		Kind:         strings.ToLower(strings.TrimSpace(r.Kind)),
		Center:       geo.Point{Lat: r.Lat, Lon: r.Lon},
		RadiusMeters: r.RadiusMeters,
		Metadata:     r.Meta,
	}
	if len(r.Polygon) >= 3 {
		if f.Kind == "" {
			f.Kind = "polygon"
		}
		pts := make([]geo.Point, len(r.Polygon))
		for i, pair := range r.Polygon {
			pts[i] = geo.Point{Lat: pair[0], Lon: pair[1]}
		}
		f.Polygon = geo.Polygon{Exterior: pts}
	} else if f.Kind == "" {
		f.Kind = "circle"
	}
	return f
}

func parseGeoFloat(v any) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case float32:
		return float64(val)
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(val), 64)
		return f
	default:
		return 0
	}
}

func (app *App) configureGeoUnifiedRoutes(srv *rawunified.Server) {
	if app == nil {
		return
	}

	// 1. HTTP Routes (/api/geo/* and /_rawgo/geo/*)
	handleStatus := func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, app.Geo.Stats())
	}
	app.Router.Get("/_rawgo/geo/status", handleStatus).Name("geo.status.internal")
	app.Router.Get("/api/geo/status", handleStatus).Name("geo.status")

	handleTrack := func(w http.ResponseWriter, r *http.Request) {
		var req geoTrackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		id := req.resolvedID()
		events, err := app.Geo.TrackPosition(id, req.Lat, req.Lon, req.Meta)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		item, _ := app.Geo.Get(id)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"item":        item,
			"transitions": events,
		})
	}
	app.Router.Post("/_rawgo/geo/track", handleTrack).Name("geo.track.internal")
	app.Router.Post("/api/geo/track", handleTrack).Name("geo.track")
	app.Router.Post("/_rawgo/geo/upsert", handleTrack).Name("geo.upsert.internal")
	app.Router.Post("/api/geo/upsert", handleTrack).Name("geo.upsert")

	handleRadiusSearch := func(w http.ResponseWriter, r *http.Request) {
		var req geoRadiusSearchRequest
		if r.Method == http.MethodGet {
			q := r.URL.Query()
			req.Lat, _ = strconv.ParseFloat(q.Get("lat"), 64)
			req.Lon, _ = strconv.ParseFloat(q.Get("lon"), 64)
			req.RadiusMeters, _ = strconv.ParseFloat(q.Get("radius_meters"), 64)
			if req.RadiusMeters <= 0 {
				req.RadiusMeters, _ = strconv.ParseFloat(q.Get("radius"), 64)
			}
			req.Vincenty = q.Get("vincenty") == "true" || q.Get("vincenty") == "1"
		} else {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		radius := req.RadiusMeters
		if radius <= 0 {
			radius = req.Radius
		}
		center := geo.Point{Lat: req.Lat, Lon: req.Lon}
		var hits []geo.SpatialDistanceHit
		if req.Vincenty {
			hits = app.Geo.SearchVincentyRadius(center, radius)
		} else {
			hits = app.Geo.SearchRadius(center, radius)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"center":        center,
			"radius_meters": radius,
			"vincenty":      req.Vincenty,
			"hits":          hits,
			"total":         len(hits),
		})
	}
	app.Router.Get("/_rawgo/geo/search/radius", handleRadiusSearch).Name("geo.search.radius.get.internal")
	app.Router.Post("/_rawgo/geo/search/radius", handleRadiusSearch).Name("geo.search.radius.internal")
	app.Router.Get("/api/geo/search/radius", handleRadiusSearch).Name("geo.search.radius.get")
	app.Router.Post("/api/geo/search/radius", handleRadiusSearch).Name("geo.search.radius")

	handlePolygonSearch := func(w http.ResponseWriter, r *http.Request) {
		var req geoPolygonSearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		ring := req.Exterior
		if len(ring) == 0 {
			ring = req.Polygon
		}
		extPts := make([]geo.Point, len(ring))
		for i, p := range ring {
			extPts[i] = geo.Point{Lat: p[0], Lon: p[1]}
		}
		var holes [][]geo.Point
		for _, h := range req.Holes {
			hp := make([]geo.Point, len(h))
			for i, p := range h {
				hp[i] = geo.Point{Lat: p[0], Lon: p[1]}
			}
			holes = append(holes, hp)
		}
		poly := geo.Polygon{Exterior: extPts, Holes: holes}
		items := app.Geo.SearchPolygon(poly)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"items": items,
			"total": len(items),
		})
	}
	app.Router.Post("/_rawgo/geo/search/polygon", handlePolygonSearch).Name("geo.search.polygon.internal")
	app.Router.Post("/api/geo/search/polygon", handlePolygonSearch).Name("geo.search.polygon")

	handleBBoxSearch := func(w http.ResponseWriter, r *http.Request) {
		var req geoBBoxSearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		items := app.Geo.SearchBBox(geo.BBox{
			MinLat: req.MinLat,
			MinLon: req.MinLon,
			MaxLat: req.MaxLat,
			MaxLon: req.MaxLon,
		})
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"items": items,
			"total": len(items),
		})
	}
	app.Router.Post("/_rawgo/geo/search/bbox", handleBBoxSearch).Name("geo.search.bbox.internal")
	app.Router.Post("/api/geo/search/bbox", handleBBoxSearch).Name("geo.search.bbox")

	handleKNNSearch := func(w http.ResponseWriter, r *http.Request) {
		var req geoKNNSearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		hits := app.Geo.KNearest(geo.Point{Lat: req.Lat, Lon: req.Lon}, req.K, req.MaxRadiusMeters)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"hits":  hits,
			"total": len(hits),
		})
	}
	app.Router.Post("/_rawgo/geo/search/knn", handleKNNSearch).Name("geo.search.knn.internal")
	app.Router.Post("/api/geo/search/knn", handleKNNSearch).Name("geo.search.knn")

	handleGeofences := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fences := app.Geo.ListGeofences()
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"geofences": fences,
				"total":     len(fences),
			})
			return
		}
		var req geoGeofenceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		fence := req.toGeofence()
		if err := app.Geo.RegisterGeofence(fence); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"geofence": fence,
			"total":    len(app.Geo.ListGeofences()),
		})
	}
	app.Router.Get("/_rawgo/geo/geofences", handleGeofences).Name("geo.geofences.list.internal")
	app.Router.Post("/_rawgo/geo/geofences", handleGeofences).Name("geo.geofences.register.internal")
	app.Router.Get("/api/geo/geofences", handleGeofences).Name("geo.geofences.list")
	app.Router.Post("/api/geo/geofences", handleGeofences).Name("geo.geofences.register")

	handleTransitions := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		fenceID := strings.TrimSpace(q.Get("fence_id"))
		if fenceID == "" {
			fenceID = strings.TrimSpace(q.Get("geofence_id"))
		}
		objectID := strings.TrimSpace(q.Get("object_id"))
		if objectID == "" {
			objectID = strings.TrimSpace(q.Get("entity_id"))
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		var events []geo.GeofenceTransition
		switch {
		case fenceID != "":
			events = app.Geo.TransitionsForFence(fenceID, limit)
		case objectID != "":
			events = app.Geo.TransitionsForObject(objectID, limit)
		default:
			events = app.Geo.RecentTransitions(limit)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"transitions": events,
			"total":       len(events),
		})
	}
	app.Router.Get("/_rawgo/geo/transitions", handleTransitions).Name("geo.transitions.internal")
	app.Router.Get("/api/geo/transitions", handleTransitions).Name("geo.transitions")

	handleEncode := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Lat       float64  `json:"lat"`
			Lon       float64  `json:"lon"`
			Precision int      `json:"precision,omitempty"`
			Level     int      `json:"level,omitempty"`
			TargetLat *float64 `json:"target_lat,omitempty"`
			TargetLon *float64 `json:"target_lon,omitempty"`
		}
		if r.Method == http.MethodGet {
			q := r.URL.Query()
			req.Lat, _ = strconv.ParseFloat(q.Get("lat"), 64)
			req.Lon, _ = strconv.ParseFloat(q.Get("lon"), 64)
			req.Precision, _ = strconv.Atoi(q.Get("precision"))
			req.Level, _ = strconv.Atoi(q.Get("level"))
			if tl := strings.TrimSpace(q.Get("target_lat")); tl != "" {
				v, _ := strconv.ParseFloat(tl, 64)
				req.TargetLat = &v
			}
			if tl := strings.TrimSpace(q.Get("target_lon")); tl != "" {
				v, _ := strconv.ParseFloat(tl, 64)
				req.TargetLon = &v
			}
		} else {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		_ = rawhttp.JSON(w, http.StatusOK, app.Geo.EncodeGeoDiagnostic(req.Lat, req.Lon, req.Precision, req.Level, req.TargetLat, req.TargetLon))
	}
	app.Router.Get("/_rawgo/geo/encode", handleEncode).Name("geo.encode.get.internal")
	app.Router.Post("/_rawgo/geo/encode", handleEncode).Name("geo.encode.internal")
	app.Router.Get("/api/geo/encode", handleEncode).Name("geo.encode.get")
	app.Router.Post("/api/geo/encode", handleEncode).Name("geo.encode")

	// 2. WebSocket Actions on UnifiedServer
	if srv != nil && srv.WS() != nil {
		srv.WS().On("geo.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, app.Geo.Stats())
		})
		srv.WS().On("geo.track", func(c *rawunified.WSContext) error {
			var req geoTrackRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyError(400, "BAD_REQUEST", err.Error())
			}
			id := req.resolvedID()
			events, err := app.Geo.TrackPosition(id, req.Lat, req.Lon, req.Meta)
			if err != nil {
				return c.ReplyError(400, "GEO_TRACK_FAILED", err.Error())
			}
			item, _ := app.Geo.Get(id)
			return c.Reply(200, map[string]any{
				"item":        item,
				"transitions": events,
			})
		})
		srv.WS().On("geo.search.radius", func(c *rawunified.WSContext) error {
			var req geoRadiusSearchRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyError(400, "BAD_REQUEST", err.Error())
			}
			radius := req.RadiusMeters
			if radius <= 0 {
				radius = req.Radius
			}
			center := geo.Point{Lat: req.Lat, Lon: req.Lon}
			var hits []geo.SpatialDistanceHit
			if req.Vincenty {
				hits = app.Geo.SearchVincentyRadius(center, radius)
			} else {
				hits = app.Geo.SearchRadius(center, radius)
			}
			return c.Reply(200, map[string]any{
				"hits":  hits,
				"total": len(hits),
			})
		})
		srv.WS().On("geo.search.polygon", func(c *rawunified.WSContext) error {
			var req geoPolygonSearchRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyError(400, "BAD_REQUEST", err.Error())
			}
			ring := req.Exterior
			if len(ring) == 0 {
				ring = req.Polygon
			}
			pts := make([]geo.Point, len(ring))
			for i, p := range ring {
				pts[i] = geo.Point{Lat: p[0], Lon: p[1]}
			}
			items := app.Geo.SearchPolygon(geo.Polygon{Exterior: pts})
			return c.Reply(200, map[string]any{
				"items": items,
				"total": len(items),
			})
		})
		srv.WS().On("geo.search.knn", func(c *rawunified.WSContext) error {
			var req geoKNNSearchRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyError(400, "BAD_REQUEST", err.Error())
			}
			hits := app.Geo.KNearest(geo.Point{Lat: req.Lat, Lon: req.Lon}, req.K, req.MaxRadiusMeters)
			return c.Reply(200, map[string]any{
				"hits":  hits,
				"total": len(hits),
			})
		})
		srv.WS().On("geo.geofence.register", func(c *rawunified.WSContext) error {
			var req geoGeofenceRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyError(400, "BAD_REQUEST", err.Error())
			}
			fence := req.toGeofence()
			if err := app.Geo.RegisterGeofence(fence); err != nil {
				return c.ReplyError(400, "GEOFENCE_INVALID", err.Error())
			}
			return c.Reply(200, map[string]any{
				"geofence": fence,
				"total":    len(app.Geo.ListGeofences()),
			})
		})
		srv.WS().On("geo.geofence.list", func(c *rawunified.WSContext) error {
			fences := app.Geo.ListGeofences()
			return c.Reply(200, map[string]any{
				"geofences": fences,
				"total":     len(fences),
			})
		})
		srv.WS().On("geo.transitions", func(c *rawunified.WSContext) error {
			var req struct {
				FenceID  string `json:"fence_id,omitempty"`
				ObjectID string `json:"object_id,omitempty"`
				EntityID string `json:"entity_id,omitempty"`
				Limit    int    `json:"limit,omitempty"`
			}
			_ = c.Bind(&req)
			objID := strings.TrimSpace(req.ObjectID)
			if objID == "" {
				objID = strings.TrimSpace(req.EntityID)
			}
			var events []geo.GeofenceTransition
			switch {
			case req.FenceID != "":
				events = app.Geo.TransitionsForFence(req.FenceID, req.Limit)
			case objID != "":
				events = app.Geo.TransitionsForObject(objID, req.Limit)
			default:
				events = app.Geo.RecentTransitions(req.Limit)
			}
			return c.Reply(200, map[string]any{
				"transitions": events,
				"total":       len(events),
			})
		})
		srv.WS().On("geo.encode", func(c *rawunified.WSContext) error {
			var req struct {
				Lat       float64  `json:"lat"`
				Lon       float64  `json:"lon"`
				Precision int      `json:"precision,omitempty"`
				Level     int      `json:"level,omitempty"`
				TargetLat *float64 `json:"target_lat,omitempty"`
				TargetLon *float64 `json:"target_lon,omitempty"`
			}
			if err := c.Bind(&req); err != nil {
				return c.ReplyError(400, "BAD_REQUEST", err.Error())
			}
			return c.Reply(200, app.Geo.EncodeGeoDiagnostic(req.Lat, req.Lon, req.Precision, req.Level, req.TargetLat, req.TargetLon))
		})
	}

	// 3. TCP Envelope v1 Routes
	if srv != nil && srv.TCP() != nil {
		srv.TCP().Route("GEO.STATUS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, app.Geo.Stats())
		})
		srv.TCP().Route("GEO.TRACK", func(c *rawunified.TCPContext) error {
			var req geoTrackRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
			id := req.resolvedID()
			events, err := app.Geo.TrackPosition(id, req.Lat, req.Lon, req.Meta)
			if err != nil {
				return c.ReplyString(400, err.Error())
			}
			item, _ := app.Geo.Get(id)
			return c.ReplyJSON(200, map[string]any{
				"item":        item,
				"transitions": events,
			})
		})
		srv.TCP().Route("GEO.SEARCH.RADIUS", func(c *rawunified.TCPContext) error {
			var req geoRadiusSearchRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
			radius := req.RadiusMeters
			if radius <= 0 {
				radius = req.Radius
			}
			center := geo.Point{Lat: req.Lat, Lon: req.Lon}
			var hits []geo.SpatialDistanceHit
			if req.Vincenty {
				hits = app.Geo.SearchVincentyRadius(center, radius)
			} else {
				hits = app.Geo.SearchRadius(center, radius)
			}
			return c.ReplyJSON(200, map[string]any{
				"hits":  hits,
				"total": len(hits),
			})
		})
		srv.TCP().Route("GEO.SEARCH.POLYGON", func(c *rawunified.TCPContext) error {
			var req geoPolygonSearchRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
			ring := req.Exterior
			if len(ring) == 0 {
				ring = req.Polygon
			}
			pts := make([]geo.Point, len(ring))
			for i, p := range ring {
				pts[i] = geo.Point{Lat: p[0], Lon: p[1]}
			}
			items := app.Geo.SearchPolygon(geo.Polygon{Exterior: pts})
			return c.ReplyJSON(200, map[string]any{
				"items": items,
				"total": len(items),
			})
		})
		srv.TCP().Route("GEO.SEARCH.KNN", func(c *rawunified.TCPContext) error {
			var req geoKNNSearchRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
			hits := app.Geo.KNearest(geo.Point{Lat: req.Lat, Lon: req.Lon}, req.K, req.MaxRadiusMeters)
			return c.ReplyJSON(200, map[string]any{
				"hits":  hits,
				"total": len(hits),
			})
		})
		srv.TCP().Route("GEO.GEOFENCE.REGISTER", func(c *rawunified.TCPContext) error {
			var req geoGeofenceRequest
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
			fence := req.toGeofence()
			if err := app.Geo.RegisterGeofence(fence); err != nil {
				return c.ReplyString(400, err.Error())
			}
			return c.ReplyJSON(200, map[string]any{
				"geofence": fence,
				"total":    len(app.Geo.ListGeofences()),
			})
		})
		srv.TCP().Route("GEO.GEOFENCE.LIST", func(c *rawunified.TCPContext) error {
			fences := app.Geo.ListGeofences()
			return c.ReplyJSON(200, map[string]any{
				"geofences": fences,
				"total":     len(fences),
			})
		})
		srv.TCP().Route("GEO.TRANSITIONS", func(c *rawunified.TCPContext) error {
			var req struct {
				FenceID  string `json:"fence_id,omitempty"`
				ObjectID string `json:"object_id,omitempty"`
				EntityID string `json:"entity_id,omitempty"`
				Limit    int    `json:"limit,omitempty"`
			}
			_ = c.Bind(&req)
			objID := strings.TrimSpace(req.ObjectID)
			if objID == "" {
				objID = strings.TrimSpace(req.EntityID)
			}
			var events []geo.GeofenceTransition
			switch {
			case req.FenceID != "":
				events = app.Geo.TransitionsForFence(req.FenceID, req.Limit)
			case objID != "":
				events = app.Geo.TransitionsForObject(objID, req.Limit)
			default:
				events = app.Geo.RecentTransitions(req.Limit)
			}
			return c.ReplyJSON(200, map[string]any{
				"transitions": events,
				"total":       len(events),
			})
		})
		srv.TCP().Route("GEO.ENCODE", func(c *rawunified.TCPContext) error {
			var req struct {
				Lat       float64  `json:"lat"`
				Lon       float64  `json:"lon"`
				Precision int      `json:"precision,omitempty"`
				Level     int      `json:"level,omitempty"`
				TargetLat *float64 `json:"target_lat,omitempty"`
				TargetLon *float64 `json:"target_lon,omitempty"`
			}
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
			return c.ReplyJSON(200, app.Geo.EncodeGeoDiagnostic(req.Lat, req.Lon, req.Precision, req.Level, req.TargetLat, req.TargetLon))
		})
	}

	// 4. UDP Envelope v1 Routes
	if srv != nil && srv.UDP() != nil {
		srv.UDP().Route("GEO.STATUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			return c.ReplyJSON(rawunified.UDPStatusOK, app.Geo.Stats())
		})
		srv.UDP().Route("GEO.TRACK", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req geoTrackRequest
			if err := c.BindJSON(&req); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
			id := req.resolvedID()
			events, err := app.Geo.TrackPosition(id, req.Lat, req.Lon, req.Meta)
			if err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
			item, _ := app.Geo.Get(id)
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
				"item":        item,
				"transitions": events,
			})
		})
		srv.UDP().Route("GEO.SEARCH.RADIUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req geoRadiusSearchRequest
			if err := c.BindJSON(&req); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
			radius := req.RadiusMeters
			if radius <= 0 {
				radius = req.Radius
			}
			center := geo.Point{Lat: req.Lat, Lon: req.Lon}
			hits := app.Geo.SearchRadius(center, radius)
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
				"hits":  hits,
				"total": len(hits),
			})
		})
		srv.UDP().Route("GEO.SEARCH.KNN", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req geoKNNSearchRequest
			if err := c.BindJSON(&req); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
			hits := app.Geo.KNearest(geo.Point{Lat: req.Lat, Lon: req.Lon}, req.K, req.MaxRadiusMeters)
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
				"hits":  hits,
				"total": len(hits),
			})
		})
		srv.UDP().Route("GEO.TRANSITIONS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req struct {
				FenceID  string `json:"fence_id,omitempty"`
				ObjectID string `json:"object_id,omitempty"`
				EntityID string `json:"entity_id,omitempty"`
				Limit    int    `json:"limit,omitempty"`
			}
			if len(c.Payload) > 0 {
				_ = c.BindJSON(&req)
			}
			objID := strings.TrimSpace(req.ObjectID)
			if objID == "" {
				objID = strings.TrimSpace(req.EntityID)
			}
			var events []geo.GeofenceTransition
			switch {
			case req.FenceID != "":
				events = app.Geo.TransitionsForFence(req.FenceID, req.Limit)
			case objID != "":
				events = app.Geo.TransitionsForObject(objID, req.Limit)
			default:
				events = app.Geo.RecentTransitions(req.Limit)
			}
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
				"transitions": events,
				"total":       len(events),
			})
		})
		srv.UDP().Route("GEO.ENCODE", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req struct {
				Lat       float64  `json:"lat"`
				Lon       float64  `json:"lon"`
				Precision int      `json:"precision,omitempty"`
				Level     int      `json:"level,omitempty"`
				TargetLat *float64 `json:"target_lat,omitempty"`
				TargetLon *float64 `json:"target_lon,omitempty"`
			}
			if err := c.BindJSON(&req); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
			return c.ReplyJSON(rawunified.UDPStatusOK, app.Geo.EncodeGeoDiagnostic(req.Lat, req.Lon, req.Precision, req.Level, req.TargetLat, req.TargetLon))
		})
	}
}
