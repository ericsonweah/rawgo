package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// StoreSagaStore implements reconcile.SagaStore backed by durable tables in primitives/store.DB
// with Multi-Tenant Row-Level Security (RLS) enforcement.
type StoreSagaStore struct {
	db *store.DB
}

// NewStoreSagaStore creates a durable SagaStore backed by db.
func NewStoreSagaStore(db *store.DB) *StoreSagaStore {
	return &StoreSagaStore{db: db}
}

// SaveExecution persists a reconcile.SagaExecution in store.DB.
func (s *StoreSagaStore) SaveExecution(ctx context.Context, exec reconcile.SagaExecution) error {
	if s == nil || s.db == nil {
		return store.ErrClosed
	}
	raw, err := json.Marshal(exec)
	if err != nil {
		return err
	}
	return s.db.SaveSagaExecution(ctx, store.SagaExecutionRecord{
		SagaID:        exec.SagaID,
		SagaName:      exec.SagaName,
		TenantID:      exec.TenantID,
		CorrelationID: exec.CorrelationID,
		Status:        string(exec.Status),
		PivotIndex:    exec.PivotIndex,
		PivotPassed:   exec.PivotPassed,
		CurrentStep:   exec.CurrentStep,
		FailedStep:    exec.FailedStep,
		Version:       exec.Version,
		ExecutionJSON: raw,
		CreatedAt:     exec.CreatedAt,
		UpdatedAt:     exec.UpdatedAt,
		CompletedAt:   exec.CompletedAt,
	})
}

// LoadExecution loads a reconcile.SagaExecution by sagaID from store.DB.
func (s *StoreSagaStore) LoadExecution(ctx context.Context, sagaID string) (reconcile.SagaExecution, bool, error) {
	if s == nil || s.db == nil {
		return reconcile.SagaExecution{}, false, store.ErrClosed
	}
	rec, err := s.db.LoadSagaExecution(ctx, sagaID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return reconcile.SagaExecution{}, false, nil
		}
		return reconcile.SagaExecution{}, false, err
	}
	var exec reconcile.SagaExecution
	if err := json.Unmarshal(rec.ExecutionJSON, &exec); err != nil {
		return reconcile.SagaExecution{}, false, err
	}
	if exec.TenantID == "" {
		exec.TenantID = rec.TenantID
	}
	return exec, true, nil
}

// ListExecutions lists durable reconcile.SagaExecutions matching filter.
func (s *StoreSagaStore) ListExecutions(ctx context.Context, filter reconcile.SagaFilter) ([]reconcile.SagaExecution, error) {
	if s == nil || s.db == nil {
		return nil, store.ErrClosed
	}
	if filter.TenantID != "" && store.CurrentTenantID(ctx) == "" {
		ctx = store.WithTenant(ctx, filter.TenantID)
	}
	recs, err := s.db.ListSagaExecutions(ctx, filter.SagaName, string(filter.Status), filter.Limit)
	if err != nil {
		return nil, err
	}
	out := make([]reconcile.SagaExecution, 0, len(recs))
	for _, r := range recs {
		var exec reconcile.SagaExecution
		if err := json.Unmarshal(r.ExecutionJSON, &exec); err == nil {
			if exec.TenantID == "" {
				exec.TenantID = r.TenantID
			}
			out = append(out, exec)
		}
	}
	return out, nil
}

// RecordStepIdempotency records a completed saga step's idempotency entry in store.DB.
func (s *StoreSagaStore) RecordStepIdempotency(ctx context.Context, entry reconcile.SagaStepIdempotencyEntry) error {
	if s == nil || s.db == nil {
		return store.ErrClosed
	}
	raw, _ := json.Marshal(entry.Output)
	return s.db.SaveSagaStepIdempotency(ctx, store.SagaIdempotencyRecord{
		IdempotencyKey: entry.IdempotencyKey,
		SagaID:         entry.SagaID,
		SagaName:       entry.SagaName,
		StepName:       entry.StepName,
		Phase:          entry.Phase,
		TenantID:       entry.TenantID,
		OutputJSON:     raw,
		RecordedAt:     entry.RecordedAt,
	})
}

