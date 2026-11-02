package session_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"rawgo.local/primitives/session"
)

func TestFileStorePersistenceRegenerationFlashesAndDestroy(t *testing.T) {
	storeDir := t.TempDir()
	fs, err := session.NewFileStore(storeDir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	secret := []byte("session-secret-key-at-least-16-bytes")
	mgr, err := session.NewManager(session.Options{
		Store:            fs,
		Secret:           secret,
		IdleTimeout:      10 * time.Minute,
		AbsoluteLifetime: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	var firstID, regeneratedID string
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		firstID = s.ID()
		if err := s.Regenerate(r.Context()); err != nil {
			t.Fatalf("Regenerate: %v", err)
		}
		regeneratedID = s.ID()
		s.SetUserID("user-101")
		s.Set("role", "admin")
		s.AddFlash("success", "Welcome back!")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if s.UserID() != "user-101" || s.Get("role") != "admin" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		flashes := s.PopFlashes()
		if len(flashes) == 1 {
			_, _ = w.Write([]byte("flash:" + flashes[0].Message))
		} else {
			_, _ = w.Write([]byte("no-flash"))
		}
	})
	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		_ = s.Destroy(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	handler := mgr.Middleware(mux)

	// 1. Login creates and regenerates session ID
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, httptest.NewRequest(http.MethodPost, "/login", nil))
	if firstID == "" || regeneratedID == "" || firstID == regeneratedID {
		t.Fatalf("expected session ID rotation on login: first=%q regen=%q", firstID, regeneratedID)
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after login")
	}
	sessCookie := cookies[0]

	// 2. Restart simulation: create a brand new Manager on the same directory
	fs2, _ := session.NewFileStore(storeDir)
	mgr2, _ := session.NewManager(session.Options{Store: fs2, Secret: secret})
	handler2 := mgr2.Middleware(mux)

	// First dashboard visit reads and pops the flash message
	dashReq1 := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	dashReq1.AddCookie(sessCookie)
	dashRec1 := httptest.NewRecorder()
	handler2.ServeHTTP(dashRec1, dashReq1)
	if dashRec1.Code != http.StatusOK || dashRec1.Body.String() != "flash:Welcome back!" {
		t.Fatalf("dashboard visit 1: code=%d body=%q", dashRec1.Code, dashRec1.Body.String())
	}

	// Second dashboard visit sees flash was already consumed
	dashReq2 := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	dashReq2.AddCookie(sessCookie)
	dashRec2 := httptest.NewRecorder()
	handler2.ServeHTTP(dashRec2, dashReq2)
	if dashRec2.Code != http.StatusOK || dashRec2.Body.String() != "no-flash" {
		t.Fatalf("dashboard visit 2: code=%d body=%q", dashRec2.Code, dashRec2.Body.String())
	}

	// 3. Tampered cookie is rejected and does not load user-101
	tamperedReq := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	tamperedReq.AddCookie(&http.Cookie{Name: sessCookie.Name, Value: sessCookie.Value + "x"})
	tamperedRec := httptest.NewRecorder()
	handler2.ServeHTTP(tamperedRec, tamperedReq)
	if tamperedRec.Code != http.StatusUnauthorized {
		t.Errorf("tampered cookie status = %d, want 401", tamperedRec.Code)
	}

	// 4. Logout destroys server-side session; reusing old cookie is rejected!
	logoutReq := httptest.NewRequest(http.MethodPost, "/logout", nil)
	logoutReq.AddCookie(sessCookie)
	logoutRec := httptest.NewRecorder()
	handler2.ServeHTTP(logoutRec, logoutReq)

	replayReq := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	replayReq.AddCookie(sessCookie)
	replayRec := httptest.NewRecorder()
	handler2.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Errorf("replayed cookie after Destroy status = %d, want 401", replayRec.Code)
	}
}

func TestSessionExpirationAndCleanup(t *testing.T) {
	mem := session.NewMemoryStore()
	mgr, _ := session.NewManager(session.Options{
		Store:            mem,
		Secret:           []byte("expiry-secret-key-at-least-16-bytes"),
		IdleTimeout:      20 * time.Millisecond,
		AbsoluteLifetime: 50 * time.Millisecond,
	})

	h := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if r.Method == http.MethodPost {
			s.SetUserID("u-exp")
			w.WriteHeader(http.StatusOK)
			return
		}
		if s.UserID() == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/", nil))
	ck := rec1.Result().Cookies()[0]

	time.Sleep(35 * time.Millisecond)

	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.AddCookie(ck)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Errorf("expired session status = %d, want 401", rec2.Code)
	}

	_, _ = mem.CleanupExpired(context.Background(), time.Now().UTC())
}

func TestSessionSecretRotationAndTransparentReSign(t *testing.T) {
	mem := session.NewMemoryStore()
	oldSecret := []byte("legacy-session-secret-16-bytes!!")
	newSecret := []byte("rotated-session-secret-16-bytes!")

	oldMgr, err := session.NewManager(session.Options{
		Store:  mem,
		Secret: oldSecret,
	})
	if err != nil {
		t.Fatalf("NewManager(old): %v", err)
	}

	// Issue session cookie under oldSecret
	hOld := oldMgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("user-rotated-77")
		w.WriteHeader(http.StatusOK)
	}))
	recOld := httptest.NewRecorder()
	hOld.ServeHTTP(recOld, httptest.NewRequest(http.MethodPost, "/login", nil))
	legacyCookie := recOld.Result().Cookies()[0]

	// Rotate secret: newMgr uses newSecret as primary and oldSecret in PreviousSecrets
	rotatedMgr, err := session.NewManager(session.Options{
		Store:           mem,
		Secret:          newSecret,
		PreviousSecrets: [][]byte{oldSecret},
	})
	if err != nil {
		t.Fatalf("NewManager(rotated): %v", err)
	}
	hRotated := rotatedMgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if s.UserID() != "user-rotated-77" {
			http.Error(w, "lost session", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	reqRot := httptest.NewRequest(http.MethodGet, "/profile", nil)
	reqRot.AddCookie(legacyCookie)
	recRot := httptest.NewRecorder()
	hRotated.ServeHTTP(recRot, reqRot)
	if recRot.Code != http.StatusOK {
		t.Fatalf("rotated manager rejected legacy cookie: status=%d", recRot.Code)
	}
	reSignedCookies := recRot.Result().Cookies()
	if len(reSignedCookies) == 0 || reSignedCookies[0].Value == legacyCookie.Value {
		t.Fatal("expected legacy cookie to be transparently re-signed with new primary secret")
	}

	// Now a strict manager with ONLY newSecret (after oldSecret retirement) accepts the re-signed cookie!
	strictNewMgr, _ := session.NewManager(session.Options{
		Store:  mem,
		Secret: newSecret,
	})
	hStrict := strictNewMgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if s.UserID() != "user-rotated-77" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	reqStrict := httptest.NewRequest(http.MethodGet, "/profile", nil)
	reqStrict.AddCookie(reSignedCookies[0])
	recStrict := httptest.NewRecorder()
	hStrict.ServeHTTP(recStrict, reqStrict)
	if recStrict.Code != http.StatusOK {
		t.Fatalf("strict new manager rejected re-signed cookie: status=%d", recStrict.Code)
	}
}
