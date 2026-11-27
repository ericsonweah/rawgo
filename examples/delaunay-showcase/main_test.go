package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
)

func TestDelaunayShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	tri := rep["triangulation"].(*delaunay.TriangulationResult)
	if !tri.EmptyCircleVerified || len(tri.Triangles) != 4 {
		t.Fatalf("expected valid 4-triangle Delaunay mesh, got %+v", tri)
	}
	if !rep["center_in_hull"].(bool) {
		t.Fatalf("expected (5,5) inside convex hull")
	}
}
