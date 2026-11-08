package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// CDCOutboxTable is the transactional Change Data Capture (CDC) outbox table.
	CDCOutboxTable = "_rawgo_cdc_outbox"
	// WebhookEndpointsTable stores registered webhook delivery endpoints.
	WebhookEndpointsTable = "_rawgo_webhook_endpoints"
	// WebhookDeliveriesTable stores webhook delivery attempts and dead-letter queue (DLQ) records.
	WebhookDeliveriesTable = "_rawgo_webhook_deliveries"
)

// OutboxTopicNamer can be implemented by an Eloquent model struct to customize its CDC outbox topic prefix.
type OutboxTopicNamer interface {
	OutboxTopic() string
}

// CDCOutboxEvent represents a transactional Change Data Capture (CDC) outbox row persisted in `_rawgo_cdc_outbox`.
type CDCOutboxEvent struct {
	ID             string                 `json:"id"`
	Topic          string                 `json:"topic"`
	EventName      string                 `json:"event_name"`
	Table          string                 `json:"table"`
	Stage          string                 `json:"stage"`
	ModelID        string                 `json:"model_id"`
	TenantID       string                 `json:"tenant_id,omitempty"`
	IdempotencyKey string                 `json:"idempotency_key"`
	Model          map[string]any         `json:"model,omitempty"`
	DirtyColumns   []string               `json:"dirty_columns,omitempty"`
	Diff           map[string]DirtyField  `json:"diff,omitempty"`
	Payload        map[string]any         `json:"payload"`
	Status         string                 `json:"status"` // "pending" | "delivered" | "dead_letter"
	Attempts       int                    `json:"attempts"`
	LastError      string                 `json:"last_error,omitempty"`
	DeliveredAt    *time.Time             `json:"delivered_at,omitempty"`
	DeadLetteredAt *time.Time             `json:"dead_lettered_at,omitempty"`
	CreatedAt      time.Time              `json:"created_at"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

// WebhookEndpointRecord represents a persisted webhook subscriber endpoint in `_rawgo_webhook_endpoints`.
type WebhookEndpointRecord struct {
	ID              string            `json:"id"`
	Name            string            `json:"name,omitempty"`
	URL             string            `json:"url"`
	Secret          string            `json:"secret,omitempty"`
	SecondarySecret string            `json:"secondary_secret,omitempty"`
	Patterns        []string          `json:"patterns"`
	TenantID        string            `json:"tenant_id,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Active          bool              `json:"active"`
	MaxAttempts     int               `json:"max_attempts,omitempty"`
	TimeoutMS       int64             `json:"timeout_ms,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// WebhookDeliveryRecord represents a persisted webhook delivery attempt or dead-letter entry in `_rawgo_webhook_deliveries`.
type WebhookDeliveryRecord struct {
	DeliveryID      string          `json:"delivery_id"`
	OutboxID        string          `json:"outbox_id"`
	EndpointID      string          `json:"endpoint_id"`
	EndpointURL     string          `json:"endpoint_url"`
	Topic           string          `json:"topic"`
	EventName       string          `json:"event_name"`
	Table           string          `json:"table,omitempty"`
	ModelID         string          `json:"model_id,omitempty"`
	TenantID        string          `json:"tenant_id,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key"`
	Payload         json.RawMessage `json:"payload"`
	SignatureHeader string          `json:"signature_header"`
	TimestampHeader string          `json:"timestamp_header"`
	Status          string          `json:"status"` // "delivered" | "dead_letter"
	Attempts        int             `json:"attempts"`
	MaxAttempts     int             `json:"max_attempts"`
	LastStatusCode  int             `json:"last_status_code,omitempty"`
	LastError       string          `json:"last_error,omitempty"`
	ResponseBody    string          `json:"response_body,omitempty"`
	BreakerState    string          `json:"breaker_state,omitempty"`
	DurationMS      float64         `json:"duration_ms"`
	DeliveredAt     *time.Time      `json:"delivered_at,omitempty"`
	DeadLetteredAt  *time.Time      `json:"dead_lettered_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// OutboxTableConfig configures transactional CDC outbox capture for a table.
type OutboxTableConfig struct {
	Table       string
	TopicPrefix string
	Stages      map[string]bool
}

// OutboxOption customizes OutboxTableConfig.
type OutboxOption func(*OutboxTableConfig)

// WithOutboxTopic sets a custom topic prefix for outbox events emitted from the table (e.g. "billing.invoices").
func WithOutboxTopic(topicPrefix string) OutboxOption {
	return func(cfg *OutboxTableConfig) {
		cfg.TopicPrefix = strings.TrimSpace(topicPrefix)
	}
}

// WithOutboxStages restricts which lifecycle stages ("created", "updated", "deleted", "restored", "force_deleted")
// are captured into the transactional outbox. By default all post-mutation stages are captured.
func WithOutboxStages(stages ...string) OutboxOption {
	return func(cfg *OutboxTableConfig) {
		if cfg.Stages == nil {
			cfg.Stages = make(map[string]bool)
		}
		for _, s := range stages {
			clean := strings.ToLower(strings.TrimSpace(s))
			if clean != "" {
				cfg.Stages[clean] = true
			}
		}
	}
}

// OutboxHub coordinates transactional outbox table configuration and AfterCommit subscribers on a DB.
type OutboxHub struct {
	db      *DB
	mu      sync.RWMutex
	tables  map[string]OutboxTableConfig
	subs    map[int64]func(context.Context, CDCOutboxEvent)
	nextSub atomic.Int64
	seq     atomic.Uint64
}

// NewOutboxHub creates an OutboxHub bound to db.
func NewOutboxHub(db *DB) *OutboxHub {
	return &OutboxHub{
		db:     db,
		tables: make(map[string]OutboxTableConfig),
		subs:   make(map[int64]func(context.Context, CDCOutboxEvent)),
	}
}

// Outbox returns the transactional CDC OutboxHub for db.
func (db *DB) Outbox() *OutboxHub {
	if db == nil {
		return nil
	}
	db.eloquentMu.RLock()
	hub := db.outboxHub
	db.eloquentMu.RUnlock()
	if hub != nil {
		return hub
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.outboxHub == nil {
		db.outboxHub = NewOutboxHub(db)
	}
	return db.outboxHub
}

// SubscribeCommitted registers a listener invoked inside AfterCommit whenever a CDCOutboxEvent
// is committed to `_rawgo_cdc_outbox`.
func (h *OutboxHub) SubscribeCommitted(fn func(ctx context.Context, ev CDCOutboxEvent)) (int64, func()) {
	if h == nil || fn == nil {
		return 0, func() {}
	}
	id := h.nextSub.Add(1)
	h.mu.Lock()
	h.subs[id] = fn
	h.mu.Unlock()
	return id, func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}

func (h *OutboxHub) notifyCommitted(ctx context.Context, ev CDCOutboxEvent) {
	if h == nil {
		return
	}
	h.mu.RLock()
	listeners := make([]func(context.Context, CDCOutboxEvent), 0, len(h.subs))
	for _, fn := range h.subs {
		listeners = append(listeners, fn)
	}
	h.mu.RUnlock()
	for _, fn := range listeners {
		fn(ctx, ev)
	}
}

// EnableOutbox enables automatic transactional CDC outbox capture for Eloquent model T
// and ensures the underlying `_rawgo_cdc_outbox`, `_rawgo_webhook_endpoints`, and `_rawgo_webhook_deliveries` tables exist.
func EnableOutbox[T any](db *DB, opts ...OutboxOption) error {
	if db == nil {
		return ErrClosed
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil {
		return err
	}
	allOpts := make([]OutboxOption, 0, len(opts)+1)
	if meta.OutboxTopic != "" {
		allOpts = append(allOpts, WithOutboxTopic(meta.OutboxTopic))
	}
	allOpts = append(allOpts, opts...)
	return db.EnableOutboxTable(meta.TableName, allOpts...)
}

// EnableOutboxTable enables automatic transactional CDC outbox capture for table.
func (db *DB) EnableOutboxTable(table string, opts ...OutboxOption) error {
	if db == nil {
		return ErrClosed
	}
	cleanTable := strings.TrimSpace(table)
	if cleanTable == "" {
		return ErrSchemaViolation
	}
	if err := db.EnsureCDCOutboxTables(context.Background()); err != nil {
		return err
	}
	cfg := OutboxTableConfig{
		Table:       cleanTable,
		TopicPrefix: cleanTable,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.TopicPrefix == "" {
		cfg.TopicPrefix = cleanTable
	}
	hub := db.Outbox()
	hub.mu.Lock()
	hub.tables[cleanTable] = cfg
	hub.mu.Unlock()
	return nil
}

func (db *DB) resolveOutboxConfig(meta *modelMeta, table, stage string) (OutboxTableConfig, bool) {
	if db == nil || strings.HasPrefix(table, "_rawgo_") {
		return OutboxTableConfig{}, false
	}
	hub := db.Outbox()
	hub.mu.RLock()
	cfg, registered := hub.tables[table]
	hub.mu.RUnlock()

	if !registered {
		if meta == nil || !meta.OutboxEnabled {
			return OutboxTableConfig{}, false
		}
		topicPrefix := meta.OutboxTopic
		if topicPrefix == "" {
			topicPrefix = table
		}
		cfg = OutboxTableConfig{
			Table:       table,
			TopicPrefix: topicPrefix,
		}
	}
	stageLower := strings.ToLower(strings.TrimSpace(stage))
	if len(cfg.Stages) > 0 {
		if !cfg.Stages[stageLower] {
			return OutboxTableConfig{}, false
		}
	} else {
		switch stageLower {
		case "created", "updated", "deleted", "restored", "force_deleted":
		default:
			return OutboxTableConfig{}, false
		}
	}
	return cfg, true
}

func cdcOutboxTableSchema() TableSchema {
	return TableSchema{
		Name: CDCOutboxTable,
		Columns: []ColumnDef{
			{Name: "id", Required: true, Unique: true},
			{Name: "topic", Required: true, Index: true},
			{Name: "event_name", Required: true, Index: true},
			{Name: "table", Required: true, Index: true},
			{Name: "stage", Required: true},
			{Name: "model_id", Index: true},
			{Name: "tenant_id", Index: true},
			{Name: "idempotency_key", Required: true},
			{Name: "status", Required: true, Index: true, Default: "pending"},
			{Name: "attempts", Default: 0},
			{Name: "last_error"},
			{Name: "payload_json", Required: true},
			{Name: "created_at", Required: true},
			{Name: "updated_at", Required: true},
		},
	}
}

func webhookEndpointsTableSchema() TableSchema {
	return TableSchema{
		Name: WebhookEndpointsTable,
		Columns: []ColumnDef{
			{Name: "id", Required: true, Unique: true},
			{Name: "name"},
			{Name: "url", Required: true},
			{Name: "secret"},
			{Name: "secondary_secret"},
			{Name: "patterns_json", Required: true},
			{Name: "tenant_id", Index: true},
			{Name: "active", Default: true},
			{Name: "record_json", Required: true},
			{Name: "created_at", Required: true},
			{Name: "updated_at", Required: true},
		},
	}
}

func webhookDeliveriesTableSchema() TableSchema {
	return TableSchema{
		Name: WebhookDeliveriesTable,
		Columns: []ColumnDef{
			{Name: "id", Required: true, Unique: true},
			{Name: "outbox_id", Index: true},
			{Name: "endpoint_id", Required: true, Index: true},
			{Name: "topic", Index: true},
			{Name: "event_name"},
			{Name: "tenant_id", Index: true},
			{Name: "status", Required: true, Index: true},
			{Name: "attempts", Default: 1},
			{Name: "last_status_code"},
			{Name: "last_error"},
			{Name: "record_json", Required: true},
			{Name: "created_at", Required: true},
			{Name: "updated_at", Required: true},
		},
	}
}

// EnsureCDCOutboxTables creates `_rawgo_cdc_outbox`, `_rawgo_webhook_endpoints`, and `_rawgo_webhook_deliveries` if they do not exist.
func (db *DB) EnsureCDCOutboxTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTableIfNotExists(cdcOutboxTableSchema()); err != nil {
			return err
		}
		if err := tx.CreateTableIfNotExists(webhookEndpointsTableSchema()); err != nil {
			return err
		}
		return tx.CreateTableIfNotExists(webhookDeliveriesTableSchema())
	})
}

func (db *DB) buildCDCOutboxEvent(cfg OutboxTableConfig, ev ModelEvent) CDCOutboxEvent {
	hub := db.Outbox()
	seq := hub.seq.Add(1)
	var randBytes [4]byte
	_, _ = rand.Read(randBytes[:])
	now := ev.Timestamp
	if now.IsZero() {
		now = time.Now().UTC()
	}
	id := fmt.Sprintf("outbox_%d_%s", seq, hex.EncodeToString(randBytes[:]))
	topicPrefix := strings.TrimSuffix(cfg.TopicPrefix, ".")
	if topicPrefix == "" {
		topicPrefix = ev.Table
	}
	topic := topicPrefix + "." + ev.Stage

	idemInput := fmt.Sprintf("%s|%s|%s|%d", id, ev.EventName, ev.ModelID, now.UnixNano())
	idemSum := sha256.Sum256([]byte(idemInput))
	idemKey := hex.EncodeToString(idemSum[:16])

	payload := map[string]any{
		"id":              id,
		"outbox_id":       id,
		"topic":           topic,
		"event_name":      ev.EventName,
		"table":           ev.Table,
		"stage":           ev.Stage,
		"model_id":        ev.ModelID,
		"idempotency_key": idemKey,
		"model":           ev.Model,
		"timestamp":       now,
	}
	if ev.TenantID != "" {
		payload["tenant_id"] = ev.TenantID
	}
	if len(ev.DirtyColumns) > 0 {
		payload["dirty_columns"] = ev.DirtyColumns
		payload["diff"] = ev.Diff
	}

	return CDCOutboxEvent{
		ID:             id,
		Topic:          topic,
		EventName:      ev.EventName,
		Table:          ev.Table,
		Stage:          ev.Stage,
		ModelID:        ev.ModelID,
		TenantID:       ev.TenantID,
		IdempotencyKey: idemKey,
		Model:          ev.Model,
		DirtyColumns:   ev.DirtyColumns,
		Diff:           ev.Diff,
		Payload:        payload,
		Status:         "pending",
		Attempts:       0,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func outboxEventToRecord(ev CDCOutboxEvent) (Record, error) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	return Record{
		"id":              ev.ID,
		"topic":           ev.Topic,
		"event_name":      ev.EventName,
		"table":           ev.Table,
		"stage":           ev.Stage,
		"model_id":        ev.ModelID,
		"tenant_id":       ev.TenantID,
		"idempotency_key": ev.IdempotencyKey,
		"status":          ev.Status,
		"attempts":        ev.Attempts,
		"last_error":      ev.LastError,
		"payload_json":    string(raw),
		"created_at":      ev.CreatedAt.UTC().Format(time.RFC3339Nano),
		"updated_at":      ev.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}, nil
}

func recordToOutboxEvent(rec Record) (CDCOutboxEvent, error) {
	raw := rec.String("payload_json")
	var ev CDCOutboxEvent
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			return CDCOutboxEvent{}, err
		}
	}
	if st := rec.String("status"); st != "" {
		ev.Status = st
	}
	if att, ok := rec["attempts"].(int); ok {
		ev.Attempts = att
	} else if attF, ok := rec["attempts"].(float64); ok {
		ev.Attempts = int(attF)
	}
	if le := rec.String("last_error"); le != "" || ev.Status == "delivered" {
		ev.LastError = le
	}
	return ev, nil
}

