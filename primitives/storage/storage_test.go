package storage_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/storage"
)

type interruptedReader struct {
	data []byte
	read int
}

func (ir *interruptedReader) Read(p []byte) (int, error) {
	if ir.read == 0 {
		n := copy(p, ir.data)
		ir.read += n
		return n, nil
	}
	return 0, errors.New("simulated network connection reset mid-upload")
}

func TestStorageContainmentSizeLimitMIMESniffInterruptedCleanupAndAuth(t *testing.T) {
	root := t.TempDir()
	st, err := storage.New(storage.Options{
		RootDir:          root,
		MaxFileSize:      64,
		AllowedMIMETypes: []string{"text/plain", "image/png"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	// 1. Valid upload succeeds and persists SHA256 + content
	content := "incident diagnostic trace line 1\n"
	meta, err := st.Put(ctx, "u-alice", "trace.txt", strings.NewReader(content), map[string]string{"project_id": "p-1"})
	if err != nil {
		t.Fatalf("Put valid: %v", err)
	}
	if meta.Size != int64(len(content)) || meta.SHA256 == "" || meta.ContentType != "text/plain" {
		t.Errorf("unexpected meta: %+v", meta)
	}

	// 2. Owner can read; another user (u-bob) is denied with ErrAccessDenied; admin is allowed
	rc, _, err := st.OpenForUser(ctx, meta.ID, "u-alice", false)
	if err != nil {
		t.Fatalf("OpenForUser alice: %v", err)
	}
	gotBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(gotBytes) != content {
		t.Errorf("downloaded content = %q, want %q", gotBytes, content)
	}

	if _, _, err := st.OpenForUser(ctx, meta.ID, "u-bob", false); !errors.Is(err, storage.ErrAccessDenied) {
		t.Errorf("expected ErrAccessDenied for u-bob, got %v", err)
	}
	if rcAdmin, _, err := st.OpenForUser(ctx, meta.ID, "u-admin", true); err != nil {
		t.Errorf("expected admin access to succeed: %v", err)
	} else {
		_ = rcAdmin.Close()
	}

	// 3. Path traversal filenames are rejected with ErrPathTraversal
	for _, badName := range []string{"../etc/passwd", "sub/file.txt", "..\\win.ini", ".hidden", "null\x00.txt"} {
		if _, err := st.Put(ctx, "u-alice", badName, strings.NewReader("hello"), nil); !errors.Is(err, storage.ErrPathTraversal) {
			t.Errorf("Put(%q) err = %v, want ErrPathTraversal", badName, err)
		}
	}

	// 4. Oversized upload is rejected with ErrFileTooLarge and leaves no temp file behind
	bigContent := strings.Repeat("A", 128)
	if _, err := st.Put(ctx, "u-alice", "big.txt", strings.NewReader(bigContent), nil); !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("expected ErrFileTooLarge, got %v", err)
	}

	// 5. Disallowed MIME type (e.g. HTML/executable disguised as .txt) is rejected by content sniffing
	htmlDisguised := "<!DOCTYPE html><html><script>alert(1)</script></html>"
	if _, err := st.Put(ctx, "u-alice", "harmless.txt", strings.NewReader(htmlDisguised), nil); !errors.Is(err, storage.ErrDisallowedMIMEType) {
		t.Errorf("expected ErrDisallowedMIMEType for HTML payload, got %v", err)
	}

	// 6. Interrupted transfer cleans up temporary file and records no catalog entry
	ir := &interruptedReader{data: []byte("partial plain text")}
	if _, err := st.Put(ctx, "u-alice", "interrupted.txt", ir, nil); err == nil {
		t.Error("expected error from interrupted upload")
	}
	tmpEntries, _ := os.ReadDir(filepath.Join(root, "tmp"))
	if len(tmpEntries) != 0 {
		t.Errorf("expected 0 leftover temp files after failed uploads, got %d", len(tmpEntries))
	}

	// 7. Valid PNG header is accepted
	pngHeader := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, []byte("pngdata")...)
	if _, err := st.Put(ctx, "u-alice", "screenshot.png", bytes.NewReader(pngHeader), nil); err != nil {
		t.Errorf("expected valid PNG to succeed, got %v", err)
	}

	// 8. Pre-Signed Download URL & Conditional ETag Download
	secret := []byte("0123456789abcdef0123456789abcdef")
	signedURL, err := st.SignDownloadURL("/attachments/"+meta.ID+"/signed", meta.ID, "u-auditor", 5*time.Minute, secret)
	if err != nil {
		t.Fatalf("SignDownloadURL: %v", err)
	}
	reqValid := httptest.NewRequest(http.MethodGet, signedURL, nil)
	if uid, ok := st.VerifySignedDownload(reqValid, meta.ID, secret); !ok || uid != "u-auditor" {
		t.Fatalf("VerifySignedDownload valid failed: uid=%q, ok=%v", uid, ok)
	}
	// Tampered signature or wrong fileID must fail verification
	if _, ok := st.VerifySignedDownload(reqValid, "fil_other", secret); ok {
		t.Error("VerifySignedDownload should reject mismatched fileID")
	}
	reqTampered := httptest.NewRequest(http.MethodGet, signedURL+"00", nil)
	if _, ok := st.VerifySignedDownload(reqTampered, meta.ID, secret); ok {
		t.Error("VerifySignedDownload should reject tampered signature")
	}

	// Conditional ETag 304 Not Modified
	rcCond, metaCond, err := st.OpenByID(ctx, meta.ID)
	if err != nil {
		t.Fatalf("OpenByID: %v", err)
	}
	reqETag := httptest.NewRequest(http.MethodGet, signedURL, nil)
	reqETag.Header.Set("If-None-Match", `"`+metaCond.SHA256+`"`)
	recETag := httptest.NewRecorder()
	if err := storage.ServeDownloadConditional(recETag, reqETag, rcCond, metaCond); err != nil {
		t.Fatalf("ServeDownloadConditional: %v", err)
	}
	if recETag.Code != http.StatusNotModified || recETag.Body.Len() != 0 {
		t.Errorf("expected 304 Not Modified with empty body, got status=%d len=%d", recETag.Code, recETag.Body.Len())
	}
}

func TestRawGoFSPillar1MultiDiskLocalMemoryMountManagerAndStdlibFS(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	localDisk, err := storage.NewLocalDisk(localRoot)
	if err != nil {
		t.Fatalf("NewLocalDisk: %v", err)
	}
	memDisk := storage.NewMemoryDisk()

	// 1. Hierarchical paths + sandboxing
	if _, err := localDisk.Put(ctx, "reports/2026/q4/summary.txt", []byte("Q4 revenue summary")); err != nil {
		t.Fatalf("localDisk.Put: %v", err)
	}
	for _, badPath := range []string{"../escape.txt", "reports/../../escape.txt", "/abs/path.txt", "null\x00.txt", ""} {
		if _, err := localDisk.Put(ctx, badPath, []byte("x")); !errors.Is(err, storage.ErrPathTraversal) {
			t.Fatalf("localDisk.Put(%q) expected ErrPathTraversal, got %v", badPath, err)
		}
		if _, err := memDisk.Put(ctx, badPath, []byte("x")); !errors.Is(err, storage.ErrPathTraversal) {
			t.Fatalf("memDisk.Put(%q) expected ErrPathTraversal, got %v", badPath, err)
		}
	}

	// 2. Stat, Checksum, Copy, Move, Visibility, ListContents
	info, err := localDisk.Stat(ctx, "reports/2026/q4/summary.txt")
	if err != nil {
		t.Fatalf("localDisk.Stat: %v", err)
	}
	if info.Size != 18 || info.SHA256 == "" || !strings.HasPrefix(info.ContentType, "text/plain") {
		t.Fatalf("unexpected ObjectInfo: %+v", info)
	}
	if err := localDisk.SetVisibility(ctx, "reports/2026/q4/summary.txt", storage.VisibilityPublic); err != nil {
		t.Fatalf("SetVisibility: %v", err)
	}
	vis, err := localDisk.GetVisibility(ctx, "reports/2026/q4/summary.txt")
	if err != nil || vis != storage.VisibilityPublic {
		t.Fatalf("GetVisibility = %q (%v), want public", vis, err)
	}
	if _, err := localDisk.Copy(ctx, "reports/2026/q4/summary.txt", "reports/2026/q4/summary_backup.txt"); err != nil {
		t.Fatalf("localDisk.Copy: %v", err)
	}
	entries, err := localDisk.ListContents(ctx, "reports", true)
	if err != nil || len(entries) != 2 {
		t.Fatalf("ListContents recursive count = %d (%v), want 2", len(entries), err)
	}

	// 3. MountManager cross-disk copy & move
	mm := storage.NewMountManager("local")
	mm.Mount("local", localDisk)
	mm.Mount("memory", memDisk)

	if _, err := mm.CopyAcross(ctx, "local", "reports/2026/q4/summary.txt", "memory", "archive/summary.txt"); err != nil {
		t.Fatalf("CopyAcross: %v", err)
	}
	gotMem, err := memDisk.Get(ctx, "archive/summary.txt")
	if err != nil || string(gotMem) != "Q4 revenue summary" {
		t.Fatalf("memDisk.Get after CopyAcross = %q (%v)", string(gotMem), err)
	}
	if _, err := mm.MoveAcross(ctx, "local", "reports/2026/q4/summary_backup.txt", "memory", "archive/summary_moved.txt"); err != nil {
		t.Fatalf("MoveAcross: %v", err)
	}
	if localDisk.Exists(ctx, "reports/2026/q4/summary_backup.txt") {
		t.Fatal("expected source file to be removed after MoveAcross")
	}

	// 4. Standard library io/fs.FS compatibility (fs.ReadFile & fs.WalkDir)
	stdFS := memDisk.FS()
	b, err := fs.ReadFile(stdFS, "archive/summary.txt")
	if err != nil || string(b) != "Q4 revenue summary" {
		t.Fatalf("fs.ReadFile on memDisk.FS() = %q (%v)", string(b), err)
	}
	var walked []string
	if err := fs.WalkDir(stdFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			walked = append(walked, p)
		}
		return nil
	}); err != nil {
		t.Fatalf("fs.WalkDir: %v", err)
	}
	if len(walked) != 2 {
		t.Fatalf("fs.WalkDir files = %v, want 2 files", walked)
	}
}

