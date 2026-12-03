// Package data provides an opt-in Persistence & Search domain composition pack
// (pure-Go SQLite3, SQL Query Builder/ORM, and BM25F Full-Text Search) for github.com/ericsonweah/rawgo/mvc/core.
package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/search"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

// Options configures the Data & Search Extension pack.
type Options struct {
	DatabaseFile       string
	SearchOpts         *search.Options
	TSDBOpts           *tsdb.Options
	OutboxPollInterval time.Duration
}

// Pack attaches rawgo-sqlite, rawgo-sql, rawgo-queue SQLBroker, rawgo-eventsource, rawgo-tsdb, and rawgo-search onto a core.App instance.
type Pack struct {
	opts             Options
	attachedApp      *core.App
	SQLitePath       string
	SQLiteDB         *sql.DB
	RawSQL           *rawsql.DB
	JobBroker        *queue.SQLBroker
	EventCryptoVault *eventsource.CryptoShreddingVault
	EventStore       *eventsource.SnapshotEventStore
	Search           *search.Engine
	TSDB             *tsdb.Engine

	outboxMu   sync.Mutex
	outboxStop context.CancelFunc
	outboxWG   sync.WaitGroup
}

// New creates an opt-in Data + Search Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "data" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "sqlite", ModulePath: "github.com/ericsonweah/rawgo/primitives/sqlite", Version: "v0.17.1"},
		{Name: "sql", ModulePath: "github.com/ericsonweah/rawgo/primitives/sql", Version: "v0.4.1"},
		{Name: "search", ModulePath: "github.com/ericsonweah/rawgo/primitives/search", Version: "v0.2.0"},
		{Name: "cdc", ModulePath: "github.com/ericsonweah/rawgo/primitives/cdc", Version: "v0.2.1"},
		{Name: "crdt", ModulePath: "github.com/ericsonweah/rawgo/primitives/crdt", Version: "v0.3.1"},
		{Name: "parquet", ModulePath: "github.com/ericsonweah/rawgo/primitives/parquet", Version: "v0.2.0"},
		{Name: "roaring", ModulePath: "github.com/ericsonweah/rawgo/primitives/roaring", Version: "v0.2.0"},
		{Name: "erasure", ModulePath: "github.com/ericsonweah/rawgo/primitives/erasure", Version: "v0.2.1"},
		{Name: "olap", ModulePath: "github.com/ericsonweah/rawgo/primitives/olap", Version: "v0.2.1"},
		{Name: "fmindex", ModulePath: "github.com/ericsonweah/rawgo/primitives/fmindex", Version: "v0.2.0"},
		{Name: "succinct", ModulePath: "github.com/ericsonweah/rawgo/primitives/succinct", Version: "v0.2.0"},
		{Name: "fst", ModulePath: "github.com/ericsonweah/rawgo/primitives/fst", Version: "v0.2.0"},
		{Name: "sais", ModulePath: "github.com/ericsonweah/rawgo/primitives/sais", Version: "v0.2.0"},
		{Name: "csa", ModulePath: "github.com/ericsonweah/rawgo/primitives/csa", Version: "v0.2.0"},
		{Name: "sharding", ModulePath: "github.com/ericsonweah/rawgo/primitives/sharding", Version: "v0.2.0"},
		{Name: "ukkonen", ModulePath: "github.com/ericsonweah/rawgo/primitives/ukkonen", Version: "v0.2.0"},
		{Name: "aho", ModulePath: "github.com/ericsonweah/rawgo/primitives/aho", Version: "v0.2.0"},
		{Name: "bitap", ModulePath: "github.com/ericsonweah/rawgo/primitives/bitap", Version: "v0.2.0"},
		{Name: "repair", ModulePath: "github.com/ericsonweah/rawgo/primitives/repair", Version: "v0.2.0"},
		{Name: "arithcode", ModulePath: "github.com/ericsonweah/rawgo/primitives/arithcode", Version: "v0.2.0"},
		{Name: "schemareg", ModulePath: "github.com/ericsonweah/rawgo/primitives/schemareg", Version: "v0.2.0"},
		{Name: "eventsource", ModulePath: "github.com/ericsonweah/rawgo/primitives/eventsource", Version: "v0.2.0"},
		{Name: "aatree", ModulePath: "github.com/ericsonweah/rawgo/primitives/aatree", Version: "v0.1.0"},
		{Name: "avltree", ModulePath: "github.com/ericsonweah/rawgo/primitives/avltree", Version: "v0.1.0"},
		{Name: "bplustree", ModulePath: "github.com/ericsonweah/rawgo/primitives/bplustree", Version: "v0.1.1"},
		{Name: "dc3skew", ModulePath: "github.com/ericsonweah/rawgo/primitives/dc3skew", Version: "v0.1.0"},
		{Name: "duval", ModulePath: "github.com/ericsonweah/rawgo/primitives/duval", Version: "v0.1.1"},
		{Name: "eulertourtree", ModulePath: "github.com/ericsonweah/rawgo/primitives/eulertourtree", Version: "v0.1.0"},
		{Name: "heavyedgepath", ModulePath: "github.com/ericsonweah/rawgo/primitives/heavyedgepath", Version: "v0.1.0"},
		{Name: "inducedsa", ModulePath: "github.com/ericsonweah/rawgo/primitives/inducedsa", Version: "v0.1.0"},
		{Name: "karkkainensanders", ModulePath: "github.com/ericsonweah/rawgo/primitives/karkkainensanders", Version: "v0.1.0"},
		{Name: "kasai", ModulePath: "github.com/ericsonweah/rawgo/primitives/kasai", Version: "v0.1.0"},
		{Name: "larssonsadakane", ModulePath: "github.com/ericsonweah/rawgo/primitives/larssonsadakane", Version: "v0.1.0"},
		{Name: "linkcuttree", ModulePath: "github.com/ericsonweah/rawgo/primitives/linkcuttree", Version: "v0.1.0"},
		{Name: "manbermyers", ModulePath: "github.com/ericsonweah/rawgo/primitives/manbermyers", Version: "v0.1.0"},
		{Name: "nagamochi", ModulePath: "github.com/ericsonweah/rawgo/primitives/nagamochi", Version: "v0.1.0"},
		{Name: "nagamochiibaraki", ModulePath: "github.com/ericsonweah/rawgo/primitives/nagamochiibaraki", Version: "v0.1.1"},
		{Name: "patriciatrie", ModulePath: "github.com/ericsonweah/rawgo/primitives/patriciatrie", Version: "v0.1.0"},
		{Name: "redblack", ModulePath: "github.com/ericsonweah/rawgo/primitives/redblack", Version: "v0.1.1"},
		{Name: "relalg", ModulePath: "github.com/ericsonweah/rawgo/primitives/relalg", Version: "v0.1.0"},
		{Name: "scapegoattree", ModulePath: "github.com/ericsonweah/rawgo/primitives/scapegoattree", Version: "v0.1.0"},
		{Name: "skiplist", ModulePath: "github.com/ericsonweah/rawgo/primitives/skiplist", Version: "v0.1.0"},
		{Name: "splaytree", ModulePath: "github.com/ericsonweah/rawgo/primitives/splaytree", Version: "v0.1.0"},
		{Name: "suffixautomaton", ModulePath: "github.com/ericsonweah/rawgo/primitives/suffixautomaton", Version: "v0.1.0"},
		{Name: "tarjanvishkin", ModulePath: "github.com/ericsonweah/rawgo/primitives/tarjanvishkin", Version: "v0.1.0"},
		{Name: "treap", ModulePath: "github.com/ericsonweah/rawgo/primitives/treap", Version: "v0.1.0"},
		{Name: "ukkonenlcp", ModulePath: "github.com/ericsonweah/rawgo/primitives/ukkonenlcp", Version: "v0.1.0"},
		{Name: "wbtree", ModulePath: "github.com/ericsonweah/rawgo/primitives/wbtree", Version: "v0.1.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	dbFile := p.opts.DatabaseFile
	if dbFile == "" {
		dbFile = filepath.Join(app.DataDir, "sqlite", "core.sqlite")
	}
	if dbFile != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
			return err
		}
	}
	db, err := sqlite.Open(dbFile)
	if err != nil {
		return err
	}
	rawSQLDB, err := rawsql.OpenDB(db, rawsql.SQLite)
	if err != nil {
		_ = db.Close()
		return err
	}
	p.SQLitePath = dbFile
	p.SQLiteDB = db
	p.RawSQL = rawSQLDB

	var sOpts search.Options
	if p.opts.SearchOpts != nil {
		sOpts = *p.opts.SearchOpts
	}
	p.Search = search.NewMemory(sOpts)

	app.Health.Register("sqlite", func(ctx context.Context) error {
		return p.SQLiteDB.PingContext(ctx)
	})
	app.Router.Handle(http.MethodGet, "/_packs/data/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":                              "data",
			"sqlite_driver":                     sqlite.DriverName,
			"sqlite_version":                    sqlite.Version,
			"sqlite_path":                       p.SQLitePath,
			"sql_dialects":                      []string{rawsql.MySQL.Name(), rawsql.Postgres.Name(), "sqlite"},
			"expression_indexes_supported":      true,
			"strict_tables_supported":           true,
			"ordered_set_percentiles_supported": true,
			"vectorized_batch_supported":        true,
			"window_exclude_supported":          true,
			"row_value_seek_supported":          true,
			"dpccp_join_optimizer_supported":    true,
			"bloom_hash_join_supported":         true,
			"asof_join_supported":               true,
			"merge_into_supported":              true,
			"morsel_parallel_agg_supported":     true,
			"sql_pgq_graph_path_supported":      true,
			"pg_pipeline_mode_supported":        true,
			"pgoutput_codec_supported":          true,
			"causal_replica_router_supported":   true,
			"aqe_adaptive_join_supported":       true,
			"ivm_incremental_views_supported":   true,
			"pivot_unpivot_supported":           true,
			"qualify_window_supported":          true,
			"lateral_joins_supported":               true,
			"zonemap_column_pruning_supported":      true,
			"eventsource_durable_wal_supported":     true,
			"eventsource_crypto_shred_supported":    true,
			"eventsource_sse_live_tail_supported":   true,
			"tsdb_gorilla_rollups_supported":        true,
			"transactional_outbox_relay_supported":  true,
			"cache_surrogate_key_purge_supported":   true,
		})
	}))

	app.RegisterOperation("data.sqlite_v013_cdc_crdt", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeSQLiteV013VectorizedCDCAndPeritext(ctx, nil)
	})

	wave6Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := ProbeSQLiteV013VectorizedCDCAndPeritext(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/data/sqlite-v013-cdc-crdt", wave6Handler)
	app.Router.Handle(http.MethodPost, "/api/data/sqlite-v013-cdc-crdt", wave6Handler)

	app.RegisterOperation("data.wave7.lakehouse_suite", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeSQLiteV014ParquetRoaringAndLRC(ctx, nil)
	})
	wave7Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := ProbeSQLiteV014ParquetRoaringAndLRC(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/data/sqlite-v014-parquet-roaring-lrc", wave7Handler)
	app.Router.Handle(http.MethodPost, "/api/data/sqlite-v014-parquet-roaring-lrc", wave7Handler)

	app.RegisterOperation("data.wave8.sqlite_olap_fmindex_succinct", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeSQLiteV015OLAPFMIndexAndSuccinct(ctx, nil)
	})
	wave8Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := ProbeSQLiteV015OLAPFMIndexAndSuccinct(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/data/sqlite-v015-olap-fmindex-succinct", wave8Handler)
	app.Router.Handle(http.MethodPost, "/api/data/sqlite-v015-olap-fmindex-succinct", wave8Handler)

	app.RegisterOperation("data.wave9.sqlite_fst_sais_csa_sharding", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeSQLiteV016FSTSAISCSAAndSharding(ctx, nil)
	})
	wave9Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := ProbeSQLiteV016FSTSAISCSAAndSharding(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/data/sqlite-v016-fst-sais-csa-sharding", wave9Handler)
	app.Router.Handle(http.MethodPost, "/api/data/sqlite-v016-fst-sais-csa-sharding", wave9Handler)

	app.RegisterOperation("data.wave10.qualify_lateral_zonemap_text_cqrs", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeSQLiteV017TextCompressionAndCQRSSuite(ctx, nil)
	})
	wave10Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := ProbeSQLiteV017TextCompressionAndCQRSSuite(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/data/wave10-suite", wave10Handler)
	app.Router.Handle(http.MethodPost, "/api/data/wave10-suite", wave10Handler)
	if err := p.attachDistributedQueueAndEvents(app); err != nil {
		return err
	}
	return p.attachTSDBOutboxAndCache(app)
}

