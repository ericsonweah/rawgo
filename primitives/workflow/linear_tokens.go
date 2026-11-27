package workflow

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	// ErrLinearWeakeningLeak is returned when a workflow attempts to terminate while one or more
	// minted linear capability tokens remain unconsumed (Girard structural Weakening violation).
	ErrLinearWeakeningLeak = errors.New("workflow/linear: unconsumed linear capability token leaked at workflow exit (Weakening forbidden)")
	// ErrLinearContractionDoubleSpend is returned when a linear capability token is consumed or
	// compensated more than once (Girard structural Contraction violation).
	ErrLinearContractionDoubleSpend = errors.New("workflow/linear: linear capability token already discharged (Contraction / double-spend forbidden)")
	// ErrLinearTokenNotFound indicates a referenced linear token ID has not been minted in the run.
	ErrLinearTokenNotFound = errors.New("workflow/linear: linear capability token not found")
	// ErrWorkflowQuarantined indicates an uncertain external side-effect halted execution in StatusQuarantined
	// awaiting explicit out-of-band reconciliation.
	ErrWorkflowQuarantined = errors.New("workflow/linear: run quarantined on uncertain post-send outcome awaiting reconciliation")
)

// LinearTokenState represents the strict linear lifecycle state of a capability token.
type LinearTokenState string

const (
	TokenStateUnconsumed  LinearTokenState = "unconsumed"
	TokenStateConsumed    LinearTokenState = "consumed"
	TokenStateCompensated LinearTokenState = "compensated"
	TokenStateQuarantined LinearTokenState = "quarantined"
)

// QuarantineResolution specifies the verified out-of-band outcome of a quarantined side effect.
type QuarantineResolution string

const (
	// ResolutionConfirmedExecuted confirms the remote side effect succeeded; discharges token as consumed.
	ResolutionConfirmedExecuted QuarantineResolution = "confirmed_executed"
	// ResolutionConfirmedNotExecuted confirms the remote side effect never took effect; discharges token via compensation.
	ResolutionConfirmedNotExecuted QuarantineResolution = "confirmed_not_executed"
)

// LinearToken tracks a Girard linear resource obligation inside an event-sourced workflow run.
type LinearToken struct {
	TokenID          string               `json:"token_id"`
	ResourceType     string               `json:"resource_type"`
	State            LinearTokenState     `json:"state"`
	DischargedByStep string               `json:"discharged_by_step,omitempty"`
	QuarantineReason string               `json:"quarantine_reason,omitempty"`
	Resolution       QuarantineResolution `json:"resolution,omitempty"`
	Metadata         map[string]any       `json:"metadata,omitempty"`
	Proof            map[string]any       `json:"proof,omitempty"`
	MintedEventID    int64                `json:"minted_event_id"`
	UpdatedEventID   int64                `json:"updated_event_id"`
}

// QuarantineResolutionResult is returned to replaying workflows once a quarantined token is reconciled.
type QuarantineResolutionResult struct {
	TokenID         string               `json:"token_id"`
	Resolution      QuarantineResolution `json:"resolution"`
	FinalTokenState LinearTokenState     `json:"final_token_state"`
	Details         map[string]any       `json:"details,omitempty"`
}