func TestRawGoFSPillar2CASDeduplicationEncryptedDiskAndCompressedDisk(t *testing.T) {
	ctx := context.Background()

	// 1. CASDisk deduplication & O(1) Copy/Delete refcounting
	casBacking := storage.NewMemoryDisk()
	cas := storage.NewCASDisk(casBacking)

	payload := []byte(strings.Repeat("RawGo zero-dependency content-addressable storage block! ", 64))
	for i := 1; i <= 5; i++ {
		if _, err := cas.Put(ctx, fmt.Sprintf("tenants/t-%d/bundle.txt", i), payload); err != nil {
			t.Fatalf("cas.Put %d: %v", i, err)
		}
	}
	// Copy creates a 6th logical file in O(1) without duplicating physical bytes
	if _, err := cas.Copy(ctx, "tenants/t-1/bundle.txt", "tenants/t-6/bundle.txt"); err != nil {
		t.Fatalf("cas.Copy: %v", err)
	}
	stats := cas.Stats()
	if stats.LogicalFiles != 6 || stats.UniqueBlobs != 1 {
		t.Fatalf("unexpected CAS stats: %+v", stats)
	}
	if stats.PhysicalBytes != int64(len(payload)) || stats.LogicalBytes != int64(len(payload))*6 {
		t.Fatalf("unexpected CAS byte savings: %+v", stats)
	}
	if stats.SavedBytes != int64(len(payload))*5 {
		t.Fatalf("expected SavedBytes=%d, got %d", len(payload)*5, stats.SavedBytes)
	}
	// Deleting 5 of the 6 references keeps the underlying blob intact for the 6th
	for i := 1; i <= 5; i++ {
		if err := cas.Delete(ctx, fmt.Sprintf("tenants/t-%d/bundle.txt", i)); err != nil {
			t.Fatalf("cas.Delete %d: %v", i, err)
		}
	}
	got6, err := cas.Get(ctx, "tenants/t-6/bundle.txt")
	if err != nil || !bytes.Equal(got6, payload) {
		t.Fatalf("cas.Get remaining reference failed: %v", err)
	}
	// Deleting the final reference garbage-collects the physical blob
	if err := cas.Delete(ctx, "tenants/t-6/bundle.txt"); err != nil {
		t.Fatalf("cas.Delete final: %v", err)
	}
	if stAfter := cas.Stats(); stAfter.UniqueBlobs != 0 || stAfter.PhysicalBytes != 0 {
		t.Fatalf("expected 0 physical blobs after all refs deleted, got %+v", stAfter)
	}

	// Also verify Storage.Options{Deduplicate: true}
	stRoot := t.TempDir()
	stDedup, err := storage.New(storage.Options{
		RootDir:          stRoot,
		MaxFileSize:      1 << 20,
		AllowedMIMETypes: []string{"text/plain"},
		Deduplicate:      true,
	})
	if err != nil {
		t.Fatalf("storage.New Deduplicate: %v", err)
	}
	m1, err := stDedup.Put(ctx, "u-1", "a.txt", strings.NewReader("identical content"), nil)
	if err != nil {
		t.Fatalf("stDedup.Put 1: %v", err)
	}
	m2, err := stDedup.Put(ctx, "u-2", "b.txt", strings.NewReader("identical content"), nil)
	if err != nil {
		t.Fatalf("stDedup.Put 2: %v", err)
	}
	if m1.StoredName != m2.StoredName {
		t.Fatalf("expected deduplicated StoredName to match: %q vs %q", m1.StoredName, m2.StoredName)
	}
	if err := stDedup.DeleteForUser(ctx, m1.ID, "u-1", false); err != nil {
		t.Fatalf("DeleteForUser m1: %v", err)
	}
	rc2, _, err := stDedup.OpenForUser(ctx, m2.ID, "u-2", false)
	if err != nil {
		t.Fatalf("OpenForUser m2 after m1 deleted: %v", err)
	}
	_ = rc2.Close()

	// 2. EncryptedDisk (AES-256-GCM + HKDF-SHA256 + path AAD binding)
	rawInner := storage.NewMemoryDisk()
	encDisk, err := storage.NewEncryptedDisk(rawInner, []byte("master-encryption-secret-32bytes!"))
	if err != nil {
		t.Fatalf("NewEncryptedDisk: %v", err)
	}
	secretDoc := []byte("classified incident postmortem #42")
	if _, err := encDisk.Put(ctx, "vault/postmortem.txt", secretDoc); err != nil {
		t.Fatalf("encDisk.Put: %v", err)
	}
	// Verify raw inner disk does NOT contain plaintext
	cipherBytes, err := rawInner.Get(ctx, "vault/postmortem.txt")
	if err != nil {
		t.Fatalf("rawInner.Get: %v", err)
	}
	if bytes.Contains(cipherBytes, []byte("classified")) {
		t.Fatalf("expected encrypted payload on inner disk, found plaintext")
	}
	// Decryption via encDisk succeeds
	plainBytes, err := encDisk.Get(ctx, "vault/postmortem.txt")
	if err != nil || !bytes.Equal(plainBytes, secretDoc) {
		t.Fatalf("encDisk.Get = %q (%v)", string(plainBytes), err)
	}
	// Swapping ciphertext to another path must fail AAD authentication!
	_, _ = rawInner.Put(ctx, "vault/spoofed_path.txt", cipherBytes)
	if _, err := encDisk.Get(ctx, "vault/spoofed_path.txt"); !errors.Is(err, storage.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied when ciphertext is moved to different path without re-encryption, got %v", err)
	}

	// 3. CompressedDisk (Transparent Gzip)
	compInner := storage.NewMemoryDisk()
	compDisk := storage.NewCompressedDisk(compInner)
	repetitive := []byte(strings.Repeat("log-line=2026-11-02T12:00:00Z status=200 service=rawgo\n", 100))
	if _, err := compDisk.Put(ctx, "logs/access.log", repetitive); err != nil {
		t.Fatalf("compDisk.Put: %v", err)
	}
	compressedRaw, _ := compInner.Get(ctx, "logs/access.log")
	if len(compressedRaw) >= len(repetitive)/4 {
		t.Fatalf("expected gzip compression to shrink repetitive payload significantly: raw=%d compressed=%d", len(repetitive), len(compressedRaw))
	}
	decompressed, err := compDisk.Get(ctx, "logs/access.log")
	if err != nil || !bytes.Equal(decompressed, repetitive) {
		t.Fatalf("compDisk.Get mismatch: err=%v", err)
	}
}

