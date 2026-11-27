package rawxconsole_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-console/console"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func TestRawXOperatorConsole_EndToEndActions_SSE_And_ModernWebAccessibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	wb, err := console.Open(ctx, console.Options{
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("console.Open: %v", err)
	}
	defer func() { _ = wb.Shutdown(context.Background()) }()

	ts := httptest.NewServer(wb.Handler())
	defer ts.Close()

	// 1. Verify Server-Rendered HTML Baseline + WCAG 2.2 AA Audit + Modern Web Guidance invariants
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	rawHTML, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	page := string(rawHTML)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /, got %d", resp.StatusCode)
	}
	cookies := resp.Cookies()
	csrfMarker := `<input type="hidden" name="_csrf" value="`
	csrfIdx := strings.Index(page, csrfMarker)
	if csrfIdx < 0 {
		t.Fatalf("expected BREACH-masked _csrf hidden input in console forms")
	}
	csrfRest := page[csrfIdx+len(csrfMarker):]
	csrfToken := csrfRest[:strings.IndexByte(csrfRest, '"')]
	if csrfToken == "" {
		t.Fatalf("expected non-empty CSRF token from GET /")
	}
	a11y := live.AuditComponentHTML("rawx-console", "RawXOperatorConsole", page)
	if len(a11y.Violations) > 0 {
		t.Fatalf("WCAG 2.2 AA audit reported violations: %+v", a11y.Violations)
	}

	requiredFragments := []string{
		`<meta name="color-scheme" content="light dark">`,
		`@layer reset, tokens, base, components, utilities;`,
		`:root:has(> head > meta[name="color-scheme"][content="dark"])`,
		`focusgroup="tablist nomemory"`,
		`hidden="until-found"`,
		`commandfor="host-substrate-popover" command="toggle-popover"`,
		`commandfor="rollback-confirm-dialog" command="show-modal"`,
		`closedby="any"`,
		`overscroll-behavior: contain`,
		`@container (width < 640px)`,
		`rawx-topology-sankey`,
		`Ecosystem Catalog (9)`,
		`id="tab-polyglot"`,
		`id="panel-polyglot"`,
		`rawpress-fcgi/v1`,
		`rawphp-bridge/v1`,
		`rawpy-bridge/v1`,
		`rawgo-flamegraph-svg`,
		`&#34;ociVersion&#34;: &#34;1.1.0&#34;`,
		`&#34;SCMP_ACT_ERRNO&#34;`,
	}
	for _, frag := range requiredFragments {
		if !strings.Contains(page, frag) {
			t.Fatalf("console HTML missing expected modern-web / RawX fragment %q", frag)
		}
	}
	if strings.Contains(page, `popovertarget=`) {
		t.Fatalf("must not combine popovertarget with commandfor")
	}
	if strings.Contains(page, `role="dialog"`) || strings.Contains(page, `aria-modal=`) {
		t.Fatalf("native <dialog> must not carry redundant role=\"dialog\" or aria-modal")
	}

	// 2. Connect live SSE stream (/api/events) and verify initial + mutation-triggered broadcasts
	sseCtx, sseCancel := context.WithCancel(ctx)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	sseLines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data: ") {
				sseLines <- strings.TrimPrefix(line, "data: ")
			}
		}
	}()

	select {
	case initJSON := <-sseLines:
		if !strings.Contains(initJSON, `"active_release_id":"rel-v2"`) {
			t.Fatalf("unexpected initial SSE snapshot: %s", initJSON[:min(200, len(initJSON))])
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for initial SSE snapshot")
	}

	// Verify unauthenticated / missing-CSRF POST fails closed with 403 Forbidden
	unauthResp, err := http.PostForm(ts.URL+"/actions/forge-deploy", url.Values{"release_id": {"rel-v3"}})
	if err != nil {
		t.Fatalf("unauthenticated POST: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden without CSRF token, got %d", unauthResp.StatusCode)
	}

	// Helper to invoke CSRF-authenticated async JSON POST mutations
	postAction := func(actionPath string, form url.Values) console.ConsoleSnapshot {
		t.Helper()
		if form == nil {
			form = url.Values{}
		}
		form.Set("_csrf", csrfToken)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+actionPath, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatalf("NewRequest %s: %v", actionPath, err)
		}
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-RawX-Async", "1")
		req.Header.Set("Origin", ts.URL)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", actionPath, err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(res.Body)
			t.Fatalf("POST %s status %d: %s", actionPath, res.StatusCode, string(raw))
		}
		var snap console.ConsoleSnapshot
		if err := json.NewDecoder(res.Body).Decode(&snap); err != nil {
			t.Fatalf("decode %s snapshot: %v", actionPath, err)
		}
		return snap
	}

	// 3. Promote rel-v3 on Forge -> verify live state + SSE push -> Rollback to rel-v1
	snapPromoted := postAction("/actions/forge-deploy", url.Values{"release_id": {"rel-v3"}})
	if snapPromoted.ForgeEnv.ActiveReleaseID != "rel-v3" {
		t.Fatalf("expected Forge active release rel-v3 after promote, got %q", snapPromoted.ForgeEnv.ActiveReleaseID)
	}
	select {
	case pushed := <-sseLines:
		if !strings.Contains(pushed, `"active_release_id":"rel-v3"`) {
			t.Fatalf("expected SSE push with rel-v3, got %s", pushed[:min(200, len(pushed))])
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSE push after forge-deploy")
	}

	snapRolledBack := postAction("/actions/forge-rollback", url.Values{"target_release_id": {"rel-v1"}})
	if snapRolledBack.ForgeEnv.ActiveReleaseID != "rel-v1" {
		t.Fatalf("expected Forge active release rel-v1 after rollback, got %q", snapRolledBack.ForgeEnv.ActiveReleaseID)
	}

	// 4. Exercise WASI invoke, WASI escape denial (errno=76), WASI fuel-bomb trap (HTTP 508), host OCI gate, and metering reconciliation
	snapInvoke := postAction("/actions/wasi-invoke", nil)
	if !strings.Contains(snapInvoke.LastBanner, "HTTP 200") {
		t.Fatalf("unexpected wasi-invoke banner: %q", snapInvoke.LastBanner)
	}

	snapEscape := postAction("/actions/wasi-escape-test", nil)
	if !strings.Contains(snapEscape.LastBanner, "HTTP 403") || !strings.Contains(snapEscape.LastBanner, "errno=76") {
		t.Fatalf("expected WASI ENOTCAPABLE 403 errno=76 banner, got %q", snapEscape.LastBanner)
	}

	snapBomb := postAction("/actions/wasi-fuel-bomb", nil)
	if !strings.Contains(snapBomb.LastBanner, "HTTP 508") || !strings.Contains(snapBomb.LastBanner, "HTTP 200 uninterrupted") {
		t.Fatalf("expected WASI fuel-bomb 508 + sibling 200 banner, got %q", snapBomb.LastBanner)
	}

	snapGate := postAction("/actions/untrusted-native-gate", nil)
	if snapGate.LastBanner == "" {
		t.Fatalf("expected non-empty untrusted-native-gate banner")
	}

	snapRec := postAction("/actions/reconcile-metering", nil)
	for tid, rep := range snapRec.Reconciliations {
		if !rep.Matched {
			t.Fatalf("expected matched reconciliation for %s, got %+v", tid, rep)
		}
	}

	// 5. Exercise cross-language W3C distributed trace waterfall, progressive canary step, and edge WAF SQLi block
	snapPoly := postAction("/actions/polyglot-trace-waf", nil)
	if len(snapPoly.Polyglot.Spans) < 5 {
		t.Fatalf("expected >=5 spans in cross-language W3C waterfall, got %d", len(snapPoly.Polyglot.Spans))
	}
	if snapPoly.Polyglot.CanaryWeightPct != 50 {
		t.Fatalf("expected canary weight to advance from 20%% to 50%%, got %d%%", snapPoly.Polyglot.CanaryWeightPct)
	}
	if snapPoly.Polyglot.WAFBlockedCount < 2 {
		t.Fatalf("expected WAFBlockedCount >= 2 after probe, got %d", snapPoly.Polyglot.WAFBlockedCount)
	}
	if !strings.Contains(snapPoly.Polyglot.FlamegraphSVG, "rawgo-flamegraph-svg") {
		t.Fatalf("expected rendered SVG flamegraph in polyglot snapshot")
	}
}
