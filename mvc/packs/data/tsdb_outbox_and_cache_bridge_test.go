package data_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func newTestAppWithDataPack(t *testing.T, opts data.Options) (*core.App, *data.Pack) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	dp := data.New(opts)
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    dir,
		Extensions: []core.Extension{dp},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	return app, dp
}

func TestDataPackTransactionalOutboxSurrogateCachePurgeAndTSDBRollups(t *testing.T) {
	ctx := context.Background()
	app, dp := newTestAppWithDataPack(t, data.Options{})
	if err := dp.Start(ctx); err != nil {
		t.Fatalf("dp.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Create a domain table on dp.SQLiteDB to prove atomic *sql.Tx rollback vs commit.
	if _, err := dp.SQLiteDB.ExecContext(ctx, `CREATE TABLE orders (id INTEGER PRIMARY KEY, item TEXT NOT NULL, qty INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create orders table: %v", err)
	}

	// Mount a cached HTTP route emitting Surrogate-Key: order:101.
	var originCalls atomic.Int32
	cachedOrdersHandler := dp.HTTPMiddlewareWithSurrogateCache(app, cache.HTTPCacheOptions{
		TTL:                     5 * time.Minute,
		StaleIfErrorTTL:         10 * time.Minute,
		StripSurrogateKeyHeader: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := originCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Surrogate-Key", "orders order:101")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"order_id":101,"render":` + string(rune('0'+n)) + `}`))
	}))
	app.Router.Handle(http.MethodGet, "/orders/101", cachedOrdersHandler)

	// Warm the HTTP cache: first call MISS, second call HIT.
	w1 := httptest.NewRecorder()
	app.Router.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/orders/101", nil))
	w2 := httptest.NewRecorder()
	app.Router.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/orders/101", nil))
	if w1.Header().Get("X-RawGo-Cache") != "MISS" || w2.Header().Get("X-RawGo-Cache") != "HIT" {
		t.Fatalf("expected MISS then HIT, got %q then %q", w1.Header().Get("X-RawGo-Cache"), w2.Header().Get("X-RawGo-Cache"))
	}

	// 1. Rolled-back *sql.Tx MUST NOT leak an outbox message, job, event, or cache invalidation.
	txRollback, err := dp.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx rollback: %v", err)
	}
	_, _ = txRollback.ExecContext(ctx, `INSERT INTO orders (id, item, qty) VALUES (999, 'aborted', 1)`)
	if _, err := dp.EnqueueOutboxTx(ctx, txRollback, data.OutboxMessage{
		IdempotencyKey: "ord-999-created",
		Topic:          "order.created",
		StreamID:       "order-999",
		CacheTags:      []string{"order:101"},
		Payload:        map[string]any{"order_id": 999},
	}); err != nil {
		t.Fatalf("EnqueueOutboxTx rollback: %v", err)
	}
	_ = txRollback.Rollback()

	repAfterRollback, err := dp.RelayOutboxBatch(ctx, 16)
	if err != nil || repAfterRollback.Claimed != 0 {
		t.Fatalf("rolled-back tx leaked outbox work: rep=%+v err=%v", repAfterRollback, err)
	}

	// Cache for /orders/101 must STILL be a HIT because the rolled-back tx never relayed.
	w3 := httptest.NewRecorder()
	app.Router.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/orders/101", nil))
	if w3.Header().Get("X-RawGo-Cache") != "HIT" {
		t.Fatalf("expected /orders/101 to remain cached HIT after rollback, got %q", w3.Header().Get("X-RawGo-Cache"))
	}

	// 2. Committed *sql.Tx stages domain row + outbox row atomically; RelayOutboxBatch fans out to
	// JobBroker, EventStore, AND purges Surrogate-Key "order:101"!
	txCommit, err := dp.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx commit: %v", err)
	}
	if _, err := txCommit.ExecContext(ctx, `INSERT INTO orders (id, item, qty) VALUES (101, 'ssd', 2)`); err != nil {
		t.Fatalf("insert order 101: %v", err)
	}
	if _, err := dp.EnqueueOutboxTx(ctx, txCommit, data.OutboxMessage{
		IdempotencyKey: "ord-101-created",
		Topic:          "order.created",
		StreamID:       "order-101",
		SubjectID:      "cust-7",
		QueueName:      "orders",
		CacheTags:      []string{"order:101"},
		Payload:        map[string]any{"order_id": 101, "item": "ssd", "qty": 2},
	}); err != nil {
		t.Fatalf("EnqueueOutboxTx commit: %v", err)
	}
	if err := txCommit.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	relayRep, err := core.ExecuteTypedOperation[data.OutboxRelayInput, data.OutboxRelayReport](ctx, app, "data.outbox.relay", data.OutboxRelayInput{Limit: 16})
	if err != nil {
		t.Fatalf("ExecuteTypedOperation(data.outbox.relay): %v", err)
	}
	if relayRep.Relayed != 1 || relayRep.JobsEnqueued != 1 || relayRep.EventsAppended != 1 || relayRep.CacheKeysPurged == 0 {
		t.Fatalf("unexpected outbox relay report: %+v", relayRep)
	}

	// Verify JobBroker has the queued job and EventStore has the projected DomainEvent!
	resJob, claimed, err := dp.JobBroker.Reserve(ctx, []string{"orders"}, 10*time.Second)
	if err != nil || !claimed || resJob.Job.Type != "order.created" {
		t.Fatalf("expected queued order.created job, claimed=%v job=%+v err=%v", claimed, resJob, err)
	}
	_, _ = dp.JobBroker.Ack(ctx, resJob.Receipt)

	agg, err := dp.EventStore.LoadAggregateFromSnapshot("order-101")
	if err != nil || agg.Version != 1 {
		t.Fatalf("expected EventStore stream order-101 at v1, got %+v err=%v", agg, err)
	}

	// Verify /orders/101 was purged via Surrogate-Key "order:101" -> next GET is a fresh MISS!
	w4 := httptest.NewRecorder()
	app.Router.ServeHTTP(w4, httptest.NewRequest(http.MethodGet, "/orders/101", nil))
	if w4.Header().Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("expected MISS after Surrogate-Key outbox purge, got %q", w4.Header().Get("X-RawGo-Cache"))
	}

	// 3. Exercise zero-boxing Typed TSDB Operations & HTTP Rollup endpoints.
	if _, err := core.ExecuteTypedOperation[tsdb.RollupRule, []tsdb.RollupRule](ctx, app, "data.tsdb.rollup_register", tsdb.RollupRule{
		Name:         "db_query_1m",
		SourceMetric: "db_query_ms",
		StepMs:       60_000,
		TargetPrefix: "db_query_ms:1m",
		Aggregations: []string{"min", "max", "avg", "count"},
	}); err != nil {
		t.Fatalf("rollup_register: %v", err)
	}

	baseMs := int64(1_700_200_020_000) // exact multiple of 60_000
	samples := make([]tsdb.BatchSample, 0, 60)
	for i := 0; i < 60; i++ {
		samples = append(samples, tsdb.BatchSample{
			Metric:      "db_query_ms",
			Labels:      map[string]string{"op": "select"},
			TimestampMs: baseMs + int64(i)*1000,
			Value:       4.0 + float64(i%2)*2.0, // alternates 4.0 and 6.0 -> avg 5.0
		})
	}
	ingOut, err := core.ExecuteTypedOperation[data.TSDBIngestBatchInput, data.TSDBIngestBatchOutput](ctx, app, "data.tsdb.ingest_batch", data.TSDBIngestBatchInput{
		Samples: samples,
	})
	if err != nil || ingOut.Ingested != 60 {
		t.Fatalf("ingest_batch=%+v err=%v", ingOut, err)
	}

	matOut, err := core.ExecuteTypedOperation[data.TSDBMaterializeInput, tsdb.RollupCompactionResult](ctx, app, "data.tsdb.rollup_materialize", data.TSDBMaterializeInput{
		UpToMs: baseMs + 60_000,
	})
	if err != nil || matOut.WindowsMaterialized != 1 {
		t.Fatalf("rollup_materialize=%+v err=%v", matOut, err)
	}

	vec, err := core.ExecuteTypedOperation[data.TSDBQueryInstantInput, []tsdb.PromQLVectorSample](ctx, app, "data.tsdb.query_instant", data.TSDBQueryInstantInput{
		Expr:   `db_query_ms:1m:avg{op="select"}`,
		TimeMs: baseMs + 60_000,
	})
	if err != nil || len(vec) != 1 || vec[0].Value != 5.0 {
		t.Fatalf("query_instant rollup vec=%+v err=%v", vec, err)
	}

	// Verify HTTP /_packs/data/outbox/stats and /_packs/data/tsdb/stats routes.
	stRec := httptest.NewRecorder()
	app.Router.ServeHTTP(stRec, httptest.NewRequest(http.MethodGet, "/_packs/data/outbox/stats", nil))
	if stRec.Code != http.StatusOK {
		t.Fatalf("GET /_packs/data/outbox/stats code=%d body=%s", stRec.Code, stRec.Body.String())
	}
	var obStats data.OutboxStats
	if err := json.NewDecoder(bytes.NewReader(stRec.Body.Bytes())).Decode(&obStats); err != nil || obStats.Relayed != 1 {
		t.Fatalf("decoded OutboxStats=%+v err=%v", obStats, err)
	}
}
