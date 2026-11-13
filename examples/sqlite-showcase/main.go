package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// ShowcaseSummary captures the verified metrics produced by RunShowcase across SQLite v0.1.0–v0.4.0.
type ShowcaseSummary struct {
	EngineVersion           string
	JournalMode             string
	UserVersion             uint32
	PageSize                uint32
	PageCount               uint32
	TableInteriorPages      uint32
	TableLeafPages          uint32
	IndexInteriorPages      uint32
	IndexLeafPages          uint32
	TotalOrders             int
	WALSnapshotOrderCount   int
	CascadedDeletedSKUs     int
	MaxHierarchyDepth       int
	DeepestRegionPath       string
	WarehouseSummaries      []WarehouseStats
	TriggerCount            int
	ViewCount               int
	VirtualTableCount       int
	WithoutRowIDTableCount  int
	SpatialMatchedHub       string
	PolicyTier              string
	PolicyScopeTags         string
	PolicyJSONTreeNodes     int
	AuditEventCount         int
	TriggerRejectedNegative bool
	FTSTopSKU               string
	FTSHighlightedTitle     string
	FTSSnippet              string
	ArchivedHighValueOrders int
	ArchivePath             string
	ArchiveIntegrityOK      bool
	IntegrityOK             bool
}

// WarehouseStats holds aggregated and window-ranked fulfillment statistics per warehouse.
type WarehouseStats struct {
	Code                string
	Tier                string
	OrderCount          int64
	TotalCents          int64
	AvgCents            float64
	DenseRank           int64
	RunningNetworkCents int64
	MaxOrderRef         sql.NullString
}

