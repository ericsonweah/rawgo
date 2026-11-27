package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/view"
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
	testkit.AddCSRF(t, studio.App.CSRF, badReq)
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
		testkit.AddCSRF(t, studio.App.CSRF, req)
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
		"--user-data-dir="+t.TempDir(),
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--disable-javascript",
		"--dump-dom",
		ts.URL+"/",
	)
	noJSOut, err := noJSCmd.CombinedOutput()
	if err != nil {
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
		"--user-data-dir="+t.TempDir(),
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--virtual-time-budget=10000",
		"--dump-dom",
		ts.URL+"/",
	)
	jsOut, err := jsCmd.CombinedOutput()
	if err != nil {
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

func extractHTMLAttr(markup, attr string) string {
	re := regexp.MustCompile(attr + `="([^"]+)"`)
	m := re.FindStringSubmatch(markup)
	if len(m) < 2 {
		return ""
	}
	return html.UnescapeString(m[1])
}

func TestIsomorphicStudioUpgradeWorkflow1_BladeSDSPALiveAuthOAuthAdminAndNotify(t *testing.T) {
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

	// 1. Verify fluent route catalog & transport inspection across named /studio/... routes.
	catalog := studio.App.InspectAllTransports()
	if !catalog.Valid || len(catalog.HTTPConflicts) > 0 {
		t.Fatalf("expected conflict-free transport route catalog, got valid=%v conflicts=%v errors=%v",
			catalog.Valid, catalog.HTTPConflicts, catalog.ValidationErrors)
	}
	namedFound := map[string]bool{}
	for _, rt := range studio.Routes() {
		if rt.Name != "" {
			namedFound[rt.Name] = true
		}
	}
	for _, wantName := range []string{"studio.workspace", "studio.live.counter", "studio.proposals.store", "studio.proposals.show"} {
		if !namedFound[wantName] {
			t.Fatalf("expected named route %q in StudioApp.Routes(), got %+v", wantName, namedFound)
		}
	}

	// 2. Verify /_view/manifest exposes canonical resources/views/ Blade templates.
	recManifest := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recManifest, httptest.NewRequest(http.MethodGet, "/_view/manifest", nil))
	if recManifest.Code != http.StatusOK {
		t.Fatalf("GET /_view/manifest status=%d body=%s", recManifest.Code, recManifest.Body.String())
	}
	var mf view.ViewManifest
	if err := json.Unmarshal(recManifest.Body.Bytes(), &mf); err != nil {
		t.Fatalf("decode /_view/manifest: %v", err)
	}
	if _, ok := mf.Views["studio/workspace"]; !ok {
		t.Fatalf("expected studio/workspace in /_view/manifest, got keys: %+v", mf.Views)
	}

	// 3. Verify Unified Blade + SDSPA workspace route (full SSR vs partial fragment + null-safe ?-> + <x-badge> + @markdown + lossless $rawgo_type).
	recSSR := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recSSR, httptest.NewRequest(http.MethodGet, "/studio/workspace", nil))
	if recSSR.Code != http.StatusOK {
		t.Fatalf("GET /studio/workspace status=%d body=%s", recSSR.Code, recSSR.Body.String())
	}
	ssrHTML := recSSR.Body.String()
	for _, snippet := range []string{
		"<!DOCTYPE html>",
		"Workspace for Ada Lovelace",
		"Principal Systems Architect",
		`data-badge-tone="success"`,
		"Sovereign Enterprise",
		"USD 2450.00",
		"9007199254740999",
		"Sovereign Studio Charter",
		`href="https://rawgo.dev/runbook"`,
		`data-proposal-slug="unified-blade-sdspa"`,
	} {
		if !strings.Contains(ssrHTML, snippet) {
			t.Fatalf("SSR /studio/workspace missing %q:\n%s", snippet, ssrHTML)
		}
	}
	if strings.Contains(strings.ToLower(ssrHTML), "javascript:alert") {
		t.Fatalf("expected @markdown sanitizer to strip javascript:alert link:\n%s", ssrHTML)
	}

	// Extract and decode portable state JSON to prove lossless $rawgo_type ("money" and "int64") round-trip.
	portableMatch := regexp.MustCompile(`<script id="studio-portable-state" type="application/json">(.*?)</script>`).FindStringSubmatch(ssrHTML)
	if len(portableMatch) < 2 {
		t.Fatalf("missing #studio-portable-state script in SSR HTML")
	}
	rawPortable := strings.ReplaceAll(portableMatch[1], `<\/`, `</`)
	if !strings.Contains(rawPortable, `"$rawgo_type":"money"`) || !strings.Contains(rawPortable, `"$rawgo_type":"int64"`) {
		t.Fatalf("expected lossless $rawgo_type markers in portable state JSON, got %s", rawPortable)
	}
	decodedMap, err := view.DecodePortableState([]byte(rawPortable))
	if err != nil {
		t.Fatalf("DecodePortableState: %v", err)
	}
	decodedMoney, ok := decodedMap["budget"].(view.PortableMoney)
	if !ok || decodedMoney.AmountMinor != 245000 || decodedMoney.Currency != "USD" {
		t.Fatalf("expected lossless PortableMoney(245000, USD), got %#v", decodedMap["budget"])
	}
	if seq, ok := decodedMap["ledgerSequence"].(int64); !ok || seq != 9007199254740999 {
		t.Fatalf("expected lossless int64 9007199254740999, got %#v", decodedMap["ledgerSequence"])
	}

	// Verify null-safe chain {{ $user?->profile?->bio ?? 'No bio' }} when ?nobio=1 AND SDSPA partial navigation.
	reqSDSPA := httptest.NewRequest(http.MethodGet, "/studio/workspace?nobio=1", nil)
	reqSDSPA.Header.Set("X-RawGo-SPA", "1")
	reqSDSPA.Header.Set("X-RawGo-SPA-Layout", "studio-shell")
	reqSDSPA.Header.Set("X-RawGo-SPA-Outlets", "main")
	recSDSPA := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recSDSPA, reqSDSPA)
	if recSDSPA.Code != http.StatusOK || recSDSPA.Header().Get("X-RawGo-SPA-Partial") != "1" {
		t.Fatalf("expected SDSPA partial response (X-RawGo-SPA-Partial=1), got status=%d headers=%v", recSDSPA.Code, recSDSPA.Header())
	}
	if !strings.Contains(recSDSPA.Body.String(), "No bio") || len(recSDSPA.Body.Bytes()) >= len(ssrHTML) {
		t.Fatalf("expected smaller SDSPA partial fragment with null-safe 'No bio', got len=%d vs SSR=%d:\n%s",
			len(recSDSPA.Body.Bytes()), len(ssrHTML), recSDSPA.Body.String())
	}

	// 4. Verify server-authoritative rawgo-live component route (/studio/live-counter) mount + HTTP action execution.
	recLiveMount := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recLiveMount, httptest.NewRequest(http.MethodGet, "/studio/live-counter?workspace_id=ws-alpha", nil))
	if recLiveMount.Code != http.StatusOK {
		t.Fatalf("GET /studio/live-counter status=%d body=%s", recLiveMount.Code, recLiveMount.Body.String())
	}
	liveHTML := recLiveMount.Body.String()
	compID := extractHTMLAttr(liveHTML, `data-live-id`)
	snap := extractHTMLAttr(liveHTML, `data-live-snapshot`)
	csrfTok := extractHTMLAttr(liveHTML, `name="live-csrf" content`)
	if compID == "" || snap == "" || !strings.Contains(liveHTML, "Endorsements: 1") {
		t.Fatalf("unexpected /studio/live-counter mount HTML:\n%s", liveHTML)
	}
	liveCookies := recLiveMount.Result().Cookies()

	actEnvBytes, _ := json.Marshal(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "action",
		ID:        compID,
		Component: "studio-proposal-counter",
		Action:    "Endorse",
		Snapshot:  snap,
		CSRF:      csrfTok,
	})
	reqLiveAct := httptest.NewRequest(http.MethodPost, "/_live/action", bytes.NewReader(actEnvBytes))
	reqLiveAct.Header.Set("Content-Type", "application/json")
	reqLiveAct.Header.Set("X-Requested-With", "XMLHttpRequest")
	reqLiveAct.Header.Set("X-CSRF-Token", csrfTok)
	for _, ck := range liveCookies {
		reqLiveAct.AddCookie(ck)
	}
	recLiveAct := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recLiveAct, reqLiveAct)
	if recLiveAct.Code != http.StatusOK || !strings.Contains(recLiveAct.Body.String(), "Endorsements: 2") {
		t.Fatalf("POST /_live/action status=%d body=%s", recLiveAct.Code, recLiveAct.Body.String())
	}

	// 5. Starter Auth + OIDC Discovery + Sanctum PAT + OAuth2 PKCE S256 flow.
	recOIDC := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recOIDC, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	if recOIDC.Code != http.StatusOK || !strings.Contains(recOIDC.Body.String(), "https://auth.studio.rawgo.local") {
		t.Fatalf("GET /.well-known/openid-configuration status=%d body=%s", recOIDC.Code, recOIDC.Body.String())
	}

	regBody, _ := json.Marshal(map[string]any{
		"email":        "grace@studio.example",
		"password":     "CompilerQueen!2026#Secure",
		"display_name": "Grace Hopper",
		"tenant_id":    "tenant_navy",
	})
	reqReg := httptest.NewRequest(http.MethodPost, "/auth/register", bytes.NewReader(regBody))
	reqReg.Header.Set("Content-Type", "application/json")
	reqReg.Header.Set("X-Requested-With", "XMLHttpRequest")
	testkit.AddCSRF(t, studio.App.CSRF, reqReg)
	recReg := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recReg, reqReg)
	if recReg.Code != http.StatusCreated {
		t.Fatalf("POST /auth/register status=%d body=%s", recReg.Code, recReg.Body.String())
	}
	var regResp struct {
		AccountID string `json:"account_id"`
	}
	_ = json.Unmarshal(recReg.Body.Bytes(), &regResp)
	authCookies := recReg.Result().Cookies()

	// Wait for verification email in MailCapture and complete signed email verification.
	var verifyURL string
	for range 50 {
		for _, m := range studio.App.MailCapture.SentMessages() {
			txt := m.Message.TextBody
			if txt == "" {
				txt = m.RawMIME
			}
			for _, field := range strings.Fields(txt) {
				if strings.Contains(field, "/auth/email/verify?") {
					verifyURL = strings.Trim(strings.TrimSpace(field), "<>\"'()")
					break
				}
			}
		}
		if verifyURL != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if verifyURL == "" {
		t.Fatalf("expected signed /auth/email/verify link in MailCapture")
	}
	parsedVerify, err := url.Parse(verifyURL)
	if err != nil {
		t.Fatalf("url.Parse verify link: %v", err)
	}
	recVer := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recVer, httptest.NewRequest(http.MethodGet, parsedVerify.RequestURI(), nil))
	if recVer.Code != http.StatusOK {
		t.Fatalf("GET /auth/email/verify status=%d body=%s", recVer.Code, recVer.Body.String())
	}

	// Issue a read-only Sanctum PAT ("studio:read") and verify POST /studio/proposals rejects with 403 TokenCan.
	patReadBody, _ := json.Marshal(map[string]any{
		"name":   "studio-reader",
		"scopes": []string{"studio:read"},
	})
	reqPATRead := httptest.NewRequest(http.MethodPost, "/api/auth/tokens", bytes.NewReader(patReadBody))
	reqPATRead.Header.Set("Content-Type", "application/json")
	reqPATRead.Header.Set("X-Requested-With", "XMLHttpRequest")
	testkit.AddCSRF(t, studio.App.CSRF, reqPATRead)
	for _, ck := range authCookies {
		reqPATRead.AddCookie(ck)
	}
	recPATRead := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recPATRead, reqPATRead)
	if recPATRead.Code != http.StatusCreated {
		t.Fatalf("issue read PAT status=%d body=%s", recPATRead.Code, recPATRead.Body.String())
	}
	var patRead struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(recPATRead.Body.Bytes(), &patRead)

	propCreateBody, _ := json.Marshal(map[string]any{
		"title":        "Zero-Copy Ledger Sync",
		"slug":         "zero-copy-ledger-sync",
		"author_email": "grace@studio.example",
		"category":     "persistence",
		"priority":     2,
		"budget_cents": 380000,
	})
	attachCSRF := func(req *http.Request) {
		req.Header.Set("X-CSRF-Token", csrfTok)
		for _, ck := range liveCookies {
			if strings.Contains(strings.ToLower(ck.Name), "csrf") {
				req.AddCookie(ck)
			}
		}
	}

	reqDeniedWrite := httptest.NewRequest(http.MethodPost, "/studio/proposals", bytes.NewReader(propCreateBody))
	reqDeniedWrite.Header.Set("Content-Type", "application/json")
	reqDeniedWrite.Header.Set("Authorization", "Bearer "+patRead.Token)
	attachCSRF(reqDeniedWrite)
	recDeniedWrite := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recDeniedWrite, reqDeniedWrite)
	if recDeniedWrite.Code != http.StatusForbidden {
		t.Fatalf("expected 403 INSUFFICIENT_SCOPE for studio:read PAT on POST /studio/proposals, got %d", recDeniedWrite.Code)
	}

	// Complete OAuth2 PKCE S256 flow for studio-spa-client with studio:read + studio:write scopes.
	redirectURI := "http://127.0.0.1:8095/studio/oauth/callback"
	verifier := "grace-hopper-pkce-s256-verifier-rawgo-studio-2026-abcdef"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authzQ := url.Values{
		"response_type":         {"code"},
		"client_id":             {"studio-spa-client"},
		"redirect_uri":          {redirectURI},
		"scope":                 {"openid profile email studio:read studio:write"},
		"state":                 {"st_studio_1"},
		"nonce":                 {"nc_studio_1"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"consent":               {"approve"},
	}
	reqAuthz := httptest.NewRequest(http.MethodPost, "/oauth/authorize?"+authzQ.Encode(), nil)
	reqAuthz.Header.Set("Authorization", "Bearer "+patRead.Token)
	recAuthz := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recAuthz, reqAuthz)
	if recAuthz.Code != http.StatusFound && recAuthz.Code != http.StatusSeeOther {
		t.Fatalf("POST /oauth/authorize status=%d body=%s", recAuthz.Code, recAuthz.Body.String())
	}
	locURL, _ := url.Parse(recAuthz.Header().Get("Location"))
	code := locURL.Query().Get("code")
	if code == "" {
		t.Fatalf("missing OAuth2 code in Location=%q", recAuthz.Header().Get("Location"))
	}

	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {"studio-spa-client"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	reqTok := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	reqTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recTok := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recTok, reqTok)
	if recTok.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token status=%d body=%s", recTok.Code, recTok.Body.String())
	}
	var oauthTok struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	_ = json.Unmarshal(recTok.Body.Bytes(), &oauthTok)
	if oauthTok.AccessToken == "" || oauthTok.IDToken == "" {
		t.Fatalf("missing access_token or id_token: %s", recTok.Body.String())
	}

	// Now POST /studio/proposals with studio:write OAuth2 token succeeds (201 Created), dispatches Markdown mail + inbox notification,
	// and GET /studio/proposals/prop_zero-copy-ledger-sync resolves bound model.
	reqWriteOK := httptest.NewRequest(http.MethodPost, "/studio/proposals", bytes.NewReader(propCreateBody))
	reqWriteOK.Header.Set("Content-Type", "application/json")
	reqWriteOK.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	attachCSRF(reqWriteOK)
	recWriteOK := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recWriteOK, reqWriteOK)
	if recWriteOK.Code != http.StatusCreated {
		t.Fatalf("POST /studio/proposals status=%d body=%s", recWriteOK.Code, recWriteOK.Body.String())
	}
	var commitRes StudioHybridCommitResult
	if err := json.Unmarshal(recWriteOK.Body.Bytes(), &commitRes); err != nil {
		t.Fatalf("decode StudioHybridCommitResult: %v", err)
	}
	if commitRes.Proposal.ID != "prop_zero-copy-ledger-sync" || !strings.Contains(commitRes.MarkdownPreview, "Proposal Committed: Zero-Copy Ledger Sync") {
		t.Fatalf("unexpected commit result: %+v", commitRes)
	}

	reqShow := httptest.NewRequest(http.MethodGet, "/studio/proposals/prop_zero-copy-ledger-sync", nil)
	reqShow.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recShow := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recShow, reqShow)
	if recShow.Code != http.StatusOK || !strings.Contains(recShow.Body.String(), "Zero-Copy Ledger Sync") {
		t.Fatalf("GET /studio/proposals/:proposalID status=%d body=%s", recShow.Code, recShow.Body.String())
	}

	// Verify NotificationInbox contains Grace's staged proposal notification.
	reqInbox := httptest.NewRequest(http.MethodGet, "/api/notifications/inbox", nil)
	reqInbox.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recInbox := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recInbox, reqInbox)
	if recInbox.Code != http.StatusOK || !strings.Contains(recInbox.Body.String(), "notif_prop_zero-copy-ledger-sync") {
		t.Fatalf("GET /api/notifications/inbox status=%d body=%s", recInbox.Code, recInbox.Body.String())
	}

	// Verify authorized PublishRealtimeUpdate blocks cross-user topic and allows Grace's own user topic.
	rtForbidden, _ := json.Marshal(map[string]any{
		"topic":   "user:someone_else",
		"event":   "studio.proposal.updated",
		"payload": map[string]any{"id": commitRes.Proposal.ID},
	})
	reqRTForbidden := httptest.NewRequest(http.MethodPost, "/studio/realtime/publish", bytes.NewReader(rtForbidden))
	reqRTForbidden.Header.Set("Content-Type", "application/json")
	reqRTForbidden.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	attachCSRF(reqRTForbidden)
	recRTForbidden := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recRTForbidden, reqRTForbidden)
	if recRTForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-user realtime publish, got %d", recRTForbidden.Code)
	}

	rtAllowed, _ := json.Marshal(map[string]any{
		"topic":   "user:" + regResp.AccountID,
		"event":   "studio.proposal.updated",
		"payload": map[string]any{"id": commitRes.Proposal.ID},
	})
	reqRTAllowed := httptest.NewRequest(http.MethodPost, "/studio/realtime/publish", bytes.NewReader(rtAllowed))
	reqRTAllowed.Header.Set("Content-Type", "application/json")
	reqRTAllowed.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	attachCSRF(reqRTAllowed)
	recRTAllowed := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recRTAllowed, reqRTAllowed)
	if recRTAllowed.Code != http.StatusOK {
		t.Fatalf("expected 200 on own-user realtime publish, got %d body=%s", recRTAllowed.Code, recRTAllowed.Body.String())
	}

	// 6. Permission-scoped AdminResourceRegistry ("studio_proposals"): 403 before grant -> grant -> strip secret fields -> audited approve action -> confirm=true delete.
	adminPayload, _ := json.Marshal(map[string]any{
		"title":           "Compiler Assisted Routing",
		"slug":            "compiler-routing",
		"author_email":    "grace@studio.example",
		"category":        "DX",
		"priority":        1,
		"status":          "pending_review",
		"budget_cents":    195000,
		"internal_secret": "should-never-persist",
	})
	reqAdmDenied := httptest.NewRequest(http.MethodPost, "/admin/api/resources/studio_proposals", bytes.NewReader(adminPayload))
	reqAdmDenied.Header.Set("Content-Type", "application/json")
	reqAdmDenied.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recAdmDenied := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recAdmDenied, reqAdmDenied)
	if recAdmDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before granting admin.studio_proposals, got %d", recAdmDenied.Code)
	}

	if err := studio.GrantStudioAdminRole(ctx, regResp.AccountID, "tenant_navy"); err != nil {
		t.Fatalf("GrantStudioAdminRole: %v", err)
	}

	reqAdmCreate := httptest.NewRequest(http.MethodPost, "/admin/api/resources/studio_proposals", bytes.NewReader(adminPayload))
	reqAdmCreate.Header.Set("Content-Type", "application/json")
	reqAdmCreate.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recAdmCreate := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recAdmCreate, reqAdmCreate)
	if recAdmCreate.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/resources/studio_proposals status=%d body=%s", recAdmCreate.Code, recAdmCreate.Body.String())
	}
	var createdAdmin struct {
		Item map[string]any `json:"item"`
	}
	_ = json.Unmarshal(recAdmCreate.Body.Bytes(), &createdAdmin)
	adminItemID, _ := createdAdmin.Item["id"].(string)
	if _, leaked := createdAdmin.Item["internal_secret"]; leaked {
		t.Fatalf("disallowed field internal_secret leaked through AdminResource allowlist: %+v", createdAdmin.Item)
	}

	// Execute custom audited "approve" action.
	approveBody, _ := json.Marshal(map[string]any{"note": "Approved for Q4 release"})
	reqApprove := httptest.NewRequest(http.MethodPost, "/admin/api/resources/studio_proposals/"+adminItemID+"/actions/approve", bytes.NewReader(approveBody))
	reqApprove.Header.Set("Content-Type", "application/json")
	reqApprove.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recApprove := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recApprove, reqApprove)
	if recApprove.Code != http.StatusOK || !strings.Contains(recApprove.Body.String(), `"approved"`) {
		t.Fatalf("POST custom action approve status=%d body=%s", recApprove.Code, recApprove.Body.String())
	}

	// Destructive delete requires confirm=true.
	reqDelNoConfirm := httptest.NewRequest(http.MethodDelete, "/admin/api/resources/studio_proposals/"+adminItemID, nil)
	reqDelNoConfirm.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recDelNoConfirm := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recDelNoConfirm, reqDelNoConfirm)
	if recDelNoConfirm.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 without confirm=true, got %d", recDelNoConfirm.Code)
	}
	reqDelConfirm := httptest.NewRequest(http.MethodDelete, "/admin/api/resources/studio_proposals/"+adminItemID+"?confirm=true", nil)
	reqDelConfirm.Header.Set("Authorization", "Bearer "+oauthTok.AccessToken)
	recDelConfirm := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recDelConfirm, reqDelConfirm)
	if recDelConfirm.Code != http.StatusOK {
		t.Fatalf("DELETE with confirm=true status=%d body=%s", recDelConfirm.Code, recDelConfirm.Body.String())
	}

	// Verify MailCapture captured the staged Markdown email with branded layout.
	foundMarkdownMail := false
	for range 40 {
		for _, msg := range studio.App.MailCapture.SentMessages() {
			if strings.Contains(msg.Message.Subject, "Zero-Copy Ledger Sync") &&
				strings.Contains(msg.Message.HTMLBody, "RawGo Isomorphic Studio") {
				foundMarkdownMail = true
				break
			}
		}
		if foundMarkdownMail {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundMarkdownMail {
		var subjects []string
		for _, m := range studio.App.MailCapture.SentMessages() {
			subjects = append(subjects, m.Message.Subject)
		}
		t.Fatalf("expected branded Markdown mail in MailCapture, got subjects=%v", subjects)
	}
	_ = mail.DefaultMailLayout()
}

func TestIsomorphicStudioUpgradeWorkflow2_HybridSQLiteRawMongoChangesetPlanReconcileAndQueue(t *testing.T) {
	ctx := context.Background()
	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	dataDir := t.TempDir()
	studio, err := NewStudioApp(ctx, dataDir, miniMongo.URI())
	if err != nil {
		t.Fatalf("NewStudioApp: %v", err)
	}
	if err := studio.App.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	// 1. Typed store.Changeset[StudioHybridProposal] rejects guarded internal_secret with ErrMassAssignmentBlocked.
	_, err = studio.CommitHybridProposal(ctx, "default", "architect-studio", map[string]any{
		"title":           "Guarded Smuggling Attempt",
		"slug":            "guarded-smuggling",
		"author_email":    "eve@studio.example",
		"internal_secret": "injected-root-token",
	}, false)
	if !errors.Is(err, store.ErrMassAssignmentBlocked) {
		t.Fatalf("expected store.ErrMassAssignmentBlocked for internal_secret, got %v", err)
	}

	// 2. Verify SQLite EXPLAIN QUERY PLAN uses idx_studio_hybrid_tenant_status and store.StoreQueryPlan uses secondary index.
	recPlan := httptest.NewRecorder()
	studio.App.Router.ServeHTTP(recPlan, httptest.NewRequest(http.MethodGet, "/studio/query-plan?tenant_id=default&status=published", nil))
	if recPlan.Code != http.StatusOK {
		t.Fatalf("GET /studio/query-plan status=%d body=%s", recPlan.Code, recPlan.Body.String())
	}
	if !strings.Contains(recPlan.Body.String(), "idx_studio_hybrid_tenant_status") {
		t.Fatalf("expected SQLite EXPLAIN QUERY PLAN to reference idx_studio_hybrid_tenant_status, got: %s", recPlan.Body.String())
	}

	// 3. Rolled-back SQLite transaction (simulateAbort=true) leaves zero uncommitted SQLite rows, zero pending outbox rows, and zero AfterCommitCount.
	beforeAfterCommit := studio.AfterCommitCount.Load()
	_, err = studio.CommitHybridProposal(ctx, "default", "architect-studio", map[string]any{
		"title":        "Aborted Proposal",
		"slug":         "aborted-proposal",
		"author_email": "architect@rawgo.dev",
		"category":     "persistence",
		"priority":     2,
		"budget_cents": 120000,
	}, true)
	if err == nil {
		t.Fatalf("expected error when simulateAbort=true")
	}
	if studio.AfterCommitCount.Load() != beforeAfterCommit {
		t.Fatalf("expected AfterCommitCount unchanged on SQLite rollback, got %d vs %d", studio.AfterCommitCount.Load(), beforeAfterCommit)
	}
	abortedRow, err := studio.loadHybridProposalByID(ctx, "default", "prop_aborted-proposal")
	if err != nil || abortedRow != nil {
		t.Fatalf("expected rolled-back proposal to be absent in SQLite, got row=%+v err=%v", abortedRow, err)
	}
	emptyFlush, err := studio.FlushHybridOutboxOnce(ctx)
	if err != nil || emptyFlush.ExaminedCount != 0 || emptyFlush.RelayedCount != 0 {
		t.Fatalf("expected 0 pending outbox rows after rollback, got %+v err=%v", emptyFlush, err)
	}

	// 4. Commit authoritative proposal -> FlushHybridOutboxOnce -> rawmongo projection -> idempotent repeat flush.
	committed, err := studio.CommitHybridProposal(ctx, "default", "architect-studio", map[string]any{
		"title":        "Hybrid Transactional Outbox",
		"slug":         "hybrid-tx-outbox",
		"author_email": "architect@rawgo.dev",
		"category":     "persistence",
		"priority":     1,
		"budget_cents": 510000,
		"status":       "published",
	}, false)
	if err != nil {
		t.Fatalf("CommitHybridProposal: %v", err)
	}
	if studio.AfterCommitCount.Load() != beforeAfterCommit+1 {
		t.Fatalf("expected AfterCommitCount=%d after commit, got %d", beforeAfterCommit+1, studio.AfterCommitCount.Load())
	}

	flush1, err := studio.FlushHybridOutboxOnce(ctx)
	if err != nil || flush1.RelayedCount != 1 {
		t.Fatalf("expected 1 relayed outbox entry on first flush, got %+v err=%v", flush1, err)
	}
	flush2, err := studio.FlushHybridOutboxOnce(ctx)
	if err != nil || flush2.RelayedCount != 0 {
		t.Fatalf("expected idempotent 0 relayed entries on second flush, got %+v err=%v", flush2, err)
	}

	// Verify rawmongo read-model document matches SQLite authoritative state.
	projColl := studio.App.MongoDB.Collection("studio_hybrid_projections")
	var projDoc rawmongo.M
	if err := projColl.FindOne(ctx, rawmongo.M{"_id": committed.Proposal.ID}).Decode(&projDoc); err != nil {
		t.Fatalf("FindOne rawmongo projection: %v", err)
	}
	if projDoc["title"] != "Hybrid Transactional Outbox" {
		t.Fatalf("unexpected rawmongo projection: %+v", projDoc)
	}

	// 5. Simulate read-model drift & orphan in rawmongo -> detect via ReconcileHybridProjections(false) -> repair via ReconcileHybridProjections(true).
	if _, err := projColl.UpdateOne(ctx, rawmongo.M{"_id": committed.Proposal.ID}, rawmongo.M{"$set": rawmongo.M{"status": "corrupted_drift"}}); err != nil {
		t.Fatalf("corrupt projection: %v", err)
	}
	if _, err := projColl.InsertOne(ctx, rawmongo.M{"_id": "prop_orphan_ghost", "title": "Orphaned Ghost"}); err != nil {
		t.Fatalf("insert orphan projection: %v", err)
	}

	driftCheck, err := studio.ReconcileHybridProjections(ctx, false)
	if err != nil {
		t.Fatalf("ReconcileHybridProjections(false): %v", err)
	}
	if driftCheck.Converged || len(driftCheck.DriftedIDs) != 1 || len(driftCheck.OrphanIDs) != 1 {
		t.Fatalf("expected 1 drifted + 1 orphan before repair, got %+v", driftCheck)
	}

	repaired, err := studio.ReconcileHybridProjections(ctx, true)
	if err != nil {
		t.Fatalf("ReconcileHybridProjections(true): %v", err)
	}
	if !repaired.Converged || repaired.RepairedCount < 2 {
		t.Fatalf("expected full repair convergence (RepairedCount >= 2), got %+v", repaired)
	}

	postCheck, err := studio.ReconcileHybridProjections(ctx, false)
	if err != nil || !postCheck.Converged {
		t.Fatalf("expected post-repair Converged=true, got %+v err=%v", postCheck, err)
	}

	// 6. Verify durable background queue execution in StudioApp AND WAL crash/reopen recovery on disk.
	foundIndexed := false
	for range 50 {
		for _, slug := range studio.CompletedQueueJobs() {
			if slug == "hybrid-tx-outbox" {
				foundIndexed = true
				break
			}
		}
		if foundIndexed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundIndexed {
		t.Fatalf("expected background queue worker to process 'hybrid-tx-outbox', got %v", studio.CompletedQueueJobs())
	}

	// Verify durable queue WAL persistence + recovery across close & reopen without worker loss.
	walPath := filepath.Join(t.TempDir(), "studio_recovery.wal")
	q1, err := queue.New(queue.Options{
		StoragePath: walPath,
	})
	if err != nil {
		t.Fatalf("queue.New(q1): %v", err)
	}
	// Enqueue before starting workers, then close handle to simulate restart before worker pickup.
	persistedJob, err := q1.Enqueue(ctx, queue.Job{
		Type:           "studio.proposal.recover",
		IdempotencyKey: "recover_idem_1",
		Payload:        map[string]string{"slug": "recovered-after-restart"},
	})
	if err != nil {
		t.Fatalf("q1.Enqueue: %v", err)
	}
	if err := q1.Shutdown(ctx); err != nil {
		t.Fatalf("q1.Shutdown: %v", err)
	}

	recoveredCh := make(chan string, 1)
	q2, err := queue.New(queue.Options{
		StoragePath:  walPath,
		PollInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("queue.New(q2): %v", err)
	}
	q2.Register("studio.proposal.recover", func(_ context.Context, j queue.Job) error {
		if j.ID == persistedJob.ID {
			recoveredCh <- j.Payload["slug"]
		}
		return nil
	})
	q2.StartWorkers(ctx, 1)
	defer func() { _ = q2.Shutdown(ctx) }()

	select {
	case gotSlug := <-recoveredCh:
		if gotSlug != "recovered-after-restart" {
			t.Fatalf("unexpected recovered job slug %q", gotSlug)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for reopened queue WAL to execute persisted job %s", persistedJob.ID)
	}
}

func TestIsomorphicStudioExportOpsBundleAndHotBackupPrune(t *testing.T) {
	ctx := context.Background()
	bundleDir := filepath.Join(t.TempDir(), "studio-ops-bundle")
	res, pub, err := ExportOpsBundle(bundleDir)
	if err != nil {
		t.Fatalf("ExportOpsBundle: %v", err)
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pub); err != nil {
		t.Fatalf("VerifyProductionBundle: %v", err)
	}
	unitBytes, err := os.ReadFile(res.SystemdUnitPath)
	if err != nil {
		t.Fatalf("read systemd unit: %v", err)
	}
	if !strings.Contains(string(unitBytes), "NoNewPrivileges=yes") || !strings.Contains(string(unitBytes), "ProtectSystem=strict") {
		t.Fatalf("expected hardened systemd unit directives, got:\n%s", string(unitBytes))
	}

	// Verify scheduled SQLite online hot backup + retention pruning on StudioApp.
	studio, err := NewStudioApp(ctx, t.TempDir(), "")
	if err != nil {
		t.Fatalf("NewStudioApp: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	backupDir := filepath.Join(t.TempDir(), "backups")
	for i := 0; i < 4; i++ {
		_, pruneRes, bErr := studio.App.SQLite.BackupAndPrune(ctx, filepath.Join(studio.App.DataDir, "studio_hybrid.sqlite"), backupDir, 2)
		if bErr != nil {
			t.Fatalf("BackupAndPrune(%d): %v", i, bErr)
		}
		if i >= 2 && len(pruneRes.Retained) != 2 {
			t.Fatalf("expected BackupAndPrune keepLast=2 to retain 2 snapshots, got %+v", pruneRes)
		}
	}
}
