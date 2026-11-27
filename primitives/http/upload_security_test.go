package rawhttp

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"testing"
)

func securityUpload(t *testing.T, content, declaredType string, allowed []string) (*MultipartUpload, error) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="upload.txt"`)
	h.Set("Content-Type", declaredType)
	p, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(p, content); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/upload", &body)
	r.Header.Set("Content-Type", w.FormDataContentType())
	u, err := ParseMultipartUpload(httptest.NewRecorder(), r, UploadConfig{AllowedMIMETypes: allowed})
	if u != nil {
		t.Cleanup(func() { _ = u.Cleanup() })
	}
	return u, err
}

func TestUploadMIMECannotBeAuthorizedByClientHeader(t *testing.T) {
	if _, err := securityUpload(t, "<html><script>alert(1)</script></html>", "image/png", []string{"image/png"}); !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("forged MIME header admitted HTML: %v", err)
	}
	// Generic transport metadata must not reject content that actually matches.
	if _, err := securityUpload(t, "plain document", "application/octet-stream", []string{"text/plain"}); err != nil {
		t.Fatalf("valid sniffed content: %v", err)
	}
}

func TestUploadSaveDoesNotFollowExistingLinks(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			u, err := securityUpload(t, "new upload", "text/plain", nil)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "private.txt")
			if err := os.WriteFile(outside, []byte("private data"), 0600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "upload.txt")
			link := os.Link
			if kind == "symlink" {
				link = os.Symlink
			}
			if err := link(outside, target); err != nil {
				t.Skipf("host cannot create %s: %v", kind, err)
			}
			_, saveErr := u.Files["file"][0].SaveTo(dir, "")
			got, err := os.ReadFile(outside)
			if err != nil || string(got) != "private data" {
				t.Fatalf("outside file overwritten: %q (%v), save error %v", got, err, saveErr)
			}
			if saveErr == nil {
				got, err = os.ReadFile(target)
				if err != nil || string(got) != "new upload" {
					t.Fatalf("published upload: %q, %v", got, err)
				}
			}
		})
	}
}

func TestUploadShortReadPreservesDestination(t *testing.T) {
	u, err := securityUpload(t, "short", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	file := u.Files["file"][0]
	file.Size++ // Represents a truncated backing file after validation.
	dir := t.TempDir()
	target := filepath.Join(dir, "upload.txt")
	if err := os.WriteFile(target, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := file.SaveTo(dir, ""); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short copy reported success: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "previous" {
		t.Fatalf("failed upload replaced previous file: %q (%v)", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary upload leaked: %v, %v", entries, err)
	}
}
