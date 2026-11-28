package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// w3cWebDriverClient is a zero-third-party-dependency W3C WebDriver (ISO/IEC 23415) HTTP JSON client
// capable of driving Gecko/Firefox (geckodriver), WebKit/Safari (WebKitWebDriver / safaridriver),
// and Blink/Chromium (chromedriver) over standard loopback HTTP.
type w3cWebDriverClient struct {
	baseURL   string
	sessionID string
	httpCli   *http.Client
}

func newW3CWebDriverSession(baseURL string, capabilities map[string]any) (*w3cWebDriverClient, error) {
	cli := &http.Client{Timeout: 30 * time.Second}
	body, _ := json.Marshal(map[string]any{
		"capabilities": capabilities,
	})
	resp, err := cli.Post(strings.TrimRight(baseURL, "/")+"/session", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("webdriver POST /session status=%d body=%s", resp.StatusCode, string(raw))
	}
	var parsed struct {
		Value struct {
			SessionID string `json:"sessionId"`
		} `json:"value"`
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	sid := parsed.Value.SessionID
	if sid == "" {
		sid = parsed.SessionID
	}
	if sid == "" {
		return nil, fmt.Errorf("webdriver missing sessionId in %s", string(raw))
	}
	return &w3cWebDriverClient{
		baseURL:   strings.TrimRight(baseURL, "/"),
		sessionID: sid,
		httpCli:   cli,
	}, nil
}

func (w *w3cWebDriverClient) Navigate(targetURL string) error {
	body, _ := json.Marshal(map[string]string{"url": targetURL})
	resp, err := w.httpCli.Post(fmt.Sprintf("%s/session/%s/url", w.baseURL, w.sessionID), "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("navigate %s failed (%d): %s", targetURL, resp.StatusCode, string(raw))
	}
	return nil
}

func (w *w3cWebDriverClient) ExecuteAsync(script string, args []any) (any, error) {
	if args == nil {
		args = []any{}
	}
	// Set script timeout to 15s first
	toBody, _ := json.Marshal(map[string]int{"script": 15000})
	if r, err := w.httpCli.Post(fmt.Sprintf("%s/session/%s/timeouts", w.baseURL, w.sessionID), "application/json", bytes.NewReader(toBody)); err == nil {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	body, _ := json.Marshal(map[string]any{
		"script": script,
		"args":   args,
	})
	resp, err := w.httpCli.Post(fmt.Sprintf("%s/session/%s/execute/async", w.baseURL, w.sessionID), "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("execute/async failed (%d): %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Value any `json:"value"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Value, nil
}

func (w *w3cWebDriverClient) Close() {
	if w == nil || w.sessionID == "" {
		return
	}
	req, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/session/%s", w.baseURL, w.sessionID), nil)
	if resp, err := w.httpCli.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

func buildMultiBrowserTestServer(t *testing.T, ctx context.Context, listenAddr string) (*mvc.App, string, *atomic.Uint64, func()) {
	t.Helper()
	tmpDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "RawGo-MultiBrowser-Suite",
		"APP_ENV":      "testing",
		"APP_SECRET":   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"DATA_DIR":     filepath.Join(tmpDir, "data"),
		"UNIFIED_ADDR": listenAddr,
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{
			ID:         userID,
			Roles:      []string{"member"},
			Attributes: map[string]string{"tenant_id": "browser-tenant"},
		}, nil
	})
	app.RegisterOperation("browser.ping", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{"pong": true, "engine": input["engine"]}, nil
	})

	var fabricIngested atomic.Uint64
	app.Events.Subscribe("browser.matrix.*", func(_ context.Context, _ event.Event) error {
		fabricIngested.Add(1)
		return nil
	})

	// SSR + CSP-hashed ImportMap + same-origin ES Module + Session/CSRF + WebSocket + EventFabric test workbench
	app.Router.Get("/browser-matrix", func(w http.ResponseWriter, r *http.Request) {
		csrfToken := security.CSRFTokenFromContext(r.Context())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>RawGo Multi-Browser Conformance</title>
  <meta name="rawgo-csrf" content="%s">
  %s
</head>
<body>
  <main id="app-root" role="main" aria-label="Multi-Browser Workbench">
    <h1 id="ssr-heading">RawGo SSR Baseline Ready</h1>
    <form id="ssr-baseline-form" method="post" action="/browser-matrix/mutate">
      <input type="hidden" name="_csrf" value="%s">
      <label for="note-input">Operational Note</label>
      <input id="note-input" name="note" type="text" value="initial-ssr">
      <button id="submit-btn" type="submit">Save</button>
    </form>
    <output id="reactive-status" aria-live="polite">ssr-only</output>
  </main>
  <script type="module" src="/browser-matrix/app.mjs"></script>
</body>
</html>`, html.EscapeString(csrfToken), string(view.ReactiveImportMap("/reactive")), html.EscapeString(csrfToken))
	})

	app.Router.Get("/browser-matrix/app.mjs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, `import { signal, computed, effect } from '@rawgo/reactive';

const count = signal(2);
const doubled = computed(() => count() * 2);
let observed = 0;
effect(() => { observed = doubled(); }, { sync: true });
count.set(7);

const out = document.getElementById('reactive-status');
if (observed === 14) {
  out.textContent = 'reactive-hydrated:14';
  document.body.setAttribute('data-rawgo-hydrated', 'true');
}

window.__RAWGO_RUN_MATRIX__ = async function(engineLabel) {
  const csrf = document.querySelector('meta[name="rawgo-csrf"]').getAttribute('content');

  // 1. Login session with valid CSRF
  const loginRes = await fetch('/browser-matrix/login', {
    method: 'POST',
    headers: { 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
    body: JSON.stringify({ engine: engineLabel }),
  });
  if (loginRes.status !== 200) {
    return { ok: false, step: 'login', status: loginRes.status };
  }
  const loginJson = await loginRes.json();

  // 2. Verify session-authenticated POST WITHOUT CSRF is blocked with 403!
  const noCsrfRes = await fetch('/browser-matrix/mutate', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ note: 'should-fail' }),
  });
  if (noCsrfRes.status !== 403) {
    return { ok: false, step: 'csrf-block', status: noCsrfRes.status };
  }

  // 3. Verify session-authenticated POST WITH CSRF succeeds with 200!
  const okMutRes = await fetch('/browser-matrix/mutate', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
    body: JSON.stringify({ note: 'committed-' + engineLabel }),
  });
  if (okMutRes.status !== 200) {
    return { ok: false, step: 'csrf-mutate', status: okMutRes.status };
  }

  // 4. Verify session-scoped EventFabric signed envelope ingest
  const fabRes = await fetch('/api/events/fabric', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
    body: JSON.stringify(loginJson.signed_envelope),
  });
  if (fabRes.status !== 200 && fabRes.status !== 202) {
    return { ok: false, step: 'event-fabric', status: fabRes.status };
  }

  // 5. Verify native browser WebSocket upgrade + authenticated session principal over /ws/v2
  const wsProto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const wsOutcome = await new Promise((resolve) => {
    const ws = new WebSocket(wsProto + '//' + location.host + '/ws/v2');
    const timer = setTimeout(() => { try { ws.close(); } catch {} resolve({ ok: false, reason: 'ws-timeout' }); }, 5000);
    ws.onopen = () => {
      ws.send(JSON.stringify({
        v: 1,
        kind: 'request',
        id: 'req_bm_1',
        route: 'op.exec.browser.ping',
        payload: { engine: engineLabel },
      }));
    };
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(typeof ev.data === 'string' ? ev.data : '');
        if (msg.id === 'req_bm_1') {
          clearTimeout(timer);
          ws.close(1000, 'done');
          resolve({ ok: msg.status === 200, msg });
        }
      } catch (e) {}
    };
    ws.onerror = () => {
      clearTimeout(timer);
      resolve({ ok: false, reason: 'ws-error' });
    };
  });
  if (!wsOutcome.ok) {
    return { ok: false, step: 'websocket', detail: wsOutcome };
  }

  return {
    ok: true,
    engine: engineLabel,
    userAgent: navigator.userAgent,
    hydrated: document.body.getAttribute('data-rawgo-hydrated') === 'true',
    reactiveText: document.getElementById('reactive-status').textContent,
    csrfBlockedStatus: noCsrfRes.status,
    csrfAllowedStatus: okMutRes.status,
    wsStatus: 200,
  };
};
document.body.setAttribute('data-rawgo-matrix-ready', 'true');
`)
	})

	app.Router.Post("/browser-matrix/login", func(w http.ResponseWriter, r *http.Request) {
		sess, lErr := app.LoginSession(r, "browser-user", r.UserAgent())
		if lErr != nil {
			http.Error(w, lErr.Error(), http.StatusInternalServerError)
			return
		}
		sess.Set("tenant_id", "browser-tenant")
		env, eErr := app.ExportSessionUniversalEventEnvelope(r, event.Event{
			Name:    "browser.matrix.verified",
			Payload: map[string]any{"ua": r.UserAgent()},
		})
		if eErr != nil {
			http.Error(w, eErr.Error(), http.StatusInternalServerError)
			return
		}
		_ = app.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"signed_envelope": env,
		})
	})

	app.Router.Post("/browser-matrix/mutate", func(w http.ResponseWriter, r *http.Request) {
		sess := app.Session(r)
		if sess == nil || sess.UserID() == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = app.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "user": sess.UserID()})
	})

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}

	cleanup := func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.UnifiedServer.Shutdown(shutCtx)
		_ = app.Shutdown(shutCtx)
	}
	return app, app.UnifiedServer.Addr(), &fabricIngested, cleanup
}

func runW3CEngineVerification(t *testing.T, engineName, wdURL, pageURL string, caps map[string]any) {
	t.Helper()
	sess, err := newW3CWebDriverSession(wdURL, caps)
	if err != nil {
		t.Fatalf("[%s] newW3CWebDriverSession(%s) failed: %v", engineName, wdURL, err)
	}
	defer sess.Close()

	if err := sess.Navigate(pageURL); err != nil {
		t.Fatalf("[%s] Navigate(%s) failed: %v", engineName, pageURL, err)
	}

	val, err := sess.ExecuteAsync(`
