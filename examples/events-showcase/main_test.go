package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
)

func TestEventsShowcaseEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	summary, err := RunShowcase(ctx)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}

	// Verify Scenario 1: Multi-subscriber priority order, Once claim, and UnsubscribeWait
	wantOrder1 := "audit:commerce.order.placed,first-order-promo:ord_101,inventory:ord_101"
	if got := strings.Join(summary.MultiSubscriberOrder, ","); got != wantOrder1 {
		t.Fatalf("MultiSubscriberOrder = %q, want %q", got, wantOrder1)
	}
	wantOrder2 := "audit:commerce.order.placed,order-observer:commerce.order.placed"
	if got := strings.Join(summary.PostCleanupOrder, ","); got != wantOrder2 {
		t.Fatalf("PostCleanupOrder = %q, want %q", got, wantOrder2)
	}

	// Verify Scenario 2: Ordered synchronous errors and recovered panic attribution
	if len(summary.SyncFailureOrder) != 4 {
		t.Fatalf("expected all 4 synchronous listeners to run when StopOnFirstError=false, got %v", summary.SyncFailureOrder)
	}
	wantFailed := "step2-tax-service,step3-analytics"
	if got := strings.Join(summary.SyncFailedSubscribers, ","); got != wantFailed {
		t.Fatalf("SyncFailedSubscribers = %q, want %q", got, wantFailed)
	}
	if summary.SyncPanickedCount != 1 {
		t.Fatalf("SyncPanickedCount = %d, want 1", summary.SyncPanickedCount)
	}

	// Verify Scenario 3: Slow subscriber isolation, partial admission, coalescing, eviction, and cancellation
	if summary.FastSubscriberCompleted != 3 || summary.SlowSubscriberCompleted != 1 {
		t.Fatalf("FastSubscriberCompleted=%d (want 3), SlowSubscriberCompleted=%d (want 1)",
			summary.FastSubscriberCompleted, summary.SlowSubscriberCompleted)
	}
	if summary.PartialAdmissionOutcome != event.OutcomePartial {
		t.Fatalf("PartialAdmissionOutcome = %q, want %q", summary.PartialAdmissionOutcome, event.OutcomePartial)
	}
	if summary.QueuedCanceledCount != 1 || summary.CoalescedCount != 1 || summary.EvictedCount < 1 {
		t.Fatalf("unexpected async overload/cancel counters: canceled=%d coalesced=%d evicted=%d",
			summary.QueuedCanceledCount, summary.CoalescedCount, summary.EvictedCount)
	}

	// Verify Scenario 4: Stuck handler diagnostics during bounded shutdown
	if !summary.StuckShutdownTimedOut || summary.StuckActiveWorkersRemaining != 1 || summary.StuckAbandonedQueued != 2 {
		t.Fatalf("unexpected stuck shutdown report: timedOut=%v workers=%d abandoned=%d",
			summary.StuckShutdownTimedOut, summary.StuckActiveWorkersRemaining, summary.StuckAbandonedQueued)
	}
	if len(summary.StuckOccupiedSubscriptions) != 1 {
		t.Fatalf("expected 1 occupied subscription in ShutdownReport, got %v", summary.StuckOccupiedSubscriptions)
	}
}
