package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"rawgo.local/primitives/store"
)

func TestTransactionsDurabilityWALRecoveryAndRollback(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	ctx := context.Background()
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTable(store.TableSchema{
			Name: "users",
			Columns: []store.ColumnDef{
				{Name: "email", Required: true, Unique: true},
				{Name: "role", Required: true, Default: "member"},
			},
		}); err != nil {
			return err
		}
		_, err := tx.Insert("users", store.Record{
			"id":    "u-1",
			"email": "alice@example.com",
		})
		return err
	})
	if err != nil {
		t.Fatalf("initial tx: %v", err)
	}

	// 1. Verify unique constraint violation causes full transaction rollback
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Insert("users", store.Record{
			"id":    "u-2",
			"email": "bob@example.com",
		}); err != nil {
			return err
		}
		// Duplicate email must fail and roll back u-2 as well!
		_, err := tx.Insert("users", store.Record{
			"id":    "u-3",
			"email": "alice@example.com",
		})
		return err
	})
	if !errors.Is(err, store.ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation, got %v", err)
	}

	// Confirm u-2 was rolled back
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Get("users", "u-2"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("u-2 should have been rolled back, got err=%v", err)
		}
		return nil
	})

	// 2. Simulate crash after WAL sync but before checkpoint, plus truncated WAL tail
	db.SetFaultHook(func(stage string) error {
		if stage == "pre_checkpoint" {
			return errors.New("simulated checkpoint interruption")
		}
		return nil
	})
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		_, err := tx.Insert("users", store.Record{
			"id":    "u-2",
			"email": "bob@example.com",
			"role":  "admin",
		})
		return err
	})
	if err != nil {
		t.Fatalf("wal-committed tx: %v", err)
	}
	_ = db.Close()

	// Append a partial/corrupt trailing line to store.wal to simulate mid-write power loss
	walPath := filepath.Join(dir, "store.wal")
	wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	_, _ = wf.WriteString(`{"tx_id":999,"tables":{"users":`)
	_ = wf.Close()

	// Reopen database and verify WAL replay recovers u-2 and ignores corrupt tail
	db2, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen after crash: %v", err)
	}
	defer db2.Close()

	err = db2.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Get("users", "u-2")
		if err != nil {
			return err
		}
		if rec.String("email") != "bob@example.com" || rec.String("role") != "admin" {
			t.Errorf("recovered record mismatch: %+v", rec)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read recovered u-2: %v", err)
	}
}

func TestMigrationsEvolutionIdempotencyRollbackAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	m1 := store.Migration{
		Version: 1,
		Name:    "create_projects",
		Up: func(tx *store.Tx) error {
			if err := tx.CreateTable(store.TableSchema{
				Name: "projects",
				Columns: []store.ColumnDef{
					{Name: "name", Required: true, Unique: true},
				},
			}); err != nil {
				return err
			}
			_, err := tx.Insert("projects", store.Record{"id": "p-1", "name": "Core Platform"})
			return err
		},
	}
	m2 := store.Migration{
		Version: 2,
		Name:    "add_projects_tier_column",
		Up: func(tx *store.Tx) error {
			return tx.AlterTableAddColumn("projects", store.ColumnDef{
				Name:     "tier",
				Required: true,
				Default:  "tier-1",
			})
		},
	}

	migrator, err := store.NewMigrator(db, m2, m1)
	if err != nil {
		t.Fatalf("NewMigrator: %v", err)
	}
	applied, err := migrator.Up(ctx)
	if err != nil || applied != 2 {
		t.Fatalf("Up(1): applied=%d, err=%v", applied, err)
	}

	// Repeat execution must be a no-op (applied == 0)
	appliedAgain, err := migrator.Up(ctx)
	if err != nil || appliedAgain != 0 {
		t.Fatalf("repeat Up: applied=%d, err=%v", appliedAgain, err)
	}

	// Verify existing row p-1 received default value "tier-1" from migration v2
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Get("projects", "p-1")
		if err != nil {
			t.Fatalf("Get p-1: %v", err)
		}
		if rec.String("tier") != "tier-1" {
			t.Errorf("p-1 tier = %q, want tier-1", rec.String("tier"))
		}
		return nil
	})

	// Failing migration v3 must roll back its partial table changes and not mark v3 applied
	m3Fail := store.Migration{
		Version: 3,
		Name:    "broken_migration",
		Up: func(tx *store.Tx) error {
			if err := tx.CreateTable(store.TableSchema{Name: "temp_table"}); err != nil {
				return err
			}
			return errors.New("simulated step failure")
		},
	}
	migratorFail, _ := store.NewMigrator(db, m1, m2, m3Fail)
	if _, err := migratorFail.Up(ctx); err == nil {
		t.Fatal("expected failing migration v3 to return error")
	}
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		if tx.HasTable("temp_table") {
			t.Error("temp_table should have been rolled back when migration v3 failed")
		}
		return nil
	})

	// Tampered migration history (changing m1 name/checksum) must fail with ErrMigrationIncompatible
	m1Tampered := m1
	m1Tampered.Name = "tampered_name"
	migratorTampered, _ := store.NewMigrator(db, m1Tampered, m2)
	if _, err := migratorTampered.Up(ctx); !errors.Is(err, store.ErrMigrationIncompatible) {
		t.Errorf("expected ErrMigrationIncompatible for tampered migration, got %v", err)
	}
}

