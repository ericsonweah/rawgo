package workflow

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkflowEngineDeterministicReplayTimersSignalsQueriesChildWorkflowsAndActivityRetries(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(NewMemoryWorkflowStore())

	var chargeExecCount atomic.Int32
	var notifyExecCount atomic.Int32

	// 1. Register an activity that fails on attempts 1 and 2, emits heartbeats, and succeeds on attempt 3
	eng.RegisterActivity("charge_payment", func(actCtx *ActivityContext, input map[string]any) (map[string]any, error) {
		n := chargeExecCount.Add(1)
		actCtx.RecordHeartbeat(map[string]any{"progress": 50, "attempt": actCtx.Attempt()})
		if actCtx.Attempt() < 3 {
			return nil, errors.New("gateway_timeout_transient")
		}
		actCtx.RecordHeartbeat(map[string]any{"progress": 100, "attempt": actCtx.Attempt()})
		return map[string]any{
			"charge_id":  "ch_9001",
			"amount":     input["amount"],
			"executions": int(n),
		}, nil
	}, ActivityRetryPolicy{
		MaxAttempts:        3,
		InitialInterval:    5 * time.Millisecond,
		BackoffCoefficient: 2.0,
		MaxInterval:        50 * time.Millisecond,
	})

	eng.RegisterActivity("send_receipt", func(actCtx *ActivityContext, input map[string]any) (map[string]any, error) {
		n := notifyExecCount.Add(1)
		return map[string]any{
			"receipt_id": "rcpt_42",
			"executions": int(n),
		}, nil
	})

	// 2. Register a child workflow ("fraud_screening_child")
	var childExecCount atomic.Int32
	eng.RegisterWorkflow("fraud_screening_child", func(wctx *WorkflowContext, input map[string]any) (map[string]any, error) {
		childExecCount.Add(1)
		se := wctx.SideEffect("risk_score", func() map[string]any {
			return map[string]any{"score": 12}
		})
		return map[string]any{
			"approved":   true,
			"risk_score": se["score"],
		}, nil
	})

	// 3. Register parent workflow ("order_fulfillment") with activity retry, child workflow, durable sleep, signal wait, and custom query
	eng.RegisterWorkflow("order_fulfillment", func(wctx *WorkflowContext, input map[string]any) (map[string]any, error) {
		wctx.SetState("phase", "charging")
		wctx.RegisterQuery("order_progress", func(_ map[string]any) (any, error) {
			phase, _ := wctx.GetState("phase")
			return map[string]any{
				"run_id": wctx.RunID(),
				"phase":  phase,
			}, nil
		})

		// Step 1: Execute activity with retries & heartbeats
		chargeOut, err := wctx.ExecuteActivity("charge_payment", map[string]any{"amount": input["amount"]}, WithStepKey("step_charge"))
		if err != nil {
			return nil, err
		}

		// Step 2: Execute child workflow
		wctx.SetState("phase", "screening")
		childOut, err := wctx.ExecuteChild("fraud_screening_child", map[string]any{"order_id": input["order_id"]}, "step_fraud_child")
		if err != nil {
			return nil, err
		}

		// Step 3: Durable timer sleep (suspended because SuspendTimers=true)
		wctx.SetState("phase", "cooling_off_timer")
		if err := wctx.Sleep(10*time.Second, "step_cooldown_timer"); err != nil {
			return nil, err
		}

		// Step 4: Wait for external signal ("warehouse_packed")
		wctx.SetState("phase", "awaiting_warehouse_signal")
		sigPayload, err := wctx.WaitForSignal("warehouse_packed", "step_warehouse_signal")
		if err != nil {
			return nil, err
		}

		// Step 5: Send receipt activity
		wctx.SetState("phase", "completed")
		rcptOut, err := wctx.ExecuteActivity("send_receipt", map[string]any{"tracking": sigPayload["tracking"]}, WithStepKey("step_receipt"))
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"charge_id":  chargeOut["charge_id"],
			"risk_score": childOut["risk_score"],
			"tracking":   sigPayload["tracking"],
			"receipt_id": rcptOut["receipt_id"],
		}, nil
	})

	// Launch workflow with SuspendTimers=true -> should run charge (3 attempts), run child workflow, then suspend at step_cooldown_timer!
	run, err := eng.Start(ctx, StartOptions{
		RunID:         "order-wf-100",
		WorkflowName:  "order_fulfillment",
		TenantID:      "acme",
		Input:         map[string]any{"order_id": "ord-100", "amount": 250.0},
		SuspendTimers: true,
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if run.Status != StatusWaitingTimer || run.WaitingTimerKey != "step_cooldown_timer" {
		t.Fatalf("expected StatusWaitingTimer on step_cooldown_timer, got %+v", run)
	}
	if chargeExecCount.Load() != 3 {
		t.Fatalf("expected 3 attempts for charge_payment, got %d", chargeExecCount.Load())
	}

	// Query workflow while suspended on timer
	qRes, err := eng.Query(ctx, "order-wf-100", "order_progress", nil)
	if err != nil {
		t.Fatalf("Query order_progress failed: %v", err)
	}
	if qRes.(map[string]any)["phase"] != "cooling_off_timer" {
		t.Fatalf("expected phase=cooling_off_timer, got %+v", qRes)
	}

	// Advance timers by +15s -> fires step_cooldown_timer and replays workflow up to WaitForSignal("warehouse_packed")!
	// Crucially, charge_payment and fraud_screening_child MUST NOT re-execute during replay!
	resumed, err := eng.AdvanceTimers(ctx, time.Now().UTC().Add(15*time.Second))
	if err != nil || len(resumed) != 1 {
		t.Fatalf("AdvanceTimers failed: resumed=%+v err=%v", resumed, err)
	}
	if resumed[0].Status != StatusWaitingSignal || resumed[0].WaitingSignal != "warehouse_packed" {
		t.Fatalf("expected StatusWaitingSignal on warehouse_packed, got %+v", resumed[0])
	}
	if chargeExecCount.Load() != 3 {
		t.Fatalf("expected charge_payment NOT to re-run during replay (still 3), got %d", chargeExecCount.Load())
	}

	// Deliver external signal "warehouse_packed" -> workflow resumes via deterministic replay and completes!
	completedRun, err := eng.SendSignal(ctx, "order-wf-100", "warehouse_packed", map[string]any{
		"tracking": "TRK-998877",
	})
	if err != nil {
		t.Fatalf("SendSignal failed: %v", err)
	}
	if completedRun.Status != StatusCompleted || completedRun.Output["tracking"] != "TRK-998877" || completedRun.Output["charge_id"] != "ch_9001" {
		t.Fatalf("unexpected completed workflow run: %+v", completedRun)
	}
	if chargeExecCount.Load() != 3 || notifyExecCount.Load() != 1 {
		t.Fatalf("expected deterministic replay to avoid duplicate side effects: charge=%d notify=%d", chargeExecCount.Load(), notifyExecCount.Load())
	}

	// Explicitly replay the completed workflow from history and verify 0 new activity executions and ReplayHits > 0
	replayedRun, err := eng.Replay(ctx, "order-wf-100")
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if replayedRun.Status != StatusCompleted || chargeExecCount.Load() != 3 || notifyExecCount.Load() != 1 || replayedRun.ReplayHits < 5 {
		t.Fatalf("unexpected replayedRun: %+v (charge=%d notify=%d)", replayedRun, chargeExecCount.Load(), notifyExecCount.Load())
	}

	timeline, err := eng.GetTimeline(ctx, "order-wf-100")
	if err != nil || len(timeline) < 10 {
		t.Fatalf("expected rich timeline history (>=10 events including heartbeats and retries), got %d (err=%v)", len(timeline), err)
	}
}
