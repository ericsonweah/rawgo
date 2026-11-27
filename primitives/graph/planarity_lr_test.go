package graph

import "testing"

func TestGraphPlanarityLRPlanarCubeAndNonPlanarK33(t *testing.T) {
	// 3D Cube Q_3: 8 vertices, 12 edges, 6 quadrilateral faces (8 - 12 + 6 = 2)
	cube := []PlanarityEdge{
		{0, 1}, {1, 2}, {2, 3}, {3, 0},
		{4, 5}, {5, 6}, {6, 7}, {7, 4},
		{0, 4}, {1, 5}, {2, 6}, {3, 7},
	}
	rep, err := TestGraphPlanarityLR(8, cube)
	if err != nil {
		t.Fatalf("TestGraphPlanarityLR(cube): %v", err)
	}
	if !rep.IsPlanar || !rep.EulerFormulaVerified || rep.NumFaces != 6 {
		t.Fatalf("expected planar cube with 6 faces and Euler V-E+F=2, got %+v", rep)
	}

	// K_{3,3} utility graph: 6 vertices, 9 edges -> non-planar K_{3,3} witness
	var k33 []PlanarityEdge
	for u := 0; u < 3; u++ {
		for v := 3; v < 6; v++ {
			k33 = append(k33, PlanarityEdge{U: u, V: v})
		}
	}
	repNon, err := TestGraphPlanarityLR(6, k33)
	if err != nil {
		t.Fatalf("TestGraphPlanarityLR(K3,3): %v", err)
	}
	if repNon.IsPlanar || !repNon.KuratowskiCertificateVerified || repNon.ObstructionType != "K3,3" {
		t.Fatalf("expected non-planar K3,3 obstruction, got %+v", repNon)
	}
}
