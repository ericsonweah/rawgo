package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
)

func TestRosenbrockShowcase(t *testing.T) {
	res, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil || !res.TableauOrderVerified || !res.StabilityVerified || !res.SingleLUPerStepVerified || !res.DAEOrAnalyticalTargetVerified {
		t.Fatalf("rosenbrock showcase check failed: err=%v res=%+v", err, res)
	}
}