func TestRawGoFSPillar3MultipartUploadPresignedPutAndHTTPRangeStreaming(t *testing.T) {
	ctx := context.Background()
	st, err := storage.New(storage.Options{
		RootDir:          t.TempDir(),
		MaxFileSize:      1 << 20,
		AllowedMIMETypes: []string{"text/plain"},
		Deduplicate:      true,
	})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}

	// 1. Chunked / Resumable Multipart Upload (uploaded out-of-order: part 3, part 1, part 2)
	sess, err := st.InitiateMultipartUpload(ctx, "u-uploader", "assembled.txt", "text/plain", map[string]string{"project_id": "p-99"})
	if err != nil {
		t.Fatalf("InitiateMultipartUpload: %v", err)
	}
	if _, err := st.UploadPart(ctx, sess.UploadID, 3, strings.NewReader("PART-THREE.")); err != nil {
		t.Fatalf("UploadPart 3: %v", err)
	}
	if _, err := st.UploadPart(ctx, sess.UploadID, 1, strings.NewReader("PART-ONE|")); err != nil {
		t.Fatalf("UploadPart 1: %v", err)
	}
	if _, err := st.UploadPart(ctx, sess.UploadID, 2, strings.NewReader("PART-TWO|")); err != nil {
		t.Fatalf("UploadPart 2: %v", err)
	}
	meta, err := st.CompleteMultipartUpload(ctx, sess.UploadID)
	if err != nil {
		t.Fatalf("CompleteMultipartUpload: %v", err)
	}
	rc, _, err := st.OpenForUser(ctx, meta.ID, "u-uploader", false)
	if err != nil {
		t.Fatalf("OpenForUser assembled: %v", err)
	}
	assembledBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(assembledBytes) != "PART-ONE|PART-TWO|PART-THREE." {
		t.Fatalf("assembled content = %q, want %q", string(assembledBytes), "PART-ONE|PART-TWO|PART-THREE.")
	}

	// 2. Pre-Signed HTTP PUT Upload URL + SignedUploadHandler
	secret := []byte("0123456789abcdef0123456789abcdef")
	putURL, err := st.SignUploadURL("/upload/presigned", "u-direct", "direct.txt", "text/plain", 128, 5*time.Minute, secret)
	if err != nil {
		t.Fatalf("SignUploadURL: %v", err)
	}
	handler := st.SignedUploadHandler(secret)

	reqPut := httptest.NewRequest(http.MethodPut, putURL, strings.NewReader("direct presigned upload payload"))
	recPut := httptest.NewRecorder()
	handler.ServeHTTP(recPut, reqPut)
	if recPut.Code != http.StatusCreated {
		t.Fatalf("SignedUploadHandler status = %d, want 201 (%s)", recPut.Code, recPut.Body.String())
	}
	var uploadedMeta storage.FileMeta
	if err := json.Unmarshal(recPut.Body.Bytes(), &uploadedMeta); err != nil || uploadedMeta.ID == "" {
		t.Fatalf("unmarshal uploadedMeta: %v (%+v)", err, uploadedMeta)
	}

	// Exceeding signed maxBytes must return 413 Request Entity Too Large
	reqTooBig := httptest.NewRequest(http.MethodPut, putURL, strings.NewReader(strings.Repeat("X", 256)))
	recTooBig := httptest.NewRecorder()
	handler.ServeHTTP(recTooBig, reqTooBig)
	if recTooBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized pre-signed PUT, got %d", recTooBig.Code)
	}

	// 3. HTTP 206 Partial Content Range Streaming
	mem := storage.NewMemoryDisk()
	_, _ = mem.Put(ctx, "media/clip.txt", []byte("0123456789abcdefghijklmnopqrstuvwxyz"))

	// Prefix range: bytes=10-15 -> "abcdef"
	reqRange := httptest.NewRequest(http.MethodGet, "/media/clip.txt", nil)
	reqRange.Header.Set("Range", "bytes=10-15")
	recRange := httptest.NewRecorder()
	if err := storage.ServeDiskRange(recRange, reqRange, mem, "media/clip.txt"); err != nil {
		t.Fatalf("ServeDiskRange: %v", err)
	}
	if recRange.Code != http.StatusPartialContent || recRange.Body.String() != "abcdef" {
		t.Fatalf("ServeDiskRange 10-15: status=%d body=%q", recRange.Code, recRange.Body.String())
	}
	if gotCR := recRange.Header().Get("Content-Range"); gotCR != "bytes 10-15/36" {
		t.Fatalf("Content-Range = %q, want %q", gotCR, "bytes 10-15/36")
	}

	// Suffix range: bytes=-6 -> "uvwxyz"
	reqSuffix := httptest.NewRequest(http.MethodGet, "/media/clip.txt", nil)
	reqSuffix.Header.Set("Range", "bytes=-6")
	recSuffix := httptest.NewRecorder()
	_ = storage.ServeDiskRange(recSuffix, reqSuffix, mem, "media/clip.txt")
	if recSuffix.Code != http.StatusPartialContent || recSuffix.Body.String() != "uvwxyz" {
		t.Fatalf("ServeDiskRange suffix -6: status=%d body=%q", recSuffix.Code, recSuffix.Body.String())
	}

	// Out-of-bounds range: bytes=100-200 -> 416 Range Not Satisfiable
	reqInvalidRange := httptest.NewRequest(http.MethodGet, "/media/clip.txt", nil)
	reqInvalidRange.Header.Set("Range", "bytes=100-200")
	recInvalidRange := httptest.NewRecorder()
	_ = storage.ServeDiskRange(recInvalidRange, reqInvalidRange, mem, "media/clip.txt")
	if recInvalidRange.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416 Range Not Satisfiable, got %d", recInvalidRange.Code)
	}
}