func projectLinearTokens(events []HistoryEvent) map[string]*LinearToken {
	ledger := make(map[string]*LinearToken)
	for _, ev := range events {
		switch ev.Type {
		case EventLinearTokenMinted:
			tokID := strings.TrimSpace(ev.StepKey)
			resType, _ := ev.Input["resource_type"].(string)
			meta, _ := ev.Input["metadata"].(map[string]any)
			ledger[tokID] = &LinearToken{
				TokenID:        tokID,
				ResourceType:   resType,
				State:          TokenStateUnconsumed,
				Metadata:       cloneMap(meta),
				MintedEventID:  ev.EventID,
				UpdatedEventID: ev.EventID,
			}
		case EventLinearTokenConsumed:
			tokID := strings.TrimSpace(ev.StepKey)
			if tok, ok := ledger[tokID]; ok {
				tok.State = TokenStateConsumed
				tok.DischargedByStep = ev.ActivityName
				tok.Proof = cloneMap(ev.Output)
				tok.UpdatedEventID = ev.EventID
			}
		case EventLinearTokenCompensated:
			tokID := strings.TrimSpace(ev.StepKey)
			if tok, ok := ledger[tokID]; ok {
				tok.State = TokenStateCompensated
				tok.DischargedByStep = ev.ActivityName
				tok.Proof = cloneMap(ev.Output)
				tok.UpdatedEventID = ev.EventID
			}
		case EventLinearTokenQuarantined:
			tokID := strings.TrimSpace(ev.StepKey)
			if tok, ok := ledger[tokID]; ok && tok.State == TokenStateUnconsumed {
				tok.State = TokenStateQuarantined
				tok.QuarantineReason = ev.Error
				tok.DischargedByStep = ev.ActivityName
				tok.UpdatedEventID = ev.EventID
			}
		case EventLinearTokenReconciled:
			tokID := strings.TrimSpace(ev.StepKey)
			if tok, ok := ledger[tokID]; ok {
				resStr, _ := ev.Output["resolution"].(string)
				tok.Resolution = QuarantineResolution(resStr)
				tok.Proof = cloneMap(ev.Output)
				tok.UpdatedEventID = ev.EventID
			}
		}
	}
	return ledger
}

func verifyAllLinearTokensDischarged(events []HistoryEvent) error {
	tokens := projectLinearTokens(events)
	if len(tokens) == 0 {
		return nil
	}
	var leaked []string
	for id, tok := range tokens {
		if tok.State != TokenStateConsumed && tok.State != TokenStateCompensated {
			leaked = append(leaked, fmt.Sprintf("%s(%s:%s)", id, tok.ResourceType, tok.State))
		}
	}
	if len(leaked) > 0 {
		sort.Strings(leaked)
		return fmt.Errorf("%w: %s", ErrLinearWeakeningLeak, strings.Join(leaked, ", "))
	}
	return nil
}

func (wc *WorkflowContext) currentEvents() []HistoryEvent {
	evs, err := wc.engine.store.ListHistoryEvents(wc.Context(), wc.RunID())
	if err != nil {
		return wc.history
	}
	return evs
}

// MintLinearToken creates an event-sourced Girard linear capability token that MUST be discharged
// exactly once (via ConsumeLinearToken or CompensateLinearToken) before workflow completion.
func (wc *WorkflowContext) MintLinearToken(tokenID, resourceType string, metadata map[string]any) (LinearToken, error) {
	id := strings.TrimSpace(tokenID)
	rType := strings.TrimSpace(resourceType)
	if id == "" || rType == "" {
		return LinearToken{}, errors.New("workflow/linear: tokenID and resourceType are required")
	}
	evs := wc.currentEvents()
	existing := projectLinearTokens(evs)
	if tok, ok := existing[id]; ok {
		// Deterministic replay hit if already minted in history during an earlier replay pass
		for _, h := range wc.history {
			if h.Type == EventLinearTokenMinted && strings.TrimSpace(h.StepKey) == id {
				wc.replayHits++
				return *tok, nil
			}
		}
		return LinearToken{}, fmt.Errorf("%w: duplicate mint of token %q in same execution", ErrLinearContractionDoubleSpend, id)
	}

	now := time.Now().UTC()
	wc.engine.appendEvent(wc.Context(), wc.RunID(), wc.WorkflowName(), wc.TenantID(), HistoryEvent{
		Type:    EventLinearTokenMinted,
		StepKey: id,
		Input: map[string]any{
			"resource_type": rType,
			"metadata":      cloneMap(metadata),
		},
		Timestamp: now,
	})
	updated := projectLinearTokens(wc.currentEvents())
	return *updated[id], nil
}

