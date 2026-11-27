package twopc

import (
	"errors"
	"reflect"
	"testing"
)

func TestTwoPhaseCommitCompensationPresumedAbortAndDeadlockDetection(t *testing.T) {
	coord := NewCoordinator()

	// 1. Successful 2PC Commit across 3 participants
	var committed []string
	rec1, err := coord.Execute("tx-100", []Participant{
		{ID: "orders-db", Prepare: func(string) (bool, error) { return true, nil }, Commit: func(string) error { committed = append(committed, "orders-db"); return nil }},
		{ID: "payments-db", Prepare: func(string) (bool, error) { return true, nil }, Commit: func(string) error { committed = append(committed, "payments-db"); return nil }},
		{ID: "inventory-db", Prepare: func(string) (bool, error) { return true, nil }, Commit: func(string) error { committed = append(committed, "inventory-db"); return nil }},
	})
	if err != nil || rec1.State != StateCommitted || len(committed) != 3 {
		t.Fatalf("expected tx-100 StateCommitted with 3 commits, got state=%s err=%v", rec1.State, err)
	}

	// 2. Abort & deterministic reverse-order Saga compensation when 3rd participant votes NO
	var compensated []string
	rec2, err := coord.Execute("tx-200", []Participant{
		{ID: "step-1", Prepare: func(string) (bool, error) { return true, nil }, Compensate: func(string) error { compensated = append(compensated, "step-1"); return nil }},
		{ID: "step-2", Prepare: func(string) (bool, error) { return true, nil }, Compensate: func(string) error { compensated = append(compensated, "step-2"); return nil }},
		{ID: "step-3-fail", Prepare: func(string) (bool, error) { return false, nil }},
	})
	if !errors.Is(err, ErrParticipantAborted) || rec2.State != StateCompensated {
		t.Fatalf("expected ErrParticipantAborted & StateCompensated, got state=%s err=%v", rec2.State, err)
	}
	if !reflect.DeepEqual(compensated, []string{"step-2", "step-1"}) {
		t.Fatalf("expected reverse compensation order [step-2, step-1], got %v", compensated)
	}

	// 3. Presumed-Abort Crash Recovery
	var crashCompensated bool
	coord.SimulateInFlightPrepared("tx-crash-300", []Participant{
		{ID: "ledger-shard", Compensate: func(string) error { crashCompensated = true; return nil }},
	})
	recovered := coord.RecoverInFlight()
	if len(recovered) != 1 || recovered[0] != "tx-crash-300" || !crashCompensated {
		t.Fatalf("expected tx-crash-300 recovered and compensated, got %v", recovered)
	}

	// 4. Wait-For Graph Deadlock Cycle Detection
	lm := NewLockManager()
	_, _ = lm.Acquire("tx-A", "row-1")
	_, _ = lm.Acquire("tx-B", "row-2")
	if _, err := lm.Acquire("tx-A", "row-2"); err != nil {
		t.Fatalf("tx-A waiting on tx-B should not deadlock yet: %v", err)
	}
	cycle, err := lm.Acquire("tx-B", "row-1")
	if !errors.Is(err, ErrDeadlockDetected) || len(cycle) < 3 {
		t.Fatalf("expected ErrDeadlockDetected cycle, got cycle=%v err=%v", cycle, err)
	}
}
