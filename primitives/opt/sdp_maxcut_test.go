package opt

import (
	"math"
	"testing"
)

func TestSolveMaxCutSDP(t *testing.T) {
	// Pentagon C_5: exact MAX-CUT = 4, Goemans-Williamson SDP bound = 25*(5 + sqrt(5))/16 / ... = 5*(1 - cos(4pi/5))/2 = 4.5225424859
	edges := []SDPMaxCutEdge{
		{U: 0, V: 1, W: 1},
		{U: 1, V: 2, W: 1},
		{U: 2, V: 3, W: 1},
		{U: 3, V: 4, W: 1},
		{U: 4, V: 0, W: 1},
	}
	rep, err := SolveMaxCutSDP(5, edges, 64, 42)
	if err != nil {
		t.Fatalf("SolveMaxCutSDP C_5: %v", err)
	}
	expectedBound := 2.5 * (1.0 - math.Cos(4.0*math.Pi/5.0))
	if math.Abs(rep.SDPRelaxationBound-expectedBound) > 1e-5 {
		t.Fatalf("expected C_5 SDP bound %.8f, got %.8f", expectedBound, rep.SDPRelaxationBound)
	}
	if !rep.PSDConeVerified || !rep.ZeroDualityGapVerified || !rep.GWBoundVerified || math.Abs(rep.RoundedCutValue-4.0) > 1e-9 {
		t.Fatalf("unexpected SDP report: %+v", rep)
	}
}
