package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

// SQLExecutor is a narrow 1-method consumer-defined interface satisfied by *sql.Tx, *sql.Conn, and *sql.DB,
// allowing domain services to stage OutboxMessage rows atomically inside an open ACID transaction.
type SQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// OutboxMessage represents an atomic transactional side-effect staged in SQLite alongside domain mutations.
// RelayOutboxBatch delivers each message idempotently to JobBroker, EventStore (when StreamID != ""),
// and Cache Surrogate-Key tag invalidation (when CacheTags is non-empty).
type OutboxMessage struct {
	IdempotencyKey string         `json:"idempotency_key"`
	Topic          string         `json:"topic"`
	StreamID       string         `json:"stream_id,omitempty"`
	SubjectID      string         `json:"subject_id,omitempty"`
	QueueName      string         `json:"queue_name,omitempty"`
	Payload        map[string]any `json:"payload"`
	CacheTags      []string       `json:"cache_tags,omitempty"`
	MaxAttempts    int            `json:"max_attempts,omitempty"`
}

// OutboxRelayReport summarizes a single RelayOutboxBatch execution pass.
type OutboxRelayReport struct {
	Claimed           int `json:"claimed"`
	Relayed           int `json:"relayed"`
	Retried           int `json:"retried"`
	DeadLettered      int `json:"dead_lettered"`
	JobsEnqueued      int `json:"jobs_enqueued"`
	EventsAppended    int `json:"events_appended"`
	CacheKeysPurged   int `json:"cache_keys_purged"`
}

// OutboxStats summarizes current pending, relayed, and dead-lettered transactional outbox rows.
type OutboxStats struct {
	Pending      int `json:"pending"`
	Relayed      int `json:"relayed"`
	DeadLettered int `json:"dead_lettered"`
}

// TSDBIngestBatchInput is the typed operation input for "data.tsdb.ingest_batch".
type TSDBIngestBatchInput struct {
	Samples []tsdb.BatchSample `json:"samples"`
}

// TSDBIngestBatchOutput is the typed operation output for "data.tsdb.ingest_batch".
type TSDBIngestBatchOutput struct {
	Ingested int `json:"ingested"`
}

// TSDBQueryInstantInput is the typed operation input for "data.tsdb.query_instant".
type TSDBQueryInstantInput struct {
	Expr   string `json:"expr"`
	TimeMs int64  `json:"time_ms"`
}

// TSDBMaterializeInput is the typed operation input for "data.tsdb.rollup_materialize".
type TSDBMaterializeInput struct {
	UpToMs int64 `json:"up_to_ms"`
}

// CachePurgeTagsInput is the typed operation input for "data.cache.purge_tags".
type CachePurgeTagsInput struct {
	Tags []string `json:"tags"`
}

// CachePurgeTagsOutput is the typed operation output for "data.cache.purge_tags".
type CachePurgeTagsOutput struct {
	PurgedKeys int      `json:"purged_keys"`
	Tags       []string `json:"tags"`
}

// OutboxRelayInput is the typed operation input for "data.outbox.relay".
type OutboxRelayInput struct {
	Limit int `json:"limit"`
}

const outboxSchemaDDL = `
CREATE TABLE IF NOT EXISTS rawgo_data_outbox (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	idempotency_key TEXT NOT NULL UNIQUE,
	topic TEXT NOT NULL,
	stream_id TEXT NOT NULL DEFAULT '',
	subject_id TEXT NOT NULL DEFAULT '',
	queue_name TEXT NOT NULL DEFAULT 'default',
	payload_json TEXT NOT NULL,
	cache_tags_csv TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	attempts INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 5,
	next_attempt_ms INTEGER NOT NULL DEFAULT 0,
	lease_until_ms INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	created_at_ms INTEGER NOT NULL,
	relayed_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_rawgo_data_outbox_status_next ON rawgo_data_outbox(status, next_attempt_ms);
`

