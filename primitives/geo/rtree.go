package geo

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	rtreeMaxEntries = 16
	rtreeMinEntries = 4
)

// SpatialItem represents an indexed geographic entity stored in a 2D R-Tree.
type SpatialItem struct {
	ID        string         `json:"id"`
	Point     Point          `json:"point"`
	Bounds    BBox           `json:"bounds"`
	Geohash   string         `json:"geohash"`
	CellID    CellID         `json:"cell_id"`
	CellToken string         `json:"cell_token"`
	TenantID  string         `json:"tenant_id,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// Clone returns a copy of the SpatialItem.
func (it SpatialItem) Clone() SpatialItem {
	cp := it
	if len(it.Metadata) > 0 {
		cp.Metadata = make(map[string]any, len(it.Metadata))
		for k, v := range it.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

// SpatialDistanceHit pairs a SpatialItem with its computed geodesic distance and bearing from a query origin.
type SpatialDistanceHit struct {
	Item           SpatialItem `json:"item"`
	DistanceMeters float64     `json:"distance_meters"`
	BearingDeg     float64     `json:"bearing_deg"`
}

type rtreeNode struct {
	bbox     BBox
	leaf     bool
	children []*rtreeNode
	items    []SpatialItem
}

func (n *rtreeNode) recomputeBBox() {
	if n.leaf {
		if len(n.items) == 0 {
			n.bbox = BBox{}
			return
		}
		b := n.items[0].Bounds
		for _, it := range n.items[1:] {
			b = b.Union(it.Bounds)
		}
		n.bbox = b
		return
	}
	if len(n.children) == 0 {
		n.bbox = BBox{}
		return
	}
	b := n.children[0].bbox
	for _, ch := range n.children[1:] {
		b = b.Union(ch.bbox)
	}
	n.bbox = b
}

// RTree is a thread-safe 2D R-Tree spatial index with quadratic/least-enlargement splitting
// and secondary O(1) ID lookup.
type RTree struct {
	mu     sync.RWMutex
	root   *rtreeNode
	byID   map[string]SpatialItem
	height int
}

// NewRTree creates an empty 2D R-Tree spatial index.
func NewRTree() *RTree {
	return &RTree{
		root:   &rtreeNode{leaf: true},
		byID:   make(map[string]SpatialItem),
		height: 1,
	}
}

// Count returns the total number of indexed spatial items.
func (t *RTree) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.byID)
}

// Get retrieves a SpatialItem by ID in O(1) time.
func (t *RTree) Get(id string) (SpatialItem, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	it, ok := t.byID[strings.TrimSpace(id)]
	if !ok {
		return SpatialItem{}, false
	}
	return it.Clone(), true
}

// Upsert inserts or updates a SpatialItem in the 2D R-Tree.
func (t *RTree) Upsert(item SpatialItem) error {
	item.ID = strings.TrimSpace(item.ID)
	if item.ID == "" {
		return fmt.Errorf("%w: item ID must not be empty", ErrInvalidPoint)
	}
	if !item.Point.Valid() {
		return fmt.Errorf("%w: (%f, %f)", ErrInvalidPoint, item.Point.Lat, item.Point.Lon)
	}
	if item.Bounds == (BBox{}) {
		item.Bounds = BBoxFromPoint(item.Point)
	}
	if item.Geohash == "" {
		item.Geohash = EncodeGeohash(item.Point.Lat, item.Point.Lon, 9)
	}
	if item.CellID == 0 {
		item.CellID = PointToCellID(item.Point, 16)
	}
	if item.CellToken == "" {
		item.CellToken = item.CellID.Token()
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = time.Now().UTC()
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if prev, exists := t.byID[item.ID]; exists {
		t.removeFromNode(t.root, prev.ID, prev.Bounds)
	}
	t.byID[item.ID] = item.Clone()
	splitSibling := t.insertIntoNode(t.root, item.Clone())
	if splitSibling != nil {
		oldRoot := t.root
		newRoot := &rtreeNode{
			leaf:     false,
			children: []*rtreeNode{oldRoot, splitSibling},
		}
		newRoot.recomputeBBox()
		t.root = newRoot
		t.height++
	}
	return nil
}

// Delete removes an item by ID from the R-Tree.
func (t *RTree) Delete(id string) bool {
	id = strings.TrimSpace(id)
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, exists := t.byID[id]
	if !exists {
		return false
	}
	delete(t.byID, id)
	t.removeFromNode(t.root, id, prev.Bounds)
	if !t.root.leaf && len(t.root.children) == 1 {
		t.root = t.root.children[0]
		t.height--
	}
	return true
}

func (t *RTree) insertIntoNode(node *rtreeNode, item SpatialItem) *rtreeNode {
	if node.leaf {
		node.items = append(node.items, item)
		node.recomputeBBox()
		if len(node.items) > rtreeMaxEntries {
			return splitLeafNode(node)
		}
		return nil
	}

	// Choose subtree requiring minimum bounding-box area enlargement
	bestIdx := 0
	bestEnlargement := math.MaxFloat64
	bestArea := math.MaxFloat64
	for i, ch := range node.children {
		curArea := ch.bbox.AreaDegrees2()
		unioned := ch.bbox.Union(item.Bounds)
		enlargement := unioned.AreaDegrees2() - curArea
		if enlargement < bestEnlargement || (enlargement == bestEnlargement && curArea < bestArea) {
			bestIdx = i
			bestEnlargement = enlargement
			bestArea = curArea
		}
	}

	splitChild := t.insertIntoNode(node.children[bestIdx], item)
	if splitChild != nil {
		node.children = append(node.children, splitChild)
	}
	node.recomputeBBox()
	if len(node.children) > rtreeMaxEntries {
		return splitInternalNode(node)
	}
	return nil
}

func splitLeafNode(node *rtreeNode) *rtreeNode {
	items := node.items
	sort.Slice(items, func(i, j int) bool {
		if items[i].Point.Lat == items[j].Point.Lat {
			return items[i].Point.Lon < items[j].Point.Lon
		}
		return items[i].Point.Lat < items[j].Point.Lat
	})
	mid := len(items) / 2
	if mid < rtreeMinEntries {
		mid = rtreeMinEntries
	}
	rightItems := append([]SpatialItem(nil), items[mid:]...)
	node.items = append([]SpatialItem(nil), items[:mid]...)
	node.recomputeBBox()

	sibling := &rtreeNode{
		leaf:  true,
		items: rightItems,
	}
	sibling.recomputeBBox()
	return sibling
}

func splitInternalNode(node *rtreeNode) *rtreeNode {
	children := node.children
	sort.Slice(children, func(i, j int) bool {
		c1 := children[i].bbox.Center()
		c2 := children[j].bbox.Center()
		if c1.Lat == c2.Lat {
			return c1.Lon < c2.Lon
		}
		return c1.Lat < c2.Lat
	})
	mid := len(children) / 2
	if mid < rtreeMinEntries {
		mid = rtreeMinEntries
	}
	rightChildren := append([]*rtreeNode(nil), children[mid:]...)
	node.children = append([]*rtreeNode(nil), children[:mid]...)
	node.recomputeBBox()

	sibling := &rtreeNode{
		leaf:     false,
		children: rightChildren,
	}
	sibling.recomputeBBox()
	return sibling
}

func (t *RTree) removeFromNode(node *rtreeNode, id string, bounds BBox) bool {
	if node == nil || !node.bbox.Intersects(bounds) {
		return false
	}
	if node.leaf {
		for i, it := range node.items {
			if it.ID == id {
				node.items = append(node.items[:i], node.items[i+1:]...)
				node.recomputeBBox()
				return true
			}
		}
		return false
	}
	for i := 0; i < len(node.children); i++ {
		ch := node.children[i]
		if t.removeFromNode(ch, id, bounds) {
			if (ch.leaf && len(ch.items) == 0) || (!ch.leaf && len(ch.children) == 0) {
				node.children = append(node.children[:i], node.children[i+1:]...)
			}
			node.recomputeBBox()
			return true
		}
	}
	return false
}

// SearchBBox returns all SpatialItems whose coordinates intersect bbox (optionally scoped to tenantID).
func (t *RTree) SearchBBox(bbox BBox, tenantID ...string) []SpatialItem {
	filterTenant := ""
	if len(tenantID) > 0 {
		filterTenant = strings.TrimSpace(tenantID[0])
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var out []SpatialItem
	t.searchBBoxNode(t.root, bbox, filterTenant, &out)
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

func (t *RTree) searchBBoxNode(node *rtreeNode, bbox BBox, filterTenant string, out *[]SpatialItem) {
	if node == nil || (node.leaf && len(node.items) == 0) || (!node.leaf && len(node.children) == 0) {
		return
	}
	if !node.bbox.Intersects(bbox) {
		return
	}
	if node.leaf {
		for _, it := range node.items {
			if filterTenant != "" && it.TenantID != filterTenant {
				continue
			}
			if bbox.Contains(it.Point) {
				*out = append(*out, it.Clone())
			}
		}
		return
	}
	for _, ch := range node.children {
		t.searchBBoxNode(ch, bbox, filterTenant, out)
	}
}

// SearchRadius returns all SpatialItems within radiusMeters of center, pruned via the 2D R-Tree bounding box
// and refined by exact Haversine or WGS-84 Vincenty distance, sorted by DistanceMeters ascending.
func (t *RTree) SearchRadius(center Point, radiusMeters float64, useVincenty bool, tenantID ...string) []SpatialDistanceHit {
	if !center.Valid() || radiusMeters < 0 {
		return nil
	}
	bbox := BBoxFromCenterRadius(center, radiusMeters)
	candidates := t.SearchBBox(bbox, tenantID...)
	hits := make([]SpatialDistanceHit, 0, len(candidates))
	for _, it := range candidates {
		var dist, bearing float64
		if useVincenty {
			dist, bearing, _ = VincentyInverse(center, it.Point)
		} else {
			dist = HaversineMeters(center, it.Point)
			bearing = InitialBearing(center, it.Point)
		}
		if dist <= radiusMeters {
			hits = append(hits, SpatialDistanceHit{
				Item:           it,
				DistanceMeters: dist,
				BearingDeg:     bearing,
			})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if math.Abs(hits[i].DistanceMeters-hits[j].DistanceMeters) < 1e-6 {
			return hits[i].Item.ID < hits[j].Item.ID
		}
		return hits[i].DistanceMeters < hits[j].DistanceMeters
	})
	return hits
}

// SearchPolygon returns all SpatialItems inside poly (pruned first by poly.Bounds() in the 2D R-Tree
// and refined by ray-casting point-in-polygon with interior hole exclusions).
func (t *RTree) SearchPolygon(poly Polygon, tenantID ...string) []SpatialItem {
	if !poly.Valid() {
		return nil
	}
	candidates := t.SearchBBox(poly.Bounds(), tenantID...)
	out := make([]SpatialItem, 0, len(candidates))
	for _, it := range candidates {
		if poly.Contains(it.Point) {
			out = append(out, it)
		}
	}
	return out
}

// KNearest returns up to k nearest SpatialItems to center within maxRadiusMeters (0 = global).
func (t *RTree) KNearest(center Point, k int, maxRadiusMeters float64, tenantID ...string) []SpatialDistanceHit {
	if k <= 0 {
		return nil
	}
	if maxRadiusMeters <= 0 {
		maxRadiusMeters = 20037508.0 // half Earth circumference
	}
	hits := t.SearchRadius(center, maxRadiusMeters, false, tenantID...)
	if len(hits) > k {
		hits = hits[:k]
	}
	return hits
}

// Geofence defines a circular, polygonal, or bounding-box spatial boundary monitored for enter/exit transitions.
type Geofence struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	TenantID     string         `json:"tenant_id,omitempty"`
	Kind         string         `json:"kind"` // "circle", "polygon", or "bbox"
	Center       Point          `json:"center,omitempty"`
	RadiusMeters float64        `json:"radius_meters,omitempty"`
	Polygon      Polygon        `json:"polygon,omitempty"`
	BBox         BBox           `json:"bbox,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
}

