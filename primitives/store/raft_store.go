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
	raftHardStateTableName = "_rawgo_raft_hard_state"
	raftLogTableName       = "_rawgo_raft_log"
	raftSnapshotsTableName = "_rawgo_raft_snapshots"
	raftLeasesTableName    = "_rawgo_raft_leases"
)

// RaftHardStateRecord persists a Raft node's durable term, vote, and commitIndex in store.DB.
type RaftHardStateRecord struct {
	NodeID      string    `json:"node_id"`
	TenantID    string    `json:"tenant_id,omitempty"`
	Term        uint64    `json:"term"`
	VotedFor    string    `json:"voted_for"`
	CommitIndex uint64    `json:"commit_index"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// RaftLogRecord persists a single replicated Raft log entry in store.DB.
type RaftLogRecord struct {
	ID          string          `json:"id"`
	NodeID      string          `json:"node_id"`
	TenantID    string          `json:"tenant_id,omitempty"`
	Index       uint64          `json:"index"`
	Term        uint64          `json:"term"`
	EntryType   string          `json:"entry_type"`
	Key         string          `json:"key,omitempty"`
	CommandJSON json.RawMessage `json:"command_json,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// RaftSnapshotRecord persists a compacted Raft snapshot in store.DB.
type RaftSnapshotRecord struct {
	ID                string          `json:"id"`
	NodeID            string          `json:"node_id"`
	TenantID          string          `json:"tenant_id,omitempty"`
	LastIncludedIndex uint64          `json:"last_included_index"`
	LastIncludedTerm  uint64          `json:"last_included_term"`
	Peers             []string        `json:"peers,omitempty"`
	StateJSON         json.RawMessage `json:"state_json"`
	CreatedAt         time.Time       `json:"created_at"`
}

// RaftLeaseRecord persists a Raft-replicated distributed lock/lease with fencing token in store.DB.
type RaftLeaseRecord struct {
	Resource          string            `json:"resource"`
	TenantID          string            `json:"tenant_id,omitempty"`
	Owner             string            `json:"owner"`
	FencingToken      uint64            `json:"fencing_token"`
	AcquiredTerm      uint64            `json:"acquired_term"`
	ExpiresAtUnixNano int64             `json:"expires_at_unix_nano"`
	Metadata          map[string]string `json:"metadata,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// EnsureRaftTables creates the internal _rawgo_raft_* tables if they do not exist.
func (db *DB) EnsureRaftTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: raftHardStateTableName,
				Columns: []ColumnDef{
					{Name: "node_id", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
			{
				Name: raftLogTableName,
				Columns: []ColumnDef{
					{Name: "node_id", Index: true},
					{Name: "tenant_id", Index: true},
					{Name: "index", Index: true},
				},
			},
			{
				Name: raftSnapshotsTableName,
				Columns: []ColumnDef{
					{Name: "node_id", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
			{
				Name: raftLeasesTableName,
				Columns: []ColumnDef{
					{Name: "resource", Index: true},
					{Name: "tenant_id", Index: true},
					{Name: "owner", Index: true},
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

func resolveRaftTenant(ctx context.Context, explicit string) (string, error) {
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(explicit)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return "", fmt.Errorf("%w: raft tenant %q does not match context tenant %q", ErrCrossTenantAccess, tenantID, activeTenant)
		}
	}
	return tenantID, nil
}

// SaveRaftHardState durably upserts a RaftHardStateRecord in store.DB, enforcing Multi-Tenant RLS.
func (db *DB) SaveRaftHardState(ctx context.Context, rec RaftHardStateRecord) error {
	if db == nil {
		return ErrClosed
	}
	nodeID := strings.TrimSpace(rec.NodeID)
	if nodeID == "" {
		return ErrSchemaViolation
	}
	tenantID, err := resolveRaftTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureRaftTables(ctx); err != nil {
		return err
	}
	pk := nodeID
	if tenantID != "" {
		pk = tenantID + "|" + nodeID
	}
	now := time.Now().UTC()
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(raftHardStateTableName, Record{
			"id":           pk,
			"node_id":      nodeID,
			"tenant_id":    tenantID,
			"term":         rec.Term,
			"voted_for":    rec.VotedFor,
			"commit_index": rec.CommitIndex,
			"updated_at":   now.Format(time.RFC3339Nano),
		})
		return err
	})
}

// LoadRaftHardState loads a RaftHardStateRecord for nodeID, enforcing Multi-Tenant RLS.
func (db *DB) LoadRaftHardState(ctx context.Context, nodeID string) (RaftHardStateRecord, bool, error) {
	if db == nil {
		return RaftHardStateRecord{}, false, ErrClosed
	}
	cleanNode := strings.TrimSpace(nodeID)
	if cleanNode == "" {
		return RaftHardStateRecord{}, false, nil
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	pk := cleanNode
	if activeTenant != "" {
		pk = activeTenant + "|" + cleanNode
	}

	var out RaftHardStateRecord
	var found bool
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		raw, err := tx.Get(raftHardStateTableName, pk)
		if err != nil {
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		recTenant := strings.TrimSpace(raw.String("tenant_id"))
		if activeTenant != "" && !bypassed && recTenant != activeTenant {
			return ErrCrossTenantAccess
		}
		out = RaftHardStateRecord{
			NodeID:      raw.String("node_id"),
			TenantID:    recTenant,
			Term:        recordUint64(raw, "term"),
			VotedFor:    raw.String("voted_for"),
			CommitIndex: recordUint64(raw, "commit_index"),
		}
		if ts, err := time.Parse(time.RFC3339Nano, raw.String("updated_at")); err == nil {
			out.UpdatedAt = ts
		}
		found = true
		return nil
	})
	return out, found, err
}

// AppendRaftLogEntry durably stores a RaftLogRecord in store.DB, enforcing Multi-Tenant RLS.
func (db *DB) AppendRaftLogEntry(ctx context.Context, rec RaftLogRecord) error {
	if db == nil {
		return ErrClosed
	}
	nodeID := strings.TrimSpace(rec.NodeID)
	if nodeID == "" || rec.Index == 0 {
		return ErrSchemaViolation
	}
	tenantID, err := resolveRaftTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureRaftTables(ctx); err != nil {
		return err
	}
	pk := fmt.Sprintf("%s|%s|%020d", tenantID, nodeID, rec.Index)
	now := time.Now().UTC()
	if !rec.CreatedAt.IsZero() {
		now = rec.CreatedAt.UTC()
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(raftLogTableName, Record{
			"id":           pk,
			"node_id":      nodeID,
			"tenant_id":    tenantID,
			"index":        rec.Index,
			"term":         rec.Term,
			"entry_type":   rec.EntryType,
			"key":          rec.Key,
			"command_json": string(rec.CommandJSON),
			"created_at":   now.Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListRaftLogEntries returns all persisted RaftLogRecords for nodeID sorted by ascending Index.
func (db *DB) ListRaftLogEntries(ctx context.Context, nodeID string, minIndex uint64) ([]RaftLogRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	cleanNode := strings.TrimSpace(nodeID)
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)

	var out []RaftLogRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(raftLogTableName, func(r Record) bool {
			if activeTenant != "" && !bypassed && strings.TrimSpace(r.String("tenant_id")) != activeTenant {
				return false
			}
			if cleanNode != "" && r.String("node_id") != cleanNode {
				return false
			}
			idx := recordUint64(r, "index")
			return idx >= minIndex
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range rows {
			rec := RaftLogRecord{
				ID:          r.String("id"),
				NodeID:      r.String("node_id"),
				TenantID:    r.String("tenant_id"),
				Index:       recordUint64(r, "index"),
				Term:        recordUint64(r, "term"),
				EntryType:   r.String("entry_type"),
				Key:         r.String("key"),
				CommandJSON: json.RawMessage(r.String("command_json")),
			}
			if ts, err := time.Parse(time.RFC3339Nano, r.String("created_at")); err == nil {
				rec.CreatedAt = ts
			}
			out = append(out, rec)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

// SaveRaftSnapshot durably upserts the latest compacted RaftSnapshotRecord for nodeID and compacts older log rows.
func (db *DB) SaveRaftSnapshot(ctx context.Context, rec RaftSnapshotRecord) error {
	if db == nil {
		return ErrClosed
	}
	nodeID := strings.TrimSpace(rec.NodeID)
	if nodeID == "" {
		return ErrSchemaViolation
	}
	tenantID, err := resolveRaftTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureRaftTables(ctx); err != nil {
		return err
	}
	pk := nodeID
	if tenantID != "" {
		pk = tenantID + "|" + nodeID
	}
	peersJSON, _ := json.Marshal(rec.Peers)
	now := time.Now().UTC()
	return db.WithTx(ctx, func(tx *Tx) error {
		if _, err := tx.Upsert(raftSnapshotsTableName, Record{
			"id":                  pk,
			"node_id":             nodeID,
			"tenant_id":           tenantID,
			"last_included_index": rec.LastIncludedIndex,
			"last_included_term":  rec.LastIncludedTerm,
			"peers_json":          string(peersJSON),
			"state_json":          string(rec.StateJSON),
			"created_at":          now.Format(time.RFC3339Nano),
		}); err != nil {
			return err
		}
		// Compact log entries <= LastIncludedIndex for this node and tenant
		rows, err := tx.Find(raftLogTableName, func(r Record) bool {
			if strings.TrimSpace(r.String("tenant_id")) != tenantID {
				return false
			}
			if r.String("node_id") != nodeID {
				return false
			}
			return recordUint64(r, "index") <= rec.LastIncludedIndex
		}, nil, 0)
		if err == nil {
			for _, r := range rows {
				_ = tx.Delete(raftLogTableName, r.String("id"))
			}
		}
		return nil
	})
}

// LoadRaftSnapshot loads the latest compacted RaftSnapshotRecord for nodeID.
func (db *DB) LoadRaftSnapshot(ctx context.Context, nodeID string) (RaftSnapshotRecord, bool, error) {
	if db == nil {
		return RaftSnapshotRecord{}, false, ErrClosed
	}
	cleanNode := strings.TrimSpace(nodeID)
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	pk := cleanNode
	if activeTenant != "" {
		pk = activeTenant + "|" + cleanNode
	}

	var out RaftSnapshotRecord
	var found bool
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		raw, err := tx.Get(raftSnapshotsTableName, pk)
		if err != nil {
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		recTenant := strings.TrimSpace(raw.String("tenant_id"))
		if activeTenant != "" && !bypassed && recTenant != activeTenant {
			return ErrCrossTenantAccess
		}
		var peers []string
		_ = json.Unmarshal([]byte(raw.String("peers_json")), &peers)
		out = RaftSnapshotRecord{
			ID:                raw.String("id"),
			NodeID:            raw.String("node_id"),
			TenantID:          recTenant,
			LastIncludedIndex: recordUint64(raw, "last_included_index"),
			LastIncludedTerm:  recordUint64(raw, "last_included_term"),
			Peers:             peers,
			StateJSON:         json.RawMessage(raw.String("state_json")),
		}
		found = true
		return nil
	})
	return out, found, err
}

// SaveRaftLease durably upserts a RaftLeaseRecord in store.DB, enforcing Multi-Tenant RLS.
func (db *DB) SaveRaftLease(ctx context.Context, rec RaftLeaseRecord) error {
	if db == nil {
		return ErrClosed
	}
	res := strings.TrimSpace(rec.Resource)
	if res == "" {
		return ErrSchemaViolation
	}
	tenantID, err := resolveRaftTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureRaftTables(ctx); err != nil {
		return err
	}
	pk := res
	if tenantID != "" {
		pk = tenantID + "|" + res
	}
	metaJSON, _ := json.Marshal(rec.Metadata)
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(raftLeasesTableName, Record{
			"id":                   pk,
			"resource":             res,
			"tenant_id":            tenantID,
			"owner":                rec.Owner,
			"fencing_token":        rec.FencingToken,
			"acquired_term":        rec.AcquiredTerm,
			"expires_at_unix_nano": rec.ExpiresAtUnixNano,
			"metadata_json":        string(metaJSON),
			"updated_at":           time.Now().UTC().Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListRaftLeases lists all durable RaftLeaseRecords visible to the current tenant context.
func (db *DB) ListRaftLeases(ctx context.Context) ([]RaftLeaseRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	var out []RaftLeaseRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(raftLeasesTableName, func(r Record) bool {
			if activeTenant != "" && !bypassed && strings.TrimSpace(r.String("tenant_id")) != activeTenant {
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
			var meta map[string]string
			_ = json.Unmarshal([]byte(r.String("metadata_json")), &meta)
			out = append(out, RaftLeaseRecord{
				Resource:          r.String("resource"),
				TenantID:          r.String("tenant_id"),
				Owner:             r.String("owner"),
				FencingToken:      recordUint64(r, "fencing_token"),
				AcquiredTerm:      recordUint64(r, "acquired_term"),
				ExpiresAtUnixNano: recordInt64(r, "expires_at_unix_nano"),
				Metadata:          meta,
			})
		}
		return nil
	})
	return out, err
}

func recordUint64(r Record, key string) uint64 {
	v, ok := r[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case uint64:
		return n
	case int64:
		if n > 0 {
			return uint64(n)
		}
	case int:
		if n > 0 {
			return uint64(n)
		}
	case float64:
		if n > 0 {
			return uint64(n)
		}
	case string:
		u, _ := strconv.ParseUint(strings.TrimSpace(n), 10, 64)
		return u
	}
	return 0
}

func recordInt64(r Record, key string) int64 {
	v, ok := r[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case uint64:
		return int64(n)
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i
	}
	return 0
}
