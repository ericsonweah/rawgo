package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// StoreWorkflowStore adapts store.DB (_rawgo_workflow_runs, _rawgo_workflow_events, _rawgo_workflow_signals,
// _rawgo_workflow_timers) to the standalone workflow.WorkflowStore interface with Multi-Tenant RLS enforcement.
type StoreWorkflowStore struct {
	db *store.DB
}

// NewStoreWorkflowStore creates a durable WorkflowStore backed by store.DB.
func NewStoreWorkflowStore(db *store.DB) *StoreWorkflowStore {
	return &StoreWorkflowStore{db: db}
}

func (s *StoreWorkflowStore) SaveRun(ctx context.Context, run workflow.WorkflowRun) error {
	if s == nil || s.db == nil {
		return errors.New("mvc: store.DB is nil")
	}
	raw, err := json.Marshal(run)
	if err != nil {
		return err
	}
	return s.db.SaveWorkflowRun(ctx, store.WorkflowRunRecord{
		RunID:         run.RunID,
		WorkflowName:  run.WorkflowName,
		TenantID:      run.TenantID,
		ParentRunID:   run.ParentRunID,
		Status:        string(run.Status),
		HistoryLength: run.HistoryLength,
		ReplayCount:   run.ReplayCount,
		ReplayHits:    run.ReplayHits,
		RunJSON:       raw,
		StartedAt:     run.StartedAt,
		UpdatedAt:     run.UpdatedAt,
		CompletedAt:   run.CompletedAt,
	})
}

func (s *StoreWorkflowStore) LoadRun(ctx context.Context, runID string) (workflow.WorkflowRun, bool, error) {
	if s == nil || s.db == nil {
		return workflow.WorkflowRun{}, false, errors.New("mvc: store.DB is nil")
	}
	rec, found, err := s.db.LoadWorkflowRun(ctx, runID)
	if err != nil || !found {
		return workflow.WorkflowRun{}, found, err
	}
	var run workflow.WorkflowRun
	if err := json.Unmarshal(rec.RunJSON, &run); err != nil {
		return workflow.WorkflowRun{}, false, err
	}
	if run.TenantID == "" {
		run.TenantID = rec.TenantID
	}
	return run, true, nil
}

func (s *StoreWorkflowStore) ListRuns(ctx context.Context, workflowName, status string, limit int) ([]workflow.WorkflowRun, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("mvc: store.DB is nil")
	}
	recs, err := s.db.ListWorkflowRuns(ctx, workflowName, status, limit)
	if err != nil {
		return nil, err
	}
	out := make([]workflow.WorkflowRun, 0, len(recs))
	for _, r := range recs {
		var run workflow.WorkflowRun
		if err := json.Unmarshal(r.RunJSON, &run); err == nil {
			out = append(out, run)
		}
	}
	return out, nil
}

func (s *StoreWorkflowStore) AppendHistoryEvent(ctx context.Context, ev workflow.HistoryEvent) (workflow.HistoryEvent, error) {
	if s == nil || s.db == nil {
		return workflow.HistoryEvent{}, errors.New("mvc: store.DB is nil")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return workflow.HistoryEvent{}, err
	}
	saved, err := s.db.AppendWorkflowEvent(ctx, store.WorkflowEventRecord{
		RunID:        ev.RunID,
		WorkflowName: ev.WorkflowName,
		TenantID:     ev.TenantID,
		EventType:    string(ev.Type),
		StepKey:      ev.StepKey,
		EventJSON:    raw,
		Timestamp:    ev.Timestamp,
	})
	if err != nil {
		return workflow.HistoryEvent{}, err
	}
	ev.EventID = saved.EventID
	return ev, nil
}

