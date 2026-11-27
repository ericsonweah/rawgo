package session_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

func TestCookieAttributesDuplicateCookiesAndTrustedProxies(t *testing.T) {
	secret := []byte("http-security-secret-key-16bytes")
	mgr, err := session.NewManager(session.Options{
		Secret:            secret,
		CookieName:        "__Host-rawgo_sid",
		CookiePath:        "/app",
		CookieDomain:      "example.com",
		SecureCookie:      true,
		SameSite:          http.SameSiteStrictMode,
		SessionOnlyCookie: true,
		BindIPPrefix:      true,
		TrustedProxies:    []string{"10.0.0.0/8", "127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	h := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if r.Method == http.MethodPost {
			s.SetUserID("u-cookie")
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(s.UserID() + "|" + s.DeviceInfo().ClientIP))
	}))

	// 1. Login behind a trusted proxy (10.1.2.3) with X-Forwarded-For: 198.51.100.44, 10.1.2.1
	reqLogin := httptest.NewRequest(http.MethodPost, "/app/login", nil)
	reqLogin.RemoteAddr = "10.1.2.3:45678"
	reqLogin.Header.Set("X-Forwarded-For", "203.0.113.1, 198.51.100.44, 10.1.2.1")
	recLogin := httptest.NewRecorder()
	h.ServeHTTP(recLogin, reqLogin)

	cks := recLogin.Result().Cookies()
	if len(cks) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cks))
	}
	ck := cks[0]
	if ck.Name != "__Host-rawgo_sid" || ck.Path != "/app" || ck.Domain != "example.com" || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unexpected cookie attributes: %+v", ck)
	}
	if ck.MaxAge != 0 {
		t.Fatalf("expected SessionOnlyCookie to omit MaxAge, got %d", ck.MaxAge)
	}

	// 2. Duplicate cookies: send an invalid/stale cookie FIRST and the valid cookie SECOND
	reqDup := httptest.NewRequest(http.MethodGet, "/app/me", nil)
	reqDup.RemoteAddr = "10.1.2.9:45679"
	reqDup.Header.Set("X-Forwarded-For", "198.51.100.200") // same /24 as 198.51.100.44
	reqDup.AddCookie(&http.Cookie{Name: "__Host-rawgo_sid", Value: "stale_invalid_cookie_value"})
	reqDup.AddCookie(ck)
	recDup := httptest.NewRecorder()
	h.ServeHTTP(recDup, reqDup)
	if recDup.Body.String() != "u-cookie|198.51.100.44" {
		t.Fatalf("duplicate cookie resolution or trusted proxy IP failed: got %q", recDup.Body.String())
	}

	// 3. Untrusted direct peer (192.0.2.99) spoofing X-Forwarded-For: 198.51.100.44 MUST be rejected by BindIPPrefix!
	reqSpoof := httptest.NewRequest(http.MethodGet, "/app/me", nil)
	reqSpoof.RemoteAddr = "192.0.2.99:55555" // NOT in 10.0.0.0/8 or 127.0.0.1
	reqSpoof.Header.Set("X-Forwarded-For", "198.51.100.44")
	reqSpoof.AddCookie(ck)
	recSpoof := httptest.NewRecorder()
	h.ServeHTTP(recSpoof, reqSpoof)
	if strings.HasPrefix(recSpoof.Body.String(), "u-cookie|") {
		t.Fatalf("untrusted peer was allowed to spoof X-Forwarded-For! got %q", recSpoof.Body.String())
	}
}

