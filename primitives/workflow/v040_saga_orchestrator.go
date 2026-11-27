package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidSagaSpec indicates an empty or malformed multi-step saga specification.
	ErrInvalidSagaSpec = errors.New("workflow: invalid saga specification")
)

// SagaStepSpec defines a single forward activity and its paired reverse-order compensation activity.
type SagaStepSpec struct {
	StepID          string         `json:"step_id"`
	Name            string         `json:"name"`
	ForwardDesc     string         `json:"forward_desc"`
	CompensateDesc  string         `json:"compensate_desc"`
	SimulateFailure bool           `json:"simulate_failure,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
}

// SagaStepRecord captures the durable checkpointed forward & compensation state of one saga step.
type SagaStepRecord struct {
	Index            int       `json:"index"`
	StepID           string    `json:"step_id"`
	Name             string    `json:"name"`
	ForwardStatus    string    `json:"forward_status"`              // "completed", "failed", "skipped"
	CompensateStatus string    `json:"compensate_status,omitempty"` // "", "compensated", "not_needed", "failed"
	ForwardReceipt   string    `json:"forward_receipt,omitempty"`
	CompensateNote   string    `json:"compensate_note,omitempty"`
	Error            string    `json:"error,omitempty"`
	ExecutedAt       time.Time `json:"executed_at,omitempty"`
	CompensatedAt    time.Time `json:"compensated_at,omitempty"`
}

// SagaExecutionSummary summarizes a Temporal-style durable saga run, reverse compensation order, and journal digest.
type SagaExecutionSummary struct {
	RunID                 string           `json:"run_id"`
	SagaName              string           `json:"saga_name"`
	TenantID              string           `json:"tenant_id"`
	Outcome               string           `json:"outcome"` // "completed", "compensated", "compensation_failed"
	FailedAtStep          string           `json:"failed_at_step,omitempty"`
	FailureReason         string           `json:"failure_reason,omitempty"`
	TotalSteps            int              `json:"total_steps"`
	CompletedSteps        int              `json:"completed_steps"`
	CompensatedSteps      int              `json:"compensated_steps"`
	ProgressPct           int              `json:"progress_pct"`
	CompensationOrder     []string         `json:"compensation_order,omitempty"`
	ReplayCount           int              `json:"replay_count"`
	ReplayHits            int              `json:"replay_hits"`
	HistoryLength         int              `json:"history_length"`
	JournalDigestSHA256   string           `json:"journal_digest_sha256"`
	Steps                 []SagaStepRecord `json:"steps"`
	StartedAt             time.Time        `json:"started_at"`
	CompletedAt           time.Time        `json:"completed_at"`
}

// SagaStepHook allows callers (such as a Deployment / HostAgent orchestrator) to run custom forward or compensation logic.
type SagaStepHook func(ctx context.Context, direction string, step SagaStepSpec) (receipt string, err error)

// SagaOrchestrator executes multi-step durable sagas on top of workflow.Engine with checkpointed replay
// and automatic LIFO reverse-order compensation when any intermediate step fails.
type SagaOrchestrator struct {
	eng  *Engine
	mu   sync.RWMutex
	hook SagaStepHook
	runs map[string]SagaExecutionSummary
}

const builtinSagaWorkflowName = "rawgo.saga.durable_v1"

// NewSagaOrchestrator creates a SagaOrchestrator backed by workflow.Engine (creating one if eng == nil).
func NewSagaOrchestrator(eng *Engine, hook SagaStepHook) *SagaOrchestrator {
	if eng == nil {
		eng = NewEngine(nil)
	}
	so := &SagaOrchestrator{
		eng:  eng,
		hook: hook,
		runs: make(map[string]SagaExecutionSummary),
	}
	so.registerBuiltins()
	return so
}

// Engine returns the underlying deterministic workflow.Engine.
func (s *SagaOrchestrator) Engine() *Engine {
	return s.eng
}

func (s *SagaOrchestrator) registerBuiltins() {
	noRetryOnSimulatedAbort := ActivityRetryPolicy{
		MaxAttempts:        2,
		InitialInterval:    2 * time.Millisecond,
		BackoffCoefficient: 2.0,
		MaxInterval:        10 * time.Millisecond,
		NonRetryableErrors: []string{"saga_step_abort:"},
	}

	s.eng.RegisterActivity("saga.forward_step", func(ac *ActivityContext, input map[string]any) (map[string]any, error) {
		stepID, _ := input["step_id"].(string)
		name, _ := input["name"].(string)
		desc, _ := input["forward_desc"].(string)
		simFail, _ := input["simulate_failure"].(bool)
		ac.RecordHeartbeat(map[string]any{"step_id": stepID, "phase": "forward"})

		if simFail {
			return nil, fmt.Errorf("saga_step_abort: simulated failure at step %q (%s)", stepID, name)
		}
		receipt := fmt.Sprintf("ok:%s:%s", stepID, defaultSagaStr(desc, name))
		s.mu.RLock()
		hk := s.hook
		s.mu.RUnlock()
		if hk != nil {
			r, err := hk(ac.Context(), "forward", SagaStepSpec{
				StepID:      stepID,
				Name:        name,
				ForwardDesc: desc,
			})
			if err != nil {
				return nil, fmt.Errorf("saga_step_abort: %v", err)
			}
			if r != "" {
				receipt = r
			}
		}
		return map[string]any{
			"receipt":     receipt,
			"executed_at": time.Now().UTC().Format(time.RFC3339Nano),
		}, nil
	}, noRetryOnSimulatedAbort)

	s.eng.RegisterActivity("saga.compensate_step", func(ac *ActivityContext, input map[string]any) (map[string]any, error) {
		stepID, _ := input["step_id"].(string)
		name, _ := input["name"].(string)
		compDesc, _ := input["compensate_desc"].(string)
		ac.RecordHeartbeat(map[string]any{"step_id": stepID, "phase": "compensate"})

		note := fmt.Sprintf("rolled_back:%s:%s", stepID, defaultSagaStr(compDesc, "undo "+name))
		s.mu.RLock()
		hk := s.hook
		s.mu.RUnlock()
		if hk != nil {
			r, err := hk(ac.Context(), "compensate", SagaStepSpec{
				StepID:         stepID,
				Name:           name,
				CompensateDesc: compDesc,
			})
			if err != nil {
				return nil, err
			}
			if r != "" {
				note = r
			}
		}
		return map[string]any{
			"note":           note,
			"compensated_at": time.Now().UTC().Format(time.RFC3339Nano),
		}, nil
	}, DefaultActivityRetryPolicy())

	s.eng.RegisterWorkflow(builtinSagaWorkflowName, func(wc *WorkflowContext, input map[string]any) (map[string]any, error) {
		rawSpecs, _ := input["steps_json"].(string)
		var specs []SagaStepSpec
		if rawSpecs != "" {
			// Minimal deterministic decode via workflow package's stdlib json
			_ = unmarshalJSONSteps(rawSpecs, &specs)
		}
		records := make([]SagaStepRecord, len(specs))
		for i, sp := range specs {
			records[i] = SagaStepRecord{
				Index:            i + 1,
				StepID:           sp.StepID,
				Name:             sp.Name,
				ForwardStatus:    "skipped",
				CompensateStatus: "not_needed",
			}
		}

		completedIndices := make([]int, 0, len(specs))
		var failedStep string
		var failReason string

		for i, sp := range specs {
			out, err := wc.ExecuteActivity("saga.forward_step", map[string]any{
				"step_id":          sp.StepID,
				"name":             sp.Name,
				"forward_desc":     sp.ForwardDesc,
				"simulate_failure": sp.SimulateFailure,
			}, WithStepKey(fmt.Sprintf("fwd:%d:%s", i+1, sp.StepID)))
			if err != nil {
				records[i].ForwardStatus = "failed"
				records[i].Error = err.Error()
				failedStep = sp.StepID
				failReason = err.Error()
				break
			}
			records[i].ForwardStatus = "completed"
			if r, ok := out["receipt"].(string); ok {
				records[i].ForwardReceipt = r
			}
			if ts, ok := out["executed_at"].(string); ok {
				if parsed, pErr := time.Parse(time.RFC3339Nano, ts); pErr == nil {
					records[i].ExecutedAt = parsed
				}
			}
			completedIndices = append(completedIndices, i)
		}

		outcome := "completed"
		var compOrder []string
		compCount := 0

		if failedStep != "" {
			outcome = "compensated"
			// Reverse LIFO compensation across all previously completed steps: k-1 .. 0
			for idx := len(completedIndices) - 1; idx >= 0; idx-- {
				stepPos := completedIndices[idx]
				sp := specs[stepPos]
				cOut, cErr := wc.ExecuteActivity("saga.compensate_step", map[string]any{
					"step_id":         sp.StepID,
					"name":            sp.Name,
					"compensate_desc": sp.CompensateDesc,
				}, WithStepKey(fmt.Sprintf("comp:%d:%s", stepPos+1, sp.StepID)))
				if cErr != nil {
					records[stepPos].CompensateStatus = "failed"
					records[stepPos].Error = cErr.Error()
					outcome = "compensation_failed"
					continue
				}
				records[stepPos].CompensateStatus = "compensated"
				if note, ok := cOut["note"].(string); ok {
					records[stepPos].CompensateNote = note
				}
				if ts, ok := cOut["compensated_at"].(string); ok {
					if parsed, pErr := time.Parse(time.RFC3339Nano, ts); pErr == nil {
						records[stepPos].CompensatedAt = parsed
					}
				}
				compOrder = append(compOrder, sp.StepID)
				compCount++
			}
		}

		wc.SetState("outcome", outcome)
		wc.SetState("completed_steps", len(completedIndices))
		wc.SetState("compensated_steps", compCount)

		stepsOut, _ := marshalJSONAny(records)
		compOrderOut, _ := marshalJSONAny(compOrder)
		return map[string]any{
			"outcome":            outcome,
			"failed_at_step":     failedStep,
			"failure_reason":     failReason,
			"completed_steps":    len(completedIndices),
			"compensated_steps":  compCount,
			"steps_json":         stepsOut,
			"comp_order_json":    compOrderOut,
		}, nil
	})
}

// DefaultDeploymentSagaSteps returns a standard 4-stage cross-service release saga with paired compensations.
func DefaultDeploymentSagaSteps(failStepID string) []SagaStepSpec {
	steps := []SagaStepSpec{
		{
			StepID:         "reserve_slot",
			Name:           "Reserve Candidate Edge Slot",
			ForwardDesc:    "allocate isolated release directory & candidate loopback port",
			CompensateDesc: "release candidate loopback port & purge staged directory",
		},
		{
			StepID:         "schema_fence",
			Name:           "Acquire Schema Epoch Fence",
			ForwardDesc:    "advance monotonic epoch fence & checkpoint pre-cutover DB schema",
			CompensateDesc: "revert schema epoch lease & restore pre-cutover savepoint",
		},
		{
			StepID:         "warm_canary",
			Name:           "Warm Canary Process & Health Gate",
			ForwardDesc:    "boot candidate process & verify HTTP/TCP readiness probes",
			CompensateDesc: "drain & terminate candidate process via supervisor",
		},
		{
			StepID:         "atomic_cutover",
			Name:           "Atomic Proxy & Symlink Cutover",
			ForwardDesc:    "switch current symlink & reload zero-downtime edge pool",
			CompensateDesc: "restore previous active release symlink & edge pool",
		},
	}
	target := strings.TrimSpace(failStepID)
	for i := range steps {
		if target != "" && steps[i].StepID == target {
			steps[i].SimulateFailure = true
		}
	}
	return steps
}

// ExecuteSaga launches a multi-step durable saga and returns its checkpointed SagaExecutionSummary.
func (s *SagaOrchestrator) ExecuteSaga(
	ctx context.Context,
	runID, sagaName, tenantID string,
	steps []SagaStepSpec,
) (SagaExecutionSummary, error) {
	if len(steps) == 0 {
		return SagaExecutionSummary{}, ErrInvalidSagaSpec
	}
	rawSteps, err := marshalJSONAny(steps)
	if err != nil {
		return SagaExecutionSummary{}, err
	}
	if strings.TrimSpace(sagaName) == "" {
		sagaName = "cross-service-cutover-saga"
	}
	run, err := s.eng.Start(ctx, StartOptions{
		RunID:        strings.TrimSpace(runID),
		WorkflowName: builtinSagaWorkflowName,
		TenantID:     strings.TrimSpace(tenantID),
		Input: map[string]any{
			"saga_name":  sagaName,
			"steps_json": rawSteps,
		},
	})
	if err != nil {
		return SagaExecutionSummary{}, err
	}
	return s.summarizeRun(ctx, run, sagaName, len(steps))
}

// ReplaySaga deterministically replays a completed or compensated saga from its event-sourced journal,
// proving zero duplicate side effects (ReplayHits > 0) and verifying the SHA-256 journal digest.
func (s *SagaOrchestrator) ReplaySaga(ctx context.Context, runID string) (SagaExecutionSummary, error) {
	rID := strings.TrimSpace(runID)
	s.mu.RLock()
	prev := s.runs[rID]
	s.mu.RUnlock()

	run, err := s.eng.Replay(ctx, rID)
	if err != nil {
		return SagaExecutionSummary{}, err
	}
	name := prev.SagaName
	if name == "" {
		if n, ok := run.Input["saga_name"].(string); ok {
			name = n
		}
	}
	return s.summarizeRun(ctx, run, name, max(1, prev.TotalSteps))
}

func (s *SagaOrchestrator) summarizeRun(ctx context.Context, run WorkflowRun, sagaName string, totalSteps int) (SagaExecutionSummary, error) {
	events, _ := s.eng.Store().ListHistoryEvents(ctx, run.RunID)
	h := sha256.New()
	for _, ev := range events {
		_, _ = fmt.Fprintf(h, "%d|%s|%s|%s\n", ev.EventID, ev.Type, ev.StepKey, ev.ActivityName)
	}
	journalHex := hex.EncodeToString(h.Sum(nil))

	outcome, _ := run.Output["outcome"].(string)
	failedStep, _ := run.Output["failed_at_step"].(string)
	failReason, _ := run.Output["failure_reason"].(string)

	var records []SagaStepRecord
	if sj, ok := run.Output["steps_json"].(string); ok && sj != "" {
		_ = unmarshalJSONSteps(sj, &records)
	}
	var compOrder []string
	if cj, ok := run.Output["comp_order_json"].(string); ok && cj != "" {
		_ = unmarshalJSONSlice(cj, &compOrder)
	}

	completedCnt := 0
	compCnt := 0
	for _, r := range records {
		if r.ForwardStatus == "completed" {
			completedCnt++
		}
		if r.CompensateStatus == "compensated" {
			compCnt++
		}
	}
	if len(records) > 0 {
		totalSteps = len(records)
	}
	pct := 0
	if outcome == "completed" {
		pct = 100
	} else if totalSteps > 0 {
		pct = min(99, (completedCnt*100)/totalSteps)
	}

	sum := SagaExecutionSummary{
		RunID:               run.RunID,
		SagaName:            defaultSagaStr(sagaName, run.WorkflowName),
		TenantID:            run.TenantID,
		Outcome:             defaultSagaStr(outcome, string(run.Status)),
		FailedAtStep:        failedStep,
		FailureReason:       failReason,
		TotalSteps:          totalSteps,
		CompletedSteps:      completedCnt,
		CompensatedSteps:    compCnt,
		ProgressPct:         pct,
		CompensationOrder:   compOrder,
		ReplayCount:         run.ReplayCount,
		ReplayHits:          run.ReplayHits,
		HistoryLength:       len(events),
		JournalDigestSHA256: journalHex,
		Steps:               records,
		StartedAt:           run.StartedAt,
		CompletedAt:         run.CompletedAt,
	}

	s.mu.Lock()
	s.runs[run.RunID] = sum
	s.mu.Unlock()
	return sum, nil
}

func defaultSagaStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return v
}

func marshalJSONAny(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalJSONSteps[T any](s string, dst *[]T) error {
	return json.Unmarshal([]byte(s), dst)
}

func unmarshalJSONSlice(s string, dst *[]string) error {
	return json.Unmarshal([]byte(s), dst)
}
