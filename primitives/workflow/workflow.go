// Package workflow provides a zero-dependency distributed workflow & durable execution engine
// with deterministic event-sourced replay, durable timers/sleeps (workflow.Sleep), child workflows,
// external signal/query channels (workflow.WaitForSignal), activity heartbeats with exponential
// retry policies, and real-time execution timeline hooks.
package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrWorkflowNotFound is returned when a workflow definition or execution run cannot be found.
	ErrWorkflowNotFound = errors.New("workflow: workflow not found")
	// ErrActivityNotFound is returned when an activity definition is not registered.
	ErrActivityNotFound = errors.New("workflow: activity not found")
	// ErrWorkflowSuspended is an internal control sentinel indicating the workflow yielded on a durable timer or signal.
	ErrWorkflowSuspended = errors.New("workflow: execution suspended awaiting signal or timer")
	// ErrQueryNotFound is returned when querying an unregistered workflow query handler.
	ErrQueryNotFound = errors.New("workflow: query handler not found")
	// ErrWorkflowCanceled is returned when a workflow execution is canceled.
	ErrWorkflowCanceled = errors.New("workflow: execution canceled")
)

// WorkflowStatus represents the lifecycle state of a durable workflow execution.
type WorkflowStatus string

const (
	StatusRunning       WorkflowStatus = "running"
	StatusWaitingSignal WorkflowStatus = "waiting_signal"
	StatusWaitingTimer  WorkflowStatus = "waiting_timer"
	StatusCompleted     WorkflowStatus = "completed"
	StatusQuarantined   WorkflowStatus = "quarantined"
	StatusFailed        WorkflowStatus = "failed"
	StatusCanceled      WorkflowStatus = "canceled"
)

// HistoryEventType identifies an event-sourced transition in a workflow's execution timeline.
type HistoryEventType string

const (
	EventWorkflowExecutionStarted   HistoryEventType = "WorkflowExecutionStarted"
	EventWorkflowExecutionCompleted HistoryEventType = "WorkflowExecutionCompleted"
	EventWorkflowExecutionFailed    HistoryEventType = "WorkflowExecutionFailed"
	EventWorkflowExecutionCanceled  HistoryEventType = "WorkflowExecutionCanceled"
	EventActivityTaskScheduled      HistoryEventType = "ActivityTaskScheduled"
	EventActivityTaskHeartbeat      HistoryEventType = "ActivityTaskHeartbeat"
	EventActivityTaskRetried        HistoryEventType = "ActivityTaskRetried"
	EventActivityTaskCompleted      HistoryEventType = "ActivityTaskCompleted"
	EventActivityTaskFailed         HistoryEventType = "ActivityTaskFailed"
	EventTimerStarted               HistoryEventType = "TimerStarted"
	EventTimerFired                 HistoryEventType = "TimerFired"
	EventSignalReceived             HistoryEventType = "SignalReceived"
	EventChildWorkflowStarted       HistoryEventType = "ChildWorkflowStarted"
	EventChildWorkflowCompleted     HistoryEventType = "ChildWorkflowCompleted"
	EventChildWorkflowFailed        HistoryEventType = "ChildWorkflowFailed"
	EventSideEffectRecorded         HistoryEventType = "SideEffectRecorded"
	EventLinearTokenMinted          HistoryEventType = "LinearTokenMinted"
	EventLinearTokenConsumed        HistoryEventType = "LinearTokenConsumed"
	EventLinearTokenCompensated     HistoryEventType = "LinearTokenCompensated"
	EventLinearTokenQuarantined     HistoryEventType = "LinearTokenQuarantined"
	EventLinearTokenReconciled      HistoryEventType = "LinearTokenReconciled"
)

// HistoryEvent records a single immutable step in a workflow's event-sourced execution history.
type HistoryEvent struct {
	EventID      int64            `json:"event_id"`
	RunID        string           `json:"run_id"`
	WorkflowName string           `json:"workflow_name"`
	TenantID     string           `json:"tenant_id,omitempty"`
	Type         HistoryEventType `json:"type"`
	StepKey      string           `json:"step_key,omitempty"`
	ActivityName string           `json:"activity_name,omitempty"`
	SignalName   string           `json:"signal_name,omitempty"`
	ChildRunID   string           `json:"child_run_id,omitempty"`
	Attempt      int              `json:"attempt,omitempty"`
	Input        map[string]any   `json:"input,omitempty"`
	Output       map[string]any   `json:"output,omitempty"`
	Heartbeat    any              `json:"heartbeat,omitempty"`
	Error        string           `json:"error,omitempty"`
	FireAt       time.Time        `json:"fire_at,omitempty"`
	DurationMs   float64          `json:"duration_ms,omitempty"`
	Timestamp    time.Time        `json:"timestamp"`
}

