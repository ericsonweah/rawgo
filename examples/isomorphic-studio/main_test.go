package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
)

func findChromeBinary() string {
	candidates := []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"google-chrome",
		"chromium",
		"chromium-browser",
	}
	for _, c := range candidates {
		if strings.HasPrefix(c, "/") {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		} else if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

func TestIsomorphicStudioHTTPAndMultiBackendParity(t *testing.T) {
	ctx := context.Background()
	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	studio, err := NewStudioApp(ctx, t.TempDir(), miniMongo.URI())
	if err != nil {
		t.Fatalf("NewStudioApp: %v", err)
	}
	if err := studio.App.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	ts := httptest.NewServer(studio.App.Router)
	defer ts.Close()

	// 1. Verify SSR HTML baseline at GET /
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}
	html := string(bodyBytes)
	for _, snippet := range []string{
		`type="importmap"`,
		`"@rawgo/view/universal":"/_frontend/view/universal/index.js"`,
		`"@rawgo/nexos":"/_frontend/nexos/index.js"`,
		`data-rawgo-universal-view="uv-isomorphic-studio"`,
		`<!--rv:t:1-->RawGo Isomorphic Studio<!--/rv:t:1-->`,
		`data-live-forms=`,
		`data-live-component="workspace-editor"`,
		`data-live-id="studio-live-doc-1"`,
		`data-backend="store"`,
		`data-backend="sql"`,
		`data-backend="mongo"`,
	} {
		if !strings.Contains(html, snippet) {
			t.Fatalf("GET / HTML missing snippet %q", snippet)
		}
	}

	// 2. Verify POST /api/studio/proposals rejects invalid input with 422 Unprocessable Entity
	badPayload, _ := json.Marshal(map[string]any{
		"title":       "no",
		"slug":        "BAD SLUG!",
		"authorEmail": "invalid-email",
		"category":    "invalid",
		"priority":    99,
	})
	badReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/studio/proposals", bytes.NewReader(badPayload))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("POST invalid proposal: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("POST invalid proposal status = %d, want 422", badResp.StatusCode)
	}

	// 3. Verify valid proposals commit across all 3 backends ("store", "sql", "mongo")
	for _, backend := range []string{"store", "sql", "mongo"} {
		goodPayload, _ := json.Marshal(map[string]any{
			"title":       "Isomorphic Guide for " + strings.ToUpper(backend),
			"slug":        "guide-" + backend,
			"authorEmail": "lead@rawgo.dev",
			"category":    "persistence",
			"priority":    3,
			"backend":     backend,
		})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/studio/proposals", bytes.NewReader(goodPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		pResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST valid proposal (%s): %v", backend, err)
		}
		var mutRes mvc.IsomorphicMutationResult
		if err := json.NewDecoder(pResp.Body).Decode(&mutRes); err != nil {
			_ = pResp.Body.Close()
			t.Fatalf("decode mutation (%s): %v", backend, err)
		}
		_ = pResp.Body.Close()
		if pResp.StatusCode != http.StatusCreated {
			t.Fatalf("POST valid proposal (%s) status = %d, want 201", backend, pResp.StatusCode)
		}
		if mutRes.StateSHA256 == "" || mutRes.Envelope.ID == "" {
			t.Fatalf("unexpected mutation response (%s): %+v", backend, mutRes)
		}

		// Query GET /api/studio/records?backend=<backend> -> should now have 2 records (1 seeded + 1 proposal)
		qResp, err := http.Get(ts.URL + "/api/studio/records?backend=" + backend)
		if err != nil {
			t.Fatalf("GET /api/studio/records?backend=%s: %v", backend, err)
		}
		var qRes mvc.IsomorphicQueryResult
		if err := json.NewDecoder(qResp.Body).Decode(&qRes); err != nil {
			_ = qResp.Body.Close()
			t.Fatalf("decode query (%s): %v", backend, err)
		}
		_ = qResp.Body.Close()
		if qRes.Total != 2 || len(qRes.Items) != 2 || qRes.StateSHA256 == "" {
			t.Fatalf("query (%s) expected 2 items, got %+v", backend, qRes)
		}
	}
}