func (s *StoreWorkflowStore) ListHistoryEvents(ctx context.Context, runID string) ([]workflow.HistoryEvent, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("mvc: store.DB is nil")
	}
	recs, err := s.db.ListWorkflowEvents(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]workflow.HistoryEvent, 0, len(recs))
	for _, r := range recs {
		var ev workflow.HistoryEvent
		if err := json.Unmarshal(r.EventJSON, &ev); err == nil {
			ev.EventID = r.EventID
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *StoreWorkflowStore) EnqueueSignal(ctx context.Context, sig workflow.SignalMessage) error {
	if s == nil || s.db == nil {
		return errors.New("mvc: store.DB is nil")
	}
	raw, err := json.Marshal(sig)
	if err != nil {
		return err
	}
	return s.db.SaveWorkflowSignal(ctx, store.WorkflowSignalRecord{
		ID:         sig.ID,
		RunID:      sig.RunID,
		TenantID:   sig.TenantID,
		SignalName: sig.SignalName,
		Consumed:   false,
		SignalJSON: raw,
		CreatedAt:  sig.CreatedAt,
	})
}

func (s *StoreWorkflowStore) DequeueSignal(ctx context.Context, runID, signalName string) (workflow.SignalMessage, bool, error) {
	if s == nil || s.db == nil {
		return workflow.SignalMessage{}, false, errors.New("mvc: store.DB is nil")
	}
	rec, found, err := s.db.ConsumeWorkflowSignal(ctx, runID, signalName)
	if err != nil || !found {
		return workflow.SignalMessage{}, found, err
	}
	var sig workflow.SignalMessage
	if err := json.Unmarshal(rec.SignalJSON, &sig); err != nil {
		return workflow.SignalMessage{}, false, err
	}
	return sig, true, nil
}

func (s *StoreWorkflowStore) SaveTimer(ctx context.Context, timer workflow.DurableTimer) error {
	if s == nil || s.db == nil {
		return errors.New("mvc: store.DB is nil")
	}
	raw, err := json.Marshal(timer)
	if err != nil {
		return err
	}
	return s.db.SaveWorkflowTimer(ctx, store.WorkflowTimerRecord{
		TimerID:   timer.TimerID,
		RunID:     timer.RunID,
		TenantID:  timer.TenantID,
		StepKey:   timer.StepKey,
		FireAt:    timer.FireAt,
		Fired:     timer.Fired,
		TimerJSON: raw,
		CreatedAt: timer.CreatedAt,
	})
}

func (s *StoreWorkflowStore) ListDueTimers(ctx context.Context, now time.Time) ([]workflow.DurableTimer, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("mvc: store.DB is nil")
	}
	recs, err := s.db.ListDueWorkflowTimers(ctx, now)
	if err != nil {
		return nil, err
	}
	out := make([]workflow.DurableTimer, 0, len(recs))
	for _, r := range recs {
		var t workflow.DurableTimer
		if err := json.Unmarshal(r.TimerJSON, &t); err == nil {
			t.Fired = r.Fired
			out = append(out, t)
		}
	}
	return out, nil
}

// WorkflowEngine wraps workflow.Engine for MVC applications, automatically streaming execution timeline
// events over /ws/live, app.Events, and app.Metrics while persisting state in app.DB.
type WorkflowEngine struct {
	app    *App
	Engine *workflow.Engine
	Store  *StoreWorkflowStore
}

func (app *App) configureWorkflowIntegration() error {
	if app == nil || app.DB == nil {
		return nil
	}
	if err := app.DB.EnsureWorkflowTables(context.Background()); err != nil {
		return err
	}
	wfStore := NewStoreWorkflowStore(app.DB)
	eng := workflow.NewEngine(wfStore)

	eng.OnTimelineEvent(func(ctx context.Context, ev workflow.HistoryEvent) {
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_workflow_events_total").Inc()
		}
		if app.Live != nil {
			_, _ = app.PublishLiveEnvelope(ctx, "workflows:events", "workflow.timeline", ev.RunID, ev)
		}
		if app.Events != nil {
			_ = app.Events.Publish(ctx, event.Event{
				Name:   "workflow." + string(ev.Type),
				Source: "workflow",
				Payload: map[string]any{
					"event_id":      ev.EventID,
					"run_id":        ev.RunID,
					"workflow_name": ev.WorkflowName,
					"tenant_id":     ev.TenantID,
					"type":          string(ev.Type),
					"step_key":      ev.StepKey,
					"activity_name": ev.ActivityName,
					"signal_name":   ev.SignalName,
					"attempt":       ev.Attempt,
					"heartbeat":     ev.Heartbeat,
					"output":        ev.Output,
				},
			})
		}
	})

	eng.OnRunStateChange(func(ctx context.Context, run workflow.WorkflowRun) {
		if app.Live != nil {
			_, _ = app.PublishLiveEnvelope(ctx, "workflows:events", "workflow.run", run.RunID, run)
		}
		if app.Raft != nil {
			_, _ = app.Raft.RecordWorkflowTransition(ctx, run.RunID, run.WorkflowName, string(run.Status), uint64(run.HistoryLength), run.Output)
		}
	})

	app.Workflows = &WorkflowEngine{
		app:    app,
		Engine: eng,
		Store:  wfStore,
	}

	registerHTTP := func(prefix string) {
		app.Router.Get(prefix+"/stats", app.handleWorkflowStatsHTTP).Name(prefix + ".stats")
		app.Router.Get(prefix+"/runs", app.handleWorkflowListRunsHTTP).Name(prefix + ".runs")
		app.Router.Get(prefix+"/runs/get", app.handleWorkflowGetRunHTTP).Name(prefix + ".runs.get")
		app.Router.Get(prefix+"/runs/timeline", app.handleWorkflowTimelineHTTP).Name(prefix + ".runs.timeline")
		app.Router.Post(prefix+"/start", app.handleWorkflowStartHTTP).Name(prefix + ".start")
		app.Router.Post(prefix+"/signal", app.handleWorkflowSignalHTTP).Name(prefix + ".signal")
		app.Router.Post(prefix+"/replay", app.handleWorkflowReplayHTTP).Name(prefix + ".replay")
		app.Router.Post(prefix+"/timers/advance", app.handleWorkflowAdvanceTimersHTTP).Name(prefix + ".timers.advance")
		app.Router.Post(prefix+"/query", app.handleWorkflowQueryHTTP).Name(prefix + ".query")
		app.Router.Get(prefix+"/linear-tokens", app.handleWorkflowLinearTokensHTTP).Name(prefix + ".linear_tokens")
		app.Router.Post(prefix+"/quarantine/resolve", app.handleWorkflowResolveQuarantineHTTP).Name(prefix + ".quarantine.resolve")
	}
	registerHTTP("/api/workflows")
	registerHTTP("/_rawgo/workflows")

	if app.UnifiedServer != nil {
		app.registerUnifiedWorkflowRoutes(app.UnifiedServer)
	}
	app.RegisterOperation("workflow.inspect", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		runID, _ := req["run_id"].(string)
		if runID == "" {
			runID, _ = req["workflow_id"].(string)
		}
		if tid, _ := req["tenant_id"].(string); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		run, ok, err := a.Workflows.Engine.GetRun(ctx, runID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": ok, "run": run}, nil
	})
	return nil
}