// WorkflowRun represents the current state and metadata of a durable workflow execution.
type WorkflowRun struct {
	RunID           string         `json:"run_id"`
	WorkflowName    string         `json:"workflow_name"`
	TenantID        string         `json:"tenant_id,omitempty"`
	ParentRunID     string         `json:"parent_run_id,omitempty"`
	ParentStepKey   string         `json:"parent_step_key,omitempty"`
	Status          WorkflowStatus `json:"status"`
	Input           map[string]any `json:"input,omitempty"`
	Output          map[string]any `json:"output,omitempty"`
	State           map[string]any `json:"state,omitempty"`
	Error           string         `json:"error,omitempty"`
	WaitingSignal   string         `json:"waiting_signal,omitempty"`
	WaitingTimerKey string         `json:"waiting_timer_key,omitempty"`
	WakeUpAt        time.Time      `json:"wake_up_at,omitempty"`
	HistoryLength   int            `json:"history_length"`
	ReplayCount     int            `json:"replay_count"`
	ReplayHits      int            `json:"replay_hits"`
	StartedAt       time.Time      `json:"started_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
	CompletedAt     time.Time      `json:"completed_at,omitempty"`
}

// SignalMessage represents an external signal delivered to a workflow run.
type SignalMessage struct {
	ID         string         `json:"id"`
	RunID      string         `json:"run_id"`
	TenantID   string         `json:"tenant_id,omitempty"`
	SignalName string         `json:"signal_name"`
	Payload    map[string]any `json:"payload,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// DurableTimer represents a persisted workflow sleep/timer scheduled to fire at FireAt.
type DurableTimer struct {
	TimerID   string    `json:"timer_id"`
	RunID     string    `json:"run_id"`
	TenantID  string    `json:"tenant_id,omitempty"`
	StepKey   string    `json:"step_key"`
	Duration  string    `json:"duration"`
	FireAt    time.Time `json:"fire_at"`
	Fired     bool      `json:"fired"`
	CreatedAt time.Time `json:"created_at"`
}

// ActivityRetryPolicy configures exponential backoff and retry semantics for workflow activities.
type ActivityRetryPolicy struct {
	MaxAttempts        int           `json:"max_attempts"`
	InitialInterval    time.Duration `json:"initial_interval"`
	BackoffCoefficient float64       `json:"backoff_coefficient"`
	MaxInterval        time.Duration `json:"max_interval"`
	HeartbeatTimeout   time.Duration `json:"heartbeat_timeout,omitempty"`
	NonRetryableErrors []string      `json:"non_retryable_errors,omitempty"`
}

// DefaultActivityRetryPolicy returns sensible defaults (3 attempts, 10ms initial backoff, 2.0x multiplier).
func DefaultActivityRetryPolicy() ActivityRetryPolicy {
	return ActivityRetryPolicy{
		MaxAttempts:        3,
		InitialInterval:    10 * time.Millisecond,
		BackoffCoefficient: 2.0,
		MaxInterval:        1 * time.Second,
	}
}

// ActivityOptions customizes a single ExecuteActivity invocation inside a workflow.
type ActivityOptions struct {
	StepKey          string
	RetryPolicy      *ActivityRetryPolicy
	ScheduleToClose  time.Duration
	HeartbeatTimeout time.Duration
}

// ActivityOption is a functional option for ExecuteActivity.
type ActivityOption func(*ActivityOptions)

// WithStepKey sets an explicit deterministic step key for an activity, timer, or child workflow.
func WithStepKey(key string) ActivityOption {
	return func(o *ActivityOptions) {
		o.StepKey = strings.TrimSpace(key)
	}
}

// WithRetryPolicy overrides the retry policy for an activity invocation.
func WithRetryPolicy(policy ActivityRetryPolicy) ActivityOption {
	return func(o *ActivityOptions) {
		o.RetryPolicy = &policy
	}
}

// ActivityContext is passed to activity implementations so they can emit progress heartbeats
// and inspect their current retry attempt number.
type ActivityContext struct {
	ctx          context.Context
	runID        string
	workflowName string
	tenantID     string
	stepKey      string
	activityName string
	attempt      int
	engine       *Engine
	mu           sync.Mutex
	lastBeat     time.Time
	lastDetails  any
}

// Context returns the underlying Go context.Context.
func (ac *ActivityContext) Context() context.Context {
	if ac == nil || ac.ctx == nil {
		return context.Background()
	}
	return ac.ctx
}

// RunID returns the workflow execution RunID.
func (ac *ActivityContext) RunID() string { return ac.runID }

// Attempt returns the 1-based attempt number for this activity execution.
func (ac *ActivityContext) Attempt() int { return ac.attempt }

// RecordHeartbeat records a liveness heartbeat with progress details on the workflow timeline.
func (ac *ActivityContext) RecordHeartbeat(details any) {
	if ac == nil {
		return
	}
	now := time.Now().UTC()
	ac.mu.Lock()
	ac.lastBeat = now
	ac.lastDetails = details
	ac.mu.Unlock()
	if ac.engine != nil {
		ac.engine.appendEvent(ac.Context(), ac.runID, ac.workflowName, ac.tenantID, HistoryEvent{
			Type:         EventActivityTaskHeartbeat,
			StepKey:      ac.stepKey,
			ActivityName: ac.activityName,
			Attempt:      ac.attempt,
			Heartbeat:    details,
			Timestamp:    now,
		})
	}
}

// ActivityFunc is a side-effecting activity function invoked by a workflow.
type ActivityFunc func(ctx *ActivityContext, input map[string]any) (map[string]any, error)

// QueryHandlerFunc evaluates a read-only query against a workflow's state.
type QueryHandlerFunc func(args map[string]any) (any, error)

// WorkflowFunc defines a deterministic workflow state machine function.
type WorkflowFunc func(ctx *WorkflowContext, input map[string]any) (map[string]any, error)

// WorkflowContext provides deterministic workflow primitives (`ExecuteActivity`, `Sleep`, `WaitForSignal`,
// `ExecuteChild`, `SideEffect`, `SetState`, `GetState`, `RegisterQuery`) backed by event-sourced replay.
type WorkflowContext struct {
	baseCtx       context.Context
	engine        *Engine
	run           *WorkflowRun
	history       []HistoryEvent
	seqCounter    int
	replayHits    int
	suspendInline bool

	mu            sync.RWMutex
	state         map[string]any
	queryHandlers map[string]QueryHandlerFunc
}

// Context returns the underlying Go context.Context.
func (wc *WorkflowContext) Context() context.Context {
	if wc == nil || wc.baseCtx == nil {
		return context.Background()
	}
	return wc.baseCtx
}

// RunID returns the workflow execution ID.
func (wc *WorkflowContext) RunID() string {
	return wc.run.RunID
}

// WorkflowName returns the registered workflow definition name.
func (wc *WorkflowContext) WorkflowName() string {
	return wc.run.WorkflowName
}

// TenantID returns the tenant ID associated with the workflow execution.
func (wc *WorkflowContext) TenantID() string {
	return wc.run.TenantID
}

// ReplayHits returns the number of completed history events reused during deterministic replay.
func (wc *WorkflowContext) ReplayHits() int {
	return wc.replayHits
}

// SetState sets a deterministic workflow state variable visible to queries and inspector timelines.
func (wc *WorkflowContext) SetState(key string, val any) {
	wc.mu.Lock()
	if wc.state == nil {
		wc.state = make(map[string]any)
	}
	wc.state[key] = val
	wc.mu.Unlock()
}

// GetState retrieves a workflow state variable.
func (wc *WorkflowContext) GetState(key string) (any, bool) {
	wc.mu.RLock()
	defer wc.mu.RUnlock()
	if wc.state == nil {
		return nil, false
	}
	v, ok := wc.state[key]
	return v, ok
}

// StateSnapshot returns a shallow copy of the workflow's state map.
func (wc *WorkflowContext) StateSnapshot() map[string]any {
	wc.mu.RLock()
	defer wc.mu.RUnlock()
	out := make(map[string]any, len(wc.state))
	for k, v := range wc.state {
		out[k] = v
	}
	return out
}

// RegisterQuery registers a named read-only query handler on this workflow execution.
func (wc *WorkflowContext) RegisterQuery(queryName string, fn QueryHandlerFunc) {
	clean := strings.TrimSpace(queryName)
	if clean == "" || fn == nil {
		return
	}
	wc.mu.Lock()
	if wc.queryHandlers == nil {
		wc.queryHandlers = make(map[string]QueryHandlerFunc)
	}
	wc.queryHandlers[clean] = fn
	wc.mu.Unlock()
}

func (wc *WorkflowContext) nextStepKey(prefix, name, custom string) string {
	wc.seqCounter++
	if strings.TrimSpace(custom) != "" {
		return strings.TrimSpace(custom)
	}
	return fmt.Sprintf("%s:%d:%s", prefix, wc.seqCounter, name)
}

func (wc *WorkflowContext) findCompletedEvent(eventType HistoryEventType, stepKey string) (HistoryEvent, bool) {
	for _, ev := range wc.history {
		if ev.Type == eventType && ev.StepKey == stepKey {
			return ev, true
		}
	}
	return HistoryEvent{}, false
}

// ExecuteActivity deterministically schedules or replays an activity with heartbeats and exponential backoff retries.
func (wc *WorkflowContext) ExecuteActivity(activityName string, input map[string]any, opts ...ActivityOption) (map[string]any, error) {
	var cfg ActivityOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
	stepKey := wc.nextStepKey("activity", activityName, cfg.StepKey)

	// 1. Check deterministic replay history first!
	if completed, ok := wc.findCompletedEvent(EventActivityTaskCompleted, stepKey); ok {
		wc.replayHits++
		return cloneMap(completed.Output), nil
	}
	if failed, ok := wc.findCompletedEvent(EventActivityTaskFailed, stepKey); ok {
		wc.replayHits++
		return nil, errors.New(failed.Error)
	}

	actFn, defPolicy, ok := wc.engine.lookupActivity(activityName)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrActivityNotFound, activityName)
	}
	policy := defPolicy
	if cfg.RetryPolicy != nil {
		policy = *cfg.RetryPolicy
	}
	if policy.MaxAttempts <= 0 {
		policy.MaxAttempts = 1
	}
	if policy.InitialInterval <= 0 {
		policy.InitialInterval = 10 * time.Millisecond
	}
	if policy.BackoffCoefficient < 1.0 {
		policy.BackoffCoefficient = 2.0
	}
	if policy.MaxInterval <= 0 {
		policy.MaxInterval = 1 * time.Second
	}

	wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
		Type:         EventActivityTaskScheduled,
		StepKey:      stepKey,
		ActivityName: activityName,
		Input:        cloneMap(input),
		Timestamp:    time.Now().UTC(),
	})

	var lastErr error
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		if err := wc.Context().Err(); err != nil {
			return nil, err
		}
		start := time.Now().UTC()
		actCtx := &ActivityContext{
			ctx:          wc.Context(),
			runID:        wc.run.RunID,
			workflowName: wc.run.WorkflowName,
			tenantID:     wc.run.TenantID,
			stepKey:      stepKey,
			activityName: activityName,
			attempt:      attempt,
			engine:       wc.engine,
		}
		out, err := actFn(actCtx, cloneMap(input))
		durMs := float64(time.Since(start).Microseconds()) / 1000.0
		if err == nil {
			wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
				Type:         EventActivityTaskCompleted,
				StepKey:      stepKey,
				ActivityName: activityName,
				Attempt:      attempt,
				Output:       cloneMap(out),
				DurationMs:   durMs,
				Timestamp:    time.Now().UTC(),
			})
			return cloneMap(out), nil
		}

		lastErr = err
		nonRetryable := false
		for _, nr := range policy.NonRetryableErrors {
			if nr != "" && strings.Contains(err.Error(), nr) {
				nonRetryable = true
				break
			}
		}
		if nonRetryable || attempt >= policy.MaxAttempts {
			break
		}

		backoff := float64(policy.InitialInterval) * math.Pow(policy.BackoffCoefficient, float64(attempt-1))
		delay := time.Duration(backoff)
		if delay > policy.MaxInterval {
			delay = policy.MaxInterval
		}
		wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
			Type:         EventActivityTaskRetried,
			StepKey:      stepKey,
			ActivityName: activityName,
			Attempt:      attempt,
			Error:        err.Error(),
			DurationMs:   durMs,
			Timestamp:    time.Now().UTC(),
		})
		select {
		case <-wc.Context().Done():
			return nil, wc.Context().Err()
		case <-time.After(delay):
		}
	}

	wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
		Type:         EventActivityTaskFailed,
		StepKey:      stepKey,
		ActivityName: activityName,
		Attempt:      policy.MaxAttempts,
		Error:        lastErr.Error(),
		Timestamp:    time.Now().UTC(),
	})
	return nil, lastErr
}

