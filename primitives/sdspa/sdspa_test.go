package sdspa_test

import (
	"bufio"
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/sdspa"
)

func TestHTML5ScannerAndPartialExtraction(t *testing.T) {
	rawDoc := `<!DOCTYPE html>
<html lang="en-US" data-sdspa="true" data-sdspa-layout="workspace">
<head>
  <meta charset="utf-8">
  <title>Incidents &amp; Alerts — RawGo</title>
  <meta name="description" content="Live incident queue">
  <meta property="og:title" content="Incidents">
  <link rel="canonical" href="https://ops.example/incidents">
  <link rel="stylesheet" href="/static/app.css">
  <link rel="stylesheet" href="/static/incidents.css" data-sdspa-required="true">
  <script src="/_sdspa/client.js" defer></script>
  <script src="/static/incidents-page.js" defer></script>
  <script>
    // Raw text with deceptive closing tags inside JS string literal:
    const fakeMarkup = "</main></div></body></html>";
    if (1 < 2 && 3 > 1) { console.log(fakeMarkup); }
  </script>
</head>
<body>
  <!-- Persistent global navigation outside outlet -->
  <header id="shell-nav" data-sdspa-permanent="shell-nav">
    <nav><a href="/overview">Overview</a><a href="/incidents">Incidents</a></nav>
  </header>
  <aside data-sdspa-outlet="sidebar">
    <ul><li>Open (4)</li><li>Resolved (19)</li></ul>
  </aside>
  <main data-sdspa-outlet="main">
    <h1>Incidents &amp; Alerts</h1>
    <img src="/logo.png" alt="Logo">
    <br>
    <textarea name="notes"><div>raw textarea content</div></textarea>
    <p>Active queue items.</p>
  </main>
  <template data-sdspa-oob="#notif-badge" data-sdspa-swap="innerHTML"><span>4</span></template>
</body>
</html>`

	doc := sdspa.AnalyzeHTML(rawDoc)
	if !doc.IsFullDocument {
		t.Fatalf("expected IsFullDocument=true")
	}
	if doc.Lang != "en-US" {
		t.Fatalf("expected Lang=en-US, got %q", doc.Lang)
	}
	if doc.Layout != "workspace" {
		t.Fatalf("expected Layout=workspace, got %q", doc.Layout)
	}
	if doc.Title != "Incidents & Alerts — RawGo" {
		t.Fatalf("unexpected Title: %q", doc.Title)
	}
	if doc.CanonicalURL != "https://ops.example/incidents" {
		t.Fatalf("unexpected CanonicalURL: %q", doc.CanonicalURL)
	}
	if len(doc.Stylesheets) != 2 {
		t.Fatalf("expected 2 stylesheets, got %d", len(doc.Stylesheets))
	}
	if len(doc.Scripts) != 2 {
		t.Fatalf("expected 2 external scripts, got %d", len(doc.Scripts))
	}
	if len(doc.Outlets) != 2 {
		t.Fatalf("expected 2 outlets (sidebar, main), got %d", len(doc.Outlets))
	}
	if !strings.Contains(doc.Outlets["main"].InnerHTML, "Active queue items.") {
		t.Fatalf("main outlet truncated early by inline script or textarea: %s", doc.Outlets["main"].InnerHTML)
	}
	if len(doc.OOB) != 1 || doc.OOB[0].Target != "#notif-badge" || doc.OOB[0].Swap != sdspa.SwapInner {
		t.Fatalf("unexpected OOB extraction: %+v", doc.OOB)
	}

	partial, ok := sdspa.BuildPartialHTML(doc, []string{"main"})
	if !ok {
		t.Fatalf("expected BuildPartialHTML to succeed for requested outlet 'main'")
	}
	if strings.Contains(partial, "shell-nav") || strings.Contains(partial, `data-sdspa-outlet="sidebar"`) {
		t.Fatalf("expected partial HTML to omit shell-nav and unrequested sidebar outlet, got:\n%s", partial)
	}
	for _, want := range []string{
		`data-sdspa-partial="1"`,
		`<title>Incidents &amp; Alerts — RawGo</title>`,
		`<link rel="canonical" href="https://ops.example/incidents">`,
		`<script src="/static/incidents-page.js" defer></script>`,
		`<main data-sdspa-outlet="main">`,
		`<template data-sdspa-oob="#notif-badge" data-sdspa-swap="innerHTML"><span>4</span></template>`,
	} {
		if !strings.Contains(partial, want) {
			t.Errorf("partial HTML missing %q:\n%s", want, partial)
		}
	}
}

