package showcase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	showcase "github.com/ericsonweah/rawgo/examples/sdspa-showcase"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
)

func TestOrdinaryGoHTTPBaselineFormsMultipartAndAuthTransitions(t *testing.T) {
	app, err := showcase.NewApp("test-v1")
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = app.Engine.Shutdown(ctx)
	}()

	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. Direct URL load (no-JS / SEO crawler baseline) returns full HTML5 document
	respHome, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	bodyHome, _ := io.ReadAll(respHome.Body)
	_ = respHome.Body.Close()
	htmlHome := string(bodyHome)
	if respHome.StatusCode != http.StatusOK || !strings.Contains(htmlHome, "<!DOCTYPE html>") || !strings.Contains(htmlHome, "Operations Overview") {
		t.Fatalf("unexpected GET / baseline: status=%d", respHome.StatusCode)
	}
	if !strings.Contains(respHome.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("missing strict CSP header: %q", respHome.Header.Get("Content-Security-Policy"))
	}

	// 2. Same-layout SDSPA navigation skips ShellFunc and returns compact partial HTML
	spaReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/catalog?tier=Tier-0", nil)
	spaReq.Header.Set(sdspa.HeaderSPA, "1")
	spaReq.Header.Set(sdspa.HeaderLayout, "portal")
	spaReq.Header.Set(sdspa.HeaderOutlets, "main,sidebar")
	spaReq.Header.Set(sdspa.HeaderVersion, "test-v1")
	spaResp, err := client.Do(spaReq)
	if err != nil {
		t.Fatalf("SPA GET /catalog: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.Header.Get(sdspa.HeaderExtracted) != "1" {
		t.Fatalf("expected partial response X-RawGo-SPA-Partial=1, got %q", spaResp.Header.Get(sdspa.HeaderExtracted))
	}
	if strings.Contains(string(spaBody), "global-shell-header") {
		t.Fatalf("partial response should omit outer global-shell-header")
	}
	if !strings.Contains(string(spaBody), "Edge Gateway") || strings.Contains(string(spaBody), "Search Indexer") {
		t.Fatalf("Tier-0 filter failed in /catalog:\n%s", string(spaBody))
	}

	// 3. Invalid POST /incidents -> 422 validation error response with accessible summary
	badForm := url.Values{"title": {" bad "}, "severity": {"sev1"}}
	valResp, err := client.PostForm(srv.URL+"/incidents", badForm)
	if err != nil {
		t.Fatalf("POST invalid incident: %v", err)
	}
	valBody, _ := io.ReadAll(valResp.Body)
	_ = valResp.Body.Close()
	if valResp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(valBody), "at least 6 characters") {
		t.Fatalf("expected 422 validation message, got status=%d body=%s", valResp.StatusCode, string(valBody))
	}

	// 4. Valid multipart POST /incidents with file upload -> 303 redirect -> updated Incident Log + OOB badge
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("title", "Database primary failover drill")
	_ = mw.WriteField("severity", "sev1")
	fw, _ := mw.CreateFormFile("logfile", "failover.log")
	_, _ = fw.Write([]byte("2026-11-02T16:40:00Z promoted replica-02\n"))
	_ = mw.Close()

	mpReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/incidents", &mpBuf)
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpReq.Header.Set(sdspa.HeaderSPA, "1")
	mpResp, err := client.Do(mpReq)
	if err != nil {
		t.Fatalf("POST multipart incident: %v", err)
	}
	_ = mpResp.Body.Close()
	if mpResp.StatusCode != http.StatusSeeOther || mpResp.Header.Get("Location") != "/incidents" {
		t.Fatalf("expected 303 -> /incidents, got %d %q", mpResp.StatusCode, mpResp.Header.Get("Location"))
	}

	incResp, err := client.Get(srv.URL + "/incidents")
	if err != nil {
		t.Fatalf("GET /incidents: %v", err)
	}
	incBody, _ := io.ReadAll(incResp.Body)
	_ = incResp.Body.Close()
	if !strings.Contains(string(incBody), "Database primary failover drill") || !strings.Contains(string(incBody), "failover.log") {
		t.Fatalf("submitted multipart incident missing from /incidents:\n%s", string(incBody))
	}

	// 5. Auth transition: unauthenticated /account returns 401 -> login sets session epoch -> logout forces reload
	accUnauth, _ := client.Get(srv.URL + "/account")
	_ = accUnauth.Body.Close()
	if accUnauth.StatusCode != http.StatusUnauthorized || accUnauth.Header.Get(sdspa.HeaderSessionEpoch) != "guest" {
		t.Fatalf("expected 401 + guest epoch, got status=%d epoch=%q", accUnauth.StatusCode, accUnauth.Header.Get(sdspa.HeaderSessionEpoch))
	}

	loginResp, _ := client.PostForm(srv.URL+"/login-demo", url.Values{"user": {"sre-lead"}})
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 on login, got %d", loginResp.StatusCode)
	}

	accAuthReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/account", nil)
	accAuthReq.Header.Set(sdspa.HeaderSPA, "1")
	accAuthResp, _ := client.Do(accAuthReq)
	accAuthBody, _ := io.ReadAll(accAuthResp.Body)
	_ = accAuthResp.Body.Close()
	if accAuthResp.StatusCode != http.StatusOK ||
		accAuthResp.Header.Get(sdspa.HeaderSessionEpoch) != "user:sre-lead" ||
		accAuthResp.Header.Get(sdspa.HeaderCache) != "no-store" ||
		!strings.Contains(string(accAuthBody), "Account: sre-lead") {
		t.Fatalf("unexpected authenticated /account response: status=%d epoch=%q cache=%q",
			accAuthResp.StatusCode, accAuthResp.Header.Get(sdspa.HeaderSessionEpoch), accAuthResp.Header.Get(sdspa.HeaderCache))
	}
}

