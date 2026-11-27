package main

import (
	"context"
	"testing"
	"time"
)

func TestMinimalStandaloneExample(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rep, err := RunMinimalExample(ctx)
	if err != nil {
		t.Fatalf("RunMinimalExample failed: %v", err)
	}
	if rep.InitialConvergedRevision != "rev-1" || rep.RepairedRevision != "rev-1" {
		t.Fatalf("unexpected revisions in report: %+v", rep)
	}
	if rep.DriftedObservedValue != 1 {
		t.Fatalf("expected drifted observed value 1, got %d", rep.DriftedObservedValue)
	}
	if !rep.CleanShutdown {
		t.Fatalf("expected clean shutdown")
	}
}

func TestEdgeRoutingMultiStepScenario(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rep, err := RunEdgeRoutingScenario(ctx)
	if err != nil {
		t.Fatalf("RunEdgeRoutingScenario failed: %v", err)
	}
	if !rep.CertConverged {
		t.Fatalf("expected certificate prerequisite to converge")
	}
	if !rep.RouteBlockedThenWoken {
		t.Fatalf("expected IngressRoute to block on prerequisite TLSCertificate and wake automatically")
	}
	if !rep.UncertainHealedIdempotent {
		t.Fatalf("expected uncertain external effect to be verified and healed idempotently")
	}
	if !rep.DriftRepaired {
		t.Fatalf("expected out-of-band drift to be detected and repaired")
	}
	if !rep.PermanentFailureHalted || !rep.RecoveredOnNewRevision {
		t.Fatalf("expected permanent failure to halt and recover on new revision: %+v", rep)
	}
	if !rep.DeletedAndRecreated || !rep.StaleIncarnationFenced {
		t.Fatalf("expected deletion/recreation and stale incarnation fencing: %+v", rep)
	}
	if !rep.CleanShutdown {
		t.Fatalf("expected clean shutdown")
	}
}
