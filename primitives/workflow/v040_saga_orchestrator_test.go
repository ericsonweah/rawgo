package workflow

import (
	"context"
	"slices"
	"sync"
	"testing"
)

func TestSagaOrchestratorForwardReverseCompensationAndDeterministicReplay(t *testing.T) {
	ctx := context.Background()
	var (
		mu       sync.Mutex
		sideLog  []string
	)
	orch := NewSagaOrchestrator(nil, func(_ context.Context, direction string, step SagaStepSpec) (string, error) {
		mu.Lock()
		sideLog = append(sideLog, direction+":"+step.StepID)
		mu.Unlock()
		return direction + "_ok:" + step.StepID, nil
	})

	// 1. Happy-path 4-step saga
	okRun, err := orch.ExecuteSaga(ctx, "saga_ok_1", "blue-green-cutover", "org_acme", DefaultDeploymentSagaSteps(""))
	if err != nil {
		t.Fatalf("ExecuteSaga happy path failed: %v", err)
	}
	if okRun.Outcome != "completed" || okRun.CompletedSteps != 4 || okRun.CompensatedSteps != 0 || okRun.ProgressPct != 100 {
		t.Fatalf("unexpected happy-path saga summary: %+v", okRun)
	}

	// 2. Partial failure on step 3 ("warm_canary") -> MUST compensate step 2 then step 1 in strict LIFO reverse order!
	mu.Lock()
	sideLog = nil
	mu.Unlock()

	compRun, err := orch.ExecuteSaga(ctx, "saga_fail_3", "canary-cutover", "org_acme", DefaultDeploymentSagaSteps("warm_canary"))
	if err != nil {
		t.Fatalf("ExecuteSaga compensated path failed: %v", err)
	}
	if compRun.Outcome != "compensated" || compRun.FailedAtStep != "warm_canary" || compRun.CompletedSteps != 2 || compRun.CompensatedSteps != 2 {
		t.Fatalf("expected 2 completed & 2 compensated steps on warm_canary failure, got %+v", compRun)
	}
	wantCompOrder := []string{"schema_fence", "reserve_slot"}
	if !slices.Equal(compRun.CompensationOrder, wantCompOrder) {
		t.Fatalf("expected reverse LIFO compensation order %v, got %v", wantCompOrder, compRun.CompensationOrder)
	}

	mu.Lock()
	callsBeforeReplay := len(sideLog)
	mu.Unlock()

	// 3. Deterministic journal replay -> MUST produce identical JournalDigestSHA256 and ReplayHits > 0 with ZERO re-executed side effects!
	replayed, err := orch.ReplaySaga(ctx, "saga_fail_3")
	if err != nil {
		t.Fatalf("ReplaySaga failed: %v", err)
	}
	mu.Lock()
	callsAfterReplay := len(sideLog)
	mu.Unlock()
	if callsAfterReplay != callsBeforeReplay {
		t.Fatalf("expected zero duplicate activity executions during deterministic replay (%d -> %d)", callsBeforeReplay, callsAfterReplay)
	}
	if replayed.ReplayHits < 4 || replayed.JournalDigestSHA256 != compRun.JournalDigestSHA256 {
		t.Fatalf("unexpected replay summary: %+v vs %+v", replayed, compRun)
	}
}
