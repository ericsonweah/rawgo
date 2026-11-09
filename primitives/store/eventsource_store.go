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
	eventSourceEventsTable    = "_rawgo_es_events"
	eventSourceSnapshotsTable = "_rawgo_es_snapshots"
)

// EventSourceEventRecord persists an immutable aggregate DomainEvent in store.DB with Multi-Tenant RLS.
type EventSourceEventRecord struct {
	TenantID      string         `json:"tenant_id,omitempty"`
	StreamID      string         `json:"stream_id"`
	Version       int            `json:"version"`
	GlobalSeq     int64          `json:"global_seq"`
	EventType     string         `json:"event_type"`
	SchemaVersion int            `json:"schema_version"`
	Payload       map[string]any `json:"payload"`
	Timestamp     time.Time      `json:"timestamp"`
}

// EventSourceSnapshotRecord persists a materialized aggregate snapshot in store.DB with Multi-Tenant RLS.
type EventSourceSnapshotRecord struct {
	TenantID  string         `json:"tenant_id,omitempty"`
	StreamID  string         `json:"stream_id"`
	Version   int            `json:"version"`
	State     map[string]any `json:"state"`
	CreatedAt time.Time      `json:"created_at"`
}

// EnsureEventSourceTables creates _rawgo_es_events and _rawgo_es_snapshots if they do not exist.
func (db *DB) EnsureEventSourceTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: eventSourceEventsTable,
				Columns: []ColumnDef{
					{Name: "stream_id", Index: true},
					{Name: "tenant_id", Index: true},
					{Name: "event_type", Index: true},
				},
			},
			{
				Name: eventSourceSnapshotsTable,
				Columns: []ColumnDef{
					{Name: "stream_id", Index: true},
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

func resolveESTenant(ctx context.Context, explicit string) (string, error) {
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(explicit)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return "", fmt.Errorf("%w: active tenant %q cannot access event-source state for tenant %q",
				ErrCrossTenantAccess, activeTenant, tenantID)
		}
	}
	return tenantID, nil
}

// SaveEventSourceEvent persists an EventSourceEventRecord in store.DB with Multi-Tenant RLS.
func (db *DB) SaveEventSourceEvent(ctx context.Context, rec EventSourceEventRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveESTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureEventSourceTables(ctx); err != nil {
		return err
	}
	rec.StreamID = strings.TrimSpace(rec.StreamID)
	rec.TenantID = tenantID
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	payloadJSON, _ := json.Marshal(rec.Payload)
	docID := fmt.Sprintf("%s#%08d", rec.StreamID, rec.Version)
	if tenantID != "" {
		docID = tenantID + "|" + docID
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(eventSourceEventsTable, Record{
			"id":             docID,
			"tenant_id":      rec.TenantID,
			"stream_id":      rec.StreamID,
			"version":        strconv.Itoa(rec.Version),
			"global_seq":     strconv.FormatInt(rec.GlobalSeq, 10),
			"event_type":     rec.EventType,
			"schema_version": strconv.Itoa(rec.SchemaVersion),
			"payload_json":   string(payloadJSON),
			"timestamp":      rec.Timestamp.Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListEventSourceEvents lists all persisted EventSourceEventRecords for streamID (or all streams if empty) under the current tenant.
func (db *DB) ListEventSourceEvents(ctx context.Context, streamID string) ([]EventSourceEventRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	tenantID, err := resolveESTenant(ctx, "")
	if err != nil {
		return nil, err
	}
	if err := db.EnsureEventSourceTables(ctx); err != nil {
		return nil, err
	}
	streamID = strings.TrimSpace(streamID)
	var rows []Record
	err = db.WithReadTx(ctx, func(tx *Tx) error {
		var qErr error
		rows, qErr = tx.Find(eventSourceEventsTable, func(r Record) bool {
			if tenantID != "" && r["tenant_id"] != tenantID {
				return false
			}
			if streamID != "" && r["stream_id"] != streamID {
				return false
			}
			return true
		}, nil, 0)
		return qErr
	})
	if err != nil {
		return nil, err
	}
	out := make([]EventSourceEventRecord, 0, len(rows))
	for _, r := range rows {
		ver, _ := strconv.Atoi(fmt.Sprintf("%v", r["version"]))
		gSeq, _ := strconv.ParseInt(fmt.Sprintf("%v", r["global_seq"]), 10, 64)
		sVer, _ := strconv.Atoi(fmt.Sprintf("%v", r["schema_version"]))
		var payload map[string]any
		_ = json.Unmarshal([]byte(fmt.Sprintf("%v", r["payload_json"])), &payload)
		ts, _ := time.Parse(time.RFC3339Nano, fmt.Sprintf("%v", r["timestamp"]))
		out = append(out, EventSourceEventRecord{
			TenantID:      fmt.Sprintf("%v", r["tenant_id"]),
			StreamID:      fmt.Sprintf("%v", r["stream_id"]),
			Version:       ver,
			GlobalSeq:     gSeq,
			EventType:     fmt.Sprintf("%v", r["event_type"]),
			SchemaVersion: sVer,
			Payload:       payload,
			Timestamp:     ts,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StreamID != out[j].StreamID {
			return out[i].StreamID < out[j].StreamID
		}
		return out[i].Version < out[j].Version
	})
	return out, nil
}
