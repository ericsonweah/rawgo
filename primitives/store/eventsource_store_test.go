package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreEventSourcePersistenceWithMultiTenantRLS(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "es.db"))
	if err != nil {
		t.Fatalf("Open store failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctxA := WithTenant(context.Background(), "tenant-alpha")
	ctxB := WithTenant(context.Background(), "tenant-beta")

	if err := db.SaveEventSourceEvent(ctxA, EventSourceEventRecord{
		StreamID:      "order-100",
		Version:       1,
		GlobalSeq:     1,
		EventType:     "OrderCreated",
		SchemaVersion: 1,
		Payload:       map[string]any{"total": 250.0},
	}); err != nil {
		t.Fatalf("SaveEventSourceEvent failed: %v", err)
	}

	evsA, err := db.ListEventSourceEvents(ctxA, "order-100")
	if err != nil || len(evsA) != 1 {
		t.Fatalf("expected 1 event for tenant-alpha, got %d (err=%v)", len(evsA), err)
	}
	evsB, err := db.ListEventSourceEvents(ctxB, "order-100")
	if err != nil || len(evsB) != 0 {
		t.Fatalf("expected 0 events for tenant-beta due to RLS, got %d (err=%v)", len(evsB), err)
	}
}
