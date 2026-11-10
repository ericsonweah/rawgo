package delaunay

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInsufficientPoints indicates fewer than 3 non-collinear points were provided.
	ErrInsufficientPoints = errors.New("delaunay: at least 3 non-collinear points are required")
)

// Point2D represents a 2D point in Euclidean space.
type Point2D struct {
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	ID string  `json:"id,omitempty"`
}

// EdgeIdx represents an undirected edge between two point indices (A < B).
type EdgeIdx struct {
	A int `json:"a"`
	B int `json:"b"`
}

func makeEdgeIdx(u, v int) EdgeIdx {
	if u < v {
		return EdgeIdx{A: u, B: v}
	}
	return EdgeIdx{A: v, B: u}
}

// Triangle represents a counter-clockwise oriented Delaunay triangle over Points[I], Points[J], Points[K].
type Triangle struct {
	I            int     `json:"i"`
	J            int     `json:"j"`
	K            int     `json:"k"`
	Circumcenter Point2D `json:"circumcenter"`
	Circumradius float64 `json:"circumradius"`
	Area         float64 `json:"area"`
}

// VoronoiEdge represents a ridge in the dual Voronoi diagram connecting two triangle circumcenters
// (or extending from a boundary triangle circumcenter along an outward normal ray).
type VoronoiEdge struct {
	SiteA        int      `json:"site_a"`
	SiteB        int      `json:"site_b"`
	FromCenter   Point2D  `json:"from_center"`
	ToCenter     *Point2D `json:"to_center,omitempty"`
	RayDirection *Point2D `json:"ray_direction,omitempty"`
	IsBounded    bool     `json:"is_bounded"`
}

// ConvexHullResult holds the counter-clockwise convex hull vertices, area, and perimeter.
type ConvexHullResult struct {
	Vertices  []Point2D `json:"vertices"`
	Area      float64   `json:"area"`
	Perimeter float64   `json:"perimeter"`
}

// TriangulationResult holds the Bowyer-Watson Delaunay triangulation, dual Voronoi diagram, and convex hull.
type TriangulationResult struct {
	Points              []Point2D        `json:"points"`
	Triangles           []Triangle       `json:"triangles"`
	Edges               []EdgeIdx        `json:"edges"`
	VoronoiEdges        []VoronoiEdge    `json:"voronoi_edges"`
	ConvexHull          ConvexHullResult `json:"convex_hull"`
	TotalMeshArea       float64          `json:"total_mesh_area"`
	EmptyCircleVerified bool             `json:"empty_circle_verified"`
}

// Orient2D returns twice the signed area of triangle (a, b, c); > 0 if counter-clockwise.
func Orient2D(a, b, c Point2D) float64 {
	return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
}

func dist2D(a, b Point2D) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}

// Circumcircle computes the circumcenter and squared circumradius of triangle (a, b, c).
func Circumcircle(a, b, c Point2D) (Point2D, float64, bool) {
	d := 2.0 * (a.X*(b.Y-c.Y) + b.X*(c.Y-a.Y) + c.X*(a.Y-b.Y))
	if math.Abs(d) < 1e-12 {
		return Point2D{}, 0, false
	}
	aSq := a.X*a.X + a.Y*a.Y
	bSq := b.X*b.X + b.Y*b.Y
	cSq := c.X*c.X + c.Y*c.Y

	ux := (aSq*(b.Y-c.Y) + bSq*(c.Y-a.Y) + cSq*(a.Y-b.Y)) / d
	uy := (aSq*(c.X-b.X) + bSq*(a.X-c.X) + cSq*(b.X-a.X)) / d
	center := Point2D{X: ux, Y: uy}
	dx := a.X - ux
	dy := a.Y - uy
	return center, dx*dx + dy*dy, true
}

// InCircumcircle returns true if point p lies strictly inside the circumcircle of (a, b, c).
func InCircumcircle(p, a, b, c Point2D) bool {
	center, rSq, ok := Circumcircle(a, b, c)
	if !ok {
		return false
	}
	dx := p.X - center.X
	dy := p.Y - center.Y
	return (dx*dx + dy*dy) < rSq-1e-9
}