func (p *Pack) attachTSDBOutboxAndCache(app *core.App) error {
	p.attachedApp = app

	// 1. Initialize durable or in-memory TSDB Engine via public tsdb API.
	var tsOpts tsdb.Options
	if p.opts.TSDBOpts != nil {
		tsOpts = *p.opts.TSDBOpts
	} else {
		tsOpts = tsdb.Options{
			ChunkSize:  64,
			MaxSeries:  100_000,
			SyncPolicy: tsdb.SyncBatch,
		}
		if p.SQLitePath != ":memory:" && strings.TrimSpace(app.DataDir) != "" {
			tsOpts.WALDir = filepath.Join(app.DataDir, "tsdb")
		}
	}
	eng, err := tsdb.OpenEngine(tsOpts)
	if err != nil {
		return fmt.Errorf("data: open tsdb engine: %w", err)
	}
	p.TSDB = eng

	app.Health.Register("tsdb", func(_ context.Context) error {
		if p.TSDB == nil {
			return errors.New("data: tsdb not initialized")
		}
		_ = p.TSDB.DetailedStats()
		return nil
	})

	// 2. Ensure Transactional Outbox DDL on SQLiteDB.
	if _, err := p.SQLiteDB.ExecContext(context.Background(), outboxSchemaDDL); err != nil {
		return fmt.Errorf("data: create outbox schema: %w", err)
	}

	// 3. Register zero-boxing Typed Operations for HTTP, CLI, and background worker reuse.
	core.RegisterTypedOperation(app, "data.tsdb.ingest_batch", func(_ context.Context, _ *core.App, in TSDBIngestBatchInput) (TSDBIngestBatchOutput, error) {
		if err := p.TSDB.IngestBatch(in.Samples); err != nil {
			return TSDBIngestBatchOutput{}, err
		}
		return TSDBIngestBatchOutput{Ingested: len(in.Samples)}, nil
	})
	core.RegisterTypedOperation(app, "data.tsdb.query_instant", func(_ context.Context, _ *core.App, in TSDBQueryInstantInput) ([]tsdb.PromQLVectorSample, error) {
		return p.TSDB.QueryInstant(in.Expr, in.TimeMs)
	})
	core.RegisterTypedOperation(app, "data.tsdb.rollup_register", func(_ context.Context, _ *core.App, rule tsdb.RollupRule) ([]tsdb.RollupRule, error) {
		if err := p.TSDB.RegisterRollupRule(rule); err != nil {
			return nil, err
		}
		return p.TSDB.ListRollupRules(), nil
	})
	core.RegisterTypedOperation(app, "data.tsdb.rollup_materialize", func(_ context.Context, _ *core.App, in TSDBMaterializeInput) (tsdb.RollupCompactionResult, error) {
		return p.TSDB.MaterializeRollups(in.UpToMs)
	})
	core.RegisterTypedOperation(app, "data.tsdb.compact", func(_ context.Context, _ *core.App, _ struct{}) (tsdb.CompactionReport, error) {
		return p.TSDB.CompactChunks(), nil
	})
	core.RegisterTypedOperation(app, "data.tsdb.stats", func(_ context.Context, _ *core.App, _ struct{}) (tsdb.EngineStats, error) {
		return p.TSDB.DetailedStats(), nil
	})

	core.RegisterTypedOperation(app, "data.outbox.enqueue", func(ctx context.Context, _ *core.App, msg OutboxMessage) (map[string]any, error) {
		id, err := p.EnqueueOutbox(ctx, msg)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": id, "idempotency_key": msg.IdempotencyKey}, nil
	})
	core.RegisterTypedOperation(app, "data.outbox.relay", func(ctx context.Context, _ *core.App, in OutboxRelayInput) (OutboxRelayReport, error) {
		return p.RelayOutboxBatch(ctx, in.Limit)
	})
	core.RegisterTypedOperation(app, "data.outbox.stats", func(ctx context.Context, _ *core.App, _ struct{}) (OutboxStats, error) {
		return p.OutboxStats(ctx)
	})
	core.RegisterTypedOperation(app, "data.cache.purge_tags", func(ctx context.Context, a *core.App, in CachePurgeTagsInput) (CachePurgeTagsOutput, error) {
		total := 0
		var cleaned []string
		for _, raw := range in.Tags {
			tg := strings.TrimSpace(raw)
			if tg == "" {
				continue
			}
			cleaned = append(cleaned, tg)
			if a != nil && a.Cache != nil {
				n, err := a.Cache.InvalidateTag(ctx, tg)
				if err != nil {
					return CachePurgeTagsOutput{}, err
				}
				total += n
			}
		}
		return CachePurgeTagsOutput{PurgedKeys: total, Tags: cleaned}, nil
	})

	// 4. Register HTTP endpoints for TSDB, Transactional Outbox, and Surrogate-Key Cache Purge.
	p.registerTSDBAndOutboxRoutes(app)
	return nil
}

