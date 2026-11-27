package workflow

import (
	"context"
	"errors"
	"testing"
)

func TestLinearTokensNoWeakeningNoContractionAndQuarantineReconcile(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(nil)

	// 1. Valid linear settlement workflow: mints 2 linear tokens, consumes 1 and compensates 1 -> Completed!
	eng.RegisterWorkflow("linear_valid_saga", func(wc *WorkflowContext, input map[string]any) (map[string]any, error) {
		if _, err := wc.MintLinearToken("tok_escrow", "EscrowHold", map[string]any{"minor": 25000}); err != nil {
			return nil, err
		}
		if _, err := wc.MintLinearToken("tok_backup_seat", "SeatHold", nil); err != nil {
			return nil, err
		}
		if err := wc.ConsumeLinearToken("tok_escrow", "settle_ledger", map[string]any{"receipt": "rcpt_1"}); err != nil {
			return nil, err
		}
		if err := wc.CompensateLinearToken("tok_backup_seat", "release_backup_seat", "primary seat confirmed"); err != nil {
			return nil, err
		}
		return map[string]any{"status": "settled"}, nil
	})

	runValid, err := eng.Start(ctx, StartOptions{RunID: "run_linear_valid", WorkflowName: "linear_valid_saga"})
	if err != nil || runValid.Status != StatusCompleted {
		t.Fatalf("expected valid linear saga to complete, got status=%s err=%v", runValid.Status, err)
	}

	// 2. Weakening Violation (Resource Leak): workflow returns nil while leaving tok_leaked unconsumed!
	eng.RegisterWorkflow("linear_leak_saga", func(wc *WorkflowContext, _ map[string]any) (map[string]any, error) {
		_, err := wc.MintLinearToken("tok_leaked", "EscrowHold", nil)
		return map[string]any{"oops": "forgot to consume"}, err
	})
	runLeak, err := eng.Start(ctx, StartOptions{RunID: "run_linear_leak", WorkflowName: "linear_leak_saga"})
	if !errors.Is(err, ErrLinearWeakeningLeak) || runLeak.Status != StatusFailed {
		t.Fatalf("expected ErrLinearWeakeningLeak and StatusFailed, got status=%s err=%v", runLeak.Status, err)
	}

	// 3. Contraction Violation (Double-Spend): workflow attempts to consume tok_once twice!
	eng.RegisterWorkflow("linear_doublespend_saga", func(wc *WorkflowContext, _ map[string]any) (map[string]any, error) {
		if _, err := wc.MintLinearToken("tok_once", "EscrowHold", nil); err != nil {
			return nil, err
		}
		if err := wc.ConsumeLinearToken("tok_once", "first_spend", nil); err != nil {
			return nil, err
		}
		if err := wc.ConsumeLinearToken("tok_once", "second_spend", nil); err != nil {
			return nil, err
		}
		return nil, nil
	})
	runDS, err := eng.Start(ctx, StartOptions{RunID: "run_linear_ds", WorkflowName: "linear_doublespend_saga"})
	if !errors.Is(err, ErrLinearContractionDoubleSpend) || runDS.Status != StatusFailed {
		t.Fatalf("expected ErrLinearContractionDoubleSpend and StatusFailed, got status=%s err=%v", runDS.Status, err)
	}

	// 4. Uncertain Post-Send Network Timeout -> StatusQuarantined -> Out-of-Band Reconcile -> Replay to Completed!
	eng.RegisterWorkflow("linear_quarantine_saga", func(wc *WorkflowContext, _ map[string]any) (map[string]any, error) {
		if _, err := wc.MintLinearToken("tok_wire_42", "WireTransferCapability", map[string]any{"uetr": "uetr-42"}); err != nil {
			return nil, err
		}
		res, qErr := wc.AwaitQuarantineResolution("tok_wire_42", "fednow_send", "post-send TCP EOF before pacs.002 ack")
		if qErr != nil {
			return nil, qErr
		}
		return map[string]any{
			"reconciled_resolution": string(res.Resolution),
			"final_token_state":     string(res.FinalTokenState),
		}, nil
	})

	runQuar, err := eng.Start(ctx, StartOptions{RunID: "run_quar_42", WorkflowName: "linear_quarantine_saga"})
	if !errors.Is(err, ErrWorkflowQuarantined) || runQuar.Status != StatusQuarantined {
		t.Fatalf("expected StatusQuarantined and ErrWorkflowQuarantined, got status=%s err=%v", runQuar.Status, err)
	}
	toksBefore, _ := eng.InspectLinearTokens(ctx, "run_quar_42")
	if len(toksBefore) != 1 || toksBefore[0].State != TokenStateQuarantined {
		t.Fatalf("expected quarantined token state, got %+v", toksBefore)
	}

	// Reconcile out-of-band as confirmed executed on remote rail -> deterministic replay completes cleanly!
	runResolved, err := eng.ResolveQuarantinedToken(ctx, "run_quar_42", "tok_wire_42", ResolutionConfirmedExecuted, map[string]any{
		"camt053_entry_ref": "FEDNOW-99881",
	})
	if err != nil || runResolved.Status != StatusCompleted {
		t.Fatalf("expected reconciled workflow to replay to StatusCompleted, got status=%s err=%v", runResolved.Status, err)
	}
	if runResolved.Output["reconciled_resolution"] != string(ResolutionConfirmedExecuted) {
		t.Fatalf("unexpected reconciled workflow output: %+v", runResolved.Output)
	}
}
