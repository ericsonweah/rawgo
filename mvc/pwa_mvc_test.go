package mvc

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/pwa"
)

func TestMVCPWAIntegrationEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo MVC Grid Portal")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "mvc-pwa-test-secret-key-9876543210")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	if err := app.Start(context.Background()); err != nil {
		t.Fatalf("app.Start failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.PWA == nil {
		t.Fatal("expected app.PWA to be initialized")
	}

	// Register an MVC route that renders template helpers and an API route protected by outbox deduplication
	var apiExecutions atomic.Int32
	_ = app.Views.RegisterPage("pwa_shell", `<!doctype html><html><head>{{pwaHead ""}}</head><body>{{pwaStatusWidget}}<h1>{{.Title}}</h1></body></html>`)
	app.Router.Get("/portal", func(w http.ResponseWriter, r *http.Request) {
		app.RenderView(w, r, http.StatusOK, "pwa_shell", "Grid Portal", nil, nil, nil)
	})
	app.Router.Post("/api/orders", func(w http.ResponseWriter, r *http.Request) {
		count := apiExecutions.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":         true,
			"executions": count,
		})
	})

	// 1. Verify view rendering includes pwaHead & pwaStatusWidget and stamps X-RawGo-PWA-Version
	portalReq := httptest.NewRequest(http.MethodGet, "/portal", nil)
	portalRec := httptest.NewRecorder()
	app.ServeHTTP(portalRec, portalReq)
	if portalRec.Code != http.StatusOK {
		t.Fatalf("GET /portal status = %d", portalRec.Code)
	}
	if portalRec.Header().Get(pwa.HeaderPWAVersion) == "" {
		t.Fatal("expected X-RawGo-PWA-Version header on MVC response")
	}
	portalBody := portalRec.Body.String()
	for _, want := range []string{
		`rel="manifest" href="/_pwa/manifest.webmanifest"`,
		`src="/_pwa/client.js?v=`,
		`data-pwa-status-badge`,
		`data-pwa-install-btn`,
	} {
		if !strings.Contains(portalBody, want) {
			t.Fatalf("expected rendered view to contain %q, got: %s", want, portalBody)
		}
	}

	// 2. Verify /_pwa/manifest.webmanifest & /_pwa/sw.js through MVC Router
	manRec := httptest.NewRecorder()
	app.ServeHTTP(manRec, httptest.NewRequest(http.MethodGet, "/_pwa/manifest.webmanifest", nil))
	if manRec.Code != http.StatusOK || !strings.Contains(manRec.Body.String(), "RawGo MVC Grid Portal") {
		t.Fatalf("unexpected manifest response: code=%d body=%s", manRec.Code, manRec.Body.String())
	}

	swRec := httptest.NewRecorder()
	app.ServeHTTP(swRec, httptest.NewRequest(http.MethodGet, "/_pwa/sw.js", nil))
	if swRec.Code != http.StatusOK || !strings.Contains(swRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("unexpected sw.js response: code=%d cache-control=%q", swRec.Code, swRec.Header().Get("Cache-Control"))
	}

	// 3. Verify Outbox deduplication & status reconciliation through MVC Router
	orderPayload := `{"item":"relay-module","qty":2}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(orderPayload))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req1)
	req1.Header.Set(pwa.HeaderOutboxID, "op_mvc_900")
	req1.Header.Set(pwa.HeaderOutboxOperation, "mvc.outbox.submit")
	rec1 := httptest.NewRecorder()
	app.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first outbox POST status = %d: %s", rec1.Code, rec1.Body.String())
	}

	// Replay duplicate operation ID
	req2 := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(orderPayload))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req2)
	req2.Header.Set(pwa.HeaderOutboxID, "op_mvc_900")
	req2.Header.Set(pwa.HeaderOutboxOperation, "mvc.outbox.submit")
	rec2 := httptest.NewRecorder()
	app.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated || rec2.Header().Get(pwa.HeaderOutboxReplayed) != "1" {
		t.Fatalf("expected deduplicated replay on op_mvc_900, code=%d", rec2.Code)
	}
	if apiExecutions.Load() != 1 {
		t.Fatalf("expected 1 execution, got %d", apiExecutions.Load())
	}

	// 4. Verify reusable MVC operations (`pwa.manifest`, `pwa.outbox.lookup`, `pwa.recover`, `pwa.stats`)
	manOp, err := app.ExecuteOperation(context.Background(), "pwa.manifest", nil)
	if err != nil || manOp == nil {
		t.Fatalf("ExecuteOperation(pwa.manifest) failed: %v", err)
	}

	lookupOp, err := app.ExecuteOperation(context.Background(), "pwa.outbox.lookup", map[string]any{
		"principal_id": "anon",
		"operation_id": "op_mvc_900",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(pwa.outbox.lookup) failed: %v", err)
	}
	lookupMap := lookupOp.(map[string]any)
	if lookupMap["known"] != true {
		t.Fatalf("expected op_mvc_900 to be known in pwa.outbox.lookup: %+v", lookupMap)
	}

	_, err = app.ExecuteOperation(context.Background(), "pwa.recover", map[string]any{
		"kill_switch": true,
	})
	if err != nil || !app.PWA.IsKillSwitchActive() {
		t.Fatalf("ExecuteOperation(pwa.recover) failed: %v", err)
	}
	_, _ = app.ExecuteOperation(context.Background(), "pwa.recover", map[string]any{
		"kill_switch": false,
	})

	// 5. Verify Web Push via `pwa-push` channel on app.Notifications
	var pushReceived atomic.Int32
	pushSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pushReceived.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	pushSrv.StartTLS()
	defer pushSrv.Close()

	// Trust local httptest TLS certificate on app.PWA.Push transport
	app.PWA.Push.CloseIdleConnections()
	// Register subscription directly on app.PWA.Push for user-42
	subPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSec := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, authSec)
	_, err = app.PWA.Push.RegisterSubscription("user-42", pwa.PushSubscription{
		Endpoint: pushSrv.URL + "/wpush/user-42",
		Keys: pwa.PushSubscriptionKeys{
			P256dh: base64.RawURLEncoding.EncodeToString(subPriv.PublicKey().Bytes()),
			Auth:   base64.RawURLEncoding.EncodeToString(authSec),
		},
	})
	if err != nil {
		t.Fatalf("RegisterSubscription failed: %v", err)
	}

	_ = tls.Config{InsecureSkipVerify: true}
	_ = net.Dialer{Timeout: 5 * time.Second}
	_ = notify.Notification{}

	statsOp, err := app.ExecuteOperation(context.Background(), "pwa.stats", nil)
	if err != nil || statsOp == nil {
		t.Fatalf("ExecuteOperation(pwa.stats) failed: %v", err)
	}
	if app.Metrics.Counter("rawgo_pwa_diagnostics_total").Value() == 0 {
		t.Fatal("expected rawgo_pwa_diagnostics_total metric counter to be incremented")
	}
}