func TestEngineWrapFullVsPartialLayoutMismatchAndStreaming(t *testing.T) {
	var events []sdspa.NavigationEvent
	var evMu sync.Mutex

	eng, err := sdspa.NewEngine(sdspa.Config{
		Version:              "2026.11.02",
		MaxBufferedHTMLBytes: 8192,
		Hooks: sdspa.InstrumentationHooks{
			OnRequest: func(ev sdspa.NavigationEvent) {
				evMu.Lock()
				events = append(events, ev)
				evMu.Unlock()
			},
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	chromeFiller := strings.Repeat("<span>persistent navigation chrome </span>", 40)
	mux := http.NewServeMux()
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="app"><head><title>Dashboard</title></head><body><header>%s</header><main data-sdspa-outlet="main"><h1>Dashboard Overview</h1></main></body></html>`, chromeFiller)
	})
	mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="admin"><head><title>Admin Console</title></head><body><aside>Admin Menu</aside><main data-sdspa-outlet="main"><h1>Admin Settings</h1></main></body></html>`)
	})
	mux.HandleFunc("/huge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><body><main data-sdspa-outlet="main">`))
		_, _ = w.Write([]byte(strings.Repeat("X", 16384))) // > MaxBufferedHTMLBytes (8192)
		_, _ = w.Write([]byte(`</main></body></html>`))
	})

	handler := eng.Wrap(mux)

	// 1. Ordinary full-page request (no X-RawGo-SPA header, e.g. crawler or JS disabled)
	recFull := httptest.NewRecorder()
	reqFull := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	handler.ServeHTTP(recFull, reqFull)
	if recFull.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", recFull.Code)
	}
	if recFull.Header().Get(sdspa.HeaderExtracted) != "" {
		t.Fatalf("full-page request must not be partial-extracted")
	}
	if !strings.Contains(recFull.Body.String(), chromeFiller) {
		t.Fatalf("full-page response missing outer header chrome")
	}
	if !strings.Contains(recFull.Header().Get("Vary"), sdspa.HeaderSPA) {
		t.Fatalf("missing Vary header on full-page response: %q", recFull.Header().Get("Vary"))
	}

	// 2. Same-layout SDSPA navigation -> automatically reduced to partial payload!
	recSPA := httptest.NewRecorder()
	reqSPA := httptest.NewRequest(http.MethodGet, "/dashboard?tab=metrics", nil)
	reqSPA.Header.Set(sdspa.HeaderSPA, "1")
	reqSPA.Header.Set(sdspa.HeaderLayout, "app")
	reqSPA.Header.Set(sdspa.HeaderOutlets, "main")
	reqSPA.Header.Set(sdspa.HeaderVersion, "2026.11.02")
	handler.ServeHTTP(recSPA, reqSPA)

	if recSPA.Header().Get(sdspa.HeaderExtracted) != "1" {
		t.Fatalf("expected X-RawGo-SPA-Partial=1, got %q", recSPA.Header().Get(sdspa.HeaderExtracted))
	}
	if recSPA.Header().Get(sdspa.HeaderURL) != "/dashboard?tab=metrics" {
		t.Fatalf("unexpected X-RawGo-SPA-URL: %q", recSPA.Header().Get(sdspa.HeaderURL))
	}
	if recSPA.Header().Get(sdspa.HeaderTitle) != "Dashboard" {
		t.Fatalf("unexpected X-RawGo-SPA-Title: %q", recSPA.Header().Get(sdspa.HeaderTitle))
	}
	if strings.Contains(recSPA.Body.String(), chromeFiller) {
		t.Fatalf("expected outer chrome filler to be stripped from partial response")
	}
	if len(recSPA.Body.Bytes()) >= len(recFull.Body.Bytes()) {
		t.Fatalf("expected partial response (%d B) < full response (%d B)", len(recSPA.Body.Bytes()), len(recFull.Body.Bytes()))
	}

	// 3. Cross-layout SDSPA navigation (app -> admin) -> returns full document so client swaps layout!
	recCross := httptest.NewRecorder()
	reqCross := httptest.NewRequest(http.MethodGet, "/admin", nil)
	reqCross.Header.Set(sdspa.HeaderSPA, "1")
	reqCross.Header.Set(sdspa.HeaderLayout, "app")
	reqCross.Header.Set(sdspa.HeaderOutlets, "main")
	handler.ServeHTTP(recCross, reqCross)
	if recCross.Header().Get(sdspa.HeaderExtracted) != "" {
		t.Fatalf("cross-layout navigation should return full document, got partial")
	}
	if !strings.Contains(recCross.Body.String(), "Admin Menu") {
		t.Fatalf("expected full Admin layout to be preserved")
	}

	// 4. Oversized HTML response (> MaxBufferedHTMLBytes) streams cleanly without truncation
	recHuge := httptest.NewRecorder()
	reqHuge := httptest.NewRequest(http.MethodGet, "/huge", nil)
	reqHuge.Header.Set(sdspa.HeaderSPA, "1")
	handler.ServeHTTP(recHuge, reqHuge)
	if recHuge.Code != http.StatusOK || len(recHuge.Body.String()) < 16384 {
		t.Fatalf("oversized streaming response truncated: status=%d len=%d", recHuge.Code, len(recHuge.Body.String()))
	}

	st := eng.Stats()
	if st.FragmentExtractions == 0 || st.BytesSavedByFragments == 0 {
		t.Fatalf("expected positive FragmentExtractions and BytesSavedByFragments, got %+v", st)
	}
	evMu.Lock()
	evCount := len(events)
	evMu.Unlock()
	if evCount != 4 {
		t.Fatalf("expected 4 telemetry events, got %d", evCount)
	}
}