// CheckStepIdempotency checks whether an idempotency key has already been recorded in store.DB.
func (s *StoreSagaStore) CheckStepIdempotency(ctx context.Context, idempotencyKey string) (reconcile.SagaStepIdempotencyEntry, bool, error) {
	if s == nil || s.db == nil {
		return reconcile.SagaStepIdempotencyEntry{}, false, store.ErrClosed
	}
	rec, err := s.db.LoadSagaStepIdempotency(ctx, idempotencyKey)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return reconcile.SagaStepIdempotencyEntry{}, false, nil
		}
		return reconcile.SagaStepIdempotencyEntry{}, false, err
	}
	var outMap map[string]any
	if len(rec.OutputJSON) > 0 {
		_ = json.Unmarshal(rec.OutputJSON, &outMap)
	}
	return reconcile.SagaStepIdempotencyEntry{
		IdempotencyKey: rec.IdempotencyKey,
		SagaID:         rec.SagaID,
		SagaName:       rec.SagaName,
		StepName:       rec.StepName,
		Phase:          rec.Phase,
		TenantID:       rec.TenantID,
		Output:         outMap,
		RecordedAt:     rec.RecordedAt,
	}, true, nil
}

// SagaEngine coordinates durable multi-step saga state machines, pivot-step transitions,
// reverse-order compensating rollbacks, idempotent step keys, and multiprotocol replay in MVC.
type SagaEngine struct {
	app          *App
	Orchestrator *reconcile.SagaOrchestrator
	Store        *StoreSagaStore
}

func (app *App) configureSagaIntegration() error {
	if app == nil || app.DB == nil {
		return nil
	}
	if err := app.DB.EnsureSagaTables(store.WithRLSBypass(context.Background())); err != nil {
		return err
	}
	sagaStore := NewStoreSagaStore(app.DB)
	orch := reconcile.NewSagaOrchestrator(sagaStore)

	orch.OnEvent(func(ev reconcile.SagaEvent) {
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_saga_events_total").Inc()
			switch ev.Type {
			case "saga.completed":
				app.Metrics.Counter("rawgo_saga_completed_total").Inc()
			case "saga.compensated":
				app.Metrics.Counter("rawgo_saga_compensated_total").Inc()
			case "saga.compensation_failed", "saga.failed_post_pivot":
				app.Metrics.Counter("rawgo_saga_failures_total").Inc()
			}
		}
		if app.Events != nil {
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   ev.Type,
				Source: "saga",
				Payload: map[string]any{
					"saga_id":         ev.SagaID,
					"saga_name":       ev.SagaName,
					"tenant_id":       ev.TenantID,
					"status":          string(ev.Status),
					"step_name":       ev.StepName,
					"step_index":      ev.StepIndex,
					"idempotency_key": ev.IdempotencyKey,
					"pivot_passed":    ev.PivotPassed,
					"error":           ev.Error,
				},
			})
		}
		if app.Live != nil {
			_, _ = app.PublishLiveEnvelope(context.Background(), "saga:executions", ev.Type, ev.SagaID, ev)
			if ev.SagaID != "" {
				_, _ = app.PublishLiveEnvelope(context.Background(), "saga:"+ev.SagaID, ev.Type, ev.SagaID, ev)
			}
		}
	})

	eng := &SagaEngine{
		app:          app,
		Orchestrator: orch,
		Store:        sagaStore,
	}
	app.Sagas = eng

	// Register reusable MVC business operations for saga orchestration
	app.RegisterOperation("saga.execute", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		req := parseSagaExecuteMap(input)
		return a.Sagas.ExecuteRequest(ctx, req)
	})
	app.RegisterOperation("saga.inspect", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		sagaID, _ := input["saga_id"].(string)
		if tid, ok := input["tenant_id"].(string); ok && strings.TrimSpace(tid) != "" {
			ctx = store.WithTenant(ctx, strings.TrimSpace(tid))
		}
		return a.Sagas.Inspect(ctx, sagaID)
	})
	app.RegisterOperation("saga.list", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var filter reconcile.SagaFilter
		if name, ok := input["saga_name"].(string); ok {
			filter.SagaName = strings.TrimSpace(name)
		}
		if st, ok := input["status"].(string); ok {
			filter.Status = reconcile.SagaStatus(strings.TrimSpace(st))
		}
		if tid, ok := input["tenant_id"].(string); ok && strings.TrimSpace(tid) != "" {
			filter.TenantID = strings.TrimSpace(tid)
			ctx = store.WithTenant(ctx, filter.TenantID)
		}
		if lim, ok := input["limit"].(int); ok {
			filter.Limit = lim
		}
		return a.Sagas.List(ctx, filter)
	})
	app.RegisterOperation("saga.resume", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		sagaID, _ := input["saga_id"].(string)
		if tid, ok := input["tenant_id"].(string); ok && strings.TrimSpace(tid) != "" {
			ctx = store.WithTenant(ctx, strings.TrimSpace(tid))
		}
		return a.Sagas.Resume(ctx, sagaID)
	})
	app.RegisterOperation("saga.replay", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		sagaID, _ := input["saga_id"].(string)
		if tid, ok := input["tenant_id"].(string); ok && strings.TrimSpace(tid) != "" {
			ctx = store.WithTenant(ctx, strings.TrimSpace(tid))
		}
		return a.Sagas.Replay(ctx, sagaID)
	})
	app.RegisterOperation("saga.compensate", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		sagaID, _ := input["saga_id"].(string)
		reason, _ := input["reason"].(string)
		if tid, ok := input["tenant_id"].(string); ok && strings.TrimSpace(tid) != "" {
			ctx = store.WithTenant(ctx, strings.TrimSpace(tid))
		}
		return a.Sagas.Compensate(ctx, sagaID, reason)
	})
	app.RegisterOperation("saga.stats", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		return a.Sagas.Stats(ctx), nil
	})

	app.registerSagaHTTPRoutes()
	return nil
}

