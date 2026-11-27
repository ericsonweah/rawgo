package main

import (
	"context"
	"testing"
	"time"
)

func TestDiscoveryShowcase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rep, err := RunShowcase(ctx)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if rep.LocalDirectEligibleCount != 1 || !rep.LocalStaleDeregisterRejected {
		t.Fatalf("scenario 1 failed: %+v", rep)
	}
	if rep.CrossProcessNetworkAddr != "http://127.0.0.1:19091" || rep.CrossProcessLeaseID == "" {
		t.Fatalf("scenario 2 failed: %+v", rep)
	}
	if !rep.ReadinessTransitionVerified || !rep.DrainingExcludedFromResolve || !rep.LateRenewalRejectedOnExpiry || rep.WatchResyncRecoveredInstances != 1 {
		t.Fatalf("scenario 3 failed: %+v", rep)
	}
	if !rep.GracefulShutdownPreservedOther {
		t.Fatalf("scenario 4 failed: %+v", rep)
	}
}