// Sleep durably pauses the workflow for duration. On replay, if the timer has already fired in history,
// Sleep returns immediately without waiting.
func (wc *WorkflowContext) Sleep(duration time.Duration, customStepKey ...string) error {
	var custom string
	if len(customStepKey) > 0 {
		custom = customStepKey[0]
	}
	stepKey := wc.nextStepKey("timer", duration.String(), custom)

	if _, ok := wc.findCompletedEvent(EventTimerFired, stepKey); ok {
		wc.replayHits++
		return nil
	}

	now := time.Now().UTC()
	fireAt := now.Add(duration)
	if started, ok := wc.findCompletedEvent(EventTimerStarted, stepKey); ok && !started.FireAt.IsZero() {
		fireAt = started.FireAt
	} else {
		wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
			Type:       EventTimerStarted,
			StepKey:    stepKey,
			FireAt:     fireAt,
			DurationMs: float64(duration.Microseconds()) / 1000.0,
			Timestamp:  now,
		})
		_ = wc.engine.store.SaveTimer(wc.Context(), DurableTimer{
			TimerID:   wc.run.RunID + "|" + stepKey,
			RunID:     wc.run.RunID,
			TenantID:  wc.run.TenantID,
			StepKey:   stepKey,
			Duration:  duration.String(),
			FireAt:    fireAt,
			Fired:     false,
			CreatedAt: now,
		})
	}

	// If suspendInline is true (or duration exceeds inline threshold), suspend durable state machine
	if wc.suspendInline || duration > wc.engine.maxInlineSleep {
		wc.run.Status = StatusWaitingTimer
		wc.run.WaitingTimerKey = stepKey
		wc.run.WakeUpAt = fireAt
		return ErrWorkflowSuspended
	}

	if duration > 0 {
		select {
		case <-wc.Context().Done():
			return wc.Context().Err()
		case <-time.After(duration):
		}
	}
	wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
		Type:       EventTimerFired,
		StepKey:    stepKey,
		FireAt:     fireAt,
		DurationMs: float64(duration.Microseconds()) / 1000.0,
		Timestamp:  time.Now().UTC(),
	})
	_ = wc.engine.store.SaveTimer(wc.Context(), DurableTimer{
		TimerID:   wc.run.RunID + "|" + stepKey,
		RunID:     wc.run.RunID,
		TenantID:  wc.run.TenantID,
		StepKey:   stepKey,
		Duration:  duration.String(),
		FireAt:    fireAt,
		Fired:     true,
		CreatedAt: now,
	})
	return nil
}

