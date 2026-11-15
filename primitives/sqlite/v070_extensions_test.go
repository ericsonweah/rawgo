package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ============================================================================
// 1. Cost-Based Multi-Table Join Reordering (DP <= 8, Greedy > 8, Heuristics,
//    CROSS JOIN Pinning, and LEFT JOIN Outer-Join Semantics)
// ============================================================================

func TestV070CostBasedJoinReordering_DPGreedyCrossLeftAndHeuristics(t *testing.T) {
	if Version != "v0.10.0" {
		t.Fatalf("Version = %q, want v0.10.0", Version)
	}

	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v070_joins.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	// 4-table e-commerce schema (+ 5th optional refunds table for LEFT JOIN):
	// Lexical order in queries will start with the largest unselective table (audit_events)
	// and end with the highly selective filtered table (customers).
	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;

		CREATE TABLE customers (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			tier TEXT NOT NULL,
			region TEXT NOT NULL
		);
		CREATE UNIQUE INDEX idx_customers_email ON customers(email);
		CREATE INDEX idx_customers_tier ON customers(tier);

		CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			customer_id INTEGER NOT NULL,
			total_cents INTEGER NOT NULL,
			status TEXT NOT NULL
		);
		CREATE INDEX idx_orders_customer ON orders(customer_id);

		CREATE TABLE order_items (
			id INTEGER PRIMARY KEY,
			order_id INTEGER NOT NULL,
			sku TEXT NOT NULL,
			qty INTEGER NOT NULL
		);
		CREATE INDEX idx_items_order ON order_items(order_id);

		CREATE TABLE audit_events (
			id INTEGER PRIMARY KEY,
			order_id INTEGER NOT NULL,
			seq INTEGER NOT NULL,
			event_type TEXT NOT NULL
		);
		CREATE INDEX idx_audit_order ON audit_events(order_id, seq);

		CREATE TABLE refunds (
			id INTEGER PRIMARY KEY,
			order_id INTEGER NOT NULL,
			approved INTEGER NOT NULL,
			reason TEXT NOT NULL
		);
		CREATE INDEX idx_refunds_order ON refunds(order_id);
	`)

	mustExecSQL(t, eng, `BEGIN;`)
	// 150 customers; only customer 7 has email 'vip-7@rawgo.dev', and only customers 7 & 42 have tier 'founder'.
	for c := 1; c <= 150; c++ {
		tier := "standard"
		if c == 7 || c == 42 {
			tier = "founder"
		}
		reg := "us"
		if c%2 == 0 {
			reg = "eu"
		}
		email := fmt.Sprintf("user-%d@rawgo.dev", c)
		if c == 7 {
			email = "vip-7@rawgo.dev"
		}
		mustExecSQL(t, eng, `INSERT INTO customers VALUES (?, ?, ?, ?)`, c, email, tier, reg)
	}

	// 300 orders (2 per customer)
	orderID := 0
	for c := 1; c <= 150; c++ {
		for k := 1; k <= 2; k++ {
			orderID++
			mustExecSQL(t, eng, `INSERT INTO orders VALUES (?, ?, ?, 'paid')`, orderID, c, (c*100)+k*10)
		}
	}

	// 600 order_items (2 per order) + 1200 audit_events (4 per order)
	itemID := 0
	eventID := 0
	for o := 1; o <= 300; o++ {
		for k := 1; k <= 2; k++ {
			itemID++
			mustExecSQL(t, eng, `INSERT INTO order_items VALUES (?, ?, ?, ?)`, itemID, o, fmt.Sprintf("SKU-%03d-%d", o, k), k)
		}
		for s := 1; s <= 4; s++ {
			eventID++
			mustExecSQL(t, eng, `INSERT INTO audit_events VALUES (?, ?, ?, ?)`, eventID, o, s, fmt.Sprintf("evt_%d", s))
		}
	}

	// Refunds: customer 7 owns orders 13 and 14; customer 42 owns orders 83 and 84.
	// Give order 13 an approved refund, order 14 an unapproved refund, and order 83/84 no refunds.
	mustExecSQL(t, eng, `
		INSERT INTO refunds VALUES (1, 13, 1, 'damaged_box');
		INSERT INTO refunds VALUES (2, 14, 0, 'late_request');
		COMMIT;
	`)

	const innerJoinSQL = `
		SELECT ae.id, oi.sku, o.id, o.total_cents, c.email
		FROM audit_events ae
		INNER JOIN order_items oi ON oi.order_id = ae.order_id
		INNER JOIN orders o ON o.id = oi.order_id
		INNER JOIN customers c ON c.id = o.customer_id
		WHERE c.email = 'vip-7@rawgo.dev'
		ORDER BY ae.id, oi.id
	`

	// 1. Un-analyzed heuristic selectivity fallback (BEFORE ANALYZE):
	// Even without sqlite_stat1, B-Tree cardinality estimation + index sargability heuristics
	// must avoid scanning 1,200 audit_events first and instead start from selective customers!
	eqpBeforeAnalyze := queryEQPDetails(t, eng, innerJoinSQL)
	if len(eqpBeforeAnalyze) < 4 || !strings.HasPrefix(eqpBeforeAnalyze[0], "SEARCH customers AS c USING COVERING INDEX idx_customers_email (email=?)") {
		t.Fatalf("expected un-analyzed heuristic join planner to probe customers first, got EQP: %v", eqpBeforeAnalyze)
	}

	// 2. Run ANALYZE to populate sqlite_stat1 and verify cost-based DP join reordering:
	mustExecSQL(t, eng, `ANALYZE;`)

	eqpInner := queryEQPDetails(t, eng, innerJoinSQL)
	wantPrefix := []string{
		"SEARCH customers AS c USING COVERING INDEX idx_customers_email (email=?)",
		"SEARCH orders AS o USING INDEX idx_orders_customer (customer_id=?)",
		"SEARCH order_items AS oi USING INDEX idx_items_order (order_id=?)",
		"SEARCH audit_events AS ae USING COVERING INDEX idx_audit_order (order_id=?)",
	}
	if len(eqpInner) < 4 {
		t.Fatalf("expected >= 4 EQP lines for 4-table inner join, got %v", eqpInner)
	}
	for i, want := range wantPrefix {
		if eqpInner[i] != want {
			t.Fatalf("EQP step %d = %q, want %q (full plan: %v)", i, eqpInner[i], want, eqpInner)
		}
	}

	resInner, err := eng.Query(ctx, innerJoinSQL)
	if err != nil {
		t.Fatalf("reordered INNER JOIN query failed: %v", err)
	}
	reorderedLookups := eng.TableLookupsLastQuery()
	// Customer 7 has 2 orders (13, 14); each order has 2 items x 4 audit_events = 8 rows -> 16 total rows.
	if len(resInner.Rows) != 16 {
		t.Fatalf("reordered INNER JOIN row count = %d, want 16", len(resInner.Rows))
	}
	if reorderedLookups <= 0 || reorderedLookups > 30 {
		t.Fatalf("expected tiny indexed lookup count (<= 30) on reordered join, got %d", reorderedLookups)
	}

	// 3. Comma-join syntax (`FROM a, b, c, d WHERE ...`) must also reorder identically and preserve SELECT * column layout:
	const commaJoinSQL = `
		SELECT ae.id, oi.sku, o.id, o.total_cents, c.email
		FROM audit_events ae, order_items oi, orders o, customers c
		WHERE oi.order_id = ae.order_id
		  AND o.id = oi.order_id
		  AND c.id = o.customer_id
		  AND c.email = 'vip-7@rawgo.dev'
		ORDER BY ae.id, oi.id
	`
	eqpComma := queryEQPDetails(t, eng, commaJoinSQL)
	for i, want := range wantPrefix {
		if i >= len(eqpComma) || eqpComma[i] != want {
			t.Fatalf("comma join EQP step %d = %v, want %q", i, eqpComma, want)
		}
	}
	resComma, err := eng.Query(ctx, commaJoinSQL)
	if err != nil {
		t.Fatalf("comma join failed: %v", err)
	}
	if formatEngineRowsPipe(resComma) != formatEngineRowsPipe(resInner) {
		t.Fatalf("comma join result mismatch vs INNER JOIN:\ncomma:\n%s\ninner:\n%s",
			formatEngineRowsPipe(resComma), formatEngineRowsPipe(resInner))
	}

	// Verify SELECT * preserves lexical table column order (ae.*, oi.*, o.*, c.*) despite physical [c, o, oi, ae] execution:
	resStar, err := eng.Query(ctx, `
		SELECT *
		FROM audit_events ae
		JOIN order_items oi ON oi.order_id = ae.order_id
		JOIN orders o ON o.id = oi.order_id
		JOIN customers c ON c.id = o.customer_id
		WHERE c.email = 'vip-7@rawgo.dev'
		ORDER BY ae.id, oi.id
		LIMIT 1
	`)
	if err != nil {
		t.Fatalf("SELECT * reordered join failed: %v", err)
	}
	wantStarCols := "id,order_id,seq,event_type,id,order_id,sku,qty,id,customer_id,total_cents,status,id,email,tier,region"
	if gotCols := strings.Join(resStar.Columns, ","); gotCols != wantStarCols {
		t.Fatalf("SELECT * columns = %q, want lexical order %q", gotCols, wantStarCols)
	}
	if resStar.Rows[0][3].Text() != "evt_1" || resStar.Rows[0][13].Text() != "vip-7@rawgo.dev" {
		t.Fatalf("SELECT * row values misaligned after reordering: %+v", resStar.Rows[0])
	}

	// 4. Explicit CROSS JOIN pins lexical join order (`[ae -> oi -> o -> c]`):
	const pinnedCrossSQL = `
		SELECT ae.id, oi.sku, o.id, o.total_cents, c.email
		FROM audit_events ae
		CROSS JOIN order_items oi ON oi.order_id = ae.order_id
		CROSS JOIN orders o ON o.id = oi.order_id
		CROSS JOIN customers c ON c.id = o.customer_id
		WHERE c.email = 'vip-7@rawgo.dev'
		ORDER BY ae.id, oi.id
	`
	eqpCross := queryEQPDetails(t, eng, pinnedCrossSQL)
	if len(eqpCross) < 4 ||
		eqpCross[0] != "SCAN audit_events AS ae USING COVERING INDEX idx_audit_order" ||
		!strings.HasPrefix(eqpCross[1], "SEARCH order_items AS oi USING INDEX idx_items_order") ||
		!strings.HasPrefix(eqpCross[2], "SEARCH orders AS o USING INTEGER PRIMARY KEY") ||
		!strings.HasPrefix(eqpCross[3], "SEARCH customers AS c") {
		t.Fatalf("expected CROSS JOIN to pin lexical order [ae, oi, o, c], got EQP: %v", eqpCross)
	}
	resCross, err := eng.Query(ctx, pinnedCrossSQL)
	if err != nil {
		t.Fatalf("pinned CROSS JOIN failed: %v", err)
	}
	pinnedLookups := eng.TableLookupsLastQuery()
	if formatEngineRowsPipe(resCross) != formatEngineRowsPipe(resInner) {
		t.Fatalf("pinned CROSS JOIN rows mismatch vs reordered INNER JOIN")
	}
	if pinnedLookups <= reorderedLookups*20 {
		t.Fatalf("expected pinned CROSS JOIN lookups (%d) to be >> 20x reordered lookups (%d)", pinnedLookups, reorderedLookups)
	}

	// 5. LEFT JOIN preserves outer-join barrier, NULL-extension semantics, and row accuracy:
	const leftJoinSQL = `
		SELECT o.id, c.email, COALESCE(r.reason, 'NO_REFUND')
		FROM orders o
		INNER JOIN customers c ON c.id = o.customer_id
		LEFT JOIN refunds r ON r.order_id = o.id AND r.approved = 1
		WHERE c.tier = 'founder'
		ORDER BY o.id
	`
	eqpLeft := queryEQPDetails(t, eng, leftJoinSQL)
	// Inner group [o, c] reorders to [c -> o], then pinned LEFT JOIN probes refunds r by order_id!
	if len(eqpLeft) < 3 ||
		!strings.HasPrefix(eqpLeft[0], "SEARCH customers AS c USING INDEX idx_customers_tier") ||
		!strings.HasPrefix(eqpLeft[1], "SEARCH orders AS o USING COVERING INDEX idx_orders_customer") ||
		!strings.HasPrefix(eqpLeft[2], "SEARCH refunds AS r USING INDEX idx_refunds_order") {
		t.Fatalf("unexpected LEFT JOIN EQP: %v", eqpLeft)
	}
	resLeft, err := eng.Query(ctx, leftJoinSQL)
	if err != nil {
		t.Fatalf("LEFT JOIN query failed: %v", err)
	}
	wantLeft := strings.Join([]string{
		"13|vip-7@rawgo.dev|damaged_box",
		"14|vip-7@rawgo.dev|NO_REFUND",
		"83|user-42@rawgo.dev|NO_REFUND",
		"84|user-42@rawgo.dev|NO_REFUND",
	}, "\n")
	if gotLeft := formatEngineRowsPipe(resLeft); gotLeft != wantLeft {
		t.Fatalf("LEFT JOIN rows =\n%s\nwant:\n%s", gotLeft, wantLeft)
	}

	// 6. Pure sqlite_stat1 data-skew selectivity proof (two identically sized tables with non-unique equality indexes):
	mustExecSQL(t, eng, `
		CREATE TABLE skew_left (
			id INTEGER PRIMARY KEY,
			bucket TEXT NOT NULL,
			link_id INTEGER NOT NULL
		);
		CREATE INDEX idx_skew_left_bucket ON skew_left(bucket);
		CREATE INDEX idx_skew_left_link ON skew_left(link_id);

		CREATE TABLE skew_right (
			id INTEGER PRIMARY KEY,
			code TEXT NOT NULL,
			link_id INTEGER NOT NULL
		);
		CREATE INDEX idx_skew_right_code ON skew_right(code);
		CREATE INDEX idx_skew_right_link ON skew_right(link_id);

		BEGIN;
	`)
	for i := 1; i <= 300; i++ {
		// skew_left.bucket is 'hot' for ALL 300 rows (unselective: avgEq = 300),
		// whereas skew_right.code is unique per row ('code_1'..'code_300', avgEq = 1).
		mustExecSQL(t, eng, `INSERT INTO skew_left VALUES (?, 'hot', ?)`, i, i)
		mustExecSQL(t, eng, `INSERT INTO skew_right VALUES (?, ?, ?)`, i, fmt.Sprintf("code_%d", i), i)
	}
	mustExecSQL(t, eng, `COMMIT;`)

	const skewSQL = `
		SELECT l.id, r.id
		FROM skew_left l
		JOIN skew_right r ON r.link_id = l.link_id
		WHERE l.bucket = 'hot' AND r.code = 'code_177'
	`
	// Before ANALYZE on skew_left/skew_right, both non-unique equality indexes have identical heuristic score,
	// so lexical tie-breaking picks skew_left first.
	eqpSkewBefore := queryEQPDetails(t, eng, skewSQL)
	if len(eqpSkewBefore) != 2 || !strings.Contains(eqpSkewBefore[0], "skew_left AS l") {
		t.Fatalf("expected lexical tie-break [skew_left, skew_right] before ANALYZE, got %v", eqpSkewBefore)
	}
	_, err = eng.Query(ctx, skewSQL)
	if err != nil {
		t.Fatalf("skewSQL before ANALYZE: %v", err)
	}
	lookupsBeforeStat1 := eng.TableLookupsLastQuery()

	// After ANALYZE, sqlite_stat1 reveals idx_skew_left_bucket avgEq=300 vs idx_skew_right_code avgEq=1!
	mustExecSQL(t, eng, `ANALYZE skew_left; ANALYZE skew_right;`)
	eqpSkewAfter := queryEQPDetails(t, eng, skewSQL)
	if len(eqpSkewAfter) != 2 ||
		eqpSkewAfter[0] != "SEARCH skew_right AS r USING INDEX idx_skew_right_code (code=?)" ||
		eqpSkewAfter[1] != "SEARCH skew_left AS l USING INDEX idx_skew_left_link (link_id=?)" {
		t.Fatalf("expected sqlite_stat1 selectivity to flip join order to [r, l], got %v", eqpSkewAfter)
	}
	resSkewAfter, err := eng.Query(ctx, skewSQL)
	if err != nil || len(resSkewAfter.Rows) != 1 || resSkewAfter.Rows[0][0].Int64() != 177 {
		t.Fatalf("skewSQL after ANALYZE = %+v err=%v", resSkewAfter, err)
	}
	lookupsAfterStat1 := eng.TableLookupsLastQuery()
	if lookupsAfterStat1 != 2 || lookupsBeforeStat1 < 300 {
		t.Fatalf("expected lookups to drop from >=300 (%d) to 2 (%d) after ANALYZE", lookupsBeforeStat1, lookupsAfterStat1)
	}

	// 7. >8-table greedy join optimizer (9-table chain join where selective filter is on table 9):
	mustExecSQL(t, eng, `BEGIN;`)
	for tIdx := 1; tIdx <= 9; tIdx++ {
		mustExecSQL(t, eng, fmt.Sprintf(`
			CREATE TABLE hop_%d (
				id INTEGER PRIMARY KEY,
				prev_id INTEGER NOT NULL,
				tag TEXT NOT NULL
			);
		`, tIdx))
		if tIdx == 9 {
			mustExecSQL(t, eng, `CREATE UNIQUE INDEX idx_hop9_tag ON hop_9(tag);`)
		}
		for r := 1; r <= 60; r++ {
			mustExecSQL(t, eng, fmt.Sprintf(`INSERT INTO hop_%d VALUES (?, ?, ?)`, tIdx),
				r, r, fmt.Sprintf("t%d_row_%d", tIdx, r))
		}
	}
	mustExecSQL(t, eng, `COMMIT; ANALYZE;`)

	const nineTableJoinSQL = `
		SELECT h1.id, h5.tag, h9.tag
		FROM hop_1 h1
		JOIN hop_2 h2 ON h1.id = h2.prev_id
		JOIN hop_3 h3 ON h2.id = h3.prev_id
		JOIN hop_4 h4 ON h3.id = h4.prev_id
		JOIN hop_5 h5 ON h4.id = h5.prev_id
		JOIN hop_6 h6 ON h5.id = h6.prev_id
		JOIN hop_7 h7 ON h6.id = h7.prev_id
		JOIN hop_8 h8 ON h7.id = h8.prev_id
		JOIN hop_9 h9 ON h8.id = h9.prev_id
		WHERE h9.tag = 't9_row_33'
	`
	eqpNine := queryEQPDetails(t, eng, nineTableJoinSQL)
	if len(eqpNine) != 9 {
		t.Fatalf("expected 9 EQP lines for 9-table greedy join, got %d: %v", len(eqpNine), eqpNine)
	}
	if eqpNine[0] != "SEARCH hop_9 AS h9 USING INDEX idx_hop9_tag (tag=?)" {
		t.Fatalf("expected >8-table greedy optimizer to start at hop_9, got %v", eqpNine)
	}
	for step := 1; step < 9; step++ {
		wantTbl := fmt.Sprintf("SEARCH hop_%d AS h%d USING INTEGER PRIMARY KEY (rowid=?)", 9-step, 9-step)
		if eqpNine[step] != wantTbl {
			t.Fatalf("9-table greedy step %d = %q, want %q (full: %v)", step, eqpNine[step], wantTbl, eqpNine)
		}
	}
	resNine, err := eng.Query(ctx, nineTableJoinSQL)
	if err != nil || len(resNine.Rows) != 1 || resNine.Rows[0][0].Int64() != 33 || resNine.Rows[0][1].Text() != "t5_row_33" {
		t.Fatalf("9-table greedy join result = %+v err=%v", resNine, err)
	}
	if gotLookups := eng.TableLookupsLastQuery(); gotLookups != 9 {
		t.Fatalf("9-table greedy join TableLookupsLastQuery = %d, want 9", gotLookups)
	}

	// Verify integrity and CLI parity on the 4-table + 9-table joins!
	gotInnerPipe := formatEngineRowsPipe(resInner)
	gotNinePipe := formatEngineRowsPipe(resNine)
	if msgs, err := eng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran {
		if icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
		}
		cliInner, _ := runSQLite3CLI(t, dbPath, innerJoinSQL)
		if strings.ReplaceAll(cliInner, "\r\n", "\n") != gotInnerPipe {
			t.Fatalf("4-table join CLI parity mismatch:\ngot:\n%s\ncli:\n%s", gotInnerPipe, cliInner)
		}
		cliNine, _ := runSQLite3CLI(t, dbPath, nineTableJoinSQL)
		if strings.ReplaceAll(cliNine, "\r\n", "\n") != gotNinePipe {
			t.Fatalf("9-table join CLI parity mismatch:\ngot:\n%s\ncli:\n%s", gotNinePipe, cliNine)
		}
	}
}

// ============================================================================
// 2. INDEXED BY <idx> and NOT INDEXED Hints Across SELECT, JOIN, UPDATE, DELETE
// ============================================================================

func TestV070IndexHints_SelectJoinUpdateDeleteAndFailClosedErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v070_hints.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;

		CREATE TABLE categories (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL UNIQUE
		);

		CREATE TABLE products (
			id INTEGER PRIMARY KEY,
			category TEXT,
			sku TEXT NOT NULL,
			price INTEGER NOT NULL,
			active INTEGER NOT NULL,
			note TEXT NOT NULL
		);
		CREATE INDEX idx_prod_cat ON products(category);
		CREATE INDEX idx_prod_cat_sku ON products(category, sku);
		CREATE INDEX idx_prod_active_price ON products(price) WHERE active = 1;

		CREATE TABLE wr_configs (
			ns TEXT NOT NULL,
			cfg_key TEXT NOT NULL,
			tag TEXT NOT NULL,
			live INTEGER NOT NULL,
			val TEXT NOT NULL,
			PRIMARY KEY (ns, cfg_key)
		) WITHOUT ROWID;
		CREATE INDEX idx_wr_tag ON wr_configs(tag);
		CREATE INDEX idx_wr_live_tag ON wr_configs(tag) WHERE live = 1;

		CREATE VIEW v_active_products AS
			SELECT id, category, sku, price FROM products WHERE active = 1;

		CREATE VIRTUAL TABLE docs_fts USING fts5(title, body);
		CREATE VIRTUAL TABLE boxes_rt USING rtree(id, minX, maxX, minY, maxY);

		INSERT INTO categories VALUES (1, 'books'), (2, 'tools');

		INSERT INTO products VALUES
			(1, 'books', 'BK-01', 250, 1, 'go-spec'),
			(2, 'books', 'BK-02', 400, 0, 'archived-ed'),
			(3, 'tools', 'TL-01', 900, 1, 'wrench'),
			(4, NULL,    'UN-01', 500, 1, 'uncategorized');

		INSERT INTO wr_configs VALUES
			('prod', 'timeout', 'net', 1, '30s'),
			('prod', 'retries', 'net', 0, '3'),
			('dev',  'debug',   'obs', 1, 'true');

		INSERT INTO docs_fts(rowid, title, body) VALUES
			(1, 'sqlite optimizer', 'cost based join reordering'),
			(2, 'window frames',    'groups preceding following');

		INSERT INTO boxes_rt VALUES
			(1, 0.0, 10.0, 0.0, 10.0),
			(2, 50.0, 60.0, 50.0, 60.0);
	`)

	// -------------------------------------------------------------------------
	// A. NOT INDEXED forces SCAN instead of SEARCH across SELECT, JOIN, UPDATE, DELETE
	// -------------------------------------------------------------------------

	// 1. Single-table SELECT (even with INTEGER PRIMARY KEY id=1 AND indexed category='books'):
	eqpNotIdx := queryEQPDetails(t, eng, `SELECT id, sku FROM products NOT INDEXED WHERE id = 1 AND category = 'books'`)
	if len(eqpNotIdx) != 1 || eqpNotIdx[0] != "SCAN products" {
		t.Fatalf("expected SCAN products for NOT INDEXED, got %v", eqpNotIdx)
	}
	resNotIdx, err := eng.Query(ctx, `SELECT id, sku FROM products NOT INDEXED WHERE id = 1 AND category = 'books'`)
	if err != nil || len(resNotIdx.Rows) != 1 || resNotIdx.Rows[0][1].Text() != "BK-01" {
		t.Fatalf("SELECT NOT INDEXED got %+v err=%v", resNotIdx, err)
	}

	// Single-table WITHOUT ROWID SELECT with NOT INDEXED:
	eqpWRNotIdx := queryEQPDetails(t, eng, `SELECT val FROM wr_configs NOT INDEXED WHERE ns = 'prod' AND cfg_key = 'timeout'`)
	if len(eqpWRNotIdx) != 1 || eqpWRNotIdx[0] != "SCAN wr_configs" {
		t.Fatalf("expected SCAN wr_configs for WITHOUT ROWID NOT INDEXED, got %v", eqpWRNotIdx)
	}
	resWRNotIdx, err := eng.Query(ctx, `SELECT val FROM wr_configs NOT INDEXED WHERE ns = 'prod' AND cfg_key = 'timeout'`)
	if err != nil || len(resWRNotIdx.Rows) != 1 || resWRNotIdx.Rows[0][0].Text() != "30s" {
		t.Fatalf("WITHOUT ROWID SELECT NOT INDEXED got %+v err=%v", resWRNotIdx, err)
	}

	// 2. Multi-table JOIN with NOT INDEXED on inner-probed table (plus NOT INDEXED on CTE, view, and R-Tree):
	eqpJoinNotIdx := queryEQPDetails(t, eng, `
		SELECT c.name, p.sku
		FROM categories c
		JOIN products AS p NOT INDEXED ON p.category = c.name
		WHERE c.name = 'books'
		ORDER BY p.id
	`)
	if len(eqpJoinNotIdx) < 2 ||
		!strings.HasPrefix(eqpJoinNotIdx[0], "SEARCH categories AS c") ||
		eqpJoinNotIdx[1] != "SCAN products AS p" {
		t.Fatalf("expected SEARCH categories then SCAN products AS p, got %v", eqpJoinNotIdx)
	}
	resJoinNotIdx, err := eng.Query(ctx, `
		SELECT c.name, p.sku
		FROM categories c
		JOIN products AS p NOT INDEXED ON p.category = c.name
		WHERE c.name = 'books'
		ORDER BY p.id
	`)
	if err != nil || len(resJoinNotIdx.Rows) != 2 || resJoinNotIdx.Rows[0][1].Text() != "BK-01" || resJoinNotIdx.Rows[1][1].Text() != "BK-02" {
		t.Fatalf("JOIN NOT INDEXED got %+v err=%v", resJoinNotIdx, err)
	}

	// NOT INDEXED on R-Tree virtual table disables spatial index pushdown (`VIRTUAL TABLE INDEX` -> plain `SCAN`):
	eqpRTDefault := queryEQPDetails(t, eng, `SELECT id FROM boxes_rt WHERE minX >= 0 AND maxX <= 20`)
	if len(eqpRTDefault) != 1 || !strings.Contains(eqpRTDefault[0], "VIRTUAL TABLE INDEX") {
		t.Fatalf("expected default R-Tree spatial query to use VIRTUAL TABLE INDEX, got %v", eqpRTDefault)
	}
	eqpRTNotIdx := queryEQPDetails(t, eng, `SELECT id FROM boxes_rt NOT INDEXED WHERE minX >= 0 AND maxX <= 20`)
	if len(eqpRTNotIdx) != 1 || eqpRTNotIdx[0] != "SCAN boxes_rt" {
		t.Fatalf("expected R-Tree NOT INDEXED to disable spatial index pushdown (`SCAN boxes_rt`), got %v", eqpRTNotIdx)
	}
	resRTNotIdx, err := eng.Query(ctx, `SELECT id FROM boxes_rt NOT INDEXED WHERE minX >= 0 AND maxX <= 20`)
	if err != nil || len(resRTNotIdx.Rows) != 1 || resRTNotIdx.Rows[0][0].Int64() != 1 {
		t.Fatalf("R-Tree NOT INDEXED got %+v err=%v", resRTNotIdx, err)
	}

	// NOT INDEXED on CTE and View is permitted by SQLite:
	resViewNotIdx, err := eng.Query(ctx, `
		WITH cte_cat AS (SELECT name FROM categories WHERE name = 'tools')
		SELECT v.sku
		FROM cte_cat AS cc NOT INDEXED
		JOIN v_active_products AS v NOT INDEXED ON v.category = cc.name
	`)
	if err != nil || len(resViewNotIdx.Rows) != 1 || resViewNotIdx.Rows[0][0].Text() != "TL-01" {
		t.Fatalf("CTE/View NOT INDEXED query failed: %+v err=%v", resViewNotIdx, err)
	}

	// 3. UPDATE & DELETE with NOT INDEXED (rowid and WITHOUT ROWID):
	eqpUpdNotIdx := queryEQPDetails(t, eng, `UPDATE products NOT INDEXED SET price = price + 10 WHERE id = 1`)
	if len(eqpUpdNotIdx) != 1 || eqpUpdNotIdx[0] != "SCAN products" {
		t.Fatalf("expected SCAN products on UPDATE NOT INDEXED, got %v", eqpUpdNotIdx)
	}
	mustExecSQL(t, eng, `UPDATE products NOT INDEXED SET price = price + 10 WHERE id = 1`)
	mustExecSQL(t, eng, `UPDATE wr_configs AS w NOT INDEXED SET val = '45s' WHERE w.ns = 'prod' AND w.cfg_key = 'timeout'`)

	eqpDelNotIdx := queryEQPDetails(t, eng, `DELETE FROM products NOT INDEXED WHERE id = 999`)
	if len(eqpDelNotIdx) != 1 || eqpDelNotIdx[0] != "SCAN products" {
		t.Fatalf("expected SCAN products on DELETE NOT INDEXED, got %v", eqpDelNotIdx)
	}
	mustExecSQL(t, eng, `INSERT INTO products VALUES (99, 'books', 'TMP-99', 10, 0, 'temp');`)
	mustExecSQL(t, eng, `DELETE FROM products NOT INDEXED WHERE category = 'books' AND sku = 'TMP-99';`)
	mustExecSQL(t, eng, `INSERT INTO wr_configs VALUES ('tmp', 'k', 'tag_tmp', 0, 'v');`)
	mustExecSQL(t, eng, `DELETE FROM wr_configs NOT INDEXED WHERE ns = 'tmp' AND cfg_key = 'k';`)

	// -------------------------------------------------------------------------
	// B. INDEXED BY <idx> forces named index (SEARCH with bounds & SCAN USING INDEX without bounds)
	// -------------------------------------------------------------------------

	// 1. Single-table SELECT: force non-covering idx_prod_cat even when id = 1 PK seek & covering index exist!
	eqpForcedSearch := queryEQPDetails(t, eng,
		`SELECT id, sku, note FROM products INDEXED BY idx_prod_cat WHERE id = 1 AND category = 'books'`)
	if len(eqpForcedSearch) != 1 || eqpForcedSearch[0] != "SEARCH products USING INDEX idx_prod_cat (category=?)" {
		t.Fatalf("expected SEARCH products USING INDEX idx_prod_cat (category=?), got %v", eqpForcedSearch)
	}
	resForcedSearch, err := eng.Query(ctx,
		`SELECT id, sku, note FROM products INDEXED BY idx_prod_cat WHERE id = 1 AND category = 'books'`)
	if err != nil || len(resForcedSearch.Rows) != 1 || resForcedSearch.Rows[0][1].Text() != "BK-01" {
		t.Fatalf("forced SEARCH got %+v err=%v", resForcedSearch, err)
	}

	// Force covering index via INDEXED BY:
	eqpForcedCov := queryEQPDetails(t, eng,
		`SELECT id, sku FROM products INDEXED BY idx_prod_cat_sku WHERE category = 'books' ORDER BY sku DESC`)
	if len(eqpForcedCov) < 1 || eqpForcedCov[0] != "SEARCH products USING COVERING INDEX idx_prod_cat_sku (category=?)" {
		t.Fatalf("expected forced covering index search, got %v", eqpForcedCov)
	}
	resForcedCov, err := eng.Query(ctx,
		`SELECT id, sku FROM products INDEXED BY idx_prod_cat_sku WHERE category = 'books' ORDER BY sku DESC`)
	if err != nil || len(resForcedCov.Rows) != 2 || eng.TableLookupsLastQuery() != 0 {
		t.Fatalf("forced covering index rows=%d lookups=%d err=%v", len(resForcedCov.Rows), eng.TableLookupsLastQuery(), err)
	}

	// 2. Full-index-scan fallback when a forced non-partial index has NO equality/range bounds:
	// Note that row 4 has category IS NULL and price = 500, which MUST still be returned via Index B-Tree scan!
	eqpForcedFullScan := queryEQPDetails(t, eng,
		`SELECT id, sku, note FROM products INDEXED BY idx_prod_cat WHERE price >= 400 ORDER BY id`)
	if len(eqpForcedFullScan) < 1 || eqpForcedFullScan[0] != "SCAN products USING INDEX idx_prod_cat" {
		t.Fatalf("expected full-index-scan fallback SCAN products USING INDEX idx_prod_cat, got %v", eqpForcedFullScan)
	}
	resForcedFullScan, err := eng.Query(ctx,
		`SELECT id, sku, note FROM products INDEXED BY idx_prod_cat WHERE price >= 400 ORDER BY id`)
	if err != nil {
		t.Fatalf("forced full-index-scan query failed: %v", err)
	}
	if got := formatEngineRowsPipe(resForcedFullScan); got != "2|BK-02|archived-ed\n3|TL-01|wrench\n4|UN-01|uncategorized" {
		t.Fatalf("forced full-index-scan rows =\n%s", got)
	}

	// WITHOUT ROWID forced secondary index (both SEARCH and full-index-scan fallback):
	eqpWRForcedSearch := queryEQPDetails(t, eng,
		`SELECT cfg_key, val FROM wr_configs INDEXED BY idx_wr_tag WHERE ns = 'prod' AND tag = 'net' ORDER BY cfg_key`)
	if len(eqpWRForcedSearch) < 1 || eqpWRForcedSearch[0] != "SEARCH wr_configs USING INDEX idx_wr_tag (tag=?)" {
		t.Fatalf("expected WITHOUT ROWID forced idx_wr_tag search, got %v", eqpWRForcedSearch)
	}
	eqpWRForcedScan := queryEQPDetails(t, eng,
		`SELECT cfg_key, val FROM wr_configs INDEXED BY idx_wr_tag WHERE val = '45s'`)
	if len(eqpWRForcedScan) != 1 || eqpWRForcedScan[0] != "SCAN wr_configs USING INDEX idx_wr_tag" {
		t.Fatalf("expected WITHOUT ROWID forced idx_wr_tag scan fallback, got %v", eqpWRForcedScan)
	}
	resWRForcedScan, err := eng.Query(ctx, `SELECT cfg_key, val FROM wr_configs INDEXED BY idx_wr_tag WHERE val = '45s'`)
	if err != nil || len(resWRForcedScan.Rows) != 1 || resWRForcedScan.Rows[0][0].Text() != "timeout" {
		t.Fatalf("WITHOUT ROWID forced scan got %+v err=%v", resWRForcedScan, err)
	}

	// 3. Multi-table JOIN with INDEXED BY (including valid implied partial index):
	eqpJoinForced := queryEQPDetails(t, eng, `
		SELECT c.name, p.sku
		FROM categories c
		JOIN products AS p INDEXED BY idx_prod_cat ON p.category = c.name
		WHERE c.name = 'books'
		ORDER BY p.id
	`)
	// Notice without hint, `SELECT c.name, p.sku` would pick covering `idx_prod_cat_sku`; hint forces `idx_prod_cat`!
	if len(eqpJoinForced) < 2 || eqpJoinForced[1] != "SEARCH products AS p USING INDEX idx_prod_cat (category=?)" {
		t.Fatalf("expected JOIN INDEXED BY to force non-covering idx_prod_cat, got %v", eqpJoinForced)
	}

	eqpJoinPartial := queryEQPDetails(t, eng, `
		SELECT c.name, p.sku
		FROM categories c
		JOIN products AS p INDEXED BY idx_prod_active_price ON p.category = c.name
		WHERE p.active = 1 AND p.price >= 500
	`)
	if len(eqpJoinPartial) < 2 || !strings.Contains(strings.Join(eqpJoinPartial, " | "), "SEARCH products AS p USING INDEX idx_prod_active_price (price>=?)") {
		t.Fatalf("expected JOIN INDEXED BY implied partial index to succeed, got %v", eqpJoinPartial)
	}

	// 4. UPDATE and DELETE with INDEXED BY (both bounded SEARCH and unbounded SCAN USING INDEX):
	eqpUpdForcedSearch := queryEQPDetails(t, eng,
		`UPDATE products INDEXED BY idx_prod_active_price SET note = 'premium' WHERE active = 1 AND price >= 800`)
	if len(eqpUpdForcedSearch) != 1 || eqpUpdForcedSearch[0] != "SEARCH products USING INDEX idx_prod_active_price (price>=?)" {
		t.Fatalf("expected UPDATE INDEXED BY partial index search, got %v", eqpUpdForcedSearch)
	}
	updRet, err := eng.Query(ctx,
		`UPDATE products INDEXED BY idx_prod_active_price SET note = 'premium' WHERE active = 1 AND price >= 800 RETURNING id, note`)
	if err != nil || len(updRet.Rows) != 1 || updRet.Rows[0][0].Int64() != 3 {
		t.Fatalf("UPDATE INDEXED BY RETURNING got %+v err=%v", updRet, err)
	}

	// UPDATE with full-index-scan fallback (no bounds on idx_prod_cat):
	eqpUpdForcedScan := queryEQPDetails(t, eng,
		`UPDATE products INDEXED BY idx_prod_cat SET price = price + 1 WHERE sku = 'UN-01'`)
	if len(eqpUpdForcedScan) != 1 || eqpUpdForcedScan[0] != "SCAN products USING INDEX idx_prod_cat" {
		t.Fatalf("expected UPDATE INDEXED BY full-index-scan fallback, got %v", eqpUpdForcedScan)
	}
	mustExecSQL(t, eng, `UPDATE products INDEXED BY idx_prod_cat SET price = price + 1 WHERE sku = 'UN-01'`)

	// DELETE with INDEXED BY (bounded + full-index-scan fallback, rowid + WITHOUT ROWID):
	mustExecSQL(t, eng, `
		INSERT INTO products VALUES (50, 'tools', 'DEL-1', 50, 1, 'del1'), (51, 'tools', 'DEL-2', 60, 0, 'del2');
		INSERT INTO wr_configs VALUES ('del_ns', 'k1', 'del_tag', 1, 'v1');
	`)
	eqpDelForced := queryEQPDetails(t, eng, `DELETE FROM products INDEXED BY idx_prod_cat WHERE category = 'tools' AND sku = 'DEL-1'`)
	if len(eqpDelForced) != 1 || eqpDelForced[0] != "SEARCH products USING INDEX idx_prod_cat (category=?)" {
		t.Fatalf("expected DELETE INDEXED BY search, got %v", eqpDelForced)
	}
	mustExecSQL(t, eng, `DELETE FROM products INDEXED BY idx_prod_cat WHERE category = 'tools' AND sku = 'DEL-1'`)

	eqpDelForcedScan := queryEQPDetails(t, eng, `DELETE FROM products INDEXED BY idx_prod_cat WHERE sku = 'DEL-2'`)
	if len(eqpDelForcedScan) != 1 || eqpDelForcedScan[0] != "SCAN products USING INDEX idx_prod_cat" {
		t.Fatalf("expected DELETE INDEXED BY full-index-scan fallback, got %v", eqpDelForcedScan)
	}
	mustExecSQL(t, eng, `DELETE FROM products INDEXED BY idx_prod_cat WHERE sku = 'DEL-2'`)
	mustExecSQL(t, eng, `DELETE FROM wr_configs INDEXED BY idx_wr_live_tag WHERE live = 1 AND tag = 'del_tag'`)

	// -------------------------------------------------------------------------
	// C. Fail-Closed Errors (Missing Index, View/CTE/VTab/Subquery/TVF, Unimplied Partial Index)
	// -------------------------------------------------------------------------

	cannotUseCases := []struct {
		desc string
		sql  string
	}{
		{"missing index on single-table SELECT", `SELECT * FROM products INDEXED BY no_such_idx WHERE id = 1`},
		{"missing index on EXPLAIN QUERY PLAN", `EXPLAIN QUERY PLAN SELECT * FROM products INDEXED BY no_such_idx`},
		{"missing index on multi-table JOIN", `SELECT * FROM categories c JOIN products p INDEXED BY no_such_idx ON p.category = c.name`},
		{"missing index on UPDATE", `UPDATE products INDEXED BY no_such_idx SET price = 1 WHERE id = 1`},
		{"missing index on DELETE", `DELETE FROM products INDEXED BY no_such_idx WHERE id = 1`},
		{"missing index on WITHOUT ROWID", `SELECT * FROM wr_configs INDEXED BY no_such_idx`},
		{"INDEXED BY on View (SELECT)", `SELECT * FROM v_active_products INDEXED BY idx_prod_cat`},
		{"INDEXED BY on View (JOIN)", `SELECT * FROM categories c JOIN v_active_products v INDEXED BY idx_prod_cat ON v.category = c.name`},
		{"INDEXED BY on View (EXPLAIN)", `EXPLAIN QUERY PLAN SELECT * FROM v_active_products INDEXED BY idx_prod_cat`},
		{"INDEXED BY on View (UPDATE)", `UPDATE v_active_products INDEXED BY idx_prod_cat SET price = 1`},
		{"INDEXED BY on View (DELETE)", `DELETE FROM v_active_products INDEXED BY idx_prod_cat`},
		{"INDEXED BY on CTE (SELECT)", `WITH cte AS (SELECT 1 AS x) SELECT * FROM cte INDEXED BY idx_any`},
		{"INDEXED BY on CTE (JOIN)", `WITH cte AS (SELECT 'books' AS name) SELECT * FROM cte INDEXED BY idx_any JOIN products p ON p.category = cte.name`},
		{"INDEXED BY on FTS5 (SELECT)", `SELECT * FROM docs_fts INDEXED BY idx_any WHERE docs_fts MATCH 'sqlite'`},
		{"INDEXED BY on R-Tree (SELECT)", `SELECT * FROM boxes_rt INDEXED BY idx_any WHERE id = 1`},
		{"INDEXED BY on R-Tree (JOIN)", `SELECT * FROM products p JOIN boxes_rt b INDEXED BY idx_any ON b.id = p.id`},
		{"INDEXED BY on R-Tree (UPDATE)", `UPDATE boxes_rt INDEXED BY idx_any SET maxX = 20 WHERE id = 1`},
		{"INDEXED BY on R-Tree (DELETE)", `DELETE FROM boxes_rt INDEXED BY idx_any WHERE id = 1`},
		{"INDEXED BY on sqlite_schema", `SELECT name FROM sqlite_schema INDEXED BY idx_any`},
	}
	for _, tc := range cannotUseCases {
		_, err := eng.Exec(ctx, tc.sql)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "cannot use index") {
			t.Fatalf("%s: expected error containing 'cannot use index', got %v", tc.desc, err)
		}
	}

	// Subqueries and table-valued functions reject both INDEXED BY and NOT INDEXED at parse time:
	syntaxHintCases := []string{
		`SELECT * FROM (SELECT 1 AS x) AS sub INDEXED BY idx_any`,
		`SELECT * FROM (SELECT 1 AS x) AS sub NOT INDEXED`,
		`SELECT * FROM json_each('[1,2,3]') AS j INDEXED BY idx_any`,
		`SELECT * FROM json_each('[1,2,3]') AS j NOT INDEXED`,
	}
	for _, badSQL := range syntaxHintCases {
		if _, err := eng.Query(ctx, badSQL); !errors.Is(err, ErrSyntax) {
			t.Fatalf("expected ErrSyntax for %q, got %v", badSQL, err)
		}
	}

	// Partial index whose WHERE clause is NOT implied by the query MUST fail closed with "no query solution" / "cannot use index"!
	noQuerySolutionCases := []struct {
		desc string
		sql  string
		args []any
	}{
		{
			desc: "single-table SELECT missing partial predicate",
			sql:  `SELECT id FROM products INDEXED BY idx_prod_active_price WHERE price >= 200`,
		},
		{
			desc: "single-table SELECT with bound parameter instead of constant active=1",
			sql:  `SELECT id FROM products INDEXED BY idx_prod_active_price WHERE active = ? AND price >= 200`,
			args: []any{1},
		},
		{
			desc: "EXPLAIN QUERY PLAN missing partial predicate",
			sql:  `EXPLAIN QUERY PLAN SELECT id FROM products INDEXED BY idx_prod_active_price WHERE price >= 200`,
		},
		{
			desc: "multi-table JOIN missing partial predicate",
			sql:  `SELECT c.name, p.sku FROM categories c JOIN products p INDEXED BY idx_prod_active_price ON p.category = c.name WHERE p.price >= 200`,
		},
		{
			desc: "LEFT JOIN where partial predicate is in outer WHERE instead of ON",
			sql:  `SELECT c.name, p.sku FROM categories c LEFT JOIN products p INDEXED BY idx_prod_active_price ON p.category = c.name WHERE p.active = 1`,
		},
		{
			desc: "UPDATE missing partial predicate",
			sql:  `UPDATE products INDEXED BY idx_prod_active_price SET note = 'bad' WHERE price >= 200`,
		},
		{
			desc: "DELETE missing partial predicate",
			sql:  `DELETE FROM products INDEXED BY idx_prod_active_price WHERE price >= 200`,
		},
		{
			desc: "WITHOUT ROWID missing partial predicate",
			sql:  `SELECT val FROM wr_configs INDEXED BY idx_wr_live_tag WHERE tag = 'net'`,
		},
	}
	for _, tc := range noQuerySolutionCases {
		_, err := eng.Query(ctx, tc.sql, tc.args...)
		if err == nil {
			t.Fatalf("%s: expected fail-closed error, got nil", tc.desc)
		}
		lowErr := strings.ToLower(err.Error())
		if !strings.Contains(lowErr, "no query solution") && !strings.Contains(lowErr, "cannot use index") {
			t.Fatalf("%s: expected 'no query solution' / 'cannot use index', got %v", tc.desc, err)
		}
	}

	if msgs, err := eng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;"); ran && icOut != "ok" {
		t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q, want ok", icOut)
	}
}