// Register registers a reconcile.SagaDefinition on the SagaEngine.
func (e *SagaEngine) Register(def *reconcile.SagaDefinition) error {
	if e == nil || e.Orchestrator == nil {
		return store.ErrClosed
	}
	return e.Orchestrator.RegisterSaga(def)
}

// Execute starts or idempotently returns a durable multi-step saga execution.
func (e *SagaEngine) Execute(ctx context.Context, sagaName string, input map[string]any, opts ...reconcile.SagaExecuteOption) (reconcile.SagaExecution, error) {
	if e == nil || e.Orchestrator == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	if tid := store.CurrentTenantID(ctx); tid != "" {
		opts = append([]reconcile.SagaExecuteOption{reconcile.WithSagaTenantID(tid)}, opts...)
	}
	if e.app != nil && e.app.Telemetry != nil {
		var span *telemetry.Span
		ctx, span = e.app.Telemetry.Start(ctx, "saga.execute:"+sagaName, telemetry.WithSpanKind(telemetry.SpanKindInternal))
		span.SetAttribute("saga.name", sagaName)
		if tid := store.CurrentTenantID(ctx); tid != "" {
			span.SetAttribute("saga.tenant_id", tid)
		}
		defer span.End()
	}
	return e.Orchestrator.Execute(ctx, sagaName, input, opts...)
}

// Resume continues or replays a non-terminal saga execution (including post-pivot forward recovery and compensation replay).
func (e *SagaEngine) Resume(ctx context.Context, sagaID string) (reconcile.SagaExecution, error) {
	if e == nil || e.Orchestrator == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	return e.Orchestrator.Resume(ctx, sagaID)
}

// Replay is an alias for Resume, re-driving any non-terminal saga execution using idempotent step keys.
func (e *SagaEngine) Replay(ctx context.Context, sagaID string) (reconcile.SagaExecution, error) {
	return e.Resume(ctx, sagaID)
}

// Compensate triggers reverse-order compensation for a saga that has not passed its pivot step.
func (e *SagaEngine) Compensate(ctx context.Context, sagaID string, reason string) (reconcile.SagaExecution, error) {
	if e == nil || e.Orchestrator == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	return e.Orchestrator.Compensate(ctx, sagaID, reason)
}

// Inspect loads a durable SagaExecution by ID.
func (e *SagaEngine) Inspect(ctx context.Context, sagaID string) (reconcile.SagaExecution, error) {
	if e == nil || e.Orchestrator == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	exec, ok, err := e.Orchestrator.GetExecution(ctx, sagaID)
	if err != nil {
		return reconcile.SagaExecution{}, err
	}
	if !ok {
		return reconcile.SagaExecution{}, reconcile.ErrSagaNotFound
	}
	return exec, nil
}

// List returns durable SagaExecutions matching filter.
func (e *SagaEngine) List(ctx context.Context, filter reconcile.SagaFilter) ([]reconcile.SagaExecution, error) {
	if e == nil || e.Orchestrator == nil {
		return nil, store.ErrClosed
	}
	return e.Orchestrator.ListExecutions(ctx, filter)
}

