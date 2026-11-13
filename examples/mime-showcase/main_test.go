package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mime"
)

func TestStandaloneMIMEShowcase_UploadAndSpoofRejection(t *testing.T) {
	handler := NewStandaloneMIMEHandler(nil)

	// 1. Valid EPUB upload with repeated form fields
	var body bytes.Buffer
	mw, err := mime.NewMultipartWriter(&body, "test-boundary-1")
	if err != nil {
		t.Fatalf("NewMultipartWriter: %v", err)
	}
	_ = mw.WriteField("tag", "v1")
	_ = mw.WriteField("tag", "verified")
	fw, _ := mw.CreateFormFile("file", "guide.epub", "application/epub+zip")
	_, _ = fw.Write(buildSampleEPUB())
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json;q=0.9, text/plain;q=0.5")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected nosniff header")
	}
	var resp UploadInspectionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if resp.ResolvedType != "application/epub+zip" || resp.EvidenceStatus != string(mime.EvidenceContainerRefined) || len(resp.Tags) != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// 2. Spoofed upload (ELF binary claiming to be image/png) -> 422 Unprocessable Entity
	var spoofBody bytes.Buffer
	mw2, _ := mime.NewMultipartWriter(&spoofBody, "test-boundary-2")
	fw2, _ := mw2.CreateFormFile("file", "avatar.png", "image/png")
	_, _ = fw2.Write([]byte("\x7fELF\x02\x01\x01\x00disguised-binary"))
	_ = mw2.Close()

	req2 := httptest.NewRequest(http.MethodPost, "/upload", &spoofBody)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	req2.Header.Set("Accept", "application/json")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for spoofed ELF upload, got %d", rec2.Code)
	}
}