// WaitForSignal blocks or suspends the workflow until an external signal with signalName arrives.
// On replay, if the signal event is already recorded in history for this stepKey, it returns the recorded payload immediately.
func (wc *WorkflowContext) WaitForSignal(signalName string, customStepKey ...string) (map[string]any, error) {
	cleanSig := strings.TrimSpace(signalName)
	var custom string
	if len(customStepKey) > 0 {
		custom = customStepKey[0]
	}
	stepKey := wc.nextStepKey("signal", cleanSig, custom)

	if ev, ok := wc.findCompletedEvent(EventSignalReceived, stepKey); ok {
		wc.replayHits++
		return cloneMap(ev.Output), nil
	}

	// Check if there is a queued signal in the store
	if sig, ok, err := wc.engine.store.DequeueSignal(wc.Context(), wc.run.RunID, cleanSig); err == nil && ok {
		wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
			Type:       EventSignalReceived,
			StepKey:    stepKey,
			SignalName: cleanSig,
			Output:     cloneMap(sig.Payload),
			Timestamp:  time.Now().UTC(),
		})
		return cloneMap(sig.Payload), nil
	}

	wc.run.Status = StatusWaitingSignal
	wc.run.WaitingSignal = cleanSig
	wc.run.WaitingTimerKey = stepKey
	return nil, ErrWorkflowSuspended
}

// ExecuteChild runs or replays a deterministic child workflow linked to the current parent workflow run.
func (wc *WorkflowContext) ExecuteChild(childWorkflowName string, input map[string]any, customStepKey ...string) (map[string]any, error) {
	var custom string
	if len(customStepKey) > 0 {
		custom = customStepKey[0]
	}
	stepKey := wc.nextStepKey("child", childWorkflowName, custom)

	if completed, ok := wc.findCompletedEvent(EventChildWorkflowCompleted, stepKey); ok {
		wc.replayHits++
		return cloneMap(completed.Output), nil
	}
	if failed, ok := wc.findCompletedEvent(EventChildWorkflowFailed, stepKey); ok {
		wc.replayHits++
		return nil, errors.New(failed.Error)
	}

	childRunID := fmt.Sprintf("%s:child:%s", wc.run.RunID, stepKey)
	wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
		Type:         EventChildWorkflowStarted,
		StepKey:      stepKey,
		ChildRunID:   childRunID,
		ActivityName: childWorkflowName,
		Input:        cloneMap(input),
		Timestamp:    time.Now().UTC(),
	})

	childRun, err := wc.engine.startInternal(wc.Context(), StartOptions{
		RunID:         childRunID,
		WorkflowName:  childWorkflowName,
		TenantID:      wc.run.TenantID,
		ParentRunID:   wc.run.RunID,
		ParentStepKey: stepKey,
		Input:         cloneMap(input),
	})
	if err != nil {
		if errors.Is(err, ErrWorkflowSuspended) {
			return nil, ErrWorkflowSuspended
		}
		wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
			Type:         EventChildWorkflowFailed,
			StepKey:      stepKey,
			ChildRunID:   childRunID,
			ActivityName: childWorkflowName,
			Error:        err.Error(),
			Timestamp:    time.Now().UTC(),
		})
		return nil, err
	}

	wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
		Type:         EventChildWorkflowCompleted,
		StepKey:      stepKey,
		ChildRunID:   childRunID,
		ActivityName: childWorkflowName,
		Output:       cloneMap(childRun.Output),
		Timestamp:    time.Now().UTC(),
	})
	return cloneMap(childRun.Output), nil
}

