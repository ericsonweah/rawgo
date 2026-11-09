package spatial

import (
	"fmt"
	"math"
	"testing"
)

func TestHilbertRTreeKNNConvexHullPolygonClippingAndTriangulation(t *testing.T) {
	// 1. Test Hilbert curve locality & R-Tree dynamic splits + k-NN
	rt := NewRTree(4)
	for i := 0; i < 50; i++ {
		x := float64((i % 10) * 10)
		y := float64((i / 10) * 10)
		rt.Insert(Entry{
			ID:     fmt.Sprintf("cell-%02d", i),
			Bounds: Rect{MinX: x, MinY: y, MaxX: x + 5, MaxY: y + 5},
		})
	}
	if rt.Size() != 50 {
		t.Fatalf("expected 50 entries, got %d", rt.Size())
	}

	hits := rt.SearchIntersect(Rect{MinX: 0, MinY: 0, MaxX: 15, MaxY: 15})
	if len(hits) != 4 {
		t.Fatalf("expected 4 intersecting cells in [0..15]x[0..15], got %d", len(hits))
	}

	knn := rt.NearestNeighbors(2.0, 2.0, 3)
	if len(knn) != 3 || knn[0].ID != "cell-00" {
		t.Fatalf("expected nearest neighbor cell-00, got %+v", knn)
	}

	// 2. Test Monotone-Chain Convex Hull
	pts := []Point{
		{0, 0}, {10, 0}, {10, 10}, {0, 10},
		{5, 5}, {3, 7}, {8, 2}, // interior points
	}
	hull := ConvexHull(pts)
	if len(hull) != 4 || math.Abs(PolygonArea(hull)-100.0) > 1e-6 {
		t.Fatalf("expected 4-vertex hull with area 100, got len=%d area=%f", len(hull), PolygonArea(hull))
	}

	// 3. Test Sutherland-Hodgman Polygon Clipping
	// Clip [0,0]-[10,0]-[10,10]-[0,10] against [2,2]-[8,8] -> area must be 36.0
	clipped := ClipPolygonSutherlandHodgman(hull, Rect{MinX: 2, MinY: 2, MaxX: 8, MaxY: 8})
	if math.Abs(PolygonArea(clipped)-36.0) > 1e-6 {
		t.Fatalf("expected clipped polygon area 36.0, got %f", PolygonArea(clipped))
	}

	// 4. Test Ear-Clipping Triangulation on a non-convex L-shaped 6-vertex polygon
	// Area = 10*10 - 6*6 = 64.0; V=6 -> V-2 = 4 triangles
	lPoly := []Point{
		{0, 0}, {10, 0}, {10, 4}, {4, 4}, {4, 10}, {0, 10},
	}
	tris := TriangulateEarClipping(lPoly)
	if len(tris) != 4 {
		t.Fatalf("expected V-2 = 4 triangles for 6-vertex L-polygon, got %d", len(tris))
	}
	triAreaSum := 0.0
	for _, tr := range tris {
		triAreaSum += PolygonArea([]Point{tr[0], tr[1], tr[2]})
	}
	if math.Abs(triAreaSum-64.0) > 1e-6 {
		t.Fatalf("expected sum of ear-clipped triangle areas == 64.0, got %f", triAreaSum)
	}
}
