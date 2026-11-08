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
	sagaExecutionsTableName  = "_rawgo_saga_executions"
	sagaIdempotencyTableName = "_rawgo_saga_idempotency"
)

// SagaExecutionRecord persists a durable multi-step saga state machine in store.DB.
type SagaExecutionRecord struct {
	SagaID        string          `json:"saga_id"`
	SagaName      string          `json:"saga_name"`
	TenantID      string          `json:"tenant_id,omitempty"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	Status        string          `json:"status"`
	PivotIndex    int             `json:"pivot_index"`
	PivotPassed   bool            `json:"pivot_passed"`
	CurrentStep   int             `json:"current_step"`
	FailedStep    string          `json:"failed_step,omitempty"`
	Version       int64           `json:"version"`
	ExecutionJSON json.RawMessage `json:"execution_json"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	CompletedAt   time.Time       `json:"completed_at,omitempty"`
}

// SagaIdempotencyRecord persists an idempotent step execution output in store.DB.
type SagaIdempotencyRecord struct {
	IdempotencyKey string          `json:"idempotency_key"`
	SagaID         string          `json:"saga_id"`
	SagaName       string          `json:"saga_name"`
	StepName       string          `json:"step_name"`
	Phase          string          `json:"phase"`
	TenantID       string          `json:"tenant_id,omitempty"`
	OutputJSON     json.RawMessage `json:"output_json,omitempty"`
	RecordedAt     time.Time       `json:"recorded_at"`
}

// EnsureSagaTables ensures the internal _rawgo_saga_executions and _rawgo_saga_idempotency tables exist.
func (db *DB) EnsureSagaTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTable(TableSchema{
			Name: sagaExecutionsTableName,
			Columns: []ColumnDef{
				{Name: "saga_name", Index: true},
				{Name: "tenant_id", Index: true},
				{Name: "status", Index: true},
			},
		}); err != nil && !errors.Is(err, ErrTableExists) {
			return err
		}
		if err := tx.CreateTable(TableSchema{
			Name: sagaIdempotencyTableName,
			Columns: []ColumnDef{
				{Name: "saga_id", Index: true},
				{Name: "tenant_id", Index: true},
			},
		}); err != nil && !errors.Is(err, ErrTableExists) {
			return err
		}
		return nil
	})
}

// SaveSagaExecution durably upserts a SagaExecutionRecord in store.DB, enforcing Multi-Tenant RLS.
func (db *DB) SaveSagaExecution(ctx context.Context, rec SagaExecutionRecord) error {
	if db == nil {
		return ErrClosed
	}
	sagaID := strings.TrimSpace(rec.SagaID)
	if sagaID == "" {
		return ErrSchemaViolation
	}
	if err := db.EnsureSagaTables(ctx); err != nil {
		return err
	}

	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(rec.TenantID)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return fmt.Errorf("%w: cannot save saga execution for tenant %q under context tenant %q", ErrCrossTenantAccess, tenantID, activeTenant)
		}
	}

	now := time.Now().UTC()
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := rec.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	completedStr := ""
	if !rec.CompletedAt.IsZero() {
		completedStr = rec.CompletedAt.UTC().Format(time.RFC3339Nano)
	}

	return db.WithTx(ctx, func(tx *Tx) error {
		existing, err := tx.Get(sagaExecutionsTableName, sagaID)
		if err == nil && existing != nil {
			existingTenant := existing.String("tenant_id")
			if activeTenant != "" && !bypassed && existingTenant != "" && existingTenant != activeTenant {
				return fmt.Errorf("%w: saga execution %q belongs to tenant %q", ErrCrossTenantAccess, sagaID, existingTenant)
			}
		}
		_, err = tx.Upsert(sagaExecutionsTableName, Record{
			"id":             sagaID,
			"saga_name":      strings.TrimSpace(rec.SagaName),
			"tenant_id":      tenantID,
			"correlation_id": strings.TrimSpace(rec.CorrelationID),
			"status":         strings.TrimSpace(rec.Status),
			"pivot_index":    strconv.Itoa(rec.PivotIndex),
			"pivot_passed":   strconv.FormatBool(rec.PivotPassed),
			"current_step":   strconv.Itoa(rec.CurrentStep),
			"failed_step":    strings.TrimSpace(rec.FailedStep),
			"version":        strconv.FormatInt(rec.Version, 10),
			"execution_json": string(rec.ExecutionJSON),
			"created_at":     createdAt.UTC().Format(time.RFC3339Nano),
			"updated_at":     updatedAt.UTC().Format(time.RFC3339Nano),
			"completed_at":   completedStr,
		})
		return err
	})
}