// RegisterWorkflow registers a named deterministic workflow definition on app.Workflows.
func (we *WorkflowEngine) RegisterWorkflow(name string, fn workflow.WorkflowFunc) {
	if we != nil && we.Engine != nil {
		we.Engine.RegisterWorkflow(name, fn)
	}
}

// RegisterActivity registers a named activity definition with optional retry policy on app.Workflows.
func (we *WorkflowEngine) RegisterActivity(name string, fn workflow.ActivityFunc, policy ...workflow.ActivityRetryPolicy) {
	if we != nil && we.Engine != nil {
		we.Engine.RegisterActivity(name, fn, policy...)
	}
}

// Start launches or resumes a workflow execution with Multi-Tenant RLS propagation.
func (we *WorkflowEngine) Start(ctx context.Context, opts workflow.StartOptions) (workflow.WorkflowRun, error) {
	if opts.TenantID == "" {
		opts.TenantID = store.CurrentTenantID(ctx)
	} else if store.CurrentTenantID(ctx) == "" {
		ctx = store.WithTenant(ctx, opts.TenantID)
	}
	return we.Engine.Start(ctx, opts)
}

// SendSignal delivers an external signal to a workflow run and resumes it if waiting on that signal.
func (we *WorkflowEngine) SendSignal(ctx context.Context, runID, signalName string, payload map[string]any) (workflow.WorkflowRun, error) {
	return we.Engine.SendSignal(ctx, runID, signalName, payload)
}

// Replay deterministically replays a workflow run from its durable history without re-executing completed side effects.
func (we *WorkflowEngine) Replay(ctx context.Context, runID string) (workflow.WorkflowRun, error) {
	return we.Engine.Replay(ctx, runID)
}

// AdvanceTimers fires all due durable workflow timers at or before now and resumes suspended runs.
func (we *WorkflowEngine) AdvanceTimers(ctx context.Context, now time.Time) ([]workflow.WorkflowRun, error) {
	return we.Engine.AdvanceTimers(ctx, now)
}

// Query evaluates a registered read-only query handler on runID.
func (we *WorkflowEngine) Query(ctx context.Context, runID, queryType string, args map[string]any) (any, error) {
	return we.Engine.Query(ctx, runID, queryType, args)
}

// GetTimeline returns the event-sourced execution history for runID.
func (we *WorkflowEngine) GetTimeline(ctx context.Context, runID string) ([]workflow.HistoryEvent, error) {
	return we.Engine.GetTimeline(ctx, runID)
}

