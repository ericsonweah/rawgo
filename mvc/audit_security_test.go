package mvc_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func TestAuditMVCCatalogMatchesModuleRequirements(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	required := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.HasPrefix(fields[0], "github.com/ericsonweah/rawgo/primitives/") {
			required[fields[0]] = fields[1]
		}
	}
	for _, primitive := range mvc.IntegratedPrimitives() {
		if version := required[primitive.ModulePath]; primitive.Version != version {
			t.Errorf("%s catalog version %s differs from required version %s", primitive.Name, primitive.Version, version)
		}
	}
}

func TestAuditMVCTenantAndCSRFTrustBoundaries(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-audit-mvc-disposable-secret")
	cfg.Set("DATA_DIR", t.TempDir())
	app, err := mvc.New(mvc.Options{
		Config:    cfg,
		LogWriter: io.Discard,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Roles: []string{"admin"}, Attributes: map[string]string{"tenant_id": userID}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	app.Router.Get("/audit/tenant", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, store.CurrentTenantID(r.Context()))
	})
	app.Router.Post("/api/audit/write", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, tc := range []struct {
		name, identity, requested string
		status                    int
	}{
		{"anonymous", "", "alpha", 403},
		{"admin-cannot-switch-with-header", "alpha", "beta", 403},
		{"default-is-a-tenant", "default", "beta", 403},
		{"matching", "alpha", "alpha", 200},
		{"derived", "alpha", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/audit/tenant", nil)
			if tc.identity != "" {
				token, err := app.TokenSigner.Sign(tc.identity, time.Minute, nil)
				if err != nil {
					t.Fatal(err)
				}
				r.Header.Set("Authorization", "Bearer "+token)
			}
			r.Header.Set("X-Tenant-ID", tc.requested)
			w := httptest.NewRecorder()
			app.ServeHTTP(w, r)
			if w.Code != tc.status || (tc.status == 200 && w.Body.String() != tc.identity) {
				t.Fatalf("tenant boundary: status=%d body=%q", w.Code, w.Body.String())
			}
		})
	}
	for _, header := range []string{"Authorization", "X-Requested-With", "X-RawGo-RPC-Version", "X-SD-JWT-Presentation"} {
		t.Run(header, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/audit/write", nil)
			r.Header.Set(header, "Bearer invalid")
			w := httptest.NewRecorder()
			app.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("unverified %s bypassed CSRF: %d", header, w.Code)
			}
		})
	}
	token, err := app.TokenSigner.Sign("alpha", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/audit/write", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("verified API token: %d %s", w.Code, w.Body.String())
	}
	t.Run("inspector-broadcast-is-private", func(t *testing.T) {
		server := httptest.NewServer(app)
		defer server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		guest, err := realtime.DialWebSocket(ctx, server.URL+"/ws/live", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer guest.Close()
		admin, err := realtime.DialWebSocket(ctx, server.URL+"/ws/live", http.Header{"Authorization": {"Bearer " + token}})
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		for i, c := range []*realtime.WSConn{guest, admin} {
			if err := c.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if err := c.WriteJSON(realtime.LiveEnvelope{Type: "join", AckID: "join-audit", Payload: map[string]any{"room": "inspector:hot_reload"}}); err != nil {
				t.Fatal(err)
			}
			var ack realtime.LiveEnvelope
			if err := c.ReadJSON(&ack); err != nil {
				t.Fatal(err)
			}
			payload, _ := ack.Payload.(map[string]any)
			if ack.Type != "ack" || payload["ok"] != (i == 1) {
				t.Fatalf("inspector authorization: %+v", ack)
			}
		}
		app.TriggerHotReload("audit", "private-path", "", "private diagnostic")
		var event realtime.LiveEnvelope
		if err := admin.ReadJSON(&event); err != nil {
			t.Fatal(err)
		}
		if event.Type != "inspector.hot_reload" {
			t.Fatalf("admin diagnostic: %+v", event)
		}
		if err := guest.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		err = guest.ReadJSON(&event)
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("guest received diagnostic or unexpected error: %+v, %v", event, err)
		}
	})
}

func TestAuditInspectorMultiTransportAdminBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-audit-inspector-secret-key-32b")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := mvc.New(mvc.Options{
		Config:    cfg,
		LogWriter: io.Discard,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			if userID == "root-admin" {
				return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
			}
			return &security.Principal{ID: userID, Roles: []string{"member"}, Attributes: map[string]string{"tenant_id": "tenant-a"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	adminTok, err := app.TokenSigner.Sign("root-admin", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	memberTok, err := app.TokenSigner.Sign("regular-member", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. HTTP GET & POST denial for anonymous (401) and non-admin (403), allow for admin (200)
	for _, p := range []string{"/_rawgo/inspector", "/api/inspector/snapshot", "/_rawgo/inspector/rca", "/_rawgo/inspector/waf/telemetry"} {
		anonW := httptest.NewRecorder()
		app.ServeHTTP(anonW, httptest.NewRequest(http.MethodGet, p, nil))
		if anonW.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET %s expected 401, got %d", p, anonW.Code)
		}

		memReq := httptest.NewRequest(http.MethodGet, p, nil)
		memReq.Header.Set("Authorization", "Bearer "+memberTok)
		memW := httptest.NewRecorder()
		app.ServeHTTP(memW, memReq)
		if memW.Code != http.StatusForbidden {
			t.Fatalf("member GET %s expected 403, got %d", p, memW.Code)
		}

		admReq := httptest.NewRequest(http.MethodGet, p, nil)
		admReq.Header.Set("Authorization", "Bearer "+adminTok)
		admW := httptest.NewRecorder()
		app.ServeHTTP(admW, admReq)
		if admW.Code != http.StatusOK {
			t.Fatalf("admin GET %s expected 200, got %d", p, admW.Code)
		}
	}

	// Verify /_rawgo/inspector/eventsource/timetravel also denies anonymous (401) and non-admin (403)
	esAnonW := httptest.NewRecorder()
	app.ServeHTTP(esAnonW, httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/eventsource/timetravel?stream_id=missing", nil))
	if esAnonW.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /_rawgo/inspector/eventsource/timetravel expected 401, got %d", esAnonW.Code)
	}
	esMemReq := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/eventsource/timetravel?stream_id=missing", nil)
	esMemReq.Header.Set("Authorization", "Bearer "+memberTok)
	esMemW := httptest.NewRecorder()
	app.ServeHTTP(esMemW, esMemReq)
	if esMemW.Code != http.StatusForbidden {
		t.Fatalf("member GET /_rawgo/inspector/eventsource/timetravel expected 403, got %d", esMemW.Code)
	}

	// 2. Direct ExecuteOperation boundary
	if _, err := app.ExecuteOperation(ctx, "inspector.snapshot", nil); !errors.Is(err, mvc.ErrInspectorUnauthenticated) {
		t.Fatalf("expected ErrInspectorUnauthenticated on anonymous ExecuteOperation, got %v", err)
	}
	if _, err := app.ExecuteOperation(ctx, "inspector.snapshot", map[string]any{"auth_token": memberTok}); !errors.Is(err, mvc.ErrInspectorForbidden) {
		t.Fatalf("expected ErrInspectorForbidden on member ExecuteOperation, got %v", err)
	}
	if _, err := app.ExecuteOperation(ctx, "inspector.snapshot", map[string]any{"auth_token": adminTok}); err != nil {
		t.Fatalf("expected admin ExecuteOperation to succeed, got %v", err)
	}

	// 3. Unified WS, TCP, and UDP boundaries
	addr := app.UnifiedServer.Addr()

	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wsCli.Close(rawunified.CloseNormalClosure, "done") }()
	if env, err := wsCli.Call(ctx, "inspector.snapshot", map[string]any{}); err == nil && env.Status == 200 {
		t.Fatalf("anonymous WS inspector.snapshot unexpectedly allowed: %+v", env)
	}
	if env, err := wsCli.Call(ctx, "inspector.snapshot", map[string]any{"auth_token": memberTok}); err == nil && env.Status == 200 {
		t.Fatalf("member WS inspector.snapshot unexpectedly allowed: %+v", env)
	}
	if env, err := wsCli.Call(ctx, "inspector.snapshot", map[string]any{"auth_token": adminTok}); err != nil || env.Status != 200 {
		t.Fatalf("admin WS inspector.snapshot failed: env=%+v err=%v", env, err)
	}

	tcpCli, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tcpCli.Close() }()
	var tcpOut map[string]any
	if resp, err := tcpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{}, &tcpOut); err == nil && resp.Status == 200 {
		t.Fatalf("anonymous TCP INSPECTOR.SNAPSHOT unexpectedly allowed: %+v", resp)
	}
	if resp, err := tcpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{"auth_token": memberTok}, &tcpOut); err == nil && resp.Status == 200 {
		t.Fatalf("member TCP INSPECTOR.SNAPSHOT unexpectedly allowed: %+v", resp)
	}
	if resp, err := tcpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{"auth_token": adminTok}, &tcpOut); err != nil || resp.Status != 200 {
		t.Fatalf("admin TCP INSPECTOR.SNAPSHOT failed: resp=%+v err=%v", resp, err)
	}

	udpCli, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udpCli.Close() }()
	var udpOut map[string]any
	if _, err := udpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{}, &udpOut); err == nil && udpOut["ok"] == true {
		t.Fatalf("anonymous UDP INSPECTOR.SNAPSHOT unexpectedly allowed: %+v", udpOut)
	}
	udpOut = nil
	if _, err := udpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{"auth_token": memberTok}, &udpOut); err == nil && udpOut["ok"] == true {
		t.Fatalf("member UDP INSPECTOR.SNAPSHOT unexpectedly allowed: %+v", udpOut)
	}
	udpOut = nil
	if _, err := udpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{"auth_token": adminTok}, &udpOut); err != nil || udpOut["ok"] != true {
		t.Fatalf("admin UDP INSPECTOR.SNAPSHOT failed: out=%+v err=%v", udpOut, err)
	}
}