func TestSecondaryIndexesReversibleMigrationsAndCompact(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	m1 := store.Migration{
		Version: 1,
		Name:    "create_incidents_with_index",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "incidents",
				Columns: []store.ColumnDef{
					{Name: "code", Required: true, Unique: true},
					{Name: "severity", Required: true, Index: true},
					{Name: "notes", Required: false},
				},
			})
		},
		Down: func(tx *store.Tx) error {
			return tx.DropTable("incidents")
		},
	}
	m2 := store.Migration{
		Version: 2,
		Name:    "create_audit_logs",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "audit_logs",
				Columns: []store.ColumnDef{
					{Name: "action", Required: true, Index: true},
				},
			})
		},
		Down: func(tx *store.Tx) error {
			return tx.DropTable("audit_logs")
		},
	}

	mg, err := store.NewMigrator(db, m1, m2)
	if err != nil {
		t.Fatalf("NewMigrator: %v", err)
	}
	if n, err := mg.Up(ctx); err != nil || n != 2 {
		t.Fatalf("Up: n=%d, err=%v", n, err)
	}

	// Insert rows and verify FindByIndex O(1) lookup across Insert, Update, and Delete
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Insert("incidents", store.Record{"id": "inc-1", "code": "INC-101", "severity": "critical"}); err != nil {
			return err
		}
		if _, err := tx.Insert("incidents", store.Record{"id": "inc-2", "code": "INC-102", "severity": "critical"}); err != nil {
			return err
		}
		if _, err := tx.Insert("incidents", store.Record{"id": "inc-3", "code": "INC-103", "severity": "low"}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert incidents: %v", err)
	}

	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		crit, err := tx.FindByIndex("incidents", "severity", "critical")
		if err != nil || len(crit) != 2 {
			t.Fatalf("FindByIndex(severity=critical): len=%d, err=%v", len(crit), err)
		}
		byCode, err := tx.FindByIndex("incidents", "code", "INC-102")
		if err != nil || len(byCode) != 1 || byCode[0].String("id") != "inc-2" {
			t.Fatalf("FindByIndex(code=INC-102): %+v, err=%v", byCode, err)
		}
		if _, err := tx.FindByIndex("incidents", "notes", "unindexed"); !errors.Is(err, store.ErrSchemaViolation) {
			t.Errorf("expected ErrSchemaViolation on unindexed column lookup, got %v", err)
		}
		return nil
	})

	// Update inc-2 severity -> high and delete inc-1; index must reflect both changes
	_ = db.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Update("incidents", "inc-2", map[string]any{"severity": "high"}); err != nil {
			return err
		}
		return tx.Delete("incidents", "inc-1")
	})

	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		crit, _ := tx.FindByIndex("incidents", "severity", "critical")
		if len(crit) != 0 {
			t.Errorf("expected 0 critical incidents after update+delete, got %d", len(crit))
		}
		high, _ := tx.FindByIndex("incidents", "severity", "high")
		if len(high) != 1 || high[0].String("id") != "inc-2" {
			t.Errorf("expected inc-2 in high index, got %+v", high)
		}
		return nil
	})

	// Test Compact
	if err := db.Compact(ctx); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	// Test Down(1) -> rolls back v2 (audit_logs), keeps v1 (incidents)
	rolledBack, err := mg.Down(ctx, 1)
	if err != nil || rolledBack != 1 {
		t.Fatalf("Down(1): rolledBack=%d, err=%v", rolledBack, err)
	}
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		if tx.HasTable("audit_logs") {
			t.Error("audit_logs should have been dropped by v2 Down migration")
		}
		if !tx.HasTable("incidents") {
			t.Error("incidents should still exist after rolling back only 1 step")
		}
		return nil
	})

	// Re-apply Up() -> should re-run v2 only (applied == 1)
	reapplied, err := mg.Up(ctx)
	if err != nil || reapplied != 1 {
		t.Fatalf("re-apply Up: reapplied=%d, err=%v", reapplied, err)
	}
}

