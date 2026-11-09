package sim

import (
	"errors"
	"math"
	"testing"
)

func TestErlangCMMcUniversalScalabilityLawAndDiscreteEventSimulation(t *testing.T) {
	// 1. Test M/M/1 exact analytical solution: lambda=3, mu=4, c=1 -> rho=0.75, W = 1/(mu-lambda) = 1.0, L = 3.0
	mm1, err := SolveMMc(3.0, 4.0, 1)
	if err != nil {
		t.Fatalf("SolveMMc(3, 4, 1) failed: %v", err)
	}
	if math.Abs(mm1.Utilization-0.75) > 1e-6 || math.Abs(mm1.ExpectedSojourn-1.0) > 1e-6 || math.Abs(mm1.ExpectedInSystem-3.0) > 1e-6 {
		t.Fatalf("unexpected M/M/1 metrics: %+v", mm1)
	}

	// Unstable queue (rho >= 1) must return ErrUnstableQueue
	if _, err := SolveMMc(10.0, 4.0, 2); !errors.Is(err, ErrUnstableQueue) {
		t.Fatalf("expected ErrUnstableQueue for lambda=10, c=2, mu=4, got %v", err)
	}

	// 2. Test Universal Scalability Law: sigma=0.05, kappa=0.001 -> PeakConcurrency = sqrt(0.95 / 0.001) = sqrt(950) ~= 30.822
	usl := EvaluateUSL(31, 1000.0, 0.05, 0.001)
	if math.Abs(usl.PeakConcurrency-math.Sqrt(950.0)) > 1e-4 || usl.PredictedThroughput <= 1000.0 {
		t.Fatalf("unexpected USL report: %+v", usl)
	}

	// 3. Test Deterministic Discrete-Event Simulator on M/M/2 (lambda=6, mu=5, c=2 -> rho=0.6)
	analytical, err := SolveMMc(6.0, 5.0, 2)
	if err != nil {
		t.Fatalf("SolveMMc(6, 5, 2) failed: %v", err)
	}
	simRes, err := SimulateMMcQueue(SimulationConfig{
		ArrivalRate:  6.0,
		ServiceRate:  5.0,
		Servers:      2,
		MaxCustomers: 5000,
		Seed:         42,
	})
	if err != nil {
		t.Fatalf("SimulateMMcQueue failed: %v", err)
	}
	if simRes.CompletedRequests != 5000 || math.Abs(simRes.AvgSojournTime-analytical.ExpectedSojourn) > 0.06 {
		t.Fatalf("expected simulated AvgSojournTime (%.4f) close to analytical Erlang-C W (%.4f)",
			simRes.AvgSojournTime, analytical.ExpectedSojourn)
	}
}