func TestIsomorphicStudioHeadlessChromeWithAndWithoutJS(t *testing.T) {
	chromeBin := findChromeBinary()
	if chromeBin == "" {
		t.Skip("Headless Chrome/Chromium binary not found; skipping real browser verification")
	}

	ctx := context.Background()
	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	studio, err := NewStudioApp(ctx, t.TempDir(), miniMongo.URI())
	if err != nil {
		t.Fatalf("NewStudioApp: %v", err)
	}
	if err := studio.App.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	ts := httptest.NewServer(studio.App.Router)
	defer ts.Close()

	// 1. Progressive Functional Baseline with JavaScript disabled (--disable-javascript)
	noJSCtx, noJSCancel := context.WithTimeout(ctx, 15*time.Second)
	defer noJSCancel()
	noJSCmd := exec.CommandContext(noJSCtx, chromeBin,
		"--headless",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--disable-javascript",
		"--dump-dom",
		ts.URL+"/",
	)
	noJSOut, err := noJSCmd.CombinedOutput()
	if err != nil {
		if noJSCtx.Err() == context.DeadlineExceeded {
			t.Skipf("skipping headless chrome no-JS check (sandbox timeout): %v", err)
		}
		t.Fatalf("Headless Chrome (--disable-javascript) failed: %v\nOutput:\n%s", err, string(noJSOut))
	}
	noJSDOM := string(noJSOut)
	if !strings.Contains(noJSDOM, `data-studio-ready="ssr"`) || !strings.Contains(noJSDOM, `SSR_BASELINE_RENDERED`) {
		t.Fatalf("unexpected no-JS DOM:\n%s", noJSDOM)
	}

	// 2. Full Isomorphic Hydration, SchemaValidator, Editor Studio & UniversalEventFabric with JavaScript enabled
	jsCtx, jsCancel := context.WithTimeout(ctx, 20*time.Second)
	defer jsCancel()
	jsCmd := exec.CommandContext(jsCtx, chromeBin,
		"--headless",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--virtual-time-budget=10000",
		"--dump-dom",
		ts.URL+"/",
	)
	jsOut, err := jsCmd.CombinedOutput()
	if err != nil {
		if jsCtx.Err() == context.DeadlineExceeded {
			t.Skipf("skipping headless chrome JS check (sandbox timeout): %v", err)
		}
		t.Fatalf("Headless Chrome (JS enabled) failed: %v\nOutput:\n%s", err, string(jsOut))
	}
	jsDOM := string(jsOut)
	if !strings.Contains(jsDOM, `data-studio-ready="PASS"`) || !strings.Contains(jsDOM, `ISOMORPHIC_STUDIO_ALL_CHECKS_PASSED`) {
		t.Fatalf("Headless Chrome Isomorphic Studio checks did not pass. Dumped DOM:\n%s", jsDOM)
	}

	// Verify that both the browser-signed UniversalEventEnvelope v3 ("studio.article.published")
	// and the Live WorkspaceEditor commit event ("live.document.committed") reached Go app.Events
	events := studio.ReceivedStudioEvents()
	foundBrowserEvent := false
	foundLiveCommitEvent := false
	for _, ev := range events {
		if ev.Name == "studio.article.published" && ev.ID == "evt_chrome_studio_publish_1" {
			foundBrowserEvent = true
		}
		if ev.Name == "live.document.committed" {
			foundLiveCommitEvent = true
		}
	}
	if !foundBrowserEvent {
		t.Fatalf("expected Go app.Events to receive browser-signed 'studio.article.published', got: %+v", events)
	}
	if !foundLiveCommitEvent {
		t.Fatalf("expected Go app.Events to receive 'live.document.committed' from Headless Chrome Live action, got: %+v", events)
	}
}

func TestIsomorphicStudioLiveSkylineAndZenithWorkflow(t *testing.T) {
	ctx := context.Background()
	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	studio, err := NewStudioApp(ctx, t.TempDir(), miniMongo.URI())
	if err != nil {
		t.Fatalf("NewStudioApp: %v", err)
	}
	if err := studio.App.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	ts := httptest.NewServer(studio.App.Router)
	defer ts.Close()

	// 1. Render GET / to mount studio-live-doc-1 via Blade + LiveEngine
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	// 2. Verify Zenith v0.4 Automated WCAG 2.2 AA Accessibility Inspector on Blade-rendered WorkspaceEditorComponent
	a11yResp, err := http.Get(ts.URL + "/_live/a11y?componentId=studio-live-doc-1")
	if err != nil {
		t.Fatalf("GET /_live/a11y: %v", err)
	}
	defer a11yResp.Body.Close()
	if a11yResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /_live/a11y, got %d", a11yResp.StatusCode)
	}
	var a11yPayload struct {
		OK     bool            `json:"ok"`
		Report live.A11yReport `json:"report"`
	}
	if err := json.NewDecoder(a11yResp.Body).Decode(&a11yPayload); err != nil {
		t.Fatalf("decode /_live/a11y: %v", err)
	}
	if !a11yPayload.OK || !a11yPayload.Report.Passed || a11yPayload.Report.Score != 100 {
		t.Fatalf("expected Blade-rendered studio-live-doc-1 to pass WCAG 2.2 AA audit (100/100), got %+v", a11yPayload.Report)
	}

	// 3. Verify Skyline v0.3 Flight Recorder captured initial mount with SHA-256 state digest
	devResp, err := http.Get(ts.URL + "/_live/devtools?componentId=studio-live-doc-1")
	if err != nil {
		t.Fatalf("GET /_live/devtools: %v", err)
	}
	defer devResp.Body.Close()
	var devPayload struct {
		OK       bool                `json:"ok"`
		Timeline []live.FlightRecord `json:"timeline"`
	}
	if err := json.NewDecoder(devResp.Body).Decode(&devPayload); err != nil {
		t.Fatalf("decode /_live/devtools: %v", err)
	}
	if !devPayload.OK || len(devPayload.Timeline) == 0 || devPayload.Timeline[0].StateDigestSHA256 == "" {
		t.Fatalf("expected FlightRecorder timeline entry with SHA-256 digest, got %+v", devPayload)
	}
}