// HTTPMiddlewareWithSurrogateCache composes app.Cache.HTTPMiddleware with RFC 5861 stale-if-error
// and automatic Surrogate-Key / Cache-Tag extraction so transactional outbox relays can invalidate
// cached HTTP routes in O(1).
func (p *Pack) HTTPMiddlewareWithSurrogateCache(app *core.App, opts cache.HTTPCacheOptions) func(http.Handler) http.Handler {
	if app == nil || app.Cache == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	opts.ExtractSurrogateKeys = true
	if opts.RespectOriginCacheControl == false && opts.TTL <= 0 {
		opts.TTL = time.Minute
	}
	if opts.StaleIfErrorTTL <= 0 {
		opts.StaleIfErrorTTL = 5 * time.Minute
	}
	return app.Cache.HTTPMiddleware(opts)
}

// EnqueueOutbox stages msg into rawgo_data_outbox on p.SQLiteDB.
func (p *Pack) EnqueueOutbox(ctx context.Context, msg OutboxMessage) (int64, error) {
	if p == nil || p.SQLiteDB == nil {
		return 0, errors.New("data: SQLiteDB is not attached")
	}
	return p.EnqueueOutboxTx(ctx, p.SQLiteDB, msg)
}

// EnqueueOutboxTx inserts an OutboxMessage using exec (*sql.Tx, *sql.Conn, or *sql.DB) so domain table
// writes and side-effect staging commit or roll back atomically in the same SQLite transaction.
func (p *Pack) EnqueueOutboxTx(ctx context.Context, exec SQLExecutor, msg OutboxMessage) (int64, error) {
	if exec == nil {
		return 0, errors.New("data: nil SQLExecutor")
	}
	topic := strings.TrimSpace(msg.Topic)
	idemKey := strings.TrimSpace(msg.IdempotencyKey)
	if topic == "" || idemKey == "" {
		return 0, errors.New("data: OutboxMessage requires non-empty topic and idempotency_key")
	}
	qName := strings.TrimSpace(msg.QueueName)
	if qName == "" {
		qName = "default"
	}
	maxAtt := msg.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 5
	}
	payloadMap := msg.Payload
	if payloadMap == nil {
		payloadMap = map[string]any{}
	}
	payloadBytes, err := json.Marshal(payloadMap)
	if err != nil {
		return 0, err
	}

	var cleanTags []string
	for _, tg := range msg.CacheTags {
		t := strings.TrimSpace(tg)
		if t != "" {
			cleanTags = append(cleanTags, t)
		}
	}
	tagsCSV := strings.Join(cleanTags, ",")
	nowMs := time.Now().UTC().UnixMilli()

	res, err := exec.ExecContext(ctx, `
		INSERT INTO rawgo_data_outbox (
			idempotency_key, topic, stream_id, subject_id, queue_name,
			payload_json, cache_tags_csv, status, attempts, max_attempts,
			next_attempt_ms, lease_until_ms, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', 0, ?, ?, 0, ?)
	`, idemKey, topic, strings.TrimSpace(msg.StreamID), strings.TrimSpace(msg.SubjectID), qName,
		string(payloadBytes), tagsCSV, maxAtt, nowMs, nowMs)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// RelayOutboxBatch claims up to limit pending outbox messages under a 30s lease and fans each out
