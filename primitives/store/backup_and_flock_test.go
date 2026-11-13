package store_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestOpenExclusiveBackupVerifyAndRestore(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbDir := filepath.Join(tmp, "live-db")
	backupPath := filepath.Join(tmp, "backups", "snap-1.bak.json")
	restoreDir := filepath.Join(tmp, "restored-db")

	db, err := store.OpenExclusive(dbDir)
	if err != nil {
		t.Fatalf("OpenExclusive: %v", err)
	}

	// Second concurrent exclusive open must fail with ErrStoreLocked
	if _, err := store.OpenExclusive(dbDir); !errors.Is(err, store.ErrStoreLocked) {
		t.Fatalf("expected ErrStoreLocked on concurrent OpenExclusive, got %v", err)
	}

	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTable(store.TableSchema{
			Name: "tenants",
			Columns: []store.ColumnDef{
				{Name: "slug", Required: true, Unique: true},
			},
		}); err != nil {
			return err
		}
		if _, err := tx.Insert("tenants", store.Record{"id": "t-1", "slug": "alpha", "plan": "pro"}); err != nil {
			return err
		}
		_, err := tx.Insert("tenants", store.Record{"id": "t-2", "slug": "beta", "plan": "starter"})
		return err
	})
	if err != nil {
		t.Fatalf("WithTx seed: %v", err)
	}

	// Online consistent backup while DB is open
	manifest, err := db.Backup(ctx, backupPath)
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if manifest.TableRowCounts["tenants"] != 2 {
		t.Fatalf("expected 2 tenant rows in backup manifest, got %+v", manifest)
	}

	// Simulate post-backup accidental destructive delete on live DB
	if err := db.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete("tenants", "t-1")
	}); err != nil {
		t.Fatalf("Delete t-1: %v", err)
	}
	_ = db.Close()

	// Verify tamper detection on corrupted backup copy
	corruptPath := backupPath + ".corrupt"
	rawBak, _ := os.ReadFile(backupPath)
	_ = os.WriteFile(corruptPath, bytes.Replace(rawBak, []byte(`"alpha"`), []byte(`"tampr"`), 1), 0o600)
	if _, err := store.VerifyBackup(corruptPath); !errors.Is(err, store.ErrCorruptBackup) {
		t.Fatalf("expected ErrCorruptBackup on tampered backup, got %v", err)
	}

	// Restore verified backup into restoreDir and verify integrity + application behavior
	if _, err := store.Restore(ctx, backupPath, restoreDir); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restoredDB, err := store.OpenExclusive(restoreDir)
	if err != nil {
		t.Fatalf("OpenExclusive restoredDB: %v", err)
	}
	defer restoredDB.Close()

	if err := restoredDB.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Get("tenants", "t-1")
		if err != nil {
			return err
		}
		if rec.String("slug") != "alpha" {
			t.Fatalf("unexpected restored record: %+v", rec)
		}
		return nil
	}); err != nil {
		t.Fatalf("verify restored t-1: %v", err)
	}
}