func TestSessionBoundCSRFTokensAndMiddleware(t *testing.T) {
	mgr, err := session.NewManager(session.Options{
		Secret: []byte("csrf-session-secret-key-16bytes!"),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/form", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		tok := s.CSRFToken()
		_, _ = w.Write([]byte(tok))
	})
	mux.HandleFunc("/transfer", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.Set("transferred", "true")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	handler := mgr.Middleware(mgr.CSRFMiddleware(nil)(mux))

	// 1. GET /form issues two distinct BREACH-masked tokens for the same session
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/form", nil))
	tok1 := rec1.Body.String()
	ck := rec1.Result().Cookies()[0]

	req2 := httptest.NewRequest(http.MethodGet, "/form", nil)
	req2.AddCookie(ck)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	tok2 := rec2.Body.String()

	if len(tok1) != 128 || len(tok2) != 128 || tok1 == tok2 {
		t.Fatalf("expected two distinct 128-hex-char masked CSRF tokens, got tok1=%q tok2=%q", tok1, tok2)
	}

	// 2. POST /transfer without CSRF token -> 403 Forbidden
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/transfer", nil)
	reqNoCSRF.AddCookie(ck)
	recNoCSRF := httptest.NewRecorder()
	handler.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on missing CSRF token, got %d", recNoCSRF.Code)
	}

	// 3. POST /transfer with valid X-CSRF-Token header (tok1) -> 200 OK
	reqValidHdr := httptest.NewRequest(http.MethodPost, "/transfer", nil)
	reqValidHdr.AddCookie(ck)
	reqValidHdr.Header.Set("X-CSRF-Token", tok1)
	recValidHdr := httptest.NewRecorder()
	handler.ServeHTTP(recValidHdr, reqValidHdr)
	if recValidHdr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with valid X-CSRF-Token, got %d", recValidHdr.Code)
	}

	// 4. POST /transfer with valid _csrf form field (tok2) -> 200 OK
	form := url.Values{"_csrf": {tok2}}
	reqValidForm := httptest.NewRequest(http.MethodPost, "/transfer", strings.NewReader(form.Encode()))
	reqValidForm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqValidForm.AddCookie(ck)
	recValidForm := httptest.NewRecorder()
	handler.ServeHTTP(recValidForm, reqValidForm)
	if recValidForm.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with valid _csrf form value, got %d", recValidForm.Code)
	}

	// 5. After Regenerate, pre-regeneration CSRF tokens (tok1, tok2) are rejected!
	reqRegen := httptest.NewRequest(http.MethodGet, "/form", nil)
	reqRegen.AddCookie(ck)
	sessRegen, _ := mgr.LoadRequest(reqRegen)
	_ = sessRegen.Regenerate(reqRegen.Context())
	if sessRegen.VerifyCSRFToken(tok1) || sessRegen.VerifyCSRFToken(tok2) {
		t.Fatal("expected pre-regeneration CSRF tokens to be invalidated upon Regenerate")
	}
}

func TestResourceBudgetsBoundedMemoryAndLifecycleTransitions(t *testing.T) {
	// 1. BoundedMemoryStore LRU eviction
	bounded := session.NewBoundedMemoryStore(32) // 1 session per shard across 32 shards
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("%064x", i+1)
		_ = bounded.Save(ctx, &session.Data{
			ID:           id,
			UserID:       "u-bounded",
			Values:       map[string]string{"i": fmt.Sprint(i)},
			CreatedAt:    now,
			LastActiveAt: now.Add(time.Duration(i) * time.Millisecond),
			ExpiresAt:    now.Add(time.Hour),
		})
	}
	if active := bounded.CountActive(); active > 32 {
		t.Fatalf("BoundedMemoryStore exceeded cap of 32: got %d", active)
	}

	// 2. MaxKeys and MaxSessionBytes enforcement
	mgr, _ := session.NewManager(session.Options{
		Secret:          []byte("budget-session-secret-16-bytes!!"),
		MaxKeys:         3,
		MaxSessionBytes: 64,
	})
	sess, _ := mgr.LoadRequest(httptest.NewRequest(http.MethodGet, "/", nil))
	if err := sess.TrySet("k1", "v1"); err != nil {
		t.Fatalf("TrySet k1: %v", err)
	}
	if err := sess.TrySet("k2", "v2"); err != nil {
		t.Fatalf("TrySet k2: %v", err)
	}
	if err := sess.TrySet("k3", "v3"); err != nil {
		t.Fatalf("TrySet k3: %v", err)
	}
	if err := sess.TrySet("k4", "v4"); !errors.Is(err, session.ErrSessionTooLarge) {
		t.Fatalf("expected ErrSessionTooLarge when exceeding MaxKeys=3, got %v", err)
	}
	if err := sess.TrySet("k1", strings.Repeat("X", 100)); !errors.Is(err, session.ErrSessionTooLarge) {
		t.Fatalf("expected ErrSessionTooLarge when exceeding MaxSessionBytes=64, got %v", err)
	}

	// 3. Lifecycle transitions: Clear, RegenerateClean, Reset
	sess.AddFlash("info", "msg")
	sess.Clear()
	if sess.Len() != 0 || len(sess.PeekFlashes()) != 0 {
		t.Fatal("Clear did not remove keys and flashes")
	}
	sess.Set("temp", "pre-auth")
	idBeforeClean := sess.ID()
	if err := sess.RegenerateClean(ctx); err != nil {
		t.Fatalf("RegenerateClean: %v", err)
	}
	if sess.ID() == idBeforeClean || sess.Has("temp") {
		t.Fatal("RegenerateClean did not rotate ID and clear values")
	}
	idBeforeReset := sess.ID()
	sess.SetUserID("u-reset")
	if err := sess.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if sess.ID() == idBeforeReset || sess.UserID() != "" {
		t.Fatal("Reset did not start a fresh unauthenticated session")
	}
}

