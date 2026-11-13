package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

const (
	// QueueJobAgentRun is the durable queue job type for asynchronous agent graph execution.
	QueueJobAgentRun = "ai.agent.run"
	// QueueJobAgentResume is the durable queue job type for resuming a paused agent run after human approval.
	QueueJobAgentResume = "ai.agent.resume"
)

// StoreCheckpointStore implements ai.CheckpointStore backed by store.DB (_rawgo_ai_runs and _rawgo_ai_checkpoints).
type StoreCheckpointStore struct {
	db       *store.DB
	fallback *ai.MemoryCheckpointStore
}

// NewStoreCheckpointStore creates a durable ai.CheckpointStore backed by db.
func NewStoreCheckpointStore(db *store.DB) *StoreCheckpointStore {
	return &StoreCheckpointStore{
		db:       db,
		fallback: ai.NewMemoryCheckpointStore(),
	}
}

func (s *StoreCheckpointStore) SaveCheckpoint(ctx context.Context, cp ai.AgentCheckpoint) error {
	if activeTenant := store.CurrentTenantID(ctx); activeTenant != "" && !store.IsRLSBypassed(ctx) {
		if cp.TenantID == "" {
			cp.TenantID = activeTenant
		}
		if cp.State.TenantID == "" {
			cp.State.TenantID = activeTenant
		}
	}
	_ = s.fallback.SaveCheckpoint(ctx, cp)
	if s.db == nil {
		return nil
	}
	stateBytes, err := json.Marshal(cp.State)
	if err != nil {
		return err
	}
	return s.db.SaveAgentCheckpoint(ctx, store.AgentCheckpointRecord{
		CheckpointID: cp.CheckpointID,
		RunID:        cp.RunID,
		GraphID:      cp.GraphID,
		TenantID:     cp.TenantID,
		Revision:     cp.Revision,
		NodeID:       cp.NodeID,
		Reason:       cp.Reason,
		StateJSON:    stateBytes,
		CreatedAt:    cp.CreatedAt,
	})
}

func (s *StoreCheckpointStore) LoadLatestRunState(ctx context.Context, runID string) (*ai.AgentRunState, error) {
	if s.db != nil {
		rec, err := s.db.LoadLatestAgentRun(ctx, runID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ai.ErrAgentRunNotFound
			}
			return nil, err
		}
		var state ai.AgentRunState
		if err := json.Unmarshal(rec.StateJSON, &state); err != nil {
			return nil, err
		}
		if state.Memory == nil {
			state.Memory = make(map[string]any)
		}
		return &state, nil
	}
	return s.fallback.LoadLatestRunState(ctx, runID)
}

func (s *StoreCheckpointStore) LoadCheckpoint(ctx context.Context, runID string, revision uint64) (*ai.AgentCheckpoint, error) {
	if s.db != nil {
		rec, err := s.db.LoadAgentCheckpoint(ctx, runID, revision)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ai.ErrAgentRunNotFound
			}
			return nil, err
		}
		var state ai.AgentRunState
		if err := json.Unmarshal(rec.StateJSON, &state); err != nil {
			return nil, err
		}
		return &ai.AgentCheckpoint{
			CheckpointID: rec.CheckpointID,
			RunID:        rec.RunID,
			GraphID:      rec.GraphID,
			TenantID:     rec.TenantID,
			Revision:     rec.Revision,
			NodeID:       rec.NodeID,
			Reason:       rec.Reason,
			State:        state,
			CreatedAt:    rec.CreatedAt,
		}, nil
	}
	return s.fallback.LoadCheckpoint(ctx, runID, revision)
}

func (s *StoreCheckpointStore) ListCheckpoints(ctx context.Context, runID string) ([]ai.AgentCheckpoint, error) {
	if s.db != nil {
		recs, err := s.db.ListAgentCheckpoints(ctx, runID)
		if err != nil {
			return nil, err
		}
		out := make([]ai.AgentCheckpoint, 0, len(recs))
		for _, rec := range recs {
			var state ai.AgentRunState
			if err := json.Unmarshal(rec.StateJSON, &state); err != nil {
				continue
			}
			out = append(out, ai.AgentCheckpoint{
				CheckpointID: rec.CheckpointID,
				RunID:        rec.RunID,
				GraphID:      rec.GraphID,
				TenantID:     rec.TenantID,
				Revision:     rec.Revision,
				NodeID:       rec.NodeID,
				Reason:       rec.Reason,
				State:        state,
				CreatedAt:    rec.CreatedAt,
			})
		}
		return out, nil
	}
	return s.fallback.ListCheckpoints(ctx, runID)
}

func (s *StoreCheckpointStore) ListRuns(ctx context.Context, graphID string) ([]ai.AgentRunState, error) {
	if s.db != nil {
		recs, err := s.db.ListAgentRuns(ctx, graphID)
		if err != nil {
			return nil, err
		}
		out := make([]ai.AgentRunState, 0, len(recs))
		for _, rec := range recs {
			var state ai.AgentRunState
			if err := json.Unmarshal(rec.StateJSON, &state); err != nil {
				continue
			}
			out = append(out, state)
		}
		return out, nil
	}
	return s.fallback.ListRuns(ctx, graphID)
}

// AgentWorkflowEngine coordinates stateful AI agent graphs, durable store.DB checkpoints,
// background queue execution, automatic Eloquent/RAG/GraphQL tool binding, and /ws/live trace streaming.
type AgentWorkflowEngine struct {
	app    *App
	Runner *ai.AgentRunner
	Store  *StoreCheckpointStore
}