func TestHeadlessChromeNavigationHistoryAssetsFallbackAndNoJS(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skipf("Google Chrome not installed at %q: %v", chromeBin, err)
	}

	app, err := showcase.NewApp("chrome-v1")
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = app.Engine.Shutdown(ctx)
	}()

	var reportMu sync.Mutex
	var browserReport map[string]any
	reportDone := make(chan struct{})

	mux := http.NewServeMux()
	baseHandler := app.Handler()
	mux.HandleFunc("/_test/driver.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write([]byte(`(async () => {
  const wait = (ms) => new Promise((r) => setTimeout(r, ms));
  while (!window.RawGoSDSPA || document.documentElement.getAttribute('data-sdspa-ready') !== 'true') {
    await wait(15);
  }

  const origHeader = document.getElementById('global-shell-header');
  origHeader.dataset.instanceStamp = 'alive-1';

  // 1. Security check: javascript: URL must be blocked and never navigate
  let blockedEvents = 0;
  document.addEventListener('sdspa:security-blocked', () => { blockedEvents++; });
  await window.RawGoSDSPA.navigate('javascript:window.__XSS__=true');

  // 2. Race & cancellation check: start navigation to /catalog, immediately supersede with /analytics
  const stalePromise = window.RawGoSDSPA.navigate('/catalog');
  const winnerDetail = await window.RawGoSDSPA.navigate('/analytics');
  await stalePromise;

  const afterAnalyticsTitle = document.title;
  const analyticsWidgetState = document.getElementById('analytics-widget')?.getAttribute('data-ready');
  const scriptLoadsFirst = window.__ANALYTICS_SCRIPT_LOADS__ || 0;

  // 3. Navigate forward to /catalog/edge-gateway -> verify cleanup ran, permanent header survived (===), focus & announcer updated
  await window.RawGoSDSPA.navigate('/catalog/edge-gateway');
  await wait(50);
  const detailTitle = document.title;
  const detailCanonical = document.querySelector('link[rel="canonical"]')?.getAttribute('href') || '';
  const detailMetaDesc = document.querySelector('meta[name="description"]')?.getAttribute('content') || '';
  const focusedIdAfterNav = document.activeElement?.id || '';
  const politeAnnouncement = document.getElementById('sdspa-announcer-polite')?.textContent || '';
  const headerSameIdentity = document.getElementById('global-shell-header') === origHeader && origHeader.dataset.instanceStamp === 'alive-1';
  const cleanupsAfterLeave = window.__ANALYTICS_CLEANUPS__ || 0;

  // 4. Re-visit /analytics to prove external page script is NOT duplicate-loaded, then test browser history.back()!
  await window.RawGoSDSPA.navigate('/analytics');
  const scriptLoadsSecond = window.__ANALYTICS_SCRIPT_LOADS__ || 0;

  const popPromise = new Promise((resolve) => {
    document.addEventListener('sdspa:navigated', (e) => resolve(e.detail), { once: true });
  });
  window.history.back();
  const backDetail = await popPromise;

  // 5. Submit invalid form via SDSPA -> 422 focuses error summary without pushing history
  await window.RawGoSDSPA.navigate('/incidents/new');
  const form = document.getElementById('incident-form');
  form.querySelector('#inc-title').value = 'short';
  await window.RawGoSDSPA.submitForm(form);
  const had422Summary = !!document.getElementById('inc-error-summary');
  const focusedOn422 = document.activeElement?.id || '';

  // Submit valid form -> 303 redirect to /incidents + OOB badge update
  const validForm = document.getElementById('incident-form');
  validForm.querySelector('#inc-title').value = 'Browser E2E verified incident';
  await window.RawGoSDSPA.submitForm(validForm);
  const afterSubmitUrl = window.location.pathname;
  const badgeText = document.getElementById('incident-badge')?.textContent || '';

  await fetch('/_test/report', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      xssExecuted: !!window.__XSS__,
      blockedEvents,
      winnerUrl: winnerDetail?.url || '',
      afterAnalyticsTitle,
      analyticsWidgetState,
      scriptLoadsFirst,
      scriptLoadsSecond,
      cleanupsAfterLeave,
      detailTitle,
      detailCanonical,
      detailMetaDesc,
      focusedIdAfterNav,
      politeAnnouncement,
      headerSameIdentity,
      backUrl: backDetail?.url || '',
      had422Summary,
      focusedOn422,
      afterSubmitUrl,
      badgeText,
      stats: window.RawGoSDSPA.stats()
    })
  });

  // 6. Trigger navigation to /broken-asset (missing required 404 script) -> must fall back to full browser navigation!
  void window.RawGoSDSPA.navigate('/broken-asset');
})();`))
	})
	mux.HandleFunc("/_test/report", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		reportMu.Lock()
		browserReport = payload
		reportMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/_test/wait-fallback", func(w http.ResponseWriter, r *http.Request) {
		// Hold image open on initial /_test/harness until /broken-asset full-navigation fallback occurs, or report completes
		select {
		case <-reportDone:
		case <-time.After(7 * time.Second):
		case <-r.Context().Done():
		}
		w.Header().Set("Content-Type", "image/gif")
		_, _ = w.Write([]byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"))
	})
	mux.HandleFunc("/_test/harness", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="portal"><head><meta charset="utf-8"><title>Harness Start</title><link rel="stylesheet" href="/static/portal.css">` +
			app.Engine.HeadHTML("") +
			`<script src="/_test/driver.js" defer></script></head><body>` +
			`<header id="global-shell-header" data-sdspa-permanent="global-shell-header"><nav class="portal-nav"><a href="/">Overview</a><a href="/analytics">Analytics</a></nav>Incidents (<span id="incident-badge">1</span>)</header>` +
			`<aside data-sdspa-outlet="sidebar"></aside><main data-sdspa-outlet="main"><h1 id="main-heading">Harness Start</h1></main>` +
			`<img src="/_test/wait-fallback" data-sdspa-permanent="wait-img" hidden alt="">` +
			`</body></html>`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken-asset" && !sdspa.IsSPARequest(r) {
			// Full browser fallback arrived! Signal completion after serving the fallback HTML!
			defer func() {
				select {
				case <-reportDone:
				default:
					close(reportDone)
				}
			}()
		}
		baseHandler.ServeHTTP(w, r)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Part A: Run full JS-enabled E2E flow + asset failure fallback in real Headless Chrome
	cmdJS := exec.Command(
		chromeBin,
		"--headless",
		"--disable-gpu",
		"--no-first-run",
		"--user-data-dir="+t.TempDir(),
		"--dump-dom",
		srv.URL+"/_test/harness",
	)
	domOut, err := cmdJS.Output()
	if err != nil {
		t.Fatalf("Headless Chrome --dump-dom (JS enabled) failed: %v", err)
	}
	finalDOM := string(domOut)

	reportMu.Lock()
	rep := browserReport
	reportMu.Unlock()
	if rep == nil {
		t.Fatalf("Headless Chrome did not post /_test/report; final DOM:\n%s", finalDOM)
	}

	if rep["xssExecuted"] != false || rep["blockedEvents"].(float64) < 1 {
		t.Errorf("javascript: URL guard failed: %+v", rep)
	}
	if rep["winnerUrl"] != "/analytics" {
		t.Errorf("stale navigation race protection failed: winnerUrl=%v", rep["winnerUrl"])
	}
	if rep["analyticsWidgetState"] != "initialized" {
		t.Errorf("page-specific script did not initialize widget: %v", rep["analyticsWidgetState"])
	}
	if rep["scriptLoadsFirst"].(float64) != 1 || rep["scriptLoadsSecond"].(float64) != 1 {
		t.Errorf("expected analytics.js to load once without duplicate execution, got first=%v second=%v", rep["scriptLoadsFirst"], rep["scriptLoadsSecond"])
	}
	if rep["cleanupsAfterLeave"].(float64) < 1 {
		t.Errorf("expected onCleanup hook to run when leaving /analytics, got %v", rep["cleanupsAfterLeave"])
	}
	if rep["headerSameIdentity"] != true {
		t.Errorf("expected data-sdspa-permanent header === identity to survive navigations")
	}
	if rep["focusedIdAfterNav"] != "main-heading" {
		t.Errorf("expected programmatic focus on #main-heading, got %q", rep["focusedIdAfterNav"])
	}
	if !strings.Contains(rep["politeAnnouncement"].(string), "Edge Gateway") {
		t.Errorf("expected polite live-region navigation announcement, got %q", rep["politeAnnouncement"])
	}
	if rep["detailCanonical"] != "http://localhost/catalog/edge-gateway" {
		t.Errorf("expected canonical URL sync, got %q", rep["detailCanonical"])
	}
	if rep["backUrl"] != "/catalog/edge-gateway" {
		t.Errorf("expected history.back() popstate to restore /catalog/edge-gateway, got %q", rep["backUrl"])
	}
	if rep["had422Summary"] != true || rep["focusedOn422"] != "inc-error-summary" {
		t.Errorf("expected 422 validation to render and focus #inc-error-summary, got had=%v focus=%v", rep["had422Summary"], rep["focusedOn422"])
	}
	if rep["afterSubmitUrl"] != "/incidents" || rep["badgeText"] != "2" {
		t.Errorf("expected valid form 303 redirect to /incidents and OOB badge=2, got url=%v badge=%v", rep["afterSubmitUrl"], rep["badgeText"])
	}

	// Verify final DOM in Chrome is the full-navigation fallback of /broken-asset!
	if !strings.Contains(finalDOM, `data-mode="full-navigation-fallback"`) {
		t.Errorf("expected failed required page script on /broken-asset to fall back cleanly to full browser navigation, got DOM:\n%s", finalDOM)
	}

	// Part B: Verify progressive enhancement in real Headless Chrome WITH JavaScript disabled!
	cmdNoJS := exec.Command(
		chromeBin,
		"--headless",
		"--disable-gpu",
		"--no-first-run",
		"--disable-javascript",
		"--user-data-dir="+t.TempDir(),
		"--dump-dom",
		srv.URL+"/incidents/new",
	)
	domNoJS, err := cmdNoJS.Output()
	if err != nil {
		t.Fatalf("Headless Chrome --disable-javascript failed: %v", err)
	}
	htmlNoJS := string(domNoJS)
	for _, want := range []string{
		`<form id="incident-form" method="POST" action="/incidents"`,
		`<nav aria-label="Primary"`,
		`Skip to main content`,
	} {
		if !strings.Contains(htmlNoJS, want) {
			t.Errorf("JS-disabled baseline DOM missing %q", want)
		}
	}
}
