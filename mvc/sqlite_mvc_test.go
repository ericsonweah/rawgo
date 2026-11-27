package mvc

import (
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestSQLiteManagerV0140DPccpBloomAndAsofJoin(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_SECRET", "sqlite-v0140-mvc-secret-0123456789")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, httptest.NewRequest(http.MethodGet, "/_rawgo/sqlite/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/sqlite/status = %d: %s", rec.Code, rec.Body.String())
	}
	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if status["primitive_version"] != "v0.17.0" ||
		status["dpccp_join_optimizer_supported"] != true ||
		status["bloom_hash_join_supported"] != true ||
		status["asof_join_supported"] != true ||
		status["merge_into_supported"] != true ||
		status["morsel_parallel_agg_supported"] != true ||
		status["sql_pgq_graph_path_supported"] != true {
		t.Fatalf("unexpected /_rawgo/sqlite/status payload: %+v", status)
	}

	aliasRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, aliasRec, httptest.NewRequest(http.MethodGet, "/_sqlite/status", nil))
	if aliasRec.Code != http.StatusOK {
		t.Fatalf("GET /_sqlite/status = %d: %s", aliasRec.Code, aliasRec.Body.String())
	}

	// 1. PlanJoinOrderDP over a 4-relation star/chain graph
	plan, err := app.SQLite.PlanJoinOrderDP(
		[]sqlite.JoinRelationStats{
			{Name: "trades", RowCount: 50000, HasPrimaryKey: true},
			{Name: "accounts", RowCount: 2000, FilterSelectivity: 0.05, HasPrimaryKey: true},
			{Name: "books", RowCount: 100, HasPrimaryKey: true},
			{Name: "desks", RowCount: 20, HasPrimaryKey: true},
		},
		[]sqlite.JoinEdgeSpec{
			{LeftRel: 0, RightRel: 1, LeftIndexed: true, RightIndexed: true},
			{LeftRel: 1, RightRel: 2, LeftIndexed: true, RightIndexed: true},
			{LeftRel: 2, RightRel: 3, LeftIndexed: true, RightIndexed: true},
		},
	)
	if err != nil {
		t.Fatalf("PlanJoinOrderDP: %v", err)
	}
	if plan == nil || len(plan.LeafOrder) != 4 || plan.ConnectedSubgraphsEvaluated < 4 {
		t.Fatalf("unexpected DPccp plan: %+v", plan)
	}

	// 2. ExecuteVectorizedBloomHashJoin
	eng, err := app.SQLite.OpenEngine("v0140_unit.sqlite")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		CREATE TABLE dim_inst (inst_id INTEGER PRIMARY KEY, sym TEXT);
		CREATE TABLE fact_fill (fill_id INTEGER PRIMARY KEY, inst_id INTEGER, qty INTEGER);
		CREATE TABLE quotes (sym TEXT, ts INTEGER, mid REAL);
		CREATE TABLE prints (sym TEXT, ts INTEGER, qty INTEGER);
	`); err != nil {
		t.Fatalf("DDL: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		INSERT INTO dim_inst VALUES (1, 'BTC'), (2, 'ETH');
		INSERT INTO fact_fill VALUES (1, 1, 10), (2, 99, 5), (3, 2, 20), (4, 88, 7), (5, 77, 9);
		INSERT INTO quotes VALUES ('BTC', 100, 65000.0), ('BTC', 200, 65100.0), ('ETH', 150, 3400.0);
		INSERT INTO prints VALUES ('BTC', 150, 2), ('BTC', 250, 3), ('ETH', 120, 4);
	`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	buildBatches, err := eng.ScanTableVectorized(ctx, "dim_inst", []string{"inst_id", "sym"}, 64)
	if err != nil {
		t.Fatalf("ScanTableVectorized(dim_inst): %v", err)
	}
	probeBatches, err := eng.ScanTableVectorized(ctx, "fact_fill", []string{"fill_id", "inst_id", "qty"}, 64)
	if err != nil {
		t.Fatalf("ScanTableVectorized(fact_fill): %v", err)
	}
	joined, bloomStats, err := app.SQLite.ExecuteVectorizedBloomHashJoin(
		buildBatches, 0, probeBatches, 1, []int{1}, []int{2}, 64,
	)
	if err != nil {
		t.Fatalf("ExecuteVectorizedBloomHashJoin: %v", err)
	}
	if len(joined) == 0 || bloomStats.MatchedRows != 2 || bloomStats.BloomFilteredRows == 0 {
		t.Fatalf("unexpected BloomJoinStats: %+v", bloomStats)
	}

	// 3. SQL LEFT ASOF JOIN + ExecuteVectorizedAsofJoin
	qr, err := app.SQLite.QueryAsofJoin(ctx, "v0140_unit.sqlite", `
		SELECT p.sym, p.ts, q.mid
		FROM prints p
		LEFT ASOF JOIN quotes q ON p.sym = q.sym AND p.ts >= q.ts
		ORDER BY p.sym, p.ts
	`)
	if err != nil {
		t.Fatalf("QueryAsofJoin: %v", err)
	}
	if len(qr.Rows) != 3 || qr.Rows[0][2].Float64() != 65000.0 || qr.Rows[1][2].Float64() != 65100.0 || !qr.Rows[2][2].IsNull() {
		t.Fatalf("unexpected LEFT ASOF JOIN rows: %+v", qr.Rows)
	}

	printBatches, err := eng.ScanTableVectorized(ctx, "prints", []string{"sym", "ts", "qty"}, 64)
	if err != nil {
		t.Fatalf("ScanTableVectorized(prints): %v", err)
	}
	quoteBatches, err := eng.ScanTableVectorized(ctx, "quotes", []string{"sym", "ts", "mid"}, 64)
	if err != nil {
		t.Fatalf("ScanTableVectorized(quotes): %v", err)
	}
	asofVec, err := app.SQLite.ExecuteVectorizedAsofJoin(printBatches, quoteBatches, 0, 1, 0, 1, true)
	if err != nil {
		t.Fatalf("ExecuteVectorizedAsofJoin: %v", err)
	}
	if asofVec.RowCount != 3 {
		t.Fatalf("ExecuteVectorizedAsofJoin RowCount = %d, want 3", asofVec.RowCount)
	}

	// 4. SQLite v0.15.0: ExecMergeInto + MorselParallelScanAgg + GraphPathMatch
	if _, err := eng.Exec(ctx, `
		CREATE TABLE positions (acct TEXT PRIMARY KEY, qty INTEGER NOT NULL) STRICT;
		CREATE TABLE delta_fills (acct TEXT NOT NULL, delta INTEGER NOT NULL) STRICT;
		INSERT INTO positions VALUES ('A1', 100), ('A2', 50);
		INSERT INTO delta_fills VALUES ('A1', 25), ('A2', -50), ('A3', 75);
		CREATE TABLE corridors (id INTEGER PRIMARY KEY, src TEXT NOT NULL, dst TEXT NOT NULL, cap_minor INTEGER NOT NULL, fee_bps INTEGER NOT NULL) STRICT;
		INSERT INTO corridors VALUES (1, 'N1', 'N2', 500000, 3), (2, 'N2', 'N3', 400000, 2), (3, 'N1', 'N3', 200000, 9);
	`); err != nil {
		t.Fatalf("v0.15.0 DDL/seed: %v", err)
	}
	mergeRes, err := app.SQLite.ExecMergeInto(ctx, "v0140_unit.sqlite", `
		MERGE INTO positions p
		USING delta_fills d ON p.acct = d.acct
		WHEN MATCHED AND p.qty + d.delta = 0 THEN DELETE
		WHEN MATCHED THEN UPDATE SET qty = p.qty + d.delta
		WHEN NOT MATCHED THEN INSERT (acct, qty) VALUES (d.acct, d.delta)
		RETURNING p.acct, p.qty
	`)
	if err != nil || len(mergeRes.Rows) != 3 {
		t.Fatalf("ExecMergeInto RETURNING failed: res=%+v err=%v", mergeRes, err)
	}
	morselRes, err := app.SQLite.MorselParallelScanAgg(
		ctx,
		"v0140_unit.sqlite",
		sqlite.MorselParallelConfig{
			Table:        "positions",
			GroupColumns: []string{"acct"},
			MorselSize:   1,
			Workers:      2,
		},
		[]sqlite.MorselAggSpec{{Op: "SUM", Column: "qty", Alias: "total_qty"}},
	)
	if err != nil || !morselRes.ParityVerified || morselRes.GroupCount != 2 {
		t.Fatalf("MorselParallelScanAgg failed: res=%+v err=%v", morselRes, err)
	}
	pgqRep, err := app.SQLite.GraphPathMatch(
		ctx,
		"v0140_unit.sqlite",
		sqlite.GraphEdgeSpec{
			EdgeTable:    "corridors",
			EdgeIDColumn: "id",
			SrcColumn:    "src",
			DstColumn:    "dst",
			AmountColumn: "cap_minor",
			FeeBpsColumn: "fee_bps",
		},
		sqlite.GraphPathQuery{
			SrcVertex: "N1",
			DstVertex: "N3",
			MinHops:   1,
			MaxHops:   3,
		},
	)
	if err != nil || len(pgqRep.Matches) != 2 || pgqRep.MinFeePath == nil || pgqRep.MinFeePath.TotalFeeBps != 5 {
		t.Fatalf("GraphPathMatch failed: rep=%+v err=%v", pgqRep, err)
	}
}