// ConsumeLinearToken discharges a linear capability token exactly once on the forward saga path.
// Consuming an already consumed or compensated token fails immediately with ErrLinearContractionDoubleSpend.
func (wc *WorkflowContext) ConsumeLinearToken(tokenID, consumerStep string, proof map[string]any) error {
	id := strings.TrimSpace(tokenID)
	step := strings.TrimSpace(consumerStep)
	if step == "" {
		step = "consume"
	}

	// Check if this exact (tokenID, consumerStep) consumption is already in replay history
	for _, h := range wc.history {
		if h.Type == EventLinearTokenConsumed && strings.TrimSpace(h.StepKey) == id && h.ActivityName == step {
			// Ensure we only replay-hit once per invocation within the same run pass
			key := "__replayed_consume_" + id + "_" + step
			if _, seen := wc.GetState(key); !seen {
				wc.SetState(key, true)
				wc.replayHits++
				return nil
			}
		}
	}

	tokens := projectLinearTokens(wc.currentEvents())
	tok, ok := tokens[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrLinearTokenNotFound, id)
	}
	if tok.State == TokenStateQuarantined {
		return fmt.Errorf("%w: token %q is quarantined", ErrWorkflowQuarantined, id)
	}
	if tok.State != TokenStateUnconsumed {
		return fmt.Errorf("%w: token %q already in state %q (by %s)",
			ErrLinearContractionDoubleSpend, id, tok.State, tok.DischargedByStep)
	}

	wc.engine.appendEvent(wc.Context(), wc.RunID(), wc.WorkflowName(), wc.TenantID(), HistoryEvent{
		Type:         EventLinearTokenConsumed,
		StepKey:      id,
		ActivityName: step,
		Output:       cloneMap(proof),
		Timestamp:    time.Now().UTC(),
	})
	return nil
}

// CompensateLinearToken discharges an unconsumed linear capability token via an explicit
// compensating action (A -o 1), satisfying Girard linearity on saga abort paths.
func (wc *WorkflowContext) CompensateLinearToken(tokenID, compensatorStep, reason string) error {
	id := strings.TrimSpace(tokenID)
	step := strings.TrimSpace(compensatorStep)
	if step == "" {
		step = "compensate"
	}

	for _, h := range wc.history {
		if h.Type == EventLinearTokenCompensated && strings.TrimSpace(h.StepKey) == id && h.ActivityName == step {
			key := "__replayed_compensate_" + id + "_" + step
			if _, seen := wc.GetState(key); !seen {
				wc.SetState(key, true)
				wc.replayHits++
				return nil
			}
		}
	}

	tokens := projectLinearTokens(wc.currentEvents())
	tok, ok := tokens[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrLinearTokenNotFound, id)
	}
	if tok.State == TokenStateQuarantined {
		return fmt.Errorf("%w: token %q is quarantined", ErrWorkflowQuarantined, id)
	}
	if tok.State != TokenStateUnconsumed {
		return fmt.Errorf("%w: token %q already in state %q (by %s)",
			ErrLinearContractionDoubleSpend, id, tok.State, tok.DischargedByStep)
	}

	wc.engine.appendEvent(wc.Context(), wc.RunID(), wc.WorkflowName(), wc.TenantID(), HistoryEvent{
		Type:         EventLinearTokenCompensated,
		StepKey:      id,
		ActivityName: step,
		Error:        reason,
		Output:       map[string]any{"compensation_reason": reason},
		Timestamp:    time.Now().UTC(),
	})
	return nil
}

// AwaitQuarantineResolution places tokenID and the workflow run into StatusQuarantined when an
// external operation returns an uncertain post-send outcome (e.g. network reset after request write).
// Neither automatic retry nor blind compensation executes while quarantined. Once out-of-band
// reconciliation invokes Engine.ResolveQuarantinedToken, deterministic replay returns the verified resolution.
func (wc *WorkflowContext) AwaitQuarantineResolution(tokenID, stepKey, uncertainReason string) (QuarantineResolutionResult, error) {
	id := strings.TrimSpace(tokenID)
	step := strings.TrimSpace(stepKey)
	if step == "" {
		step = "uncertain_step"
	}

	// Check if out-of-band reconciliation has already been recorded in durable history
	evs := wc.currentEvents()
	tokens := projectLinearTokens(evs)
	tok, ok := tokens[id]
	if !ok {
		return QuarantineResolutionResult{}, fmt.Errorf("%w: %q", ErrLinearTokenNotFound, id)
	}
	if tok.Resolution != "" && (tok.State == TokenStateConsumed || tok.State == TokenStateCompensated) {
		wc.replayHits++
		return QuarantineResolutionResult{
			TokenID:         id,
			Resolution:      tok.Resolution,
			FinalTokenState: tok.State,
			Details:         cloneMap(tok.Proof),
		}, nil
	}

	if tok.State == TokenStateUnconsumed {
		wc.engine.appendEvent(wc.Context(), wc.RunID(), wc.WorkflowName(), wc.TenantID(), HistoryEvent{
			Type:         EventLinearTokenQuarantined,
			StepKey:      id,
			ActivityName: step,
			Error:        uncertainReason,
			Timestamp:    time.Now().UTC(),
		})
	}
	return QuarantineResolutionResult{}, fmt.Errorf("%w: token=%s step=%s reason=%s", ErrWorkflowQuarantined, id, step, uncertainReason)
}

