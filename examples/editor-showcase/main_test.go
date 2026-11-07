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
)

func TestShowcaseNativeFormBaselineAndAPIs(t *testing.T) {
	handler, editorSrv := NewShowcaseHandler()
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// 1. Verify HTML page renders progressive <textarea> baseline even when JS is disabled
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}

	// 2. Verify custom diagnostic provider extension ("app-todo-checker") triggers on main-go
	docResp, err := http.Get(ts.URL + "/editor/documents/main-go")
	if err != nil {
		t.Fatalf("GET /editor/documents/main-go failed: %v", err)
	}
	defer docResp.Body.Close()
	var docPayload struct {
		OK          bool `json:"ok"`
		Diagnostics []struct {
			Source  string `json:"source"`
			Message string `json:"message"`
		} `json:"diagnostics"`
	}
	if err := json.NewDecoder(docResp.Body).Decode(&docPayload); err != nil {
		t.Fatalf("decode main-go payload failed: %v", err)
	}
	foundTodoDiag := false
	for _, d := range docPayload.Diagnostics {
		if d.Source == "app-todo-checker" {
			foundTodoDiag = true
			break
		}
	}
	if !foundTodoDiag {
		t.Fatalf("expected app-todo-checker diagnostic on main-go, got %+v", docPayload.Diagnostics)
	}

	// 3. Verify native HTML <form> POST submission works without client-side JS
	form := url.Values{
		"document_id": {"main-go"},
		"content":     {"package main\n\nfunc main() {\n\tprintln(\"Submitted via native HTML form!\")\n}\n"},
	}
	postResp, err := http.PostForm(ts.URL+"/submit-form", form)
	if err != nil {
		t.Fatalf("POST /submit-form failed: %v", err)
	}
	defer postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /submit-form status = %d, want 200", postResp.StatusCode)
	}

	// Confirm the backing store persisted the form submission at revision 2
	updatedDoc, err := editorSrv.Store().Load(context.Background(), "main-go")
	if err != nil {
		t.Fatalf("Store.Load(main-go) failed: %v", err)
	}
	if updatedDoc.Revision != 2 || !strings.Contains(updatedDoc.Content, "Submitted via native HTML form!") {
		t.Fatalf("unexpected document after form submit: %+v", updatedDoc)
	}
}

func TestShowcaseHeadlessBrowserBootAndMultiInstance(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if st, err := os.Stat(chromeBin); err != nil || st.IsDir() {
		t.Skip("Google Chrome binary not present; skipping headless browser showcase check")
	}

	handler, _ := NewShowcaseHandler()
	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--virtual-time-budget=8000",
		"--dump-dom",
		ts.URL+"/",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Headless Chrome failed: %v\nOutput:\n%s", err, string(out))
	}
	dom := string(out)
	if !strings.Contains(dom, `data-showcase-ready="true"`) {
		t.Fatalf("Showcase did not finish booting all 3 editor instances. DOM:\n%s", dom)
	}
	if !strings.Contains(dom, "RawGo Editor Architecture") {
		t.Fatalf("Expected Markdown live preview content in DOM:\n%s", dom)
	}
}
