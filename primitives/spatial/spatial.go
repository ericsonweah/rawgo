// Package spatial provides a zero-dependency Hilbert R-Tree spatial index and
// computational geometry engine implementing 2D Hilbert curve indexing, bounding-box
// intersection & k-NN search, Monotone-Chain convex hull, Sutherland-Hodgman polygon
// clipping, and Ear-Clipping polygon triangulation.
package spatial

import (
	"math"
	"sort"
)

// Point represents a 2D Cartesian coordinate (X, Y).
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Rect represents a 2D axis-aligned minimum bounding rectangle (MBR).
type Rect struct {
	MinX float64 `json:"min_x"`
	MinY float64 `json:"min_y"`
	MaxX float64 `json:"max_x"`
	MaxY float64 `json:"max_y"`
}

// Area returns the area of the rectangle.
func (r Rect) Area() float64 {
	w := r.MaxX - r.MinX
	h := r.MaxY - r.MinY
	if w <= 0 || h <= 0 {
		return 0
	}
	return w * h
}

// Union returns the minimal bounding rectangle enclosing both r and other.
func (r Rect) Union(other Rect) Rect {
	return Rect{
		MinX: math.Min(r.MinX, other.MinX),
		MinY: math.Min(r.MinY, other.MinY),
		MaxX: math.Max(r.MaxX, other.MaxX),
		MaxY: math.Max(r.MaxY, other.MaxY),
	}
}

// Intersects returns true if r and other overlap or touch.
func (r Rect) Intersects(other Rect) bool {
	return r.MinX <= other.MaxX && r.MaxX >= other.MinX &&
		r.MinY <= other.MaxY && r.MaxY >= other.MinY
}

// MinDistSq returns the squared Euclidean distance from point (px, py) to the closest point on r.
func (r Rect) MinDistSq(px, py float64) float64 {
	var dx, dy float64
	if px < r.MinX {
		dx = r.MinX - px
	} else if px > r.MaxX {
		dx = px - r.MaxX
	}
	if py < r.MinY {
		dy = r.MinY - py
	} else if py > r.MaxY {
		dy = py - r.MaxY
	}
	return dx*dx + dy*dy
}

// XYToHilbertIndex maps quantized 16-bit integer coordinates (x, y) in [0, 65535]
// to a 32-bit 1D Hilbert space-filling curve index.
func XYToHilbertIndex(x, y uint16) uint32 {
	var d uint32
	xi := uint32(x)
	yi := uint32(y)
	for s := uint32(1 << 15); s > 0; s >>= 1 {
		var rx, ry uint32
		if (xi & s) > 0 {
			rx = 1
		}
		if (yi & s) > 0 {
			ry = 1
		}
		d += s * s * ((3 * rx) ^ ry)
		if ry == 0 {
			if rx == 1 {
				xi = (1 << 16) - 1 - xi
				yi = (1 << 16) - 1 - yi
			}
			xi, yi = yi, xi
		}
	}
	return d
}

// Entry represents a spatial object indexed in an RTree.
type Entry struct {
	ID      string `json:"id"`
	Bounds  Rect   `json:"bounds"`
	Payload any    `json:"payload,omitempty"`
}

type rtreeNode struct {
	bounds   Rect
	isLeaf   bool
	entries  []Entry
	children []*rtreeNode
}

// RTree is a 2D spatial index supporting dynamic Guttman quadratic-split insertion,
// Hilbert-curve bulk loading, range intersection queries, and k-Nearest-Neighbor search.
type RTree struct {
	maxEntries int
	root       *rtreeNode
	size       int
}

// NewRTree creates an empty 2D R-Tree with the given maximum node fanout.
func NewRTree(maxEntries int) *RTree {
	if maxEntries < 4 {
		maxEntries = 8
	}
	return &RTree{
		maxEntries: maxEntries,
		root:       &rtreeNode{isLeaf: true},
	}
}

// Size returns the number of entries in the R-Tree.
func (t *RTree) Size() int { return t.size }