// TriangulateBowyerWatson computes the 2D Delaunay triangulation of points using the Bowyer-Watson
// incremental empty-circumcircle cavity algorithm, extracts the dual Voronoi diagram, and computes the 2D convex hull.
func TriangulateBowyerWatson(points []Point2D) (*TriangulationResult, error) {
	if len(points) < 3 {
		return nil, ErrInsufficientPoints
	}

	pts := make([]Point2D, len(points))
	copy(pts, points)

	minX, maxX := pts[0].X, pts[0].X
	minY, maxY := pts[0].Y, pts[0].Y
	for _, p := range pts[1:] {
		if p.X < minX {
			minX = p.X
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}

	dx := maxX - minX
	dy := maxY - minY
	deltaMax := math.Max(dx, dy)
	if deltaMax < 1.0 {
		deltaMax = 1.0
	}
	midX := 0.5 * (minX + maxX)
	midY := 0.5 * (minY + maxY)

	// Super-triangle vertices appended at indices n, n+1, n+2
	n := len(pts)
	p0 := Point2D{X: midX - 20.0*deltaMax, Y: midY - deltaMax, ID: "__super_0"}
	p1 := Point2D{X: midX, Y: midY + 20.0*deltaMax, ID: "__super_1"}
	p2 := Point2D{X: midX + 20.0*deltaMax, Y: midY - deltaMax, ID: "__super_2"}
	allPts := append(append([]Point2D(nil), pts...), p0, p1, p2)

	type rawTri struct {
		i, j, k int
	}
	makeCCWTri := func(i, j, k int) rawTri {
		if Orient2D(allPts[i], allPts[j], allPts[k]) < 0 {
			j, k = k, j
		}
		return rawTri{i: i, j: j, k: k}
	}

	triangles := []rawTri{makeCCWTri(n, n+1, n+2)}

	for pIdx := 0; pIdx < n; pIdx++ {
		p := allPts[pIdx]
		var bad []rawTri
		var good []rawTri

		for _, t := range triangles {
			if InCircumcircle(p, allPts[t.i], allPts[t.j], allPts[t.k]) {
				bad = append(bad, t)
			} else {
				good = append(good, t)
			}
		}

		edgeCount := make(map[EdgeIdx]int)
		for _, t := range bad {
			e1 := makeEdgeIdx(t.i, t.j)
			e2 := makeEdgeIdx(t.j, t.k)
			e3 := makeEdgeIdx(t.k, t.i)
			edgeCount[e1]++
			edgeCount[e2]++
			edgeCount[e3]++
		}

		triangles = good
		for e, count := range edgeCount {
			if count == 1 {
				triangles = append(triangles, makeCCWTri(e.A, e.B, pIdx))
			}
		}
	}

	var finalTris []Triangle
	edgeSet := make(map[EdgeIdx]bool)
	var totalArea float64

	for _, t := range triangles {
		if t.i >= n || t.j >= n || t.k >= n {
			continue
		}
		a, b, c := pts[t.i], pts[t.j], pts[t.k]
		area := 0.5 * math.Abs(Orient2D(a, b, c))
		if area < 1e-12 {
			continue
		}
		cc, rSq, ok := Circumcircle(a, b, c)
		if !ok {
			continue
		}
		finalTris = append(finalTris, Triangle{
			I:            t.i,
			J:            t.j,
			K:            t.k,
			Circumcenter: cc,
			Circumradius: math.Sqrt(rSq),
			Area:         area,
		})
		totalArea += area
		edgeSet[makeEdgeIdx(t.i, t.j)] = true
		edgeSet[makeEdgeIdx(t.j, t.k)] = true
		edgeSet[makeEdgeIdx(t.k, t.i)] = true
	}

	if len(finalTris) == 0 {
		return nil, ErrInsufficientPoints
	}

	// Verify global Delaunay empty-circumcircle invariant across all triangles and input points
	emptyCircleOK := true
	for _, t := range finalTris {
		a, b, c := pts[t.I], pts[t.J], pts[t.K]
		for idx, p := range pts {
			if idx == t.I || idx == t.J || idx == t.K {
				continue
			}
			if InCircumcircle(p, a, b, c) {
				emptyCircleOK = false
				break
			}
		}
	}

	edges := make([]EdgeIdx, 0, len(edgeSet))
	for e := range edgeSet {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].A != edges[j].A {
			return edges[i].A < edges[j].A
		}
		return edges[i].B < edges[j].B
	})

	voronoiEdges := ExtractVoronoiDiagram(pts, finalTris)
	hull, err := ConvexHull2D(pts)
	if err != nil {
		return nil, err
	}

	return &TriangulationResult{
		Points:              pts,
		Triangles:           finalTris,
		Edges:               edges,
		VoronoiEdges:        voronoiEdges,
		ConvexHull:          *hull,
		TotalMeshArea:       totalArea,
		EmptyCircleVerified: emptyCircleOK,
	}, nil
}