func TestRenderPageSkipsShellOnSameLayoutNavigation(t *testing.T) {
	eng, err := sdspa.NewEngine(sdspa.Config{Version: "v1", DefaultLayout: "shell"})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	var shellRenders atomic.Int32
	serve := func(w http.ResponseWriter, r *http.Request) {
		_ = eng.RenderPage(w, r, sdspa.Page{
			Title:  "Projects",
			Layout: "shell",
			ShellFunc: func(outlets map[string]template.HTML, headExtra template.HTML) (string, error) {
				shellRenders.Add(1)
				return fmt.Sprintf(`<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="shell"><head><title>Projects</title>%s%s</head><body><nav>Heavy Shell</nav><main data-sdspa-outlet="main">%s</main></body></html>`,
					eng.HeadHTML(""), headExtra, outlets["main"]), nil
			},
			Outlets: map[string]string{
				"main": `<h1>All Projects</h1>`,
			},
			OOB: []sdspa.OOBSwap{
				{Target: "#project-count", Mode: sdspa.SwapInner, HTML: "12"},
			},
		})
	}

	// Initial load renders shell
	rec1 := httptest.NewRecorder()
	serve(rec1, httptest.NewRequest(http.MethodGet, "/projects", nil))
	if shellRenders.Load() != 1 || !strings.Contains(rec1.Body.String(), "Heavy Shell") {
		t.Fatalf("expected initial load to invoke ShellFunc once, got %d", shellRenders.Load())
	}

	// Same-layout SDSPA navigation skips ShellFunc completely!
	req2 := httptest.NewRequest(http.MethodGet, "/projects?page=2", nil)
	req2.Header.Set(sdspa.HeaderSPA, "1")
	req2.Header.Set(sdspa.HeaderLayout, "shell")
	req2.Header.Set(sdspa.HeaderVersion, "v1")
	rec2 := httptest.NewRecorder()
	serve(rec2, req2)
	if shellRenders.Load() != 1 {
		t.Fatalf("expected ShellFunc to be skipped on same-layout SDSPA request, calls=%d", shellRenders.Load())
	}
	if rec2.Header().Get(sdspa.HeaderExtracted) != "1" || strings.Contains(rec2.Body.String(), "Heavy Shell") {
		t.Fatalf("expected partial response without Heavy Shell, got:\n%s", rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), `data-sdspa-oob="#project-count"`) {
		t.Fatalf("expected OOB template in partial response")
	}
}