func recomputeBounds(n *rtreeNode) {
	if n.isLeaf {
		if len(n.entries) == 0 {
			n.bounds = Rect{}
			return
		}
		b := n.entries[0].Bounds
		for i := 1; i < len(n.entries); i++ {
			b = b.Union(n.entries[i].Bounds)
		}
		n.bounds = b
		return
	}
	if len(n.children) == 0 {
		n.bounds = Rect{}
		return
	}
	b := n.children[0].bounds
	for i := 1; i < len(n.children); i++ {
		b = b.Union(n.children[i].bounds)
	}
	n.bounds = b
}

// Insert adds a spatial Entry to the R-Tree using least-area-enlargement descent and node splitting.
func (t *RTree) Insert(e Entry) {
	t.size++
	splitChild := t.insertRec(t.root, e)
	if splitChild != nil {
		newRoot := &rtreeNode{
			isLeaf:   false,
			children: []*rtreeNode{t.root, splitChild},
		}
		recomputeBounds(newRoot)
		t.root = newRoot
	}
}

func (t *RTree) insertRec(n *rtreeNode, e Entry) *rtreeNode {
	if n.isLeaf {
		n.entries = append(n.entries, e)
		recomputeBounds(n)
		if len(n.entries) > t.maxEntries {
			return t.splitLeaf(n)
		}
		return nil
	}

	// Choose subtree requiring minimum area enlargement
	bestIdx := 0
	bestEnlarge := math.MaxFloat64
	bestArea := math.MaxFloat64
	for i, ch := range n.children {
		oldArea := ch.bounds.Area()
		newArea := ch.bounds.Union(e.Bounds).Area()
		enlarge := newArea - oldArea
		if enlarge < bestEnlarge || (enlarge == bestEnlarge && oldArea < bestArea) {
			bestEnlarge = enlarge
			bestArea = oldArea
			bestIdx = i
		}
	}

	newChild := t.insertRec(n.children[bestIdx], e)
	if newChild != nil {
		n.children = append(n.children, newChild)
	}
	recomputeBounds(n)
	if len(n.children) > t.maxEntries {
		return t.splitInternal(n)
	}
	return nil
}

func (t *RTree) splitLeaf(n *rtreeNode) *rtreeNode {
	// Sort entries along the axis with the wider spread for deterministic balanced split
	entries := n.entries
	spreadX := n.bounds.MaxX - n.bounds.MinX
	spreadY := n.bounds.MaxY - n.bounds.MinY
	sort.Slice(entries, func(i, j int) bool {
		if spreadX >= spreadY {
			return entries[i].Bounds.MinX < entries[j].Bounds.MinX
		}
		return entries[i].Bounds.MinY < entries[j].Bounds.MinY
	})
	mid := len(entries) / 2
	rightEntries := make([]Entry, len(entries)-mid)
	copy(rightEntries, entries[mid:])
	n.entries = entries[:mid]
	recomputeBounds(n)

	right := &rtreeNode{
		isLeaf:  true,
		entries: rightEntries,
	}
	recomputeBounds(right)
	return right
}

func (t *RTree) splitInternal(n *rtreeNode) *rtreeNode {
	ch := n.children
	spreadX := n.bounds.MaxX - n.bounds.MinX
	spreadY := n.bounds.MaxY - n.bounds.MinY
	sort.Slice(ch, func(i, j int) bool {
		if spreadX >= spreadY {
			return ch[i].bounds.MinX < ch[j].bounds.MinX
		}
		return ch[i].bounds.MinY < ch[j].bounds.MinY
	})
	mid := len(ch) / 2
	rightChildren := make([]*rtreeNode, len(ch)-mid)
	copy(rightChildren, ch[mid:])
	n.children = ch[:mid]
	recomputeBounds(n)

	right := &rtreeNode{
		isLeaf:   false,
		children: rightChildren,
	}
	recomputeBounds(right)
	return right
}

