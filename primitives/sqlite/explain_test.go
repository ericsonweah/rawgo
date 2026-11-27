package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type eqpRow struct {
	ID      int64
	Parent  int64
	NotUsed int64
	Detail  string
}

func queryExplainRows(t *testing.T, sqlDB interface {
	QueryContext(ctx context.Context, query string, args ...any) (*QueryResult, error)
}, query string, args ...any) []eqpRow {
	t.Helper()
	qr, err := sqlDB.QueryContext(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("Query(%q) failed: %v", query, err)
	}
	wantCols := []string{"id", "parent", "notused", "detail"}
	if len(qr.Columns) != len(wantCols) {
		t.Fatalf("columns = %v, want %v", qr.Columns, wantCols)
	}
	for i, wc := range wantCols {
		if qr.Columns[i] != wc {
			t.Fatalf("column[%d] = %q, want %q", i, qr.Columns[i], wc)
		}
	}
	out := make([]eqpRow, len(qr.Rows))
	for i, r := range qr.Rows {
		out[i] = eqpRow{
			ID:      r[0].Int64(),
			Parent:  r[1].Int64(),
			NotUsed: r[2].Int64(),
			Detail:  r[3].AsString(),
		}
	}
	return out
}

type engineQueryAdapter struct {
	eng *Engine
}

func (a engineQueryAdapter) QueryContext(ctx context.Context, query string, args ...any) (*QueryResult, error) {
	return a.eng.Query(ctx, query, args...)
}

