package store

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

type benchStoreOrder struct {
	ID          string           `db:"id,primary"`
	TenantID    string           `db:"tenant_id,index"`
	Code        string           `db:"code,unique,fillable"`
	Status      string           `db:"status,index,fillable"`
	AmountCents int64            `db:"amount_cents"`
	Note        *string          `db:"note,fillable"`
	GuardedFlag string           `db:"guarded_flag,guarded"`
	Items       []benchStoreItem `db:"has_many,foreign_key=order_id"`
	CreatedAt   time.Time        `db:"created_at,auto_now_add"`
	UpdatedAt   time.Time        `db:"updated_at,auto_now"`
	DeletedAt   *time.Time       `db:"deleted_at,soft_delete"`
}

func (benchStoreOrder) TableName() string { return "bench_orders" }

type benchStoreItem struct {
	ID      string `db:"id,primary"`
	OrderID string `db:"order_id,index"`
	SKU     string `db:"sku,fillable"`
	Qty     int    `db:"qty"`
}

func (benchStoreItem) TableName() string { return "bench_order_items" }

func setupUpgrade6StoreBenchDB(b *testing.B, withItems bool) *DB {
	b.Helper()
	ctx := context.Background()
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })

	if err := AutoMigrate[benchStoreOrder](ctx, db); err != nil {
		b.Fatalf("AutoMigrate benchStoreOrder: %v", err)
	}
	if withItems {
		if err := AutoMigrate[benchStoreItem](ctx, db); err != nil {
			b.Fatalf("AutoMigrate benchStoreItem: %v", err)
		}
	}

	orders := make([]benchStoreOrder, 500)
	var items []benchStoreItem
	if withItems {
		items = make([]benchStoreItem, 0, 500)
	}
	for i := 0; i < 500; i++ {
		id := fmt.Sprintf("ord-%04d", i+1)
		tenant := fmt.Sprintf("tenant-%02d", i%10)
		code := fmt.Sprintf("ORD-%04d", i+1)
		status := "archived"
		if (i/10)%2 == 0 {
			status = "open"
		}
		note := fmt.Sprintf("Order ledger entry #%04d", i+1)
		orders[i] = benchStoreOrder{
			ID:          id,
			TenantID:    tenant,
			Code:        code,
			Status:      status,
			AmountCents: int64((i + 1) * 125),
			Note:        &note,
			GuardedFlag: "standard",
		}
		if withItems {
			items = append(items, benchStoreItem{
				ID:      fmt.Sprintf("item-%04d", i+1),
				OrderID: id,
				SKU:     fmt.Sprintf("SKU-%02d", (i%20)+1),
				Qty:     (i % 5) + 1,
			})
		}
	}

	if _, err := Model[benchStoreOrder](db).CreateMany(ctx, orders); err != nil {
		b.Fatalf("CreateMany orders: %v", err)
	}
	if withItems {
		if _, err := Model[benchStoreItem](db).CreateMany(ctx, items); err != nil {
			b.Fatalf("CreateMany items: %v", err)
		}
	}
	return db
}

// BenchmarkStoreLowLevelReadTxPage20 measures the lower-level store.DB WithReadTx +
// QueryBuilder indexed lookup, sort, and 20-row column projection (zero ORM struct reflection).
func BenchmarkStoreLowLevelReadTxPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, false)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var rows []Record
		err := db.WithReadTx(ctx, func(tx *Tx) error {
			var qErr error
			rows, qErr = tx.Query("bench_orders").
				WhereEq("tenant_id", "tenant-03").
				WhereEq("status", "open").
				Where(func(r Record) bool { return r.String("deleted_at") == "" }).
				Select("id", "tenant_id", "code", "amount_cents").
				OrderBy("code", false).
				Limit(20).
				All()
			return qErr
		})
		if err != nil {
			b.Fatal(err)
		}
		if len(rows) != 20 {
			b.Fatalf("expected 20 rows, got %d", len(rows))
		}
	}
}

// BenchmarkStoreSQLPreparedPage20 measures database/sql prepared QueryContext + Scan
// over store.DB.OpenSQL() on the matched 500-row dataset and 20-row page projection.
func BenchmarkStoreSQLPreparedPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, false)
	sqlDB := db.OpenSQL()
	defer sqlDB.Close()

	stmt, err := sqlDB.PrepareContext(ctx,
		`SELECT id, tenant_id, code, amount_cents FROM bench_orders WHERE tenant_id = ? AND status = ? AND deleted_at IS NULL ORDER BY code ASC LIMIT 20`,
	)
	if err != nil {
		b.Fatal(err)
	}
	defer stmt.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := stmt.QueryContext(ctx, "tenant-03", "open")
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for rows.Next() {
			var id, tenant, code string
			var amount int64
			if err := rows.Scan(&id, &tenant, &code, &amount); err != nil {
				_ = rows.Close()
				b.Fatal(err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			b.Fatal(err)
		}
		_ = rows.Close()
		if count != 20 {
			b.Fatalf("expected 20 rows, got %d", count)
		}
	}
}

