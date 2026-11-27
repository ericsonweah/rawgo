package matching

import "testing"

func TestDecomposeDulmageMendelsohnAndHall(t *testing.T) {
	edges := []Edge{
		{U: 0, V: 0}, {U: 0, V: 1}, {U: 0, V: 2},
		{U: 1, V: 2}, {U: 1, V: 3},
		{U: 2, V: 3}, {U: 2, V: 4}, {U: 2, V: 5},
		{U: 3, V: 4}, {U: 3, V: 2},
		{U: 4, V: 5}, {U: 4, V: 6},
		{U: 5, V: 5},
		{U: 6, V: 6}, {U: 6, V: 5},
	}
	rep, err := DecomposeDulmageMendelsohnAndHall(7, 7, edges)
	if err != nil {
		t.Fatalf("DecomposeDulmageMendelsohnAndHall failed: %v", err)
	}
	if rep.Cardinality != 6 || rep.HallDeficiency != 1 || !rep.KonigDualityVerified || !rep.HallCertificateVerified || !rep.BlockUpperTriangularVerified {
		t.Fatalf("unexpected Dulmage-Mendelsohn report: %+v", rep)
	}
}