// SQLiteV0120ProbeResult summarizes runtime verification of SQLite v0.12.0 STRICT tables,
// covering Expression Indexes (0 table lookups), and ordered-set PERCENTILE_CONT / MEDIAN / MODE.
type SQLiteV0120ProbeResult struct {
	Version                       string  `json:"version"`
	StrictTypeEnforced            bool    `json:"strict_type_enforced"`
	CoveringExprIndexTableLookups int64   `json:"covering_expr_index_table_lookups"`
	PercentileContP50             float64 `json:"percentile_cont_p50"`
	MedianValue                   float64 `json:"median_value"`
	ModeStatus                    string  `json:"mode_status"`
}

// ProbeSQLiteV0120Capabilities exercises SQLite v0.12.0 STRICT table enforcement, Expression Index
// covering scan with 0 table lookups, and ordered-set PERCENTILE_CONT / MEDIAN / MODE on eng.
func ProbeSQLiteV0120Capabilities(ctx context.Context, eng *sqlite.Engine) (*SQLiteV0120ProbeResult, error) {
	if eng == nil {
		return nil, errors.New("data: nil sqlite.Engine")
	}
	ddl := `
		CREATE TABLE IF NOT EXISTS _rawgo_v0120_probe (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			latency_ms REAL NOT NULL,
			status TEXT NOT NULL
		) STRICT;
		DELETE FROM _rawgo_v0120_probe;
		CREATE UNIQUE INDEX IF NOT EXISTS idx_rawgo_v0120_email_lower ON _rawgo_v0120_probe(LOWER(email));
		INSERT INTO _rawgo_v0120_probe (id, email, latency_ms, status) VALUES
			(1, 'Alice@RawGo.DEV', 10.0, 'ok'),
			(2, 'Bob@RawGo.DEV',   20.0, 'ok'),
			(3, 'Carol@RawGo.DEV', 30.0, 'ok'),
			(4, 'Dave@RawGo.DEV',  40.0, 'err');
	`
	if _, err := eng.Exec(ctx, ddl); err != nil {
		return nil, fmt.Errorf("data: probe DDL/seed failed: %w", err)
	}

	// 1. STRICT table type enforcement: non-numeric TEXT into INTEGER/REAL must fail with ErrConstraint.
	_, strictErr := eng.Exec(ctx, `INSERT INTO _rawgo_v0120_probe (id, email, latency_ms, status) VALUES (5, 'Eve@RawGo.DEV', 'not-a-float', 'ok')`)
	strictEnforced := errors.Is(strictErr, sqlite.ErrConstraint)
	if !strictEnforced {
		return nil, fmt.Errorf("data: expected sqlite.ErrConstraint on STRICT table violation, got %v", strictErr)
	}

	// 2. Covering Expression Index lookup must perform 0 table B-tree lookups.
	covRes, err := eng.Query(ctx, `SELECT id, LOWER(email) FROM _rawgo_v0120_probe WHERE LOWER(email) = ?`, "alice@rawgo.dev")
	if err != nil {
		return nil, fmt.Errorf("data: covering expression index query failed: %w", err)
	}
	if len(covRes.Rows) != 1 || covRes.Rows[0][0].Int64() != 1 || covRes.Rows[0][1].Text() != "alice@rawgo.dev" {
		return nil, fmt.Errorf("data: unexpected covering expression index rows: %v", covRes.Rows)
	}
	lookups := eng.TableLookupsLastQuery()
	if lookups != 0 {
		return nil, fmt.Errorf("data: expected 0 table lookups on covering expression index, got %d", lookups)
	}

	// 3. Ordered-set PERCENTILE_CONT, MEDIAN, and MODE.
	qRes, err := eng.Query(ctx, `
		SELECT
			PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY latency_ms ASC),
			MEDIAN(latency_ms),
			MODE() WITHIN GROUP (ORDER BY status ASC)
		FROM _rawgo_v0120_probe
	`)
	if err != nil {
		return nil, fmt.Errorf("data: ordered-set percentile query failed: %w", err)
	}
	if len(qRes.Rows) != 1 {
		return nil, fmt.Errorf("data: expected 1 aggregate row, got %d", len(qRes.Rows))
	}
	p50 := qRes.Rows[0][0].Float64()
	med := qRes.Rows[0][1].Float64()
	modeStatus := qRes.Rows[0][2].Text()
	if math.Abs(p50-25.0) > 1e-9 || math.Abs(med-25.0) > 1e-9 || modeStatus != "ok" {
		return nil, fmt.Errorf("data: unexpected ordered-set results p50=%v median=%v mode=%q", p50, med, modeStatus)
	}

	return &SQLiteV0120ProbeResult{
		Version:                       sqlite.Version,
		StrictTypeEnforced:            true,
		CoveringExprIndexTableLookups: lookups,
		PercentileContP50:             p50,
		MedianValue:                   med,
		ModeStatus:                    modeStatus,
	}, nil
}

func (p *Pack) Start(ctx context.Context) error {
	return p.startOutboxRelayLoop(ctx)
}

func (p *Pack) Shutdown(_ context.Context) error {
	p.stopOutboxRelayLoop()
	if p.TSDB != nil {
		_ = p.TSDB.Close()
	}
	if p.EventStore != nil {
		_ = p.EventStore.Close()
	}
	if p.Search != nil {
		_ = p.Search.Close()
	}
	if p.SQLiteDB != nil {
		return p.SQLiteDB.Close()
	}
	return nil
}
