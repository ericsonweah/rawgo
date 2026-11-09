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
	streamRecordsTableName = "_rawgo_stream_records"
	streamOffsetsTableName = "_rawgo_stream_offsets"
)

// StreamLogRecord persists a partitioned Pub/Sub commit-log message in store.DB.
type StreamLogRecord struct {
	ID             string            `json:"id"`
	TenantID       string            `json:"tenant_id,omitempty"`
	Topic          string            `json:"topic"`
	Partition      int               `json:"partition"`
	Offset         int64             `json:"offset"`
	Key            string            `json:"key,omitempty"`
	ValueJSON      json.RawMessage   `json:"value_json"`
	Headers        map[string]string `json:"headers,omitempty"`
	ProducerID     string            `json:"producer_id,omitempty"`
	ProducerEpoch  uint64            `json:"producer_epoch,omitempty"`
	SequenceNumber uint64            `json:"sequence_number,omitempty"`
	TransactionID  string            `json:"transaction_id,omitempty"`
	TxStatus       string            `json:"tx_status,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
}

// StreamConsumerOffsetRecord persists a consumer group's committed partition offset in store.DB.
type StreamConsumerOffsetRecord struct {
	GroupID      string    `json:"group_id"`
	TenantID     string    `json:"tenant_id,omitempty"`
	Topic        string    `json:"topic"`
	Partition    int       `json:"partition"`
	NextOffset   int64     `json:"next_offset"`
	GenerationID uint64    `json:"generation_id"`
	MemberID     string    `json:"member_id,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// EnsureStreamTables creates the internal _rawgo_stream_* tables if they do not exist.
func (db *DB) EnsureStreamTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: streamRecordsTableName,
				Columns: []ColumnDef{
					{Name: "topic", Index: true},
					{Name: "partition", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
			{
				Name: streamOffsetsTableName,
				Columns: []ColumnDef{
					{Name: "group_id", Index: true},
					{Name: "topic", Index: true},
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

func resolveStreamTenant(ctx context.Context, explicit string) (string, error) {
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(explicit)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return "", fmt.Errorf("%w: active tenant %q cannot access stream state for tenant %q", ErrCrossTenantAccess, activeTenant, tenantID)
		}
	}
	return tenantID, nil
}

// AppendStreamRecord persists a partitioned stream record in store.DB.
func (db *DB) AppendStreamRecord(ctx context.Context, rec StreamLogRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveStreamTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureStreamTables(ctx); err != nil {
		return err
	}
	rec.TenantID = tenantID
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	docID := fmt.Sprintf("%s|%d|%012d", rec.Topic, rec.Partition, rec.Offset)
	if tenantID != "" {
		docID = tenantID + "|" + docID
	}
	hdrJSON, _ := json.Marshal(rec.Headers)
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(streamRecordsTableName, Record{
			"id":              docID,
			"topic":           rec.Topic,
			"tenant_id":       rec.TenantID,
			"partition":       strconv.Itoa(rec.Partition),
			"offset":          strconv.FormatInt(rec.Offset, 10),
			"key":             rec.Key,
			"value_json":      string(rec.ValueJSON),
			"headers_json":    string(hdrJSON),
			"producer_id":     rec.ProducerID,
			"producer_epoch":  strconv.FormatUint(rec.ProducerEpoch, 10),
			"sequence_number": strconv.FormatUint(rec.SequenceNumber, 10),
			"transaction_id":  rec.TransactionID,
			"tx_status":       rec.TxStatus,
			"created_at":      rec.CreatedAt.Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListStreamRecords returns persisted stream records for (topic, partition) from startOffset.
func (db *DB) ListStreamRecords(ctx context.Context, topic string, partition int, startOffset int64) ([]StreamLogRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	var out []StreamLogRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		recs, err := tx.Find(streamRecordsTableName, func(r Record) bool {
			if r.String("topic") != topic {
				return false
			}
			p, _ := strconv.Atoi(r.String("partition"))
			if p != partition {
				return false
			}
			if activeTenant != "" && !bypassed && r.String("tenant_id") != activeTenant {
				return false
			}
			off, _ := strconv.ParseInt(r.String("offset"), 10, 64)
			return off >= startOffset
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range recs {
			p, _ := strconv.Atoi(r.String("partition"))
			off, _ := strconv.ParseInt(r.String("offset"), 10, 64)
			ep, _ := strconv.ParseUint(r.String("producer_epoch"), 10, 64)
			seq, _ := strconv.ParseUint(r.String("sequence_number"), 10, 64)
			ca, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
			var hdrs map[string]string
			_ = json.Unmarshal([]byte(r.String("headers_json")), &hdrs)
			out = append(out, StreamLogRecord{
				ID:             r.String("id"),
				TenantID:       r.String("tenant_id"),
				Topic:          topic,
				Partition:      p,
				Offset:         off,
				Key:            r.String("key"),
				ValueJSON:      json.RawMessage(r.String("value_json")),
				Headers:        hdrs,
				ProducerID:     r.String("producer_id"),
				ProducerEpoch:  ep,
				SequenceNumber: seq,
				TransactionID:  r.String("transaction_id"),
				TxStatus:       r.String("tx_status"),
				CreatedAt:      ca,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Offset < out[j].Offset
	})
	return out, nil
}

// SaveStreamConsumerOffset persists a consumer group's committed partition offset in store.DB.
func (db *DB) SaveStreamConsumerOffset(ctx context.Context, rec StreamConsumerOffsetRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveStreamTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureStreamTables(ctx); err != nil {
		return err
	}
	rec.TenantID = tenantID
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}
	docID := fmt.Sprintf("%s|%s|%d", rec.GroupID, rec.Topic, rec.Partition)
	if tenantID != "" {
		docID = tenantID + "|" + docID
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(streamOffsetsTableName, Record{
			"id":            docID,
			"group_id":      rec.GroupID,
			"tenant_id":     rec.TenantID,
			"topic":         rec.Topic,
			"partition":     strconv.Itoa(rec.Partition),
			"next_offset":   strconv.FormatInt(rec.NextOffset, 10),
			"generation_id": strconv.FormatUint(rec.GenerationID, 10),
			"member_id":     rec.MemberID,
			"updated_at":    rec.UpdatedAt.Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListStreamConsumerOffsets returns persisted consumer offsets for groupID visible to ctx.
func (db *DB) ListStreamConsumerOffsets(ctx context.Context, groupID string) ([]StreamConsumerOffsetRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	var out []StreamConsumerOffsetRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		recs, err := tx.Find(streamOffsetsTableName, func(r Record) bool {
			if groupID != "" && r.String("group_id") != groupID {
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
			part, _ := strconv.Atoi(r.String("partition"))
			off, _ := strconv.ParseInt(r.String("next_offset"), 10, 64)
			gen, _ := strconv.ParseUint(r.String("generation_id"), 10, 64)
			ua, _ := time.Parse(time.RFC3339Nano, r.String("updated_at"))
			out = append(out, StreamConsumerOffsetRecord{
				GroupID:      r.String("group_id"),
				TenantID:     r.String("tenant_id"),
				Topic:        r.String("topic"),
				Partition:    part,
				NextOffset:   off,
				GenerationID: gen,
				MemberID:     r.String("member_id"),
				UpdatedAt:    ua,
			})
		}
		return nil
	})
	return out, err
}
