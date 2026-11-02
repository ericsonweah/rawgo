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
