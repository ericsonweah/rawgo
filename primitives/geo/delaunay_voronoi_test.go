package geo

import "testing"

func TestDelaunayVoronoiMeshInGeo(t *testing.T) {
	sites := []GeoSite2D{
		{ID: "station-sw", X: 0, Y: 0},
		{ID: "station-se", X: 10, Y: 0},
		{ID: "station-ne", X: 10, Y: 10},
		{ID: "station-nw", X: 0, Y: 10},
		{ID: "station-hub", X: 4, Y: 6},
	}
	rep := BuildGeoDelaunayVoronoiMesh(sites, GeoSite2D{X: 4.2, Y: 5.8})
	if !rep.EmptyCircleVerified || rep.TriangleCount != 4 {
		t.Fatalf("expected 4 verified Delaunay triangles, got %+v", rep)
	}
	if rep.NearestSiteID != "station-hub" {
		t.Fatalf("expected nearest Voronoi site 'station-hub', got %s", rep.NearestSiteID)
	}
}
