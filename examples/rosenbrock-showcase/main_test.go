package main

import (
	"testing"

	"rawgo.local/primitives/rosenbrock"
)

func TestRosenbrockShowcase(t *testing.T) {
	res, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil || !res.TableauOrderVerified || !res.StabilityVerified || !res.SingleLUPerStepVerified || !res.DAEOrAnalyticalTargetVerified {
		t.Fatalf("rosenbrock showcase check failed: err=%v res=%+v", err, res)
	}
}
