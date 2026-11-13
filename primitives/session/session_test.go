package session_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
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

type mockKVBackend struct {
	mu   sync.RWMutex
	data map[string]string
}

func newMockKV() *mockKVBackend {
	return &mockKVBackend{data: make(map[string]string)}
}

func (m *mockKVBackend) Get(key string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[key]
	return v, ok
}

func (m *mockKVBackend) Set(key, val string, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = val
}

func (m *mockKVBackend) Del(keys ...string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, k := range keys {
		if _, ok := m.data[k]; ok {
			delete(m.data, k)
			n++
		}
	}
	return n
}

func TestRawGoSessionPillar1ShardedMemoryL1FileKVStoreAndStatelessEncryptedCookies(t *testing.T) {
	ctx := context.Background()

	// 1. KVStore adapter test
	kv := newMockKV()
	kvStore := session.NewKVStore(kv, "test:sess:")
	mgrKV, err := session.NewManager(session.Options{
		Store:  kvStore,
		Secret: []byte("kv-session-secret-at-least-16-bytes"),
	})
	if err != nil {
		t.Fatalf("NewManager(KVStore): %v", err)
	}
	hKV := mgrKV.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if r.Method == http.MethodPost {
			s.SetUserID("u-kv-1")
			s.Set("theme", "dark")
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(s.UserID() + ":" + s.Get("theme")))
	}))
	recKV1 := httptest.NewRecorder()
	hKV.ServeHTTP(recKV1, httptest.NewRequest(http.MethodPost, "/", nil))
	kvCookie := recKV1.Result().Cookies()[0]

	reqKV2 := httptest.NewRequest(http.MethodGet, "/", nil)
	reqKV2.AddCookie(kvCookie)
	recKV2 := httptest.NewRecorder()
	hKV.ServeHTTP(recKV2, reqKV2)
	if recKV2.Body.String() != "u-kv-1:dark" {
		t.Fatalf("KVStore round-trip = %q, want u-kv-1:dark", recKV2.Body.String())
	}
	devs, err := mgrKV.ListUserSessions(ctx, "u-kv-1")
	if err != nil || len(devs) != 1 {
		t.Fatalf("KVStore ListUserSessions = %d, err=%v", len(devs), err)
	}

	// 2. Stateless AES-256-GCM Encrypted Cookie Store + Key Rotation + Size Guard
	oldSecret := []byte("stateless-old-secret-at-least-16b!")
	newSecret := []byte("stateless-new-secret-at-least-16b!")
	statelessOld, err := session.NewManager(session.Options{
		Secret:          oldSecret,
		CookieName:      "rawgo_stateless",
		StatelessCookie: true,
	})
	if err != nil {
		t.Fatalf("NewManager(statelessOld): %v", err)
	}
	hStatelessOld := statelessOld.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("u-stateless-99")
		s.Set("plan", "enterprise")
		w.WriteHeader(http.StatusOK)
	}))
	recSL1 := httptest.NewRecorder()
	hStatelessOld.ServeHTTP(recSL1, httptest.NewRequest(http.MethodPost, "/login", nil))
	slCookie := recSL1.Result().Cookies()[0]
	if strings.Contains(slCookie.Value, "enterprise") || strings.Contains(slCookie.Value, "u-stateless-99") {
		t.Fatal("stateless cookie must be AES-256-GCM encrypted, found plaintext")
	}

	// Verify rotated stateless manager decrypts with oldSecret and re-encrypts with newSecret
	statelessRotated, err := session.NewManager(session.Options{
		Secret:          newSecret,
		PreviousSecrets: [][]byte{oldSecret},
		CookieName:      "rawgo_stateless",
		StatelessCookie: true,
	})
	if err != nil {
		t.Fatalf("NewManager(statelessRotated): %v", err)
	}
	hStatelessRot := statelessRotated.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		_, _ = w.Write([]byte(s.UserID() + ":" + s.Get("plan")))
	}))
	reqSL2 := httptest.NewRequest(http.MethodGet, "/me", nil)
	reqSL2.AddCookie(slCookie)
	recSL2 := httptest.NewRecorder()
	hStatelessRot.ServeHTTP(recSL2, reqSL2)
	if recSL2.Body.String() != "u-stateless-99:enterprise" {
		t.Fatalf("stateless rotated = %q, want u-stateless-99:enterprise", recSL2.Body.String())
	}

	// Verify 4096-byte cookie size limit returns ErrCookieTooLarge
	codec, _ := session.NewEncryptedCookieCodec(newSecret)
	hugeData := &session.Data{
		ID:        strings.Repeat("a", 64),
		Values:    map[string]string{"huge": strings.Repeat("X", 5000)},
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if _, err := codec.Encode("rawgo_stateless", hugeData); !errors.Is(err, session.ErrCookieTooLarge) {
		t.Fatalf("expected ErrCookieTooLarge for >4KB cookie, got %v", err)
	}
}