type hijackableRecorder struct {
	*httptest.ResponseRecorder
	flushed  bool
	hijacked bool
}

func (h *hijackableRecorder) Flush() {
	h.flushed = true
	h.ResponseRecorder.Flush()
}

func (h *hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	c1, c2 := net.Pipe()
	_ = c2.Close()
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}

func TestCommitWriterStreamingHijackPostHeaderMutationAndStoreOutage(t *testing.T) {
	kv := newContextKVTestBackend()
	st := session.NewContextKVStore(kv, "stream:")

	var lastHandlingErr error
	var events []session.Event
	mgr, _ := session.NewManager(session.Options{
		Store:  st,
		Secret: []byte("streaming-session-secret-16bytes"),
		Observer: func(ctx context.Context, evt session.Event) {
			events = append(events, evt)
		},
		OnError: func(w http.ResponseWriter, r *http.Request, err error) {
			lastHandlingErr = err
			if !errors.Is(err, session.ErrHeaderAlreadyWritten) {
				http.Error(w, "session store error", http.StatusServiceUnavailable)
			}
		},
	})

	// 1. Streaming Flush + post-header Regenerate detects ErrHeaderAlreadyWritten
	hStream := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.Set("before_flush", "1")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Attempting to Regenerate (which requires emitting a new Set-Cookie) after Flush must record ErrHeaderAlreadyWritten
		_ = s.Regenerate(r.Context())
	}))
	recStream := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	hStream.ServeHTTP(recStream, httptest.NewRequest(http.MethodGet, "/stream", nil))
	if !recStream.flushed {
		t.Fatal("expected Flusher.Flush to be forwarded through commitWriter")
	}
	if !errors.Is(lastHandlingErr, session.ErrHeaderAlreadyWritten) {
		t.Fatalf("expected ErrHeaderAlreadyWritten on post-flush Regenerate, got %v", lastHandlingErr)
	}

	// 2. Hijacker support
	hHijack := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("commitWriter does not implement http.Hijacker")
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Fatalf("Hijack: %v", err)
		}
		_ = conn.Close()
	}))
	recHijack := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	hHijack.ServeHTTP(recHijack, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if !recHijack.hijacked {
		t.Fatal("expected Hijack to be forwarded to underlying ResponseWriter")
	}

	// 3. Backend outage surfaces ErrStoreUnavailable instead of silently succeeding
	lastHandlingErr = nil
	ck := recStream.Result().Cookies()[0]
	kv.setFailure(errors.New("redis connection refused"))

	reqOutage := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqOutage.AddCookie(ck)
	recOutage := httptest.NewRecorder()
	hStream.ServeHTTP(recOutage, reqOutage)
	if !errors.Is(lastHandlingErr, session.ErrStoreUnavailable) || recOutage.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected ErrStoreUnavailable (503) on backend outage, got err=%v code=%d", lastHandlingErr, recOutage.Code)
	}

	// 4. Redaction check: Session.String(), GoString(), and emitted Events never contain full 64-char ID
	kv.setFailure(nil)
	sClean, _ := mgr.LoadRequest(httptest.NewRequest(http.MethodGet, "/", nil))
	fullID := sClean.ID()
	csrfTok := sClean.CSRFToken()
	formatted := fmt.Sprintf("%v %#v", sClean, sClean)
	if strings.Contains(formatted, fullID) || strings.Contains(formatted, csrfTok) {
		t.Fatalf("Session formatting leaked raw session ID or CSRF token: %s", formatted)
	}
	for _, ev := range events {
		if len(ev.SessionIDPrefix) > 8 {
			t.Fatalf("Event leaked unredacted session ID: %+v", ev)
		}
	}
}