func TestExplainAndExplainQueryPlan_RowID_WithoutRowID_FTS5_RTree(t *testing.T) {
	ctx := context.Background()
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	defer db.Close()

	ddls := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			tenant_id INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			bio TEXT
		)`,
		`CREATE UNIQUE INDEX idx_users_email ON users(email)`,
		`CREATE INDEX idx_users_tenant_created ON users(tenant_id, created_at)`,
		`INSERT INTO users(id, email, tenant_id, created_at, bio) VALUES
			(1, 'alice@example.com', 10, 100, 'founder'),
			(2, 'bob@example.com',   10, 200, 'member'),
			(3, 'carol@example.com', 10, 300, 'ops'),
			(4, 'dave@example.com',  20, 150, 'external')`,

		`CREATE TABLE kv_without_rowid (
			tenant TEXT NOT NULL,
			k TEXT NOT NULL,
			tag TEXT NOT NULL,
			v BLOB,
			PRIMARY KEY (tenant, k)
		) WITHOUT ROWID`,
		`CREATE INDEX idx_kv_tag ON kv_without_rowid(tag)`,

		`CREATE VIRTUAL TABLE docs_fts USING fts5(title, body)`,
		`INSERT INTO docs_fts(rowid, title, body) VALUES (1, 'RawGo SQLite', 'Pure Go zero dependency query planner')`,

		`CREATE VIRTUAL TABLE spatial_boxes USING rtree(id, minX, maxX, minY, maxY)`,
		`INSERT INTO spatial_boxes VALUES (1, 10.0, 20.0, 30.0, 40.0)`,
	}
	for _, ddl := range ddls {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("DDL %q failed: %v", ddl, err)
		}
	}

	readDBExplain := func(query string, args ...any) []eqpRow {
		t.Helper()
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("db.QueryContext(%q): %v", query, err)
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatalf("rows.Columns: %v", err)
		}
		if strings.Join(cols, ",") != "id,parent,notused,detail" {
			t.Fatalf("unexpected columns: %v", cols)
		}
		var res []eqpRow
		for rows.Next() {
			var r eqpRow
			if err := rows.Scan(&r.ID, &r.Parent, &r.NotUsed, &r.Detail); err != nil {
				t.Fatalf("rows.Scan: %v", err)
			}
			res = append(res, r)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows.Err: %v", err)
		}
		return res
	}

	// 1. Rowid table: full scan vs INTEGER PRIMARY KEY vs secondary index (both EXPLAIN and EXPLAIN QUERY PLAN)
	scanPlan := readDBExplain(`EXPLAIN QUERY PLAN SELECT * FROM users WHERE bio = 'founder'`)
	if len(scanPlan) != 1 || scanPlan[0].Detail != "SCAN users" {
		t.Fatalf("expected [SCAN users], got %+v", scanPlan)
	}

	pkPlan := readDBExplain(`EXPLAIN SELECT id, email FROM users WHERE id = ?`, 1)
	if len(pkPlan) != 1 || pkPlan[0].Detail != "SEARCH users USING INTEGER PRIMARY KEY (rowid=?)" {
		t.Fatalf("expected INTEGER PRIMARY KEY search, got %+v", pkPlan)
	}

	// Bound parameter (`EXPLAIN SELECT ...` — mirrors primitives/sql ModelQuery.Explain(ctx))
	idxBoundPlan := readDBExplain(`EXPLAIN SELECT id, email FROM users WHERE email = ?`, "alice@example.com")
	if len(idxBoundPlan) != 1 || idxBoundPlan[0].Detail != "SEARCH users USING COVERING INDEX idx_users_email (email=?)" {
		t.Fatalf("expected idx_users_email covering search with bound arg, got %+v", idxBoundPlan)
	}

	// Unbound parameter (`EXPLAIN QUERY PLAN SELECT ... WHERE email = ?` with 0 args via Prepare + Query)
	prep, err := db.PrepareContext(ctx, `EXPLAIN QUERY PLAN SELECT id, email FROM users WHERE email = ?`)
	if err != nil {
		t.Fatalf("Prepare EXPLAIN QUERY PLAN: %v", err)
	}
	defer prep.Close()
	pRows, err := prep.QueryContext(ctx)
	if err != nil {
		t.Fatalf("prepared EXPLAIN without args failed: %v", err)
	}
	var unboundDetails []string
	for pRows.Next() {
		var r eqpRow
		if err := pRows.Scan(&r.ID, &r.Parent, &r.NotUsed, &r.Detail); err != nil {
			t.Fatalf("scan prepared EXPLAIN: %v", err)
		}
		unboundDetails = append(unboundDetails, r.Detail)
	}
	pRows.Close()
	if len(unboundDetails) != 1 || unboundDetails[0] != "SEARCH users USING COVERING INDEX idx_users_email (email=?)" {
		t.Fatalf("expected idx_users_email covering search on unbound placeholder, got %v", unboundDetails)
	}

	// Composite secondary index prefix + range on rowid table (plan + execution verification!)
	rangePlan := readDBExplain(
		`EXPLAIN QUERY PLAN SELECT email FROM users WHERE tenant_id = ? AND created_at BETWEEN ? AND ? ORDER BY created_at ASC`,
		10, 150, 250,
	)
	if len(rangePlan) != 1 || rangePlan[0].Detail != "SEARCH users USING INDEX idx_users_tenant_created (tenant_id=? AND created_at>=? AND created_at<=?)" {
		t.Fatalf("expected composite range index search with covered order, got %+v", rangePlan)
	}
	var matchedEmail string
	if err := db.QueryRowContext(ctx, `SELECT email FROM users WHERE tenant_id = ? AND created_at BETWEEN ? AND ?`, 10, 150, 250).Scan(&matchedEmail); err != nil {
		t.Fatalf("rowid composite index range query failed: %v", err)
	}
	if matchedEmail != "bob@example.com" {
		t.Fatalf("rowid composite index range query returned %q, want bob@example.com", matchedEmail)
	}

	// Uncovered ORDER BY emits USE TEMP B-TREE FOR ORDER BY
	sortPlan := readDBExplain(`EXPLAIN QUERY PLAN SELECT * FROM users ORDER BY bio DESC`)
	if len(sortPlan) != 2 || sortPlan[0].Detail != "SCAN users" || sortPlan[1].Detail != "USE TEMP B-TREE FOR ORDER BY" {
		t.Fatalf("expected SCAN + USE TEMP B-TREE FOR ORDER BY, got %+v", sortPlan)
	}

	// 2. WITHOUT ROWID table: scan vs clustered PRIMARY KEY vs secondary index
	wrScan := readDBExplain(`EXPLAIN QUERY PLAN SELECT * FROM kv_without_rowid`)
	if len(wrScan) != 1 || wrScan[0].Detail != "SCAN kv_without_rowid" {
		t.Fatalf("expected SCAN kv_without_rowid, got %+v", wrScan)
	}

	wrPK := readDBExplain(`EXPLAIN QUERY PLAN SELECT v FROM kv_without_rowid WHERE tenant = ? AND k > ?`, "acme", "a")
	if len(wrPK) != 1 || wrPK[0].Detail != "SEARCH kv_without_rowid USING PRIMARY KEY (tenant=? AND k>?)" {
		t.Fatalf("expected WITHOUT ROWID PRIMARY KEY search, got %+v", wrPK)
	}

	wrSecIdx := readDBExplain(`EXPLAIN SELECT k FROM kv_without_rowid WHERE tag = ?`, "hot")
	if len(wrSecIdx) != 1 || wrSecIdx[0].Detail != "SEARCH kv_without_rowid USING INDEX idx_kv_tag (tag=?)" {
		t.Fatalf("expected WITHOUT ROWID secondary index search, got %+v", wrSecIdx)
	}

	// 3. FTS5 virtual table: MATCH virtual index vs full scan
	ftsMatch := readDBExplain(`EXPLAIN QUERY PLAN SELECT rowid, title FROM docs_fts WHERE docs_fts MATCH ?`, "planner")
	if len(ftsMatch) != 1 || ftsMatch[0].Detail != "SEARCH docs_fts USING VIRTUAL TABLE INDEX fts5 (docs_fts=?)" {
		t.Fatalf("expected FTS5 VIRTUAL TABLE INDEX search, got %+v", ftsMatch)
	}

	ftsColMatch := readDBExplain(`EXPLAIN SELECT rowid FROM docs_fts WHERE title MATCH 'RawGo'`)
	if len(ftsColMatch) != 1 || ftsColMatch[0].Detail != "SEARCH docs_fts USING VIRTUAL TABLE INDEX fts5 (title=?)" {
		t.Fatalf("expected column-scoped FTS5 VIRTUAL TABLE INDEX search, got %+v", ftsColMatch)
	}

	ftsScan := readDBExplain(`EXPLAIN QUERY PLAN SELECT rowid, title FROM docs_fts`)
	if len(ftsScan) != 1 || ftsScan[0].Detail != "SCAN docs_fts" {
		t.Fatalf("expected SCAN docs_fts, got %+v", ftsScan)
	}

	// 4. R-Tree virtual table: spatial bounding box vs id lookup vs full scan
	rtreeSpatial := readDBExplain(`EXPLAIN QUERY PLAN SELECT id FROM spatial_boxes WHERE minX <= ? AND maxX >= ? AND minY <= ? AND maxY >= ?`, 15.0, 12.0, 35.0, 32.0)
	if len(rtreeSpatial) != 1 || !strings.Contains(rtreeSpatial[0].Detail, "SEARCH spatial_boxes USING VIRTUAL TABLE INDEX rtree") {
		t.Fatalf("expected R-Tree spatial VIRTUAL TABLE INDEX search, got %+v", rtreeSpatial)
	}

	rtreeID := readDBExplain(`EXPLAIN SELECT * FROM spatial_boxes WHERE id = ?`, 1)
	if len(rtreeID) != 1 || rtreeID[0].Detail != "SEARCH spatial_boxes USING VIRTUAL TABLE INDEX rtree_rowid (id=?)" {
		t.Fatalf("expected R-Tree rowid VIRTUAL TABLE INDEX search, got %+v", rtreeID)
	}

	rtreeScan := readDBExplain(`EXPLAIN QUERY PLAN SELECT * FROM spatial_boxes`)
	if len(rtreeScan) != 1 || rtreeScan[0].Detail != "SCAN spatial_boxes" {
		t.Fatalf("expected SCAN spatial_boxes, got %+v", rtreeScan)
	}
}

func TestExplain_ComplexPlans_ReadOnlySafety_And_Errors(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE accounts (id INTEGER PRIMARY KEY, email TEXT UNIQUE);
		INSERT INTO accounts VALUES (1, 'one@example.com'), (2, 'two@example.com');
	`); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	adapter := engineQueryAdapter{eng: eng}

	// CTE + Compound UNION + Subquery hierarchy
	cteUnion := queryExplainRows(t, adapter, `
		EXPLAIN QUERY PLAN
		WITH active_ids AS (
			SELECT id FROM accounts WHERE email = ?
		)
		SELECT id FROM active_ids
		UNION
		SELECT id FROM accounts WHERE id = ?
	`, "one@example.com", 2)

	if len(cteUnion) < 5 {
		t.Fatalf("expected hierarchical CTE + UNION plan nodes, got %+v", cteUnion)
	}
	if cteUnion[0].Parent != 0 || cteUnion[0].Detail != "MATERIALIZE active_ids" {
		t.Fatalf("unexpected first node: %+v", cteUnion[0])
	}
	if cteUnion[1].Parent != cteUnion[0].ID || !strings.Contains(cteUnion[1].Detail, "SEARCH accounts USING COVERING INDEX") {
		t.Fatalf("expected CTE child node parent=%d using unique covering autoindex, got %+v", cteUnion[0].ID, cteUnion[1])
	}

	// EXPLAIN DELETE / EXPLAIN UPDATE must NOT mutate rows!
	delPlan := queryExplainRows(t, adapter, `EXPLAIN DELETE FROM accounts WHERE id = 1`)
	if len(delPlan) != 1 || delPlan[0].Detail != "SEARCH accounts USING INTEGER PRIMARY KEY (rowid=?)" {
		t.Fatalf("unexpected EXPLAIN DELETE plan: %+v", delPlan)
	}
	updPlan := queryExplainRows(t, adapter, `EXPLAIN QUERY PLAN UPDATE accounts SET email = 'x@y.com' WHERE email = 'two@example.com'`)
	if len(updPlan) != 1 || !strings.Contains(updPlan[0].Detail, "SEARCH accounts USING INDEX") {
		t.Fatalf("unexpected EXPLAIN UPDATE plan: %+v", updPlan)
	}

	res, err := eng.Query(ctx, `SELECT COUNT(*) FROM accounts`)
	if err != nil || res.Rows[0][0].Int64() != 2 {
		t.Fatalf("EXPLAIN DML mutated accounts! count=%v err=%v", res, err)
	}

	// Error cases
	if _, err := eng.Query(ctx, `EXPLAIN`); !errors.Is(err, ErrSyntax) {
		t.Fatalf("expected ErrSyntax on bare EXPLAIN, got %v", err)
	}
	if _, err := eng.Query(ctx, `EXPLAIN EXPLAIN SELECT 1`); !errors.Is(err, ErrSyntax) {
		t.Fatalf("expected ErrSyntax on nested EXPLAIN, got %v", err)
	}
	if _, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT * FROM missing_tbl`); !errors.Is(err, ErrNoSuchTable) {
		t.Fatalf("expected ErrNoSuchTable on missing table in EXPLAIN, got %v", err)
	}
}
