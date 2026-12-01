package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func cmdSQLiteInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sqlite-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "Path to SQLite3 database file to inspect")
	query := fs.String("query", "", "Optional read-only SQL query to run against --file")
	selfTest := fs.Bool("self-test", false, "Run pure-Go SQLite3 B-Tree, database/sql & /usr/bin/sqlite3 interop self-test")
	asJSON := fs.Bool("json", false, "Emit report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		return runSQLiteInspectSelfTest(stdout, stderr, *asJSON)
	}

	if strings.TrimSpace(*file) == "" {
		fmt.Fprintln(stderr, "sqlite-inspect: specify --file <path> or --self-test")
		return 2
	}

	rep, err := sqlite.InspectFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect FAILED: %v\n", err)
		return 1
	}

	var qRes *sqlite.QueryResult
	if strings.TrimSpace(*query) != "" {
		eng, oerr := sqlite.OpenEngine(*file)
		if oerr != nil {
			fmt.Fprintf(stderr, "sqlite-inspect open FAILED: %v\n", oerr)
			return 1
		}
		defer eng.Close()
		qr, qerr := eng.Query(context.Background(), *query)
		if qerr != nil {
			fmt.Fprintf(stderr, "sqlite-inspect query FAILED: %v\n", qerr)
			return 1
		}
		qRes = qr
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		out := map[string]any{
			"report": rep,
		}
		if qRes != nil {
			out["query_result"] = qRes
		}
		_ = enc.Encode(out)
		return 0
	}

	fmt.Fprintf(stdout, "sqlite-inspect OK: file=%s size=%d pages=%d page_size=%d journal_mode=%s wal_frames=%d tables=%d indexes=%d triggers=%d views=%d virtual_tables=%d integrity_ok=%v\n",
		rep.Path, rep.FileSizeBytes, rep.PageCount, rep.Header.PageSize, rep.JournalMode, rep.WALFrameCount, len(rep.Tables), len(rep.Indexes), len(rep.Triggers), len(rep.Views), len(rep.VirtualTables), rep.IntegrityOK)
	return 0
}

