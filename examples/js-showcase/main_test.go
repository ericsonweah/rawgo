package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/js"
)

func TestShowcaseEndToEndHTTP(t *testing.T) {
	srv := NewShowcaseServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. GET / -> includes importmap, state script, and initial tasks
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	// 2. GET /_js/rawgo-js.mjs -> serves ES module with SRI ETag
	jsResp, err := http.Get(ts.URL + "/_js/rawgo-js.mjs")
	if err != nil {
		t.Fatalf("GET /_js/rawgo-js.mjs failed: %v", err)
	}
	defer jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK || !strings.Contains(jsResp.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("unexpected /_js/rawgo-js.mjs response: status=%d ct=%q", jsResp.StatusCode, jsResp.Header.Get("Content-Type"))
	}

	// 3. POST /tasks with invalid fields -> 422 Unprocessable Entity JSON
	badForm := url.Values{
		"title": {"ab"},
		"owner": {"invalid-email"},
	}
	badResp, err := http.PostForm(ts.URL+"/tasks", badForm)
	if err != nil {
		t.Fatalf("POST /tasks (invalid) failed: %v", err)
	}
	defer badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", badResp.StatusCode)
	}
	var valPayload js.ValidationPayload
	if err := json.NewDecoder(badResp.Body).Decode(&valPayload); err != nil {
		t.Fatalf("failed decoding 422 JSON: %v", err)
	}
	if len(valPayload.Errors["title"]) == 0 || len(valPayload.Errors["owner"]) == 0 {
		t.Fatalf("expected title and owner field errors, got %+v", valPayload)
	}

	// 4. POST /tasks with valid fields -> 200 OK HTML partial
	goodForm := url.Values{
		"title":    {"Ship rawgo-js v1.0.0"},
		"owner":    {"linus@example.com"},
		"priority": {"high"},
	}
	goodResp, err := http.PostForm(ts.URL+"/tasks", goodForm)
	if err != nil {
		t.Fatalf("POST /tasks (valid) failed: %v", err)
	}
	defer goodResp.Body.Close()
	if goodResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", goodResp.StatusCode)
	}

	// 5. GET /tasks/reload -> sets X-RawGo-JS-Reload: true
	relResp, err := http.Get(ts.URL + "/tasks/reload")
	if err != nil {
		t.Fatalf("GET /tasks/reload failed: %v", err)
	}
	defer relResp.Body.Close()
	if relResp.Header.Get("X-RawGo-JS-Reload") != "true" {
		t.Fatalf("expected X-RawGo-JS-Reload: true, got %q", relResp.Header.Get("X-RawGo-JS-Reload"))
	}
}

func TestShowcaseInHeadlessBrowser(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if st, err := os.Stat(chromeBin); err != nil || st.IsDir() {
		t.Skip("Google Chrome not found at /Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}

	srv := NewShowcaseServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	userDataDir := t.TempDir()
	cmd := exec.CommandContext(
		ctx,
		chromeBin,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--user-data-dir="+userDataDir,
		"--virtual-time-budget=2000",
		"--dump-dom",
		ts.URL+"/",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("headless Chrome failed on showcase (%v): %s", err, string(out))
	}
	dom := string(out)
	if !strings.Contains(dom, `id="workspace-root"`) || !strings.Contains(dom, `Audit CSP script-src hashes`) {
		t.Fatalf("unexpected showcase DOM output:\n%s", dom)
	}
}