func (app *App) configureAgentWorkflowIntegration() {
	if app.AI == nil {
		return
	}
	cpStore := NewStoreCheckpointStore(app.DB)
	runner := ai.NewAgentRunner(app.AI, cpStore)
	engine := &AgentWorkflowEngine{
		app:    app,
		Runner: runner,
		Store:  cpStore,
	}
	app.Agents = engine

	// Bridge all real-time AgentTraceEvents onto app.Live (/ws/live)
	runner.Subscribe("", func(ev ai.AgentTraceEvent) {
		if app.Live == nil {
			return
		}
		liveEv := toLiveAgentTraceEvent(ev)
		app.Live.StreamAgentTrace(context.Background(), liveEv)
	})

	if app.Live != nil {
		app.Live.SetAgentBridge(realtime.LiveAgentBridge{
			StartRun: func(ctx context.Context, graphID, runID, prompt string, memory map[string]any, async bool) (map[string]any, error) {
				req := ai.AgentRunRequest{
					RunID:         runID,
					GraphID:       graphID,
					TenantID:      store.CurrentTenantID(ctx),
					Prompt:        prompt,
					InitialMemory: memory,
				}
				if async && app.Queue != nil {
					st, _, err := engine.EnqueueRun(ctx, req)
					if err != nil {
						return nil, err
					}
					return stateToMap(st), nil
				}
				st, err := engine.Run(ctx, req)
				if err != nil && st == nil {
					return nil, err
				}
				return stateToMap(st), err
			},
			SubmitApproval: func(ctx context.Context, runID, approvalID string, approved bool, reviewer, comment string, modifiedArgs json.RawMessage) (map[string]any, error) {
				st, err := engine.SubmitApproval(ctx, ai.ApprovalDecision{
					RunID:             runID,
					ApprovalID:        approvalID,
					Approved:          approved,
					Reviewer:          reviewer,
					Comment:           comment,
					ModifiedArguments: modifiedArgs,
				})
				if st != nil {
					return stateToMap(st), err
				}
				return nil, err
			},
			GetRunState: func(ctx context.Context, runID string) (map[string]any, error) {
				st, err := engine.LoadRunState(ctx, runID)
				if err != nil {
					return nil, err
				}
				return stateToMap(st), nil
			},
		})
	}

	// Register durable queue job handlers on app.Queue
	if app.Queue != nil {
		app.Queue.Register(QueueJobAgentRun, func(jobCtx context.Context, job queue.Job) error {
			var req ai.AgentRunRequest
			if len(job.Data) > 0 {
				if err := json.Unmarshal(job.Data, &req); err != nil {
					return queue.PermanentError(err)
				}
			}
			if tid := strings.TrimSpace(job.Metadata["tenant_id"]); tid != "" {
				jobCtx = store.WithTenant(jobCtx, tid)
				if req.TenantID == "" {
					req.TenantID = tid
				}
			} else if req.TenantID != "" {
				jobCtx = store.WithTenant(jobCtx, req.TenantID)
			}
			_, err := engine.Run(jobCtx, req)
			return err
		})

		app.Queue.Register(QueueJobAgentResume, func(jobCtx context.Context, job queue.Job) error {
			var dec ai.ApprovalDecision
			if len(job.Data) > 0 {
				if err := json.Unmarshal(job.Data, &dec); err != nil {
					return queue.PermanentError(err)
				}
			}
			if tid := strings.TrimSpace(job.Metadata["tenant_id"]); tid != "" {
				jobCtx = store.WithTenant(jobCtx, tid)
			}
			_, err := engine.SubmitApproval(jobCtx, dec)
			if errors.Is(err, ai.ErrAgentApprovalRejected) {
				return nil
			}
			return err
		})
	}

	// Register reusable MVC business operations
	app.RegisterOperation("ai.agent.run", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var req ai.AgentRunRequest
		b, _ := json.Marshal(input)
		_ = json.Unmarshal(b, &req)
		if async, _ := input["async"].(bool); async && a.Queue != nil {
			st, job, err := a.Agents.EnqueueRun(ctx, req)
			if err != nil {
				return nil, err
			}
			return map[string]any{"state": st, "job_id": job.ID}, nil
		}
		return a.Agents.Run(ctx, req)
	})

	app.RegisterOperation("ai.agent.approve", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var dec ai.ApprovalDecision
		b, _ := json.Marshal(input)
		_ = json.Unmarshal(b, &dec)
		return a.Agents.SubmitApproval(ctx, dec)
	})

	if app.Router != nil {
		app.MountAgentRoutes("/_rawgo/ai/agents")
		app.MountAgentRoutes("/api/ai/agents")
	}
}

func toLiveAgentTraceEvent(ev ai.AgentTraceEvent) realtime.LiveAgentTraceEvent {
	out := realtime.LiveAgentTraceEvent{
		Sequence:  ev.Sequence,
		RunID:     ev.RunID,
		GraphID:   ev.GraphID,
		TenantID:  ev.TenantID,
		NodeID:    ev.NodeID,
		Type:      string(ev.Type),
		Delta:     ev.Delta,
		Thought:   ev.Thought,
		Signature: ev.Signature,
		Revision:  ev.Revision,
		Status:    string(ev.Status),
		Error:     ev.Error,
		Timestamp: ev.Timestamp,
	}
	if ev.ToolCall != nil {
		var m map[string]any
		if b, err := json.Marshal(ev.ToolCall); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		out.ToolCall = m
	}
	if ev.ToolResult != nil {
		var m map[string]any
		if b, err := json.Marshal(ev.ToolResult); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		out.ToolResult = m
	}
	if ev.Approval != nil {
		var m map[string]any
		if b, err := json.Marshal(ev.Approval); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		out.Approval = m
	}
	return out
}

