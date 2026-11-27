package sim

import "testing"

func TestSimulateFluidQueueTransientODEInSim(t *testing.T) {
	res := SimulateFluidQueueTransientODE(FluidQueueODEParams{
		Servers:              4,
		ServiceRatePerServer: 25.0, // total capacity = 100 req/s
		BaseArrivalRate:      50.0,
		SurgeArrivalRate:     160.0, // overload during [2, 6]s
		SurgeStartSec:        2.0,
		SurgeEndSec:          6.0,
		HorizonSec:           15.0,
		StepSec:              0.05,
		InitialBacklog:       1.0,
	})
	if res.PeakBacklog < 150.0 {
		t.Fatalf("expected significant transient surge backlog > 150, got %.2f", res.PeakBacklog)
	}
	if res.FinalBacklog >= res.PeakBacklog*0.25 {
		t.Fatalf("expected queue drainage after surge ended, peak=%.2f final=%.2f", res.PeakBacklog, res.FinalBacklog)
	}
}