// Contains reports whether pt is inside the geofence.
func (gf Geofence) Contains(pt Point) (bool, float64) {
	switch strings.ToLower(strings.TrimSpace(gf.Kind)) {
	case "polygon":
		inside := gf.Polygon.Contains(pt)
		dist := HaversineMeters(gf.Polygon.Bounds().Center(), pt)
		return inside, dist
	case "bbox":
		inside := gf.BBox.Contains(pt)
		dist := HaversineMeters(gf.BBox.Center(), pt)
		return inside, dist
	default: // "circle"
		dist := HaversineMeters(gf.Center, pt)
		return dist <= gf.RadiusMeters, dist
	}
}

// GeofenceTransition represents an enter, exit, or dwell event emitted when a tracked entity's position updates.
type GeofenceTransition struct {
	EventID        string         `json:"event_id"`
	GeofenceID     string         `json:"geofence_id"`
	GeofenceName   string         `json:"geofence_name"`
	EntityID       string         `json:"entity_id"`
	TenantID       string         `json:"tenant_id,omitempty"`
	Transition     string         `json:"transition"` // "enter", "exit", "dwell"
	Point          Point          `json:"point"`
	PreviousPoint  *Point         `json:"previous_point,omitempty"`
	DistanceMeters float64        `json:"distance_meters"`
	Timestamp      time.Time      `json:"timestamp"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

// Engine combines a 2D R-Tree spatial index with real-time geofence enter/exit evaluation.
type Engine struct {
	Tree        *RTree
	mu          sync.RWMutex
	geofences   map[string]Geofence
	insideState map[string]bool // key: tenantID + "|" + geofenceID + "|" + entityID
	lastPos     map[string]Point
	listeners   []func(GeofenceTransition)
	eventSeq    atomic.Uint64
	enterCount  atomic.Uint64
	exitCount   atomic.Uint64
}

// NewEngine creates a new Geospatial & R-Tree Proximity Engine.
func NewEngine() *Engine {
	return &Engine{
		Tree:        NewRTree(),
		geofences:   make(map[string]Geofence),
		insideState: make(map[string]bool),
		lastPos:     make(map[string]Point),
	}
}

// OnGeofenceTransition registers a listener invoked whenever an entity enters or exits a geofence.
func (e *Engine) OnGeofenceTransition(fn func(GeofenceTransition)) {
	if e == nil || fn == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.listeners = append(e.listeners, fn)
}

// RegisterGeofence registers or updates a Geofence.
func (e *Engine) RegisterGeofence(gf Geofence) error {
	gf.ID = strings.TrimSpace(gf.ID)
	if gf.ID == "" {
		return fmt.Errorf("%w: geofence ID is required", ErrInvalidGeofence)
	}
	if gf.Name == "" {
		gf.Name = gf.ID
	}
	kind := strings.ToLower(strings.TrimSpace(gf.Kind))
	if kind == "" {
		if len(gf.Polygon.Exterior) >= 3 {
			kind = "polygon"
		} else if gf.RadiusMeters > 0 {
			kind = "circle"
		} else {
			kind = "bbox"
		}
		gf.Kind = kind
	}
	switch kind {
	case "circle":
		if !gf.Center.Valid() || gf.RadiusMeters <= 0 {
			return fmt.Errorf("%w: circle geofence requires valid center and radius_meters > 0", ErrInvalidGeofence)
		}
	case "polygon":
		if !gf.Polygon.Valid() {
			return ErrInvalidPolygon
		}
	case "bbox":
		if gf.BBox.MaxLat < gf.BBox.MinLat || gf.BBox.MaxLon < gf.BBox.MinLon {
			return fmt.Errorf("%w: invalid bbox coordinates", ErrInvalidGeofence)
		}
	default:
		return fmt.Errorf("%w: unsupported geofence kind %q", ErrInvalidGeofence, gf.Kind)
	}
	if gf.CreatedAt.IsZero() {
		gf.CreatedAt = time.Now().UTC()
	}

	e.mu.Lock()
	e.geofences[gf.ID] = gf
	e.mu.Unlock()
	return nil
}

// RemoveGeofence removes a geofence by ID.
func (e *Engine) RemoveGeofence(id string) bool {
	id = strings.TrimSpace(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.geofences[id]; !ok {
		return false
	}
	delete(e.geofences, id)
	return true
}

// ListGeofences returns all registered geofences (optionally filtered by tenantID).
func (e *Engine) ListGeofences(tenantID ...string) []Geofence {
	filterTenant := ""
	if len(tenantID) > 0 {
		filterTenant = strings.TrimSpace(tenantID[0])
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Geofence, 0, len(e.geofences))
	for _, gf := range e.geofences {
		if filterTenant != "" && gf.TenantID != "" && gf.TenantID != filterTenant {
			continue
		}
		out = append(out, gf)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

// TrackPosition updates entityID's spatial position in the R-Tree and evaluates all matching geofences,
// emitting "enter" and "exit" GeofenceTransitions when boundary crossings occur.
func (e *Engine) TrackPosition(entityID string, pt Point, tenantID string, meta map[string]any) ([]GeofenceTransition, error) {
	entityID = strings.TrimSpace(entityID)
	tenantID = strings.TrimSpace(tenantID)
	if err := e.Tree.Upsert(SpatialItem{
		ID:        entityID,
		Point:     pt,
		TenantID:  tenantID,
		Metadata:  meta,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}

	e.mu.Lock()
	posKey := tenantID + "|" + entityID
	var prevPtr *Point
	if prev, hadPrev := e.lastPos[posKey]; hadPrev {
		pCopy := prev
		prevPtr = &pCopy
	}
	e.lastPos[posKey] = pt

	gfs := make([]Geofence, 0, len(e.geofences))
	for _, gf := range e.geofences {
		if gf.TenantID != "" && tenantID != "" && gf.TenantID != tenantID {
			continue
		}
		if gf.TenantID != "" && tenantID == "" {
			continue
		}
		gfs = append(gfs, gf)
	}
	sort.Slice(gfs, func(i, j int) bool {
		return gfs[i].ID < gfs[j].ID
	})

	now := time.Now().UTC()
	var transitions []GeofenceTransition
	for _, gf := range gfs {
		stateKey := tenantID + "|" + gf.ID + "|" + entityID
		wasInside := e.insideState[stateKey]
		isInside, dist := gf.Contains(pt)
		e.insideState[stateKey] = isInside

		var transitionType string
		if !wasInside && isInside {
			transitionType = "enter"
			e.enterCount.Add(1)
		} else if wasInside && !isInside {
			transitionType = "exit"
			e.exitCount.Add(1)
		}
		if transitionType != "" {
			seq := e.eventSeq.Add(1)
			transitions = append(transitions, GeofenceTransition{
				EventID:        fmt.Sprintf("gf_ev_%d_%d", now.UnixNano(), seq),
				GeofenceID:     gf.ID,
				GeofenceName:   gf.Name,
				EntityID:       entityID,
				TenantID:       tenantID,
				Transition:     transitionType,
				Point:          pt,
				PreviousPoint:  prevPtr,
				DistanceMeters: dist,
				Timestamp:      now,
				Metadata:       meta,
			})
		}
	}
	listeners := append(([]func(GeofenceTransition))(nil), e.listeners...)
	e.mu.Unlock()

	for _, tr := range transitions {
		for _, fn := range listeners {
			fn(tr)
		}
	}
	return transitions, nil
}

// Stats returns operational counters for the Geospatial Engine.
func (e *Engine) Stats() map[string]any {
	e.mu.RLock()
	gfCount := len(e.geofences)
	e.mu.RUnlock()
	return map[string]any{
		"indexed_items":        e.Tree.Count(),
		"registered_geofences": gfCount,
		"geofence_enters":      e.enterCount.Load(),
		"geofence_exits":       e.exitCount.Load(),
	}
}
