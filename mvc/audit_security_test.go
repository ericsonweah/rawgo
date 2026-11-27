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
