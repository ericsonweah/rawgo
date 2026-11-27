// Package geo includes self-contained 2D Bowyer-Watson Delaunay triangulation and Voronoi territorial
// mesh analysis incorporated from github.com/ericsonweah/rawgo/primitives/delaunay per RawGo's zero-dependency policy.
package geo

import "math"

// GeoSite2D represents a planar projected station coordinate.
type GeoSite2D struct {
	ID string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
}

// GeoDelaunayTriangle represents a Delaunay triangle connecting three GeoSite2D indices.
type GeoDelaunayTriangle struct {
	I            int       `json:"i"`
	J            int       `json:"j"`
	K            int       `json:"k"`
	Circumcenter GeoSite2D `json:"circumcenter"`
	Circumradius float64   `json:"circumradius"`
}

// GeoVoronoiMeshReport summarizes the Delaunay mesh and nearest-site Voronoi assignment.
type GeoVoronoiMeshReport struct {
	TriangleCount       int                   `json:"triangle_count"`
	Triangles           []GeoDelaunayTriangle `json:"triangles"`
	EmptyCircleVerified bool                  `json:"empty_circle_verified"`
	NearestSiteID       string                `json:"nearest_site_id"`
	NearestDistance     float64               `json:"nearest_distance"`
}

func geoCircumcircle(a, b, c GeoSite2D) (GeoSite2D, float64, bool) {
	d := 2.0 * (a.X*(b.Y-c.Y) + b.X*(c.Y-a.Y) + c.X*(a.Y-b.Y))
	if math.Abs(d) < 1e-12 {
		return GeoSite2D{}, 0, false
	}
	aSq := a.X*a.X + a.Y*a.Y
	bSq := b.X*b.X + b.Y*b.Y
	cSq := c.X*c.X + c.Y*c.Y
	ux := (aSq*(b.Y-c.Y) + bSq*(c.Y-a.Y) + cSq*(a.Y-b.Y)) / d
	uy := (aSq*(c.X-b.X) + bSq*(a.X-c.X) + cSq*(b.X-a.X)) / d
	dx := a.X - ux
	dy := a.Y - uy
	return GeoSite2D{X: ux, Y: uy}, dx*dx + dy*dy, true
}

func geoInCircumcircle(p, a, b, c GeoSite2D) bool {
	cc, rSq, ok := geoCircumcircle(a, b, c)
	if !ok {
		return false
	}
	dx := p.X - cc.X
	dy := p.Y - cc.Y
	return dx*dx+dy*dy < rSq-1e-9
}

// BuildGeoDelaunayVoronoiMesh triangulates sites via Bowyer-Watson and resolves the Voronoi cell owner for query.
func BuildGeoDelaunayVoronoiMesh(sites []GeoSite2D, query GeoSite2D) *GeoVoronoiMeshReport {
	n := len(sites)
	all := append([]GeoSite2D(nil), sites...)
	all = append(all,
		GeoSite2D{X: -1000, Y: -1000},
		GeoSite2D{X: 0, Y: 2000},
		GeoSite2D{X: 1000, Y: -1000},
	)
	type edge struct{ a, b int }
	mkEdge := func(u, v int) edge {
		if u < v {
			return edge{u, v}
		}
		return edge{v, u}
	}
	type tri struct{ i, j, k int }
	tris := []tri{{n, n + 1, n + 2}}

	for idx := 0; idx < n; idx++ {
		p := all[idx]
		var bad, good []tri
		for _, t := range tris {
			if geoInCircumcircle(p, all[t.i], all[t.j], all[t.k]) {
				bad = append(bad, t)
			} else {
				good = append(good, t)
			}
		}
		ec := make(map[edge]int)
		for _, t := range bad {
			ec[mkEdge(t.i, t.j)]++
			ec[mkEdge(t.j, t.k)]++
			ec[mkEdge(t.k, t.i)]++
		}
		tris = good
		for e, c := range ec {
			if c == 1 {
				tris = append(tris, tri{e.a, e.b, idx})
			}
		}
	}

	var out []GeoDelaunayTriangle
	emptyOK := true
	for _, t := range tris {
		if t.i >= n || t.j >= n || t.k >= n {
			continue
		}
		cc, rSq, ok := geoCircumcircle(sites[t.i], sites[t.j], sites[t.k])
		if !ok {
			continue
		}
		for sIdx, s := range sites {
			if sIdx != t.i && sIdx != t.j && sIdx != t.k && geoInCircumcircle(s, sites[t.i], sites[t.j], sites[t.k]) {
				emptyOK = false
			}
		}
		out = append(out, GeoDelaunayTriangle{
			I:            t.i,
			J:            t.j,
			K:            t.k,
			Circumcenter: cc,
			Circumradius: math.Sqrt(rSq),
		})
	}

	bestID := ""
	bestDist := math.Inf(1)
	for _, s := range sites {
		d := math.Hypot(s.X-query.X, s.Y-query.Y)
		if d < bestDist {
			bestDist = d
			bestID = s.ID
		}
	}

	return &GeoVoronoiMeshReport{
		TriangleCount:       len(out),
		Triangles:           out,
		EmptyCircleVerified: emptyOK,
		NearestSiteID:       bestID,
		NearestDistance:     bestDist,
	}
}