// ExtractVoronoiDiagram extracts the dual Voronoi edges from a Delaunay triangulation.
func ExtractVoronoiDiagram(points []Point2D, triangles []Triangle) []VoronoiEdge {
	edgeToTris := make(map[EdgeIdx][]int)
	for tIdx, t := range triangles {
		e1 := makeEdgeIdx(t.I, t.J)
		e2 := makeEdgeIdx(t.J, t.K)
		e3 := makeEdgeIdx(t.K, t.I)
		edgeToTris[e1] = append(edgeToTris[e1], tIdx)
		edgeToTris[e2] = append(edgeToTris[e2], tIdx)
		edgeToTris[e3] = append(edgeToTris[e3], tIdx)
	}

	keys := make([]EdgeIdx, 0, len(edgeToTris))
	for e := range edgeToTris {
		keys = append(keys, e)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].A != keys[j].A {
			return keys[i].A < keys[j].A
		}
		return keys[i].B < keys[j].B
	})

	voronoi := make([]VoronoiEdge, 0, len(keys))
	for _, e := range keys {
		tList := edgeToTris[e]
		if len(tList) == 2 {
			c1 := triangles[tList[0]].Circumcenter
			c2 := triangles[tList[1]].Circumcenter
			voronoi = append(voronoi, VoronoiEdge{
				SiteA:      e.A,
				SiteB:      e.B,
				FromCenter: c1,
				ToCenter:   &c2,
				IsBounded:  true,
			})
		} else if len(tList) == 1 {
			t := triangles[tList[0]]
			opposite := t.I
			if opposite == e.A || opposite == e.B {
				opposite = t.J
			}
			if opposite == e.A || opposite == e.B {
				opposite = t.K
			}
			pa, pb, po := points[e.A], points[e.B], points[opposite]
			// Perpendicular to (pb - pa) pointing away from po
			nx := -(pb.Y - pa.Y)
			ny := pb.X - pa.X
			midX := 0.5 * (pa.X + pb.X)
			midY := 0.5 * (pa.Y + pb.Y)
			if nx*(po.X-midX)+ny*(po.Y-midY) > 0 {
				nx = -nx
				ny = -ny
			}
			nm := math.Hypot(nx, ny)
			if nm > 1e-12 {
				nx /= nm
				ny /= nm
			}
			ray := Point2D{X: nx, Y: ny}
			voronoi = append(voronoi, VoronoiEdge{
				SiteA:        e.A,
				SiteB:        e.B,
				FromCenter:   t.Circumcenter,
				RayDirection: &ray,
				IsBounded:    false,
			})
		}
	}
	return voronoi
}

// ConvexHull2D computes the counter-clockwise 2D convex hull of points using Andrew's Monotone Chain.
func ConvexHull2D(points []Point2D) (*ConvexHullResult, error) {
	if len(points) < 3 {
		return nil, ErrInsufficientPoints
	}
	pts := make([]Point2D, len(points))
	copy(pts, points)
	sort.Slice(pts, func(i, j int) bool {
		if pts[i].X != pts[j].X {
			return pts[i].X < pts[j].X
		}
		return pts[i].Y < pts[j].Y
	})

	lower := make([]Point2D, 0, len(pts))
	for _, p := range pts {
		for len(lower) >= 2 && Orient2D(lower[len(lower)-2], lower[len(lower)-1], p) <= 0 {
			lower = lower[:len(lower)-1]
		}
		lower = append(lower, p)
	}

	upper := make([]Point2D, 0, len(pts))
	for i := len(pts) - 1; i >= 0; i-- {
		p := pts[i]
		for len(upper) >= 2 && Orient2D(upper[len(upper)-2], upper[len(upper)-1], p) <= 0 {
			upper = upper[:len(upper)-1]
		}
		upper = append(upper, p)
	}

	hull := append(lower[:len(lower)-1], upper[:len(upper)-1]...)
	if len(hull) < 3 {
		return nil, ErrInsufficientPoints
	}

	var area2 float64
	var perim float64
	k := len(hull)
	for i := 0; i < k; i++ {
		next := hull[(i+1)%k]
		area2 += hull[i].X*next.Y - next.X*hull[i].Y
		perim += dist2D(hull[i], next)
	}

	return &ConvexHullResult{
		Vertices:  hull,
		Area:      0.5 * math.Abs(area2),
		Perimeter: perim,
	}, nil
}

// PointInPolygon determines whether query lies inside (or on the boundary of) polygon using ray-casting.
func PointInPolygon(query Point2D, polygon []Point2D) bool {
	n := len(polygon)
	if n < 3 {
		return false
	}
	inside := false
	j := n - 1
	for i := 0; i < n; i++ {
		pi := polygon[i]
		pj := polygon[j]
		// Check if query lies directly on segment (pj, pi)
		if math.Abs(Orient2D(pj, pi, query)) < 1e-11 &&
			query.X >= math.Min(pj.X, pi.X)-1e-11 && query.X <= math.Max(pj.X, pi.X)+1e-11 &&
			query.Y >= math.Min(pj.Y, pi.Y)-1e-11 && query.Y <= math.Max(pj.Y, pi.Y)+1e-11 {
			return true
		}
		intersects := ((pi.Y > query.Y) != (pj.Y > query.Y)) &&
			(query.X < (pj.X-pi.X)*(query.Y-pi.Y)/(pj.Y-pi.Y)+pi.X)
		if intersects {
			inside = !inside
		}
		j = i
	}
	return inside
}