// idempotently to JobBroker, EventStore, and App.Cache tag invalidation.
func (p *Pack) RelayOutboxBatch(ctx context.Context, limit int) (OutboxRelayReport, error) {
	if p == nil || p.SQLiteDB == nil {
		return OutboxRelayReport{}, errors.New("data: SQLiteDB is not attached")
	}
	if limit <= 0 {
		limit = 32
	}
	p.outboxMu.Lock()
	defer p.outboxMu.Unlock()

	nowMs := time.Now().UTC().UnixMilli()
	leaseUntilMs := nowMs + 30_000

	rows, err := p.SQLiteDB.QueryContext(ctx, `
		SELECT id, idempotency_key, topic, stream_id, subject_id, queue_name, payload_json, cache_tags_csv, attempts, max_attempts
		FROM rawgo_data_outbox
		WHERE status = 'pending' AND next_attempt_ms <= ? AND lease_until_ms <= ?
		ORDER BY id ASC
		LIMIT ?
	`, nowMs, nowMs, limit)
	if err != nil {
		return OutboxRelayReport{}, err
	}

	type claimedRow struct {
		id          int64
		idemKey     string
		topic       string
		streamID    string
		subjectID   string
		queueName   string
		payloadJSON string
		tagsCSV     string
		attempts    int
		maxAttempts int
	}
	var claimed []claimedRow
	for rows.Next() {
		var r claimedRow
		if sErr := rows.Scan(&r.id, &r.idemKey, &r.topic, &r.streamID, &r.subjectID, &r.queueName, &r.payloadJSON, &r.tagsCSV, &r.attempts, &r.maxAttempts); sErr != nil {
			_ = rows.Close()
			return OutboxRelayReport{}, sErr
		}
		claimed = append(claimed, r)
	}
	_ = rows.Close()

	var rep OutboxRelayReport
	for _, r := range claimed {
		upd, lErr := p.SQLiteDB.ExecContext(ctx, `
			UPDATE rawgo_data_outbox
			SET lease_until_ms = ?
			WHERE id = ? AND status = 'pending' AND lease_until_ms <= ?
		`, leaseUntilMs, r.id, nowMs)
		if lErr != nil {
			continue
		}
		if n, _ := upd.RowsAffected(); n == 0 {
			continue
		}
		rep.Claimed++

		var relayErr error
		// 1. Durable JobBroker publish (idempotent on IdempotencyKey).
		if p.JobBroker != nil {
			_, jErr := p.JobBroker.Enqueue(ctx, queue.Job{
				Type:              r.topic,
				Queue:             r.queueName,
				Data:              json.RawMessage(r.payloadJSON),
				IdempotencyKey:    r.idemKey,
				IdempotencyWindow: 24 * time.Hour,
			})
			if jErr != nil && !errors.Is(jErr, queue.ErrDuplicateJob) && !errors.Is(jErr, queue.ErrIdempotencyConflict) {
				relayErr = jErr
			} else {
				rep.JobsEnqueued++
			}
		}

		// 2. EventSource stream projection when StreamID is specified.
		if relayErr == nil && r.streamID != "" && p.EventStore != nil {
			var payloadMap map[string]any
			_ = json.Unmarshal([]byte(r.payloadJSON), &payloadMap)
			if payloadMap == nil {
				payloadMap = map[string]any{}
			}
			payloadMap["_outbox_idempotency_key"] = r.idemKey
			_, eErr := p.EventStore.Append(r.streamID, -1, eventsource.DomainEvent{
				EventType:     r.topic,
				SchemaVersion: 1,
				SubjectID:     r.subjectID,
				Payload:       payloadMap,
			})
			if eErr != nil {
				relayErr = eErr
			} else {
				rep.EventsAppended++
			}
		}

		// 3. Surrogate-Key / tag cache purge on App.Cache.
		if relayErr == nil && r.tagsCSV != "" && p.attachedApp != nil && p.attachedApp.Cache != nil {
			for _, tg := range strings.Split(r.tagsCSV, ",") {
				tg = strings.TrimSpace(tg)
				if tg == "" {
					continue
				}
				purged, cErr := p.attachedApp.Cache.InvalidateTag(ctx, tg)
				if cErr != nil {
					relayErr = cErr
					break
				}
				rep.CacheKeysPurged += purged
			}
		}

		if relayErr == nil {
			_, _ = p.SQLiteDB.ExecContext(ctx, `
				UPDATE rawgo_data_outbox
				SET status = 'relayed', relayed_at_ms = ?, lease_until_ms = 0, last_error = ''
				WHERE id = ?
			`, time.Now().UTC().UnixMilli(), r.id)
			rep.Relayed++
			continue
		}

		nextAttempts := r.attempts + 1
		if nextAttempts >= r.maxAttempts {
			_, _ = p.SQLiteDB.ExecContext(ctx, `
				UPDATE rawgo_data_outbox
				SET status = 'dead', attempts = ?, lease_until_ms = 0, last_error = ?
				WHERE id = ?
			`, nextAttempts, relayErr.Error(), r.id)
			rep.DeadLettered++
		} else {
			backoffMs := int64(250) << min(nextAttempts, 8)
			_, _ = p.SQLiteDB.ExecContext(ctx, `
				UPDATE rawgo_data_outbox
				SET attempts = ?, next_attempt_ms = ?, lease_until_ms = 0, last_error = ?
				WHERE id = ?
			`, nextAttempts, time.Now().UTC().UnixMilli()+backoffMs, relayErr.Error(), r.id)
			rep.Retried++
		}
	}
	return rep, nil
}