// SideEffect executes fn once and records its return map in the event history so subsequent replays
// return the exact recorded value without re-executing fn.
func (wc *WorkflowContext) SideEffect(name string, fn func() map[string]any) map[string]any {
	stepKey := wc.nextStepKey("side_effect", name, "")
	if ev, ok := wc.findCompletedEvent(EventSideEffectRecorded, stepKey); ok {
		wc.replayHits++
		return cloneMap(ev.Output)
	}
	val := fn()
	wc.engine.appendEvent(wc.Context(), wc.run.RunID, wc.run.WorkflowName, wc.run.TenantID, HistoryEvent{
		Type:      EventSideEffectRecorded,
		StepKey:   stepKey,
		Output:    cloneMap(val),
		Timestamp: time.Now().UTC(),
	})
	return cloneMap(val)
}

// =============================================================================
// Pluggable WorkflowStore & In-Memory Store Implementation
// =============================================================================

// WorkflowStore persists workflow runs, append-only event histories, external signals, and durable timers.
type WorkflowStore interface {
	SaveRun(ctx context.Context, run WorkflowRun) error
	LoadRun(ctx context.Context, runID string) (WorkflowRun, bool, error)
	ListRuns(ctx context.Context, workflowName, status string, limit int) ([]WorkflowRun, error)
	AppendHistoryEvent(ctx context.Context, ev HistoryEvent) (HistoryEvent, error)
	ListHistoryEvents(ctx context.Context, runID string) ([]HistoryEvent, error)
	EnqueueSignal(ctx context.Context, sig SignalMessage) error
	DequeueSignal(ctx context.Context, runID, signalName string) (SignalMessage, bool, error)
	SaveTimer(ctx context.Context, timer DurableTimer) error
	ListDueTimers(ctx context.Context, now time.Time) ([]DurableTimer, error)
}

// MemoryWorkflowStore is a thread-safe in-memory WorkflowStore for standalone usage and unit tests.
type MemoryWorkflowStore struct {
	mu      sync.RWMutex
	runs    map[string]WorkflowRun
	events  map[string][]HistoryEvent
	signals map[string][]SignalMessage
	timers  map[string]DurableTimer
}

// NewMemoryWorkflowStore creates a new in-memory WorkflowStore.
func NewMemoryWorkflowStore() *MemoryWorkflowStore {
	return &MemoryWorkflowStore{
		runs:    make(map[string]WorkflowRun),
		events:  make(map[string][]HistoryEvent),
		signals: make(map[string][]SignalMessage),
		timers:  make(map[string]DurableTimer),
	}
}

func (m *MemoryWorkflowStore) SaveRun(_ context.Context, run WorkflowRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := run
	cp.Input = cloneMap(run.Input)
	cp.Output = cloneMap(run.Output)
	cp.State = cloneMap(run.State)
	m.runs[run.RunID] = cp
	return nil
}

func (m *MemoryWorkflowStore) LoadRun(_ context.Context, runID string) (WorkflowRun, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.runs[runID]
	if !ok {
		return WorkflowRun{}, false, nil
	}
	r.Input = cloneMap(r.Input)
	r.Output = cloneMap(r.Output)
	r.State = cloneMap(r.State)
	return r, true, nil
}

func (m *MemoryWorkflowStore) ListRuns(_ context.Context, workflowName, status string, limit int) ([]WorkflowRun, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkflowRun, 0, len(m.runs))
	for _, r := range m.runs {
		if workflowName != "" && r.WorkflowName != workflowName {
			continue
		}
		if status != "" && string(r.Status) != status {
			continue
		}
		cp := r
		cp.Input = cloneMap(r.Input)
		cp.Output = cloneMap(r.Output)
		cp.State = cloneMap(r.State)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryWorkflowStore) AppendHistoryEvent(_ context.Context, ev HistoryEvent) (HistoryEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.events[ev.RunID]
	ev.EventID = int64(len(list) + 1)
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	m.events[ev.RunID] = append(list, ev)
	return ev, nil
}

func (m *MemoryWorkflowStore) ListHistoryEvents(_ context.Context, runID string) ([]HistoryEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.events[runID]), nil
}

func (m *MemoryWorkflowStore) EnqueueSignal(_ context.Context, sig SignalMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sig.CreatedAt.IsZero() {
		sig.CreatedAt = time.Now().UTC()
	}
	m.signals[sig.RunID] = append(m.signals[sig.RunID], sig)
	return nil
}

func (m *MemoryWorkflowStore) DequeueSignal(_ context.Context, runID, signalName string) (SignalMessage, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.signals[runID]
	for i, s := range list {
		if s.SignalName == signalName {
			m.signals[runID] = append(list[:i], list[i+1:]...)
			return s, true, nil
		}
	}
	return SignalMessage{}, false, nil
}