func TestFluentQueryBuilderIndexAccelerationAndPagination(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTable(store.TableSchema{
			Name: "incidents",
			Columns: []store.ColumnDef{
				{Name: "code", Required: true, Unique: true},
				{Name: "severity", Required: true, Index: true},
				{Name: "status", Required: true},
			},
		}); err != nil {
			return err
		}
		rows := []store.Record{
			{"id": "inc-1", "code": "INC-101", "severity": "critical", "status": "open"},
			{"id": "inc-2", "code": "INC-102", "severity": "critical", "status": "open"},
			{"id": "inc-3", "code": "INC-103", "severity": "critical", "status": "resolved"},
			{"id": "inc-4", "code": "INC-104", "severity": "high", "status": "open"},
			{"id": "inc-5", "code": "INC-105", "severity": "Critical", "status": "open"},
			{"id": "inc-6", "code": "INC-106", "severity": "critical", "status": "open"},
		}
		for _, r := range rows {
			if _, err := tx.Insert("incidents", r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed incidents: %v", err)
	}

	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		// Indexed WhereEq("severity", "critical") + unindexed WhereEq("status", "open") + OrderBy("code", true)
		qb := tx.Query("incidents").
			WhereEq("severity", "critical").
			WhereEq("status", "open").
			OrderBy("code", true)

		total, err := qb.Count()
		if err != nil || total != 3 {
			t.Fatalf("Count = %d, err = %v (want 3: inc-6, inc-2, inc-1)", total, err)
		}

		page1, err := qb.Paginate(1, 2)
		if err != nil {
			t.Fatalf("Paginate(1, 2): %v", err)
		}
		if page1.Total != 3 || page1.TotalPages != 2 || !page1.HasNext || page1.HasPrev || len(page1.Items) != 2 {
			t.Fatalf("unexpected page1 metadata: %+v", page1)
		}
		if page1.Items[0].String("code") != "INC-106" || page1.Items[1].String("code") != "INC-102" {
			t.Errorf("page1 items = %+v, want INC-106 then INC-102", page1.Items)
		}

		page2, err := qb.Paginate(2, 2)
		if err != nil {
			t.Fatalf("Paginate(2, 2): %v", err)
		}
		if page2.HasNext || !page2.HasPrev || len(page2.Items) != 1 || page2.Items[0].String("code") != "INC-101" {
			t.Errorf("unexpected page2: %+v", page2)
		}
		return nil
	})
}