// InspectLinearTokens returns the Girard linear capability token ledger reconstructed from runID's event log.
func (we *WorkflowEngine) InspectLinearTokens(ctx context.Context, runID string) ([]workflow.LinearToken, error) {
	return we.Engine.InspectLinearTokens(ctx, runID)
}

// ResolveQuarantinedToken records an authoritative out-of-band reconciliation verdict for a quarantined token and replays runID.
func (we *WorkflowEngine) ResolveQuarantinedToken(ctx context.Context, runID, tokenID string, resolution workflow.QuarantineResolution, details map[string]any) (workflow.WorkflowRun, error) {
	return we.Engine.ResolveQuarantinedToken(ctx, runID, tokenID, resolution, details)
}

func (app *App) resolveWorkflowRequestContext(r *http.Request, explicitTenant string) context.Context {
	ctx := r.Context()
	t := strings.TrimSpace(explicitTenant)
	if t == "" {
		t = strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	}
	if t == "" {
		t = strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	}
	if t != "" && store.CurrentTenantID(ctx) == "" {
		ctx = store.WithTenant(ctx, t)
	}
	return ctx
}

func (app *App) handleWorkflowStatsHTTP(w http.ResponseWriter, _ *http.Request) {
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"stats": app.Workflows.Engine.Stats(),
	})
}

func (app *App) handleWorkflowListRunsHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := app.resolveWorkflowRequestContext(r, q.Get("tenant_id"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	runs, err := app.Workflows.Engine.ListRuns(ctx, q.Get("workflow_name"), q.Get("status"), limit)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(runs), "runs": runs})
}

func (app *App) handleWorkflowGetRunHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := app.resolveWorkflowRequestContext(r, q.Get("tenant_id"))
	run, ok, err := app.Workflows.Engine.GetRun(ctx, q.Get("run_id"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrCrossTenantAccess) {
			status = http.StatusForbidden
		}
		_ = rawhttp.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !ok {
		_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "workflow run not found"})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "run": run})
}

func (app *App) handleWorkflowTimelineHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := app.resolveWorkflowRequestContext(r, q.Get("tenant_id"))
	events, err := app.Workflows.Engine.GetTimeline(ctx, q.Get("run_id"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrCrossTenantAccess) {
			status = http.StatusForbidden
		}
		_ = rawhttp.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(events), "timeline": events})
}

func (app *App) handleWorkflowStartHTTP(w http.ResponseWriter, r *http.Request) {
	var opts workflow.StartOptions
	if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx := app.resolveWorkflowRequestContext(r, opts.TenantID)
	run, err := app.Workflows.Start(ctx, opts)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "run": run})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "run": run})
}

func (app *App) handleWorkflowSignalHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RunID      string         `json:"run_id"`
		TenantID   string         `json:"tenant_id,omitempty"`
		SignalName string         `json:"signal_name"`
		Payload    map[string]any `json:"payload,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx := app.resolveWorkflowRequestContext(r, req.TenantID)
	run, err := app.Workflows.SendSignal(ctx, req.RunID, req.SignalName, req.Payload)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "run": run})
}

func (app *App) handleWorkflowReplayHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RunID    string `json:"run_id"`
		TenantID string `json:"tenant_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx := app.resolveWorkflowRequestContext(r, req.TenantID)
	run, err := app.Workflows.Replay(ctx, req.RunID)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "run": run})
}

func (app *App) handleWorkflowAdvanceTimersHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Now       string `json:"now,omitempty"`
		AdvanceMs int64  `json:"advance_ms,omitempty"`
		TenantID  string `json:"tenant_id,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	now := time.Now().UTC()
	if req.Now != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, req.Now); err == nil {
			now = parsed
		}
	} else if req.AdvanceMs > 0 {
		now = now.Add(time.Duration(req.AdvanceMs) * time.Millisecond)
	}
	ctx := app.resolveWorkflowRequestContext(r, req.TenantID)
	resumed, err := app.Workflows.AdvanceTimers(ctx, now)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "resumed_count": len(resumed), "runs": resumed})
}

func (app *App) handleWorkflowQueryHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RunID     string         `json:"run_id"`
		TenantID  string         `json:"tenant_id,omitempty"`
		QueryType string         `json:"query_type"`
		Args      map[string]any `json:"args,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx := app.resolveWorkflowRequestContext(r, req.TenantID)
	res, err := app.Workflows.Query(ctx, req.RunID, req.QueryType, req.Args)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (app *App) handleWorkflowLinearTokensHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := app.resolveWorkflowRequestContext(r, q.Get("tenant_id"))
	tokens, err := app.Workflows.InspectLinearTokens(ctx, q.Get("run_id"))
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(tokens), "tokens": tokens})
}

