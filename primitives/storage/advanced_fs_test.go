package storage

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalDiskSymlinkPolicyAndContainment(t *testing.T) {
	ctx := context.Background()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("top-secret-host-file"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}

	rootDir := t.TempDir()
	ld, err := NewLocalDisk(rootDir)
	if err != nil {
		t.Fatalf("NewLocalDisk: %v", err)
	}
	if _, err := ld.Put(ctx, "safe/inside.txt", []byte("inside-content")); err != nil {
		t.Fatalf("Put inside: %v", err)
	}

	// Create a symlink inside rootDir pointing outside rootDir
	escapeLink := filepath.Join(rootDir, "escape.txt")
	if err := os.Symlink(outsideSecret, escapeLink); err != nil {
		t.Skipf("os.Symlink not supported in this environment: %v", err)
	}
	// Create a symlink inside rootDir pointing to another file inside rootDir
	containedLink := filepath.Join(rootDir, "contained.txt")
	if err := os.Symlink(filepath.Join(rootDir, "safe", "inside.txt"), containedLink); err != nil {
		t.Fatalf("os.Symlink contained: %v", err)
	}

	// Default policy is SymlinkDeny: both symlinks must be rejected with ErrSymlinkEscape / ErrPathTraversal
	if _, err := ld.Get(ctx, "escape.txt"); !errors.Is(err, ErrSymlinkEscape) || !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("expected ErrSymlinkEscape under SymlinkDeny for escape.txt, got %v", err)
	}
	if _, err := ld.Get(ctx, "contained.txt"); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape under SymlinkDeny for contained.txt, got %v", err)
	}

	// Switch to SymlinkAllowContained: contained symlink works, escaping symlink is still rejected!
	ld.SetSymlinkPolicy(SymlinkAllowContained)
	if _, err := ld.Get(ctx, "escape.txt"); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape under SymlinkAllowContained for escape.txt, got %v", err)
	}
	got, err := ld.Get(ctx, "contained.txt")
	if err != nil || string(got) != "inside-content" {
		t.Fatalf("expected contained symlink read to succeed under SymlinkAllowContained, got %q err=%v", string(got), err)
	}
}

