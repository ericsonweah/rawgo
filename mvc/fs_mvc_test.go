package mvc

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/storage"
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

	// 6. MountWebDAVServer on app.Router ("/dav") + MountWebDAVDisk + PrefixDisk + TieredDisk + ReplicatedDisk
	davSrv, err := app.MountWebDAVServer("/dav", "local")
	if err != nil {
		t.Fatalf("MountWebDAVServer: %v", err)
	}
	mvcServer := httptest.NewServer(app.Router)
	defer mvcServer.Close()

	davBearer, err := app.TokenSigner.Sign("mvc-test-user", 3600*1e9, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	davClient, err := app.MountWebDAVDisk("remote_dav", storage.WebDAVConfig{
		Endpoint:    mvcServer.URL + "/dav",
		BearerToken: davBearer,
	})
	if err != nil {
		t.Fatalf("MountWebDAVDisk: %v", err)
	}
	// Verify PROPFIND and PUT through MVC Router -> WebDAVServer
	if _, err := davClient.Put(ctx, "mvc_dav/readme.txt", []byte("Served over MVC Router WebDAV")); err != nil {
		t.Fatalf("davClient.Put over MVC Router: %v", err)
	}
	lockTok, err := davClient.Lock(ctx, "mvc_dav/readme.txt", "mvc-test-user", 0)
	if err != nil || len(davSrv.ActiveLocks()) != 1 {
		t.Fatalf("davClient.Lock over MVC Router failed: tok=%q err=%v", lockTok, err)
	}
	if err := davClient.Unlock(ctx, "mvc_dav/readme.txt", lockTok); err != nil {
		t.Fatalf("davClient.Unlock over MVC Router failed: %v", err)
	}

	// PrefixDisk, ReadOnlyDisk, TieredDisk, ReplicatedDisk via MVC helpers
	if _, err := app.MountPrefixDisk("tenant_scoped", "remote_dav", "mvc_dav"); err != nil {
		t.Fatalf("MountPrefixDisk: %v", err)
	}
	roDisk, err := app.MountReadOnlyDisk("tenant_ro", "tenant_scoped")
	if err != nil {
		t.Fatalf("MountReadOnlyDisk: %v", err)
	}
	if _, err := roDisk.Put(ctx, "blocked.txt", []byte("no")); !errors.Is(err, storage.ErrReadOnlyDisk) {
		t.Fatalf("expected ErrReadOnlyDisk from MountReadOnlyDisk, got %v", err)
	}
	app.Storage.Mounts().Mount("hot_cache", storage.NewMemoryDisk())
	td, err := app.MountTieredDisk("tiered_dav", "hot_cache", "tenant_scoped", storage.TieredOptions{
		ReadThroughPopulate: true,
		WriteThrough:        true,
	})
	if err != nil {
		t.Fatalf("MountTieredDisk: %v", err)
	}
	readOut, err := td.Get(ctx, "readme.txt")
	if err != nil || string(readOut) != "Served over MVC Router WebDAV" {
		t.Fatalf("TieredDisk read-through over WebDAV failed: %q (%v)", string(readOut), err)
	}

	app.Storage.Mounts().Mount("rep_primary", storage.NewMemoryDisk())
	app.Storage.Mounts().Mount("rep_mirror", storage.NewMemoryDisk())
	if _, err := app.MountReplicatedDisk("replicated_cluster", "rep_primary", []string{"rep_mirror"}, storage.ReplicatedOptions{
		RequireAllReplicasOnWrite: true,
		ReadFallbackToReplicas:    true,
	}); err != nil {
		t.Fatalf("MountReplicatedDisk: %v", err)
	}

	// Reusable MVC operations: storage.put, storage.get, storage.list
	if _, err := app.ExecuteOperation(ctx, "storage.put", map[string]any{
		"disk":    "replicated_cluster",
		"path":    "cluster/state.json",
		"content": `{"ok":true}`,
	}); err != nil {
		t.Fatalf("ExecuteOperation(storage.put): %v", err)
	}
	getRes, err := app.ExecuteOperation(ctx, "storage.get", map[string]any{
		"disk": "replicated_cluster",
		"path": "cluster/state.json",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(storage.get): %v", err)
	}
	if getRes.(map[string]any)["content"] != `{"ok":true}` {
		t.Fatalf("unexpected storage.get result: %+v", getRes)
	}
}
