package main

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/notify"
)

func TestNotifyShowcaseScenarios(t *testing.T) {
	summary, err := RunShowcase(context.Background())
	if err != nil {
		t.Fatalf("RunShowcase: %v", err)
	}
	if summary.MinimalOutcome != notify.OutcomeConfirmed || summary.MinimalMaskedDestination != "d***r@example.org" {
		t.Fatalf("unexpected Scenario 1 result: %+v", summary)
	}
	if summary.FallbackPrimaryOutcome != notify.OutcomeFailedPermanent || summary.FallbackSecondaryOutcome != notify.OutcomeConfirmed {
		t.Fatalf("unexpected Scenario 2a fallback result: %+v", summary)
	}
	if summary.UncertainPrimaryOutcome != notify.OutcomeUncertain || summary.UncertainFallbackInvoked {
		t.Fatalf("Scenario 2b uncertain outcome must not invoke fallback: %+v", summary)
	}
	if summary.QuietHoursOutcome != notify.OutcomeDeferred || summary.QuietHoursNextEligibleAt != "2026-03-08T11:00:00Z" {
		t.Fatalf("unexpected Scenario 3a quiet hours DST result: %+v", summary)
	}
	if summary.StalePlanPostOptOut != notify.ReasonOptedOutAfterPlan {
		t.Fatalf("expected ReasonOptedOutAfterPlan, got %s", summary.StalePlanPostOptOut)
	}
	if summary.BatchConfirmedCount != 2 || summary.BatchSuppressedCount != 2 || summary.BatchFailedCount != 1 {
		t.Fatalf("unexpected Scenario 4 batch counts: %+v", summary)
	}
	if summary.OutboxCrashRecovered != notify.OutboxStateUncertain {
		t.Fatalf("expected OutboxStateUncertain after crash recovery, got %s", summary.OutboxCrashRecovered)
	}
}