func TestExtendedFilesystemOperations(t *testing.T) {
	ctx := context.Background()
	ld, err := NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDisk: %v", err)
	}
	md := NewMemoryDisk()

	// 1. Append on LocalDisk and MemoryDisk
	if _, err := Append(ctx, ld, "logs/app.log", []byte("line-1\n")); err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	infoL, err := Append(ctx, ld, "logs/app.log", []byte("line-2\n"))
	if err != nil {
		t.Fatalf("Append 2: %v", err)
	}
	if infoL.Size != 14 {
		t.Fatalf("expected size 14 after append, got %d", infoL.Size)
	}
	if _, err := Append(ctx, md, "logs/app.log", []byte("line-1\nline-2\n")); err != nil {
		t.Fatalf("Append MemoryDisk: %v", err)
	}

	// 2. Equal across LocalDisk and MemoryDisk
	eq, err := Equal(ctx, ld, "logs/app.log", md, "logs/app.log")
	if err != nil || !eq {
		t.Fatalf("expected Equal=true across LocalDisk and MemoryDisk, got %v err=%v", eq, err)
	}

	// 3. ReadLines streaming reader
	var lines []string
	if err := ReadLines(ctx, ld, "logs/app.log", func(lineNum int, line string) error {
		lines = append(lines, line)
		return nil
	}); err != nil {
		t.Fatalf("ReadLines: %v", err)
	}
	if len(lines) != 2 || lines[0] != "line-1" || lines[1] != "line-2" {
		t.Fatalf("unexpected lines: %+v", lines)
	}

	// 4. Touch, Chmod, Chtimes & CleanupStaleTempFiles on LocalDisk
	fixedTime := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	touched, err := Touch(ctx, ld, "markers/ready.flag", fixedTime)
	if err != nil || touched.Size != 0 {
		t.Fatalf("Touch failed: %+v err=%v", touched, err)
	}
	if err := ld.Chmod(ctx, "markers/ready.flag", 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	vis, err := ld.GetVisibility(ctx, "markers/ready.flag")
	if err != nil || vis != VisibilityPublic {
		t.Fatalf("expected public visibility after 0644 chmod, got %q err=%v", vis, err)
	}
	if err := ld.Chtimes(ctx, "markers/ready.flag", fixedTime, fixedTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	// Create an abandoned .tmp. file and clean it up
	staleTmp := filepath.Join(ld.RootDir(), "abandoned.tmp.123456")
	if err := os.WriteFile(staleTmp, []byte("orphan"), 0o600); err != nil {
		t.Fatalf("WriteFile stale tmp: %v", err)
	}
	removed, err := ld.CleanupStaleTempFiles(0)
	if err != nil || removed != 1 {
		t.Fatalf("expected 1 stale temp file removed, got %d err=%v", removed, err)
	}

	// 5. TempFile with deterministic cleanup
	tmpVPath, cleanup, tmpInfo, err := TempFile(ctx, md, "scratch", "export.csv", []byte("id,name\n1,Alice\n"))
	if err != nil || tmpInfo.Size == 0 || !md.Exists(ctx, tmpVPath) {
		t.Fatalf("TempFile failed: path=%q err=%v", tmpVPath, err)
	}
	if err := cleanup(); err != nil || md.Exists(ctx, tmpVPath) {
		t.Fatalf("TempFile cleanup failed: exists=%v err=%v", md.Exists(ctx, tmpVPath), err)
	}
}

func TestWalkFilteredGlobAndCursorPagination(t *testing.T) {
	ctx := context.Background()
	md := NewMemoryDisk()

	files := map[string][]byte{
		"docs/a.md":       []byte("# Alpha"),
		"docs/b.md":       []byte("# Beta document with more bytes"),
		"docs/c.txt":      []byte("plain text note"),
		"docs/sub/d.md":   []byte("# Delta sub-doc"),
		"images/logo.png": []byte("\x89PNG\r\n\x1a\n0123456789"),
	}
	for k, v := range files {
		if _, err := md.Put(ctx, k, v); err != nil {
			t.Fatalf("Put %s: %v", k, err)
		}
	}

	// Glob for *.md under docs
	mdFiles, err := Glob(ctx, md, "docs", "*.md")
	if err != nil || len(mdFiles) != 3 {
		t.Fatalf("expected 3 .md files via Glob, got %d err=%v", len(mdFiles), err)
	}

	// WalkFiltered by extension and MinSize
	var filtered []string
	err = WalkFiltered(ctx, md, "docs", WalkFilter{
		Extensions: []string{".md"},
		MinSize:    10,
		Recursive:  true,
	}, func(info ObjectInfo) error {
		filtered = append(filtered, info.Path)
		return nil
	})
	if err != nil || len(filtered) != 2 {
		t.Fatalf("expected 2 filtered .md files with size >= 10, got %v err=%v", filtered, err)
	}

	// Cursor Pagination over all 5 objects with page size 2
	page1, err := ListPaginated(ctx, md, ListPageOptions{Recursive: true, Limit: 2})
	if err != nil || len(page1.Items) != 2 || !page1.HasMore || page1.TotalCount != 5 {
		t.Fatalf("unexpected page1: %+v err=%v", page1, err)
	}
	page2, err := ListPaginated(ctx, md, ListPageOptions{Recursive: true, Limit: 2, Cursor: page1.NextCursor})
	if err != nil || len(page2.Items) != 2 || !page2.HasMore {
		t.Fatalf("unexpected page2: %+v err=%v", page2, err)
	}
	page3, err := ListPaginated(ctx, md, ListPageOptions{Recursive: true, Limit: 2, Cursor: page2.NextCursor})
	if err != nil || len(page3.Items) != 1 || page3.HasMore {
		t.Fatalf("unexpected page3: %+v err=%v", page3, err)
	}

	// DeleteByPrefix
	deleted, err := DeleteByPrefix(ctx, md, "docs/sub")
	if err != nil || deleted != 1 || md.Exists(ctx, "docs/sub/d.md") {
		t.Fatalf("DeleteByPrefix failed: deleted=%d err=%v", deleted, err)
	}
}

func TestSyncDiskIncrementalSynchronization(t *testing.T) {
	ctx := context.Background()
	src := NewMemoryDisk()
	dst, err := NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDisk: %v", err)
	}

	_, _ = src.Put(ctx, "assets/app.js", []byte("console.log('v1');"))
	_, _ = src.Put(ctx, "assets/style.css", []byte("body { margin: 0; }"))
	_, _ = dst.Put(ctx, "mirror/obsolete.txt", []byte("old file"))

	// First sync without deleting extraneous files
	rep1, err := SyncDisk(ctx, src, "assets", dst, "mirror", SyncOptions{DeleteExtraneous: false})
	if err != nil {
		t.Fatalf("SyncDisk 1: %v", err)
	}
	if rep1.Copied != 2 || rep1.Updated != 0 || rep1.Deleted != 0 {
		t.Fatalf("unexpected SyncReport 1: %+v", rep1)
	}

	// Update 1 file in src and run SyncDisk with DeleteExtraneous: true
	_, _ = src.Put(ctx, "assets/app.js", []byte("console.log('v2-updated');"))
	rep2, err := SyncDisk(ctx, src, "assets", dst, "mirror", SyncOptions{DeleteExtraneous: true})
	if err != nil {
		t.Fatalf("SyncDisk 2: %v", err)
	}
	if rep2.Copied != 0 || rep2.Updated != 1 || rep2.Skipped != 1 || rep2.Deleted != 1 {
		t.Fatalf("unexpected SyncReport 2: %+v", rep2)
	}
	if dst.Exists(ctx, "mirror/obsolete.txt") {
		t.Fatalf("expected mirror/obsolete.txt to be deleted")
	}
}