const engine = arguments[0];
const done = arguments[arguments.length - 1];
(async () => {
  const deadline = Date.now() + 8000;
  while (!window.__RAWGO_RUN_MATRIX__ && Date.now() < deadline) {
    await new Promise(r => setTimeout(r, 40));
  }
  if (!window.__RAWGO_RUN_MATRIX__) {
    done({ ok: false, step: 'bootstrap-timeout', html: document.documentElement.outerHTML.slice(0, 500) });
    return;
  }
  const res = await window.__RAWGO_RUN_MATRIX__(engine);
  done(res);
})().catch(err => done({ ok: false, step: 'exception', error: String(err && err.stack || err) }));
`, []any{engineName})
	if err != nil {
		t.Fatalf("[%s] ExecuteAsync failed: %v", engineName, err)
	}
	resMap, ok := val.(map[string]any)
	if !ok || resMap["ok"] != true || resMap["hydrated"] != true || resMap["reactiveText"] != "reactive-hydrated:14" {
		t.Fatalf("[%s] browser matrix workflow failed: %+v", engineName, val)
	}
	t.Logf("[%s] PASS: reactive=%v csrfBlocked=%v csrfAllowed=%v ws=%v ua=%q",
		engineName, resMap["reactiveText"], resMap["csrfBlockedStatus"], resMap["csrfAllowedStatus"], resMap["wsStatus"], resMap["userAgent"])
}

func findLocalChrome() string {
	for _, cand := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"google-chrome",
		"chromium",
		"chromium-browser",
	} {
		if filepath.IsAbs(cand) {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
			continue
		}
		if p, err := exec.LookPath(cand); err == nil {
			return p
		}
	}
	return ""
}

// TestMultiBrowserEngineMatrix_SSR_CSRF_LiveWS_SDSPA_And_EventFabric verifies RawGo's SSR baseline,
// ImportMap + @rawgo/reactive signals, session + CSRF enforcement, session-scoped EventFabric
// envelopes, and native WebSocket /ws/v2 RPC across Chromium/Chrome, Gecko/Firefox, and WebKit/Safari.
func TestMultiBrowserEngineMatrix_SSR_CSRF_LiveWS_SDSPA_And_EventFabric(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	bindHost := strings.TrimSpace(os.Getenv("RAWGO_BROWSER_MATRIX_BIND_HOST"))
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	_, boundAddr, fabricCount, cleanup := buildMultiBrowserTestServer(t, ctx, net.JoinHostPort(bindHost, "0"))
	defer cleanup()

	_, port, _ := net.SplitHostPort(boundAddr)
	targetHost := strings.TrimSpace(os.Getenv("RAWGO_BROWSER_MATRIX_TARGET_HOST"))
	if targetHost == "" {
		targetHost = "127.0.0.1"
	}
	pageURL := fmt.Sprintf("http://%s:%s/browser-matrix", targetHost, port)

	// 0. Always verify functional zero-JS SSR HTML baseline & CSP headers before running browser engines
	t.Run("SSR_Baseline_ZeroJS_And_StrictCSP", func(t *testing.T) {
		ssrResp, err := http.Get(pageURL)
		if err != nil {
			t.Fatalf("GET %s failed: %v", pageURL, err)
		}
		ssrBytes, _ := io.ReadAll(ssrResp.Body)
		_ = ssrResp.Body.Close()
		ssrHTML := string(ssrBytes)
		csp := ssrResp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "script-src 'unsafe-inline'") {
			t.Fatalf("expected strict CSP without script unsafe-inline, got: %q", csp)
		}
		if !strings.Contains(ssrHTML, "RawGo SSR Baseline Ready") ||
			!strings.Contains(ssrHTML, `action="/browser-matrix/mutate"`) ||
			!strings.Contains(ssrHTML, ">ssr-only</output>") ||
			strings.Contains(ssrHTML, `data-rawgo-hydrated="true"`) {
			t.Fatalf("unexpected SSR baseline HTML:\n%s", ssrHTML)
		}
	})

	ranEngines := 0

	// 1. Chromium / Google Chrome (W3C WebDriver when configured, or local Headless Chrome CLI)
	if chromeWD := strings.TrimSpace(os.Getenv("RAWGO_CHROME_WEBDRIVER_URL")); chromeWD != "" {
		t.Run("Blink_Chromium_WebDriver", func(t *testing.T) {
			runW3CEngineVerification(t, "chromium-blink", chromeWD, pageURL, map[string]any{
				"alwaysMatch": map[string]any{
					"browserName": "chrome",
					"goog:chromeOptions": map[string]any{
						"args": []string{"--headless=new", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage"},
					},
				},
			})
		})
		ranEngines++
	} else if chromeBin := findLocalChrome(); chromeBin != "" {
		t.Run("Blink_Chrome_Headless_Hydration", func(t *testing.T) {
			var jsOut []byte
			var err error
			for attempt := 0; attempt < 2; attempt++ {
				profJS := t.TempDir()
				cmdCtx, cmdCancel := context.WithTimeout(ctx, 25*time.Second)
				jsCmd := exec.CommandContext(cmdCtx, chromeBin,
					"--headless=new", "--no-sandbox", "--disable-gpu", "--disable-software-rasterizer",
					"--disable-dev-shm-usage", "--no-first-run", "--use-mock-keychain",
					"--user-data-dir="+profJS, "--virtual-time-budget=3000", "--dump-dom", pageURL)
				jsOut, err = jsCmd.CombinedOutput()
				cmdCancel()
				if strings.Contains(string(jsOut), "reactive-hydrated:14") {
					break
				}
			}
			if err != nil && !strings.Contains(string(jsOut), "</html>") {
				t.Fatalf("Chrome JS hydration failed: %v (%s)", err, string(jsOut))
			}
			if !strings.Contains(string(jsOut), "reactive-hydrated:14") || !strings.Contains(string(jsOut), `data-rawgo-hydrated="true"`) {
				t.Fatalf("expected @rawgo/reactive hydration in Chrome DOM, got:\n%s", string(jsOut))
			}
		})
		ranEngines++
	}

	// 2. Gecko / Firefox (W3C WebDriver via RAWGO_FIREFOX_WEBDRIVER_URL or local geckodriver)
	firefoxWD := strings.TrimSpace(os.Getenv("RAWGO_FIREFOX_WEBDRIVER_URL"))
	if firefoxWD == "" {
		if gdBin, err := exec.LookPath("geckodriver"); err == nil {
			if ffBin, ffErr := exec.LookPath("firefox"); ffErr == nil {
				_ = ffBin
				ln, _ := net.Listen("tcp", "127.0.0.1:0")
				_, gdPort, _ := net.SplitHostPort(ln.Addr().String())
				_ = ln.Close()
				gdCmd := exec.CommandContext(ctx, gdBin, "--host", "127.0.0.1", "--port", gdPort)
				if gdCmd.Start() == nil {
					t.Cleanup(func() { _ = gdCmd.Process.Kill(); _ = gdCmd.Wait() })
					time.Sleep(800 * time.Millisecond)
					firefoxWD = "http://127.0.0.1:" + gdPort
				}
			}
		}
	}
	if firefoxWD != "" {
		t.Run("Gecko_Firefox_WebDriver", func(t *testing.T) {
			runW3CEngineVerification(t, "firefox-gecko", firefoxWD, pageURL, map[string]any{
				"alwaysMatch": map[string]any{
					"browserName": "firefox",
					"moz:firefoxOptions": map[string]any{
						"args": []string{"-headless"},
					},
				},
			})
		})
		ranEngines++
	}

	// 3. WebKit / Safari Engine (W3C WebDriver via RAWGO_WEBKIT_WEBDRIVER_URL or WebKitWebDriver)
	webkitWD := strings.TrimSpace(os.Getenv("RAWGO_WEBKIT_WEBDRIVER_URL"))
	if webkitWD == "" {
		if wkBin, err := exec.LookPath("WebKitWebDriver"); err == nil {
			ln, _ := net.Listen("tcp", "127.0.0.1:0")
			_, wkPort, _ := net.SplitHostPort(ln.Addr().String())
			_ = ln.Close()
			wkCmd := exec.CommandContext(ctx, wkBin, "--host=127.0.0.1", "--port="+wkPort)
			if wkCmd.Start() == nil {
				t.Cleanup(func() { _ = wkCmd.Process.Kill(); _ = wkCmd.Wait() })
				time.Sleep(800 * time.Millisecond)
				webkitWD = "http://127.0.0.1:" + wkPort
			}
		}
	}
	if webkitWD != "" {
		wkBrowser := strings.TrimSpace(os.Getenv("RAWGO_WEBKIT_BROWSER_NAME"))
		if wkBrowser == "" {
			wkBrowser = "MiniBrowser"
		}
		t.Run("WebKit_SafariEngine_WebDriver", func(t *testing.T) {
			caps := map[string]any{
				"alwaysMatch": map[string]any{
					"browserName": wkBrowser,
				},
			}
			if wkBrowser == "MiniBrowser" {
				caps["alwaysMatch"].(map[string]any)["webkitgtk:browserOptions"] = map[string]any{
					"args": []string{"--automation"},
				}
			}
			runW3CEngineVerification(t, "webkit-safari-engine", webkitWD, pageURL, caps)
		})
		ranEngines++
	}

	if os.Getenv("RAWGO_REQUIRE_ALL_3_BROWSERS") == "1" && ranEngines < 3 {
		t.Fatalf("RAWGO_REQUIRE_ALL_3_BROWSERS=1 required all 3 engines (Blink, Gecko, WebKit), ran %d", ranEngines)
	}
	if firefoxWD != "" || webkitWD != "" {
		if fabricCount.Load() == 0 {
			t.Fatalf("expected session-scoped EventFabric events ingested from W3C browsers, got 0")
		}
	}
}