func (m *MemoryWorkflowStore) SaveTimer(_ context.Context, timer DurableTimer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.timers[timer.TimerID] = timer
	return nil
}

func (m *MemoryWorkflowStore) ListDueTimers(_ context.Context, now time.Time) ([]DurableTimer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var due []DurableTimer
	for _, t := range m.timers {
		if !t.Fired && !t.FireAt.After(now) {
			due = append(due, t)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].FireAt.Before(due[j].FireAt) })
	return due, nil
}

// =============================================================================
// Workflow Engine
// =============================================================================

type registeredActivity struct {
	fn     ActivityFunc
	policy ActivityRetryPolicy
}

// StartOptions configures a workflow execution launch.
type StartOptions struct {
	RunID         string         `json:"run_id,omitempty"`
	WorkflowName  string         `json:"workflow_name"`
	TenantID      string         `json:"tenant_id,omitempty"`
	ParentRunID   string         `json:"parent_run_id,omitempty"`
	ParentStepKey string         `json:"parent_step_key,omitempty"`
	Input         map[string]any `json:"input,omitempty"`
	SuspendTimers bool           `json:"suspend_timers,omitempty"`
}

// Engine coordinates deterministic workflow executions, activity retries, signals, queries, timers, and replay.
type Engine struct {
	mu             sync.RWMutex
	store          WorkflowStore
	workflows      map[string]WorkflowFunc
	activities     map[string]registeredActivity
	liveContexts   map[string]*WorkflowContext
	eventHooks     []func(context.Context, HistoryEvent)
	runHooks       []func(context.Context, WorkflowRun)
	maxInlineSleep time.Duration

	runsStarted     atomic.Uint64
	runsCompleted   atomic.Uint64
	runsFailed      atomic.Uint64
	replaysExecuted atomic.Uint64
	signalsReceived atomic.Uint64
	timersFired     atomic.Uint64
	runSeq          atomic.Uint64
}

// NewEngine creates a new durable workflow execution engine backed by store (defaults to MemoryWorkflowStore if nil).
func NewEngine(store WorkflowStore) *Engine {
	if store == nil {
		store = NewMemoryWorkflowStore()
	}
	return &Engine{
		store:          store,
		workflows:      make(map[string]WorkflowFunc),
		activities:     make(map[string]registeredActivity),
		liveContexts:   make(map[string]*WorkflowContext),
		maxInlineSleep: 500 * time.Millisecond,
	}
}

// SetMaxInlineSleep configures the threshold above which workflow.Sleep suspends the workflow run into StatusWaitingTimer.
func (e *Engine) SetMaxInlineSleep(d time.Duration) {
	e.mu.Lock()
	e.maxInlineSleep = d
	e.mu.Unlock()
}

// Store returns the underlying WorkflowStore.
func (e *Engine) Store() WorkflowStore {
	return e.store
}

// OnTimelineEvent registers a listener invoked on every workflow HistoryEvent.
func (e *Engine) OnTimelineEvent(fn func(context.Context, HistoryEvent)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.eventHooks = append(e.eventHooks, fn)
	e.mu.Unlock()
}

// OnRunStateChange registers a listener invoked whenever a WorkflowRun changes status.
func (e *Engine) OnRunStateChange(fn func(context.Context, WorkflowRun)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.runHooks = append(e.runHooks, fn)
	e.mu.Unlock()
}

// RegisterWorkflow registers a named deterministic workflow definition.
func (e *Engine) RegisterWorkflow(name string, fn WorkflowFunc) {
	clean := strings.TrimSpace(name)
	if clean == "" || fn == nil {
		return
	}
	e.mu.Lock()
	e.workflows[clean] = fn
	e.mu.Unlock()
}

// RegisterActivity registers a named side-effecting activity definition with an optional retry policy.
func (e *Engine) RegisterActivity(name string, fn ActivityFunc, policy ...ActivityRetryPolicy) {
	clean := strings.TrimSpace(name)
	if clean == "" || fn == nil {
		return
	}
	pol := DefaultActivityRetryPolicy()
	if len(policy) > 0 {
		pol = policy[0]
	}
	e.mu.Lock()
	e.activities[clean] = registeredActivity{fn: fn, policy: pol}
	e.mu.Unlock()
}

func (e *Engine) lookupActivity(name string) (ActivityFunc, ActivityRetryPolicy, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	a, ok := e.activities[strings.TrimSpace(name)]
	return a.fn, a.policy, ok
}

func (e *Engine) lookupWorkflow(name string) (WorkflowFunc, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	fn, ok := e.workflows[strings.TrimSpace(name)]
	return fn, ok
}

// Start launches a new workflow execution or returns an existing run if RunID already exists.
func (e *Engine) Start(ctx context.Context, opts StartOptions) (WorkflowRun, error) {
	run, err := e.startInternal(ctx, opts)
	if errors.Is(err, ErrWorkflowSuspended) {
		return run, nil
	}
	return run, err
}