func stateToMap(st *ai.AgentRunState) map[string]any {
	if st == nil {
		return nil
	}
	var out map[string]any
	if b, err := json.Marshal(st); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// RegisterGraph registers an *ai.AgentGraph on e.Runner.
func (e *AgentWorkflowEngine) RegisterGraph(g *ai.AgentGraph) {
	if e != nil && e.Runner != nil {
		e.Runner.RegisterGraph(g)
	}
}

// Graph retrieves a registered *ai.AgentGraph by ID.
func (e *AgentWorkflowEngine) Graph(id string) (*ai.AgentGraph, bool) {
	if e == nil || e.Runner == nil {
		return nil, false
	}
	return e.Runner.Graph(id)
}

// GraphIDs returns sorted IDs of all registered AgentGraphs.
func (e *AgentWorkflowEngine) GraphIDs() []string {
	if e == nil || e.Runner == nil {
		return nil
	}
	return e.Runner.GraphIDs()
}

// PrepareRun initializes and durably checkpoints an AgentRunState in store.DB before execution.
func (e *AgentWorkflowEngine) PrepareRun(ctx context.Context, req ai.AgentRunRequest) (*ai.AgentRunState, error) {
	if e == nil || e.Runner == nil {
		return nil, ai.ErrInvalidRequest
	}
	if req.TenantID == "" {
		req.TenantID = store.CurrentTenantID(ctx)
	} else if store.CurrentTenantID(ctx) == "" {
		ctx = store.WithTenant(ctx, req.TenantID)
	}
	return e.Runner.PrepareRun(ctx, req)
}

// Run executes (or resumes) an AgentRunRequest synchronously with durable store.DB checkpoints.
func (e *AgentWorkflowEngine) Run(ctx context.Context, req ai.AgentRunRequest) (*ai.AgentRunState, error) {
	if e == nil || e.Runner == nil {
		return nil, ai.ErrInvalidRequest
	}
	if req.TenantID == "" {
		req.TenantID = store.CurrentTenantID(ctx)
	} else if store.CurrentTenantID(ctx) == "" {
		ctx = store.WithTenant(ctx, req.TenantID)
	}
	return e.Runner.Run(ctx, req)
}

// EnqueueRun prepares an initial durable checkpoint in store.DB and enqueues a background
// "ai.agent.run" job onto app.Queue so callers immediately receive the RunID and can stream traces over /ws/live.
func (e *AgentWorkflowEngine) EnqueueRun(ctx context.Context, req ai.AgentRunRequest) (*ai.AgentRunState, queue.Job, error) {
	if e == nil || e.Runner == nil || e.app == nil || e.app.Queue == nil {
		return nil, queue.Job{}, ai.ErrInvalidRequest
	}
	st, err := e.PrepareRun(ctx, req)
	if err != nil {
		return nil, queue.Job{}, err
	}
	req.RunID = st.RunID
	req.TenantID = st.TenantID
	rawReq, err := json.Marshal(req)
	if err != nil {
		return nil, queue.Job{}, err
	}
	meta := map[string]string{
		"run_id":   st.RunID,
		"graph_id": st.GraphID,
	}
	if st.TenantID != "" {
		meta["tenant_id"] = st.TenantID
	}
	job, err := e.app.Queue.Enqueue(ctx, queue.Job{
		Type:        QueueJobAgentRun,
		Queue:       "ai-agents",
		ResourceKey: "agent-run:" + st.RunID,
		Data:        rawReq,
		Metadata:    meta,
	})
	if err != nil {
		return nil, queue.Job{}, err
	}
	return st, job, nil
}

// SubmitApproval applies a human-in-the-loop ApprovalDecision to a paused AgentRunState and resumes execution.
func (e *AgentWorkflowEngine) SubmitApproval(ctx context.Context, decision ai.ApprovalDecision) (*ai.AgentRunState, error) {
	if e == nil || e.Runner == nil {
		return nil, ai.ErrInvalidRequest
	}
	st, err := e.LoadRunState(ctx, decision.RunID)
	if err != nil {
		return nil, err
	}
	if st.TenantID != "" && store.CurrentTenantID(ctx) == "" {
		ctx = store.WithTenant(ctx, st.TenantID)
	}
	return e.Runner.SubmitApproval(ctx, decision, nil)
}

// EnqueueApproval enqueues a durable "ai.agent.resume" job onto app.Queue to process the approval decision asynchronously.
func (e *AgentWorkflowEngine) EnqueueApproval(ctx context.Context, decision ai.ApprovalDecision) (queue.Job, error) {
	if e == nil || e.app == nil || e.app.Queue == nil {
		return queue.Job{}, ai.ErrInvalidRequest
	}
	st, err := e.LoadRunState(ctx, decision.RunID)
	if err != nil {
		return queue.Job{}, err
	}
	rawDec, err := json.Marshal(decision)
	if err != nil {
		return queue.Job{}, err
	}
	meta := map[string]string{
		"run_id":   st.RunID,
		"graph_id": st.GraphID,
	}
	if st.TenantID != "" {
		meta["tenant_id"] = st.TenantID
	}
	return e.app.Queue.Enqueue(ctx, queue.Job{
		Type:        QueueJobAgentResume,
		Queue:       "ai-agents",
		ResourceKey: "agent-run:" + st.RunID,
		Data:        rawDec,
		Metadata:    meta,
	})
}

// LoadRunState loads the latest durable AgentRunState for runID from store.DB.
func (e *AgentWorkflowEngine) LoadRunState(ctx context.Context, runID string) (*ai.AgentRunState, error) {
	if e == nil || e.Runner == nil {
		return nil, ai.ErrInvalidRequest
	}
	return e.Runner.CheckpointStore().LoadLatestRunState(ctx, runID)
}

// ListCheckpoints returns all durable checkpoints for runID in ascending revision order.
func (e *AgentWorkflowEngine) ListCheckpoints(ctx context.Context, runID string) ([]ai.AgentCheckpoint, error) {
	if e == nil || e.Runner == nil {
		return nil, ai.ErrInvalidRequest
	}
	return e.Runner.CheckpointStore().ListCheckpoints(ctx, runID)
}

// ListRuns returns all persisted AgentRunStates matching graphID.
func (e *AgentWorkflowEngine) ListRuns(ctx context.Context, graphID string) ([]ai.AgentRunState, error) {
	if e == nil || e.Runner == nil {
		return nil, ai.ErrInvalidRequest
	}
	return e.Runner.CheckpointStore().ListRuns(ctx, graphID)
}

// Subscribe subscribes to live AgentTraceEvents for runID (or all runs when runID == "").
func (e *AgentWorkflowEngine) Subscribe(runID string, fn func(ai.AgentTraceEvent)) func() {
	if e == nil || e.Runner == nil {
		return func() {}
	}
	return e.Runner.Subscribe(runID, fn)
}

// ─────────────────────────────────────────────────────────────────────────────
// Automatic Eloquent, Hybrid RAG, GraphQL & Analytics Tool Binding
// ─────────────────────────────────────────────────────────────────────────────

// EloquentAgentToolConfig configures automatic Eloquent ORM tool generation for an AgentGraph.
type EloquentAgentToolConfig struct {
	Prefix                  string
	ReadOnly                bool
	RequireMutationApproval bool
	MutationApprovalReason  string
	RequireDeleteApproval   bool
	DeleteApprovalReason    string
	RejectBehavior          string
}

// EloquentAgentToolOption customizes BindEloquentAgentTools[T].
type EloquentAgentToolOption func(*EloquentAgentToolConfig)

// WithEloquentReadOnlyTools restricts bound Eloquent tools to query and get (omitting create, update, delete).
func WithEloquentReadOnlyTools() EloquentAgentToolOption {
	return func(cfg *EloquentAgentToolConfig) {
		cfg.ReadOnly = true
	}
}

// WithEloquentMutationApprovalGate configures a human-in-the-loop approval gate on create, update, and delete tools.
func WithEloquentMutationApprovalGate(require bool, reason string) EloquentAgentToolOption {
	return func(cfg *EloquentAgentToolConfig) {
		cfg.RequireMutationApproval = require
		cfg.MutationApprovalReason = strings.TrimSpace(reason)
	}
}

// WithEloquentDeleteApprovalGate configures a human-in-the-loop approval gate specifically on the delete tool.
func WithEloquentDeleteApprovalGate(require bool, reason string) EloquentAgentToolOption {
	return func(cfg *EloquentAgentToolConfig) {
		cfg.RequireDeleteApproval = require
		cfg.DeleteApprovalReason = strings.TrimSpace(reason)
	}
}

// WithEloquentToolPrefix overrides the default "eloquent_<table>" tool name prefix.
func WithEloquentToolPrefix(prefix string) EloquentAgentToolOption {
	return func(cfg *EloquentAgentToolConfig) {
		cfg.Prefix = strings.TrimSpace(prefix)
	}
}

type eloquentQueryToolInput struct {
	Where   map[string]any `json:"where,omitempty" ai:"description=Column equality filters"`
	OrderBy string         `json:"order_by,omitempty" ai:"description=Order by column (prefix with - for DESC)"`
	Limit   int            `json:"limit,omitempty" ai:"description=Maximum records to return"`
	With    []string       `json:"with,omitempty" ai:"description=Relations to eager load"`
}

type eloquentGetToolInput struct {
	ID string `json:"id" ai:"description=Primary key ID of the record,required"`
}

type eloquentCreateToolInput struct {
	Attributes map[string]any `json:"attributes" ai:"description=Field values for the new record,required"`
}

type eloquentUpdateToolInput struct {
	ID         string         `json:"id" ai:"description=Primary key ID of the record to update,required"`
	Attributes map[string]any `json:"attributes" ai:"description=Columns and new values to update,required"`
}

// BindEloquentAgentTools automatically binds JSON-Schema-validated Eloquent ORM tools
// (`eloquent_<table>_query`, `eloquent_<table>_get`, `eloquent_<table>_create`, `eloquent_<table>_update`,
// `eloquent_<table>_delete`) for model T onto reg, honoring Multi-Tenant RLS and `db:"hidden"` redaction.
func BindEloquentAgentTools[T any](app *App, reg *ai.ToolRegistry, opts ...EloquentAgentToolOption) error {
	if app == nil || app.DB == nil || reg == nil {
		return ai.ErrInvalidRequest
	}
	tableName := store.TableNameOf[T]()
	if tableName == "" {
		return ai.ErrInvalidRequest
	}
	cfg := EloquentAgentToolConfig{
		Prefix:         "eloquent_" + tableName,
		RejectBehavior: "continue",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	prefix := strings.TrimRight(cfg.Prefix, "_")

	// 1. Query tool
	if err := ai.RegisterTool(reg, prefix+"_query", fmt.Sprintf("Query %s records with optional filters, ordering, and eager-loaded relations", tableName),
		func(ctx context.Context, in eloquentQueryToolInput) (map[string]any, error) {
			q := Model[T](app)
			for col, val := range in.Where {
				q = q.WhereEq(col, val)
			}
			if ord := strings.TrimSpace(in.OrderBy); ord != "" {
				if strings.HasPrefix(ord, "-") {
					q = q.OrderBy(strings.TrimPrefix(ord, "-"), true)
				} else {
					q = q.OrderBy(ord, false)
				}
			}
			limit := in.Limit
			if limit <= 0 || limit > 100 {
				limit = 25
			}
			q = q.Limit(limit)
			if len(in.With) > 0 {
				q = q.With(in.With...)
			}
			items, err := q.Get(ctx)
			if err != nil {
				return nil, err
			}
			rows := SliceToMaps(items)
			return map[string]any{
				"table": tableName,
				"count": len(rows),
				"items": rows,
			}, nil
		}); err != nil {
		return err
	}

	// 2. Get by ID tool
	if err := ai.RegisterTool(reg, prefix+"_get", fmt.Sprintf("Fetch a single %s record by primary key ID", tableName),
		func(ctx context.Context, in eloquentGetToolInput) (map[string]any, error) {
			item, err := Model[T](app).Find(ctx, strings.TrimSpace(in.ID))
			if err != nil {
				return nil, err
			}
			return ToMap(item), nil
		}); err != nil {
		return err
	}

	if cfg.ReadOnly {
		return nil
	}

	// 3. Create tool
	createName := prefix + "_create"
	if err := ai.RegisterTool(reg, createName, fmt.Sprintf("Create a new %s record", tableName),
		func(ctx context.Context, in eloquentCreateToolInput) (map[string]any, error) {
			var entity T
			raw, err := json.Marshal(in.Attributes)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(raw, &entity); err != nil {
				return nil, err
			}
			if err := applyStructMapFields(&entity, in.Attributes); err != nil {
				return nil, err
			}
			if err := Model[T](app).Create(ctx, &entity); err != nil {
				return nil, err
			}
			return ToMap(&entity), nil
		}); err != nil {
		return err
	}
	if cfg.RequireMutationApproval {
		reason := cfg.MutationApprovalReason
		if reason == "" {
			reason = fmt.Sprintf("Creating a record in %s requires human-in-the-loop approval", tableName)
		}
		reg.SetApprovalPolicy(createName, ai.ToolApprovalPolicy{
			RequireApproval: true,
			Reason:          reason,
			RejectBehavior:  cfg.RejectBehavior,
		})
	}

	// 4. Update tool
	updateName := prefix + "_update"
	if err := ai.RegisterTool(reg, updateName, fmt.Sprintf("Update fields on an existing %s record by primary key ID", tableName),
		func(ctx context.Context, in eloquentUpdateToolInput) (map[string]any, error) {
			id := strings.TrimSpace(in.ID)
			existing, err := Model[T](app).Find(ctx, id)
			if err != nil {
				return nil, err
			}
			rawExisting, _ := json.Marshal(existing)
			var merged map[string]any
			_ = json.Unmarshal(rawExisting, &merged)
			if merged == nil {
				merged = make(map[string]any)
			}
			for k, v := range in.Attributes {
				merged[k] = v
			}
			rawMerged, _ := json.Marshal(merged)
			var updatedEntity T
			if err := json.Unmarshal(rawMerged, &updatedEntity); err != nil {
				return nil, err
			}
			if err := applyStructMapFields(&updatedEntity, in.Attributes); err != nil {
				return nil, err
			}
			if err := Model[T](app).Save(ctx, &updatedEntity); err != nil {
				return nil, err
			}
			return ToMap(&updatedEntity), nil
		}); err != nil {
		return err
	}
	if cfg.RequireMutationApproval {
		reason := cfg.MutationApprovalReason
		if reason == "" {
			reason = fmt.Sprintf("Updating a record in %s requires human-in-the-loop approval", tableName)
		}
		reg.SetApprovalPolicy(updateName, ai.ToolApprovalPolicy{
			RequireApproval: true,
			Reason:          reason,
			RejectBehavior:  cfg.RejectBehavior,
		})
	}

	// 5. Delete tool
	deleteName := prefix + "_delete"
	if err := ai.RegisterTool(reg, deleteName, fmt.Sprintf("Delete a %s record by primary key ID", tableName),
		func(ctx context.Context, in eloquentGetToolInput) (map[string]any, error) {
			id := strings.TrimSpace(in.ID)
			if err := Model[T](app).Delete(ctx, id); err != nil {
				return nil, err
			}
			return map[string]any{
				"deleted": true,
				"table":   tableName,
				"id":      id,
			}, nil
		}); err != nil {
		return err
	}
	if cfg.RequireDeleteApproval || cfg.RequireMutationApproval {
		reason := cfg.DeleteApprovalReason
		if reason == "" {
			reason = cfg.MutationApprovalReason
		}
		if reason == "" {
			reason = fmt.Sprintf("Deleting a record from %s requires human-in-the-loop approval", tableName)
		}
		reg.SetApprovalPolicy(deleteName, ai.ToolApprovalPolicy{
			RequireApproval: true,
			Reason:          reason,
			RejectBehavior:  cfg.RejectBehavior,
		})
	}
	return nil
}

func applyStructMapFields(target any, attrs map[string]any) error {
	rv := reflect.ValueOf(target)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return nil
	}
	rv = rv.Elem()
	if rv.Kind() != reflect.Struct {
		return nil
	}
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !f.IsExported() {
			continue
		}
		col := strings.Split(f.Tag.Get("db"), ",")[0]
		jsonName := strings.Split(f.Tag.Get("json"), ",")[0]
		for k, v := range attrs {
			if strings.EqualFold(k, f.Name) || (col != "" && strings.EqualFold(k, col)) || (jsonName != "" && strings.EqualFold(k, jsonName)) {
				fv := rv.Field(i)
				if !fv.CanSet() || v == nil {
					continue
				}
				rawVal, err := json.Marshal(v)
				if err == nil {
					ptr := reflect.New(fv.Type())
					if json.Unmarshal(rawVal, ptr.Interface()) == nil {
						fv.Set(ptr.Elem())
					}
				}
			}
		}
	}
	return nil
}

