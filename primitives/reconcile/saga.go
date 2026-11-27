package reconcile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Saga-specific sentinel errors.
var (
	ErrSagaNotFound           = errors.New("reconcile: saga definition or execution not found")
	ErrSagaInvalidDefinition  = errors.New("reconcile: invalid saga definition")
	ErrSagaDuplicateStep      = errors.New("reconcile: duplicate step name in saga definition")
	ErrSagaMultiplePivots     = errors.New("reconcile: saga definition may declare at most one pivot step")
	ErrSagaPivotPassed        = errors.New("reconcile: saga has passed its pivot step (point of no return); backward compensation is forbidden")
	ErrSagaCompensationFailed = errors.New("reconcile: one or more compensating actions failed during rollback")
	ErrSagaPostPivotFailed    = errors.New("reconcile: post-pivot forward step failed; saga requires forward resume/replay")
	ErrSagaAlreadyTerminal    = errors.New("reconcile: saga execution is already in a terminal completed or compensated state")
)

// SagaStatus represents the lifecycle state of a durable saga execution.
type SagaStatus string

const (
	SagaStatusRunning            SagaStatus = "running"
	SagaStatusPivotPassed        SagaStatus = "pivot_passed"
	SagaStatusCompensating       SagaStatus = "compensating"
	SagaStatusCompensated        SagaStatus = "compensated"
	SagaStatusCompensationFailed SagaStatus = "compensation_failed"
	SagaStatusFailedPostPivot    SagaStatus = "failed_post_pivot"
	SagaStatusCompleted          SagaStatus = "completed"
)

// SagaStepStatus represents the state of an individual step within a saga execution.
type SagaStepStatus string

const (
	SagaStepPending            SagaStepStatus = "pending"
	SagaStepRunning            SagaStepStatus = "running"
	SagaStepCompleted          SagaStepStatus = "completed"
	SagaStepFailed             SagaStepStatus = "failed"
	SagaStepCompensating       SagaStepStatus = "compensating"
	SagaStepCompensated        SagaStepStatus = "compensated"
	SagaStepCompensationFailed SagaStepStatus = "compensation_failed"
	SagaStepSkipped            SagaStepStatus = "skipped"
)

// SagaStepFunc is the signature for a forward or compensating saga step action.
type SagaStepFunc func(ctx context.Context, sc *SagaContext) (map[string]any, error)

// SagaContext provides step handlers with saga inputs, shared mutable state,
// outputs from prior steps, and a deterministic idempotency key for safe external effects.
type SagaContext struct {
	SagaID         string                    `json:"saga_id"`
	SagaName       string                    `json:"saga_name"`
	TenantID       string                    `json:"tenant_id,omitempty"`
	CorrelationID  string                    `json:"correlation_id,omitempty"`
	StepName       string                    `json:"step_name"`
	StepIndex      int                       `json:"step_index"`
	Phase          string                    `json:"phase"` // "forward" or "compensate"
	Attempt        int                       `json:"attempt"`
	IdempotencyKey string                    `json:"idempotency_key"`
	Input          map[string]any            `json:"input"`
	State          map[string]any            `json:"state"`
	StepOutputs    map[string]map[string]any `json:"step_outputs"`
	mu             sync.RWMutex
}

// Get retrieves a value from shared saga State (falling back to initial Input).
func (sc *SagaContext) Get(key string) (any, bool) {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.State != nil {
		if v, ok := sc.State[key]; ok {
			return v, true
		}
	}
	if sc.Input != nil {
		if v, ok := sc.Input[key]; ok {
			return v, true
		}
	}
	return nil, false
}

// GetString retrieves a string value from shared saga State or initial Input.
func (sc *SagaContext) GetString(key string) string {
	v, ok := sc.Get(key)
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// GetInt retrieves an integer value from shared saga State or initial Input.
func (sc *SagaContext) GetInt(key string) int {
	v, ok := sc.Get(key)
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}

// GetFloat64 retrieves a float64 value from shared saga State or initial Input.
func (sc *SagaContext) GetFloat64(key string) float64 {
	v, ok := sc.Get(key)
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}

// Set writes a key-value pair into the durable shared saga State.
func (sc *SagaContext) Set(key string, val any) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.State == nil {
		sc.State = make(map[string]any)
	}
	sc.State[key] = val
}

// StepOutput returns a copy of the output map produced by a completed forward step.
func (sc *SagaContext) StepOutput(stepName string) map[string]any {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.StepOutputs == nil {
		return nil
	}
	out, ok := sc.StepOutputs[stepName]
	if !ok {
		return nil
	}
	return cloneSagaMap(out)
}

// SagaStep defines a single step in a SagaDefinition.
type SagaStep struct {
	Name                     string
	Description              string
	Pivot                    bool
	MaxRetries               int
	RetryBackoff             time.Duration
	CompensationMaxRetries   int
	CompensationRetryBackoff time.Duration
	IdempotencyKeyFunc       func(sc *SagaContext) string
	Forward                  SagaStepFunc
	Compensate               SagaStepFunc
}

// SagaDefinition describes a named, reusable multi-step saga state machine.
type SagaDefinition struct {
	Name        string
	Description string
	Steps       []SagaStep
}

// NewSaga creates a new SagaDefinition with the given name.
func NewSaga(name string) *SagaDefinition {
	return &SagaDefinition{
		Name: strings.TrimSpace(name),
	}
}

