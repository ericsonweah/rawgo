package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestTransactionalCDCOutboxRollbackAndWatermarkTailing(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cdc_outbox.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	// 1. Aborted transaction must NOT leak CDC outbox entries
	_ = db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.AppendCDCOutboxChange("tx-aborted", "orders.value", "INSERT", "ord-abort", 1, map[string]any{
			"order_id": "ord-abort",
		})
		if err != nil {
			return err
		}
		return errors.New("simulated rollback")
	})

	entries, err := db.ReadCDCOutboxSinceLSN(ctx, 0)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected 0 committed CDC entries after rollback, got %d (err=%v)", len(entries), err)
	}

	// 2. Committed transaction atomically persists CDC outbox entry
	var committedEntry CDCWALEntry
	if err := db.WithTx(ctx, func(tx *Tx) error {
		var err error
		committedEntry, err = tx.AppendCDCOutboxChange("tx-commit-1", "orders.value", "INSERT", "ord-100", 1, map[string]any{
			"order_id":     "ord-100",
			"amount_cents": 19900,
		})
		return err
	}); err != nil {
		t.Fatalf("WithTx commit failed: %v", err)
	}

	entries, err = db.ReadCDCOutboxSinceLSN(ctx, 0)
	if err != nil || len(entries) != 1 || entries[0].Key != "ord-100" {
		t.Fatalf("expected 1 committed CDC entry for ord-100, got %+v (err=%v)", entries, err)
	}

	// 3. Tailing after committedEntry.LSN returns 0 new entries
	entriesAfter, err := db.ReadCDCOutboxSinceLSN(ctx, committedEntry.LSN)
	if err != nil || len(entriesAfter) != 0 {
		t.Fatalf("expected 0 entries after LSN %d, got %d", committedEntry.LSN, len(entriesAfter))
	}
}