func (e *Engine) startInternal(ctx context.Context, opts StartOptions) (WorkflowRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	wfName := strings.TrimSpace(opts.WorkflowName)
	if _, ok := e.lookupWorkflow(wfName); !ok {
		return WorkflowRun{}, fmt.Errorf("%w: %s", ErrWorkflowNotFound, wfName)
	}
	runID := strings.TrimSpace(opts.RunID)
	if runID == "" {
		runID = fmt.Sprintf("wf_%d_%d", time.Now().UTC().UnixNano(), e.runSeq.Add(1))
	}

	if existing, ok, err := e.store.LoadRun(ctx, runID); err == nil && ok {
		if existing.Status == StatusCompleted {
			return existing, nil
		}
		return e.Replay(ctx, runID)
	}

	now := time.Now().UTC()
	run := WorkflowRun{
		RunID:         runID,
		WorkflowName:  wfName,
		TenantID:      opts.TenantID,
		ParentRunID:   opts.ParentRunID,
		ParentStepKey: opts.ParentStepKey,
		Status:        StatusRunning,
		Input:         cloneMap(opts.Input),
		State:         make(map[string]any),
		StartedAt:     now,
		UpdatedAt:     now,
	}
	e.runsStarted.Add(1)
	_ = e.store.SaveRun(ctx, run)

	e.appendEvent(ctx, runID, wfName, opts.TenantID, HistoryEvent{
		Type:      EventWorkflowExecutionStarted,
		Input:     cloneMap(opts.Input),
		Timestamp: now,
	})

	return e.executeRun(ctx, run, opts.SuspendTimers, false)
}

// Replay deterministically re-executes a workflow run from its durable event history without re-running completed activities, timers, signals, or child workflows.
func (e *Engine) Replay(ctx context.Context, runID string) (WorkflowRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, ok, err := e.store.LoadRun(ctx, strings.TrimSpace(runID))
	if err != nil {
		return WorkflowRun{}, err
	}
	if !ok {
		return WorkflowRun{}, ErrWorkflowNotFound
	}
	e.replaysExecuted.Add(1)
	run.ReplayCount++
	run.Status = StatusRunning
	run.WaitingSignal = ""
	run.WaitingTimerKey = ""
	res, execErr := e.executeRun(ctx, run, false, true)
	if errors.Is(execErr, ErrWorkflowSuspended) {
		return res, nil
	}
	return res, execErr
}

// SendSignal delivers an external signal to a workflow run and automatically resumes the workflow if it was waiting on that signal.
func (e *Engine) SendSignal(ctx context.Context, runID, signalName string, payload map[string]any) (WorkflowRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRunID := strings.TrimSpace(runID)
	cleanSig := strings.TrimSpace(signalName)
	run, ok, err := e.store.LoadRun(ctx, cleanRunID)
	if err != nil {
		return WorkflowRun{}, err
	}
	if !ok {
		return WorkflowRun{}, ErrWorkflowNotFound
	}
	e.signalsReceived.Add(1)
	if err := e.store.EnqueueSignal(ctx, SignalMessage{
		ID:         fmt.Sprintf("sig_%d", time.Now().UTC().UnixNano()),
		RunID:      cleanRunID,
		TenantID:   run.TenantID,
		SignalName: cleanSig,
		Payload:    cloneMap(payload),
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		return WorkflowRun{}, err
	}

	if run.Status == StatusWaitingSignal && (run.WaitingSignal == "" || run.WaitingSignal == cleanSig) {
		return e.Replay(ctx, cleanRunID)
	}
	return run, nil
}

// AdvanceTimers fires all durable timers scheduled at or before watermark and resumes their suspended workflows.
func (e *Engine) AdvanceTimers(ctx context.Context, watermark time.Time) ([]WorkflowRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	due, err := e.store.ListDueTimers(ctx, watermark.UTC())
	if err != nil {
		return nil, err
	}
	var resumed []WorkflowRun
	for _, t := range due {
		run, ok, err := e.store.LoadRun(ctx, t.RunID)
		if err != nil || !ok {
			continue
		}
		t.Fired = true
		_ = e.store.SaveTimer(ctx, t)
		e.timersFired.Add(1)
		e.appendEvent(ctx, run.RunID, run.WorkflowName, run.TenantID, HistoryEvent{
			Type:      EventTimerFired,
			StepKey:   t.StepKey,
			FireAt:    t.FireAt,
			Timestamp: watermark.UTC(),
		})
		if run.Status == StatusWaitingTimer {
			updated, _ := e.Replay(ctx, run.RunID)
			resumed = append(resumed, updated)
		}
	}
	return resumed, nil
}

// Query evaluates a named query handler or built-in inspection query ("__state", "__timeline", "__run") against runID.
func (e *Engine) Query(ctx context.Context, runID, queryName string, args map[string]any) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRunID := strings.TrimSpace(runID)
	cleanQuery := strings.TrimSpace(queryName)
	run, ok, err := e.store.LoadRun(ctx, cleanRunID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrWorkflowNotFound
	}

	switch cleanQuery {
	case "", "__state", "state":
		return run.State, nil
	case "__run", "run":
		return run, nil
	case "__timeline", "timeline":
		return e.store.ListHistoryEvents(ctx, cleanRunID)
	}

	e.mu.RLock()
	wctx := e.liveContexts[cleanRunID]
	e.mu.RUnlock()
	if wctx != nil {
		wctx.mu.RLock()
		qfn := wctx.queryHandlers[cleanQuery]
		wctx.mu.RUnlock()
		if qfn != nil {
			return qfn(args)
		}
	}
	if v, ok := run.State[cleanQuery]; ok {
		return v, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrQueryNotFound, cleanQuery)
}

// GetRun returns the current WorkflowRun for runID.
func (e *Engine) GetRun(ctx context.Context, runID string) (WorkflowRun, bool, error) {
	return e.store.LoadRun(ctx, strings.TrimSpace(runID))
}

// GetTimeline returns the ordered event-sourced HistoryEvents for runID.
func (e *Engine) GetTimeline(ctx context.Context, runID string) ([]HistoryEvent, error) {
	return e.store.ListHistoryEvents(ctx, strings.TrimSpace(runID))
}

// ListRuns lists workflow runs filtered by workflowName and status.
func (e *Engine) ListRuns(ctx context.Context, workflowName, status string, limit int) ([]WorkflowRun, error) {
	return e.store.ListRuns(ctx, strings.TrimSpace(workflowName), strings.TrimSpace(status), limit)
}