type ragAgentToolInput struct {
	Query      string            `json:"query" ai:"description=Natural language search query,required"`
	TopK       int               `json:"top_k,omitempty" ai:"description=Maximum citations to retrieve"`
	Synthesize bool              `json:"synthesize,omitempty" ai:"description=Whether to synthesize a grounded answer"`
	Filters    map[string]string `json:"filters,omitempty" ai:"description=Optional metadata filters"`
}

// BindRAGAgentTools binds Hybrid RAG (`rag_hybrid_search`) and full-text BM25F (`search_bm25_query`)
// tools onto reg, automatically honoring Multi-Tenant RLS.
func (app *App) BindRAGAgentTools(reg *ai.ToolRegistry) error {
	if app == nil || reg == nil {
		return ai.ErrInvalidRequest
	}
	if err := ai.RegisterTool(reg, "rag_hybrid_search", "Search the hybrid BM25F full-text and HNSW vector knowledge base with Reciprocal Rank Fusion",
		func(ctx context.Context, in ragAgentToolInput) (HybridRAGResponse, error) {
			topK := in.TopK
			if topK <= 0 {
				topK = 5
			}
			return app.FederatedHybridSearchRAG(ctx, FederatedRAGRequest{
				Query:          in.Query,
				TopK:           topK,
				SkipSynthesis:  !in.Synthesize,
				MetadataFilter: in.Filters,
			})
		}); err != nil {
		return err
	}

	if err := ai.RegisterTool(reg, "search_bm25_query", "Execute a full-text BM25F keyword search over indexed documents",
		func(ctx context.Context, in ragAgentToolInput) (any, error) {
			if app.Search == nil {
				return nil, errors.New("search engine not configured")
			}
			topK := in.TopK
			if topK <= 0 {
				topK = 5
			}
			var sFilters []search.TermFilter
			for k, v := range in.Filters {
				if strings.TrimSpace(v) != "" {
					sFilters = append(sFilters, search.TermFilter{Field: k, Values: []string{v}})
				}
			}
			if tid := store.CurrentTenantID(ctx); tid != "" && !store.IsRLSBypassed(ctx) {
				sFilters = append(sFilters, search.TermFilter{Field: "tenant_id", Values: []string{tid}})
			}
			return app.Search.Search(ctx, search.SearchRequest{
				Query:       in.Query,
				Limit:       topK,
				TermFilters: sFilters,
			})
		}); err != nil {
		return err
	}
	return nil
}