// Stats returns operational telemetry for the SagaEngine.
func (e *SagaEngine) Stats(ctx context.Context) map[string]any {
	if e == nil || e.Orchestrator == nil {
		return map[string]any{"enabled": false}
	}
	st := e.Orchestrator.Stats()
	all, _ := e.List(ctx, reconcile.SagaFilter{})
	return map[string]any{
		"enabled":                   true,
		"registered_sagas":          st.RegisteredSagas,
		"started_total":             st.StartedTotal,
		"completed_total":           st.CompletedTotal,
		"compensated_total":         st.CompensatedTotal,
		"compensation_failed_total": st.CompensationFailed,
		"post_pivot_failed_total":   st.PostPivotFailed,
		"resumed_total":             st.ResumedTotal,
		"idempotent_hits_total":     st.IdempotentHits,
		"stored_executions_count":   len(all),
	}
}

// RegisterSaga registers a reconcile.SagaDefinition on app.Sagas.
func (app *App) RegisterSaga(def *reconcile.SagaDefinition) error {
	if app == nil || app.Sagas == nil {
		return store.ErrClosed
	}
	return app.Sagas.Register(def)
}

// ExecuteReconcileSaga executes a registered saga on app.Sagas.
func (app *App) ExecuteReconcileSaga(ctx context.Context, sagaName string, input map[string]any, opts ...reconcile.SagaExecuteOption) (reconcile.SagaExecution, error) {
	if app == nil || app.Sagas == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	return app.Sagas.Execute(ctx, sagaName, input, opts...)
}

// ResumeSaga resumes or replays a saga execution by ID on app.Sagas.
func (app *App) ResumeSaga(ctx context.Context, sagaID string) (reconcile.SagaExecution, error) {
	if app == nil || app.Sagas == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	return app.Sagas.Resume(ctx, sagaID)
}

// ReplaySaga replays a non-terminal saga execution by ID on app.Sagas.
func (app *App) ReplaySaga(ctx context.Context, sagaID string) (reconcile.SagaExecution, error) {
	return app.ResumeSaga(ctx, sagaID)
}

// CompensateSaga triggers reverse-order compensation for a pre-pivot saga execution on app.Sagas.
func (app *App) CompensateSaga(ctx context.Context, sagaID string, reason string) (reconcile.SagaExecution, error) {
	if app == nil || app.Sagas == nil {
		return reconcile.SagaExecution{}, store.ErrClosed
	}
	return app.Sagas.Compensate(ctx, sagaID, reason)
}

type sagaExecuteRequest struct {
	SagaID        string         `json:"saga_id,omitempty"`
	SagaName      string         `json:"saga_name"`
	TenantID      string         `json:"tenant_id,omitempty"`
	CorrelationID string         `json:"correlation_id,omitempty"`
	Input         map[string]any `json:"input,omitempty"`
	InitialState  map[string]any `json:"initial_state,omitempty"`
}

func parseSagaExecuteMap(m map[string]any) sagaExecuteRequest {
	if m == nil {
		return sagaExecuteRequest{}
	}
	var req sagaExecuteRequest
	if v, ok := m["saga_id"].(string); ok {
		req.SagaID = strings.TrimSpace(v)
	}
	if v, ok := m["saga_name"].(string); ok {
		req.SagaName = strings.TrimSpace(v)
	}
	if v, ok := m["tenant_id"].(string); ok {
		req.TenantID = strings.TrimSpace(v)
	}
	if v, ok := m["correlation_id"].(string); ok {
		req.CorrelationID = strings.TrimSpace(v)
	}
	if v, ok := m["input"].(map[string]any); ok {
		req.Input = v
	}
	if v, ok := m["initial_state"].(map[string]any); ok {
		req.InitialState = v
	}
	return req
}

// ExecuteRequest executes a saga from a structured request payload.
func (e *SagaEngine) ExecuteRequest(ctx context.Context, req sagaExecuteRequest) (reconcile.SagaExecution, error) {
	if req.TenantID != "" {
		ctx = store.WithTenant(ctx, req.TenantID)
	}
	var opts []reconcile.SagaExecuteOption
	if req.SagaID != "" {
		opts = append(opts, reconcile.WithSagaID(req.SagaID))
	}
	if req.TenantID != "" {
		opts = append(opts, reconcile.WithSagaTenantID(req.TenantID))
	}
	if req.CorrelationID != "" {
		opts = append(opts, reconcile.WithSagaCorrelationID(req.CorrelationID))
	}
	if req.InitialState != nil {
		opts = append(opts, reconcile.WithSagaInitialState(req.InitialState))
	}
	return e.Execute(ctx, req.SagaName, req.Input, opts...)
}

