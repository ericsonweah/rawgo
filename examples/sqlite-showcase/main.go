package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rawgo.local/primitives/sqlite"
)

// ShowcaseSummary captures the verified metrics produced by RunShowcase.
type ShowcaseSummary struct {
	EngineVersion         string
	JournalMode           string
	UserVersion           uint32
	PageSize              uint32
	PageCount             uint32
	TableInteriorPages    uint32
	TableLeafPages        uint32
	IndexInteriorPages    uint32
	IndexLeafPages        uint32
	TotalOrders           int
	WALSnapshotOrderCount int
	CascadedDeletedSKUs   int
	MaxHierarchyDepth     int
	DeepestRegionPath     string
	WarehouseSummaries    []WarehouseStats
	IntegrityOK           bool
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

// RunShowcase executes an end-to-end SQLite3 v0.2.0 workflow at dbPath using both database/sql
// ("rawgo-sqlite") and sqlite.InspectFile, demonstrating WAL mode, concurrent snapshot reads,
// ALTER TABLE schema evolution, enforced Foreign Keys with ON DELETE CASCADE, WITH RECURSIVE
// hierarchy traversal, and SQL Window Functions (DENSE_RANK & windowed SUM OVER).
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

		CREATE TABLE orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			warehouse_id INTEGER NOT NULL REFERENCES warehouses(id),
			order_ref TEXT NOT NULL UNIQUE,
			customer TEXT NOT NULL,
			amount_cents INTEGER NOT NULL,
			notes TEXT NOT NULL
		);

		CREATE INDEX idx_orders_warehouse ON orders(warehouse_id);
	`)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	// 1. Evolve warehouses table using ALTER TABLE (ADD COLUMN, RENAME COLUMN, DROP COLUMN).
	if _, err := db.ExecContext(ctx, `
		ALTER TABLE warehouses ADD COLUMN fulfillment_tier TEXT NOT NULL DEFAULT 'regional';
		ALTER TABLE warehouses RENAME COLUMN location_city TO city;
		ALTER TABLE warehouses DROP COLUMN legacy_flag;
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("alter table warehouses: %w", err)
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
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed regions & warehouses: %w", err)
	}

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

	// 3. Demonstrate ON CONFLICT DO UPDATE + RETURNING upsert on SFO inventory.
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

	// 5. Reopen from disk and execute WITH RECURSIVE hierarchy traversal + CTE with DENSE_RANK() & SUM() OVER.
	dbRead, err := sql.Open(sqlite.DriverName, dbPath)
	if err != nil {
		return nil, fmt.Errorf("reopen via sql.Open: %w", err)
	}
	defer dbRead.Close()

	var totalOrders int
	if err := dbRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&totalOrders); err != nil {
		return nil, fmt.Errorf("count orders: %w", err)
	}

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

	// 6. Inspect binary file format v3 header, WAL status, page breakdown, and B-Tree integrity.
	report, err := sqlite.InspectFile(dbPath)
	if err != nil {
		return nil, fmt.Errorf("inspect file: %w", err)
	}

	return &ShowcaseSummary{
		EngineVersion:         sqlite.Version,
		JournalMode:           journalMode,
		UserVersion:           report.Header.UserVersion,
		PageSize:              report.Header.PageSize,
		PageCount:             report.PageCount,
		TableInteriorPages:    report.Pages.TableInteriorPages,
		TableLeafPages:        report.Pages.TableLeafPages,
		IndexInteriorPages:    report.Pages.IndexInteriorPages,
		IndexLeafPages:        report.Pages.IndexLeafPages,
		TotalOrders:           totalOrders,
		WALSnapshotOrderCount: walSnapshotOrders,
		CascadedDeletedSKUs:   cascadedDeleted,
		MaxHierarchyDepth:     maxDepth,
		DeepestRegionPath:     deepestPath,
		WarehouseSummaries:    stats,
		IntegrityOK:           report.IntegrityOK,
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
	fmt.Printf("  Persisted Orders=%d (Concurrent Pre-Commit WAL Snapshot Saw=%d) | FK Cascaded SKUs=%d\n",
		summary.TotalOrders, summary.WALSnapshotOrderCount, summary.CascadedDeletedSKUs)
	fmt.Printf("  Recursive Region Lineage (depth=%d): %s\n", summary.MaxHierarchyDepth, summary.DeepestRegionPath)
	for _, ws := range summary.WarehouseSummaries {
		fmt.Printf("  Rank #%d Warehouse %s (%s): orders=%d total_cents=%d running_cents=%d avg_cents=%.1f latest=%v\n",
			ws.DenseRank, ws.Code, ws.Tier, ws.OrderCount, ws.TotalCents, ws.RunningNetworkCents, ws.AvgCents, ws.MaxOrderRef.String)
	}
}