// WithDescription sets a human-readable description on the SagaDefinition.
func (d *SagaDefinition) WithDescription(desc string) *SagaDefinition {
	d.Description = strings.TrimSpace(desc)
	return d
}

// AddStep appends a SagaStep to the SagaDefinition.
func (d *SagaDefinition) AddStep(step SagaStep) *SagaDefinition {
	step.Name = strings.TrimSpace(step.Name)
	d.Steps = append(d.Steps, step)
	return d
}

// Step appends a compensatable step with a Forward action and a reverse-order Compensate action.
func (d *SagaDefinition) Step(name string, forward SagaStepFunc, compensate SagaStepFunc) *SagaDefinition {
	return d.AddStep(SagaStep{
		Name:       strings.TrimSpace(name),
		Forward:    forward,
		Compensate: compensate,
	})
}

// PivotStep appends the Pivot (point-of-no-return) step.
// Once this step completes, previous steps are never compensated; subsequent steps must be retryable forward.
func (d *SagaDefinition) PivotStep(name string, forward SagaStepFunc) *SagaDefinition {
	return d.AddStep(SagaStep{
		Name:    strings.TrimSpace(name),
		Pivot:   true,
		Forward: forward,
	})
}

// PostPivotStep appends a forward-only retryable step after the Pivot step.
func (d *SagaDefinition) PostPivotStep(name string, forward SagaStepFunc, maxRetries int) *SagaDefinition {
	return d.AddStep(SagaStep{
		Name:       strings.TrimSpace(name),
		MaxRetries: maxRetries,
		Forward:    forward,
	})
}

// Validate checks the structural invariants of the SagaDefinition.
func (d *SagaDefinition) Validate() error {
	if d == nil || strings.TrimSpace(d.Name) == "" {
		return fmt.Errorf("%w: saga name must not be empty", ErrSagaInvalidDefinition)
	}
	if len(d.Steps) == 0 {
		return fmt.Errorf("%w: saga %q must have at least one step", ErrSagaInvalidDefinition, d.Name)
	}
	seen := make(map[string]struct{}, len(d.Steps))
	pivotIdx := -1
	for i, st := range d.Steps {
		name := strings.TrimSpace(st.Name)
		if name == "" {
			return fmt.Errorf("%w: step %d in saga %q has empty name", ErrSagaInvalidDefinition, i, d.Name)
		}
		if _, exists := seen[name]; exists {
			return fmt.Errorf("%w: step %q in saga %q", ErrSagaDuplicateStep, name, d.Name)
		}
		seen[name] = struct{}{}
		if st.Forward == nil {
			return fmt.Errorf("%w: step %q in saga %q requires a Forward handler", ErrSagaInvalidDefinition, name, d.Name)
		}
		if st.Pivot {
			if pivotIdx != -1 {
				return fmt.Errorf("%w: steps %q and %q in saga %q", ErrSagaMultiplePivots, d.Steps[pivotIdx].Name, name, d.Name)
			}
			pivotIdx = i
		}
	}
	return nil
}

func (d *SagaDefinition) pivotIndex() int {
	for i, st := range d.Steps {
		if st.Pivot {
			return i
		}
	}
	return -1
}

// SagaStepRecord captures the persisted runtime state of one step within a SagaExecution.
type SagaStepRecord struct {
	Index                    int            `json:"index"`
	Name                     string         `json:"name"`
	Description              string         `json:"description,omitempty"`
	Pivot                    bool           `json:"pivot"`
	Status                   SagaStepStatus `json:"status"`
	ForwardIdempotencyKey    string         `json:"forward_idempotency_key"`
	CompensateIdempotencyKey string         `json:"compensate_idempotency_key,omitempty"`
	ForwardAttempts          int            `json:"forward_attempts"`
	CompensateAttempts       int            `json:"compensate_attempts,omitempty"`
	IdempotentCacheHit       bool           `json:"idempotent_cache_hit,omitempty"`
	Output                   map[string]any `json:"output,omitempty"`
	CompensateOutput         map[string]any `json:"compensate_output,omitempty"`
	Error                    string         `json:"error,omitempty"`
	CompensateError          string         `json:"compensate_error,omitempty"`
	StartedAt                time.Time      `json:"started_at,omitempty"`
	CompletedAt              time.Time      `json:"completed_at,omitempty"`
	CompensatedAt            time.Time      `json:"compensated_at,omitempty"`
}

