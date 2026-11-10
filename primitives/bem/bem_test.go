package bem

import "testing"

func TestSolveLaplaceBEM2DManufacturedHarmonicAndFluxConservation(t *testing.T) {
	res, err := SolveLaplaceBEM2D(BEMRequest{
		CirclePanels:       40,
		Radius:             1.0,
		VerifyManufactured: true,
	})
	if err != nil {
		t.Fatalf("SolveLaplaceBEM2D failed: %v", err)
	}
	if !res.GaussFluxConserved {
		t.Fatalf("expected Gauss net boundary flux conservation, got NetBoundaryFlux=%v", res.NetBoundaryFlux)
	}
	if res.InteriorL2Error > 0.01 || res.InteriorLInfError > 0.02 {
		t.Fatalf("expected accurate interior harmonic representation (L2 < 0.01), got L2=%v, LInf=%v", res.InteriorL2Error, res.InteriorLInfError)
	}
}
