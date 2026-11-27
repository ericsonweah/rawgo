package planarity

import "testing"

func TestPlanarIcosahedronPetersenK33AndSubdividedK5(t *testing.T) {
	// 1. Maximal planar icosahedron (V=12, E=30, F=20, V-E+F=2)
	ico, err := Solve(BuildPlanarIcosahedronBenchmark())
	if err != nil {
		t.Fatalf("Solve(Icosahedron): %v", err)
	}
	if !ico.IsPlanar || !ico.EulerFormulaVerified || !ico.GenusZeroVerified || ico.NumFaces != 20 {
		t.Fatalf("expected planar icosahedron with 20 faces and V-E+F=2, got %+v", ico)
	}

	// 2. Petersen graph GP(5,2) (V=10, E=15 <= 3V-6=24, non-planar K_{3,3} subdivision)
	pet, err := Solve(BuildPetersenNonPlanarK33Benchmark())
	if err != nil {
		t.Fatalf("Solve(Petersen): %v", err)
	}
	if pet.IsPlanar || !pet.KuratowskiCertificateVerified || pet.Kuratowski == nil || pet.Kuratowski.Type != "K3,3" {
		t.Fatalf("expected non-planar Petersen graph with verified K3,3 subdivision witness, got %+v", pet)
	}

	// 3. Subdivided K_5 (V=7, E=12 <= 3V-6=15, non-planar K_5 subdivision)
	k5, err := Solve(BuildK5SubdivisionBenchmark())
	if err != nil {
		t.Fatalf("Solve(SubdividedK5): %v", err)
	}
	if k5.IsPlanar || !k5.KuratowskiCertificateVerified || k5.Kuratowski == nil || k5.Kuratowski.Type != "K5" {
		t.Fatalf("expected non-planar subdivided K5 with verified K5 witness, got %+v", k5)
	}
}