// SagaExecution captures the full durable state machine of a saga instance.
type SagaExecution struct {
	SagaID            string           `json:"saga_id"`
	SagaName          string           `json:"saga_name"`
	TenantID          string           `json:"tenant_id,omitempty"`
	CorrelationID     string           `json:"correlation_id,omitempty"`
	Status            SagaStatus       `json:"status"`
	PivotIndex        int              `json:"pivot_index"`
	PivotPassed       bool             `json:"pivot_passed"`
	CurrentStep       int              `json:"current_step"`
	FailedStep        string           `json:"failed_step,omitempty"`
	CompensationOrder []string         `json:"compensation_order,omitempty"`
	Input             map[string]any   `json:"input,omitempty"`
	State             map[string]any   `json:"state,omitempty"`
	Steps             []SagaStepRecord `json:"steps"`
	Error             string           `json:"error,omitempty"`
	Version           int64            `json:"version"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
	CompletedAt       time.Time        `json:"completed_at,omitempty"`
}

// Clone returns a deep copy of the SagaExecution.
func (e SagaExecution) Clone() SagaExecution {
	cp := e
	cp.Input = cloneSagaMap(e.Input)
	cp.State = cloneSagaMap(e.State)
	if len(e.CompensationOrder) > 0 {
		cp.CompensationOrder = append([]string(nil), e.CompensationOrder...)
	}
	if len(e.Steps) > 0 {
		cp.Steps = make([]SagaStepRecord, len(e.Steps))
		for i, st := range e.Steps {
			stCopy := st
			stCopy.Output = cloneSagaMap(st.Output)
			stCopy.CompensateOutput = cloneSagaMap(st.CompensateOutput)
			cp.Steps[i] = stCopy
		}
	}
	return cp
}

// SagaFilter filters saga executions in ListExecutions.
type SagaFilter struct {
	SagaName string
	Status   SagaStatus
	TenantID string
	Limit    int
}

// SagaStepIdempotencyEntry stores the cached output of a completed step by its idempotency key.
type SagaStepIdempotencyEntry struct {
	IdempotencyKey string         `json:"idempotency_key"`
	SagaID         string         `json:"saga_id"`
	SagaName       string         `json:"saga_name"`
	StepName       string         `json:"step_name"`
	Phase          string         `json:"phase"` // "forward" or "compensate"
	TenantID       string         `json:"tenant_id,omitempty"`
	Output         map[string]any `json:"output,omitempty"`
	RecordedAt     time.Time      `json:"recorded_at"`
}

// SagaStore persists saga state machines and step idempotency keys.
type SagaStore interface {
	SaveExecution(ctx context.Context, exec SagaExecution) error
	LoadExecution(ctx context.Context, sagaID string) (SagaExecution, bool, error)
	ListExecutions(ctx context.Context, filter SagaFilter) ([]SagaExecution, error)
	RecordStepIdempotency(ctx context.Context, entry SagaStepIdempotencyEntry) error
	CheckStepIdempotency(ctx context.Context, idempotencyKey string) (SagaStepIdempotencyEntry, bool, error)
}

// MemorySagaStore is a thread-safe in-memory SagaStore for standalone use and testing.
type MemorySagaStore struct {
	mu          sync.RWMutex
	executions  map[string]SagaExecution
	idempotency map[string]SagaStepIdempotencyEntry
}

// NewMemorySagaStore creates a new in-memory SagaStore.
func NewMemorySagaStore() *MemorySagaStore {
	return &MemorySagaStore{
		executions:  make(map[string]SagaExecution),
		idempotency: make(map[string]SagaStepIdempotencyEntry),
	}
}

// SaveExecution persists a SagaExecution in memory.
func (s *MemorySagaStore) SaveExecution(_ context.Context, exec SagaExecution) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.executions[exec.SagaID] = exec.Clone()
	return nil
}

// LoadExecution loads a SagaExecution by sagaID.
func (s *MemorySagaStore) LoadExecution(_ context.Context, sagaID string) (SagaExecution, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	exec, ok := s.executions[strings.TrimSpace(sagaID)]
	if !ok {
		return SagaExecution{}, false, nil
	}
	return exec.Clone(), true, nil
}

// ListExecutions lists stored SagaExecutions matching filter in reverse chronological order.
func (s *MemorySagaStore) ListExecutions(_ context.Context, filter SagaFilter) ([]SagaExecution, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SagaExecution, 0, len(s.executions))
	for _, exec := range s.executions {
		if filter.SagaName != "" && exec.SagaName != filter.SagaName {
			continue
		}
		if filter.Status != "" && exec.Status != filter.Status {
			continue
		}
		if filter.TenantID != "" && exec.TenantID != filter.TenantID {
			continue
		}
		out = append(out, exec.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].SagaID < out[j].SagaID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

// RecordStepIdempotency records a completed step's idempotency entry.
func (s *MemorySagaStore) RecordStepIdempotency(_ context.Context, entry SagaStepIdempotencyEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := entry
	cp.Output = cloneSagaMap(entry.Output)
	s.idempotency[entry.IdempotencyKey] = cp
	return nil
}

// CheckStepIdempotency checks whether an idempotency key has already been recorded.
func (s *MemorySagaStore) CheckStepIdempotency(_ context.Context, idempotencyKey string) (SagaStepIdempotencyEntry, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.idempotency[strings.TrimSpace(idempotencyKey)]
	if !ok {
		return SagaStepIdempotencyEntry{}, false, nil
	}
	cp := entry
	cp.Output = cloneSagaMap(entry.Output)
	return cp, true, nil
}

// SagaEvent describes a lifecycle transition emitted by a SagaOrchestrator.
type SagaEvent struct {
	Type           string         `json:"type"` // "saga.started", "saga.step.completed", "saga.pivot.passed", "saga.compensating", "saga.step.compensated", "saga.compensated", "saga.compensation_failed", "saga.failed_post_pivot", "saga.completed"
	SagaID         string         `json:"saga_id"`
	SagaName       string         `json:"saga_name"`
	TenantID       string         `json:"tenant_id,omitempty"`
	Status         SagaStatus     `json:"status"`
	StepName       string         `json:"step_name,omitempty"`
	StepIndex      int            `json:"step_index"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	PivotPassed    bool           `json:"pivot_passed"`
	Error          string         `json:"error,omitempty"`
	Timestamp      time.Time      `json:"timestamp"`
	Execution      *SagaExecution `json:"execution,omitempty"`
}

