package delaunay

import (
	"math"
	"testing"
)

func TestTriangulateBowyerWatsonAndVoronoiDual(t *testing.T) {
	// 4 corners of a 10x10 square + 1 interior site at (4, 6)
	pts := []Point2D{
		{X: 0, Y: 0, ID: "sw"},
		{X: 10, Y: 0, ID: "se"},
		{X: 10, Y: 10, ID: "ne"},
		{X: 0, Y: 10, ID: "nw"},
		{X: 4, Y: 6, ID: "center"},
	}

	res, err := TriangulateBowyerWatson(pts)
	if err != nil {
		t.Fatalf("TriangulateBowyerWatson failed: %v", err)
	}
	if !res.EmptyCircleVerified {
		t.Fatalf("expected global Delaunay empty-circumcircle property to hold")
	}
	// 4 hull vertices + 1 interior point => 2*1 + 4 - 2 = 4 triangles
	if len(res.Triangles) != 4 {
		t.Fatalf("expected 4 Delaunay triangles, got %d", len(res.Triangles))
	}
	// Total mesh area must equal the 10x10 square area = 100
	if math.Abs(res.TotalMeshArea-100.0) > 1e-9 {
		t.Fatalf("expected TotalMeshArea == 100.0, got %.6f", res.TotalMeshArea)
	}
	if math.Abs(res.ConvexHull.Area-100.0) > 1e-9 || math.Abs(res.ConvexHull.Perimeter-40.0) > 1e-9 {
		t.Fatalf("unexpected convex hull metrics: %+v", res.ConvexHull)
	}
	// 8 edges total (4 boundary + 4 interior spokes) -> 8 Voronoi ridges (4 bounded, 4 unbounded)
	if len(res.VoronoiEdges) != 8 {
		t.Fatalf("expected 8 Voronoi edges, got %d", len(res.VoronoiEdges))
	}
}

func TestPointInPolygon(t *testing.T) {
	poly := []Point2D{
		{X: 0, Y: 0},
		{X: 10, Y: 0},
		{X: 10, Y: 10},
		{X: 0, Y: 10},
	}
	if !PointInPolygon(Point2D{X: 5, Y: 5}, poly) {
		t.Fatalf("expected (5,5) inside square")
	}
	if PointInPolygon(Point2D{X: 15, Y: 5}, poly) {
		t.Fatalf("expected (15,5) outside square")
	}
}
