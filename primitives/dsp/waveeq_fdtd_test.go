package dsp

import "testing"

func TestSimulateAcousticWaveguideFDTD(t *testing.T) {
	rep, err := SimulateAcousticWaveguideFDTD(65, 80, 0.5)
	if err != nil {
		t.Fatalf("SimulateAcousticWaveguideFDTD failed: %v", err)
	}
	if !rep.CFLStable || rep.RelativeEnergyDrift > 1e-11 {
		t.Fatalf("expected CFL stable and conserved energy, got %+v", rep)
	}
}
