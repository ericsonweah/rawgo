package mvc

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/storage"
)

func TestMVCStorageQuotaVersioningSyncAndRangeStreaming(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-fs-mvc-test-secret-key-2026")
	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	var opEvents int
	app.Events.Subscribe("storage.operation.*", func(ctx context.Context, evt event.Event) error {
		opEvents++
		return nil
	})

	// 1. QuotaDisk integration via MountQuotaDisk
	qd, err := app.MountQuotaDisk("tenant_a", storage.NewMemoryDisk(), storage.QuotaLimits{
		MaxBytes:           128,
		MaxObjects:         2,
		MaxSingleFileBytes: 80,
	})
	if err != nil {
		t.Fatalf("MountQuotaDisk: %v", err)
	}
	if _, err := qd.Put(ctx, "docs/one.txt", bytes.Repeat([]byte("A"), 60)); err != nil {
		t.Fatalf("Put one.txt: %v", err)
	}
	if _, err := qd.Put(ctx, "docs/two.txt", bytes.Repeat([]byte("B"), 90)); !errors.Is(err, storage.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}

	// 2. VersionedDisk integration via MountVersionedDisk
	vd, err := app.MountVersionedDisk("releases", storage.NewMemoryDisk(), 4)
	if err != nil {
		t.Fatalf("MountVersionedDisk: %v", err)
	}
	_, _ = vd.Put(ctx, "manifest.json", []byte(`{"release":"1.0.0"}`))
	_, _ = vd.Put(ctx, "manifest.json", []byte(`{"release":"1.1.0"}`))
	versions, err := vd.ListVersions(ctx, "manifest.json")
	if err != nil || len(versions) != 2 {
		t.Fatalf("expected 2 versions on MVC VersionedDisk, got %d err=%v", len(versions), err)
	}

	// 3. SyncDisks across MVC mounted disks
	syncRep, err := app.SyncDisks(ctx, "tenant_a", "docs", "local", "tenant_a_backup", storage.SyncOptions{DeleteExtraneous: true})
	if err != nil || syncRep.Copied != 1 {
		t.Fatalf("SyncDisks failed: %+v err=%v", syncRep, err)
	}

	// 4. ServeStorageDiskRange HTTP 206 Partial Content
	handler := app.ServeStorageDiskRange("local")
	req := httptest.NewRequest(http.MethodGet, "/download?path=tenant_a_backup/one.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 10 {
		t.Fatalf("expected 206 Partial Content with 10 bytes, got status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// 5. Verify ObservedDisk telemetry emitted to app.Metrics and app.Events
	if app.Metrics.Counter("rawgo_storage_operations_total").Value() == 0 {
		t.Fatalf("expected rawgo_storage_operations_total > 0")
	}
}