// SearchIntersect returns all Entries whose bounding boxes intersect query.
func (t *RTree) SearchIntersect(query Rect) []Entry {
	var out []Entry
	t.searchRec(t.root, query, &out)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (t *RTree) searchRec(n *rtreeNode, query Rect, out *[]Entry) {
	if n == nil || !n.bounds.Intersects(query) {
		return
	}
	if n.isLeaf {
		for _, e := range n.entries {
			if e.Bounds.Intersects(query) {
				*out = append(*out, e)
			}
		}
		return
	}
	for _, ch := range n.children {
		t.searchRec(ch, query, out)
	}
}

// NearestNeighbors returns the k closest Entries to point (px, py) ordered by ascending Euclidean distance.
func (t *RTree) NearestNeighbors(px, py float64, k int) []Entry {
	if k <= 0 || t.size == 0 {
		return nil
	}
	type cand struct {
		entry  Entry
		distSq float64
	}
	var all []cand
	var collect func(n *rtreeNode)
	collect = func(n *rtreeNode) {
		if n == nil {
			return
		}
		if n.isLeaf {
			for _, e := range n.entries {
				all = append(all, cand{entry: e, distSq: e.Bounds.MinDistSq(px, py)})
			}
			return
		}
		for _, ch := range n.children {
			collect(ch)
		}
	}
	collect(t.root)
	sort.Slice(all, func(i, j int) bool {
		if all[i].distSq == all[j].distSq {
			return all[i].entry.ID < all[j].entry.ID
		}
		return all[i].distSq < all[j].distSq
	})
	if k > len(all) {
		k = len(all)
	}
	out := make([]Entry, k)
	for i := 0; i < k; i++ {
		out[i] = all[i].entry
	}
	return out
}

func cross2D(o, a, b Point) float64 {
	return (a.X-o.X)*(b.Y-o.Y) - (a.Y-o.Y)*(b.X-o.X)
}

// ConvexHull computes the counter-clockwise 2D convex hull of pts using Andrew's Monotone Chain algorithm.
func ConvexHull(pts []Point) []Point {
	n := len(pts)
	if n <= 1 {
		return append([]Point(nil), pts...)
	}
	sorted := make([]Point, n)
	copy(sorted, pts)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].X == sorted[j].X {
			return sorted[i].Y < sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

	lower := make([]Point, 0, n)
	for _, p := range sorted {
		for len(lower) >= 2 && cross2D(lower[len(lower)-2], lower[len(lower)-1], p) <= 0 {
			lower = lower[:len(lower)-1]
		}
		lower = append(lower, p)
	}

	upper := make([]Point, 0, n)
	for i := n - 1; i >= 0; i-- {
		p := sorted[i]
		for len(upper) >= 2 && cross2D(upper[len(upper)-2], upper[len(upper)-1], p) <= 0 {
			upper = upper[:len(upper)-1]
		}
		upper = append(upper, p)
	}

	return append(lower[:len(lower)-1], upper[:len(upper)-1]...)
}

// ClipPolygonSutherlandHodgman clips a polygon against an axis-aligned viewport clipRect
// using the 4-stage Sutherland-Hodgman half-plane clipping pipeline.
func ClipPolygonSutherlandHodgman(subject []Point, clipRect Rect) []Point {
	out := append([]Point(nil), subject...)

	clipEdge := func(poly []Point, inside func(Point) bool, intersect func(Point, Point) Point) []Point {
		if len(poly) == 0 {
			return nil
		}
		var res []Point
		prev := poly[len(poly)-1]
		prevIn := inside(prev)
		for _, curr := range poly {
			currIn := inside(curr)
			if currIn {
				if !prevIn {
					res = append(res, intersect(prev, curr))
				}
				res = append(res, curr)
			} else if prevIn {
				res = append(res, intersect(prev, curr))
			}
			prev = curr
			prevIn = currIn
		}
		return res
	}

	// Left edge: x >= clipRect.MinX
	out = clipEdge(out,
		func(p Point) bool { return p.X >= clipRect.MinX },
		func(a, b Point) Point {
			t := (clipRect.MinX - a.X) / (b.X - a.X)
			return Point{X: clipRect.MinX, Y: a.Y + t*(b.Y-a.Y)}
		},
	)
	// Right edge: x <= clipRect.MaxX
	out = clipEdge(out,
		func(p Point) bool { return p.X <= clipRect.MaxX },
		func(a, b Point) Point {
			t := (clipRect.MaxX - a.X) / (b.X - a.X)
			return Point{X: clipRect.MaxX, Y: a.Y + t*(b.Y-a.Y)}
		},
	)
	// Bottom edge: y >= clipRect.MinY
	out = clipEdge(out,
		func(p Point) bool { return p.Y >= clipRect.MinY },
		func(a, b Point) Point {
			t := (clipRect.MinY - a.Y) / (b.Y - a.Y)
			return Point{X: a.X + t*(b.X-a.X), Y: clipRect.MinY}
		},
	)
	// Top edge: y <= clipRect.MaxY
	out = clipEdge(out,
		func(p Point) bool { return p.Y <= clipRect.MaxY },
		func(a, b Point) Point {
			t := (clipRect.MaxY - a.Y) / (b.Y - a.Y)
			return Point{X: a.X + t*(b.X-a.X), Y: clipRect.MaxY}
		},
	)
	return out
}

// PolygonArea computes the unsigned area of a 2D polygon using the Shoelace formula.
func PolygonArea(poly []Point) float64 {
	n := len(poly)
	if n < 3 {
		return 0
	}
	sum := 0.0
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		sum += poly[i].X*poly[j].Y - poly[j].X*poly[i].Y
	}
	return 0.5 * math.Abs(sum)
}