func TestRawGoFSPillar4S3DiskSigV4TestServerAndZipArchiveStreaming(t *testing.T) {
	ctx := context.Background()

	// 1. S3Disk with AWS Signature V4 (AWS4-HMAC-SHA256) against in-process TestS3Server
	s3Srv := storage.NewTestS3Server("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1")
	defer s3Srv.Close()

	s3Disk, err := storage.NewS3Disk(storage.S3Config{
		Endpoint:        s3Srv.Server.URL,
		Region:          "us-east-1",
		Bucket:          "rawgo-artifacts",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	})
	if err != nil {
		t.Fatalf("NewS3Disk: %v", err)
	}

	if _, err := s3Disk.Put(ctx, "releases/v1.0.0/manifest.json", []byte(`{"version":"1.0.0"}`)); err != nil {
		t.Fatalf("s3Disk.Put: %v", err)
	}
	if _, err := s3Disk.Put(ctx, "releases/v1.0.0/notes.txt", []byte("RawGo 1.0 release notes")); err != nil {
		t.Fatalf("s3Disk.Put 2: %v", err)
	}
	info, err := s3Disk.Stat(ctx, "releases/v1.0.0/manifest.json")
	if err != nil || info.Size != 19 {
		t.Fatalf("s3Disk.Stat = %+v (%v)", info, err)
	}
	gotS3, err := s3Disk.Get(ctx, "releases/v1.0.0/manifest.json")
	if err != nil || string(gotS3) != `{"version":"1.0.0"}` {
		t.Fatalf("s3Disk.Get = %q (%v)", string(gotS3), err)
	}
	if _, err := s3Disk.Copy(ctx, "releases/v1.0.0/manifest.json", "releases/latest/manifest.json"); err != nil {
		t.Fatalf("s3Disk.Copy: %v", err)
	}
	listS3, err := s3Disk.ListContents(ctx, "releases", true)
	if err != nil || len(listS3) != 3 {
		t.Fatalf("s3Disk.ListContents count = %d (%v), want 3", len(listS3), err)
	}

	// Verify S3 Presigned GET URL
	presignedS3URL, err := s3Disk.PresignGetURL("releases/latest/manifest.json", 5*time.Minute)
	if err != nil || !strings.Contains(presignedS3URL, "X-Amz-Signature=") {
		t.Fatalf("PresignGetURL = %q (%v)", presignedS3URL, err)
	}

	// 2. Streaming Zip Archive creation & Zip-Slip-guarded extraction
	var zipBuf bytes.Buffer
	if err := storage.WriteZipArchive(ctx, s3Disk, []string{
		"releases/v1.0.0/manifest.json",
		"releases/v1.0.0/notes.txt",
	}, &zipBuf); err != nil {
		t.Fatalf("WriteZipArchive: %v", err)
	}

	destDisk := storage.NewMemoryDisk()
	extracted, err := storage.ExtractZipArchive(ctx, destDisk, bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()), "unpacked", 1<<20)
	if err != nil || len(extracted) != 2 {
		t.Fatalf("ExtractZipArchive = %v (%v)", extracted, err)
	}
	unpackedNotes, err := destDisk.Get(ctx, "unpacked/releases/v1.0.0/notes.txt")
	if err != nil || string(unpackedNotes) != "RawGo 1.0 release notes" {
		t.Fatalf("unpacked notes = %q (%v)", string(unpackedNotes), err)
	}

	// Verify Zip-Slip archive entry (`../../etc/passwd`) is rejected with ErrPathTraversal
	var maliciousZip bytes.Buffer
	zw := zip.NewWriter(&maliciousZip)
	fw, _ := zw.Create("../../etc/passwd")
	_, _ = fw.Write([]byte("root:x:0:0"))
	_ = zw.Close()

	if _, err := storage.ExtractZipArchive(ctx, destDisk, bytes.NewReader(maliciousZip.Bytes()), int64(maliciousZip.Len()), "safe", 1<<20); !errors.Is(err, storage.ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal on Zip-Slip entry, got %v", err)
	}
}