type sagaActionRequest struct {
	SagaID   string `json:"saga_id"`
	TenantID string `json:"tenant_id,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func (app *App) registerSagaHTTPRoutes() {
	if app == nil || app.Router == nil || app.Sagas == nil {
		return
	}

	handleStats := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		_ = rawunified.JSON(w, http.StatusOK, app.Sagas.Stats(ctx))
	}
	app.Router.Get("/_rawgo/sagas/stats", handleStats)
	app.Router.Get("/api/sagas/stats", handleStats)

	handleList := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		items, err := app.Sagas.List(ctx, reconcile.SagaFilter{
			SagaName: strings.TrimSpace(q.Get("saga_name")),
			Status:   reconcile.SagaStatus(strings.TrimSpace(q.Get("status"))),
			TenantID: strings.TrimSpace(q.Get("tenant_id")),
			Limit:    limit,
		})
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"count":      len(items),
			"executions": items,
		})
	}
	app.Router.Get("/_rawgo/sagas", handleList)
	app.Router.Get("/api/sagas", handleList)

	handleInspect := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		sagaID := strings.TrimSpace(r.URL.Query().Get("saga_id"))
		exec, err := app.Sagas.Inspect(ctx, sagaID)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, reconcile.ErrSagaNotFound) {
				code = http.StatusNotFound
			} else if errors.Is(err, store.ErrCrossTenantAccess) {
				code = http.StatusForbidden
			}
			_ = rawunified.JSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, exec)
	}
	app.Router.Get("/_rawgo/sagas/inspect", handleInspect)
	app.Router.Get("/api/sagas/inspect", handleInspect)

	handleExecute := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		var req sagaExecuteRequest
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		exec, err := app.Sagas.ExecuteRequest(ctx, req)
		if err != nil && exec.SagaID == "" {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, exec)
	}
	app.Router.Post("/_rawgo/sagas/execute", handleExecute)
	app.Router.Post("/api/sagas/execute", handleExecute)

	handleResume := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		var req sagaActionRequest
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Resume(ctx, req.SagaID)
		if err != nil && exec.SagaID == "" {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, exec)
	}
	app.Router.Post("/_rawgo/sagas/resume", handleResume)
	app.Router.Post("/api/sagas/resume", handleResume)
	app.Router.Post("/_rawgo/sagas/replay", handleResume)
	app.Router.Post("/api/sagas/replay", handleResume)

	handleCompensate := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		var req sagaActionRequest
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Compensate(ctx, req.SagaID, req.Reason)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, reconcile.ErrSagaPivotPassed) {
				code = http.StatusConflict
			}
			_ = rawunified.JSON(w, code, map[string]any{
				"error":     err.Error(),
				"execution": exec,
			})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, exec)
	}
	app.Router.Post("/_rawgo/sagas/compensate", handleCompensate)
	app.Router.Post("/api/sagas/compensate", handleCompensate)
}

func (app *App) configureSagaUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil {
		return
	}

	// WebSocket routes
	srv.WS().On("saga.stats", func(c *rawunified.WSContext) error {
		return c.Reply(200, app.Sagas.Stats(c.Context()))
	})

	srv.WS().On("saga.list", func(c *rawunified.WSContext) error {
		var req struct {
			SagaName string `json:"saga_name,omitempty"`
			Status   string `json:"status,omitempty"`
			TenantID string `json:"tenant_id,omitempty"`
			Limit    int    `json:"limit,omitempty"`
		}
		_ = c.Bind(&req)
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Sagas.List(ctx, reconcile.SagaFilter{
			SagaName: req.SagaName,
			Status:   reconcile.SagaStatus(req.Status),
			TenantID: req.TenantID,
			Limit:    req.Limit,
		})
		if err != nil {
			return c.ReplyError(400, "SAGA_LIST_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"count":      len(items),
			"executions": items,
		})
	})

	srv.WS().On("saga.inspect", func(c *rawunified.WSContext) error {
		var req sagaActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Inspect(ctx, req.SagaID)
		if err != nil {
			return c.ReplyError(404, "SAGA_NOT_FOUND", err.Error())
		}
		return c.Reply(200, exec)
	})

	srv.WS().On("saga.execute", func(c *rawunified.WSContext) error {
		var req sagaExecuteRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		exec, err := app.Sagas.ExecuteRequest(c.Context(), req)
		if err != nil && exec.SagaID == "" {
			return c.ReplyError(400, "SAGA_EXECUTE_FAILED", err.Error())
		}
		return c.Reply(200, exec)
	})

	handleWSResume := func(c *rawunified.WSContext) error {
		var req sagaActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Resume(ctx, req.SagaID)
		if err != nil && exec.SagaID == "" {
			return c.ReplyError(400, "SAGA_RESUME_FAILED", err.Error())
		}
		return c.Reply(200, exec)
	}
	srv.WS().On("saga.resume", handleWSResume)
	srv.WS().On("saga.replay", handleWSResume)

	srv.WS().On("saga.compensate", func(c *rawunified.WSContext) error {
		var req sagaActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Compensate(ctx, req.SagaID, req.Reason)
		if err != nil {
			return c.ReplyError(409, "SAGA_COMPENSATE_FAILED", err.Error())
		}
		return c.Reply(200, exec)
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("SAGA.STATS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, app.Sagas.Stats(c.Context()))
	})

	srv.TCP().Route("SAGA.LIST", func(c *rawunified.TCPContext) error {
		var req struct {
			SagaName string `json:"saga_name,omitempty"`
			Status   string `json:"status,omitempty"`
			TenantID string `json:"tenant_id,omitempty"`
			Limit    int    `json:"limit,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Sagas.List(ctx, reconcile.SagaFilter{
			SagaName: req.SagaName,
			Status:   reconcile.SagaStatus(req.Status),
			TenantID: req.TenantID,
			Limit:    req.Limit,
		})
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"count":      len(items),
			"executions": items,
		})
	})

	srv.TCP().Route("SAGA.INSPECT", func(c *rawunified.TCPContext) error {
		var req sagaActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Inspect(ctx, req.SagaID)
		if err != nil {
			return c.ReplyString(404, err.Error())
		}
		return c.ReplyJSON(200, exec)
	})

	srv.TCP().Route("SAGA.EXECUTE", func(c *rawunified.TCPContext) error {
		var req sagaExecuteRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		exec, err := app.Sagas.ExecuteRequest(c.Context(), req)
		if err != nil && exec.SagaID == "" {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, exec)
	})

	handleTCPResume := func(c *rawunified.TCPContext) error {
		var req sagaActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Resume(ctx, req.SagaID)
		if err != nil && exec.SagaID == "" {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, exec)
	}
	srv.TCP().Route("SAGA.RESUME", handleTCPResume)
	srv.TCP().Route("SAGA.REPLAY", handleTCPResume)

	srv.TCP().Route("SAGA.COMPENSATE", func(c *rawunified.TCPContext) error {
		var req sagaActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Compensate(ctx, req.SagaID, req.Reason)
		if err != nil {
			return c.ReplyString(409, err.Error())
		}
		return c.ReplyJSON(200, exec)
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("SAGA.STATS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		return c.ReplyJSON(rawunified.UDPStatusOK, app.Sagas.Stats(c.Context()))
	})

	srv.UDP().Route("SAGA.LIST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			SagaName string `json:"saga_name,omitempty"`
			Status   string `json:"status,omitempty"`
			TenantID string `json:"tenant_id,omitempty"`
			Limit    int    `json:"limit,omitempty"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Sagas.List(ctx, reconcile.SagaFilter{
			SagaName: req.SagaName,
			Status:   reconcile.SagaStatus(req.Status),
			TenantID: req.TenantID,
			Limit:    req.Limit,
		})
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"count":      len(items),
			"executions": items,
		})
	})

	srv.UDP().Route("SAGA.INSPECT", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req sagaActionRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Inspect(ctx, req.SagaID)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeNotFound, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, exec)
	})

	srv.UDP().Route("SAGA.EXECUTE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req sagaExecuteRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		exec, err := app.Sagas.ExecuteRequest(c.Context(), req)
		if err != nil && exec.SagaID == "" {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, exec)
	})

	handleUDPResume := func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req sagaActionRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Resume(ctx, req.SagaID)
		if err != nil && exec.SagaID == "" {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, exec)
	}
	srv.UDP().Route("SAGA.RESUME", handleUDPResume)
	srv.UDP().Route("SAGA.REPLAY", handleUDPResume)

	srv.UDP().Route("SAGA.COMPENSATE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req sagaActionRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		exec, err := app.Sagas.Compensate(ctx, req.SagaID, req.Reason)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, exec)
	})
}
