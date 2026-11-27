package main

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/microservice"
)

func TestRunMicroserviceShowcaseStandalone(t *testing.T) {
	rep, err := RunShowcase(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("RunShowcase: %v", err)
	}
	if !rep.ServiceRegistered || !rep.NetworkCallOK || !rep.HybridLocalCallOK || !rep.CircuitRecoveredOK {
		t.Fatalf("unexpected ShowcaseReport: %+v", rep)
	}
	if rep.EventDeliveredCount != 1 {
		t.Fatalf("EventDeliveredCount = %d, want 1", rep.EventDeliveredCount)
	}
	if rep.SagaStatus != microservice.SagaCompensated {
		t.Fatalf("SagaStatus = %s, want compensated", rep.SagaStatus)
	}
}