type shoppingCart struct {
	Items []string `json:"items"`
	Total int      `json:"total"`
}

func TestRawGoSessionPillar2GenericTypedValuesFlashBagsOldInputAndCounters(t *testing.T) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("pillar2-session-secret-16-bytes!"),
		TouchInterval: 5 * time.Minute,
	})

	req := httptest.NewRequest(http.MethodPost, "/cart", nil)
	sess, err := mgr.LoadRequest(req)
	if err != nil {
		t.Fatalf("LoadRequest: %v", err)
	}

	// 1. Generic SetTyped / GetTyped / PullTyped / RememberTyped
	cart := shoppingCart{Items: []string{"item-1", "item-2"}, Total: 4900}
	if err := session.SetTyped(sess, "cart", cart); err != nil {
		t.Fatalf("SetTyped: %v", err)
	}
	gotCart, ok := session.GetTyped[shoppingCart](sess, "cart")
	if !ok || len(gotCart.Items) != 2 || gotCart.Total != 4900 {
		t.Fatalf("GetTyped = %+v, ok=%v", gotCart, ok)
	}
	pulledCart, ok := session.PullTyped[shoppingCart](sess, "cart")
	if !ok || pulledCart.Total != 4900 || sess.Has("cart") {
		t.Fatalf("PullTyped failed to remove key: ok=%v has=%v", ok, sess.Has("cart"))
	}
	remembered, err := session.RememberTyped(sess, "prefs", func() (map[string]string, error) {
		return map[string]string{"tz": "UTC"}, nil
	})
	if err != nil || remembered["tz"] != "UTC" {
		t.Fatalf("RememberTyped = %+v, err=%v", remembered, err)
	}

	// 2. Typed scalar helpers & atomic counters
	sess.SetInt("page_size", 50)
	sess.SetBool("beta_enabled", true)
	sess.SetFloat64("discount", 12.5)
	if sess.GetInt("page_size", 10) != 50 || !sess.GetBool("beta_enabled", false) || sess.GetFloat64("discount", 0) != 12.5 {
		t.Fatal("typed scalar helpers mismatch")
	}
	if v := sess.Increment("views", 1); v != 1 {
		t.Fatalf("Increment 1 = %d", v)
	}
	if v := sess.Increment("views", 4); v != 5 {
		t.Fatalf("Increment 4 = %d", v)
	}
	if v := sess.Decrement("views", 2); v != 3 {
		t.Fatalf("Decrement 2 = %d", v)
	}

	// 3. Named FlashValue & OldInput (PRG pattern)
	sess.FlashValue("wizard_step", "billing")
	sess.FlashInput(map[string]string{"email": "alice@rawgo.local", "title": "Outage"})

	if step, ok := sess.PopFlashValue("wizard_step"); !ok || step != "billing" {
		t.Fatalf("PopFlashValue 1 = %q, ok=%v", step, ok)
	}
	if _, ok := sess.PopFlashValue("wizard_step"); ok {
		t.Fatal("expected second PopFlashValue to return false")
	}
	old := sess.PopOldInput()
	if old["email"] != "alice@rawgo.local" || sess.PopOldInput() != nil {
		t.Fatalf("PopOldInput unexpected: %+v", old)
	}
}

