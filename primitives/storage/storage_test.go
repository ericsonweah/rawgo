package storage_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rawgo.local/primitives/storage"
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