// RunShowcase executes an end-to-end SQLite3 v0.3.0 workflow at dbPath using both database/sql
// ("rawgo-sqlite") and sqlite.InspectFile, demonstrating WAL mode, concurrent snapshot reads,
// ALTER TABLE schema evolution, enforced Foreign Keys with ON DELETE CASCADE, WITH RECURSIVE
// hierarchy traversal, SQL Window Functions, BEFORE/AFTER triggers & RAISE, views, pure-Go FTS5
// search (Porter stemming, BM25, highlight, snippet), and ATTACH DATABASE multi-DB archival.
func RunShowcase(ctx context.Context, dbPath string) (*ShowcaseSummary, error) {
	db, err := sqlite.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(8)

	var journalMode string
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&journalMode); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enable WAL mode: %w", err)
	}

	_, err = db.ExecContext(ctx, `
		PRAGMA foreign_keys = ON;
		PRAGMA user_version = 2026;

		CREATE TABLE regions (
			id INTEGER PRIMARY KEY,
			parent_id INTEGER REFERENCES regions(id) ON DELETE CASCADE,
			code TEXT NOT NULL UNIQUE
		);

		CREATE TABLE warehouses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			location_city TEXT NOT NULL,
			legacy_flag TEXT DEFAULT 'drop-me'
		);

		CREATE TABLE inventory (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			warehouse_id INTEGER NOT NULL REFERENCES warehouses(id) ON DELETE CASCADE,
			sku TEXT NOT NULL UNIQUE,
			stock INTEGER NOT NULL DEFAULT 0
		);

		CREATE TABLE inventory_audit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sku TEXT NOT NULL,
			old_stock INTEGER NOT NULL,
			new_stock INTEGER NOT NULL,
			op TEXT NOT NULL
		);

		CREATE TABLE orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			warehouse_id INTEGER NOT NULL REFERENCES warehouses(id),
			order_ref TEXT NOT NULL UNIQUE,
			customer TEXT NOT NULL,
			amount_cents INTEGER NOT NULL,
			notes TEXT NOT NULL
		);

		CREATE INDEX idx_orders_warehouse ON orders(warehouse_id);

		CREATE TABLE catalog_docs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sku TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			summary TEXT NOT NULL
		);

		CREATE VIRTUAL TABLE catalog_fts USING fts5(
			sku,
			title,
			summary,
			tokenize = 'porter'
		);

		CREATE TABLE warehouse_policies (
			warehouse_code TEXT,
			policy_rev INTEGER,
			policy_json TEXT NOT NULL,
			PRIMARY KEY (warehouse_code, policy_rev DESC)
		) WITHOUT ROWID;

		CREATE VIRTUAL TABLE warehouse_bounds USING rtree(
			id,
			min_lat, max_lat,
			min_lon, max_lon
		);

		CREATE TRIGGER trg_inventory_guard
		BEFORE INSERT ON inventory
		WHEN NEW.stock < 0
		BEGIN
			SELECT RAISE(ABORT, 'negative stock prohibited');
		END;

		CREATE TRIGGER trg_inventory_ai
		AFTER INSERT ON inventory
		BEGIN
			INSERT INTO inventory_audit(sku, old_stock, new_stock, op)
			VALUES (NEW.sku, 0, NEW.stock, 'INSERT');
		END;

		CREATE TRIGGER trg_inventory_au
		AFTER UPDATE OF stock ON inventory
		BEGIN
			INSERT INTO inventory_audit(sku, old_stock, new_stock, op)
			VALUES (NEW.sku, OLD.stock, NEW.stock, 'UPDATE');
		END;

		CREATE TRIGGER trg_catalog_fts_ai
		AFTER INSERT ON catalog_docs
		BEGIN
			INSERT INTO catalog_fts(rowid, sku, title, summary)
			VALUES (NEW.id, NEW.sku, NEW.title, NEW.summary);
		END;
	`)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	// 1. Evolve warehouses table using ALTER TABLE (ADD COLUMN, RENAME COLUMN, DROP COLUMN),
	// then define a persistent SQL view over flagship fulfillment centers.
	if _, err := db.ExecContext(ctx, `
		ALTER TABLE warehouses ADD COLUMN fulfillment_tier TEXT NOT NULL DEFAULT 'regional';
		ALTER TABLE warehouses RENAME COLUMN location_city TO city;
		ALTER TABLE warehouses DROP COLUMN legacy_flag;

		CREATE VIEW v_flagship_warehouses AS
		SELECT id, code, city FROM warehouses WHERE fulfillment_tier = 'flagship';
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("alter table warehouses & create view: %w", err)
	}

	// 2. Seed hierarchical supply regions & warehouses (including temporary 'BOS' to showcase ON DELETE CASCADE).
	if _, err := db.ExecContext(ctx, `
		INSERT INTO regions (id, parent_id, code) VALUES
			(1, NULL, 'GLOBAL'),
			(2, 1, 'AMERICAS'),
			(3, 2, 'US-WEST'),
			(4, 3, 'SFO-HUB'),
			(5, 2, 'US-EAST'),
			(6, 5, 'NYC-HUB');

		INSERT INTO warehouses (code, city, fulfillment_tier) VALUES
			('SFO', 'San Francisco', 'flagship'),
			('NYC', 'New York', 'flagship'),
			('DEN', 'Denver', 'regional'),
			('BOS', 'Boston', 'decommissioned');

		INSERT INTO inventory (warehouse_id, sku, stock) VALUES
			(4, 'BOS-TEMP-SKU-1', 15),
			(4, 'BOS-TEMP-SKU-2', 40);

		INSERT INTO warehouse_policies (warehouse_code, policy_rev, policy_json) VALUES
			('SFO', 2, '{"sla":"flagship-24x7","scopes":["autonomous","cold-chain","rtree"],"bay_doors":24}'),
			('SFO', 1, '{"sla":"legacy-12x5","scopes":["manual"],"bay_doors":8}'),
			('NYC', 1, '{"sla":"flagship-24x7","scopes":["autonomous","parcel"],"bay_doors":18}'),
			('DEN', 1, '{"sla":"regional-8x5","scopes":["cold-chain"],"bay_doors":10}');

		INSERT INTO warehouse_bounds (id, min_lat, max_lat, min_lon, max_lon) VALUES
			(1, 37.60, 37.85, -122.55, -122.35),
			(2, 40.65, 40.85, -74.10, -73.90),
			(3, 39.65, 39.85, -105.10, -104.85);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed regions & warehouses: %w", err)
	}

	// Verify BEFORE INSERT trigger guard rejects negative stock via RAISE(ABORT, ...).
	_, negErr := db.ExecContext(ctx, `INSERT INTO inventory (warehouse_id, sku, stock) VALUES (1, 'BAD-NEG-SKU', -5)`)
	triggerRejectedNegative := negErr != nil && strings.Contains(negErr.Error(), "negative stock prohibited")

	// Delete 'BOS' warehouse -> enforced PRAGMA foreign_keys = ON cascades and deletes both BOS inventory SKUs!
	if _, err := db.ExecContext(ctx, `DELETE FROM warehouses WHERE code = 'BOS'`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("delete BOS warehouse with cascade: %w", err)
	}
	var remainingBosSKUs int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inventory WHERE sku LIKE 'BOS-%'`).Scan(&remainingBosSKUs); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify cascade delete: %w", err)
	}
	cascadedDeleted := 2 - remainingBosSKUs

	// 3. Demonstrate ON CONFLICT DO UPDATE + RETURNING upsert on SFO inventory (firing AFTER INSERT & AFTER UPDATE triggers).
	for _, delta := range []int64{50, 25, 30} {
		var updatedStock int64
		err := db.QueryRowContext(ctx, `
			INSERT INTO inventory (warehouse_id, sku, stock)
			VALUES ($1, $2, $3)
			ON CONFLICT (sku) DO UPDATE SET stock = inventory.stock + excluded.stock
			RETURNING stock
		`, 1, "RAWGO-MOD-01", delta).Scan(&updatedStock)
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("inventory upsert: %w", err)
		}
	}

	// Seed hardware catalog documents -> AFTER INSERT trigger populates pure-Go FTS5 index automatically.
	catalogItems := [][3]string{
		{"RAWGO-MOD-01", "Autonomous Robotics Controller", "Supports zero downtime deployments and autonomous conveyor routing across flagship fulfillment hubs."},
		{"RAWGO-COLD-02", "Cryogenic Cold-Chain Sensor", "Monitors sub-zero thermal envelopes with continuous telemetry alerts for regional storage."},
		{"RAWGO-SORT-03", "Legacy Barcode Scanner", "Manual handheld optical scanner for legacy batch receiving stations."},
		{"RAWGO-TELEM-04", "Autonomous Edge Telemetry Gateway", "Deploying autonomous sensor meshes that stream real-time warehouse telemetry over SQLite WAL."},
	}
	for _, item := range catalogItems {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO catalog_docs (sku, title, summary) VALUES (?, ?, ?)`,
			item[0], item[1], item[2],
		); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("seed catalog doc %s: %w", item[0], err)
		}
	}

	// 4. Insert 1,050 orders inside an explicit WAL write transaction while a concurrent ReadOnly
	// snapshot transaction reads the pre-commit snapshot (0 orders) without blocking!
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("begin tx: %w", err)
	}

	notePad := strings.Repeat("fulfillment-manifest-", 4) // 84 bytes per row
	for i := 1; i <= 1050; i++ {
		whID := 1
		if i%3 == 0 {
			whID = 2
		}
		ref := fmt.Sprintf("ORD-%05d", i)
		cust := fmt.Sprintf("customer-%04d", i%120)
		cents := int64((i%25)+1) * 1000
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO orders (warehouse_id, order_ref, customer, amount_cents, notes) VALUES (?, ?, ?, ?, ?)`,
			whID, ref, cust, cents, fmt.Sprintf("%s#%d", notePad, i),
		); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			return nil, fmt.Errorf("insert order %d: %w", i, err)
		}
	}

	// Acquire a concurrent WAL read snapshot WHILE tx is uncommitted on disk!
	roTx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("begin concurrent WAL read snapshot: %w", err)
	}
	var walSnapshotOrders int
	if err := roTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&walSnapshotOrders); err != nil {
		_ = roTx.Rollback()
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("query concurrent WAL snapshot: %w", err)
	}

	// Exercise nested SAVEPOINT rollback & release inside the active write transaction.
	if _, err := tx.ExecContext(ctx, `SAVEPOINT tentative_batch`); err != nil {
		_ = roTx.Rollback()
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("savepoint: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO orders (warehouse_id, order_ref, customer, amount_cents, notes) VALUES (3, 'ORD-TEMP-99999', 'temp', 999, 'discarded')`,
	); err != nil {
		_ = roTx.Rollback()
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("tentative insert: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ROLLBACK TO tentative_batch`); err != nil {
		_ = roTx.Rollback()
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("rollback to savepoint: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `RELEASE tentative_batch`); err != nil {
		_ = roTx.Rollback()
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("release savepoint: %w", err)
	}

	if err := tx.Commit(); err != nil {
		_ = roTx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	// Release the pinned reader snapshot, then run a TRUNCATE checkpoint before closing.
	_ = roTx.Commit()
	var ckptBusy, ckptLog, ckptDone int
	if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&ckptBusy, &ckptLog, &ckptDone); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("wal_checkpoint: %w", err)
	}
	if err := db.Close(); err != nil {
		return nil, fmt.Errorf("close after write: %w", err)
	}

	// 5. Reopen from disk and execute WITH RECURSIVE hierarchy traversal, CTE + Window Functions,
	// FTS5 BM25/highlight/snippet search, and ATTACH DATABASE cross-database archival.
	dbRead, err := sql.Open(sqlite.DriverName, dbPath)
	if err != nil {
		return nil, fmt.Errorf("reopen via sql.Open: %w", err)
	}
	defer dbRead.Close()

	var totalOrders int
	if err := dbRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&totalOrders); err != nil {
		return nil, fmt.Errorf("count orders: %w", err)
	}

	var auditEvents int
	if err := dbRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM inventory_audit`).Scan(&auditEvents); err != nil {
		return nil, fmt.Errorf("count inventory_audit: %w", err)
	}

	var ftsTopSKU, ftsHighlight, ftsSnippet string
	err = dbRead.QueryRowContext(ctx, `
		SELECT
			d.sku,
			highlight(catalog_fts, 1, '<b>', '</b>'),
			snippet(catalog_fts, 2, '<mark>', '</mark>', '...', 8)
		FROM catalog_fts
		JOIN catalog_docs AS d ON d.id = catalog_fts.rowid
		WHERE catalog_fts MATCH 'autonomous AND deploy NOT legacy'
		ORDER BY bm25(catalog_fts, 1.0, 5.0, 1.0) ASC
		LIMIT 1;
	`).Scan(&ftsTopSKU, &ftsHighlight, &ftsSnippet)
	if err != nil {
		return nil, fmt.Errorf("fts5 search query: %w", err)
	}

	// Attach a dedicated archive SQLite3 database on a pinned connection and archive high-value orders
	// (>= 21,000 cents) inside a coordinated multi-database transaction.
	archivePath := filepath.Join(filepath.Dir(dbPath), "fulfillment_archive.sqlite")
	conn, err := dbRead.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire dedicated conn for ATTACH: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS archive`, archivePath); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("attach archive database: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE archive.high_value_orders (
			order_ref TEXT PRIMARY KEY,
			warehouse_code TEXT NOT NULL,
			amount_cents INTEGER NOT NULL
		);
		BEGIN IMMEDIATE;
		INSERT INTO archive.high_value_orders (order_ref, warehouse_code, amount_cents)
		SELECT o.order_ref, fw.code, o.amount_cents
		FROM main.orders AS o
		JOIN main.v_flagship_warehouses AS fw ON fw.id = o.warehouse_id
		WHERE o.amount_cents >= 21000;
		COMMIT;
	`); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("archive high-value orders across databases: %w", err)
	}

	var archivedCount int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM archive.high_value_orders AS a
		JOIN main.v_flagship_warehouses AS fw ON fw.code = a.warehouse_code
	`).Scan(&archivedCount); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("cross-database join count: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DETACH DATABASE archive`); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("detach archive database: %w", err)
	}
	_ = conn.Close()

	var maxDepth int
	var deepestPath string
	err = dbRead.QueryRowContext(ctx, `
		WITH RECURSIVE region_tree(id, code, depth, lineage) AS (
			SELECT id, code, 0, code FROM regions WHERE parent_id IS NULL
			UNION ALL
			SELECT r.id, r.code, rt.depth + 1, rt.lineage || ' -> ' || r.code
			FROM regions AS r
			JOIN region_tree AS rt ON r.parent_id = rt.id
		)
		SELECT depth, lineage FROM region_tree ORDER BY depth DESC, code DESC LIMIT 1;
	`).Scan(&maxDepth, &deepestPath)
	if err != nil {
		return nil, fmt.Errorf("recursive region hierarchy query: %w", err)
	}

	rows, err := dbRead.QueryContext(ctx, `
		WITH warehouse_Rollup AS (
			SELECT
				w.code AS code,
				w.fulfillment_tier AS tier,
				COUNT(o.id) AS order_count,
				COALESCE(SUM(o.amount_cents), 0) AS total_cents,
				COALESCE(AVG(o.amount_cents), 0) AS avg_cents,
				MAX(o.order_ref) AS max_ref
			FROM warehouses AS w
			LEFT JOIN orders AS o ON o.warehouse_id = w.id
			GROUP BY w.id, w.code, w.fulfillment_tier
			HAVING COUNT(o.id) >= 0
		)
		SELECT
			code,
			tier,
			order_count,
			total_cents,
			avg_cents,
			DENSE_RANK() OVER (ORDER BY total_cents DESC) AS drank,
			SUM(total_cents) OVER (ORDER BY total_cents DESC, code ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_cents,
			max_ref
		FROM warehouse_Rollup
		ORDER BY drank ASC, code ASC;
	`)
	if err != nil {
		return nil, fmt.Errorf("warehouse window aggregation query: %w", err)
	}
	defer rows.Close()

	var stats []WarehouseStats
	for rows.Next() {
		var ws WarehouseStats
		if err := rows.Scan(
			&ws.Code,
			&ws.Tier,
			&ws.OrderCount,
			&ws.TotalCents,
			&ws.AvgCents,
			&ws.DenseRank,
			&ws.RunningNetworkCents,
			&ws.MaxOrderRef,
		); err != nil {
			return nil, fmt.Errorf("scan warehouse row: %w", err)
		}
		stats = append(stats, ws)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 5b. Query v0.4.0 2D R-Tree spatial index + WITHOUT ROWID composite PK + ->> operator + correlated json_each & json_tree!
	var spatialHub, policyTier, policyScopes string
	if err := dbRead.QueryRowContext(ctx, `
		SELECT
			w.code,
			p.policy_json ->> '$.sla',
			json_group_array(j.value)
		FROM warehouse_bounds AS b
		JOIN warehouses AS w ON w.id = b.id
		JOIN warehouse_policies AS p ON p.warehouse_code = w.code AND p.policy_rev = 2,
		json_each(p.policy_json, '$.scopes') AS j
		WHERE b.max_lat >= 37.72 AND b.min_lat <= 37.79
		  AND b.max_lon >= -122.45 AND b.min_lon <= -122.40
		GROUP BY w.code, p.policy_json
	`).Scan(&spatialHub, &policyTier, &policyScopes); err != nil {
		return nil, fmt.Errorf("spatial R-Tree + WITHOUT ROWID + json_each query: %w", err)
	}

	var jsonTreeNodes int
	if err := dbRead.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM warehouse_policies AS p, json_tree(p.policy_json) AS jt
		WHERE p.warehouse_code = 'SFO' AND p.policy_rev = 2
	`).Scan(&jsonTreeNodes); err != nil {
		return nil, fmt.Errorf("json_tree query: %w", err)
	}

	// 6. Inspect binary file format v3 header, WAL status, triggers, views, FTS/R-Tree virtual tables, and B-Tree integrity.
	report, err := sqlite.InspectFile(dbPath)
	if err != nil {
		return nil, fmt.Errorf("inspect file: %w", err)
	}
	archReport, err := sqlite.InspectFile(archivePath)
	if err != nil {
		return nil, fmt.Errorf("inspect archive file: %w", err)
	}
	withoutRowIDCount := 0
	for _, tbl := range report.Tables {
		if tbl.WithoutRowID {
			withoutRowIDCount++
		}
	}

	return &ShowcaseSummary{
		EngineVersion:           sqlite.Version,
		JournalMode:             journalMode,
		UserVersion:             report.Header.UserVersion,
		PageSize:                report.Header.PageSize,
		PageCount:               report.PageCount,
		TableInteriorPages:      report.Pages.TableInteriorPages,
		TableLeafPages:          report.Pages.TableLeafPages,
		IndexInteriorPages:      report.Pages.IndexInteriorPages,
		IndexLeafPages:          report.Pages.IndexLeafPages,
		TotalOrders:             totalOrders,
		WALSnapshotOrderCount:   walSnapshotOrders,
		CascadedDeletedSKUs:     cascadedDeleted,
		MaxHierarchyDepth:       maxDepth,
		DeepestRegionPath:       deepestPath,
		WarehouseSummaries:      stats,
		TriggerCount:            len(report.Triggers),
		ViewCount:               len(report.Views),
		VirtualTableCount:       len(report.VirtualTables),
		WithoutRowIDTableCount:  withoutRowIDCount,
		SpatialMatchedHub:       spatialHub,
		PolicyTier:              policyTier,
		PolicyScopeTags:         policyScopes,
		PolicyJSONTreeNodes:     jsonTreeNodes,
		AuditEventCount:         auditEvents,
		TriggerRejectedNegative: triggerRejectedNegative,
		FTSTopSKU:               ftsTopSKU,
		FTSHighlightedTitle:     ftsHighlight,
		FTSSnippet:              ftsSnippet,
		ArchivedHighValueOrders: archivedCount,
		ArchivePath:             archivePath,
		ArchiveIntegrityOK:      archReport.IntegrityOK,
		IntegrityOK:             report.IntegrityOK,
	}, nil
}

func main() {
	tmpDir, err := os.MkdirTemp("", "rawgo-sqlite-showcase-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tempdir error: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "fulfillment.sqlite")
	summary, err := RunShowcase(context.Background(), dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("RawGo SQLite3 %s Showcase (SQLite format 3, %d-byte pages, journal_mode=%s)\n",
		summary.EngineVersion, summary.PageSize, summary.JournalMode)
	fmt.Printf("  UserVersion=%d Pages=%d (Table Interior=%d Leaf=%d | Index Interior=%d Leaf=%d) IntegrityOK=%v\n",
		summary.UserVersion,
		summary.PageCount,
		summary.TableInteriorPages,
		summary.TableLeafPages,
		summary.IndexInteriorPages,
		summary.IndexLeafPages,
		summary.IntegrityOK,
	)
	fmt.Printf("  Catalog Objects: Triggers=%d Views=%d VirtualTables=%d WithoutRowIDTables=%d | Trigger Audit Events=%d (Negative Stock Guard=%v)\n",
		summary.TriggerCount, summary.ViewCount, summary.VirtualTableCount, summary.WithoutRowIDTableCount, summary.AuditEventCount, summary.TriggerRejectedNegative)
	fmt.Printf("  v0.4.0 Spatial R-Tree + WITHOUT ROWID + JSON TVFs: Hub=%s SLA=%s Scopes=%s JSONTreeNodes=%d\n",
		summary.SpatialMatchedHub, summary.PolicyTier, summary.PolicyScopeTags, summary.PolicyJSONTreeNodes)
	fmt.Printf("  FTS5 Top Match: SKU=%s Title=%q Snippet=%q\n",
		summary.FTSTopSKU, summary.FTSHighlightedTitle, summary.FTSSnippet)
	fmt.Printf("  ATTACH Archive: HighValueOrders=%d ArchiveIntegrityOK=%v\n",
		summary.ArchivedHighValueOrders, summary.ArchiveIntegrityOK)
	fmt.Printf("  Persisted Orders=%d (Concurrent Pre-Commit WAL Snapshot Saw=%d) | FK Cascaded SKUs=%d\n",
		summary.TotalOrders, summary.WALSnapshotOrderCount, summary.CascadedDeletedSKUs)
	fmt.Printf("  Recursive Region Lineage (depth=%d): %s\n", summary.MaxHierarchyDepth, summary.DeepestRegionPath)
	for _, ws := range summary.WarehouseSummaries {
		fmt.Printf("  Rank #%d Warehouse %s (%s): orders=%d total_cents=%d running_cents=%d avg_cents=%.1f latest=%v\n",
			ws.DenseRank, ws.Code, ws.Tier, ws.OrderCount, ws.TotalCents, ws.RunningNetworkCents, ws.AvgCents, ws.MaxOrderRef.String)
	}
}