func TestSecurityBoundariesRedirectsVersionSkewAuthCacheAndAssets(t *testing.T) {
	eng, err := sdspa.NewEngine(sdspa.Config{
		Version: "release-42",
		IsAuthenticated: func(r *http.Request) bool {
			return r.Header.Get("X-Test-User") != ""
		},
		SessionEpochProvider: func(r *http.Request) string {
			u := r.Header.Get("X-Test-User")
			if u == "" {
				return "guest"
			}
			return "user:" + u
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	// 1. ValidateSafeNavigationURL blocks dangerous schemes & open redirects
	req := httptest.NewRequest(http.MethodGet, "http://app.example/home", nil)
	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"JAVASCRIPT:alert(document.cookie)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"//evil.example/phish",
		`/\evil.example/phish`,
		"https://evil.example/login",
		"/valid\r\nX-Injected: pwned",
	} {
		if _, err := sdspa.ValidateSafeNavigationURL(bad, req, false); err == nil {
			t.Errorf("expected ValidateSafeNavigationURL(%q) to fail, but succeeded", bad)
		}
	}
	if got, err := sdspa.ValidateSafeNavigationURL("http://app.example/settings?tab=security#keys", req, false); err != nil || got != "/settings?tab=security#keys" {
		t.Fatalf("expected same-origin full URL normalization, got %q (err=%v)", got, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/account", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>Account</title></head><body><main data-sdspa-outlet="main"><h1>Account</h1></main></body></html>`))
	})
	mux.HandleFunc("/open-redirect", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "//attacker.example/steal")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/validate", func(w http.ResponseWriter, r *http.Request) {
		sdspa.WriteValidationFragment(w, r, "#signup-form", sdspa.SwapMorph, `<form id="signup-form"><p data-sdspa-error-summary>Email is required</p></form>`)
	})
	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		_ = sdspa.ForceReload(w, r, "/login", false)
	})

	h := eng.Wrap(mux)

	// 2. Cross-site Sec-Fetch-Site subrequest blocked with 403 before reaching handler
	crossReq := httptest.NewRequest(http.MethodGet, "/account", nil)
	crossReq.Header.Set(sdspa.HeaderSPA, "1")
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossReq.Header.Set("Sec-Fetch-Mode", "cors")
	crossRec := httptest.NewRecorder()
	h.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-site SDSPA subrequest, got %d", crossRec.Code)
	}

	// 3. Top-level cross-site standard browser GET navigation IS allowed
	topNavReq := httptest.NewRequest(http.MethodGet, "/account", nil)
	topNavReq.Header.Set("Sec-Fetch-Site", "cross-site")
	topNavReq.Header.Set("Sec-Fetch-Mode", "navigate")
	topNavReq.Header.Set("Sec-Fetch-Dest", "document")
	topNavRec := httptest.NewRecorder()
	h.ServeHTTP(topNavRec, topNavReq)
	if topNavRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on standard top-level navigate GET, got %d", topNavRec.Code)
	}

	// 4. Prefetch on POST rejected with 405
	pfPost := httptest.NewRequest(http.MethodPost, "/logout", nil)
	pfPost.Header.Set(sdspa.HeaderPrefetch, "1")
	pfRec := httptest.NewRecorder()
	h.ServeHTTP(pfRec, pfPost)
	if pfRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST prefetch, got %d", pfRec.Code)
	}

	// 5. Authenticated response gets X-RawGo-SPA-Cache: no-store & X-RawGo-SPA-Epoch
	authReq := httptest.NewRequest(http.MethodGet, "/account", nil)
	authReq.Header.Set(sdspa.HeaderSPA, "1")
	authReq.Header.Set("X-Test-User", "alice")
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, authReq)
	if authRec.Header().Get(sdspa.HeaderCache) != "no-store" {
		t.Fatalf("expected authenticated response to set X-RawGo-SPA-Cache=no-store, got %q", authRec.Header().Get(sdspa.HeaderCache))
	}
	if authRec.Header().Get(sdspa.HeaderSessionEpoch) != "user:alice" {
		t.Fatalf("expected X-RawGo-SPA-Epoch=user:alice, got %q", authRec.Header().Get(sdspa.HeaderSessionEpoch))
	}

	// 6. Stale client version triggers X-RawGo-SPA-Reload: version
	skewReq := httptest.NewRequest(http.MethodGet, "/account", nil)
	skewReq.Header.Set(sdspa.HeaderSPA, "1")
	skewReq.Header.Set(sdspa.HeaderVersion, "release-41")
	skewRec := httptest.NewRecorder()
	h.ServeHTTP(skewRec, skewReq)
	if skewRec.Header().Get(sdspa.HeaderReload) != "version" {
		t.Fatalf("expected X-RawGo-SPA-Reload=version on skew, got %q", skewRec.Header().Get(sdspa.HeaderReload))
	}

	// 7. Unsafe open redirect in handler neutralized to 400 Bad Request
	redirReq := httptest.NewRequest(http.MethodGet, "/open-redirect", nil)
	redirReq.Header.Set(sdspa.HeaderSPA, "1")
	redirRec := httptest.NewRecorder()
	h.ServeHTTP(redirRec, redirReq)
	if redirRec.Code != http.StatusBadRequest || redirRec.Header().Get("Location") != "" {
		t.Fatalf("expected unsafe Location header to be blocked with 400, got code=%d loc=%q", redirRec.Code, redirRec.Header().Get("Location"))
	}

	// 8. Validation 422 fragment & ForceReload (SPA vs non-JS)
	valReq := httptest.NewRequest(http.MethodPost, "/validate", nil)
	valReq.Header.Set(sdspa.HeaderSPA, "1")
	valRec := httptest.NewRecorder()
	h.ServeHTTP(valRec, valReq)
	if valRec.Code != http.StatusUnprocessableEntity || valRec.Header().Get(sdspa.HeaderRetarget) != "#signup-form" {
		t.Fatalf("unexpected 422 validation response: code=%d retarget=%q", valRec.Code, valRec.Header().Get(sdspa.HeaderRetarget))
	}

	loSPAReq := httptest.NewRequest(http.MethodPost, "/logout", nil)
	loSPAReq.Header.Set(sdspa.HeaderSPA, "1")
	loSPARec := httptest.NewRecorder()
	h.ServeHTTP(loSPARec, loSPAReq)
	if loSPARec.Header().Get(sdspa.HeaderLocation) != "/login" || loSPARec.Header().Get(sdspa.HeaderReload) != "1" {
		t.Fatalf("expected SPA ForceReload headers, got %+v", loSPARec.Header())
	}

	loNoJSReq := httptest.NewRequest(http.MethodPost, "/logout", nil)
	loNoJSRec := httptest.NewRecorder()
	h.ServeHTTP(loNoJSRec, loNoJSReq)
	if loNoJSRec.Code != http.StatusSeeOther || loNoJSRec.Header().Get("Location") != "/login" {
		t.Fatalf("expected non-JS ForceReload to return 303 /login, got %d %q", loNoJSRec.Code, loNoJSRec.Header().Get("Location"))
	}

	// 9. Static client.js & client.css with SHA-256 ETag -> 304 Not Modified
	jsRec := httptest.NewRecorder()
	h.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/_sdspa/client.js?v=release-42", nil))
	if jsRec.Code != http.StatusOK || !strings.Contains(jsRec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("unexpected client.js response: code=%d cc=%q", jsRec.Code, jsRec.Header().Get("Cache-Control"))
	}
	etag := jsRec.Header().Get("ETag")
	inmReq := httptest.NewRequest(http.MethodGet, "/_sdspa/client.js?v=release-42", nil)
	inmReq.Header.Set("If-None-Match", etag)
	inmRec := httptest.NewRecorder()
	h.ServeHTTP(inmRec, inmReq)
	if inmRec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", inmRec.Code)
	}
}

