package sdp

import (
	"math"
	"testing"
)

func TestLovaszThetaPentagonSqrt5AndGoemansWilliamsonMaxCut(t *testing.T) {
	// 1. Lovász 1979 Shannon-capacity theorem on C_5: theta(C_5) = sqrt(5) = 2.2360679775...
	c5Edges := [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 4}, {4, 0}}
	lov, err := ComputeLovaszTheta(5, c5Edges)
	if err != nil {
		t.Fatalf("ComputeLovaszTheta(C5): %v", err)
	}
	if !lov.SandwichCertificateOK || math.Abs(lov.Theta-math.Sqrt(5.0)) > 1e-7 {
		t.Fatalf("expected theta(C5) == sqrt(5) = %.10f, got %.10f (%+v)", math.Sqrt(5.0), lov.Theta, lov)
	}

	// 2. Goemans-Williamson MAX-CUT on C_5: SDP bound = (25 + 5*sqrt(5))/8 = 4.5225424859..., ExactMaxCut = 4
	mc5, err := SolveMaxCutGoemansWilliamson(BuildPentagonC5MaxCutBenchmark())
	if err != nil {
		t.Fatalf("SolveMaxCutGoemansWilliamson(C5): %v", err)
	}
	wantC5SDP := (25.0 + 5.0*math.Sqrt(5.0)) / 8.0
	if math.Abs(mc5.SDPRelaxationBound-wantC5SDP) > 1e-6 {
		t.Fatalf("expected C5 SDP MaxCut bound %.9f, got %.9f", wantC5SDP, mc5.SDPRelaxationBound)
	}
	if !mc5.GWBoundVerified || !mc5.UpperBoundValid || mc5.RoundedCutValue != 4.0 {
		t.Fatalf("expected GW rounded cut 4.0 and verified GW bound on C5, got %+v", mc5)
	}

	// 3. Goemans-Williamson MAX-CUT on Petersen GP(5,2): SDP bound = 12.5, ExactMaxCut = 12
	pet, err := SolveMaxCutGoemansWilliamson(BuildPetersenMaxCutBenchmark())
	if err != nil {
		t.Fatalf("SolveMaxCutGoemansWilliamson(Petersen): %v", err)
	}
	if math.Abs(pet.SDPRelaxationBound-12.5) > 1e-5 || pet.RoundedCutValue != 12.0 || !pet.GWBoundVerified {
		t.Fatalf("expected Petersen SDP bound 12.5 and rounded cut 12.0, got %+v", pet)
	}
}
