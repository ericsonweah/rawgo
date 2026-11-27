package scheduler_test

import (
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestEvaluateRetentionPolicyPreservesHealthyFloorAndPrunesExcess(t *testing.T) {
	now := time.Date(2026, time.November, 19, 12, 0, 0, 0, time.UTC)

	candidates := []scheduler.RetentionCandidate{
		// Scope env_prod: 4 healthy backups (1h, 12h, 48h, 96h old) + 1 pinned golden snapshot (120h old)
		{ID: "bak_prod_4", Scope: "env_prod", CreatedAt: now.Add(-1 * time.Hour), Healthy: true, SizeBytes: 1000},
		{ID: "bak_prod_3", Scope: "env_prod", CreatedAt: now.Add(-12 * time.Hour), Healthy: true, SizeBytes: 1000},
		{ID: "bak_prod_2", Scope: "env_prod", CreatedAt: now.Add(-48 * time.Hour), Healthy: true, SizeBytes: 2000},
		{ID: "bak_prod_1", Scope: "env_prod", CreatedAt: now.Add(-96 * time.Hour), Healthy: true, SizeBytes: 3000},
		{ID: "bak_prod_golden", Scope: "env_prod", CreatedAt: now.Add(-120 * time.Hour), Healthy: true, Pinned: true, SizeBytes: 4000},

		// Scope env_dormant: only 1 backup that is 30 days old -> MUST be kept by MinHealthyKeep=1!
		{ID: "bak_dormant_only", Scope: "env_dormant", CreatedAt: now.Add(-30 * 24 * time.Hour), Healthy: true, SizeBytes: 5000},
	}

	plan := scheduler.EvaluateRetentionPolicy(now, candidates, scheduler.RetentionPolicy{
		KeepLastN:      2,
		MaxAge:         36 * time.Hour,
		MinHealthyKeep: 1,
		ProtectPinned:  true,
	})

	if len(plan.Prune) != 2 {
		t.Fatalf("expected 2 pruned backups (bak_prod_2 and bak_prod_1), got %d: %+v", len(plan.Prune), plan.Prune)
	}
	if plan.ReclaimedBytes != 5000 {
		t.Fatalf("expected 5000 reclaimed bytes, got %d", plan.ReclaimedBytes)
	}

	keptIDs := make(map[string]bool)
	for _, k := range plan.Kept {
		keptIDs[k.ID] = true
	}
	for _, mustKeep := range []string{"bak_prod_4", "bak_prod_3", "bak_prod_golden", "bak_dormant_only"} {
		if !keptIDs[mustKeep] {
			t.Fatalf("expected %s to be kept, kept=%v", mustKeep, keptIDs)
		}
	}
}
