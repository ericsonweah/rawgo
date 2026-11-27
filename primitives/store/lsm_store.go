package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	lsmManifestTableName = "_rawgo_lsm_manifest"
	lsmKVTableName       = "_rawgo_lsm_kv"
)

// LSMManifestRecord persists SSTable metadata in store.DB for durable manifest tracking.
type LSMManifestRecord struct {
	SSTableID  string    `json:"sstable_id"`
	TenantID   string    `json:"tenant_id,omitempty"`
	Level      int       `json:"level"`
	EntryCount int       `json:"entry_count"`
	ByteSize   int64     `json:"byte_size"`
	MinKey     string    `json:"min_key"`
	MaxKey     string    `json:"max_key"`
	MaxSeq     uint64    `json:"max_seq"`
	CreatedAt  time.Time `json:"created_at"`
}

// LSMKVRecord persists a mirrored key-value entry in store.DB with Multi-Tenant RLS.
type LSMKVRecord struct {
	Key       string    `json:"key"`
	TenantID  string    `json:"tenant_id,omitempty"`
	Value     string    `json:"value"`
	SeqNum    uint64    `json:"seq_num"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EnsureLSMTables creates the internal _rawgo_lsm_* tables if they do not exist.
func (db *DB) EnsureLSMTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: lsmManifestTableName,
				Columns: []ColumnDef{
					{Name: "sstable_id", Index: true},
					{Name: "tenant_id", Index: true},
					{Name: "level", Index: true},
				},
			},
			{
				Name: lsmKVTableName,
				Columns: []ColumnDef{
					{Name: "key", Index: true},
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

func resolveLSMTenant(ctx context.Context, explicit string) (string, error) {
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(explicit)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return "", fmt.Errorf("%w: active tenant %q cannot access LSM state for tenant %q", ErrCrossTenantAccess, activeTenant, tenantID)
		}
	}
	return tenantID, nil
}

// SaveLSMManifestEntry persists an SSTable manifest entry in store.DB.
func (db *DB) SaveLSMManifestEntry(ctx context.Context, rec LSMManifestRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveLSMTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureLSMTables(ctx); err != nil {
		return err
	}
	rec.TenantID = tenantID
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	docID := rec.SSTableID
	if tenantID != "" {
		docID = tenantID + "|" + rec.SSTableID
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(lsmManifestTableName, Record{
			"id":          docID,
			"sstable_id":  rec.SSTableID,
			"tenant_id":   rec.TenantID,
			"level":       strconv.Itoa(rec.Level),
			"entry_count": strconv.Itoa(rec.EntryCount),
			"byte_size":   strconv.FormatInt(rec.ByteSize, 10),
			"min_key":     rec.MinKey,
			"max_key":     rec.MaxKey,
			"max_seq":     strconv.FormatUint(rec.MaxSeq, 10),
			"created_at":  rec.CreatedAt.Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListLSMManifestEntries returns all persisted SSTable manifest entries visible to ctx.
func (db *DB) ListLSMManifestEntries(ctx context.Context) ([]LSMManifestRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	var out []LSMManifestRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		recs, err := tx.Find(lsmManifestTableName, func(r Record) bool {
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
			lvl, _ := strconv.Atoi(r.String("level"))
			ec, _ := strconv.Atoi(r.String("entry_count"))
			bs, _ := strconv.ParseInt(r.String("byte_size"), 10, 64)
			ms, _ := strconv.ParseUint(r.String("max_seq"), 10, 64)
			ca, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
			out = append(out, LSMManifestRecord{
				SSTableID:  r.String("sstable_id"),
				TenantID:   r.String("tenant_id"),
				Level:      lvl,
				EntryCount: ec,
				ByteSize:   bs,
				MinKey:     r.String("min_key"),
				MaxKey:     r.String("max_key"),
				MaxSeq:     ms,
				CreatedAt:  ca,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level < out[j].Level
		}
		return out[i].SSTableID < out[j].SSTableID
	})
	return out, nil
}

// PutLSMKeyValue persists a key-value entry in store.DB with Multi-Tenant RLS.
func (db *DB) PutLSMKeyValue(ctx context.Context, rec LSMKVRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveLSMTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureLSMTables(ctx); err != nil {
		return err
	}
	rec.TenantID = tenantID
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}
	docID := rec.Key
	if tenantID != "" {
		docID = tenantID + "|" + rec.Key
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(lsmKVTableName, Record{
			"id":         docID,
			"key":        rec.Key,
			"tenant_id":  rec.TenantID,
			"value":      rec.Value,
			"seq_num":    strconv.FormatUint(rec.SeqNum, 10),
			"updated_at": rec.UpdatedAt.Format(time.RFC3339Nano),
		})
		return err
	})
}

// GetLSMKeyValue retrieves a persisted LSMKVRecord by key with Multi-Tenant RLS enforcement.
func (db *DB) GetLSMKeyValue(ctx context.Context, key string) (LSMKVRecord, bool, error) {
	if db == nil {
		return LSMKVRecord{}, false, ErrClosed
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	docID := key
	if activeTenant != "" {
		docID = activeTenant + "|" + key
	}
	var out LSMKVRecord
	var found bool
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		r, err := tx.Get(lsmKVTableName, docID)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) || errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		recTenant := r.String("tenant_id")
		if activeTenant != "" && !bypassed && recTenant != activeTenant {
			return ErrCrossTenantAccess
		}
		seq, _ := strconv.ParseUint(r.String("seq_num"), 10, 64)
		ua, _ := time.Parse(time.RFC3339Nano, r.String("updated_at"))
		out = LSMKVRecord{
			Key:       r.String("key"),
			TenantID:  recTenant,
			Value:     r.String("value"),
			SeqNum:    seq,
			UpdatedAt: ua,
		}
		found = true
		return nil
	})
	return out, found, err
}