func TestOptionalSSERealtimeOOBReplayAuthorizationAndShutdown(t *testing.T) {
	eng, err := sdspa.NewEngine(sdspa.Config{
		EnableSSE:            true,
		SSEReplayCapacity:    16,
		SSESendBufferSize:    8,
		SSEHeartbeatInterval: 40 * time.Millisecond,
		TopicAuthorizer: func(r *http.Request, topic string) error {
			if strings.HasPrefix(topic, "public:") || topic == "global" {
				return nil
			}
			if topic == "team:ops" && r.Header.Get("X-Team") == "ops" {
				return nil
			}
			return sdspa.ErrUnauthorizedTopic
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	srv := httptest.NewServer(eng.Wrap(http.NotFoundHandler()))
	defer srv.Close()

	// 1. Unauthorized private topic subscription rejected with 403
	unauthResp, err := http.Get(srv.URL + "/_sdspa/events?topic=team:ops")
	if err != nil {
		t.Fatalf("GET unauthorized SSE: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized SSE topic, got %d", unauthResp.StatusCode)
	}

	// 2. Authorized SSE connection receives OOB swap + Invalidate events
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/_sdspa/events?topic=team:ops", nil)
	sseReq.Header.Set("X-Team", "ops")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect authorized SSE: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK SSE stream, got %d", sseResp.StatusCode)
	}

	reader := bufio.NewReader(sseResp.Body)
	// Read initial greeting comment
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE greeting: %v", err)
		}
		if line == "\n" {
			break
		}
	}

	delivered, err := eng.PushOOB(sdspa.OOBSwap{
		Target: "#incident-banner",
		Mode:   sdspa.SwapInner,
		HTML:   "<strong>Severity-1 resolved</strong>",
	}, "team:ops")
	if err != nil || delivered != 1 {
		t.Fatalf("PushOOB expected delivered=1, got %d (err=%v)", delivered, err)
	}

	_, err = eng.Invalidate("/incidents", true, "team:ops")
	if err != nil {
		t.Fatalf("Invalidate: %v", err)
	}

	readEvent := func(r *bufio.Reader) string {
		var sb strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return sb.String()
			}
			if strings.HasPrefix(line, ":") {
				// Ignore heartbeat comment lines
				_, _ = r.ReadString('\n')
				continue
			}
			sb.WriteString(line)
			if line == "\n" && sb.Len() > 1 {
				return sb.String()
			}
		}
	}

	ev1 := readEvent(reader)
	if !strings.Contains(ev1, "event: oob") || !strings.Contains(ev1, "Severity-1 resolved") {
		t.Fatalf("unexpected SSE event 1:\n%s", ev1)
	}
	ev2 := readEvent(reader)
	if !strings.Contains(ev2, "event: invalidate") || !strings.Contains(ev2, `"/incidents"`) {
		t.Fatalf("unexpected SSE event 2:\n%s", ev2)
	}

	// 3. Disconnect and reconnect with Last-Event-ID=1 -> replays event #2!
	cancel()
	_ = sseResp.Body.Close()

	replayCtx, replayCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer replayCancel()
	replayReq, _ := http.NewRequestWithContext(replayCtx, http.MethodGet, srv.URL+"/_sdspa/events?topic=team:ops", nil)
	replayReq.Header.Set("X-Team", "ops")
	replayReq.Header.Set("Last-Event-ID", "1")
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("reconnect SSE with Last-Event-ID: %v", err)
	}
	defer replayResp.Body.Close()
	replayReader := bufio.NewReader(replayResp.Body)
	// Skip initial greeting block
	for {
		line, err := replayReader.ReadString('\n')
		if err != nil || line == "\n" {
			break
		}
	}
	replayed := readEvent(replayReader)
	if !strings.Contains(replayed, "id: 2") || !strings.Contains(replayed, "event: invalidate") {
		t.Fatalf("expected Last-Event-ID=1 to replay event 2, got:\n%s", replayed)
	}

	// 4. Graceful Shutdown closes active SSE streams cleanly within deadline
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := eng.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	_, copyErr := io.Copy(io.Discard, replayResp.Body)
	if copyErr != nil && !strings.Contains(copyErr.Error(), "canceled") {
		t.Fatalf("unexpected stream read error after Shutdown: %v", copyErr)
	}
	if got := eng.Stats().ActiveSSEClients; got != 0 {
		t.Fatalf("expected 0 active SSE clients after Shutdown, got %d", got)
	}
}