func runSQLiteInspectSelfTest(stdout, stderr io.Writer, asJSON bool) int {
	tmpDir, err := os.MkdirTemp("", "rawgo-sqlite-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test FAILED mkdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "ledger_check.sqlite")
	archivePath := filepath.Join(tmpDir, "ledger_archive.sqlite")
	sqlDB, err := sqlite.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test Open FAILED: %v\n", err)
		return 1
	}

	ctx := context.Background()
	var jMode string
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&jMode); err != nil || !strings.EqualFold(jMode, "wal") {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test PRAGMA journal_mode=WAL FAILED: mode=%q err=%v\n", jMode, err)
		return 1
	}
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test PRAGMA foreign_keys=ON FAILED: %v\n", err)
		return 1
	}

	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE customers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			slug TEXT NOT NULL UNIQUE
		);
		CREATE TABLE invoices (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			customer_id INTEGER NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
			code TEXT NOT NULL UNIQUE,
			amount_cents INTEGER NOT NULL
		);
		CREATE TABLE invoice_audit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			invoice_code TEXT NOT NULL,
			amount_cents INTEGER NOT NULL
		);
		CREATE INDEX idx_invoices_amount ON invoices (amount_cents);
		ALTER TABLE invoices ADD COLUMN region TEXT DEFAULT 'us-east';
		CREATE VIRTUAL TABLE invoice_fts USING fts5(code, memo, tokenize = 'porter');
		CREATE TRIGGER trg_invoices_audit AFTER INSERT ON invoices BEGIN
			INSERT INTO invoice_audit (invoice_code, amount_cents) VALUES (NEW.code, NEW.amount_cents);
			INSERT INTO invoice_fts (rowid, code, memo) VALUES (NEW.id, NEW.code, 'settlement deployment ' || NEW.region);
		END;
		CREATE VIEW v_high_value_invoices AS SELECT code, amount_cents, region FROM invoices WHERE amount_cents >= 20000;
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test DDL/ALTER/TRIGGER/FTS5 FAILED: %v\n", err)
		return 1
	}

	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO customers (slug) VALUES ('acme'), ('globex')`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test seed customers FAILED: %v\n", err)
		return 1
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test BeginTx FAILED: %v\n", err)
		return 1
	}
	for i := 1; i <= 250; i++ {
		custID := 1 + (i % 2)
		if _, err := tx.ExecContext(ctx, `INSERT INTO invoices (customer_id, code, amount_cents) VALUES (?, ?, ?)`,
			custID, fmt.Sprintf("INV-%04d", i), i*100); err != nil {
			_ = tx.Rollback()
			_ = sqlDB.Close()
			fmt.Fprintf(stderr, "sqlite-inspect self-test INSERT FAILED: %v\n", err)
			return 1
		}
	}
	if err := tx.Commit(); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test Commit FAILED: %v\n", err)
		return 1
	}

	// Verify CTE + Window function evaluation on WAL database
	var topCode, topRegion string
	var topRank int
	if err := sqlDB.QueryRowContext(ctx, `
		WITH ranked AS (
			SELECT code, region, DENSE_RANK() OVER (ORDER BY amount_cents DESC) AS rnk
			FROM invoices
		)
		SELECT code, region, rnk FROM ranked WHERE rnk = 1
	`).Scan(&topCode, &topRegion, &topRank); err != nil || topCode != "INV-0250" || topRegion != "us-east" || topRank != 1 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test CTE/Window FAILED: code=%q region=%q rnk=%d err=%v\n", topCode, topRegion, topRank, err)
		return 1
	}

	// Verify v0.3.0 Trigger + FTS5 Porter stemming + View + ATTACH DATABASE cross-DB JOIN
	var auditCount, ftsHits, viewCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM invoice_audit`).Scan(&auditCount); err != nil || auditCount != 250 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test Trigger audit FAILED: count=%d err=%v\n", auditCount, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM invoice_fts WHERE invoice_fts MATCH 'deploying AND settlement'`).Scan(&ftsHits); err != nil || ftsHits != 250 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test FTS5 MATCH FAILED: hits=%d err=%v\n", ftsHits, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM v_high_value_invoices`).Scan(&viewCount); err != nil || viewCount != 51 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test View FAILED: count=%d err=%v\n", viewCount, err)
		return 1
	}

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test Conn FAILED: %v\n", err)
		return 1
	}
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS archive_db`, archivePath); err != nil {
		_ = conn.Close()
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test ATTACH DATABASE FAILED: %v\n", err)
		return 1
	}
	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE archive_db.settled_invoices (code TEXT PRIMARY KEY, amount_cents INTEGER NOT NULL);
		INSERT INTO archive_db.settled_invoices (code, amount_cents)
		SELECT code, amount_cents FROM main.invoices WHERE amount_cents >= 20000;
	`); err != nil {
		_ = conn.Close()
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test cross-DB INSERT FAILED: %v\n", err)
		return 1
	}
	var joinedCount int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM main.invoices m
		INNER JOIN archive_db.settled_invoices a ON m.code = a.code
	`).Scan(&joinedCount); err != nil || joinedCount != 51 {
		_ = conn.Close()
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test cross-DB JOIN FAILED: count=%d err=%v\n", joinedCount, err)
		return 1
	}
	if _, err := conn.ExecContext(ctx, `DETACH DATABASE archive_db`); err != nil {
		_ = conn.Close()
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test DETACH DATABASE FAILED: %v\n", err)
		return 1
	}
	_ = conn.Close()

	// Verify v0.4.0 WITHOUT ROWID clustered Index B-Tree, JSON TVFs (json_each/json_tree/->>), and 2D R-Tree spatial index
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE tenant_policies (
			tenant_slug TEXT,
			policy_ver INTEGER,
			doc_json TEXT NOT NULL,
			PRIMARY KEY (tenant_slug, policy_ver DESC)
		) WITHOUT ROWID;
		CREATE VIRTUAL TABLE depot_bounds USING rtree(id, min_lat, max_lat, min_lon, max_lon);
		INSERT INTO tenant_policies (tenant_slug, policy_ver, doc_json) VALUES
			('acme', 2, '{"tier":"enterprise","scopes":["audit","rtree"]}'),
			('acme', 1, '{"tier":"starter","scopes":["audit"]}');
		INSERT INTO depot_bounds (id, min_lat, max_lat, min_lon, max_lon) VALUES
			(1, 37.70, 37.82, -122.52, -122.38),
			(2, 40.70, 40.82, -74.05, -73.92);
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.4.0 DDL/seed FAILED: %v\n", err)
		return 1
	}
	var acmeTier, acmeScopes string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT p.doc_json ->> '$.tier', json_group_array(j.value)
		FROM tenant_policies AS p, json_each(p.doc_json, '$.scopes') AS j
		WHERE p.tenant_slug = 'acme' AND p.policy_ver = 2
		GROUP BY p.doc_json
	`).Scan(&acmeTier, &acmeScopes); err != nil || acmeTier != "enterprise" || acmeScopes != `["audit","rtree"]` {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test WITHOUT ROWID + json_each FAILED: tier=%q scopes=%s err=%v\n", acmeTier, acmeScopes, err)
		return 1
	}
	var sfoHits int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM depot_bounds
		WHERE max_lat >= 37.75 AND min_lat <= 37.79 AND max_lon >= -122.45 AND min_lon <= -122.40
	`).Scan(&sfoHits); err != nil || sfoHits != 1 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test R-Tree spatial query FAILED: hits=%d err=%v\n", sfoHits, err)
		return 1
	}

	// Verify v0.5.0 GENERATED ALWAYS AS (...) VIRTUAL & STORED columns + ANALYZE sqlite_stat1 + VACUUM INTO snapshot
	snapshotPath := filepath.Join(tmpDir, "ledger_hot_snapshot.sqlite")
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE fee_quotes (
			id INTEGER PRIMARY KEY,
			principal_cents INTEGER NOT NULL,
			rate_bps INTEGER NOT NULL,
			fee_cents INTEGER GENERATED ALWAYS AS ((principal_cents * rate_bps) / 10000) STORED,
			total_cents INTEGER GENERATED ALWAYS AS (principal_cents + fee_cents) VIRTUAL
		);
		CREATE INDEX idx_fee_quotes_total ON fee_quotes(total_cents);
		INSERT INTO fee_quotes (id, principal_cents, rate_bps) VALUES (1, 100000, 250), (2, 240000, 150);
		ANALYZE;
		VACUUM INTO ?;
	`, snapshotPath); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.5.0 GENERATED/ANALYZE/VACUUM INTO FAILED: %v\n", err)
		return 1
	}
	var quoteID, quoteTotal, statCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT id, total_cents FROM fee_quotes WHERE total_cents = 102500`).Scan(&quoteID, &quoteTotal); err != nil || quoteID != 1 || quoteTotal != 102500 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.5.0 generated column query FAILED: id=%d total=%d err=%v\n", quoteID, quoteTotal, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_stat1`).Scan(&statCount); err != nil || statCount == 0 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.5.0 sqlite_stat1 FAILED: count=%d err=%v\n", statCount, err)
		return 1
	}

	// Verify v0.6.0 Partial Indexes (WHERE ...), Expression Indexes, Covering Index-Only Scans, and Window EXCLUDE / CUME_DIST
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE settlement_orders (
			id INTEGER PRIMARY KEY,
			tenant_slug TEXT NOT NULL,
			status TEXT NOT NULL,
			amount_cents INTEGER NOT NULL
		);
		CREATE UNIQUE INDEX idx_settlement_pending_tenant ON settlement_orders(tenant_slug) WHERE status = 'pending';
		CREATE INDEX idx_settlement_lower_tenant ON settlement_orders(LOWER(tenant_slug));
		CREATE INDEX idx_settlement_covering ON settlement_orders(tenant_slug, amount_cents);
		INSERT INTO settlement_orders (id, tenant_slug, status, amount_cents) VALUES
			(1, 'Acme', 'pending', 1000),
			(2, 'Acme', 'settled', 2500),
			(3, 'Acme', 'settled', 4000),
			(4, 'Globex', 'pending', 3000);
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.6.0 DDL/seed FAILED: %v\n", err)
		return 1
	}
	var eqpId, eqpParent, eqpNotUsed int
	var eqpDetail string
	if err := sqlDB.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT amount_cents FROM settlement_orders WHERE tenant_slug = 'Acme'`).Scan(&eqpId, &eqpParent, &eqpNotUsed, &eqpDetail); err != nil || !strings.Contains(eqpDetail, "COVERING INDEX") {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.6.0 COVERING INDEX plan FAILED: detail=%q err=%v\n", eqpDetail, err)
		return 1
	}
	var exprMatches int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM settlement_orders WHERE LOWER(tenant_slug) = 'acme'`).Scan(&exprMatches); err != nil || exprMatches != 3 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.6.0 expression index query FAILED: count=%d err=%v\n", exprMatches, err)
		return 1
	}
	var cumeDist float64
	var neighborSum int64
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT CUME_DIST() OVER (ORDER BY amount_cents),
		       SUM(amount_cents) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW)
		FROM settlement_orders
		ORDER BY id
		LIMIT 1 OFFSET 1
	`).Scan(&cumeDist, &neighborSum); err != nil || neighborSum != 5000 || cumeDist <= 0 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.6.0 CUME_DIST/EXCLUDE FAILED: cume=%v sum=%d err=%v\n", cumeDist, neighborSum, err)
		return 1
	}
	// Verify v0.7.0 Cost-Based Multi-Table Join Reordering (ANALYZE sqlite_stat1), CROSS JOIN Pinning,
	// INDEXED BY / NOT INDEXED Hints, and GROUPS Window Frames (GROUPS BETWEEN ... EXCLUDE TIES)
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE fx_corridors (
			corridor_code TEXT PRIMARY KEY,
			settlement_rail TEXT NOT NULL
		);
		INSERT INTO fx_corridors (corridor_code, settlement_rail) VALUES
			('EURUSD', 'CLS_PVP'), ('GBPUSD', 'CLS_PVP'), ('USDJPY', 'CLS_PVP');
		CREATE TABLE fx_blotter (
			id INTEGER PRIMARY KEY,
			corridor_code TEXT NOT NULL,
			tier_rank INTEGER NOT NULL,
			pnl_bps INTEGER NOT NULL
		);
		CREATE INDEX idx_fx_blotter_corridor ON fx_blotter(corridor_code);
		INSERT INTO fx_blotter (id, corridor_code, tier_rank, pnl_bps) VALUES
			(1, 'EURUSD', 10, 12),
			(2, 'EURUSD', 10, 18),
			(3, 'GBPUSD', 20, 25),
			(4, 'USDJPY', 30, 9);
		ANALYZE;
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.7.0 DDL/ANALYZE FAILED: %v\n", err)
		return 1
	}
	var hintedPnL, groupsBandSum int64
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(b.pnl_bps), 0)
		FROM fx_blotter b INDEXED BY idx_fx_blotter_corridor
		INNER JOIN fx_corridors c ON c.corridor_code = b.corridor_code
		WHERE b.corridor_code = 'EURUSD' AND c.settlement_rail = 'CLS_PVP'
	`).Scan(&hintedPnL); err != nil || hintedPnL != 30 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.7.0 INDEXED BY + JOIN FAILED: sum=%d err=%v\n", hintedPnL, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT SUM(pnl_bps) OVER (
			ORDER BY tier_rank
			GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING
			EXCLUDE TIES
		)
		FROM fx_blotter
		ORDER BY id
		LIMIT 1
	`).Scan(&groupsBandSum); err != nil || groupsBandSum != 37 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.7.0 GROUPS window EXCLUDE TIES FAILED: sum=%d err=%v\n", groupsBandSum, err)
		return 1
	}

	// Verify v0.8.0 sqlite_stat4 multi-column sample histograms, AUTOMATIC COVERING INDEX transient join lookup,
	// and FTS5 UNINDEXED columns + NEAR(...) proximity + '^' anchor + integrity-check/optimize commands.
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE treasury_desk_tags (
			tag_code TEXT NOT NULL,
			desk_label TEXT NOT NULL
		);
		CREATE VIRTUAL TABLE deal_commentary_fts USING fts5(
			corridor,
			commentary,
			internal_audit_tag UNINDEXED
		);
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 DDL FAILED: %v\n", err)
		return 1
	}
	for i := 1; i <= 80; i++ {
		code := fmt.Sprintf("TAG_%03d", i)
		if i == 1 {
			code = "EURUSD"
		} else if i == 2 {
			code = "GBPUSD"
		} else if i == 3 {
			code = "USDJPY"
		}
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO treasury_desk_tags (tag_code, desk_label) VALUES (?, ?)`,
			code, fmt.Sprintf("G10-DESK-%02d", i)); err != nil {
			_ = sqlDB.Close()
			fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 seed treasury_desk_tags FAILED: %v\n", err)
			return 1
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO deal_commentary_fts (rowid, corridor, commentary, internal_audit_tag) VALUES
			(1, 'CLS EURUSD', 'CLS atomic settlement clearing window confirmed', 'SECRET_AUDIT_ONLY_991'),
			(2, 'CLS GBPUSD', 'London bilateral liquidity sweep completed', 'SECRET_AUDIT_ONLY_992');
		INSERT INTO deal_commentary_fts(deal_commentary_fts) VALUES ('integrity-check');
		INSERT INTO deal_commentary_fts(deal_commentary_fts) VALUES ('optimize');
		ANALYZE;
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 FTS5/ANALYZE FAILED: %v\n", err)
		return 1
	}
	var stat4Count, ftsNearHits, ftsAnchorHits, ftsUnindexedHits int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_stat4`).Scan(&stat4Count); err != nil || stat4Count == 0 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 sqlite_stat4 FAILED: count=%d err=%v\n", stat4Count, err)
		return 1
	}
	autoRows, err := sqlDB.QueryContext(ctx, `
		EXPLAIN QUERY PLAN
		SELECT b.id, t.desk_label
		FROM fx_blotter b
		CROSS JOIN treasury_desk_tags t
		WHERE t.tag_code = b.corridor_code
	`)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 EXPLAIN AUTOMATIC COVERING INDEX FAILED: %v\n", err)
		return 1
	}
	sawAutoIdx := false
	for autoRows.Next() {
		var sID, sParent, sUnused int
		var sDetail string
		if scanErr := autoRows.Scan(&sID, &sParent, &sUnused, &sDetail); scanErr == nil && strings.Contains(sDetail, "AUTOMATIC COVERING INDEX") {
			sawAutoIdx = true
		}
	}
	_ = autoRows.Close()
	if !sawAutoIdx {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 expected AUTOMATIC COVERING INDEX in EXPLAIN QUERY PLAN\n")
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM deal_commentary_fts WHERE deal_commentary_fts MATCH 'NEAR(atomic window, 3)'`).Scan(&ftsNearHits); err != nil || ftsNearHits != 1 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 FTS5 NEAR FAILED: hits=%d err=%v\n", ftsNearHits, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM deal_commentary_fts WHERE deal_commentary_fts MATCH '^CLS'`).Scan(&ftsAnchorHits); err != nil || ftsAnchorHits != 2 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 FTS5 ^ anchor FAILED: hits=%d err=%v\n", ftsAnchorHits, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM deal_commentary_fts WHERE deal_commentary_fts MATCH 'SECRET_AUDIT_ONLY_991'`).Scan(&ftsUnindexedHits); err != nil || ftsUnindexedHits != 0 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.8.0 FTS5 UNINDEXED leak FAILED: hits=%d err=%v\n", ftsUnindexedHits, err)
		return 1
	}

	// Verify v0.9.0 Binary JSONB wire format & functions, Streaming Sort-Merge Equi-Join (MERGE JOIN),
	// Bloom-Filter Hash Semi/Anti-Joins (including 3-valued NULL NOT IN), sqlite_dbpage, VerifyPageChecksums,
	// and PRAGMA auto_vacuum = INCREMENTAL + PRAGMA incremental_vacuum.
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE treasury_jsonb_docs (
			id INTEGER PRIMARY KEY,
			doc_bin BLOB NOT NULL
		);
		INSERT INTO treasury_jsonb_docs (id, doc_bin) VALUES
			(1, jsonb_set(jsonb('{"desk":"FX-G10","limits":{"eur":2500000},"active":true}'), '$.limits.usd', 5000000));
		CREATE TABLE sanctioned_bics (bic TEXT);
		INSERT INTO sanctioned_bics (bic) VALUES ('SANCTIONED01'), (NULL);
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 JSONB/anti-join DDL FAILED: %v\n", err)
		return 1
	}
	var jsonbDesk string
	var jsonbUSDLmt, jsonbValidStrict int64
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT doc_bin ->> '$.desk', jsonb_extract(doc_bin, '$.limits.usd'), json_valid(doc_bin, 8)
		FROM treasury_jsonb_docs WHERE id = 1
	`).Scan(&jsonbDesk, &jsonbUSDLmt, &jsonbValidStrict); err != nil || jsonbDesk != "FX-G10" || jsonbUSDLmt != 5000000 || jsonbValidStrict != 1 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 JSONB query FAILED: desk=%q usd=%d valid=%d err=%v\n", jsonbDesk, jsonbUSDLmt, jsonbValidStrict, err)
		return 1
	}
	var nullNotInCount, notExistsCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fx_corridors WHERE corridor_code NOT IN (SELECT bic FROM sanctioned_bics)`).Scan(&nullNotInCount); err != nil || nullNotInCount != 0 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 NULL-aware NOT IN anti-join FAILED: count=%d err=%v\n", nullNotInCount, err)
		return 1
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fx_corridors c WHERE NOT EXISTS (SELECT 1 FROM sanctioned_bics s WHERE s.bic = c.corridor_code)`).Scan(&notExistsCount); err != nil || notExistsCount != 3 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 NOT EXISTS anti-join FAILED: count=%d err=%v\n", notExistsCount, err)
		return 1
	}
	mergeConn, err := sqlDB.Conn(ctx)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 mergeConn FAILED: %v\n", err)
		return 1
	}
	_, _ = mergeConn.ExecContext(ctx, `PRAGMA prefer_merge_join = ON`)
	mergePlanRows, err := mergeConn.QueryContext(ctx, `
		EXPLAIN QUERY PLAN
		SELECT b.id, c.settlement_rail
		FROM fx_blotter b
		INNER JOIN fx_corridors c ON c.corridor_code = b.corridor_code
	`)
	if err != nil {
		_ = mergeConn.Close()
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 EXPLAIN MERGE JOIN FAILED: %v\n", err)
		return 1
	}
	sawMergeJoin := false
	for mergePlanRows.Next() {
		var mID, mParent, mUnused int
		var mDetail string
		if mergePlanRows.Scan(&mID, &mParent, &mUnused, &mDetail) == nil && strings.Contains(mDetail, "MERGE JOIN") {
			sawMergeJoin = true
		}
	}
	_ = mergePlanRows.Close()
	_, _ = mergeConn.ExecContext(ctx, `PRAGMA prefer_merge_join = OFF`)
	_ = mergeConn.Close()
	if !sawMergeJoin {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 expected MERGE JOIN in EXPLAIN QUERY PLAN\n")
		return 1
	}
	var pageOneHeader []byte
	if err := sqlDB.QueryRowContext(ctx, `SELECT substr(data, 1, 15) FROM sqlite_dbpage WHERE pgno = 1`).Scan(&pageOneHeader); err != nil || string(pageOneHeader) != "SQLite format 3" {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 sqlite_dbpage FAILED: hdr=%q err=%v\n", string(pageOneHeader), err)
		return 1
	}

	// Verify v0.10.0 PostgreSQL / SQLite 3.33+ UPDATE ... FROM ... RETURNING on sqlDB
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE umr_im_rates (asset_class TEXT PRIMARY KEY, simm_bps INTEGER NOT NULL);
		INSERT INTO umr_im_rates (asset_class, simm_bps) VALUES ('FX', 400), ('IR', 150);
		CREATE TABLE umr_im_positions (id INTEGER PRIMARY KEY, asset_class TEXT NOT NULL, notional_minor INTEGER NOT NULL, im_minor INTEGER NOT NULL DEFAULT 0);
		INSERT INTO umr_im_positions (id, asset_class, notional_minor) VALUES (1, 'FX', 1000000), (2, 'IR', 2000000);
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 UPDATE FROM DDL FAILED: %v\n", err)
		return 1
	}
	updRows, err := sqlDB.QueryContext(ctx, `
		UPDATE umr_im_positions AS p
		SET im_minor = (p.notional_minor * r.simm_bps) / 10000
		FROM umr_im_rates AS r
		WHERE r.asset_class = p.asset_class
		RETURNING p.id, p.im_minor
	`)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 UPDATE FROM RETURNING FAILED: %v\n", err)
		return 1
	}
	var totalReturningIM int64
	var returningCount int
	for updRows.Next() {
		var pid, pim int64
		if sErr := updRows.Scan(&pid, &pim); sErr == nil {
			returningCount++
			totalReturningIM += pim
		}
	}
	_ = updRows.Close()
	if returningCount != 2 || totalReturningIM != 70000 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 UPDATE FROM RETURNING mismatch: rows=%d im=%d\n", returningCount, totalReturningIM)
		return 1
	}

	// Verify v0.11.0 R*-Tree +aux payload columns, rtree_knn TVF, rtree_circle geometry, and GROUP BY ROLLUP / GROUPING(...)
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE VIRTUAL TABLE hub_spatial USING rtree(id, min_lat, max_lat, min_lon, max_lon, +hub_code, +tier);
		INSERT INTO hub_spatial (id, min_lat, max_lat, min_lon, max_lon, hub_code, tier) VALUES
			(10, 51.50, 51.52, -0.10, -0.08, 'LDN-CLS', 'tier-1'),
			(20, 40.70, 40.72, -74.02, -74.00, 'NYC-FED', 'tier-1'),
			(30, 35.67, 35.69, 139.75, 139.77, 'TYO-BOJ', 'tier-1');
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 R*-Tree +aux DDL/seed FAILED: %v\n", err)
		return 1
	}
	var nearestID int64
	var nearestHub string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT s.id, s.hub_code
		FROM rtree_knn('hub_spatial', 51.51, -0.09, 2) AS k
		INNER JOIN hub_spatial AS s ON s.id = k.rowid
		ORDER BY k.distance ASC LIMIT 1
	`).Scan(&nearestID, &nearestHub); err != nil || nearestID != 10 || nearestHub != "LDN-CLS" {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 rtree_knn +aux FAILED: id=%d hub=%q err=%v\n", nearestID, nearestHub, err)
		return 1
	}
	var rollupGrandTotal int64
	var rollupMask int64
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT GROUPING(tenant_slug, status) AS gmask, SUM(amount_cents) AS total_cents
		FROM settlement_orders
		GROUP BY ROLLUP(tenant_slug, status)
		HAVING GROUPING(tenant_slug, status) = 3
	`).Scan(&rollupMask, &rollupGrandTotal); err != nil || rollupMask != 3 || rollupGrandTotal <= 0 {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 GROUP BY ROLLUP FAILED: mask=%d total=%d err=%v\n", rollupMask, rollupGrandTotal, err)
		return 1
	}

	// Verify v0.12.0 STRICT table enforcement, Expression Index (EXPLAIN QUERY PLAN + 0 table lookups), and ordered-set PERCENTILE_CONT / MEDIAN / MODE
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE strict_audit_v0120 (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			latency_ms REAL NOT NULL,
			tier TEXT NOT NULL
		) STRICT;
		CREATE UNIQUE INDEX idx_strict_audit_lower_email ON strict_audit_v0120((LOWER(email)));
		INSERT INTO strict_audit_v0120 VALUES
			(1, 'Alice@RawGo.IO', 10.0, 'gold'),
			(2, 'Bob@RawGo.IO', 20.0, 'gold'),
			(3, 'Carol@RawGo.IO', 30.0, 'silver'),
			(4, 'Dave@RawGo.IO', 40.0, 'gold');
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.12.0 STRICT / Expression Index DDL FAILED: %v\n", err)
		return 1
	}
	if _, strictErr := sqlDB.ExecContext(ctx, `INSERT INTO strict_audit_v0120 VALUES ('not-an-int', 'err@rawgo.io', 5.0, 'gold')`); strictErr == nil {
		_ = sqlDB.Close()
		fmt.Fprintln(stderr, "sqlite-inspect self-test v0.12.0 STRICT table failed to reject text in INTEGER column")
		return 1
	}
	eqpRows, err := sqlDB.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT id, LOWER(email) FROM strict_audit_v0120 WHERE LOWER(email) = 'alice@rawgo.io'`)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.12.0 EXPLAIN QUERY PLAN FAILED: %v\n", err)
		return 1
	}
	usedExprIdx := false
	for eqpRows.Next() {
		var idCol, parentCol, notUsedCol int
		var detail string
		if sErr := eqpRows.Scan(&idCol, &parentCol, &notUsedCol, &detail); sErr == nil {
			if strings.Contains(detail, "idx_strict_audit_lower_email") {
				usedExprIdx = true
			}
		}
	}
	_ = eqpRows.Close()
	if !usedExprIdx {
		_ = sqlDB.Close()
		fmt.Fprintln(stderr, "sqlite-inspect self-test v0.12.0 EXPLAIN QUERY PLAN did not use idx_strict_audit_lower_email")
		return 1
	}
	var p50Cont, medLatency float64
	var modeTier string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT
			PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY latency_ms ASC),
			MEDIAN(latency_ms),
			MODE() WITHIN GROUP (ORDER BY tier ASC)
		FROM strict_audit_v0120
	`).Scan(&p50Cont, &medLatency, &modeTier); err != nil || math.Abs(p50Cont-25.0) > 1e-9 || math.Abs(medLatency-25.0) > 1e-9 || modeTier != "gold" {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.12.0 PERCENTILE_CONT/MEDIAN/MODE FAILED: p50=%v med=%v mode=%q err=%v\n", p50Cont, medLatency, modeTier, err)
		return 1
	}

	// Re-snapshot after v0.6.0..v0.12.0 schema & data so snapshotPath includes all indexes, STRICT tables, expression indexes, JSONB, R*-Tree +aux, stat1 & stat4 rows!
	_ = os.Remove(snapshotPath)
	if _, err := sqlDB.ExecContext(ctx, `VACUUM INTO ?`, snapshotPath); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.9.0 VACUUM INTO FAILED: %v\n", err)
		return 1
	}

	// Checkpoint WAL before closing so /usr/bin/sqlite3 can inspect cleanly without residual -wal if desired
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test wal_checkpoint FAILED: %v\n", err)
		return 1
	}
	_ = sqlDB.Close()

	// Verify 0 table lookups on covering expression index via Engine.TableLookupsLastQuery()
	v120Eng, err := sqlite.OpenEngine(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.12.0 OpenEngine(dbPath) FAILED: %v\n", err)
		return 1
	}
	exprRes, err := v120Eng.Query(ctx, `SELECT id, LOWER(email) FROM strict_audit_v0120 WHERE LOWER(email) = ?`, "alice@rawgo.io")
	lookups := v120Eng.TableLookupsLastQuery()
	_ = v120Eng.Close()
	if err != nil || len(exprRes.Rows) != 1 || exprRes.Rows[0][0].Int64() != 1 || lookups != 0 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.12.0 covering expression index FAILED: rows=%+v lookups=%d err=%v\n", exprRes, lookups, err)
		return 1
	}

	// Verify incremental auto-vacuum & VerifyPageChecksums on an on-disk database
	incPath := filepath.Join(tmpDir, "incremental_vacuum_check.sqlite")
	incEng, err := sqlite.OpenEngine(incPath)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test OpenEngine(incPath) FAILED: %v\n", err)
		return 1
	}
	if _, err := incEng.Exec(ctx, `
		PRAGMA auto_vacuum = INCREMENTAL;
		CREATE TABLE transient_blobs (id INTEGER PRIMARY KEY, payload TEXT NOT NULL);
	`); err != nil {
		_ = incEng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test auto_vacuum=INCREMENTAL DDL FAILED: %v\n", err)
		return 1
	}
	bigText := strings.Repeat("RAWGO-V090-PTRMAP-", 140)
	for i := 1; i <= 80; i++ {
		if _, err := incEng.Exec(ctx, `INSERT INTO transient_blobs (id, payload) VALUES (?, ?)`, i, bigText); err != nil {
			_ = incEng.Close()
			fmt.Fprintf(stderr, "sqlite-inspect self-test seed transient_blobs FAILED: %v\n", err)
			return 1
		}
	}
	stBefore, _ := os.Stat(incPath)
	if _, err := incEng.Exec(ctx, `DELETE FROM transient_blobs WHERE id > 5; PRAGMA incremental_vacuum;`); err != nil {
		_ = incEng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test PRAGMA incremental_vacuum FAILED: %v\n", err)
		return 1
	}
	csumRep, err := incEng.VerifyPageChecksums(ctx)
	_ = incEng.Close()
	if err != nil || !csumRep.IntegrityOK || csumRep.MerkleRootSHA256 == "" || csumRep.AutoVacuumMode != "incremental" {
		fmt.Fprintf(stderr, "sqlite-inspect self-test VerifyPageChecksums FAILED: rep=%+v err=%v\n", csumRep, err)
		return 1
	}
	stAfter, _ := os.Stat(incPath)
	if stBefore == nil || stAfter == nil || stAfter.Size() >= stBefore.Size() {
		fmt.Fprintf(stderr, "sqlite-inspect self-test expected incremental_vacuum to shrink file (%v -> %v)\n", stBefore, stAfter)
		return 1
	}

	// Verify v0.10.0 Binary Session Changeset / Patchset Replication & AES-256-GCM + HKDF-SHA-256 Encrypted Pages
	replSrc, err := sqlite.OpenEngine(":memory:")
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 replSrc OpenEngine FAILED: %v\n", err)
		return 1
	}
	replDst, err := sqlite.OpenEngine(":memory:")
	if err != nil {
		_ = replSrc.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 replDst OpenEngine FAILED: %v\n", err)
		return 1
	}
	const replSchema = `CREATE TABLE ledger_balances (acct TEXT PRIMARY KEY, minor INTEGER NOT NULL); INSERT INTO ledger_balances VALUES ('USD-VOSTRO', 500000);`
	if _, err := replSrc.Exec(ctx, replSchema); err != nil {
		_ = replSrc.Close()
		_ = replDst.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 replSrc seed FAILED: %v\n", err)
		return 1
	}
	if _, err := replDst.Exec(ctx, replSchema); err != nil {
		_ = replSrc.Close()
		_ = replDst.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 replDst seed FAILED: %v\n", err)
		return 1
	}
	sess, err := replSrc.StartSession("ledger_balances")
	if err != nil {
		_ = replSrc.Close()
		_ = replDst.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 StartSession FAILED: %v\n", err)
		return 1
	}
	if _, err := replSrc.Exec(ctx, `UPDATE ledger_balances SET minor = 750000 WHERE acct = 'USD-VOSTRO'; INSERT INTO ledger_balances VALUES ('EUR-CUSTODY', 320000);`); err != nil {
		_ = sess.Close()
		_ = replSrc.Close()
		_ = replDst.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 replSrc DML FAILED: %v\n", err)
		return 1
	}
	patchBytes, err := sess.Patchset()
	_ = sess.Close()
	_ = replSrc.Close()
	if err != nil || len(patchBytes) == 0 {
		_ = replDst.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 Patchset FAILED: len=%d err=%v\n", len(patchBytes), err)
		return 1
	}
	applyStats, err := replDst.ApplyChangeset(ctx, patchBytes, func(_ sqlite.ConflictInfo) sqlite.ConflictAction {
		return sqlite.ConflictReplace
	})
	_ = replDst.Close()
	if err != nil || !applyStats.IsPatchset || applyStats.Applied != 2 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 ApplyChangeset FAILED: stats=%+v err=%v\n", applyStats, err)
		return 1
	}

	encPath := filepath.Join(tmpDir, "encrypted_vault_v0100.sqlite")
	encKey1 := []byte("0123456789abcdef0123456789abcdef")
	encKey2Hex := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	encEng, err := sqlite.OpenEncrypted(encPath, encKey1)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 OpenEncrypted FAILED: %v\n", err)
		return 1
	}
	if _, err := encEng.Exec(ctx, `PRAGMA journal_mode = WAL; CREATE TABLE custody_secrets (k TEXT PRIMARY KEY, v TEXT NOT NULL); INSERT INTO custody_secrets VALUES ('umr-custodian', 'SEGREGATED-SIMM-OK');`); err != nil {
		_ = encEng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 encrypted write FAILED: %v\n", err)
		return 1
	}
	if _, err := encEng.Exec(ctx, fmt.Sprintf(`PRAGMA rekey = '%s'`, encKey2Hex)); err != nil {
		_ = encEng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 PRAGMA rekey FAILED: %v\n", err)
		return 1
	}
	_ = encEng.Close()
	reopenedEnc, err := sqlite.OpenEngine(encPath + "?_hexkey=" + encKey2Hex)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 reopen rotated encrypted DB FAILED: %v\n", err)
		return 1
	}
	secRes, err := reopenedEnc.Query(ctx, `SELECT v FROM custody_secrets WHERE k = 'umr-custodian'`)
	_ = reopenedEnc.Close()
	if err != nil || len(secRes.Rows) != 1 || secRes.Rows[0][0].Text() != "SEGREGATED-SIMM-OK" {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.10.0 rotated encrypted query FAILED: res=%+v err=%v\n", secRes, err)
		return 1
	}

	// Verify v0.11.0 Online Physical WAL-Frame Streaming Replication ("RGW1")
	walPrimPath := filepath.Join(tmpDir, "wal_stream_primary_v0110.sqlite")
	walRepPath := filepath.Join(tmpDir, "wal_stream_replica_v0110.sqlite")
	walPrim, err := sqlite.OpenEngine(walPrimPath)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 walPrim OpenEngine FAILED: %v\n", err)
		return 1
	}
	if _, err := walPrim.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE fx_nostro (ccy TEXT PRIMARY KEY, balance_minor INTEGER NOT NULL);
		INSERT INTO fx_nostro VALUES ('USD', 1000000), ('EUR', 800000);
	`); err != nil {
		_ = walPrim.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 walPrim seed FAILED: %v\n", err)
		return 1
	}
	basePos, err := walPrim.SnapshotWithPosition(ctx, walRepPath)
	if err != nil {
		_ = walPrim.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 SnapshotWithPosition FAILED: %v\n", err)
		return 1
	}
	if _, err := walPrim.Exec(ctx, `UPDATE fx_nostro SET balance_minor = 1250000 WHERE ccy = 'USD'; INSERT INTO fx_nostro VALUES ('JPY', 50000000);`); err != nil {
		_ = walPrim.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 walPrim delta DML FAILED: %v\n", err)
		return 1
	}
	walBatch, expPos, err := walPrim.ExportWALFramesSince(basePos.CommitSeq)
	_ = walPrim.Close()
	if err != nil || len(walBatch) < 4 || string(walBatch[:4]) != "RGW1" || expPos.CommitSeq <= basePos.CommitSeq {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 ExportWALFramesSince FAILED: len=%d err=%v\n", len(walBatch), err)
		return 1
	}
	walRep, err := sqlite.OpenEngine(walRepPath)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 walRep OpenEngine FAILED: %v\n", err)
		return 1
	}
	appPos, err := walRep.ApplyWALStreamBatch(ctx, walBatch)
	if err != nil || appPos.CommitSeq != expPos.CommitSeq {
		_ = walRep.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 ApplyWALStreamBatch FAILED: appPos=%+v expPos=%+v err=%v\n", appPos, expPos, err)
		return 1
	}
	repRes, err := walRep.Query(ctx, `SELECT balance_minor FROM fx_nostro WHERE ccy = 'USD'`)
	_ = walRep.Close()
	if err != nil || len(repRes.Rows) != 1 || repRes.Rows[0][0].Int64() != 1250000 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.11.0 replica query mismatch: res=%+v err=%v\n", repRes, err)
		return 1
	}

	// Verify v0.13.0 Columnar Vectorized Group-By/Hash-Join, SQL:2011 Window EXCLUDE, & Composite Row-Value Index Seek
	v0130Path := filepath.Join(tmpDir, "v0130_vectorized_window_rowval.sqlite")
	v0130Eng, err := sqlite.OpenEngine(v0130Path)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 OpenEngine FAILED: %v\n", err)
		return 1
	}
	v0130Eng.SetVectorizedExecutionEnabled(true)
	if _, err := v0130Eng.Exec(ctx, `
		CREATE TABLE v0130_dim (acct_id INTEGER PRIMARY KEY, tier TEXT NOT NULL);
		CREATE TABLE v0130_fact (id INTEGER PRIMARY KEY, acct_id INTEGER NOT NULL, region TEXT NOT NULL, amount INTEGER NOT NULL);
		INSERT INTO v0130_dim VALUES (1, 'prime'), (2, 'sovereign'), (3, 'institutional');
	`); err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 DDL FAILED: %v\n", err)
		return 1
	}
	var v0130Rows strings.Builder
	regions := []string{"amer", "emea", "apac"}
	var wantJoinSum int64
	for i := 1; i <= 300; i++ {
		if i > 1 {
			v0130Rows.WriteString(",")
		}
		amt := int64((i%11)+1) * 10
		wantJoinSum += amt
		fmt.Fprintf(&v0130Rows, "(%d, %d, '%s', %d)", i, ((i-1)%3)+1, regions[(i-1)%3], amt)
	}
	if _, err := v0130Eng.Exec(ctx, "INSERT INTO v0130_fact VALUES "+v0130Rows.String()); err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 seed fact FAILED: %v\n", err)
		return 1
	}
	grpSQLRes, err := v0130Eng.Query(ctx, `SELECT region, COUNT(*), SUM(amount) FROM v0130_fact GROUP BY region ORDER BY region ASC`)
	v0130Batches := v0130Eng.VectorizedBatchesLastQuery()
	if err != nil || len(grpSQLRes.Rows) != 3 || v0130Batches <= 0 {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 vectorized SQL GROUP BY FAILED: batches=%d err=%v\n", v0130Batches, err)
		return 1
	}
	factBatches, err := v0130Eng.ScanTableVectorized(ctx, "v0130_fact", []string{"acct_id", "region", "amount"}, 128)
	if err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 ScanTableVectorized(fact) FAILED: %v\n", err)
		return 1
	}
	dimBatches, err := v0130Eng.ScanTableVectorized(ctx, "v0130_dim", []string{"acct_id", "tier"}, 128)
	if err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 ScanTableVectorized(dim) FAILED: %v\n", err)
		return 1
	}
	vecGrp, err := sqlite.ExecuteVectorizedGroupBy(factBatches, []int{1}, []sqlite.VectorAggSpec{
		{Op: sqlite.VectorAggCountStar, Alias: "cnt"},
		{Op: sqlite.VectorAggSum, ColIdx: 2, Alias: "sum_amt"},
	})
	if err != nil || vecGrp.RowCount != 3 {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 ExecuteVectorizedGroupBy FAILED: err=%v\n", err)
		return 1
	}
	joinedBatches, err := sqlite.ExecuteVectorizedHashJoin(dimBatches, 0, factBatches, 0, []int{1}, []int{2}, 128)
	if err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 ExecuteVectorizedHashJoin FAILED: %v\n", err)
		return 1
	}
	v0130JoinedCount := 0
	var gotJoinSum int64
	for _, jb := range joinedBatches {
		v0130JoinedCount += jb.RowCount
		for r := 0; r < jb.RowCount; r++ {
			gotJoinSum += jb.Columns[1].Int64s[r]
		}
	}
	if v0130JoinedCount != 300 || gotJoinSum != wantJoinSum {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 hash-join mismatch count=%d sum=%d/%d\n", v0130JoinedCount, gotJoinSum, wantJoinSum)
		return 1
	}

	// SQL:2011 Window EXCLUDE & Composite Row-Value (a, b) > (x, y) B-Tree Seek
	if _, err := v0130Eng.Exec(ctx, `
		CREATE TABLE v0130_win (id INTEGER PRIMARY KEY, grp INTEGER NOT NULL, v INTEGER NOT NULL);
		INSERT INTO v0130_win VALUES (1, 10, 100), (2, 10, 200), (3, 20, 300), (4, 20, 400);
		CREATE TABLE v0130_rv (a INTEGER NOT NULL, b INTEGER NOT NULL, tag TEXT NOT NULL);
		CREATE INDEX idx_v0130_rv_ab ON v0130_rv(a, b);
		INSERT INTO v0130_rv VALUES (1, 10, 'r1'), (1, 30, 'r2'), (2, 10, 'r3'), (2, 20, 'r4'), (2, 30, 'r5'), (3, 5, 'r6');
	`); err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 window/row-value DDL FAILED: %v\n", err)
		return 1
	}
	winExcludeRes, err := v0130Eng.Query(ctx, `
		SELECT
			COALESCE(SUM(v) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW), 0),
			COALESCE(SUM(v) OVER (ORDER BY grp GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), 0),
			COALESCE(SUM(v) OVER (ORDER BY grp RANGE BETWEEN CURRENT ROW AND CURRENT ROW EXCLUDE TIES), 0)
		FROM v0130_win ORDER BY id ASC
	`)
	if err != nil || len(winExcludeRes.Rows) != 4 ||
		winExcludeRes.Rows[0][0].Int64() != 200 ||
		winExcludeRes.Rows[0][1].Int64() != 700 ||
		winExcludeRes.Rows[0][2].Int64() != 100 {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 window EXCLUDE FAILED: res=%+v err=%v\n", winExcludeRes, err)
		return 1
	}
	eqpRV, err := v0130Eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT a, b FROM v0130_rv WHERE (a, b) > (2, 20) ORDER BY a, b`)
	if err != nil {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 EXPLAIN QUERY PLAN row-value FAILED: %v\n", err)
		return 1
	}
	var eqpText strings.Builder
	for _, r := range eqpRV.Rows {
		for _, c := range r {
			eqpText.WriteString(c.Text() + " ")
		}
	}
	if !strings.Contains(strings.ToUpper(eqpText.String()), "SEARCH") || !strings.Contains(eqpText.String(), "idx_v0130_rv_ab") {
		_ = v0130Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 expected composite index seek, got plan=%q\n", eqpText.String())
		return 1
	}
	rvRes, err := v0130Eng.Query(ctx, `SELECT a, b, tag FROM v0130_rv WHERE (a, b) > (2, 20) ORDER BY a, b`)
	_ = v0130Eng.Close()
	if err != nil || len(rvRes.Rows) != 2 ||
		rvRes.Rows[0][0].Int64() != 2 || rvRes.Rows[0][1].Int64() != 30 || rvRes.Rows[0][2].Text() != "r5" ||
		rvRes.Rows[1][0].Int64() != 3 || rvRes.Rows[1][1].Int64() != 5 || rvRes.Rows[1][2].Text() != "r6" {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.13.0 row-value seek query mismatch: res=%+v err=%v\n", rvRes, err)
		return 1
	}

	// Verify v0.14.0 DPccp 10-Relation Snowflake Optimizer + Bloom-Filtered Hash Join + ASOF JOIN
	snowflakeRels := []sqlite.JoinRelationStats{
		{Name: "fills", RowCount: 500000, HasPrimaryKey: true},
		{Name: "orders", RowCount: 200000, FilterSelectivity: 0.05, HasPrimaryKey: true},
		{Name: "instruments", RowCount: 5000, HasPrimaryKey: true},
		{Name: "accounts", RowCount: 10000, FilterSelectivity: 0.02, HasPrimaryKey: true},
		{Name: "desks", RowCount: 80, HasPrimaryKey: true},
		{Name: "books", RowCount: 400, HasPrimaryKey: true},
		{Name: "regions", RowCount: 12, HasPrimaryKey: true},
		{Name: "venues", RowCount: 25, HasPrimaryKey: true},
		{Name: "issuers", RowCount: 1200, HasPrimaryKey: true},
		{Name: "clearing_houses", RowCount: 8, HasPrimaryKey: true},
	}
	snowflakeEdges := []sqlite.JoinEdgeSpec{
		{LeftRel: 0, RightRel: 1, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 0, RightRel: 2, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 1, RightRel: 3, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 3, RightRel: 4, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 3, RightRel: 5, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 4, RightRel: 6, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 0, RightRel: 7, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 2, RightRel: 8, LeftIndexed: true, RightIndexed: true},
		{LeftRel: 7, RightRel: 9, LeftIndexed: true, RightIndexed: true},
	}
	dpPlan, err := sqlite.PlanJoinOrderDP(snowflakeRels, snowflakeEdges)
	if err != nil || dpPlan == nil || len(dpPlan.LeafOrder) != 10 || dpPlan.ConnectedSubgraphsEvaluated < 10 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 PlanJoinOrderDP(10-rel snowflake) FAILED: plan=%+v err=%v\n", dpPlan, err)
		return 1
	}

	v0140Path := filepath.Join(tmpDir, "v0140_bloom_asof.sqlite")
	v0140Eng, err := sqlite.OpenEngine(v0140Path)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 OpenEngine FAILED: %v\n", err)
		return 1
	}
	v0140Eng.SetVectorizedExecutionEnabled(true)
	if _, err := v0140Eng.Exec(ctx, `
		CREATE TABLE v0140_dim (inst_id INTEGER PRIMARY KEY, sym TEXT NOT NULL) STRICT;
		CREATE TABLE v0140_fact (fill_id INTEGER PRIMARY KEY, inst_id INTEGER NOT NULL, qty INTEGER NOT NULL) STRICT;
		CREATE TABLE v0140_quotes (sym TEXT NOT NULL, ts INTEGER NOT NULL, mid REAL NOT NULL) STRICT;
		CREATE TABLE v0140_prints (sym TEXT NOT NULL, ts INTEGER NOT NULL, qty INTEGER NOT NULL) STRICT;
		INSERT INTO v0140_dim VALUES (1, 'BTC'), (2, 'ETH');
		INSERT INTO v0140_fact VALUES (1, 1, 10), (2, 91, 5), (3, 2, 20), (4, 92, 7), (5, 93, 9), (6, 94, 11);
		INSERT INTO v0140_quotes VALUES ('BTC', 100, 65000.0), ('BTC', 200, 65150.0), ('ETH', 150, 3400.0);
		INSERT INTO v0140_prints VALUES ('BTC', 150, 3), ('BTC', 250, 4), ('ETH', 120, 6);
	`); err != nil {
		_ = v0140Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 DDL/seed FAILED: %v\n", err)
		return 1
	}
	v0140Build, err := v0140Eng.ScanTableVectorized(ctx, "v0140_dim", []string{"inst_id", "sym"}, 64)
	if err != nil {
		_ = v0140Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 ScanTableVectorized(dim) FAILED: %v\n", err)
		return 1
	}
	v0140Probe, err := v0140Eng.ScanTableVectorized(ctx, "v0140_fact", []string{"fill_id", "inst_id", "qty"}, 64)
	if err != nil {
		_ = v0140Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 ScanTableVectorized(fact) FAILED: %v\n", err)
		return 1
	}
	_, bloomStats, err := sqlite.ExecuteVectorizedBloomHashJoin(v0140Build, 0, v0140Probe, 1, []int{1}, []int{2}, 64)
	if err != nil || bloomStats.MatchedRows != 2 || bloomStats.BloomFilteredRows == 0 {
		_ = v0140Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 ExecuteVectorizedBloomHashJoin FAILED: stats=%+v err=%v\n", bloomStats, err)
		return 1
	}
	asofSQL, err := v0140Eng.Query(ctx, `
		SELECT p.sym, p.ts, q.mid
		FROM v0140_prints p
		LEFT ASOF JOIN v0140_quotes q ON p.sym = q.sym AND p.ts >= q.ts
		ORDER BY p.sym ASC, p.ts ASC
	`)
	if err != nil || len(asofSQL.Rows) != 3 ||
		asofSQL.Rows[0][2].Float64() != 65000.0 ||
		asofSQL.Rows[1][2].Float64() != 65150.0 ||
		!asofSQL.Rows[2][2].IsNull() {
		_ = v0140Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 SQL LEFT ASOF JOIN FAILED: res=%+v err=%v\n", asofSQL, err)
		return 1
	}
	pBatches, err := v0140Eng.ScanTableVectorized(ctx, "v0140_prints", []string{"sym", "ts", "qty"}, 64)
	if err != nil {
		_ = v0140Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 ScanTableVectorized(prints) FAILED: %v\n", err)
		return 1
	}
	qBatches, err := v0140Eng.ScanTableVectorized(ctx, "v0140_quotes", []string{"sym", "ts", "mid"}, 64)
	_ = v0140Eng.Close()
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 ScanTableVectorized(quotes) FAILED: %v\n", err)
		return 1
	}
	asofVec, err := sqlite.ExecuteVectorizedAsofJoin(pBatches, qBatches, 0, 1, 0, 1, true)
	if err != nil || asofVec.RowCount != 3 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.14.0 ExecuteVectorizedAsofJoin FAILED: batch=%+v err=%v\n", asofVec, err)
		return 1
	}

	// Verify v0.15.0 SQL:2016 MERGE INTO ... RETURNING + Morsel-Driven Parallel Scan/Agg + SQL/PGQ Graph-Path MATCH
	v0150Path := filepath.Join(tmpDir, "v0150_merge_morsel_pgq.sqlite")
	v0150Eng, err := sqlite.OpenEngine(v0150Path)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.15.0 OpenEngine FAILED: %v\n", err)
		return 1
	}
	v0150Eng.SetVectorizedExecutionEnabled(true)
	var v0150Bootstrap strings.Builder
	v0150Bootstrap.WriteString(`
		CREATE TABLE v0150_positions (acct TEXT PRIMARY KEY, desk TEXT NOT NULL, qty INTEGER NOT NULL) STRICT;
		CREATE TABLE v0150_deltas (acct TEXT PRIMARY KEY, desk TEXT NOT NULL, delta INTEGER NOT NULL) STRICT;
		INSERT INTO v0150_positions VALUES ('A1', 'FX', 100), ('A2', 'RATES', 40);
		INSERT INTO v0150_deltas VALUES ('A1', 'FX', 25), ('A2', 'RATES', -40), ('A3', 'EQ', 75);

		CREATE TABLE v0150_morsel (id INTEGER PRIMARY KEY, region TEXT NOT NULL, amount INTEGER NOT NULL) STRICT;
		CREATE TABLE v0150_banks (bank_id TEXT PRIMARY KEY) STRICT;
		CREATE TABLE v0150_rails (edge_id INTEGER PRIMARY KEY, src TEXT NOT NULL, dst TEXT NOT NULL, cap INTEGER NOT NULL, fee_bps INTEGER NOT NULL) STRICT;
		INSERT INTO v0150_banks VALUES ('NYC'), ('LDN'), ('SGP');
		INSERT INTO v0150_rails VALUES
			(1, 'NYC', 'LDN', 900000, 2),
			(2, 'LDN', 'SGP', 800000, 3),
			(3, 'NYC', 'SGP', 300000, 9),
			(4, 'LDN', 'NYC', 500000, 1);
		INSERT INTO v0150_morsel VALUES `)
	for i := 1; i <= 96; i++ {
		if i > 1 {
			v0150Bootstrap.WriteByte(',')
		}
		reg := "AMER"
		if i%2 == 0 {
			reg = "EMEA"
		}
		fmt.Fprintf(&v0150Bootstrap, "(%d, '%s', %d)", i, reg, int64(i)*100)
	}
	v0150Bootstrap.WriteByte(';')
	if _, err := v0150Eng.Exec(ctx, v0150Bootstrap.String()); err != nil {
		_ = v0150Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.15.0 DDL/seed FAILED: %v\n", err)
		return 1
	}
	mergeQR, err := v0150Eng.Query(ctx, `
		MERGE INTO v0150_positions p
		USING v0150_deltas d ON p.acct = d.acct
		WHEN MATCHED AND p.qty + d.delta = 0 THEN DELETE
		WHEN MATCHED THEN UPDATE SET qty = p.qty + d.delta
		WHEN NOT MATCHED THEN INSERT (acct, desk, qty) VALUES (d.acct, d.desk, d.delta)
		RETURNING p.acct, p.qty
	`)
	if err != nil || len(mergeQR.Rows) != 3 {
		_ = v0150Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.15.0 MERGE INTO RETURNING FAILED: res=%+v err=%v\n", mergeQR, err)
		return 1
	}
	morselAgg, err := sqlite.ExecuteMorselParallelScanAgg(
		ctx,
		v0150Eng,
		sqlite.MorselParallelConfig{
			Table:        "v0150_morsel",
			GroupColumns: []string{"region"},
			MorselSize:   24,
			Workers:      4,
		},
		[]sqlite.MorselAggSpec{
			{Op: "COUNT", Column: "*", Alias: "cnt"},
			{Op: "SUM", Column: "amount", Alias: "total"},
		},
	)
	if err != nil || !morselAgg.ParityVerified || morselAgg.RowsScanned != 96 {
		_ = v0150Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.15.0 ExecuteMorselParallelScanAgg FAILED: res=%+v err=%v\n", morselAgg, err)
		return 1
	}
	pgqRep, err := sqlite.ExecuteGraphPathMatch(
		ctx,
		v0150Eng,
		sqlite.GraphEdgeSpec{
			VertexTable:    "v0150_banks",
			VertexIDColumn: "bank_id",
			EdgeTable:      "v0150_rails",
			EdgeIDColumn:   "edge_id",
			SrcColumn:      "src",
			DstColumn:      "dst",
			AmountColumn:   "cap",
			FeeBpsColumn:   "fee_bps",
		},
		sqlite.GraphPathQuery{
			SrcVertex:         "NYC",
			DstVertex:         "SGP",
			MinHops:           1,
			MaxHops:           3,
			HasMaxTotalFeeBps: true,
			MaxTotalFeeBps:    12,
		},
	)
	_ = v0150Eng.Close()
	if err != nil || len(pgqRep.Matches) != 2 || pgqRep.MinFeePath == nil || pgqRep.MinFeePath.TotalFeeBps != 5 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.15.0 ExecuteGraphPathMatch FAILED: rep=%+v err=%v\n", pgqRep, err)
		return 1
	}

	// Verify v0.16.0 Adaptive Query Execution (AQE Broadcast & Skew-Split), Algebraic Z-Bag IVM, and SQL PIVOT / UNPIVOT
	v0160Path := filepath.Join(tmpDir, "v0160_aqe_ivm_pivot.sqlite")
	v0160Eng, err := sqlite.OpenEngine(v0160Path)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 OpenEngine FAILED: %v\n", err)
		return 1
	}
	v0160Eng.SetVectorizedExecutionEnabled(true)
	v0160Eng.SetAdaptiveExecutionEnabled(true)
	var v0160Bootstrap strings.Builder
	v0160Bootstrap.WriteString(`
		CREATE TABLE v0160_desks (desk_id TEXT PRIMARY KEY, region TEXT NOT NULL, active INTEGER NOT NULL) STRICT;
		INSERT INTO v0160_desks VALUES ('FX_HOT', 'NYC', 1), ('RATES_A', 'LDN', 1), ('RATES_B', 'SGP', 1), ('OLD', 'ZUR', 0);
		CREATE TABLE v0160_trades (trade_id INTEGER PRIMARY KEY, desk_id TEXT NOT NULL, notional INTEGER NOT NULL, quarter TEXT NOT NULL) STRICT;
		INSERT INTO v0160_trades VALUES `)
	for i := 1; i <= 120; i++ {
		if i > 1 {
			v0160Bootstrap.WriteByte(',')
		}
		desk := "FX_HOT"
		qtr := "Q1"
		if i > 100 {
			if i%2 == 0 {
				desk = "RATES_A"
				qtr = "Q2"
			} else {
				desk = "RATES_B"
			}
		} else if i%3 == 0 {
			qtr = "Q2"
		}
		fmt.Fprintf(&v0160Bootstrap, "(%d, '%s', %d, '%s')", i, desk, int64(i)*100, qtr)
	}
	v0160Bootstrap.WriteString(`;
		CREATE TABLE v0160_orders (id INTEGER PRIMARY KEY, acct TEXT NOT NULL, amount INTEGER NOT NULL) STRICT;
		INSERT INTO v0160_orders VALUES (1, 'A1', 200), (2, 'A1', 900), (3, 'A2', 450);
		CREATE TABLE v0160_rev (desk TEXT NOT NULL, quarter TEXT NOT NULL, rev INTEGER NOT NULL) STRICT;
		INSERT INTO v0160_rev VALUES ('FX', 'Q1', 1200), ('FX', 'Q2', 1500), ('RATES', 'Q1', 800), ('RATES', 'Q2', 950);
	`)
	if _, err := v0160Eng.Exec(ctx, v0160Bootstrap.String()); err != nil {
		_ = v0160Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 DDL/seed FAILED: %v\n", err)
		return 1
	}
	_, aqeBcast, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, v0160Eng, sqlite.AdaptiveJoinConfig{
		PlannedStrategy:       sqlite.AdaptiveStrategySortMerge,
		BroadcastRowThreshold: 16,
		BuildTable:            "v0160_desks",
		BuildWhere:            "active = 1",
		BuildKeyColumn:        "desk_id",
		BuildProjectColumns:   []string{"desk_id", "region"},
		ProbeTable:            "v0160_trades",
		ProbeKeyColumn:        "desk_id",
		ProbeProjectColumns:   []string{"trade_id", "desk_id", "notional"},
	})
	if err != nil || !aqeBcast.ConvertedToBroadcast || aqeBcast.OutputRows != 120 {
		_ = v0160Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 AQE broadcast FAILED: stats=%+v err=%v\n", aqeBcast, err)
		return 1
	}
	_, aqeSkew, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, v0160Eng, sqlite.AdaptiveJoinConfig{
		PlannedStrategy:        sqlite.AdaptiveStrategyPartitionedHash,
		BroadcastRowThreshold:  1,
		SkewSplitFactor:        4,
		SkewRatioThreshold:     2.0,
		SkewMinHeavyHitterRows: 40,
		NumPartitions:          8,
		Workers:                4,
		BuildTable:             "v0160_desks",
		BuildWhere:             "active = 1",
		BuildKeyColumn:         "desk_id",
		BuildProjectColumns:    []string{"desk_id", "region"},
		ProbeTable:             "v0160_trades",
		ProbeKeyColumn:         "desk_id",
		ProbeProjectColumns:    []string{"trade_id", "desk_id", "notional"},
	})
	if err != nil || !aqeSkew.SkewDetected || aqeSkew.OutputRows != 120 {
		_ = v0160Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 AQE skew-split FAILED: stats=%+v err=%v\n", aqeSkew, err)
		return 1
	}
	if _, err := sqlite.CreateIncrementalView(ctx, v0160Eng, "v0160_ivm_acct",
		`SELECT acct, COUNT(*) AS cnt, SUM(amount) AS total_amt, MAX(amount) AS max_amt FROM v0160_orders GROUP BY acct`); err != nil {
		_ = v0160Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 CreateIncrementalView FAILED: %v\n", err)
		return 1
	}
	ivmDeltaStats, err := sqlite.ApplyIVMDelta(ctx, v0160Eng, "v0160_ivm_acct", []sqlite.IVMDeltaRow{
		{Table: "v0160_orders", Values: []sqlite.Value{sqlite.IntValue(2), sqlite.TextValue("A1"), sqlite.IntValue(900)}, Weight: -1},
		{Table: "v0160_orders", Values: []sqlite.Value{sqlite.IntValue(4), sqlite.TextValue("A1"), sqlite.IntValue(350)}, Weight: +1},
	})
	if err != nil || ivmDeltaStats.ExtremumFallbacks < 1 {
		_ = v0160Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 ApplyIVMDelta FAILED: stats=%+v err=%v\n", ivmDeltaStats, err)
		return 1
	}
	ivmRowQR, err := v0160Eng.Query(ctx, `SELECT cnt, total_amt, max_amt FROM v0160_ivm_acct WHERE acct = 'A1'`)
	if err != nil || len(ivmRowQR.Rows) != 1 || ivmRowQR.Rows[0][1].Int64() != 550 || ivmRowQR.Rows[0][2].Int64() != 350 {
		_ = v0160Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 IVM query FAILED: res=%+v err=%v\n", ivmRowQR, err)
		return 1
	}
	unpivotQR, err := v0160Eng.Query(ctx, `
		SELECT desk, quarter, rev
		FROM (
			SELECT desk, q1_rev, q2_rev
			FROM v0160_rev
			PIVOT (SUM(rev) FOR quarter IN ('Q1' AS q1_rev, 'Q2' AS q2_rev)) AS p
		) AS wide
		UNPIVOT (rev FOR quarter IN (q1_rev AS 'Q1', q2_rev AS 'Q2')) AS u
		ORDER BY desk ASC, quarter ASC
	`)
	_ = v0160Eng.Close()
	if err != nil || len(unpivotQR.Rows) != 4 || unpivotQR.Rows[0][2].Int64() != 1200 || unpivotQR.Rows[3][2].Int64() != 950 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 PIVOT/UNPIVOT FAILED: res=%+v err=%v\n", unpivotQR, err)
		return 1
	}
	// Also verify SQL DDL `CREATE INCREMENTAL VIEW` syntax on in-memory engine.
	memIVM, err := sqlite.OpenEngine(":memory:")
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 OpenEngine(:memory:) FAILED: %v\n", err)
		return 1
	}
	_, ivmDDLErr := memIVM.Exec(ctx, `
		CREATE TABLE t_ivm (id INTEGER PRIMARY KEY, k TEXT NOT NULL, v INTEGER NOT NULL) STRICT;
		INSERT INTO t_ivm VALUES (1, 'X', 10);
		CREATE INCREMENTAL VIEW mv_t AS SELECT k, SUM(v) AS s FROM t_ivm GROUP BY k;
	`)
	_ = memIVM.Close()
	if ivmDDLErr != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.16.0 CREATE INCREMENTAL VIEW FAILED: %v\n", ivmDDLErr)
		return 1
	}

	// Verify v0.17.0 SQL:2023 QUALIFY, SQL:1999 LEFT JOIN LATERAL, and CompressedZoneMapColumn (>90% block skip + shadow BLOB persistence)
	v0170Path := filepath.Join(tmpDir, "v0170_qualify_lateral_zonemap.sqlite")
	v0170Eng, err := sqlite.OpenEngine(v0170Path)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 OpenEngine FAILED: %v\n", err)
		return 1
	}
	if _, err := v0170Eng.Exec(ctx, `
		CREATE TABLE v0170_desks (id INTEGER PRIMARY KEY, name TEXT NOT NULL) STRICT;
		CREATE TABLE v0170_fills (id INTEGER PRIMARY KEY, desk_id INTEGER NOT NULL, sym TEXT NOT NULL, pnl INTEGER NOT NULL) STRICT;
		INSERT INTO v0170_desks VALUES (1, 'FX_G10'), (2, 'RATES'), (3, 'DORMANT');
		INSERT INTO v0170_fills VALUES
			(101, 1, 'EURUSD', 2400),
			(102, 1, 'USDJPY', 1800),
			(103, 1, 'GBPUSD',  650),
			(104, 2, 'UST10Y', 1950),
			(105, 2, 'BUND10', 1100),
			(106, 2, 'GILT10',  420);
	`); err != nil {
		_ = v0170Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 DDL/seed FAILED: %v\n", err)
		return 1
	}
	qualQR, err := v0170Eng.Query(ctx, `
		SELECT desk_id, sym, pnl
		FROM v0170_fills
		QUALIFY ROW_NUMBER() OVER (PARTITION BY desk_id ORDER BY pnl DESC, id ASC) <= 2
		ORDER BY desk_id ASC, pnl DESC
	`)
	if err != nil || len(qualQR.Rows) != 4 || qualQR.Rows[0][1].Text() != "EURUSD" || qualQR.Rows[3][1].Text() != "BUND10" {
		_ = v0170Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 QUALIFY FAILED: res=%+v err=%v\n", qualQR, err)
		return 1
	}
	latQR, err := v0170Eng.Query(ctx, `
		SELECT d.name, top2.sym, top2.pnl
		FROM v0170_desks d
		LEFT JOIN LATERAL (
			SELECT f.sym, f.pnl
			FROM v0170_fills f
			WHERE f.desk_id = d.id
			ORDER BY f.pnl DESC, f.id ASC
			LIMIT 2
		) AS top2 ON 1 = 1
		ORDER BY d.id ASC, top2.pnl DESC
	`)
	if err != nil || len(latQR.Rows) != 5 || latQR.Rows[4][0].Text() != "DORMANT" || !latQR.Rows[4][1].IsNull() {
		_ = v0170Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 LEFT JOIN LATERAL FAILED: res=%+v err=%v\n", latQR, err)
		return 1
	}
	const zmN = 8192
	zmRowIDs := make([]int64, zmN)
	zmTS := make([]int64, zmN)
	zmValid := make([]bool, zmN)
	for i := 0; i < zmN; i++ {
		zmRowIDs[i] = int64(i + 1)
		if i%257 != 19 {
			zmValid[i] = true
			zmTS[i] = int64(1_760_000_000) + int64(i)*10
		}
	}
	zmCol, err := sqlite.BuildInt64ZoneMapColumn(zmRowIDs, zmTS, zmValid, sqlite.ZoneMapConfig{
		BlockSize:  128,
		ColumnName: "fill_ts",
	})
	if err != nil {
		_ = v0170Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 BuildInt64ZoneMapColumn FAILED: %v\n", err)
		return 1
	}
	zmLo := int64(1_760_000_000) + 4000*10
	zmHi := int64(1_760_000_000) + 4200*10
	zmHits, zmStats := zmCol.FilterRowIDs(sqlite.ZoneMapRangeInt64(zmLo, zmHi))
	if len(zmHits) == 0 || zmStats.SkipRatio() <= 0.90 {
		_ = v0170Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 ZoneMap skip ratio <= 90%%: %.4f\n", zmStats.SkipRatio())
		return 1
	}
	if err := sqlite.PersistZoneMapShadowSegment(ctx, v0170Eng, "_rawgo_v0170_zonemap_shadow", "v0170_fills.fill_ts.seg0", zmCol); err != nil {
		_ = v0170Eng.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 PersistZoneMapShadowSegment FAILED: %v\n", err)
		return 1
	}
	reloadedZM, err := sqlite.LoadZoneMapShadowSegment(ctx, v0170Eng, "_rawgo_v0170_zonemap_shadow", "v0170_fills.fill_ts.seg0")
	_ = v0170Eng.Close()
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 LoadZoneMapShadowSegment FAILED: %v\n", err)
		return 1
	}
	relHits, relStats := reloadedZM.FilterRowIDs(sqlite.ZoneMapRangeInt64(zmLo, zmHi))
	if len(relHits) != len(zmHits) || relStats.SkipRatio() <= 0.90 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test v0.17.0 reloaded ZoneMap mismatch: got %d want %d (skip=%.4f)\n", len(relHits), len(zmHits), relStats.SkipRatio())
		return 1
	}

	rep, err := sqlite.InspectFile(dbPath)
	if err != nil || !rep.IntegrityOK || len(rep.Tables) == 0 || len(rep.Triggers) == 0 || len(rep.VirtualTables) == 0 || len(rep.Stat1Entries) == 0 || len(rep.Stat4Entries) == 0 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test InspectFile FAILED: %+v err=%v\n", rep, err)
		return 1
	}
	snapRep, err := sqlite.InspectFile(snapshotPath)
	if err != nil || !snapRep.IntegrityOK || snapRep.Pages.FreelistPages != 0 || len(snapRep.Stat4Entries) == 0 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test snapshot InspectFile FAILED: %+v err=%v\n", snapRep, err)
		return 1
	}

	cliIntegrity := "skipped"
	if bin, berr := exec.LookPath("sqlite3"); berr == nil {
		for _, p := range []string{dbPath, archivePath, snapshotPath, incPath, walRepPath, v0130Path, v0140Path, v0150Path, v0160Path, v0170Path} {
			out, cerr := exec.Command(bin, p, "PRAGMA integrity_check;").CombinedOutput()
			if cerr != nil || strings.TrimSpace(string(out)) != "ok" {
				fmt.Fprintf(stderr, "sqlite-inspect self-test /usr/bin/sqlite3 integrity_check (%s) FAILED: %v (%s)\n", p, cerr, string(out))
				return 1
			}
		}
		// SQLite JSONB & 2-argument json_valid(x, flags) require host sqlite3 >= 3.45.0.
		if verOut, verr := exec.Command(bin, ":memory:", "SELECT sqlite_version();").CombinedOutput(); verr == nil {
			vParts := strings.Split(strings.TrimSpace(string(verOut)), ".")
			var maj, minVer int
			if len(vParts) >= 2 {
				_, _ = fmt.Sscanf(vParts[0], "%d", &maj)
				_, _ = fmt.Sscanf(vParts[1], "%d", &minVer)
			}
			if maj > 3 || (maj == 3 && minVer >= 45) {
				jbOut, jbErr := exec.Command(bin, dbPath, "SELECT json_valid(doc_bin, 4), json_extract(doc_bin, '$.desk') FROM treasury_jsonb_docs WHERE id = 1;").CombinedOutput()
				if jbErr != nil || strings.TrimSpace(string(jbOut)) != "1|FX-G10" {
					fmt.Fprintf(stderr, "sqlite-inspect self-test /usr/bin/sqlite3 JSONB interop FAILED: %v (%s)\n", jbErr, string(jbOut))
					return 1
				}
			}
		}
		cliIntegrity = "ok"
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":                          "ok",
			"driver":                          sqlite.DriverName,
			"primitive_version":               sqlite.Version,
			"journal_mode":                    rep.JournalMode,
			"page_count":                      rep.PageCount,
			"page_size":                       rep.Header.PageSize,
			"tables":                          len(rep.Tables),
			"indexes":                         len(rep.Indexes),
			"triggers":                        len(rep.Triggers),
			"views":                           len(rep.Views),
			"virtual_tables":                  len(rep.VirtualTables),
			"stat4_samples":                   len(rep.Stat4Entries),
			"integrity_ok":                    rep.IntegrityOK,
			"system_sqlite3":                  cliIntegrity,
			"v0120_strict_expr_percentile":    "PASS",
			"v0130_vectorized_window_rowval":  "PASS",
			"v0140_dpccp_bloom_asof":          "PASS",
			"v0150_merge_morsel_pgq":          "PASS",
			"v0160_aqe_ivm_pivot":             "PASS",
			"v0170_qualify_lateral_zonemap":   "PASS",
			"vectorized_batches":              v0130Batches,
			"window_exclude_verified":         true,
			"row_value_seek_indexed":          true,
			"dpccp_10rel_subgraphs":           dpPlan.ConnectedSubgraphsEvaluated,
			"bloom_hash_join_filtered_rows":   bloomStats.BloomFilteredRows,
			"asof_join_verified":              true,
			"merge_into_verified":             true,
			"morsel_parallel_agg_verified":    morselAgg.ParityVerified,
			"sql_pgq_paths_matched":           len(pgqRep.Matches),
			"aqe_broadcast_and_skew_verified": aqeBcast.ConvertedToBroadcast && aqeSkew.SkewDetected,
			"ivm_delta_maintenance_verified":  true,
			"sql_pivot_unpivot_verified":      true,
			"qualify_and_lateral_verified":    true,
			"zonemap_skip_ratio":              relStats.SkipRatio(),
		})
		return 0
	}
	fmt.Fprintf(stdout, "sqlite-inspect self-test OK: driver=%s version=%s journal_mode=%s pages=%d tables=%d indexes=%d triggers=%d views=%d virtual_tables=%d v0130=PASS v0140=PASS v0150=PASS v0160=PASS v0170=PASS integrity=%v system_sqlite3=%s\n",
		sqlite.DriverName, sqlite.Version, rep.JournalMode, rep.PageCount, len(rep.Tables), len(rep.Indexes), len(rep.Triggers), len(rep.Views), len(rep.VirtualTables), rep.IntegrityOK, cliIntegrity)
	return 0
}