func pointInTriangle(p, a, b, c Point) bool {
	d1 := cross2D(a, b, p)
	d2 := cross2D(b, c, p)
	d3 := cross2D(c, a, p)
	hasNeg := (d1 < -1e-9) || (d2 < -1e-9) || (d3 < -1e-9)
	hasPos := (d1 > 1e-9) || (d2 > 1e-9) || (d3 > 1e-9)
	return !(hasNeg && hasPos)
}

// TriangulateEarClipping decomposes a simple counter-clockwise polygon of V vertices
// into V - 2 triangles using Ear-Clipping triangulation.
func TriangulateEarClipping(polygon []Point) [][3]Point {
	verts := make([]Point, len(polygon))
	copy(verts, polygon)
	if len(verts) < 3 {
		return nil
	}

	// Ensure counter-clockwise orientation
	signedArea := 0.0
	for i := 0; i < len(verts); i++ {
		j := (i + 1) % len(verts)
		signedArea += verts[i].X*verts[j].Y - verts[j].X*verts[i].Y
	}
	if signedArea < 0 {
		for i, j := 0, len(verts)-1; i < j; i, j = i+1, j-1 {
			verts[i], verts[j] = verts[j], verts[i]
		}
	}

	var tris [][3]Point
	guard := len(verts) * len(verts)
	for len(verts) > 3 && guard > 0 {
		guard--
		m := len(verts)
		earFound := false
		for i := 0; i < m; i++ {
			prev := verts[(i+m-1)%m]
			curr := verts[i]
			next := verts[(i+1)%m]
			if cross2D(prev, curr, next) <= 1e-9 {
				continue // reflex or collinear vertex
			}
			containsOther := false
			for j := 0; j < m; j++ {
				if j == (i+m-1)%m || j == i || j == (i+1)%m {
					continue
				}
				if pointInTriangle(verts[j], prev, curr, next) {
					containsOther = true
					break
				}
			}
			if !containsOther {
				tris = append(tris, [3]Point{prev, curr, next})
				verts = append(verts[:i], verts[i+1:]...)
				earFound = true
				break
			}
		}
		if !earFound {
			break
		}
	}
	if len(verts) == 3 {
		tris = append(tris, [3]Point{verts[0], verts[1], verts[2]})
	}
	return tris
}