func TestQuotaDiskEnforcementAndAccounting(t *testing.T) {
	ctx := context.Background()
	qd, err := NewQuotaDisk(NewMemoryDisk(), QuotaLimits{
		MaxBytes:           100,
		MaxObjects:         2,
		MaxSingleFileBytes: 60,
	})
	if err != nil {
		t.Fatalf("NewQuotaDisk: %v", err)
	}

	// 1. Single-file limit exceeded
	if _, err := qd.Put(ctx, "too-big.bin", bytes.Repeat([]byte("A"), 61)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for single file > 60B, got %v", err)
	}

	// 2. Write two 45-byte files (90B total <= 100B, 2 objects <= 2)
	if _, err := qd.Put(ctx, "one.bin", bytes.Repeat([]byte("1"), 45)); err != nil {
		t.Fatalf("Put one.bin: %v", err)
	}
	if _, err := qd.Put(ctx, "two.bin", bytes.Repeat([]byte("2"), 45)); err != nil {
		t.Fatalf("Put two.bin: %v", err)
	}

	// 3. Third file rejected by MaxObjects=2
	if _, err := qd.Put(ctx, "three.bin", []byte("tiny")); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for 3rd object, got %v", err)
	}

	// 4. Overwriting two.bin with 60 bytes rejected because 45 + 60 = 105 > MaxBytes(100)
	if _, err := qd.Put(ctx, "two.bin", bytes.Repeat([]byte("2"), 60)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for total bytes > 100, got %v", err)
	}

	usage, err := qd.Usage(ctx)
	if err != nil || usage.UsedBytes != 90 || usage.ObjectCount != 2 {
		t.Fatalf("unexpected usage: %+v err=%v", usage, err)
	}
}

func TestVersionedDiskHistoryRestoreAndPrune(t *testing.T) {
	ctx := context.Background()
	vd, err := NewVersionedDisk(NewMemoryDisk(), 5)
	if err != nil {
		t.Fatalf("NewVersionedDisk: %v", err)
	}

	_, _ = vd.Put(ctx, "config/settings.json", []byte(`{"version":1}`))
	_, _ = vd.Put(ctx, "config/settings.json", []byte(`{"version":2}`))
	_, _ = vd.Put(ctx, "config/settings.json", []byte(`{"version":3}`))

	versions, err := vd.ListVersions(ctx, "config/settings.json")
	if err != nil || len(versions) != 3 {
		t.Fatalf("expected 3 versions, got %d err=%v", len(versions), err)
	}
	if versions[0].IsLatest || !versions[2].IsLatest {
		t.Fatalf("unexpected IsLatest flags: %+v", versions)
	}

	// Restore version 1
	if _, err := vd.RestoreVersion(ctx, "config/settings.json", versions[0].VersionID); err != nil {
		t.Fatalf("RestoreVersion: %v", err)
	}
	current, err := vd.Get(ctx, "config/settings.json")
	if err != nil || string(current) != `{"version":1}` {
		t.Fatalf("expected restored payload, got %q err=%v", string(current), err)
	}

	// Prune to keep last 2 versions
	pruned, err := vd.PruneVersions(ctx, "config/settings.json", 2)
	if err != nil || pruned != 2 {
		t.Fatalf("expected 2 versions pruned, got %d err=%v", pruned, err)
	}
}

