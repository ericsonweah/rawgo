package scheduler_test

import (
	"context"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestValidateAndPreviewCronAndLeasedDispatcher(t *testing.T) {
	base := time.Date(2026, 11, 19, 16, 0, 0, 0, time.UTC)
	runs, canon, err := scheduler.ValidateAndPreviewCron("*/15 * * * *", "UTC", base, 3)
	if err != nil {
		t.Fatalf("ValidateAndPreviewCron: %v", err)
	}
	if canon != "*/15 * * * *" || len(runs) != 3 {
		t.Fatalf("unexpected preview: canon=%q runs=%v", canon, runs)
	}

	coord := scheduler.NewMemoryLeaseCoordinator()
	dispA := scheduler.NewLeasedCronDispatcher(coord.WithOwner("node-a"))
	dispB := scheduler.NewLeasedCronDispatcher(coord.WithOwner("node-b"))

	ctx := context.Background()
	slot := runs[0]
	tokA, okA, err := dispA.ClaimSlot(ctx, "cron_nightly_cleanup", slot, 30*time.Second)
	if err != nil || !okA || tokA.FencingToken == 0 {
		t.Fatalf("expected dispA to claim slot with fencing token, ok=%v tok=%+v err=%v", okA, tokA, err)
	}
	if _, okB, err := dispB.ClaimSlot(ctx, "cron_nightly_cleanup", slot, 30*time.Second); err != nil || okB {
		t.Fatalf("expected dispB blocked while dispA holds active lease, okB=%v err=%v", okB, err)
	}
	if err := dispA.CompleteSlot(ctx, tokA); err != nil {
		t.Fatalf("CompleteSlot: %v", err)
	}
	if _, okAgain, err := dispA.ClaimSlot(ctx, "cron_nightly_cleanup", slot, 30*time.Second); err != nil || okAgain {
		t.Fatalf("expected completed slot deduplicated on dispA, okAgain=%v err=%v", okAgain, err)
	}
}
