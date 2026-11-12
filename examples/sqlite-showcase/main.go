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
	UserVersion        uint32
	PageSize           uint32
	PageCount          uint32
	TableInteriorPages uint32
	TableLeafPages     uint32
	IndexInteriorPages uint32
	IndexLeafPages     uint32
	TotalOrders        int
	WarehouseSummaries []WarehouseStats
	IntegrityOK        bool
}

// WarehouseStats holds aggregated fulfillment statistics per warehouse.
type WarehouseStats struct {
	Code        string
	OrderCount  int64
	TotalCents  int64
	AvgCents    float64
	MaxOrderRef sql.NullString
}

// RunShowcase executes an end-to-end SQLite3 workflow at dbPath using both database/sql
// ("rawgo-sqlite") and sqlite.InspectFile, demonstrating multi-page B-Tree durability,
// transactions, savepoints, upserts with RETURNING, joins, and aggregations.
func RunShowcase(ctx context.Context, dbPath string) (*ShowcaseSummary, error) {
	db, err := sqlite.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	_, err = db.ExecContext(ctx, `
		PRAGMA foreign_keys = ON;
		PRAGMA user_version = 2026;

		CREATE TABLE warehouses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			city TEXT NOT NULL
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

	// 1. Seed warehouses (including 'DEN' with 0 orders to demonstrate LEFT JOIN).
	if _, err := db.ExecContext(ctx, `
		INSERT INTO warehouses (code, city) VALUES
			('SFO', 'San Francisco'),
			('NYC', 'New York'),
			('DEN', 'Denver');
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed warehouses: %w", err)
	}

	// 2. Demonstrate ON CONFLICT DO UPDATE + RETURNING upsert on inventory.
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

	// 3. Insert 1,050 orders inside an explicit database/sql transaction with nested SAVEPOINT
	// rollback & release, forcing multi-page Table + Index B-Tree splits on disk.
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

	// Create a savepoint, stage tentative orders, then roll back to the savepoint.
	if _, err := tx.ExecContext(ctx, `SAVEPOINT tentative_batch`); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("savepoint: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO orders (warehouse_id, order_ref, customer, amount_cents, notes) VALUES (3, 'ORD-TEMP-99999', 'temp', 999, 'discarded')`,
	); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("tentative insert: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ROLLBACK TO tentative_batch`); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("rollback to savepoint: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `RELEASE tentative_batch`); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		return nil, fmt.Errorf("release savepoint: %w", err)
	}

	if err := tx.Commit(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	if err := db.Close(); err != nil {
		return nil, fmt.Errorf("close after write: %w", err)
	}

	// 4. Reopen from disk to prove multi-page B-Tree durability and run LEFT JOIN + GROUP BY + HAVING.
	dbRead, err := sql.Open(sqlite.DriverName, dbPath)
	if err != nil {
		return nil, fmt.Errorf("reopen via sql.Open: %w", err)
	}
	defer dbRead.Close()

	var totalOrders int
	if err := dbRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&totalOrders); err != nil {
		return nil, fmt.Errorf("count orders: %w", err)
	}

	rows, err := dbRead.QueryContext(ctx, `
		SELECT
			w.code,
			COUNT(o.id) AS order_count,
			COALESCE(SUM(o.amount_cents), 0) AS total_cents,
			COALESCE(AVG(o.amount_cents), 0) AS avg_cents,
			MAX(o.order_ref) AS max_ref
		FROM warehouses AS w
		LEFT JOIN orders AS o ON o.warehouse_id = w.id
		GROUP BY w.id, w.code
		HAVING COUNT(o.id) >= 0
		ORDER BY order_count DESC, w.code ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("warehouse aggregation query: %w", err)
	}
	defer rows.Close()

	var stats []WarehouseStats
	for rows.Next() {
		var ws WarehouseStats
		if err := rows.Scan(&ws.Code, &ws.OrderCount, &ws.TotalCents, &ws.AvgCents, &ws.MaxOrderRef); err != nil {
			return nil, fmt.Errorf("scan warehouse row: %w", err)
		}
		stats = append(stats, ws)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 5. Inspect binary file format v3 header, page breakdown, and B-Tree integrity.
	report, err := sqlite.InspectFile(dbPath)
	if err != nil {
		return nil, fmt.Errorf("inspect file: %w", err)
	}

	return &ShowcaseSummary{
		UserVersion:        report.Header.UserVersion,
		PageSize:           report.Header.PageSize,
		PageCount:          report.PageCount,
		TableInteriorPages: report.Pages.TableInteriorPages,
		TableLeafPages:     report.Pages.TableLeafPages,
		IndexInteriorPages: report.Pages.IndexInteriorPages,
		IndexLeafPages:     report.Pages.IndexLeafPages,
		TotalOrders:        totalOrders,
		WarehouseSummaries: stats,
		IntegrityOK:        report.IntegrityOK,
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

	fmt.Printf("RawGo SQLite3 Showcase (SQLite format 3, %d-byte pages)\n", summary.PageSize)
	fmt.Printf("  UserVersion=%d Pages=%d (Table Interior=%d Leaf=%d | Index Interior=%d Leaf=%d) IntegrityOK=%v\n",
		summary.UserVersion,
		summary.PageCount,
		summary.TableInteriorPages,
		summary.TableLeafPages,
		summary.IndexInteriorPages,
		summary.IndexLeafPages,
		summary.IntegrityOK,
	)
	fmt.Printf("  Persisted Orders=%d\n", summary.TotalOrders)
	for _, ws := range summary.WarehouseSummaries {
		fmt.Printf("  Warehouse %s: orders=%d total_cents=%d avg_cents=%.1f latest=%v\n",
			ws.Code, ws.OrderCount, ws.TotalCents, ws.AvgCents, ws.MaxOrderRef.String)
	}
}