// Stats returns workflow engine telemetry.
func (e *Engine) Stats() map[string]any {
	e.mu.RLock()
	wfNames := make([]string, 0, len(e.workflows))
	for k := range e.workflows {
		wfNames = append(wfNames, k)
	}
	actNames := make([]string, 0, len(e.activities))
	for k := range e.activities {
		actNames = append(actNames, k)
	}
	e.mu.RUnlock()
	sort.Strings(wfNames)
	sort.Strings(actNames)

	return map[string]any{
		"registered_workflows":  wfNames,
		"registered_activities": actNames,
		"runs_started":          e.runsStarted.Load(),
		"runs_completed":        e.runsCompleted.Load(),
		"runs_failed":           e.runsFailed.Load(),
		"replays_executed":      e.replaysExecuted.Load(),
		"signals_received":      e.signalsReceived.Load(),
		"timers_fired":          e.timersFired.Load(),
	}
}

func (e *Engine) executeRun(ctx context.Context, run WorkflowRun, suspendTimers bool, isReplay bool) (WorkflowRun, error) {
	wfFn, ok := e.lookupWorkflow(run.WorkflowName)
	if !ok {
		return run, fmt.Errorf("%w: %s", ErrWorkflowNotFound, run.WorkflowName)
	}
	history, err := e.store.ListHistoryEvents(ctx, run.RunID)
	if err != nil {
		return run, err
	}

	wctx := &WorkflowContext{
		baseCtx:       ctx,
		engine:        e,
		run:           &run,
		history:       history,
		suspendInline: suspendTimers,
		state:         cloneMap(run.State),
		queryHandlers: make(map[string]QueryHandlerFunc),
	}

	e.mu.Lock()
	e.liveContexts[run.RunID] = wctx
	e.mu.Unlock()

	out, wfErr := wfFn(wctx, cloneMap(run.Input))
	run.State = wctx.StateSnapshot()
	run.ReplayHits += wctx.ReplayHits()
	run.UpdatedAt = time.Now().UTC()

	if errors.Is(wfErr, ErrWorkflowSuspended) {
		evs, _ := e.store.ListHistoryEvents(ctx, run.RunID)
		run.HistoryLength = len(evs)
		_ = e.store.SaveRun(ctx, run)
		e.notifyRunHooks(ctx, run)
		return run, ErrWorkflowSuspended
	}

	if errors.Is(wfErr, ErrWorkflowQuarantined) {
		run.Status = StatusQuarantined
		run.Error = wfErr.Error()
		evs, _ := e.store.ListHistoryEvents(ctx, run.RunID)
		run.HistoryLength = len(evs)
		_ = e.store.SaveRun(ctx, run)
		e.notifyRunHooks(ctx, run)
		return run, ErrWorkflowQuarantined
	}

	if wfErr == nil {
		curEvs, _ := e.store.ListHistoryEvents(ctx, run.RunID)
		if leakErr := verifyAllLinearTokensDischarged(curEvs); leakErr != nil {
			wfErr = leakErr
		}
	}

	if wfErr != nil {
		run.Status = StatusFailed
		run.Error = wfErr.Error()
		run.CompletedAt = time.Now().UTC()
		e.runsFailed.Add(1)
		e.appendEvent(ctx, run.RunID, run.WorkflowName, run.TenantID, HistoryEvent{
			Type:      EventWorkflowExecutionFailed,
			Error:     wfErr.Error(),
			Timestamp: run.CompletedAt,
		})
		evs, _ := e.store.ListHistoryEvents(ctx, run.RunID)
		run.HistoryLength = len(evs)
		_ = e.store.SaveRun(ctx, run)
		e.notifyRunHooks(ctx, run)
		return run, wfErr
	}

	// Only append WorkflowExecutionCompleted if not already present in history
	alreadyCompleted := false
	for _, ev := range history {
		if ev.Type == EventWorkflowExecutionCompleted {
			alreadyCompleted = true
			break
		}
	}
	run.Status = StatusCompleted
	run.Output = cloneMap(out)
	run.Error = ""
	run.CompletedAt = time.Now().UTC()
	if !alreadyCompleted {
		e.runsCompleted.Add(1)
		e.appendEvent(ctx, run.RunID, run.WorkflowName, run.TenantID, HistoryEvent{
			Type:      EventWorkflowExecutionCompleted,
			Output:    cloneMap(out),
			Timestamp: run.CompletedAt,
		})
	}
	evs, _ := e.store.ListHistoryEvents(ctx, run.RunID)
	run.HistoryLength = len(evs)
	_ = e.store.SaveRun(ctx, run)
	e.notifyRunHooks(ctx, run)

	// If this is a child workflow and parent was waiting, check if parent needs resumption
	_ = isReplay
	return run, nil
}

func (e *Engine) appendEvent(ctx context.Context, runID, wfName, tenantID string, ev HistoryEvent) {
	ev.RunID = runID
	ev.WorkflowName = wfName
	ev.TenantID = tenantID
	saved, err := e.store.AppendHistoryEvent(ctx, ev)
	if err != nil {
		return
	}
	e.mu.RLock()
	hooks := slices.Clone(e.eventHooks)
	e.mu.RUnlock()
	for _, fn := range hooks {
		fn(ctx, saved)
	}
}

func (e *Engine) notifyRunHooks(ctx context.Context, run WorkflowRun) {
	e.mu.RLock()
	hooks := slices.Clone(e.runHooks)
	e.mu.RUnlock()
	for _, fn := range hooks {
		fn(ctx, run)
	}
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		out := make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		out = make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
	}
	return out
}