// LoadSagaExecution loads a durable SagaExecutionRecord by sagaID, enforcing Multi-Tenant RLS.
func (db *DB) LoadSagaExecution(ctx context.Context, sagaID string) (*SagaExecutionRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	sagaID = strings.TrimSpace(sagaID)
	if sagaID == "" {
		return nil, ErrNotFound
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out *SagaExecutionRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rec, err := tx.Get(sagaExecutionsTableName, sagaID)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return ErrNotFound
			}
			return err
		}
		recTenant := rec.String("tenant_id")
		if activeTenant != "" && !bypassed && recTenant != "" && recTenant != activeTenant {
			return fmt.Errorf("%w: saga execution %q belongs to another tenant", ErrCrossTenantAccess, sagaID)
		}
		parsed := decodeSagaExecutionRecord(rec)
		out = &parsed
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListSagaExecutions lists durable SagaExecutionRecords matching sagaName and status, scoped to the active tenant if RLS is active.
func (db *DB) ListSagaExecutions(ctx context.Context, sagaName, status string, limit int) ([]SagaExecutionRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	sagaName = strings.TrimSpace(sagaName)
	status = strings.TrimSpace(status)
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out []SagaExecutionRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		recs, err := tx.Find(sagaExecutionsTableName, func(r Record) bool {
			if sagaName != "" && r.String("saga_name") != sagaName {
				return false
			}
			if status != "" && r.String("status") != status {
				return false
			}
			if activeTenant != "" && !bypassed && r.String("tenant_id") != activeTenant {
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
		for _, r := range recs {
			out = append(out, decodeSagaExecutionRecord(r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].SagaID < out[j].SagaID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SaveSagaStepIdempotency durably records a completed saga step's idempotency key and output.
func (db *DB) SaveSagaStepIdempotency(ctx context.Context, rec SagaIdempotencyRecord) error {
	if db == nil {
		return ErrClosed
	}
	key := strings.TrimSpace(rec.IdempotencyKey)
	if key == "" {
		return ErrSchemaViolation
	}
	if err := db.EnsureSagaTables(ctx); err != nil {
		return err
	}

	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(rec.TenantID)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return fmt.Errorf("%w: cannot save saga step idempotency for tenant %q under context tenant %q", ErrCrossTenantAccess, tenantID, activeTenant)
		}
	}

	now := rec.RecordedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}

	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(sagaIdempotencyTableName, Record{
			"id":          key,
			"saga_id":     strings.TrimSpace(rec.SagaID),
			"saga_name":   strings.TrimSpace(rec.SagaName),
			"step_name":   strings.TrimSpace(rec.StepName),
			"phase":       strings.TrimSpace(rec.Phase),
			"tenant_id":   tenantID,
			"output_json": string(rec.OutputJSON),
			"recorded_at": now.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
}

// LoadSagaStepIdempotency loads a recorded saga step idempotency entry by key.
func (db *DB) LoadSagaStepIdempotency(ctx context.Context, idempotencyKey string) (*SagaIdempotencyRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		return nil, ErrNotFound
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out *SagaIdempotencyRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rec, err := tx.Get(sagaIdempotencyTableName, key)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return ErrNotFound
			}
			return err
		}
		recTenant := rec.String("tenant_id")
		if activeTenant != "" && !bypassed && recTenant != "" && recTenant != activeTenant {
			return fmt.Errorf("%w: saga step idempotency %q belongs to another tenant", ErrCrossTenantAccess, key)
		}
		parsed := decodeSagaIdempotencyRecord(rec)
		out = &parsed
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func decodeSagaExecutionRecord(r Record) SagaExecutionRecord {
	pivotIdx, _ := strconv.Atoi(r.String("pivot_index"))
	pivotPassed, _ := strconv.ParseBool(r.String("pivot_passed"))
	curStep, _ := strconv.Atoi(r.String("current_step"))
	ver, _ := strconv.ParseInt(r.String("version"), 10, 64)
	createdAt, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
	updatedAt, _ := time.Parse(time.RFC3339Nano, r.String("updated_at"))
	var completedAt time.Time
	if cStr := r.String("completed_at"); cStr != "" {
		completedAt, _ = time.Parse(time.RFC3339Nano, cStr)
	}
	return SagaExecutionRecord{
		SagaID:        r.String("id"),
		SagaName:      r.String("saga_name"),
		TenantID:      r.String("tenant_id"),
		CorrelationID: r.String("correlation_id"),
		Status:        r.String("status"),
		PivotIndex:    pivotIdx,
		PivotPassed:   pivotPassed,
		CurrentStep:   curStep,
		FailedStep:    r.String("failed_step"),
		Version:       ver,
		ExecutionJSON: json.RawMessage(r.String("execution_json")),
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
		CompletedAt:   completedAt,
	}
}

func decodeSagaIdempotencyRecord(r Record) SagaIdempotencyRecord {
	recordedAt, _ := time.Parse(time.RFC3339Nano, r.String("recorded_at"))
	return SagaIdempotencyRecord{
		IdempotencyKey: r.String("id"),
		SagaID:         r.String("saga_id"),
		SagaName:       r.String("saga_name"),
		StepName:       r.String("step_name"),
		Phase:          r.String("phase"),
		TenantID:       r.String("tenant_id"),
		OutputJSON:     json.RawMessage(r.String("output_json")),
		RecordedAt:     recordedAt,
	}
}
