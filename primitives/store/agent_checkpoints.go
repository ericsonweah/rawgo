package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	agentRunsTableName        = "_rawgo_ai_runs"
	agentCheckpointsTableName = "_rawgo_ai_checkpoints"
)

// AgentRunRecord stores the latest checkpointed state of an autonomous AI agent workflow run in store.DB.
type AgentRunRecord struct {
	RunID       string          `json:"run_id"`
	GraphID     string          `json:"graph_id"`
	TenantID    string          `json:"tenant_id,omitempty"`
	Status      string          `json:"status"`
	CurrentNode string          `json:"current_node"`
	Revision    uint64          `json:"revision"`
	StateJSON   json.RawMessage `json:"state_json"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// AgentCheckpointRecord stores a single immutable point-in-time checkpoint revision for an AI agent run.
type AgentCheckpointRecord struct {
	CheckpointID string          `json:"checkpoint_id"`
	RunID        string          `json:"run_id"`
	GraphID      string          `json:"graph_id"`
	TenantID     string          `json:"tenant_id,omitempty"`
	Revision     uint64          `json:"revision"`
	NodeID       string          `json:"node_id"`
	Reason       string          `json:"reason"`
	StateJSON    json.RawMessage `json:"state_json"`
	CreatedAt    time.Time       `json:"created_at"`
}

// EnsureAgentCheckpointTables ensures the internal _rawgo_ai_runs and _rawgo_ai_checkpoints tables exist.
func (db *DB) EnsureAgentCheckpointTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTable(TableSchema{
			Name: agentRunsTableName,
			Columns: []ColumnDef{
				{Name: "graph_id", Index: true},
				{Name: "tenant_id", Index: true},
				{Name: "status", Index: true},
			},
		}); err != nil && !errors.Is(err, ErrTableExists) {
			return err
		}
		if err := tx.CreateTable(TableSchema{
			Name: agentCheckpointsTableName,
			Columns: []ColumnDef{
				{Name: "run_id", Index: true},
				{Name: "graph_id", Index: true},
				{Name: "tenant_id", Index: true},
			},
		}); err != nil && !errors.Is(err, ErrTableExists) {
			return err
		}
		return nil
	})
}

// SaveAgentCheckpoint durably persists both the checkpoint revision and the latest AgentRunRecord in a single ACID transaction.
func (db *DB) SaveAgentCheckpoint(ctx context.Context, cp AgentCheckpointRecord) error {
	if db == nil {
		return ErrClosed
	}
	runID := strings.TrimSpace(cp.RunID)
	if runID == "" {
		return ErrSchemaViolation
	}
	if err := db.EnsureAgentCheckpointTables(ctx); err != nil {
		return err
	}

	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(cp.TenantID)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return fmt.Errorf("%w: cannot save agent checkpoint for tenant %q under context tenant %q", ErrCrossTenantAccess, tenantID, activeTenant)
		}
	}

	now := cp.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cpID := strings.TrimSpace(cp.CheckpointID)
	if cpID == "" {
		cpID = fmt.Sprintf("cp_%s_%d", runID, cp.Revision)
	}

	var statusStr, currentNode string
	var createdAtStr string
	var parsed map[string]any
	if len(cp.StateJSON) > 0 && json.Unmarshal(cp.StateJSON, &parsed) == nil {
		statusStr, _ = parsed["status"].(string)
		currentNode, _ = parsed["current_node"].(string)
		createdAtStr, _ = parsed["created_at"].(string)
		if tenantID == "" {
			tenantID, _ = parsed["tenant_id"].(string)
		}
	}
	if createdAtStr == "" {
		createdAtStr = now.Format(time.RFC3339Nano)
	}

	return db.WithTx(ctx, func(tx *Tx) error {
		existingRun, err := tx.Get(agentRunsTableName, runID)
		if err == nil && existingRun != nil {
			existingTenant := existingRun.String("tenant_id")
			if activeTenant != "" && !bypassed && existingTenant != "" && existingTenant != activeTenant {
				return fmt.Errorf("%w: agent run %q belongs to tenant %q", ErrCrossTenantAccess, runID, existingTenant)
			}
			if prevCreated := existingRun.String("created_at"); prevCreated != "" {
				createdAtStr = prevCreated
			}
		}
		if _, err := tx.Upsert(agentRunsTableName, Record{
			"id":           runID,
			"graph_id":     strings.TrimSpace(cp.GraphID),
			"tenant_id":    tenantID,
			"status":       statusStr,
			"current_node": currentNode,
			"revision":     strconv.FormatUint(cp.Revision, 10),
			"state_json":   string(cp.StateJSON),
			"created_at":   createdAtStr,
			"updated_at":   now.Format(time.RFC3339Nano),
		}); err != nil {
			return err
		}

		_, err = tx.Upsert(agentCheckpointsTableName, Record{
			"id":         cpID,
			"run_id":     runID,
			"graph_id":   strings.TrimSpace(cp.GraphID),
			"tenant_id":  tenantID,
			"revision":   strconv.FormatUint(cp.Revision, 10),
			"node_id":    strings.TrimSpace(cp.NodeID),
			"reason":     strings.TrimSpace(cp.Reason),
			"state_json": string(cp.StateJSON),
			"created_at": now.Format(time.RFC3339Nano),
		})
		return err
	})
}

// LoadLatestAgentRun loads the latest durable AgentRunRecord for runID, enforcing Multi-Tenant RLS if active.
func (db *DB) LoadLatestAgentRun(ctx context.Context, runID string) (*AgentRunRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, ErrNotFound
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out *AgentRunRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rec, err := tx.Get(agentRunsTableName, runID)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return ErrNotFound
			}
			return err
		}
		recTenant := rec.String("tenant_id")
		if activeTenant != "" && !bypassed && recTenant != "" && recTenant != activeTenant {
			return fmt.Errorf("%w: agent run %q belongs to another tenant", ErrCrossTenantAccess, runID)
		}
		parsed := decodeAgentRunRecord(rec)
		out = &parsed
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LoadAgentCheckpoint loads a specific checkpoint revision for runID from store.DB.
func (db *DB) LoadAgentCheckpoint(ctx context.Context, runID string, revision uint64) (*AgentCheckpointRecord, error) {
	checkpoints, err := db.ListAgentCheckpoints(ctx, runID)
	if err != nil {
		return nil, err
	}
	for i := range checkpoints {
		if checkpoints[i].Revision == revision {
			cp := checkpoints[i]
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

// ListAgentCheckpoints returns all durable checkpoints for runID ordered by Revision ascending.
func (db *DB) ListAgentCheckpoints(ctx context.Context, runID string) ([]AgentCheckpointRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	runID = strings.TrimSpace(runID)
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out []AgentCheckpointRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		recs, err := tx.Find(agentCheckpointsTableName, func(r Record) bool {
			return r.String("run_id") == runID
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range recs {
			recTenant := r.String("tenant_id")
			if activeTenant != "" && !bypassed && recTenant != "" && recTenant != activeTenant {
				return fmt.Errorf("%w: agent checkpoint for run %q belongs to another tenant", ErrCrossTenantAccess, runID)
			}
			out = append(out, decodeAgentCheckpointRecord(r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Revision < out[j].Revision
	})
	return out, nil
}

// ListAgentRuns returns all persisted AgentRunRecords matching graphID (or all graphs if graphID == "").
func (db *DB) ListAgentRuns(ctx context.Context, graphID string) ([]AgentRunRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	graphID = strings.TrimSpace(graphID)
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out []AgentRunRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		recs, err := tx.Find(agentRunsTableName, func(r Record) bool {
			if graphID != "" && r.String("graph_id") != graphID {
				return false
			}
			if activeTenant != "" && !bypassed {
				recTenant := r.String("tenant_id")
				if recTenant != "" && recTenant != activeTenant {
					return false
				}
			}
			return true
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range recs {
			out = append(out, decodeAgentRunRecord(r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func decodeAgentRunRecord(r Record) AgentRunRecord {
	rev, _ := strconv.ParseUint(r.String("revision"), 10, 64)
	createdAt, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
	updatedAt, _ := time.Parse(time.RFC3339Nano, r.String("updated_at"))
	return AgentRunRecord{
		RunID:       r.String("id"),
		GraphID:     r.String("graph_id"),
		TenantID:    r.String("tenant_id"),
		Status:      r.String("status"),
		CurrentNode: r.String("current_node"),
		Revision:    rev,
		StateJSON:   json.RawMessage(r.String("state_json")),
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}
}

func decodeAgentCheckpointRecord(r Record) AgentCheckpointRecord {
	rev, _ := strconv.ParseUint(r.String("revision"), 10, 64)
	createdAt, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
	return AgentCheckpointRecord{
		CheckpointID: r.String("id"),
		RunID:        r.String("run_id"),
		GraphID:      r.String("graph_id"),
		TenantID:     r.String("tenant_id"),
		Revision:     rev,
		NodeID:       r.String("node_id"),
		Reason:       r.String("reason"),
		StateJSON:    json.RawMessage(r.String("state_json")),
		CreatedAt:    createdAt,
	}
}