// ============================================================================
// 3. GROUPS Window Frames + Multi-Table Join Differential Verification vs sqlite3
// ============================================================================

func TestV070GroupsWindowFrames_ExcludeChainingAndSQLite3Parity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v070_groups_window.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	mustExecSQL(t, eng, `
		PRAGMA journal_mode = WAL;

		CREATE TABLE departments (
			id INTEGER PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			active INTEGER NOT NULL
		);

		CREATE TABLE employees (
			id INTEGER PRIMARY KEY,
			dept_id INTEGER NOT NULL,
			handle TEXT NOT NULL,
			band TEXT NOT NULL
		);
		CREATE INDEX idx_emp_dept ON employees(dept_id);

		CREATE TABLE review_scores (
			id INTEGER PRIMARY KEY,
			emp_id INTEGER NOT NULL,
			quarter TEXT NOT NULL,
			pts INTEGER NOT NULL,
			bonus INTEGER
		);
		CREATE INDEX idx_rev_emp ON review_scores(emp_id);

		-- Dedicated peer-group matrix table with duplicate ORDER BY sort keys + NULL keys:
		-- Partition 'eng' has 4 peer groups on pts:
		--   group 0: pts=10 -> rows (1 'ada')
		--   group 1: pts=20 -> rows (2 'bob', 3 'carol', 4 'dan')   [3-way tie]
		--   group 2: pts=35 -> rows (5 'erin', 6 'frank')           [2-way tie]
		--   group 3: pts=50 -> rows (7 'grace')
		-- Partition 'ops' has NULL peer keys + ties:
		--   rows (8 NULL 'hank'), (9 NULL 'ivy'), (10 15 'jack'), (11 30 'kate'), (12 30 'leo')
		CREATE TABLE peer_events (
			id INTEGER PRIMARY KEY,
			team TEXT NOT NULL,
			actor TEXT NOT NULL,
			band TEXT NOT NULL,
			pts INTEGER,
			val INTEGER NOT NULL
		);

		INSERT INTO peer_events VALUES
			(1,  'eng', 'ada',   'L4', 10,   100),
			(2,  'eng', 'bob',   'L4', 20,   200),
			(3,  'eng', 'carol', 'L5', 20,   300),
			(4,  'eng', 'dan',   'L5', 20,   400),
			(5,  'eng', 'erin',  'L5', 35,   500),
			(6,  'eng', 'frank', 'L6', 35,   600),
			(7,  'eng', 'grace', 'L6', 50,   700),
			(8,  'ops', 'hank',  'L3', NULL, 50),
			(9,  'ops', 'ivy',   'L3', NULL, 70),
			(10, 'ops', 'jack',  'L4', 15,   150),
			(11, 'ops', 'kate',  'L5', 30,   300),
			(12, 'ops', 'leo',   'L5', 30,   350);

		INSERT INTO departments VALUES
			(1, 'core-db', 1),
			(2, 'infra',   1),
			(3, 'legacy',  0);

		INSERT INTO employees VALUES
			(1, 1, 'ada',   'B1'),
			(2, 1, 'bob',   'B1'),
			(3, 1, 'carol', 'B2'),
			(4, 1, 'dan',   'B2'),
			(5, 1, 'erin',  'B3'),
			(6, 2, 'zoe',   'B1'),
			(7, 2, 'yan',   'B1'),
			(8, 2, 'xav',   'B2'),
			(9, 3, 'old',   'B1');

		INSERT INTO review_scores VALUES
			(1, 1, 'Q1', 80, 10),
			(2, 2, 'Q1', 80, 20),
			(3, 3, 'Q1', 90, 30),
			(4, 4, 'Q1', 90, 40),
			(5, 5, 'Q1', 95, 50),
			(6, 6, 'Q1', 70, 15),
			(7, 7, 'Q1', 70, 25),
			(8, 8, 'Q1', 85, 35),
			(9, 9, 'Q1', 60, 5);

		ANALYZE;
	`)

	// 1. Validate fail-closed syntax/offset errors on invalid GROUPS frames:
	invalidGroupsSQL := []string{
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS 1 FOLLOWING) FROM peer_events`,
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS BETWEEN CURRENT ROW AND 1 PRECEDING) FROM peer_events`,
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS BETWEEN 1 FOLLOWING AND CURRENT ROW) FROM peer_events`,
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS BETWEEN -1 PRECEDING AND 1 FOLLOWING) FROM peer_events`,
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS BETWEEN 1.5 PRECEDING AND 1 FOLLOWING) FROM peer_events`,
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS BETWEEN NULL PRECEDING AND 1 FOLLOWING) FROM peer_events`,
		`SELECT SUM(val) OVER (ORDER BY pts GROUPS BETWEEN 'bad' PRECEDING AND 1 FOLLOWING) FROM peer_events`,
		`SELECT SUM(val) OVER (w_grp GROUPS CURRENT ROW) FROM peer_events WINDOW w_grp AS (ORDER BY pts GROUPS UNBOUNDED PRECEDING)`,
	}
	for _, badSQL := range invalidGroupsSQL {
		if _, err := eng.Query(ctx, badSQL); !errors.Is(err, ErrSyntax) {
			t.Fatalf("expected ErrSyntax for invalid GROUPS query %q, got %v", badSQL, err)
		}
	}

	// 2. Comprehensive GROUPS window queries (single-table + multi-table cost-reordered join)
	// verified both by deterministic assertions AND bit-exact against /usr/bin/sqlite3!
	paritySuite := []struct {
		name string
		sql  string
	}{
		{
			name: "groups_bounds_unbounded_current_preceding_following_and_excludes",
			sql: `
				SELECT
					id,
					actor,
					pts,
					SUM(val) OVER (w_ord GROUPS UNBOUNDED PRECEDING),
					SUM(val) OVER (w_ord GROUPS CURRENT ROW),
					SUM(val) OVER (w_ord GROUPS 1 PRECEDING),
					SUM(val) OVER (w_ord GROUPS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW),
					SUM(val) OVER (w_ord GROUPS BETWEEN CURRENT ROW AND UNBOUNDED FOLLOWING),
					SUM(val) OVER (w_ord GROUPS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING),
					SUM(val) OVER (w_ord GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE NO OTHERS),
					COALESCE(SUM(val) OVER (w_ord GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW), -1),
					COALESCE(SUM(val) OVER (w_ord GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), -1),
					SUM(val) OVER (w_ord GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES),
					COALESCE(SUM(val) OVER (w_ord GROUPS BETWEEN 2 PRECEDING AND 1 PRECEDING), -1),
					COALESCE(SUM(val) OVER (w_ord GROUPS BETWEEN 1 FOLLOWING AND 2 FOLLOWING), -1),
					COALESCE(SUM(val) OVER (w_ord GROUPS BETWEEN 0 PRECEDING AND 0 FOLLOWING EXCLUDE GROUP), -1),
					SUM(val) OVER (w_ord GROUPS BETWEEN 0 PRECEDING AND 0 FOLLOWING EXCLUDE TIES),
					COUNT(*) OVER w_chained,
					COALESCE(FIRST_VALUE(actor) OVER (ORDER BY pts ASC, id ASC GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), 'NONE'),
					COALESCE(LAST_VALUE(actor) OVER (ORDER BY pts ASC, id ASC GROUPS BETWEEN 1 PRECEDING AND 0 FOLLOWING EXCLUDE CURRENT ROW), 'NONE'),
					COALESCE(NTH_VALUE(actor, 2) OVER (ORDER BY pts ASC, id ASC GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES), 'NONE'),
					COALESCE(GROUP_CONCAT(actor, ',') OVER (ORDER BY pts ASC, id ASC GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), 'NONE'),
					JSON_GROUP_ARRAY(actor) OVER (ORDER BY pts ASC, id ASC GROUPS BETWEEN 0 PRECEDING AND 0 FOLLOWING EXCLUDE CURRENT ROW)
				FROM peer_events
				WHERE team = 'eng'
				WINDOW
					w_base    AS (PARTITION BY team),
					w_ord     AS (w_base ORDER BY pts ASC),
					w_chained AS (w_ord GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES)
				ORDER BY id;
			`,
		},
		{
			name: "groups_with_null_peers_desc_and_composite_multi_column_order_by",
			sql: `
				SELECT
					id,
					team,
					actor,
					COALESCE(pts, -999),
					SUM(val) OVER (
						PARTITION BY team
						ORDER BY pts ASC
						GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE NO OTHERS
					),
					SUM(val) OVER (
						PARTITION BY team
						ORDER BY pts DESC
						GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW EXCLUDE TIES
					),
					SUM(val) OVER (
						PARTITION BY team
						ORDER BY band ASC, pts DESC
						GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW
					)
				FROM peer_events
				ORDER BY id;
			`,
		},
		{
			name: "multi_table_reordered_join_with_groups_window_frames",
			sql: `
				SELECT
					d.code,
					e.handle,
					r.pts,
					DENSE_RANK() OVER w_dept_pts,
					SUM(r.bonus) OVER (w_dept_pts GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE NO OTHERS),
					COALESCE(SUM(r.bonus) OVER (w_dept_pts GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), 0),
					SUM(r.bonus) OVER (w_dept_pts GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES),
					ROUND(AVG(r.pts) OVER (w_dept_pts GROUPS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW EXCLUDE CURRENT ROW), 2)
				FROM review_scores r
				INNER JOIN employees e ON e.id = r.emp_id
				INNER JOIN departments d ON d.id = e.dept_id
				WHERE d.active = 1 AND r.quarter = 'Q1'
				WINDOW
					w_dept     AS (PARTITION BY d.code),
					w_dept_pts AS (w_dept ORDER BY r.pts ASC)
				ORDER BY d.code ASC, e.id ASC;
			`,
		},
	}

	gotOutputs := make([]string, len(paritySuite))
	for i, tc := range paritySuite {
		qr, err := eng.Query(ctx, tc.sql)
		if err != nil {
			t.Fatalf("GROUPS query %s failed: %v", tc.name, err)
		}
		gotOutputs[i] = formatEngineRowsPipe(qr)
	}

	// Spot-check key GROUPS semantics on row 3 ('carol', pts=20 in 3-way peer group [bob=200, carol=300, dan=400]):
	// - GROUPS CURRENT ROW = 200+300+400 = 900
	// - GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE NO OTHERS = group0(100) + group1(900) + group2(1100) = 2100
	// - EXCLUDE CURRENT ROW = 2100 - 300 = 1800
	// - EXCLUDE GROUP = 100 + 1100 = 1200
	// - EXCLUDE TIES = 100 + 300 + 1100 = 1500
	q0Lines := strings.Split(gotOutputs[0], "\n")
	if len(q0Lines) != 7 {
		t.Fatalf("expected 7 rows in eng partition output, got %d:\n%s", len(q0Lines), gotOutputs[0])
	}
	if !strings.HasPrefix(q0Lines[2], "3|carol|20|1000|900|1000|1000|2700|2800|2100|1800|1200|1500|") {
		t.Fatalf("unexpected GROUPS frame values for carol (row 3):\n%s", q0Lines[2])
	}

	if msgs, err := eng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
		t.Fatalf("IntegrityCheck = %v, %v", msgs, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	rep, err := InspectFile(dbPath)
	if err != nil || !rep.IntegrityOK {
		t.Fatalf("InspectFile(%s): IntegrityOK=%v msgs=%v err=%v", dbPath, rep != nil && rep.IntegrityOK, rep, err)
	}

	if _, err := exec.LookPath("sqlite3"); err == nil {
		icOut, ran := runSQLite3CLI(t, dbPath, "PRAGMA integrity_check;")
		if !ran || icOut != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check = %q (ran=%v), want ok", icOut, ran)
		}
		for i, tc := range paritySuite {
			cliOut, _ := runSQLite3CLI(t, dbPath, tc.sql)
			cliNorm := strings.ReplaceAll(strings.TrimSpace(cliOut), "\r\n", "\n")
			if gotOutputs[i] != cliNorm {
				t.Fatalf("differential parity mismatch against /usr/bin/sqlite3 on %s:\n--- RawGo Engine ---\n%s\n--- /usr/bin/sqlite3 ---\n%s",
					tc.name, gotOutputs[i], cliNorm)
			}
		}
	}
}