// InspectLinearTokens reconstructs the deterministic linear capability token ledger from runID's event log.
func (e *Engine) InspectLinearTokens(ctx context.Context, runID string) ([]LinearToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	evs, err := e.store.ListHistoryEvents(ctx, strings.TrimSpace(runID))
	if err != nil {
		return nil, err
	}
	m := projectLinearTokens(evs)
	out := make([]LinearToken, 0, len(m))
	for _, t := range m {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].MintedEventID < out[j].MintedEventID
	})
	return out, nil
}

// ResolveQuarantinedToken records an authoritative out-of-band reconciliation verdict for a
// quarantined linear capability token, discharges the token accordingly, and deterministically
// replays the workflow run forward from StatusQuarantined.
func (e *Engine) ResolveQuarantinedToken(ctx context.Context, runID, tokenID string, resolution QuarantineResolution, details map[string]any) (WorkflowRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRunID := strings.TrimSpace(runID)
	cleanTokID := strings.TrimSpace(tokenID)
	if resolution != ResolutionConfirmedExecuted && resolution != ResolutionConfirmedNotExecuted {
		return WorkflowRun{}, fmt.Errorf("workflow/linear: unsupported quarantine resolution %q", resolution)
	}

	run, ok, err := e.store.LoadRun(ctx, cleanRunID)
	if err != nil {
		return WorkflowRun{}, err
	}
	if !ok {
		return WorkflowRun{}, ErrWorkflowNotFound
	}
	evs, err := e.store.ListHistoryEvents(ctx, cleanRunID)
	if err != nil {
		return WorkflowRun{}, err
	}
	tokens := projectLinearTokens(evs)
	tok, exists := tokens[cleanTokID]
	if !exists {
		return WorkflowRun{}, fmt.Errorf("%w: %q", ErrLinearTokenNotFound, cleanTokID)
	}
	if tok.State != TokenStateQuarantined {
		return WorkflowRun{}, fmt.Errorf("workflow/linear: token %q is in state %q, expected %q", cleanTokID, tok.State, TokenStateQuarantined)
	}

	outMap := cloneMap(details)
	if outMap == nil {
		outMap = make(map[string]any)
	}
	outMap["resolution"] = string(resolution)
	now := time.Now().UTC()

	e.appendEvent(ctx, run.RunID, run.WorkflowName, run.TenantID, HistoryEvent{
		Type:         EventLinearTokenReconciled,
		StepKey:      cleanTokID,
		ActivityName: "reconcile_quarantine",
		Output:       outMap,
		Timestamp:    now,
	})
	if resolution == ResolutionConfirmedExecuted {
		e.appendEvent(ctx, run.RunID, run.WorkflowName, run.TenantID, HistoryEvent{
			Type:         EventLinearTokenConsumed,
			StepKey:      cleanTokID,
			ActivityName: "reconcile_confirmed_executed",
			Output:       outMap,
			Timestamp:    now,
		})
	} else {
		e.appendEvent(ctx, run.RunID, run.WorkflowName, run.TenantID, HistoryEvent{
			Type:         EventLinearTokenCompensated,
			StepKey:      cleanTokID,
			ActivityName: "reconcile_confirmed_not_executed",
			Output:       outMap,
			Timestamp:    now,
		})
	}

	return e.Replay(ctx, cleanRunID)
}