func TestAuditEndpointAuthCSRFAndRealtimeTransportBoundaries(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-audit-a15-endpoint-secret-32b")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := mvc.New(mvc.Options{
		Config:    cfg,
		LogWriter: io.Discard,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			switch userID {
			case "root-admin":
				return &security.Principal{ID: userID, Roles: []string{"admin"}, Attributes: map[string]string{"tenant_id": "alpha"}}, nil
			case "alpha-member":
				return &security.Principal{ID: userID, Roles: []string{"member"}, Attributes: map[string]string{"tenant_id": "alpha"}}, nil
			default:
				return &security.Principal{ID: userID, Roles: []string{"member"}, Attributes: map[string]string{"tenant_id": userID}}, nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	adminTok, err := app.TokenSigner.Sign("root-admin", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	memberTok, err := app.TokenSigner.Sign("alpha-member", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Built-in subsystem & diagnostic endpoints deny anonymous access (401)
	for _, path := range []string{
		"/_rawgo/angluin/status",
		"/api/tsdb/query?query=up",
		"/api/ws/metrics",
		"/_rawgo/waf/telemetry",
		"/api/waf/telemetry",
	} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET %s expected 401, got %d (%s)", path, w.Code, w.Body.String())
		}
	}

	// WAF telemetry & inspect require admin (member gets 403, admin gets 200)
	wafMemReq := httptest.NewRequest(http.MethodGet, "/api/waf/telemetry", nil)
	wafMemReq.Header.Set("Authorization", "Bearer "+memberTok)
	wafMemW := httptest.NewRecorder()
	app.ServeHTTP(wafMemW, wafMemReq)
	if wafMemW.Code != http.StatusForbidden {
		t.Fatalf("member GET /api/waf/telemetry expected 403, got %d", wafMemW.Code)
	}
	wafAdmReq := httptest.NewRequest(http.MethodGet, "/api/waf/telemetry", nil)
	wafAdmReq.Header.Set("Authorization", "Bearer "+adminTok)
	wafAdmW := httptest.NewRecorder()
	app.ServeHTTP(wafAdmW, wafAdmReq)
	if wafAdmW.Code != http.StatusOK {
		t.Fatalf("admin GET /api/waf/telemetry expected 200, got %d", wafAdmW.Code)
	}

	// 2. Session-authenticated requests NEVER bypass CSRF via Content-Type or Authorization headers,
	// including on previously exempted /_rawgo/inspector/*, /api/*, and /admin/* routes.
	app.Router.Post("/test/login-session", func(w http.ResponseWriter, r *http.Request) {
		uid := strings.TrimSpace(r.URL.Query().Get("uid"))
		sess, lErr := app.LoginSession(r, uid, "AuditBrowser")
		if lErr != nil {
			http.Error(w, lErr.Error(), http.StatusInternalServerError)
			return
		}
		sess.Set("tenant_id", "alpha")
		w.WriteHeader(http.StatusNoContent)
	})
	csrfSeedW := httptest.NewRecorder()
	app.ServeHTTP(csrfSeedW, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var csrfCookie *http.Cookie
	for _, c := range csrfSeedW.Result().Cookies() {
		if strings.Contains(strings.ToLower(c.Name), "csrf") {
			csrfCookie = c
		}
	}
	if csrfCookie == nil {
		t.Fatalf("expected CSRF cookie on GET /healthz, got cookies=%+v", csrfSeedW.Result().Cookies())
	}

	// Perform login with valid CSRF token to obtain a genuine admin session cookie
	app.Router.Get("/test/csrf-token", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, security.CSRFTokenFromContext(r.Context()))
	})
	tokReq := httptest.NewRequest(http.MethodGet, "/test/csrf-token", nil)
	tokReq.AddCookie(csrfCookie)
	tokW := httptest.NewRecorder()
	app.ServeHTTP(tokW, tokReq)
	csrfToken := strings.TrimSpace(tokW.Body.String())

	loginReq := httptest.NewRequest(http.MethodPost, "/test/login-session?uid=root-admin", nil)
	loginReq.AddCookie(csrfCookie)
	loginReq.Header.Set("X-CSRF-Token", csrfToken)
	loginW := httptest.NewRecorder()
	app.ServeHTTP(loginW, loginReq)
	if loginW.Code != http.StatusNoContent {
		t.Fatalf("session login failed: %d %s", loginW.Code, loginW.Body.String())
	}
	var sessCookie *http.Cookie
	for _, c := range loginW.Result().Cookies() {
		if c.Name != csrfCookie.Name && c.Value != "" {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatalf("expected session cookie after login, got cookies=%+v", loginW.Result().Cookies())
	}

	for _, ct := range []string{"application/json", "application/octet-stream", "application/xml"} {
		for _, target := range []string{"/_rawgo/inspector/hot-reload", "/api/bdd/prove"} {
			noCSRF := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"formula_a":"x","formula_b":"x"}`))
			noCSRF.AddCookie(sessCookie)
			noCSRF.AddCookie(csrfCookie)
			noCSRF.Header.Set("Content-Type", ct)
			noCSRF.Header.Set("Authorization", "Bearer "+adminTok) // Even valid bearer must NOT bypass CSRF when session cookie is active!
			w := httptest.NewRecorder()
			app.ServeHTTP(w, noCSRF)
			if w.Code != http.StatusForbidden {
				t.Fatalf("session POST %s with Content-Type %s bypassed CSRF: status=%d body=%s", target, ct, w.Code, w.Body.String())
			}
		}
	}

	// AdminPanel (/admin/api/...) must NOT bypass CSRF on unverified Authorization header or active session
	adminPanelNoCSRF := httptest.NewRequest(http.MethodPost, "/admin/api/cms/pages", strings.NewReader(`{"title":"x"}`))
	adminPanelNoCSRF.AddCookie(sessCookie)
	adminPanelNoCSRF.Header.Set("Content-Type", "application/json")
	adminPanelNoCSRF.Header.Set("Authorization", "Bearer unverified-token")
	adminPanelW := httptest.NewRecorder()
	app.ServeHTTP(adminPanelW, adminPanelNoCSRF)
	if adminPanelW.Code != http.StatusForbidden {
		t.Fatalf("AdminPanel session POST with unverified Bearer bypassed CSRF: status=%d body=%s", adminPanelW.Code, adminPanelW.Body.String())
	}

	// With valid CSRF token, session-authenticated admin POST succeeds
	withCSRF := httptest.NewRequest(http.MethodPost, "/_rawgo/inspector/hot-reload", strings.NewReader(`{"kind":"view","message":"ok"}`))
	withCSRF.AddCookie(sessCookie)
	withCSRF.AddCookie(csrfCookie)
	withCSRF.Header.Set("Content-Type", "application/json")
	withCSRF.Header.Set("X-CSRF-Token", csrfToken)
	withCSRFW := httptest.NewRecorder()
	app.ServeHTTP(withCSRFW, withCSRF)
	if withCSRFW.Code != http.StatusOK {
		t.Fatalf("session POST /_rawgo/inspector/hot-reload with valid CSRF expected 200, got %d (%s)", withCSRFW.Code, withCSRFW.Body.String())
	}

	// 3. Realtime /ws/live room boundaries, /ws/v2 header-spoof rejection & session revocation
	srv := httptest.NewServer(app)
	defer srv.Close()

	// /ws/live denies anonymous join to admin, tenant:alpha, and user:alpha-member, and denies alpha-member join to tenant:beta & admin
	guestLive, err := realtime.DialWebSocket(ctx, srv.URL+"/ws/live", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer guestLive.Close()
	for _, protectedRoom := range []string{"admin", "admin:ops", "tenant:alpha", "user:alpha-member"} {
		_ = guestLive.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := guestLive.WriteJSON(realtime.LiveEnvelope{Type: "join", AckID: "g-" + protectedRoom, Payload: map[string]any{"room": protectedRoom}}); err != nil {
			t.Fatal(err)
		}
		var ack realtime.LiveEnvelope
		if err := guestLive.ReadJSON(&ack); err != nil {
			t.Fatal(err)
		}
		pl, _ := ack.Payload.(map[string]any)
		if pl["ok"] == true {
			t.Fatalf("anonymous /ws/live unexpectedly allowed room %q: %+v", protectedRoom, ack)
		}
	}

	memLive, err := realtime.DialWebSocket(ctx, srv.URL+"/ws/live", http.Header{"Authorization": {"Bearer " + memberTok}})
	if err != nil {
		t.Fatal(err)
	}
	defer memLive.Close()
	for _, tc := range []struct {
		room string
		ok   bool
	}{
		{"tenant:alpha", true},
		{"tenant:beta", false},
		{"user:alpha-member", true},
		{"user:other-user", false},
		{"admin", false},
	} {
		_ = memLive.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := memLive.WriteJSON(realtime.LiveEnvelope{Type: "join", AckID: "m-" + tc.room, Payload: map[string]any{"room": tc.room}}); err != nil {
			t.Fatal(err)
		}
		var ack realtime.LiveEnvelope
		if err := memLive.ReadJSON(&ack); err != nil {
			t.Fatal(err)
		}
		pl, _ := ack.Payload.(map[string]any)
		if (pl["ok"] == true) != tc.ok {
			t.Fatalf("member /ws/live join %q got ok=%v, want %v (%+v)", tc.room, pl["ok"], tc.ok, ack)
		}
	}

	// /ws/v2 rejects X-Principal spoofing and mismatched X-Tenant spoofing
	wsSpoofURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/v2"
	if _, err := app.DialWS(ctx, wsSpoofURL, func(cc *rawws.ClientConfig) {
		cc.Headers = http.Header{"X-Principal": {"root-admin"}}
	}); err == nil {
		t.Fatal("expected /ws/v2 upgrade with spoofed X-Principal to be rejected")
	}
	if _, err := app.DialWS(ctx, wsSpoofURL, func(cc *rawws.ClientConfig) {
		cc.Headers = http.Header{"X-Tenant": {"beta"}}
	}); err == nil {
		t.Fatal("expected /ws/v2 upgrade with unverified X-Tenant to be rejected")
	}

	// /ws/v2 session-authenticated connection is terminated when user sessions are revoked
	wsSessionCli, err := app.DialWS(ctx, wsSpoofURL, func(cc *rawws.ClientConfig) {
		cc.Headers = http.Header{"Cookie": {sessCookie.Name + "=" + sessCookie.Value}}
	})
	if err != nil {
		t.Fatalf("DialWS with valid session cookie failed: %v", err)
	}
	defer func() { _ = wsSessionCli.Close(1000, "done") }()
	if _, err := wsSessionCli.Call(ctx, "system.ping", nil); err != nil {
		t.Fatalf("initial /ws/v2 system.ping failed: %v", err)
	}
	if _, err := app.RevokeAllUserDevices(ctx, "root-admin"); err != nil {
		t.Fatalf("RevokeAllUserDevices failed: %v", err)
	}
	// After session revocation, both HTTP and /ws/v2 reject the revoked session
	postRevokeHTTP := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/snapshot", nil)
	postRevokeHTTP.AddCookie(sessCookie)
	postRevokeW := httptest.NewRecorder()
	app.ServeHTTP(postRevokeW, postRevokeHTTP)
	if postRevokeW.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session HTTP GET expected 401, got %d", postRevokeW.Code)
	}

	time.Sleep(50 * time.Millisecond)
	callCtx, callCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer callCancel()
	if _, err := wsSessionCli.Call(callCtx, "system.ping", nil); err == nil {
		t.Fatal("expected /ws/v2 RPC call to fail after RevokeAllUserDevices")
	}

	// 4. Unified WS, TCP, and UDP cross-tenant & default-tenant isolation
	uAddr := app.UnifiedServer.Addr()
	uWS, err := rawunified.DialWS(ctx, "ws://"+uAddr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = uWS.Close(rawunified.CloseNormalClosure, "done") }()
	if env, err := uWS.Call(ctx, "waf.telemetry", map[string]any{}); err == nil && env.Status == 200 {
		t.Fatalf("anonymous WS waf.telemetry unexpectedly allowed: %+v", env)
	}
	if env, err := uWS.Call(ctx, "eloquent.live_query.subscribe", map[string]any{"table": "orders", "tenant_id": "beta"}); err == nil && env.Status == 200 {
		t.Fatalf("anonymous WS eloquent.live_query.subscribe to beta unexpectedly allowed: %+v", env)
	}

	uTCP, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(uAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = uTCP.Close() }()
	var tcpSub map[string]any
	if resp, err := uTCP.CallJSON(ctx, "ELOQUENT.SUBSCRIBE orders.*", map[string]any{"tenant_id": "beta"}, &tcpSub); err == nil && resp.Status == 200 {
		t.Fatalf("anonymous TCP ELOQUENT.SUBSCRIBE to beta unexpectedly allowed: %+v", resp)
	}
	// Authenticated "alpha" member cannot subscribe to "default" or "beta" ("default" is a tenant, not a wildcard)
	if resp, err := uTCP.CallJSON(ctx, "ELOQUENT.SUBSCRIBE orders.*", map[string]any{"auth_token": memberTok, "tenant_id": "default"}, &tcpSub); err == nil && resp.Status == 200 {
		t.Fatalf("alpha-member TCP ELOQUENT.SUBSCRIBE to default unexpectedly allowed: %+v", resp)
	}

	uUDP, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(uAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = uUDP.Close() }()
	var udpSub map[string]any
	if _, err := uUDP.CallJSON(ctx, "ELOQUENT.SUBSCRIBE orders.*", map[string]any{"tenant_id": "beta"}, &udpSub); err == nil && udpSub["status"] == "subscribed" {
		t.Fatalf("anonymous UDP ELOQUENT.SUBSCRIBE to beta unexpectedly allowed: %+v", udpSub)
	}
}