type graphQLAgentToolInput struct {
	Query         string         `json:"query" ai:"description=GraphQL query or mutation document,required"`
	OperationName string         `json:"operation_name,omitempty" ai:"description=Optional GraphQL operation name"`
	Variables     map[string]any `json:"variables,omitempty" ai:"description=Optional GraphQL variables map"`
}

// BindGraphQLAgentTools binds `graphql_query` and (when allowMutations is true) `graphql_mutate`
// tools onto reg against app.GraphQL, honoring Multi-Tenant RLS and optionally gating mutations with human approval.
func (app *App) BindGraphQLAgentTools(reg *ai.ToolRegistry, allowMutations, gateMutations bool) error {
	if app == nil || app.GraphQL == nil || reg == nil {
		return ai.ErrInvalidRequest
	}
	if err := ai.RegisterTool(reg, "graphql_query", "Execute a read-only GraphQL query against the application schema",
		func(ctx context.Context, in graphQLAgentToolInput) (any, error) {
			trimmed := strings.TrimSpace(in.Query)
			if strings.HasPrefix(strings.ToLower(trimmed), "mutation") {
				return nil, errors.New("graphql_query only permits read-only queries; use graphql_mutate for mutations")
			}
			resp := app.GraphQL.Execute(ctx, graphql.Request{
				Query:         in.Query,
				OperationName: in.OperationName,
				Variables:     in.Variables,
			})
			if len(resp.Errors) > 0 {
				return resp, errors.New(resp.Errors[0].Message)
			}
			return resp.Data, nil
		}); err != nil {
		return err
	}

	if allowMutations {
		if err := ai.RegisterTool(reg, "graphql_mutate", "Execute a GraphQL mutation against the application schema",
			func(ctx context.Context, in graphQLAgentToolInput) (any, error) {
				resp := app.GraphQL.Execute(ctx, graphql.Request{
					Query:         in.Query,
					OperationName: in.OperationName,
					Variables:     in.Variables,
				})
				if len(resp.Errors) > 0 {
					return resp, errors.New(resp.Errors[0].Message)
				}
				return resp.Data, nil
			}); err != nil {
			return err
		}
		if gateMutations {
			reg.SetApprovalPolicy("graphql_mutate", ai.ToolApprovalPolicy{
				RequireApproval: true,
				Reason:          "GraphQL mutations require human-in-the-loop approval",
				RejectBehavior:  "continue",
			})
		}
	}
	return nil
}

