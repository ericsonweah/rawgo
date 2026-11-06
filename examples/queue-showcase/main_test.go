package main

import (
	"context"
	"testing"
)

func TestRunQueueShowcase(t *testing.T) {
	rep, err := runQueueShowcase(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("runQueueShowcase failed: %v", err)
	}
	if rep.IdempotentJobID == "" || !rep.ConflictDetected {
		t.Fatalf("expected idempotent job ID and conflict detection, got %+v", rep)
	}
	if rep.PullReservedAckedID == "" {
		t.Fatalf("expected pull reserved & acked job ID")
	}
	if rep.ReplayedAttemptCnt != 2 {
		t.Fatalf("expected 2 attempt history entries on replayed job (1 failed + 1 completed), got %d", rep.ReplayedAttemptCnt)
	}
	if rep.BackupVerifiedJobs != 3 {
		t.Fatalf("expected 3 live jobs in verified backup, got %d", rep.BackupVerifiedJobs)
	}
	if rep.PurgedCompleted != 3 {
		t.Fatalf("expected 3 completed jobs purged by PurgeTerminal, got %d", rep.PurgedCompleted)
	}
}