// BenchmarkStoreORMModelQueryPage20 measures typed ModelQuery[T] copy-on-write filtering,
// partial Select projection, and struct hydration on the matched 500-row dataset.
func BenchmarkStoreORMModelQueryPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, false)
	base := Model[benchStoreOrder](db).
		WhereEq("tenant_id", "tenant-03").
		WhereEq("status", "open")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := base.
			Select("id", "tenant_id", "code", "amount_cents").
			OrderBy("code", false).
			Limit(20).
			Get(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(got) != 20 {
			b.Fatalf("expected 20 typed models, got %d", len(got))
		}
	}
}

// BenchmarkStoreORMModelQueryWithPreloadPage20 measures typed ModelQuery[T] + batched
// has_many eager preloading (.With("Items")) across the 20-row page.
func BenchmarkStoreORMModelQueryWithPreloadPage20(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, true)
	base := Model[benchStoreOrder](db).
		WhereEq("tenant_id", "tenant-03").
		WhereEq("status", "open")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := base.
			With("Items").
			OrderBy("code", false).
			Limit(20).
			Get(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(got) != 20 || len(got[0].Items) != 1 {
			b.Fatalf("expected 20 models with preloaded Items, got len=%d items0=%d", len(got), len(got[0].Items))
		}
	}
}

// BenchmarkStoreChangesetValidationOnly isolates pure Go Changeset mass-assignment
// validation (Omit + FromMap + Set + SetNull) completely separated from storage I/O.
func BenchmarkStoreChangesetValidationOnly(b *testing.B) {
	input := map[string]any{
		"status":       "open",
		"note":         "Validated via typed changeset",
		"guarded_flag": "ignored_untrusted_override",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		patch := NewPatch[benchStoreOrder]().
			Omit("guarded_flag").
			FromMap(input).
			Set("amount_cents", int64(25000+i)).
			SetNull("note")
		if err := patch.Err(); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStoreStagedTxLowLevelVsORM separates in-memory storage update cost from
// ORM Changeset ApplyPatch mapping cost inside a single staged transaction (zero disk fsync).
func BenchmarkStoreStagedTxLowLevelUpdate(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, false)

	errSentinel := errors.New("rollback-bench-tx")
	_ = db.WithTx(ctx, func(tx *Tx) error {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := tx.Update("bench_orders", "ord-0004", map[string]any{
				"amount_cents": int64(50000 + i),
				"note":         "low-level update",
			}); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		return errSentinel
	})
}

// BenchmarkStoreStagedTxORMChangesetPatch measures ORM Changeset validation + ApplyPatch +
// AfterCommit staging inside an uncommitted transaction (zero disk fsync), cleanly isolating
// Go ORM mapping + hook staging cost from WAL/checkpoint disk I/O.
func BenchmarkStoreStagedTxORMChangesetPatch(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, false)

	var observerCalls atomic.Int64
	ObserveAfterCommitFunc[benchStoreOrder](db, func(_ context.Context, _ string, _ *benchStoreOrder, _ *DirtyChanges) {
		observerCalls.Add(1)
	})

	input := map[string]any{
		"status":       "open",
		"guarded_flag": "blocked_unless_omitted",
	}
	errSentinel := errors.New("rollback-bench-tx")
	_ = db.WithTx(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			patch := NewPatch[benchStoreOrder]().
				Omit("guarded_flag").
				FromMap(input).
				Set("amount_cents", int64(50000+i))
			if _, err := Model[benchStoreOrder](db).ApplyPatch(txCtx, "ord-0004", patch); err != nil {
				b.Fatal(err)
			}
			// Reset staged hook slice periodically so uncommitted loop measures constant per-op cost.
			if len(tx.afterCommit) > 64 {
				tx.afterCommit = tx.afterCommit[:0]
			}
		}
		b.StopTimer()
		return errSentinel
	})
	if observerCalls.Load() != 0 {
		b.Fatalf("AfterCommit observer must not fire on rolled-back benchmark tx, got %d", observerCalls.Load())
	}
}

// BenchmarkStoreDurableCommitWithAfterCommit measures full durable WAL + checkpoint commit
// combined with Changeset ApplyPatch and post-commit AfterCommitObserver execution.
func BenchmarkStoreDurableCommitWithAfterCommit(b *testing.B) {
	ctx := context.Background()
	db := setupUpgrade6StoreBenchDB(b, false)

	var committedUpdates atomic.Int64
	ObserveAfterCommitFunc[benchStoreOrder](db, func(_ context.Context, stage string, _ *benchStoreOrder, _ *DirtyChanges) {
		if stage == "updated" {
			committedUpdates.Add(1)
		}
	})

	input := map[string]any{
		"status": "open",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		patch := NewPatch[benchStoreOrder]().
			FromMap(input).
			Set("amount_cents", int64(60000+i))
		if _, err := Model[benchStoreOrder](db).ApplyPatch(ctx, "ord-0004", patch); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if committedUpdates.Load() != int64(b.N) {
		b.Fatalf("expected %d AfterCommit invocations, got %d", b.N, committedUpdates.Load())
	}
}
