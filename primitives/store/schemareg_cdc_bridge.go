package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const cdcWALOutboxTable = "_rawgo_cdc_wal_outbox"

var globalCDCLSN atomic.Uint64

// CDCWALEntry represents a versioned transactional change-data-capture entry committed in store.DB.
type CDCWALEntry struct {
	LSN           uint64         `json:"lsn"`
	TxID          string         `json:"tx_id"`
	Committed     bool           `json:"committed"`
	Subject       string         `json:"subject"`
	Operation     string         `json:"operation"`
	Key           string         `json:"key"`
	SchemaVersion int            `json:"schema_version"`
	After         map[string]any `json:"after"`
	CreatedAt     time.Time      `json:"created_at"`
}

// EnsureCDCOutboxTable creates the durable _rawgo_cdc_wal_outbox table in store.DB.
func (db *DB) EnsureCDCOutboxTable(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		err := tx.CreateTable(TableSchema{
			Name: cdcWALOutboxTable,
			Columns: []ColumnDef{
				{Name: "lsn_str", Index: true},
				{Name: "subject", Index: true},
			},
		})
		if err != nil && !errors.Is(err, ErrTableExists) {
			return err
		}
		return nil
	})
}

// AppendCDCOutboxChange appends a versioned CDC outbox entry inside an active ACID store.Tx.
// If the enclosing transaction rolls back, the CDC entry is never committed to the table.
func (tx *Tx) AppendCDCOutboxChange(txID, subject, operation, key string, schemaVersion int, after map[string]any) (CDCWALEntry, error) {
	if tx == nil {
		return CDCWALEntry{}, ErrClosed
	}
	if err := tx.CreateTable(TableSchema{
		Name: cdcWALOutboxTable,
		Columns: []ColumnDef{
			{Name: "lsn_str", Index: true},
			{Name: "subject", Index: true},
		},
	}); err != nil && !errors.Is(err, ErrTableExists) {
		return CDCWALEntry{}, err
	}

	lsn := globalCDCLSN.Add(1)
	if schemaVersion <= 0 {
		schemaVersion = 1
	}
	rawAfter, err := json.Marshal(after)
	if err != nil {
		return CDCWALEntry{}, err
	}
	now := time.Now().UTC()
	docID := fmt.Sprintf("cdc-%012d", lsn)
	if _, err := tx.Upsert(cdcWALOutboxTable, Record{
		"id":             docID,
		"lsn":            lsn,
		"lsn_str":        fmt.Sprintf("%012d", lsn),
		"tx_id":          strings.TrimSpace(txID),
		"subject":        strings.TrimSpace(subject),
		"operation":      strings.TrimSpace(operation),
		"key":            strings.TrimSpace(key),
		"schema_version": schemaVersion,
		"after_json":     string(rawAfter),
		"created_at":     now.Format(time.RFC3339Nano),
	}); err != nil {
		return CDCWALEntry{}, err
	}
	return CDCWALEntry{
		LSN:           lsn,
		TxID:          strings.TrimSpace(txID),
		Committed:     true,
		Subject:       strings.TrimSpace(subject),
		Operation:     strings.TrimSpace(operation),
		Key:           strings.TrimSpace(key),
		SchemaVersion: schemaVersion,
		After:         after,
		CreatedAt:     now,
	}, nil
}

// ReadCDCOutboxSinceLSN tails all committed CDCWALEntry records with LSN > afterLSN in monotonic LSN order.
func (db *DB) ReadCDCOutboxSinceLSN(ctx context.Context, afterLSN uint64) ([]CDCWALEntry, error) {
	if err := db.EnsureCDCOutboxTable(ctx); err != nil {
		return nil, err
	}
	var out []CDCWALEntry
	err := db.WithTx(ctx, func(tx *Tx) error {
		docs, err := tx.Find(cdcWALOutboxTable, nil, nil, 0)
		if err != nil {
			return err
		}
		for _, doc := range docs {
			var lsn uint64
			switch v := doc["lsn"].(type) {
			case uint64:
				lsn = v
			case int64:
				lsn = uint64(v)
			case float64:
				lsn = uint64(v)
			default:
				if s, ok := doc["lsn_str"].(string); ok {
					lsn, _ = strconv.ParseUint(strings.TrimLeft(s, "0"), 10, 64)
				}
			}
			if lsn <= afterLSN {
				continue
			}
			var schemaVer int
			switch v := doc["schema_version"].(type) {
			case int:
				schemaVer = v
			case float64:
				schemaVer = int(v)
			}
			var after map[string]any
			if raw, _ := doc["after_json"].(string); raw != "" {
				_ = json.Unmarshal([]byte(raw), &after)
			}
			txID, _ := doc["tx_id"].(string)
			subject, _ := doc["subject"].(string)
			op, _ := doc["operation"].(string)
			key, _ := doc["key"].(string)
			createdStr, _ := doc["created_at"].(string)
			createdAt, _ := time.Parse(time.RFC3339Nano, createdStr)
			out = append(out, CDCWALEntry{
				LSN:           lsn,
				TxID:          txID,
				Committed:     true,
				Subject:       subject,
				Operation:     op,
				Key:           key,
				SchemaVersion: schemaVer,
				After:         after,
				CreatedAt:     createdAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LSN < out[j].LSN
	})
	return out, nil
}