func TestLifecyclePolicyAndAbandonedMultipartCleanup(t *testing.T) {
	ctx := context.Background()
	md := NewMemoryDisk()
	now := time.Now().UTC()

	_, _ = md.Put(ctx, "logs/old.log", bytes.Repeat([]byte("A"), 50))
	_, _ = Touch(ctx, md, "logs/old.log", now.Add(-48*time.Hour))

	_, _ = md.Put(ctx, "logs/mid.log", bytes.Repeat([]byte("B"), 50))
	_, _ = Touch(ctx, md, "logs/mid.log", now.Add(-2*time.Hour))

	_, _ = md.Put(ctx, "logs/new.log", bytes.Repeat([]byte("C"), 50))
	_, _ = Touch(ctx, md, "logs/new.log", now.Add(-10*time.Minute))

	report, err := ApplyLifecyclePolicy(ctx, md, LifecyclePolicy{
		Prefix:        "logs",
		MaxAge:        24 * time.Hour,
		MaxTotalBytes: 60,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("ApplyLifecyclePolicy: %v", err)
	}
	// old.log expired by MaxAge (24h), mid.log evicted by MaxTotalBytes (60B), leaving only new.log (50B)
	if len(report.DeletedPaths) != 2 || report.ReclaimedBytes != 100 || !md.Exists(ctx, "logs/new.log") {
		t.Fatalf("unexpected lifecycle report: %+v", report)
	}

	// Verify abandoned multipart cleanup on Storage
	store, err := New(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New Storage: %v", err)
	}
	sess, err := store.InitiateMultipartUpload(ctx, "user_1", "movie.txt", "text/plain", nil)
	if err != nil {
		t.Fatalf("InitiateMultipartUpload: %v", err)
	}
	if _, err := store.UploadPart(ctx, sess.UploadID, 1, strings.NewReader("part-1-bytes")); err != nil {
		t.Fatalf("UploadPart: %v", err)
	}
	cleaned, err := store.CleanupAbandonedMultipart(0)
	if err != nil || cleaned != 1 {
		t.Fatalf("expected 1 abandoned multipart upload cleaned, got %d err=%v", cleaned, err)
	}
}

func TestProgressStreamingObservabilityAndHealth(t *testing.T) {
	ctx := context.Background()
	var events []OperationEvent
	od, err := NewObservedDisk(NewMemoryDisk(), "primary", func(ev OperationEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("NewObservedDisk: %v", err)
	}

	payload := bytes.Repeat([]byte("rawgo-stream-"), 1000)
	var lastPct float64
	pr := NewProgressReader(bytes.NewReader(payload), int64(len(payload)), func(tp TransferProgress) {
		lastPct = tp.Percent
	})
	if _, err := od.PutStream(ctx, "uploads/data.bin", pr); err != nil {
		t.Fatalf("PutStream with ProgressReader: %v", err)
	}
	if lastPct != 100.0 {
		t.Fatalf("expected final progress 100%%, got %.2f%%", lastPct)
	}
	if _, err := od.Get(ctx, "uploads/data.bin"); err != nil {
		t.Fatalf("Get: %v", err)
	}
	snap := od.MetricsSnapshot()
	if snap.TotalOps < 2 || snap.BytesWritten != uint64(len(payload)) || snap.BytesRead != uint64(len(payload)) {
		t.Fatalf("unexpected MetricsSnapshot: %+v", snap)
	}
	if len(events) < 2 {
		t.Fatalf("expected >= 2 observer events, got %d", len(events))
	}
	hs := HealthCheck(ctx, od)
	if !hs.Healthy || hs.Message != "ok" {
		t.Fatalf("expected Healthy=true, got %+v", hs)
	}
}

func TestS3DiskRetriesAndPresignPut(t *testing.T) {
	ctx := context.Background()
	ts := NewTestS3Server("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1")
	defer ts.Close()

	// Wrap TestS3Server with a proxy that returns 503 on the first attempt to test retry/backoff
	var calls atomic.Int32
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ts.Server.Config.Handler.ServeHTTP(w, r)
	}))
	defer flakySrv.Close()

	s3d, err := NewS3Disk(S3Config{
		Endpoint:        flakySrv.URL,
		Region:          "us-east-1",
		Bucket:          "rawgo-bucket",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		MaxRetries:      2,
		RetryBaseDelay:  2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewS3Disk: %v", err)
	}

	if _, err := s3d.Put(ctx, "docs/retried.txt", []byte("recovered-after-503")); err != nil {
		t.Fatalf("expected S3Disk.Put to succeed after retry, got %v", err)
	}

	// Test PresignPutURL direct HTTP PUT upload
	putURL, err := s3d.PresignPutURL("docs/presigned-put.txt", 10*time.Minute)
	if err != nil {
		t.Fatalf("PresignPutURL: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, strings.NewReader("uploaded-via-presigned-put"))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Presigned PUT Do: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from Presigned PUT, got %d", resp.StatusCode)
	}

	got, err := s3d.Get(ctx, "docs/presigned-put.txt")
	if err != nil || string(got) != "uploaded-via-presigned-put" {
		t.Fatalf("expected to read back presigned PUT object, got %q err=%v", string(got), err)
	}
}
