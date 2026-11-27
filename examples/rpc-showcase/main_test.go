package main

import (
	"context"
	"testing"
)

func TestRPCShowcaseEndToEnd(t *testing.T) {
	sum, err := RunShowcase(context.Background())
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if sum.MTLSReservationID != "RES-1" {
		t.Fatalf("expected MTLSReservationID=RES-1, got %q", sum.MTLSReservationID)
	}
	if sum.NegotiatedVersion != "v1.2" {
		t.Fatalf("expected NegotiatedVersion=v1.2, got %q", sum.NegotiatedVersion)
	}
	if sum.VerifiedPeerCN != "checkout-caller.local" {
		t.Fatalf("expected VerifiedPeerCN=checkout-caller.local, got %q", sum.VerifiedPeerCN)
	}
	if !sum.IdempotentReplayHit {
		t.Fatalf("expected IdempotentReplayHit=true")
	}
	if !sum.ConflictRejected {
		t.Fatalf("expected ConflictRejected=true")
	}
	if sum.HTTPReservationID != "RES-2" {
		t.Fatalf("expected HTTPReservationID=RES-2, got %q", sum.HTTPReservationID)
	}
	if !sum.CancelPropagated {
		t.Fatalf("expected CancelPropagated=true")
	}
}