// SagaExecuteOption configures an individual SagaOrchestrator.Execute invocation.
type SagaExecuteOption func(*sagaExecuteConfig)

type sagaExecuteConfig struct {
	sagaID        string
	tenantID      string
	correlationID string
	initialState  map[string]any
}

// WithSagaID sets a deterministic or caller-supplied SagaID.
// If an execution with this SagaID already exists and is completed, Execute returns it idempotently.
func WithSagaID(id string) SagaExecuteOption {
	return func(cfg *sagaExecuteConfig) {
		cfg.sagaID = strings.TrimSpace(id)
	}
}

// WithSagaTenantID associates a TenantID with the saga execution.
func WithSagaTenantID(tenantID string) SagaExecuteOption {
	return func(cfg *sagaExecuteConfig) {
		cfg.tenantID = strings.TrimSpace(tenantID)
	}
}

// WithSagaCorrelationID associates a trace or business correlation ID with the saga execution.
func WithSagaCorrelationID(correlationID string) SagaExecuteOption {
	return func(cfg *sagaExecuteConfig) {
		cfg.correlationID = strings.TrimSpace(correlationID)
	}
}

// WithSagaInitialState seeds the initial mutable State map of the saga execution.
func WithSagaInitialState(state map[string]any) SagaExecuteOption {
	return func(cfg *sagaExecuteConfig) {
		cfg.initialState = cloneSagaMap(state)
	}
}

// SagaOrchestratorStats summarizes operational metrics for a SagaOrchestrator.
type SagaOrchestratorStats struct {
	RegisteredSagas    []string `json:"registered_sagas"`
	StartedTotal       uint64   `json:"started_total"`
	CompletedTotal     uint64   `json:"completed_total"`
	CompensatedTotal   uint64   `json:"compensated_total"`
	CompensationFailed uint64   `json:"compensation_failed_total"`
	PostPivotFailed    uint64   `json:"post_pivot_failed_total"`
	ResumedTotal       uint64   `json:"resumed_total"`
	IdempotentHits     uint64   `json:"idempotent_hits_total"`
}

// SagaOrchestrator coordinates durable multi-step saga state machines, pivot-step transitions,
// automatic reverse-order compensating rollbacks, idempotent step deduplication, and replay.
type SagaOrchestrator struct {
	mu                 sync.RWMutex
	store              SagaStore
	defs               map[string]*SagaDefinition
	listeners          []func(SagaEvent)
	startedTotal       atomic.Uint64
	completedTotal     atomic.Uint64
	compensatedTotal   atomic.Uint64
	compFailedTotal    atomic.Uint64
	postPivotFailTotal atomic.Uint64
	resumedTotal       atomic.Uint64
	idempotentHits     atomic.Uint64
}

// NewSagaOrchestrator creates a new SagaOrchestrator backed by store (defaults to NewMemorySagaStore if nil).
func NewSagaOrchestrator(store SagaStore) *SagaOrchestrator {
	if store == nil {
		store = NewMemorySagaStore()
	}
	return &SagaOrchestrator{
		store: store,
		defs:  make(map[string]*SagaDefinition),
	}
}

// Store returns the underlying SagaStore.
func (o *SagaOrchestrator) Store() SagaStore {
	return o.store
}

// OnEvent registers an observer callback invoked on saga state transitions.
func (o *SagaOrchestrator) OnEvent(fn func(SagaEvent)) {
	if o == nil || fn == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.listeners = append(o.listeners, fn)
}

func (o *SagaOrchestrator) emit(ev SagaEvent) {
	o.mu.RLock()
	listeners := append(([]func(SagaEvent))(nil), o.listeners...)
	o.mu.RUnlock()
	for _, fn := range listeners {
		fn(ev)
	}
}

// RegisterSaga validates and registers a SagaDefinition on the orchestrator.
func (o *SagaOrchestrator) RegisterSaga(def *SagaDefinition) error {
	if err := def.Validate(); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	cp := *def
	cp.Steps = append([]SagaStep(nil), def.Steps...)
	o.defs[cp.Name] = &cp
	return nil
}

// Definitions returns the names of all registered saga definitions sorted alphabetically.
func (o *SagaOrchestrator) Definitions() []string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	names := make([]string, 0, len(o.defs))
	for name := range o.defs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Stats returns a snapshot of SagaOrchestrator operational counters.
func (o *SagaOrchestrator) Stats() SagaOrchestratorStats {
	return SagaOrchestratorStats{
		RegisteredSagas:    o.Definitions(),
		StartedTotal:       o.startedTotal.Load(),
		CompletedTotal:     o.completedTotal.Load(),
		CompensatedTotal:   o.compensatedTotal.Load(),
		CompensationFailed: o.compFailedTotal.Load(),
		PostPivotFailed:    o.postPivotFailTotal.Load(),
		ResumedTotal:       o.resumedTotal.Load(),
		IdempotentHits:     o.idempotentHits.Load(),
	}
}