func BenchmarkMemoryDiskPutAndGet(b *testing.B) {
	ctx := context.Background()
	d := storage.NewMemoryDisk()
	payload := []byte("benchmark-payload-0123456789abcdef0123456789abcdef")
	_, _ = d.Put(ctx, "bench/item.bin", payload)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := d.Get(ctx, "bench/item.bin")
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCASDiskDeduplicatedPut(b *testing.B) {
	ctx := context.Background()
	cas := storage.NewCASDisk(storage.NewMemoryDisk())
	payload := []byte(strings.Repeat("deduplicated-block-content-0123456789", 16))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cas.Put(ctx, "bench/same.bin", payload); err != nil {
			b.Fatal(err)
		}
	}
}

func TestS3GetVerifiedSingleGETAndLocalDiskSymlinkDeny(t *testing.T) {
	ctx := context.Background()

	// 1. Verify S3Disk.GetVerified issues strictly a SINGLE HTTP GET request via httptest counter.
	baseS3 := storage.NewTestS3Server("AKIA_SINGLE_GET", "SECRET_SINGLE_GET_SIGV4_KEY", "us-east-1")
	defer baseS3.Close()

	var getRequests atomic.Int64
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			getRequests.Add(1)
		}
		baseS3.Server.Config.Handler.ServeHTTP(w, r)
	}))
	defer proxySrv.Close()

	s3Disk, err := storage.NewS3Disk(storage.S3Config{
		Endpoint:        proxySrv.URL,
		Region:          "us-east-1",
		Bucket:          "single-get-bucket",
		AccessKeyID:     "AKIA_SINGLE_GET",
		SecretAccessKey: "SECRET_SINGLE_GET_SIGV4_KEY",
	})
	if err != nil {
		t.Fatalf("NewS3Disk: %v", err)
	}
	payload := []byte("streaming-single-get-verified-object-payload")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	if _, err := s3Disk.PutVerified(ctx, "artifacts/v1/bundle.bin", payload, wantHex); err != nil {
		t.Fatalf("PutVerified: %v", err)
	}
	getRequests.Store(0)

	got, info, err := s3Disk.GetVerified(ctx, "artifacts/v1/bundle.bin", wantHex)
	if err != nil || !bytes.Equal(got, payload) || info.SHA256 != wantHex {
		t.Fatalf("GetVerified failed: err=%v info=%+v", err, info)
	}
	if cnt := getRequests.Load(); cnt != 1 {
		t.Fatalf("expected S3Disk.GetVerified to perform exactly 1 HTTP GET, got %d", cnt)
	}

	// 2. Verify LocalDisk SymlinkDeny on both ListContents and LocalDisk.FS().
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "host-secret.txt")
	if err := os.WriteFile(outsideFile, []byte("sensitive-host-secret"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}
	outsideSub := filepath.Join(outsideDir, "sub")
	if err := os.MkdirAll(outsideSub, 0o700); err != nil {
		t.Fatalf("MkdirAll outsideSub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideSub, "nested.txt"), []byte("nested-outside"), 0o600); err != nil {
		t.Fatalf("WriteFile nested: %v", err)
	}

	rootDir := t.TempDir()
	ld, err := storage.NewLocalDisk(rootDir)
	if err != nil {
		t.Fatalf("NewLocalDisk: %v", err)
	}
	if _, err := ld.Put(ctx, "legit/hello.txt", []byte("legit-value")); err != nil {
		t.Fatalf("ld.Put: %v", err)
	}

	if err := os.Symlink(outsideFile, filepath.Join(rootDir, "leak.txt")); err != nil {
		t.Skipf("os.Symlink unsupported: %v", err)
	}
	if err := os.Symlink(outsideSub, filepath.Join(rootDir, "leakdir")); err != nil {
		t.Fatalf("os.Symlink dir: %v", err)
	}

	// ListContents on symlink prefix must fail with ErrSymlinkEscape
	if _, err := ld.ListContents(ctx, "leakdir", false); !errors.Is(err, storage.ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape on ListContents(leakdir), got %v", err)
	}
	// ListContents from root (both recursive and non-recursive) must omit denied symlinks
	for _, rec := range []bool{false, true} {
		items, err := ld.ListContents(ctx, "", rec)
		if err != nil {
			t.Fatalf("ListContents(recursive=%v): %v", rec, err)
		}
		for _, it := range items {
			if strings.Contains(it.Path, "leak") {
				t.Fatalf("ListContents(recursive=%v) exposed denied symlink entry %q", rec, it.Path)
			}
		}
	}

	// LocalDisk.FS() must reject opening/reading symlinks with ErrSymlinkEscape
	fsys := ld.FS()
	if _, err := fs.ReadFile(fsys, "leak.txt"); !errors.Is(err, storage.ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape on fs.ReadFile(leak.txt), got %v", err)
	}
	if _, err := fs.ReadFile(fsys, "leakdir/nested.txt"); !errors.Is(err, storage.ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape on fs.ReadFile(leakdir/nested.txt), got %v", err)
	}
	if _, err := fs.ReadDir(fsys, "leakdir"); !errors.Is(err, storage.ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape on fs.ReadDir(leakdir), got %v", err)
	}
	if leg, err := fs.ReadFile(fsys, "legit/hello.txt"); err != nil || string(leg) != "legit-value" {
		t.Fatalf("expected legit file readable via LocalDisk.FS(), got %q (%v)", string(leg), err)
	}

	// 3. Verify storage CLI self-test --json
	var out, errBuf bytes.Buffer
	if code := storage.RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("storage.RunCLI(self-test --json) code=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected compact ok:true in JSON output, got %s", out.String())
	}
}