// BindAnalyticsAgentTools binds `analytics_olap_query` onto reg so AI agents can run vectorized columnar OLAP rollups.
func (app *App) BindAnalyticsAgentTools(reg *ai.ToolRegistry) error {
	if app == nil || app.Analytics == nil || reg == nil {
		return ai.ErrInvalidRequest
	}
	return ai.RegisterTool(reg, "analytics_olap_query", "Execute a vectorized columnar OLAP aggregation, time-series bucket, or window query",
		func(ctx context.Context, req analytics.QueryRequest) (analytics.QueryResult, error) {
			return app.QueryAnalytics(ctx, req)
		})
}

// ─────────────────────────────────────────────────────────────────────────────
// HTTP, SSE & Multiprotocol UnifiedServer Routes
// ─────────────────────────────────────────────────────────────────────────────

type httpAgentRunPayload struct {
	RunID         string         `json:"run_id,omitempty"`
	GraphID       string         `json:"graph_id"`
	TenantID      string         `json:"tenant_id,omitempty"`
	Prompt        string         `json:"prompt"`
	InitialMemory map[string]any `json:"initial_memory,omitempty"`
	Async         bool           `json:"async,omitempty"`
}

func writeAgentJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// MountAgentRoutes mounts autonomous AI agent HTTP endpoints onto app.Router under prefix.
func (app *App) MountAgentRoutes(prefix string) {
	if app == nil || app.Router == nil || app.Agents == nil {
		return
	}
	clean := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if clean == "" {
		clean = "/api/ai/agents"
	}

	app.Router.Get(clean+"/graphs", func(w http.ResponseWriter, r *http.Request) {
		ids := app.Agents.GraphIDs()
		graphs := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			if g, ok := app.Agents.Graph(id); ok {
				graphs = append(graphs, map[string]any{
					"id":          g.ID(),
					"description": g.Description(),
					"nodes":       g.NodeNames(),
					"tools":       g.Tools().Specs(),
				})
			}
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"graphs": graphs,
		})
	})

	app.Router.Post(clean+"/run", func(w http.ResponseWriter, r *http.Request) {
		var payload httpAgentRunPayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&payload); err != nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		ctx := r.Context()
		if payload.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, payload.TenantID)
		}
		req := ai.AgentRunRequest{
			RunID:         payload.RunID,
			GraphID:       payload.GraphID,
			TenantID:      store.CurrentTenantID(ctx),
			Prompt:        payload.Prompt,
			InitialMemory: payload.InitialMemory,
		}
		if payload.Async && app.Queue != nil {
			st, job, err := app.Agents.EnqueueRun(ctx, req)
			if err != nil {
				writeAIJSONError(w, http.StatusBadRequest, err)
				return
			}
			writeAgentJSON(w, http.StatusAccepted, map[string]any{
				"ok":     true,
				"async":  true,
				"job_id": job.ID,
				"state":  st,
			})
			return
		}
		st, err := app.Agents.Run(ctx, req)
		if err != nil && st == nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"ok":    err == nil,
			"state": st,
		})
	})

	app.Router.Post(clean+"/stream", func(w http.ResponseWriter, r *http.Request) {
		var payload httpAgentRunPayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&payload); err != nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeAIJSONError(w, http.StatusInternalServerError, errors.New("streaming unsupported by ResponseWriter"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

		ctx := r.Context()
		if payload.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, payload.TenantID)
		}
		_, _ = app.Agents.Run(ctx, ai.AgentRunRequest{
			RunID:         payload.RunID,
			GraphID:       payload.GraphID,
			TenantID:      store.CurrentTenantID(ctx),
			Prompt:        payload.Prompt,
			InitialMemory: payload.InitialMemory,
			OnTrace: func(ev ai.AgentTraceEvent) {
				b, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(b))
				flusher.Flush()
			},
		})
	})

	app.Router.Post(clean+"/approve", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ai.ApprovalDecision
			Async bool `json:"async,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload); err != nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		ctx := r.Context()
		if payload.Async && app.Queue != nil {
			job, err := app.Agents.EnqueueApproval(ctx, payload.ApprovalDecision)
			if err != nil {
				writeAIJSONError(w, http.StatusBadRequest, err)
				return
			}
			writeAgentJSON(w, http.StatusAccepted, map[string]any{
				"ok":     true,
				"async":  true,
				"job_id": job.ID,
			})
			return
		}
		st, err := app.Agents.SubmitApproval(ctx, payload.ApprovalDecision)
		if err != nil && st == nil {
			status := http.StatusBadRequest
			if errors.Is(err, store.ErrCrossTenantAccess) {
				status = http.StatusForbidden
			} else if errors.Is(err, ai.ErrAgentRunNotFound) {
				status = http.StatusNotFound
			}
			writeAIJSONError(w, status, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"ok":    err == nil,
			"state": st,
		})
	})

	app.Router.Get(clean+"/state", func(w http.ResponseWriter, r *http.Request) {
		runID := strings.TrimSpace(r.URL.Query().Get("run_id"))
		st, err := app.Agents.LoadRunState(r.Context(), runID)
		if err != nil {
			status := http.StatusNotFound
			if errors.Is(err, store.ErrCrossTenantAccess) {
				status = http.StatusForbidden
			}
			writeAIJSONError(w, status, err)
			return
		}
		cps, _ := app.Agents.ListCheckpoints(r.Context(), runID)
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"state":       st,
			"checkpoints": cps,
		})
	})
}

func (app *App) configureAgentUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || app.Agents == nil || srv == nil {
		return
	}

	// WebSocket routes on UnifiedServer (`ai.agent.*`)
	srv.WS().On("ai.agent.run", func(c *rawunified.WSContext) error {
		var payload httpAgentRunPayload
		if err := c.Bind(&payload); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ctx := c.Context()
		if payload.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, payload.TenantID)
		}
		req := ai.AgentRunRequest{
			RunID:         payload.RunID,
			GraphID:       payload.GraphID,
			TenantID:      store.CurrentTenantID(ctx),
			Prompt:        payload.Prompt,
			InitialMemory: payload.InitialMemory,
		}
		if payload.Async && app.Queue != nil {
			st, job, err := app.Agents.EnqueueRun(ctx, req)
			if err != nil {
				return c.ReplyError(400, "AGENT_RUN_FAILED", err.Error())
			}
			return c.Reply(202, map[string]any{"ok": true, "async": true, "job_id": job.ID, "state": st})
		}
		st, err := app.Agents.Run(ctx, req)
		if err != nil && st == nil {
			return c.ReplyError(400, "AGENT_RUN_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": err == nil, "state": st})
	})

	srv.WS().On("ai.agent.approve", func(c *rawunified.WSContext) error {
		var dec ai.ApprovalDecision
		if err := c.Bind(&dec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		st, err := app.Agents.SubmitApproval(c.Context(), dec)
		if err != nil && st == nil {
			return c.ReplyError(400, "AGENT_APPROVAL_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": err == nil, "state": st})
	})

	srv.WS().On("ai.agent.state", func(c *rawunified.WSContext) error {
		var req struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		_ = c.Bind(&req)
		ctx := c.Context()
		if req.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		st, err := app.Agents.LoadRunState(ctx, req.RunID)
		if err != nil {
			return c.ReplyError(404, "AGENT_NOT_FOUND", err.Error())
		}
		cps, _ := app.Agents.ListCheckpoints(ctx, req.RunID)
		return c.Reply(200, map[string]any{"ok": true, "state": st, "checkpoints": cps})
	})

	// TCP Envelope v1 routes (`AI.AGENT.*`)
	srv.TCP().Route("AI.AGENT.RUN", func(c *rawunified.TCPContext) error {
		var payload httpAgentRunPayload
		if err := c.Bind(&payload); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ctx := c.Context()
		if payload.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, payload.TenantID)
		}
		runReq := ai.AgentRunRequest{
			RunID:         payload.RunID,
			GraphID:       payload.GraphID,
			TenantID:      store.CurrentTenantID(ctx),
			Prompt:        payload.Prompt,
			InitialMemory: payload.InitialMemory,
		}
		if payload.Async && app.Queue != nil {
			st, job, err := app.Agents.EnqueueRun(ctx, runReq)
			if err != nil {
				return c.ReplyString(400, err.Error())
			}
			return c.ReplyJSON(202, map[string]any{"ok": true, "async": true, "job_id": job.ID, "state": st})
		}
		st, err := app.Agents.Run(ctx, runReq)
		if err != nil && st == nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": err == nil, "state": st})
	})

	srv.TCP().Route("AI.AGENT.APPROVE", func(c *rawunified.TCPContext) error {
		var dec ai.ApprovalDecision
		if err := c.Bind(&dec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		st, err := app.Agents.SubmitApproval(c.Context(), dec)
		if err != nil && st == nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": err == nil, "state": st})
	})

	srv.TCP().Route("AI.AGENT.STATE", func(c *rawunified.TCPContext) error {
		var body struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		_ = c.Bind(&body)
		ctx := c.Context()
		if body.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, body.TenantID)
		}
		st, err := app.Agents.LoadRunState(ctx, body.RunID)
		if err != nil {
			return c.ReplyString(404, err.Error())
		}
		cps, _ := app.Agents.ListCheckpoints(ctx, body.RunID)
		return c.ReplyJSON(200, map[string]any{"ok": true, "state": st, "checkpoints": cps})
	})

	// UDP Envelope v1 routes (`AI.AGENT.*`)
	srv.UDP().Route("AI.AGENT.RUN", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var payload httpAgentRunPayload
		if err := c.BindJSON(&payload); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ctx := c.Context()
		if payload.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, payload.TenantID)
		}
		st, err := app.Agents.Run(ctx, ai.AgentRunRequest{
			RunID:         payload.RunID,
			GraphID:       payload.GraphID,
			TenantID:      store.CurrentTenantID(ctx),
			Prompt:        payload.Prompt,
			InitialMemory: payload.InitialMemory,
		})
		if err != nil && st == nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"ok":           err == nil,
			"run_id":       st.RunID,
			"status":       st.Status,
			"current_node": st.CurrentNode,
			"revision":     st.Revision,
			"final_output": st.FinalOutput,
		})
	})

	srv.UDP().Route("AI.AGENT.APPROVE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var dec ai.ApprovalDecision
		if err := c.BindJSON(&dec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		st, err := app.Agents.SubmitApproval(c.Context(), dec)
		if err != nil && st == nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"ok":           err == nil,
			"run_id":       st.RunID,
			"status":       st.Status,
			"current_node": st.CurrentNode,
			"revision":     st.Revision,
			"final_output": st.FinalOutput,
		})
	})

	srv.UDP().Route("AI.AGENT.STATE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var body struct {
			RunID    string `json:"run_id"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		_ = c.BindJSON(&body)
		ctx := c.Context()
		if body.TenantID != "" && store.CurrentTenantID(ctx) == "" {
			ctx = store.WithTenant(ctx, body.TenantID)
		}
		st, err := app.Agents.LoadRunState(ctx, body.RunID)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"ok":                true,
			"run_id":            st.RunID,
			"status":            st.Status,
			"current_node":      st.CurrentNode,
			"revision":          st.Revision,
			"final_output":      st.FinalOutput,
			"pending_approvals": len(st.PendingApprovals),
		})
	})

	_ = time.Now
}