// GetExecution loads a durable SagaExecution by ID.
func (o *SagaOrchestrator) GetExecution(ctx context.Context, sagaID string) (SagaExecution, bool, error) {
	return o.store.LoadExecution(ctx, strings.TrimSpace(sagaID))
}

// ListExecutions lists durable SagaExecutions matching filter.
func (o *SagaOrchestrator) ListExecutions(ctx context.Context, filter SagaFilter) ([]SagaExecution, error) {
	return o.store.ListExecutions(ctx, filter)
}

// Execute starts (or idempotently returns if already completed with the same SagaID) a multi-step saga.
func (o *SagaOrchestrator) Execute(ctx context.Context, sagaName string, input map[string]any, opts ...SagaExecuteOption) (SagaExecution, error) {
	o.mu.RLock()
	def, ok := o.defs[strings.TrimSpace(sagaName)]
	o.mu.RUnlock()
	if !ok {
		return SagaExecution{}, fmt.Errorf("%w: %q", ErrSagaNotFound, sagaName)
	}

	cfg := sagaExecuteConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.sagaID == "" {
		cfg.sagaID = generateSagaID()
	}

	// If an execution with this SagaID already exists:
	if existing, exists, err := o.store.LoadExecution(ctx, cfg.sagaID); err == nil && exists {
		if existing.Status == SagaStatusCompleted || existing.Status == SagaStatusCompensated {
			o.idempotentHits.Add(1)
			return existing, nil
		}
		return o.Resume(ctx, cfg.sagaID)
	}

	now := time.Now().UTC()
	steps := make([]SagaStepRecord, len(def.Steps))
	for i, st := range def.Steps {
		steps[i] = SagaStepRecord{
			Index:                    i,
			Name:                     st.Name,
			Description:              st.Description,
			Pivot:                    st.Pivot,
			Status:                   SagaStepPending,
			ForwardIdempotencyKey:    fmt.Sprintf("%s:forward:%d:%s", cfg.sagaID, i, st.Name),
			CompensateIdempotencyKey: fmt.Sprintf("%s:compensate:%d:%s", cfg.sagaID, i, st.Name),
		}
	}

	state := cloneSagaMap(cfg.initialState)
	if state == nil {
		state = make(map[string]any)
	}

	exec := SagaExecution{
		SagaID:        cfg.sagaID,
		SagaName:      def.Name,
		TenantID:      cfg.tenantID,
		CorrelationID: cfg.correlationID,
		Status:        SagaStatusRunning,
		PivotIndex:    def.pivotIndex(),
		PivotPassed:   false,
		CurrentStep:   0,
		Input:         cloneSagaMap(input),
		State:         state,
		Steps:         steps,
		Version:       1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := o.store.SaveExecution(ctx, exec); err != nil {
		return SagaExecution{}, err
	}
	o.startedTotal.Add(1)
	execCopy := exec.Clone()
	o.emit(SagaEvent{
		Type:      "saga.started",
		SagaID:    exec.SagaID,
		SagaName:  exec.SagaName,
		TenantID:  exec.TenantID,
		Status:    exec.Status,
		Timestamp: now,
		Execution: &execCopy,
	})

	return o.driveExecution(ctx, def, exec)
}

// Resume replays or continues an interrupted, post-pivot failed, or compensation-failed saga execution.
func (o *SagaOrchestrator) Resume(ctx context.Context, sagaID string) (SagaExecution, error) {
	exec, ok, err := o.store.LoadExecution(ctx, strings.TrimSpace(sagaID))
	if err != nil {
		return SagaExecution{}, err
	}
	if !ok {
		return SagaExecution{}, fmt.Errorf("%w: %q", ErrSagaNotFound, sagaID)
	}
	if exec.Status == SagaStatusCompleted || exec.Status == SagaStatusCompensated {
		return exec, nil
	}

	o.mu.RLock()
	def, ok := o.defs[exec.SagaName]
	o.mu.RUnlock()
	if !ok {
		return SagaExecution{}, fmt.Errorf("%w: definition %q for saga %q", ErrSagaNotFound, exec.SagaName, sagaID)
	}

	o.resumedTotal.Add(1)

	// If the saga was compensating or failed compensation, resume reverse-order compensation!
	if exec.Status == SagaStatusCompensating || exec.Status == SagaStatusCompensationFailed {
		return o.driveCompensation(ctx, def, exec)
	}

	// Otherwise, resume forward execution from the first non-completed step.
	if exec.PivotPassed {
		exec.Status = SagaStatusPivotPassed
	} else {
		exec.Status = SagaStatusRunning
	}
	exec.Error = ""
	return o.driveExecution(ctx, def, exec)
}

// Replay is an alias for Resume, re-driving any non-terminal saga execution using idempotent step keys.
func (o *SagaOrchestrator) Replay(ctx context.Context, sagaID string) (SagaExecution, error) {
	return o.Resume(ctx, sagaID)
}

// Compensate explicitly triggers reverse-order compensation for a saga that has not passed its pivot step.
func (o *SagaOrchestrator) Compensate(ctx context.Context, sagaID string, reason string) (SagaExecution, error) {
	exec, ok, err := o.store.LoadExecution(ctx, strings.TrimSpace(sagaID))
	if err != nil {
		return SagaExecution{}, err
	}
	if !ok {
		return SagaExecution{}, fmt.Errorf("%w: %q", ErrSagaNotFound, sagaID)
	}
	if exec.PivotPassed {
		return exec, fmt.Errorf("%w: saga %q already passed pivot step", ErrSagaPivotPassed, sagaID)
	}
	if exec.Status == SagaStatusCompensated {
		return exec, nil
	}

	o.mu.RLock()
	def, ok := o.defs[exec.SagaName]
	o.mu.RUnlock()
	if !ok {
		return SagaExecution{}, fmt.Errorf("%w: definition %q for saga %q", ErrSagaNotFound, exec.SagaName, sagaID)
	}

	if strings.TrimSpace(reason) != "" {
		exec.Error = strings.TrimSpace(reason)
	}
	return o.driveCompensation(ctx, def, exec)
}

func (o *SagaOrchestrator) driveExecution(ctx context.Context, def *SagaDefinition, exec SagaExecution) (SagaExecution, error) {
	stepOutputs := make(map[string]map[string]any, len(exec.Steps))
	for _, st := range exec.Steps {
		if st.Status == SagaStepCompleted && st.Output != nil {
			stepOutputs[st.Name] = cloneSagaMap(st.Output)
		}
	}

	for i := 0; i < len(def.Steps); i++ {
		stepDef := def.Steps[i]
		stepRec := &exec.Steps[i]
		if stepRec.Status == SagaStepCompleted {
			if stepDef.Pivot && !exec.PivotPassed {
				exec.PivotPassed = true
				exec.Status = SagaStatusPivotPassed
			}
			continue
		}

		exec.CurrentStep = i
		stepRec.Status = SagaStepRunning
		if stepRec.StartedAt.IsZero() {
			stepRec.StartedAt = time.Now().UTC()
		}

		sc := &SagaContext{
			SagaID:        exec.SagaID,
			SagaName:      exec.SagaName,
			TenantID:      exec.TenantID,
			CorrelationID: exec.CorrelationID,
			StepName:      stepDef.Name,
			StepIndex:     i,
			Phase:         "forward",
			Attempt:       1,
			Input:         cloneSagaMap(exec.Input),
			State:         cloneSagaMap(exec.State),
			StepOutputs:   cloneStepOutputs(stepOutputs),
		}
		if stepDef.IdempotencyKeyFunc != nil {
			if customKey := strings.TrimSpace(stepDef.IdempotencyKeyFunc(sc)); customKey != "" {
				stepRec.ForwardIdempotencyKey = customKey
			}
		}
		sc.IdempotencyKey = stepRec.ForwardIdempotencyKey

		// Check step idempotency store before executing Forward handler
		if cached, found, err := o.store.CheckStepIdempotency(ctx, stepRec.ForwardIdempotencyKey); err == nil && found {
			o.idempotentHits.Add(1)
			stepRec.IdempotentCacheHit = true
			stepRec.Status = SagaStepCompleted
			stepRec.Output = cloneSagaMap(cached.Output)
			stepRec.Error = ""
			stepRec.CompletedAt = time.Now().UTC()
			if stepRec.Output != nil {
				stepOutputs[stepDef.Name] = cloneSagaMap(stepRec.Output)
				for k, v := range stepRec.Output {
					exec.State[k] = v
				}
			}
			if stepDef.Pivot {
				exec.PivotPassed = true
				exec.Status = SagaStatusPivotPassed
			}
			exec.Version++
			exec.UpdatedAt = time.Now().UTC()
			_ = o.store.SaveExecution(ctx, exec)
			continue
		}

		maxAttempts := 1 + stepDef.MaxRetries
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		var out map[string]any
		var stepErr error
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			stepRec.ForwardAttempts++
			sc.Attempt = attempt
			out, stepErr = stepDef.Forward(ctx, sc)
			if stepErr == nil {
				break
			}
			if attempt < maxAttempts {
				backoff := stepDef.RetryBackoff
				if backoff <= 0 {
					backoff = 5 * time.Millisecond
				}
				select {
				case <-ctx.Done():
					stepErr = ctx.Err()
					attempt = maxAttempts
				case <-time.After(backoff):
				}
			}
		}

		// Persist any state mutations made by sc.Set(...)
		exec.State = cloneSagaMap(sc.State)

		if stepErr != nil {
			now := time.Now().UTC()
			stepRec.Status = SagaStepFailed
			stepRec.Error = stepErr.Error()
			exec.FailedStep = stepDef.Name
			exec.Error = fmt.Sprintf("step %q failed: %v", stepDef.Name, stepErr)
			exec.Version++
			exec.UpdatedAt = now

			// Did this failure occur AFTER the pivot step was already passed?
			if exec.PivotPassed {
				exec.Status = SagaStatusFailedPostPivot
				_ = o.store.SaveExecution(ctx, exec)
				o.postPivotFailTotal.Add(1)
				execCopy := exec.Clone()
				o.emit(SagaEvent{
					Type:           "saga.failed_post_pivot",
					SagaID:         exec.SagaID,
					SagaName:       exec.SagaName,
					TenantID:       exec.TenantID,
					Status:         exec.Status,
					StepName:       stepDef.Name,
					StepIndex:      i,
					IdempotencyKey: stepRec.ForwardIdempotencyKey,
					PivotPassed:    true,
					Error:          exec.Error,
					Timestamp:      now,
					Execution:      &execCopy,
				})
				return exec, fmt.Errorf("%w: %v", ErrSagaPostPivotFailed, stepErr)
			}

			// Otherwise (before or at the pivot step), automatically run reverse-order compensating rollback!
			_ = o.store.SaveExecution(ctx, exec)
			compExec, compErr := o.driveCompensation(ctx, def, exec)
			if compErr != nil {
				return compExec, errors.Join(stepErr, compErr)
			}
			return compExec, stepErr
		}

		// Step succeeded! Record idempotency key and update step record.
		now := time.Now().UTC()
		stepRec.Status = SagaStepCompleted
		stepRec.Output = cloneSagaMap(out)
		stepRec.Error = ""
		stepRec.CompletedAt = now
		if out != nil {
			stepOutputs[stepDef.Name] = cloneSagaMap(out)
			for k, v := range out {
				exec.State[k] = v
			}
		}

		_ = o.store.RecordStepIdempotency(ctx, SagaStepIdempotencyEntry{
			IdempotencyKey: stepRec.ForwardIdempotencyKey,
			SagaID:         exec.SagaID,
			SagaName:       exec.SagaName,
			StepName:       stepDef.Name,
			Phase:          "forward",
			TenantID:       exec.TenantID,
			Output:         cloneSagaMap(out),
			RecordedAt:     now,
		})

		if stepDef.Pivot {
			exec.PivotPassed = true
			exec.Status = SagaStatusPivotPassed
		}
		exec.Version++
		exec.UpdatedAt = now
		if err := o.store.SaveExecution(ctx, exec); err != nil {
			return exec, err
		}

		execCopy := exec.Clone()
		o.emit(SagaEvent{
			Type:           "saga.step.completed",
			SagaID:         exec.SagaID,
			SagaName:       exec.SagaName,
			TenantID:       exec.TenantID,
			Status:         exec.Status,
			StepName:       stepDef.Name,
			StepIndex:      i,
			IdempotencyKey: stepRec.ForwardIdempotencyKey,
			PivotPassed:    exec.PivotPassed,
			Timestamp:      now,
			Execution:      &execCopy,
		})
		if stepDef.Pivot {
			o.emit(SagaEvent{
				Type:           "saga.pivot.passed",
				SagaID:         exec.SagaID,
				SagaName:       exec.SagaName,
				TenantID:       exec.TenantID,
				Status:         exec.Status,
				StepName:       stepDef.Name,
				StepIndex:      i,
				IdempotencyKey: stepRec.ForwardIdempotencyKey,
				PivotPassed:    true,
				Timestamp:      now,
				Execution:      &execCopy,
			})
		}
	}

	now := time.Now().UTC()
	exec.Status = SagaStatusCompleted
	exec.CompletedAt = now
	exec.UpdatedAt = now
	exec.Version++
	if err := o.store.SaveExecution(ctx, exec); err != nil {
		return exec, err
	}
	o.completedTotal.Add(1)
	execCopy := exec.Clone()
	o.emit(SagaEvent{
		Type:        "saga.completed",
		SagaID:      exec.SagaID,
		SagaName:    exec.SagaName,
		TenantID:    exec.TenantID,
		Status:      exec.Status,
		PivotPassed: exec.PivotPassed,
		Timestamp:   now,
		Execution:   &execCopy,
	})
	return exec, nil
}