func TestRawGoSessionPillar3MultiDeviceSessionsDestroyOtherAndMaxConcurrentLimit(t *testing.T) {
	ctx := context.Background()
	mem := session.NewMemoryStore()
	mgr, err := session.NewManager(session.Options{
		Store:              mem,
		Secret:             []byte("pillar3-session-secret-16-bytes!"),
		MaxSessionsPerUser: 2, // Allow at most 2 concurrent devices per user
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	loginHandler := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("user-alice")
		if dev := r.Header.Get("X-Device-Name"); dev != "" {
			s.SetDeviceName(dev)
		}
		_, _ = w.Write([]byte(s.ID()))
	}))

	loginDevice := func(ua, ip, devName string) (*http.Cookie, string) {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.Header.Set("User-Agent", ua)
		req.Header.Set("X-Device-Name", devName)
		req.RemoteAddr = ip + ":54321"
		rec := httptest.NewRecorder()
		loginHandler.ServeHTTP(rec, req)
		return rec.Result().Cookies()[0], rec.Body.String()
	}

	// 1. Log in from 3 devices sequentially; MaxSessionsPerUser=2 must evict device 1!
	_, id1 := loginDevice("Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) Safari/605.1", "203.0.113.1", "iPhone 16")
	time.Sleep(5 * time.Millisecond)
	_, id2 := loginDevice("Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome/156.0", "203.0.113.2", "MacBook Pro")
	time.Sleep(5 * time.Millisecond)
	ck3, id3 := loginDevice("Mozilla/5.0 (X11; Linux x86_64) Firefox/135.0", "203.0.113.3", "Linux Workstation")

	active, err := mgr.ListUserSessions(ctx, "user-alice", id3)
	if err != nil || len(active) != 2 {
		t.Fatalf("expected 2 active sessions (MaxSessionsPerUser=2), got %d: %+v (err=%v)", len(active), active, err)
	}
	for _, ds := range active {
		if ds.ID == id1 {
			t.Fatalf("expected oldest session id1 (%s) to be evicted, but still active", id1)
		}
	}
	if !active[0].Current || active[0].ID != id3 {
		t.Fatalf("expected id3 to be marked Current=true at index 0, got %+v", active[0])
	}

	// 2. Call DestroyOtherSessions from device 3 -> revokes device 2 while keeping device 3 alive!
	revokeOthersHandler := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		revoked, err := s.DestroyOtherSessions(r.Context())
		if err != nil || revoked != 1 {
			t.Fatalf("DestroyOtherSessions = %d, err=%v; want 1", revoked, err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	reqRevoke := httptest.NewRequest(http.MethodPost, "/sessions/revoke-others", nil)
	reqRevoke.AddCookie(ck3)
	recRevoke := httptest.NewRecorder()
	revokeOthersHandler.ServeHTTP(recRevoke, reqRevoke)

	remaining, _ := mgr.ListUserSessions(ctx, "user-alice", id3)
	if len(remaining) != 1 || remaining[0].ID != id3 || remaining[0].ID == id2 {
		t.Fatalf("expected only id3 remaining after DestroyOtherSessions, got %+v", remaining)
	}

	// 3. DestroyUserSessions revokes all remaining sessions for user-alice
	n, err := mgr.DestroyUserSessions(ctx, "user-alice")
	if err != nil || n != 1 {
		t.Fatalf("DestroyUserSessions = %d, err=%v; want 1", n, err)
	}
	afterAll, _ := mgr.ListUserSessions(ctx, "user-alice")
	if len(afterAll) != 0 {
		t.Fatalf("expected 0 active sessions after DestroyUserSessions, got %d", len(afterAll))
	}
}

func TestRawGoSessionPillar4FingerprintBindingStepUpAuthAndSessionStats(t *testing.T) {
	mgr, err := session.NewManager(session.Options{
		Secret:        []byte("pillar4-session-secret-16-bytes!"),
		BindUserAgent: true,
		BindIPPrefix:  true,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("u-secure")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if s.UserID() == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(s.UserID()))
	})
	mux.Handle("/sudo/delete-org", mgr.RequireRecentAuthMiddleware(50*time.Millisecond, nil)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("org-deleted"))
		}),
	))
	mux.HandleFunc("/sudo/reverify", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.MarkAuthenticatedNow()
		w.WriteHeader(http.StatusOK)
	})

	handler := mgr.Middleware(mux)

	// 1. Login from 203.0.113.10 with Chrome UA
	loginReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	loginReq.RemoteAddr = "203.0.113.10:40000"
	loginReq.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	ck := loginRec.Result().Cookies()[0]

	// 2. Request from another IP in the SAME /24 subnet (203.0.113.250) and same UA succeeds!
	sameSubnetReq := httptest.NewRequest(http.MethodGet, "/whoami", nil)
	sameSubnetReq.RemoteAddr = "203.0.113.250:40001"
	sameSubnetReq.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	sameSubnetReq.AddCookie(ck)
	sameSubnetRec := httptest.NewRecorder()
	handler.ServeHTTP(sameSubnetRec, sameSubnetReq)
	if sameSubnetRec.Code != http.StatusOK || sameSubnetRec.Body.String() != "u-secure" {
		t.Fatalf("same /24 subnet request failed: code=%d body=%q", sameSubnetRec.Code, sameSubnetRec.Body.String())
	}

	// 3. Step-Up Auth: immediately after login (<50ms), /sudo/delete-org succeeds
	sudoReq1 := httptest.NewRequest(http.MethodPost, "/sudo/delete-org", nil)
	sudoReq1.RemoteAddr = "203.0.113.10:40000"
	sudoReq1.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	sudoReq1.AddCookie(ck)
	sudoRec1 := httptest.NewRecorder()
	handler.ServeHTTP(sudoRec1, sudoReq1)
	if sudoRec1.Code != http.StatusOK {
		t.Fatalf("expected /sudo/delete-org to succeed when recently authenticated, got %d", sudoRec1.Code)
	}

	// Wait 70ms so AuthAt is older than 50ms -> /sudo/delete-org now returns 403 Forbidden!
	time.Sleep(70 * time.Millisecond)
	sudoReq2 := httptest.NewRequest(http.MethodPost, "/sudo/delete-org", nil)
	sudoReq2.RemoteAddr = "203.0.113.10:40000"
	sudoReq2.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	sudoReq2.AddCookie(ck)
	sudoRec2 := httptest.NewRecorder()
	handler.ServeHTTP(sudoRec2, sudoReq2)
	if sudoRec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when step-up auth expired, got %d", sudoRec2.Code)
	}

	// Re-verify step-up auth via MarkAuthenticatedNow -> /sudo/delete-org succeeds again!
	revReq := httptest.NewRequest(http.MethodPost, "/sudo/reverify", nil)
	revReq.RemoteAddr = "203.0.113.10:40000"
	revReq.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	revReq.AddCookie(ck)
	handler.ServeHTTP(httptest.NewRecorder(), revReq)

	sudoReq3 := httptest.NewRequest(http.MethodPost, "/sudo/delete-org", nil)
	sudoReq3.RemoteAddr = "203.0.113.10:40000"
	sudoReq3.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	sudoReq3.AddCookie(ck)
	sudoRec3 := httptest.NewRecorder()
	handler.ServeHTTP(sudoRec3, sudoReq3)
	if sudoRec3.Code != http.StatusOK {
		t.Fatalf("expected /sudo/delete-org to succeed after MarkAuthenticatedNow, got %d", sudoRec3.Code)
	}

	// 4. Hijacked cookie replayed from a different /24 subnet (198.51.100.42) is rejected & invalidated!
	hijackReq := httptest.NewRequest(http.MethodGet, "/whoami", nil)
	hijackReq.RemoteAddr = "198.51.100.42:55555"
	hijackReq.Header.Set("User-Agent", "Mozilla/5.0 Chrome/156.0")
	hijackReq.AddCookie(ck)
	hijackRec := httptest.NewRecorder()
	handler.ServeHTTP(hijackRec, hijackReq)
	if hijackRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on fingerprint mismatch, got %d", hijackRec.Code)
	}
	if st := mgr.Stats(); st.FingerprintRejects != 1 {
		t.Fatalf("expected FingerprintRejects=1, got %+v", st)
	}
}

func BenchmarkShardedMemorySessionLoadAndSave(b *testing.B) {
	ctx := context.Background()
	mem := session.NewMemoryStore()
	id := strings.Repeat("a", 64)
	data := &session.Data{
		ID:           id,
		UserID:       "u-bench",
		Values:       map[string]string{"role": "admin"},
		CreatedAt:    time.Now().UTC(),
		LastActiveAt: time.Now().UTC(),
		ExpiresAt:    time.Now().UTC().Add(time.Hour),
	}
	_ = mem.Save(ctx, data)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := mem.Load(ctx, id); err != nil {
				b.Fatal(err)
			}
		}
	})
}
