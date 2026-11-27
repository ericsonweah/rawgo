package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

func TestStandaloneSessionShowcaseEndToEnd(t *testing.T) {
	mgr, err := session.NewManager(session.Options{
		Store:              session.NewBoundedMemoryStore(1024),
		Secret:             []byte("test-standalone-showcase-secret!"),
		CookieName:         "showcase_sid",
		IdleTimeout:        10 * time.Minute,
		AbsoluteLifetime:   time.Hour,
		BindUserAgent:      true,
		MaxSessionsPerUser: 2,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	h := NewStandaloneMux(mgr)
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome/156.0"

	// 1. Bootstrap CSRF
	r1 := httptest.NewRequest(http.MethodGet, "/csrf", nil)
	r1.Header.Set("User-Agent", ua)
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("GET /csrf status = %d", w1.Code)
	}
	ckPreAuth := w1.Result().Cookies()[0]
	var csrf1 map[string]string
	_ = json.Unmarshal(w1.Body.Bytes(), &csrf1)

	// 2. Add item to cart pre-login
	r2 := httptest.NewRequest(http.MethodPost, "/cart/add?item=titan-key", nil)
	r2.Header.Set("User-Agent", ua)
	r2.Header.Set("X-CSRF-Token", csrf1["csrf_token"])
	r2.AddCookie(ckPreAuth)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("POST /cart/add status = %d", w2.Code)
	}

	// 3. Login rotates session ID & CSRF token while keeping cart
	r3 := httptest.NewRequest(http.MethodPost, "/login?user=alice", nil)
	r3.Header.Set("User-Agent", ua)
	r3.Header.Set("X-CSRF-Token", csrf1["csrf_token"])
	r3.AddCookie(ckPreAuth)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, r3)
	if w3.Code != http.StatusOK {
		t.Fatalf("POST /login status = %d", w3.Code)
	}
	ckAuth := w3.Result().Cookies()[0]
	if ckAuth.Value == ckPreAuth.Value {
		t.Fatal("expected session cookie rotation on login")
	}
	var loginResp map[string]any
	_ = json.Unmarshal(w3.Body.Bytes(), &loginResp)
	postLoginCSRF, _ := loginResp["csrf_token"].(string)

	// 4. Old pre-auth cookie must be rejected
	rOld := httptest.NewRequest(http.MethodGet, "/me", nil)
	rOld.Header.Set("User-Agent", ua)
	rOld.AddCookie(ckPreAuth)
	wOld := httptest.NewRecorder()
	h.ServeHTTP(wOld, rOld)
	if wOld.Code != http.StatusUnauthorized {
		t.Fatalf("expected old pre-auth cookie to be rejected with 401, got %d", wOld.Code)
	}

	// 5. Step-up protected route succeeds with new cookie + post-login CSRF token
	rSudo := httptest.NewRequest(http.MethodPost, "/sudo/api-keys/rotate", nil)
	rSudo.Header.Set("User-Agent", ua)
	rSudo.Header.Set("X-CSRF-Token", postLoginCSRF)
	rSudo.AddCookie(ckAuth)
	wSudo := httptest.NewRecorder()
	h.ServeHTTP(wSudo, rSudo)
	if wSudo.Code != http.StatusOK || wSudo.Body.String() != "api-key-rotated" {
		t.Fatalf("POST /sudo/api-keys/rotate = %d %q", wSudo.Code, wSudo.Body.String())
	}

	// 6. Logout destroys session
	rLogout := httptest.NewRequest(http.MethodPost, "/logout", nil)
	rLogout.Header.Set("User-Agent", ua)
	rLogout.Header.Set("X-CSRF-Token", postLoginCSRF)
	rLogout.AddCookie(ckAuth)
	wLogout := httptest.NewRecorder()
	h.ServeHTTP(wLogout, rLogout)
	if wLogout.Code != http.StatusNoContent {
		t.Fatalf("POST /logout status = %d", wLogout.Code)
	}
}