func (o *SagaOrchestrator) driveCompensation(ctx context.Context, def *SagaDefinition, exec SagaExecution) (SagaExecution, error) {
	if exec.PivotPassed {
		return exec, ErrSagaPivotPassed
	}

	now := time.Now().UTC()
	exec.Status = SagaStatusCompensating
	exec.Version++
	exec.UpdatedAt = now
	_ = o.store.SaveExecution(ctx, exec)

	execCopy := exec.Clone()
	o.emit(SagaEvent{
		Type:      "saga.compensating",
		SagaID:    exec.SagaID,
		SagaName:  exec.SagaName,
		TenantID:  exec.TenantID,
		Status:    exec.Status,
		Error:     exec.Error,
		Timestamp: now,
		Execution: &execCopy,
	})

	stepOutputs := make(map[string]map[string]any, len(exec.Steps))
	for _, st := range exec.Steps {
		if st.Output != nil {
			stepOutputs[st.Name] = cloneSagaMap(st.Output)
		}
	}

	// Traverse steps in strict reverse order from the last step down to 0
	for i := len(def.Steps) - 1; i >= 0; i-- {
		stepDef := def.Steps[i]
		stepRec := &exec.Steps[i]

		// Only steps that completed forward (or previously failed compensation) require compensation
		if stepRec.Status != SagaStepCompleted && stepRec.Status != SagaStepCompensating && stepRec.Status != SagaStepCompensationFailed {
			if stepRec.Status == SagaStepPending {
				stepRec.Status = SagaStepSkipped
			}
			continue
		}
		if stepDef.Compensate == nil {
			stepRec.Status = SagaStepCompensated
			stepRec.CompensatedAt = time.Now().UTC()
			continue
		}

		// Check compensation idempotency key first
		if cached, found, err := o.store.CheckStepIdempotency(ctx, stepRec.CompensateIdempotencyKey); err == nil && found {
			o.idempotentHits.Add(1)
			stepRec.IdempotentCacheHit = true
			stepRec.Status = SagaStepCompensated
			stepRec.CompensateOutput = cloneSagaMap(cached.Output)
			stepRec.CompensateError = ""
			stepRec.CompensatedAt = time.Now().UTC()
			if !containsString(exec.CompensationOrder, stepDef.Name) {
				exec.CompensationOrder = append(exec.CompensationOrder, stepDef.Name)
			}
			exec.Version++
			exec.UpdatedAt = time.Now().UTC()
			_ = o.store.SaveExecution(ctx, exec)
			continue
		}

		stepRec.Status = SagaStepCompensating
		sc := &SagaContext{
			SagaID:         exec.SagaID,
			SagaName:       exec.SagaName,
			TenantID:       exec.TenantID,
			CorrelationID:  exec.CorrelationID,
			StepName:       stepDef.Name,
			StepIndex:      i,
			Phase:          "compensate",
			Attempt:        1,
			IdempotencyKey: stepRec.CompensateIdempotencyKey,
			Input:          cloneSagaMap(exec.Input),
			State:          cloneSagaMap(exec.State),
			StepOutputs:    cloneStepOutputs(stepOutputs),
		}

		maxAttempts := 1 + stepDef.CompensationMaxRetries
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		var compOut map[string]any
		var compErr error
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			stepRec.CompensateAttempts++
			sc.Attempt = attempt
			compOut, compErr = stepDef.Compensate(ctx, sc)
			if compErr == nil {
				break
			}
			if attempt < maxAttempts {
				backoff := stepDef.CompensationRetryBackoff
				if backoff <= 0 {
					backoff = 5 * time.Millisecond
				}
				select {
				case <-ctx.Done():
					compErr = ctx.Err()
					attempt = maxAttempts
				case <-time.After(backoff):
				}
			}
		}

		exec.State = cloneSagaMap(sc.State)

		if compErr != nil {
			failNow := time.Now().UTC()
			stepRec.Status = SagaStepCompensationFailed
			stepRec.CompensateError = compErr.Error()
			exec.Status = SagaStatusCompensationFailed
			exec.Version++
			exec.UpdatedAt = failNow
			_ = o.store.SaveExecution(ctx, exec)
			o.compFailedTotal.Add(1)
			failCopy := exec.Clone()
			o.emit(SagaEvent{
				Type:           "saga.compensation_failed",
				SagaID:         exec.SagaID,
				SagaName:       exec.SagaName,
				TenantID:       exec.TenantID,
				Status:         exec.Status,
				StepName:       stepDef.Name,
				StepIndex:      i,
				IdempotencyKey: stepRec.CompensateIdempotencyKey,
				Error:          compErr.Error(),
				Timestamp:      failNow,
				Execution:      &failCopy,
			})
			return exec, fmt.Errorf("%w: step %q: %v", ErrSagaCompensationFailed, stepDef.Name, compErr)
		}

		compNow := time.Now().UTC()
		stepRec.Status = SagaStepCompensated
		stepRec.CompensateOutput = cloneSagaMap(compOut)
		stepRec.CompensateError = ""
		stepRec.CompensatedAt = compNow
		if !containsString(exec.CompensationOrder, stepDef.Name) {
			exec.CompensationOrder = append(exec.CompensationOrder, stepDef.Name)
		}

		_ = o.store.RecordStepIdempotency(ctx, SagaStepIdempotencyEntry{
			IdempotencyKey: stepRec.CompensateIdempotencyKey,
			SagaID:         exec.SagaID,
			SagaName:       exec.SagaName,
			StepName:       stepDef.Name,
			Phase:          "compensate",
			TenantID:       exec.TenantID,
			Output:         cloneSagaMap(compOut),
			RecordedAt:     compNow,
		})

		exec.Version++
		exec.UpdatedAt = compNow
		_ = o.store.SaveExecution(ctx, exec)

		stepCopy := exec.Clone()
		o.emit(SagaEvent{
			Type:           "saga.step.compensated",
			SagaID:         exec.SagaID,
			SagaName:       exec.SagaName,
			TenantID:       exec.TenantID,
			Status:         exec.Status,
			StepName:       stepDef.Name,
			StepIndex:      i,
			IdempotencyKey: stepRec.CompensateIdempotencyKey,
			Timestamp:      compNow,
			Execution:      &stepCopy,
		})
	}

	doneNow := time.Now().UTC()
	exec.Status = SagaStatusCompensated
	exec.CompletedAt = doneNow
	exec.UpdatedAt = doneNow
	exec.Version++
	if err := o.store.SaveExecution(ctx, exec); err != nil {
		return exec, err
	}
	o.compensatedTotal.Add(1)
	doneCopy := exec.Clone()
	o.emit(SagaEvent{
		Type:      "saga.compensated",
		SagaID:    exec.SagaID,
		SagaName:  exec.SagaName,
		TenantID:  exec.TenantID,
		Status:    exec.Status,
		Timestamp: doneNow,
		Execution: &doneCopy,
	})
	return exec, nil
}

func cloneSagaMap(in map[string]any) map[string]any {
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

func cloneStepOutputs(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneSagaMap(v)
	}
	return out
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

var sagaIDCounter atomic.Uint64

func generateSagaID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	seq := sagaIDCounter.Add(1)
	return fmt.Sprintf("saga_%d_%s_%d", time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]), seq)
}