// stageOutboxInTx writes the CDCOutboxEvent inside an active write transaction (so if tx rolls back,
// the outbox row rolls back with it) and returns a callback to fire in AfterCommit.
func (db *DB) stageOutboxInTx(tx *Tx, meta *modelMeta, modelEv ModelEvent) (CDCOutboxEvent, bool) {
	cfg, ok := db.resolveOutboxConfig(meta, modelEv.Table, modelEv.Stage)
	if !ok {
		return CDCOutboxEvent{}, false
	}
	outboxEv := db.buildCDCOutboxEvent(cfg, modelEv)
	rec, err := outboxEventToRecord(outboxEv)
	if err != nil {
		return CDCOutboxEvent{}, false
	}
	if tx != nil && !tx.readOnly {
		_ = tx.CreateTableIfNotExists(cdcOutboxTableSchema())
		if _, err := tx.Upsert(CDCOutboxTable, rec); err != nil {
			return CDCOutboxEvent{}, false
		}
		return outboxEv, true
	}
	return outboxEv, true
}

// AppendOutboxEvent durably appends or updates a CDCOutboxEvent in `_rawgo_cdc_outbox`.
func (db *DB) AppendOutboxEvent(ctx context.Context, ev CDCOutboxEvent) (CDCOutboxEvent, error) {
	if db == nil {
		return CDCOutboxEvent{}, ErrClosed
	}
	if strings.TrimSpace(ev.ID) == "" {
		var randBytes [4]byte
		_, _ = rand.Read(randBytes[:])
		ev.ID = fmt.Sprintf("outbox_%d_%s", db.Outbox().seq.Add(1), hex.EncodeToString(randBytes[:]))
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	ev.UpdatedAt = time.Now().UTC()
	if ev.Status == "" {
		ev.Status = "pending"
	}
	if ev.EventName == "" && ev.Topic != "" {
		ev.EventName = ev.Topic
	}
	if ev.Topic == "" && ev.EventName != "" {
		ev.Topic = ev.EventName
	}
	if ev.IdempotencyKey == "" {
		sum := sha256.Sum256([]byte(ev.ID + "|" + ev.EventName + "|" + ev.ModelID))
		ev.IdempotencyKey = hex.EncodeToString(sum[:16])
	}
	if ev.Payload == nil {
		ev.Payload = map[string]any{
			"id":              ev.ID,
			"outbox_id":       ev.ID,
			"topic":           ev.Topic,
			"event_name":      ev.EventName,
			"table":           ev.Table,
			"stage":           ev.Stage,
			"model_id":        ev.ModelID,
			"tenant_id":       ev.TenantID,
			"idempotency_key": ev.IdempotencyKey,
			"model":           ev.Model,
			"timestamp":       ev.CreatedAt,
		}
	}

	rec, err := outboxEventToRecord(ev)
	if err != nil {
		return CDCOutboxEvent{}, err
	}
	err = db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTableIfNotExists(cdcOutboxTableSchema()); err != nil {
			return err
		}
		_, err := tx.Upsert(CDCOutboxTable, rec)
		return err
	})
	if err != nil {
		return CDCOutboxEvent{}, err
	}
	return ev, nil
}