func (app *App) handleWorkflowResolveQuarantineHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RunID      string                        `json:"run_id"`
		TenantID   string                        `json:"tenant_id,omitempty"`
		TokenID    string                        `json:"token_id"`
		Resolution workflow.QuarantineResolution `json:"resolution"`
		Details    map[string]any                `json:"details,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx := app.resolveWorkflowRequestContext(r, req.TenantID)
	run, err := app.Workflows.ResolveQuarantinedToken(ctx, req.RunID, req.TokenID, req.Resolution, req.Details)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": err.Error(), "run": run})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "run": run})
}

func (app *App) registerUnifiedWorkflowRoutes(srv *rawunified.Server) {
	if srv == nil || app.Workflows == nil {
		return
	}

	// WebSocket routes
	srv.WS().On("workflow.start", func(c *rawunified.WSContext) error {
		var opts workflow.StartOptions
		if err := c.Bind(&opts); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if opts.TenantID != "" {
			ctx = store.WithTenant(ctx, opts.TenantID)
		}
		run, err := app.Workflows.Start(ctx, opts)
		if err != nil {
			return c.ReplyError(400, "WORKFLOW_START_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "run": run})
	})

	srv.WS().On("workflow.signal", func(c *rawunified.WSContext) error {
		var req struct {
			RunID      string         `json:"run_id"`
			TenantID   string         `json:"tenant_id,omitempty"`
			SignalName string         `json:"signal_name"`
			Payload    map[string]any `json:"payload,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		run, err := app.Workflows.SendSignal(ctx, req.RunID, req.SignalName, req.Payload)
		if err != nil {
			return c.ReplyError(400, "WORKFLOW_SIGNAL_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "run": run})
	})

	srv.WS().On("workflow.replay", func(c *rawunified.WSContext) error {
		var req struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		run, err := app.Workflows.Replay(ctx, req.RunID)
		if err != nil {
			return c.ReplyError(400, "WORKFLOW_REPLAY_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "run": run})
	})

	srv.WS().On("workflow.timeline", func(c *rawunified.WSContext) error {
		var req struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		events, err := app.Workflows.GetTimeline(ctx, req.RunID)
		if err != nil {
			return c.ReplyError(400, "WORKFLOW_TIMELINE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "count": len(events), "timeline": events})
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("WORKFLOW.START", func(c *rawunified.TCPContext) error {
		var opts workflow.StartOptions
		if err := c.Bind(&opts); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if opts.TenantID != "" {
			ctx = store.WithTenant(ctx, opts.TenantID)
		}
		run, err := app.Workflows.Start(ctx, opts)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "run": run})
	})

	srv.TCP().Route("WORKFLOW.SIGNAL", func(c *rawunified.TCPContext) error {
		var req struct {
			RunID      string         `json:"run_id"`
			TenantID   string         `json:"tenant_id,omitempty"`
			SignalName string         `json:"signal_name"`
			Payload    map[string]any `json:"payload,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		run, err := app.Workflows.SendSignal(ctx, req.RunID, req.SignalName, req.Payload)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "run": run})
	})

	srv.TCP().Route("WORKFLOW.REPLAY", func(c *rawunified.TCPContext) error {
		var req struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		run, err := app.Workflows.Replay(ctx, req.RunID)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "run": run})
	})

	srv.TCP().Route("WORKFLOW.TIMELINE", func(c *rawunified.TCPContext) error {
		var req struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		events, err := app.Workflows.GetTimeline(ctx, req.RunID)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "count": len(events), "timeline": events})
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("WORKFLOW.START", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var opts workflow.StartOptions
		if err := c.BindJSON(&opts); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if opts.TenantID != "" {
			ctx = store.WithTenant(ctx, opts.TenantID)
		}
		run, err := app.Workflows.Start(ctx, opts)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "run": run})
	})

	srv.UDP().Route("WORKFLOW.SIGNAL", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			RunID      string         `json:"run_id"`
			TenantID   string         `json:"tenant_id,omitempty"`
			SignalName string         `json:"signal_name"`
			Payload    map[string]any `json:"payload,omitempty"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		run, err := app.Workflows.SendSignal(ctx, req.RunID, req.SignalName, req.Payload)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "run": run})
	})

	srv.UDP().Route("WORKFLOW.TIMELINE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		events, err := app.Workflows.GetTimeline(ctx, req.RunID)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "count": len(events), "timeline": events})
	})
}