// OutboxStats returns current counts of pending, relayed, and dead-lettered outbox records.
func (p *Pack) OutboxStats(ctx context.Context) (OutboxStats, error) {
	if p == nil || p.SQLiteDB == nil {
		return OutboxStats{}, errors.New("data: SQLiteDB is not attached")
	}
	rows, err := p.SQLiteDB.QueryContext(ctx, `SELECT status, COUNT(*) FROM rawgo_data_outbox GROUP BY status`)
	if err != nil {
		return OutboxStats{}, err
	}
	defer rows.Close()

	var st OutboxStats
	for rows.Next() {
		var status string
		var cnt int
		if err := rows.Scan(&status, &cnt); err != nil {
			return st, err
		}
		switch status {
		case "pending":
			st.Pending = cnt
		case "relayed":
			st.Relayed = cnt
		case "dead":
			st.DeadLettered = cnt
		}
	}
	return st, nil
}

func (p *Pack) startOutboxRelayLoop(ctx context.Context) error {
	if p.opts.OutboxPollInterval <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	p.outboxStop = cancel
	p.outboxWG.Add(1)
	go func() {
		defer p.outboxWG.Done()
		ticker := time.NewTicker(p.opts.OutboxPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				_, _ = p.RelayOutboxBatch(loopCtx, 64)
			}
		}
	}()
	return nil
}

func (p *Pack) stopOutboxRelayLoop() {
	if p.outboxStop != nil {
		p.outboxStop()
		p.outboxWG.Wait()
		p.outboxStop = nil
	}
}

func (p *Pack) registerTSDBAndOutboxRoutes(app *core.App) {
	tsHandler := p.TSDB.HTTPHandler()
	app.Router.Handle(http.MethodPost, "/_packs/data/tsdb/write", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/write"
		tsHandler.ServeHTTP(w, r2)
	}))
	app.Router.Handle(http.MethodGet, "/_packs/data/tsdb/query", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/api/v1/query"
		tsHandler.ServeHTTP(w, r2)
	}))
	app.Router.Handle(http.MethodGet, "/_packs/data/tsdb/query_range", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/api/v1/query_range"
		tsHandler.ServeHTTP(w, r2)
	}))
	app.Router.Handle(http.MethodPost, "/_packs/data/tsdb/rollups", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/api/v1/rollups"
		tsHandler.ServeHTTP(w, r2)
	}))
	app.Router.Handle(http.MethodPost, "/_packs/data/tsdb/compact", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/api/v1/compact"
		tsHandler.ServeHTTP(w, r2)
	}))
	app.Router.Handle(http.MethodGet, "/_packs/data/tsdb/stats", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/stats"
		tsHandler.ServeHTTP(w, r2)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/data/outbox/enqueue", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg OutboxMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		id, err := p.EnqueueOutbox(r.Context(), msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "idempotency_key": msg.IdempotencyKey})
	}))

	app.Router.Handle(http.MethodPost, "/_packs/data/outbox/relay", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		rep, err := p.RelayOutboxBatch(r.Context(), limit)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))

	app.Router.Handle(http.MethodGet, "/_packs/data/outbox/stats", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st, err := p.OutboxStats(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/data/cache/purge-tags", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in CachePurgeTagsInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		out, err := core.ExecuteTypedOperation[CachePurgeTagsInput, CachePurgeTagsOutput](r.Context(), app, "data.cache.purge_tags", in)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, out)
	}))
}
