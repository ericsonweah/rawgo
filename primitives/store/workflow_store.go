package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	workflowRunsTableName    = "_rawgo_workflow_runs"
	workflowEventsTableName  = "_rawgo_workflow_events"
	workflowSignalsTableName = "_rawgo_workflow_signals"
	workflowTimersTableName  = "_rawgo_workflow_timers"
)

// WorkflowRunRecord persists a durable workflow run in store.DB.
type WorkflowRunRecord struct {
	RunID         string          `json:"run_id"`
	WorkflowName  string          `json:"workflow_name"`
	TenantID      string          `json:"tenant_id,omitempty"`
	ParentRunID   string          `json:"parent_run_id,omitempty"`
	Status        string          `json:"status"`
	HistoryLength int             `json:"history_length"`
	ReplayCount   int             `json:"replay_count"`
	ReplayHits    int             `json:"replay_hits"`
	RunJSON       json.RawMessage `json:"run_json"`
	StartedAt     time.Time       `json:"started_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	CompletedAt   time.Time       `json:"completed_at,omitempty"`
}

// WorkflowEventRecord persists an immutable event-sourced workflow history step in store.DB.
type WorkflowEventRecord struct {
	ID           string          `json:"id"`
	EventID      int64           `json:"event_id"`
	RunID        string          `json:"run_id"`
	WorkflowName string          `json:"workflow_name"`
	TenantID     string          `json:"tenant_id,omitempty"`
	EventType    string          `json:"event_type"`
	StepKey      string          `json:"step_key,omitempty"`
	EventJSON    json.RawMessage `json:"event_json"`
	Timestamp    time.Time       `json:"timestamp"`
}

// WorkflowSignalRecord persists a queued external workflow signal in store.DB.
type WorkflowSignalRecord struct {
	ID         string          `json:"id"`
	RunID      string          `json:"run_id"`
	TenantID   string          `json:"tenant_id,omitempty"`
	SignalName string          `json:"signal_name"`
	Consumed   bool            `json:"consumed"`
	SignalJSON json.RawMessage `json:"signal_json"`
	CreatedAt  time.Time       `json:"created_at"`
}

// WorkflowTimerRecord persists a durable workflow timer in store.DB.
type WorkflowTimerRecord struct {
	TimerID   string          `json:"timer_id"`
	RunID     string          `json:"run_id"`
	TenantID  string          `json:"tenant_id,omitempty"`
	StepKey   string          `json:"step_key"`
	FireAt    time.Time       `json:"fire_at"`
	Fired     bool            `json:"fired"`
	TimerJSON json.RawMessage `json:"timer_json"`
	CreatedAt time.Time       `json:"created_at"`
}

// EnsureWorkflowTables creates the internal _rawgo_workflow_* tables if they do not exist.
func (db *DB) EnsureWorkflowTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: workflowRunsTableName,
				Columns: []ColumnDef{
					{Name: "workflow_name", Index: true},
					{Name: "tenant_id", Index: true},
					{Name: "status", Index: true},
				},
			},
			{
				Name: workflowEventsTableName,
				Columns: []ColumnDef{
					{Name: "run_id", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
			{
				Name: workflowSignalsTableName,
				Columns: []ColumnDef{
					{Name: "run_id", Index: true},
					{Name: "signal_name", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
			{
				Name: workflowTimersTableName,
				Columns: []ColumnDef{
					{Name: "run_id", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
		} {
			if err := tx.CreateTable(spec); err != nil && !errors.Is(err, ErrTableExists) {
				return err
			}
		}
		return nil
	})
}

// SaveWorkflowRun durably upserts a WorkflowRunRecord in store.DB, enforcing Multi-Tenant RLS.
func (db *DB) SaveWorkflowRun(ctx context.Context, rec WorkflowRunRecord) error {
	if db == nil {
		return ErrClosed
	}
	runID := strings.TrimSpace(rec.RunID)
	if runID == "" {
		return ErrSchemaViolation
	}
	if err := db.EnsureWorkflowTables(ctx); err != nil {
		return err
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(rec.TenantID)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return fmt.Errorf("%w: cannot save workflow run for tenant %q under context tenant %q", ErrCrossTenantAccess, tenantID, activeTenant)
		}
	}
	now := time.Now().UTC()
	if rec.StartedAt.IsZero() {
		rec.StartedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if existing, err := tx.Get(workflowRunsTableName, runID); err == nil {
			exTenant := strings.TrimSpace(existing.String("tenant_id"))
			if activeTenant != "" && !bypassed && exTenant != "" && exTenant != activeTenant {
				return ErrCrossTenantAccess
			}
		}
		_, err := tx.Upsert(workflowRunsTableName, Record{
			"id":             runID,
			"run_id":         runID,
			"workflow_name":  rec.WorkflowName,
			"tenant_id":      tenantID,
			"parent_run_id":  rec.ParentRunID,
			"status":         rec.Status,
			"history_length": rec.HistoryLength,
			"replay_count":   rec.ReplayCount,
			"replay_hits":    rec.ReplayHits,
			"run_json":       string(rec.RunJSON),
			"started_at":     rec.StartedAt.UTC().Format(time.RFC3339Nano),
			"updated_at":     rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
}

// LoadWorkflowRun loads a WorkflowRunRecord by runID, enforcing Multi-Tenant RLS.
func (db *DB) LoadWorkflowRun(ctx context.Context, runID string) (WorkflowRunRecord, bool, error) {
	if db == nil {
		return WorkflowRunRecord{}, false, ErrClosed
	}
	cleanID := strings.TrimSpace(runID)
	if cleanID == "" {
		return WorkflowRunRecord{}, false, nil
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out WorkflowRunRecord
	var found bool
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		raw, err := tx.Get(workflowRunsTableName, cleanID)
		if err != nil {
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		recTenant := strings.TrimSpace(raw.String("tenant_id"))
		if activeTenant != "" && !bypassed && recTenant != "" && recTenant != activeTenant {
			return ErrCrossTenantAccess
		}
		out = decodeWorkflowRunRecord(raw)
		found = true
		return nil
	})
	if err != nil {
		return WorkflowRunRecord{}, false, err
	}
	return out, found, nil
}

// ListWorkflowRuns returns WorkflowRunRecords matching workflowName and status, scoped by Multi-Tenant RLS.
func (db *DB) ListWorkflowRuns(ctx context.Context, workflowName, status string, limit int) ([]WorkflowRunRunSummary, error) {
	if db == nil {
		return nil, ErrClosed
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	var out []WorkflowRunRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(workflowRunsTableName, func(r Record) bool {
			if activeTenant != "" && !bypassed {
				if strings.TrimSpace(r.String("tenant_id")) != activeTenant {
					return false
				}
			}
			if workflowName != "" && r.String("workflow_name") != workflowName {
				return false
			}
			if status != "" && r.String("status") != status {
				return false
			}
			return true
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range rows {
			out = append(out, decodeWorkflowRunRecord(r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// WorkflowRunRunSummary is an alias for WorkflowRunRecord.
type WorkflowRunRunSummary = WorkflowRunRecord

func decodeWorkflowRunRecord(r Record) WorkflowRunRecord {
	startedAt, _ := time.Parse(time.RFC3339Nano, r.String("started_at"))
	updatedAt, _ := time.Parse(time.RFC3339Nano, r.String("updated_at"))
	return WorkflowRunRecord{
		RunID:         r.String("run_id"),
		WorkflowName:  r.String("workflow_name"),
		TenantID:      r.String("tenant_id"),
		ParentRunID:   r.String("parent_run_id"),
		Status:        r.String("status"),
		HistoryLength: intFromAny(r["history_length"]),
		ReplayCount:   intFromAny(r["replay_count"]),
		ReplayHits:    intFromAny(r["replay_hits"]),
		RunJSON:       json.RawMessage(r.String("run_json")),
		StartedAt:     startedAt,
		UpdatedAt:     updatedAt,
	}
}

// AppendWorkflowEvent durably appends a WorkflowEventRecord to _rawgo_workflow_events.
func (db *DB) AppendWorkflowEvent(ctx context.Context, rec WorkflowEventRecord) (WorkflowEventRecord, error) {
	if db == nil {
		return WorkflowEventRecord{}, ErrClosed
	}
	if err := db.EnsureWorkflowTables(ctx); err != nil {
		return WorkflowEventRecord{}, err
	}
	runID := strings.TrimSpace(rec.RunID)
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	err := db.WithTx(ctx, func(tx *Tx) error {
		existing, err := tx.Find(workflowEventsTableName, func(r Record) bool {
			return r.String("run_id") == runID
		}, nil, 0)
		if err != nil && !errors.Is(err, ErrTableNotFound) {
			return err
		}
		rec.EventID = int64(len(existing) + 1)
		rec.ID = fmt.Sprintf("%s:%06d", runID, rec.EventID)
		_, err = tx.Upsert(workflowEventsTableName, Record{
			"id":            rec.ID,
			"event_id":      rec.EventID,
			"run_id":        runID,
			"workflow_name": rec.WorkflowName,
			"tenant_id":     rec.TenantID,
			"event_type":    rec.EventType,
			"step_key":      rec.StepKey,
			"event_json":    string(rec.EventJSON),
			"timestamp":     rec.Timestamp.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
	return rec, err
}

// ListWorkflowEvents returns all WorkflowEventRecords for runID ordered by EventID.
func (db *DB) ListWorkflowEvents(ctx context.Context, runID string) ([]WorkflowEventRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	cleanRunID := strings.TrimSpace(runID)
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out []WorkflowEventRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(workflowEventsTableName, func(r Record) bool {
			return r.String("run_id") == cleanRunID
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range rows {
			recTenant := strings.TrimSpace(r.String("tenant_id"))
			if activeTenant != "" && !bypassed && recTenant != "" && recTenant != activeTenant {
				return ErrCrossTenantAccess
			}
			ts, _ := time.Parse(time.RFC3339Nano, r.String("timestamp"))
			out = append(out, WorkflowEventRecord{
				ID:           r.String("id"),
				EventID:      int64(intFromAny(r["event_id"])),
				RunID:        r.String("run_id"),
				WorkflowName: r.String("workflow_name"),
				TenantID:     recTenant,
				EventType:    r.String("event_type"),
				StepKey:      r.String("step_key"),
				EventJSON:    json.RawMessage(r.String("event_json")),
				Timestamp:    ts,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EventID < out[j].EventID })
	return out, nil
}

// SaveWorkflowSignal persists an external signal in _rawgo_workflow_signals.
func (db *DB) SaveWorkflowSignal(ctx context.Context, rec WorkflowSignalRecord) error {
	if db == nil {
		return ErrClosed
	}
	if err := db.EnsureWorkflowTables(ctx); err != nil {
		return err
	}
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("sig_%d", time.Now().UTC().UnixNano())
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(workflowSignalsTableName, Record{
			"id":          rec.ID,
			"run_id":      rec.RunID,
			"tenant_id":   rec.TenantID,
			"signal_name": rec.SignalName,
			"consumed":    rec.Consumed,
			"signal_json": string(rec.SignalJSON),
			"created_at":  rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
}

// ConsumeWorkflowSignal dequeues the oldest unconsumed signal for (runID, signalName).
func (db *DB) ConsumeWorkflowSignal(ctx context.Context, runID, signalName string) (WorkflowSignalRecord, bool, error) {
	if db == nil {
		return WorkflowSignalRecord{}, false, ErrClosed
	}
	cleanRunID := strings.TrimSpace(runID)
	cleanSig := strings.TrimSpace(signalName)

	// First check with a read tx if any unconsumed signal exists
	var candidateID string
	_ = db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(workflowSignalsTableName, func(r Record) bool {
			consumed, _ := r["consumed"].(bool)
			return !consumed && r.String("run_id") == cleanRunID && r.String("signal_name") == cleanSig
		}, nil, 0)
		if err != nil || len(rows) == 0 {
			return nil
		}
		candidateID = rows[0].String("id")
		return nil
	})
	if candidateID == "" {
		return WorkflowSignalRecord{}, false, nil
	}

	var out WorkflowSignalRecord
	var found bool
	err := db.WithTx(ctx, func(tx *Tx) error {
		r, err := tx.Get(workflowSignalsTableName, candidateID)
		if err != nil {
			return nil
		}
		if consumed, _ := r["consumed"].(bool); consumed {
			return nil
		}
		r["id"] = candidateID
		r["consumed"] = true
		if _, err := tx.Upsert(workflowSignalsTableName, r); err != nil {
			return err
		}
		ts, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
		out = WorkflowSignalRecord{
			ID:         r.String("id"),
			RunID:      r.String("run_id"),
			TenantID:   r.String("tenant_id"),
			SignalName: r.String("signal_name"),
			Consumed:   true,
			SignalJSON: json.RawMessage(r.String("signal_json")),
			CreatedAt:  ts,
		}
		found = true
		return nil
	})
	return out, found, err
}

// SaveWorkflowTimer persists a durable workflow timer in _rawgo_workflow_timers.
func (db *DB) SaveWorkflowTimer(ctx context.Context, rec WorkflowTimerRecord) error {
	if db == nil {
		return ErrClosed
	}
	if err := db.EnsureWorkflowTables(ctx); err != nil {
		return err
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(workflowTimersTableName, Record{
			"id":         rec.TimerID,
			"timer_id":   rec.TimerID,
			"run_id":     rec.RunID,
			"tenant_id":  rec.TenantID,
			"step_key":   rec.StepKey,
			"fire_at":    rec.FireAt.UTC().Format(time.RFC3339Nano),
			"fired":      rec.Fired,
			"timer_json": string(rec.TimerJSON),
			"created_at": rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListDueWorkflowTimers returns all unfired workflow timers with FireAt <= now.
func (db *DB) ListDueWorkflowTimers(ctx context.Context, now time.Time) ([]WorkflowTimerRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	var out []WorkflowTimerRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(workflowTimersTableName, func(r Record) bool {
			fired, _ := r["fired"].(bool)
			if fired {
				return false
			}
			fireAt, err := time.Parse(time.RFC3339Nano, r.String("fire_at"))
			if err != nil {
				return false
			}
			return !fireAt.After(now)
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range rows {
			fireAt, _ := time.Parse(time.RFC3339Nano, r.String("fire_at"))
			createdAt, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
			out = append(out, WorkflowTimerRecord{
				TimerID:   r.String("timer_id"),
				RunID:     r.String("run_id"),
				TenantID:  r.String("tenant_id"),
				StepKey:   r.String("step_key"),
				FireAt:    fireAt,
				Fired:     false,
				TimerJSON: json.RawMessage(r.String("timer_json")),
				CreatedAt: createdAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FireAt.Before(out[j].FireAt) })
	return out, nil
}
