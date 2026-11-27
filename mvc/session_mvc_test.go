package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func TestMVCSessionCompositionLoginMultiDeviceStepUpAndTelemetry(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "mvc-session-integration-secret-key-32b!")
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
		PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Email: userID + "@rawgo.local", Roles: []string{"user"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	app.Router.Post("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		sess, err := app.LoginSession(r, "user-mvc-42", r.Header.Get("X-Device"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sess.Set("workspace", "core-eng")
		_ = session.SetTyped(sess, "roles", []string{"admin", "sre"})
		sess.AddFlash("success", "Signed in")
		_, _ = w.Write([]byte(sess.ID() + "|" + app.SessionCSRFToken(r)))
	})

	app.Router.Get("/auth/session-info", func(w http.ResponseWriter, r *http.Request) {
		sess := app.Session(r)
		if sess == nil || sess.UserID() == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		roles, _ := session.GetTyped[[]string](sess, "roles")
		if len(roles) != 2 {
			http.Error(w, "missing typed roles", http.StatusInternalServerError)
			return
		}
		flashes := sess.PopFlashes()
		flashMsg := "none"
		if len(flashes) > 0 {
			flashMsg = flashes[0].Message
		}
		_, _ = w.Write([]byte(sess.UserID() + ":" + sess.Get("workspace") + ":" + flashMsg))
	})

	app.Router.Post("/auth/revoke-others", func(w http.ResponseWriter, r *http.Request) {
		n, err := app.RevokeOtherUserDevices(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if n != 1 {
			t.Fatalf("expected 1 other device revoked, got %d", n)
		}
		w.WriteHeader(http.StatusOK)
	})

	app.Router.Post("/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if err := app.LogoutSession(r); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	// Helper to get a CSRF cookie/token from MVC's security.CSRF middleware
	getMVCFormCSRF := func() (*http.Cookie, string) {
		var tok string
		app.Router.Get("/csrf-bootstrap", func(w http.ResponseWriter, r *http.Request) {
			tok = security.CSRFTokenFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		})
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/csrf-bootstrap", nil))
		for _, ck := range rec.Result().Cookies() {
			if ck.Name == "rawgo_csrf" {
				return ck, tok
			}
		}
		return nil, tok
	}
	csrfCookie, csrfTok := getMVCFormCSRF()

	// 1. Login from Device A (MacBook)
	reqLoginA := httptest.NewRequest(http.MethodPost, "/auth/login", nil)
	reqLoginA.AddCookie(csrfCookie)
	reqLoginA.Header.Set("X-CSRF-Token", csrfTok)
	reqLoginA.Header.Set("X-Device", "MacBook Pro")
	recLoginA := httptest.NewRecorder()
	app.ServeHTTP(recLoginA, reqLoginA)
	if recLoginA.Code != http.StatusOK {
		t.Fatalf("Login A status=%d body=%q", recLoginA.Code, recLoginA.Body.String())
	}
	var sessCookieA *http.Cookie
	for _, ck := range recLoginA.Result().Cookies() {
		if ck.Name == "rawgo_sid" {
			sessCookieA = ck
		}
	}
	if sessCookieA == nil {
		t.Fatal("missing rawgo_sid cookie on Login A")
	}

	// 2. Login from Device B (iPhone)
	time.Sleep(2 * time.Millisecond)
	reqLoginB := httptest.NewRequest(http.MethodPost, "/auth/login", nil)
	reqLoginB.AddCookie(csrfCookie)
	reqLoginB.Header.Set("X-CSRF-Token", csrfTok)
	reqLoginB.Header.Set("X-Device", "iPhone 16")
	recLoginB := httptest.NewRecorder()
	app.ServeHTTP(recLoginB, reqLoginB)
	var sessCookieB *http.Cookie
	for _, ck := range recLoginB.Result().Cookies() {
		if ck.Name == "rawgo_sid" {
			sessCookieB = ck
		}
	}

	// 3. Verify 2 active devices listed for user-mvc-42
	devices, err := app.ListUserDevices(context.Background(), "user-mvc-42")
	if err != nil || len(devices) != 2 {
		t.Fatalf("ListUserDevices count=%d err=%v; want 2", len(devices), err)
	}

	// 4. Device B revokes other devices -> Device A cookie is immediately invalidated
	reqRevoke := httptest.NewRequest(http.MethodPost, "/auth/revoke-others", nil)
	reqRevoke.AddCookie(csrfCookie)
	reqRevoke.AddCookie(sessCookieB)
	reqRevoke.Header.Set("X-CSRF-Token", csrfTok)
	recRevoke := httptest.NewRecorder()
	app.ServeHTTP(recRevoke, reqRevoke)
	if recRevoke.Code != http.StatusOK {
		t.Fatalf("revoke-others status=%d", recRevoke.Code)
	}

	// Device A attempts to access /auth/session-info -> 401 Unauthorized
	reqInfoA := httptest.NewRequest(http.MethodGet, "/auth/session-info", nil)
	reqInfoA.AddCookie(sessCookieA)
	recInfoA := httptest.NewRecorder()
	app.ServeHTTP(recInfoA, reqInfoA)
	if recInfoA.Code != http.StatusUnauthorized {
		t.Fatalf("expected revoked Device A to get 401, got %d", recInfoA.Code)
	}

	// Device B accesses /auth/session-info -> 200 OK and pops flash
	reqInfoB := httptest.NewRequest(http.MethodGet, "/auth/session-info", nil)
	reqInfoB.AddCookie(sessCookieB)
	recInfoB := httptest.NewRecorder()
	app.ServeHTTP(recInfoB, reqInfoB)
	if recInfoB.Code != http.StatusOK || recInfoB.Body.String() != "user-mvc-42:core-eng:Signed in" {
		t.Fatalf("Device B session-info = %d %q", recInfoB.Code, recInfoB.Body.String())
	}

	// 5. Verify SessionStats and telemetry counter
	st := app.SessionStats()
	if st.RegeneratedTotal < 2 || st.DestroyedTotal < 1 {
		t.Fatalf("unexpected SessionStats: %+v", st)
	}
	if app.Metrics.Counter("rawgo_session_events_total").Value() == 0 {
		t.Fatal("expected rawgo_session_events_total metric > 0")
	}
}
