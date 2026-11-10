package spatial

import "testing"

func TestSolveSpatialLaplaceBEM2D(t *testing.T) {
	rep, err := SolveSpatialLaplaceBEM2D(36, 1.0)
	if err != nil {
		t.Fatalf("SolveSpatialLaplaceBEM2D failed: %v", err)
	}
	if !rep.GaussFluxConserved || rep.InteriorL2Error > 0.01 {
		t.Fatalf("expected conserved Gauss flux and interior L2 error < 0.01, got %+v", rep)
	}
}