// GetOutboxEvent retrieves a CDCOutboxEvent by ID from `_rawgo_cdc_outbox`.
func (db *DB) GetOutboxEvent(ctx context.Context, id string) (CDCOutboxEvent, bool, error) {
	if db == nil {
		return CDCOutboxEvent{}, false, ErrClosed
	}
	var out CDCOutboxEvent
	var found bool
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(CDCOutboxTable) {
			return nil
		}
		rec, err := tx.Get(CDCOutboxTable, strings.TrimSpace(id))
		if err != nil {
			if err == ErrNotFound {
				return nil
			}
			return err
		}
		parsed, err := recordToOutboxEvent(rec)
		if err != nil {
			return err
		}
		out = parsed
		found = true
		return nil
	})
	return out, found, err
}

// ListOutboxEvents lists CDCOutboxEvents ordered by creation time, optionally filtered by status, table, and active RLS tenant.
func (db *DB) ListOutboxEvents(ctx context.Context, status string, table string, limit int) ([]CDCOutboxEvent, error) {
	if db == nil {
		return nil, ErrClosed
	}
	statusClean := strings.TrimSpace(status)
	tableClean := strings.TrimSpace(table)
	tenantID := CurrentTenantID(ctx)
	bypassRLS := IsRLSBypassed(ctx)

	var out []CDCOutboxEvent
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(CDCOutboxTable) {
			return nil
		}
		recs, err := tx.Find(CDCOutboxTable, nil, nil, 0)
		if err != nil {
			return err
		}
		for _, rec := range recs {
			ev, err := recordToOutboxEvent(rec)
			if err != nil {
				continue
			}
			if statusClean != "" && ev.Status != statusClean {
				continue
			}
			if tableClean != "" && ev.Table != tableClean {
				continue
			}
			if !bypassRLS && tenantID != "" && ev.TenantID != "" && ev.TenantID != tenantID {
				continue
			}
			out = append(out, ev)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MarkOutboxDelivered marks an outbox event as `"delivered"` in `_rawgo_cdc_outbox`.
func (db *DB) MarkOutboxDelivered(ctx context.Context, id string, attempts int) error {
	ev, found, err := db.GetOutboxEvent(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	now := time.Now().UTC()
	ev.Status = "delivered"
	if attempts > 0 {
		ev.Attempts = attempts
	}
	ev.LastError = ""
	ev.DeliveredAt = &now
	ev.UpdatedAt = now
	_, err = db.AppendOutboxEvent(ctx, ev)
	return err
}

// MarkOutboxDeadLetter marks an outbox event as `"dead_letter"` in `_rawgo_cdc_outbox`.
func (db *DB) MarkOutboxDeadLetter(ctx context.Context, id string, attempts int, lastErr string) error {
	ev, found, err := db.GetOutboxEvent(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	now := time.Now().UTC()
	ev.Status = "dead_letter"
	if attempts > 0 {
		ev.Attempts = attempts
	}
	ev.LastError = lastErr
	ev.DeadLetteredAt = &now
	ev.UpdatedAt = now
	_, err = db.AppendOutboxEvent(ctx, ev)
	return err
}

// SaveWebhookEndpoint durably persists a WebhookEndpointRecord in `_rawgo_webhook_endpoints`.
func (db *DB) SaveWebhookEndpoint(ctx context.Context, ep WebhookEndpointRecord) (WebhookEndpointRecord, error) {
	if db == nil {
		return WebhookEndpointRecord{}, ErrClosed
	}
	ep.ID = strings.TrimSpace(ep.ID)
	if ep.ID == "" {
		ep.ID = fmt.Sprintf("wh_ep_%d", db.Outbox().seq.Add(1))
	}
	if len(ep.Patterns) == 0 {
		ep.Patterns = []string{"*"}
	}
	now := time.Now().UTC()
	if ep.CreatedAt.IsZero() {
		ep.CreatedAt = now
	}
	ep.UpdatedAt = now
	patternsJSON, _ := json.Marshal(ep.Patterns)
	recJSON, err := json.Marshal(ep)
	if err != nil {
		return WebhookEndpointRecord{}, err
	}
	err = db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTableIfNotExists(webhookEndpointsTableSchema()); err != nil {
			return err
		}
		_, err := tx.Upsert(WebhookEndpointsTable, Record{
			"id":               ep.ID,
			"name":             ep.Name,
			"url":              ep.URL,
			"secret":           ep.Secret,
			"secondary_secret": ep.SecondarySecret,
			"patterns_json":    string(patternsJSON),
			"tenant_id":        ep.TenantID,
			"active":           ep.Active,
			"record_json":      string(recJSON),
			"created_at":       ep.CreatedAt.UTC().Format(time.RFC3339Nano),
			"updated_at":       ep.UpdatedAt.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
	return ep, err
}

// ListWebhookEndpoints lists persisted WebhookEndpointRecords from `_rawgo_webhook_endpoints`.
func (db *DB) ListWebhookEndpoints(ctx context.Context, tenantID string) ([]WebhookEndpointRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" && !IsRLSBypassed(ctx) {
		cleanTenant = CurrentTenantID(ctx)
	}
	var out []WebhookEndpointRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(WebhookEndpointsTable) {
			return nil
		}
		recs, err := tx.Find(WebhookEndpointsTable, nil, nil, 0)
		if err != nil {
			return err
		}
		for _, rec := range recs {
			var ep WebhookEndpointRecord
			if err := json.Unmarshal([]byte(rec.String("record_json")), &ep); err != nil {
				continue
			}
			if cleanTenant != "" && ep.TenantID != "" && ep.TenantID != cleanTenant {
				continue
			}
			out = append(out, ep)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

// DeleteWebhookEndpoint deletes a webhook endpoint from `_rawgo_webhook_endpoints`.
func (db *DB) DeleteWebhookEndpoint(ctx context.Context, id string) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(WebhookEndpointsTable) {
			return nil
		}
		err := tx.Delete(WebhookEndpointsTable, strings.TrimSpace(id))
		if err == ErrNotFound {
			return nil
		}
		return err
	})
}

// SaveWebhookDelivery durably persists a WebhookDeliveryRecord in `_rawgo_webhook_deliveries`.
func (db *DB) SaveWebhookDelivery(ctx context.Context, dlv WebhookDeliveryRecord) error {
	if db == nil {
		return ErrClosed
	}
	now := time.Now().UTC()
	if dlv.CreatedAt.IsZero() {
		dlv.CreatedAt = now
	}
	dlv.UpdatedAt = now
	raw, err := json.Marshal(dlv)
	if err != nil {
		return err
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		if err := tx.CreateTableIfNotExists(webhookDeliveriesTableSchema()); err != nil {
			return err
		}
		_, err := tx.Upsert(WebhookDeliveriesTable, Record{
			"id":               dlv.DeliveryID,
			"outbox_id":        dlv.OutboxID,
			"endpoint_id":      dlv.EndpointID,
			"topic":            dlv.Topic,
			"event_name":       dlv.EventName,
			"tenant_id":        dlv.TenantID,
			"status":           dlv.Status,
			"attempts":         dlv.Attempts,
			"last_status_code": dlv.LastStatusCode,
			"last_error":       dlv.LastError,
			"record_json":      string(raw),
			"created_at":       dlv.CreatedAt.UTC().Format(time.RFC3339Nano),
			"updated_at":       dlv.UpdatedAt.UTC().Format(time.RFC3339Nano),
		})
		return err
	})
}

// GetWebhookDelivery retrieves a WebhookDeliveryRecord by ID from `_rawgo_webhook_deliveries`.
func (db *DB) GetWebhookDelivery(ctx context.Context, deliveryID string) (WebhookDeliveryRecord, bool, error) {
	if db == nil {
		return WebhookDeliveryRecord{}, false, ErrClosed
	}
	var out WebhookDeliveryRecord
	var found bool
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(WebhookDeliveriesTable) {
			return nil
		}
		rec, err := tx.Get(WebhookDeliveriesTable, strings.TrimSpace(deliveryID))
		if err != nil {
			if err == ErrNotFound {
				return nil
			}
			return err
		}
		if err := json.Unmarshal([]byte(rec.String("record_json")), &out); err != nil {
			return err
		}
		found = true
		return nil
	})
	return out, found, err
}

// ListWebhookDeliveries lists persisted WebhookDeliveryRecords filtered by optional endpointID, status, and RLS tenant.
func (db *DB) ListWebhookDeliveries(ctx context.Context, endpointID string, status string, limit int) ([]WebhookDeliveryRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	epClean := strings.TrimSpace(endpointID)
	stClean := strings.TrimSpace(status)
	tenantID := CurrentTenantID(ctx)
	bypassRLS := IsRLSBypassed(ctx)

	var out []WebhookDeliveryRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(WebhookDeliveriesTable) {
			return nil
		}
		recs, err := tx.Find(WebhookDeliveriesTable, nil, nil, 0)
		if err != nil {
			return err
		}
		for _, rec := range recs {
			var dlv WebhookDeliveryRecord
			if err := json.Unmarshal([]byte(rec.String("record_json")), &dlv); err != nil {
				continue
			}
			if epClean != "" && dlv.EndpointID != epClean {
				continue
			}
			if stClean != "" && dlv.Status != stClean {
				continue
			}
			if !bypassRLS && tenantID != "" && dlv.TenantID != "" && dlv.TenantID != tenantID {
				continue
			}
			out = append(out, dlv)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].DeliveryID < out[j].DeliveryID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, err
}
