package sim

import (
	"math"
	"testing"
)

func TestSimulateTrafficShockwaveFVM1D(t *testing.T) {
	n := 40
	initCells := make([]float64, n)
	for i := 0; i < n; i++ {
		x := (float64(i) + 0.5) / float64(n)
		initCells[i] = 1.0 + 0.4*math.Sin(2.0*math.Pi*x)
	}
	rep, err := SimulateTrafficShockwaveFVM1D(initCells, 1.0, 30, 0.004)
	if err != nil {
		t.Fatalf("SimulateTrafficShockwaveFVM1D failed: %v", err)
	}
	if !rep.MassConserved || !rep.TVDVerified {
		t.Fatalf("expected conserved mass and TVD evolution, got %+v", rep)
	}
}