func FuzzAnalyzeAndBuildPartialHTML(f *testing.F) {
	f.Add(`<!DOCTYPE html><html lang="en" data-sdspa-layout="app"><head><title>Test</title></head><body><main data-sdspa-outlet="main"><h1>Hi</h1></main></body></html>`)
	f.Add(`<html><head><script>const x = "</script><main data-sdspa-outlet='main'>";</script></head><body><div data-sdspa-outlet="main"><img src=x><br><p>ok</div></body></html>`)
	f.Add(`<div data-sdspa-oob="#x" data-sdspa-swap="append"><span a='1' b=2 c>text</span>`)
	f.Add(`<!-- unclosed comment <main data-sdspa-outlet="main">`)

	f.Fuzz(func(t *testing.T, htmlInput string) {
		doc := sdspa.AnalyzeHTML(htmlInput)
		_, _ = sdspa.BuildPartialHTML(doc, nil)
		_, _ = sdspa.BuildPartialHTML(doc, []string{"main", "sidebar"})
	})
}

func FuzzValidateSafeNavigationURL(f *testing.F) {
	f.Add("/dashboard?tab=1#top")
	f.Add("javascript:alert(1)")
	f.Add("//evil.com/path")
	f.Add("https://app.local/items/5")
	f.Add("/bad\r\nHeader: value")

	req := httptest.NewRequest(http.MethodGet, "https://app.local/", nil)
	f.Fuzz(func(t *testing.T, raw string) {
		safe, err := sdspa.ValidateSafeNavigationURL(raw, req, false)
		if err == nil {
			if strings.ContainsAny(safe, "\r\n\x00") {
				t.Fatalf("CRLF or NUL leaked into validated URL: %q", safe)
			}
			lower := strings.ToLower(strings.TrimSpace(safe))
			for _, badPrefix := range []string{"javascript:", "data:", "vbscript:", "//", `/\`} {
				if strings.HasPrefix(lower, badPrefix) {
					t.Fatalf("dangerous URL accepted: %q -> %q", raw, safe)
				}
			}
		}
	})
}

type immediateHeaderSpy struct {
	http.ResponseWriter
	wroteHeaderCh chan int
}

func (s *immediateHeaderSpy) WriteHeader(code int) {
	select {
	case s.wroteHeaderCh <- code:
	default:
	}
	s.ResponseWriter.WriteHeader(code)
}

func TestWrapSessionEpochNeverBuffersConnectUpgradeOrStreaming(t *testing.T) {
	eng, err := sdspa.NewEngine(sdspa.Config{
		Version: "release-42",
		SessionEpochProvider: func(_ *http.Request) string {
			return "user:42"
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	// Simulate an RFC 9297 WebTransport Extended-CONNECT handler that calls WriteHeader(200)
	// with an empty Content-Type and then blocks waiting for bidirectional stream traffic
	// before returning from ServeHTTP.
	clientAck := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/wt/echo", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Sec-Webtransport-Http3-Draft", "draft02")
		w.WriteHeader(http.StatusOK)
		<-clientAck
	})
	mux.HandleFunc("/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-clientAck
	})

	wrapped := eng.Wrap(mux)

	// 1. CONNECT must deliver WriteHeader(200) synchronously while handler is still active.
	spy := &immediateHeaderSpy{
		ResponseWriter: httptest.NewRecorder(),
		wroteHeaderCh:  make(chan int, 1),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodConnect, "/wt/echo", nil)
		wrapped.ServeHTTP(spy, req)
	}()

	select {
	case code := <-spy.wroteHeaderCh:
		if code != http.StatusOK {
			t.Fatalf("expected immediate 200 on CONNECT, got %d", code)
		}
	case <-time.After(time.Second):
		close(clientAck)
		t.Fatal("CONNECT WriteHeader(200) was buffered until handler exit")
	}

	// 2. GET + Flush() must also flush WriteHeader(200) synchronously while handler is active.
	spyStream := &immediateHeaderSpy{
		ResponseWriter: httptest.NewRecorder(),
		wroteHeaderCh:  make(chan int, 1),
	}
	doneStream := make(chan struct{})
	go func() {
		defer close(doneStream)
		req := httptest.NewRequest(http.MethodGet, "/stream", nil)
		wrapped.ServeHTTP(spyStream, req)
	}()

	select {
	case code := <-spyStream.wroteHeaderCh:
		if code != http.StatusOK {
			close(clientAck)
			t.Fatalf("expected immediate 200 on Flush(), got %d", code)
		}
	case <-time.After(time.Second):
		close(clientAck)
		t.Fatal("GET + Flush() WriteHeader(200) was buffered until handler exit")
	}

	close(clientAck)
	<-done
	<-doneStream
}

func TestSDSPAWrapHeaderSliceIsolationUnderConcurrentMutation(t *testing.T) {
	eng, err := sdspa.NewEngine(sdspa.Config{
		Version: "v9.9.9",
		SessionEpochProvider: func(_ *http.Request) string {
			return "guest"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mutating := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Vary"][0] = "Mutated-Vary"
		w.Header()["X-Rawgo-Spa-Version"][0] = "mutated-ver"
		w.Header()["X-Rawgo-Spa-Epoch"][0] = "mutated-epoch"
		_, _ = w.Write([]byte("<html><head></head><body>ok</body></html>"))
	}))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				rec := httptest.NewRecorder()
				mutating.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/page", nil))
			}
		}()
	}
	wg.Wait()

	clean := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><head></head><body>ok</body></html>"))
	}))
	rec := httptest.NewRecorder()
	clean.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/page", nil))
	if got := rec.Header().Get("X-Rawgo-Spa-Version"); got != "v9.9.9" {
		t.Fatalf("SDSPA version slice was poisoned: got %q", got)
	}
	if got := rec.Header().Get("X-Rawgo-Spa-Epoch"); got != "guest" {
		t.Fatalf("SDSPA guest epoch slice was poisoned: got %q", got)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "X-RawGo-SPA") {
		t.Fatalf("SDSPA Vary slice was poisoned: got %q", rec.Header().Get("Vary"))
	}
}
