package session_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

type testMemKV struct {
	mu   sync.RWMutex
	data map[string]string
}

func newTestMemKV() *testMemKV {
	return &testMemKV{data: make(map[string]string)}
}

func (k *testMemKV) Get(key string) (string, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	v, ok := k.data[key]
	return v, ok
}

func (k *testMemKV) Set(key, val string, _ time.Duration) {
	k.mu.Lock()
	k.data[key] = val
	k.mu.Unlock()
}

func (k *testMemKV) Del(keys ...string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := 0
	for _, key := range keys {
		if _, ok := k.data[key]; ok {
			delete(k.data, key)
			n++
		}
	}
	return n
}

func buildAllThreeStores(t *testing.T) []struct {
	name  string
	store session.Store
} {
	t.Helper()
	fs, err := session.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore failed: %v", err)
	}
	return []struct {
		name  string
		store session.Store
	}{
		{name: "MemoryStore", store: session.NewMemoryStore()},
		{name: "FileStore", store: fs},
		{name: "KVStore", store: session.NewKVStore(newTestMemKV(), "test:sess:")},
	}
}

func TestSessionVersionV020(t *testing.T) {
	if session.Version != "0.2.0" {
		t.Fatalf("expected session.Version == \"0.2.0\", got %q", session.Version)
	}
}

func TestSecurityEpochFleetInvalidationAndRotatePreserveAcrossStores(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")

	for _, tc := range buildAllThreeStores(t) {
		t.Run(tc.name, func(t *testing.T) {
			var lastMiddlewareErr error
			mgr, err := session.NewManager(session.Options{
				Store:         tc.store,
				Secret:        secret,
				TouchInterval: time.Minute,
				OnError: func(w http.ResponseWriter, _ *http.Request, err error) {
					lastMiddlewareErr = err
					http.Error(w, err.Error(), http.StatusUnauthorized)
				},
			})
			if err != nil {
				t.Fatalf("NewManager failed: %v", err)
			}

			loginDevice := func(userID, devID, devName, ip, ua string) *http.Cookie {
				var issued *http.Cookie
				h := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					s := session.FromContext(r.Context())
					if err := s.Regenerate(r.Context()); err != nil {
						t.Fatalf("Regenerate failed: %v", err)
					}
					s.SetUserID(userID)
					s.SetDeviceMetadata(session.DeviceMetadata{
						DeviceID:        devID,
						DeviceName:      devName,
						Platform:        session.ParsePlatform(ua),
						LastIP:          ip,
						UserAgentFamily: session.ParseUserAgentFamily(ua),
						AssuranceLevel:  session.AssuranceAAL2,
					})
					w.WriteHeader(http.StatusOK)
				}))
				req := httptest.NewRequest(http.MethodPost, "http://app.local/login", nil)
				req.RemoteAddr = ip + ":54321"
				req.Header.Set("User-Agent", ua)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("login status=%d", rec.Code)
				}
				for _, ck := range rec.Result().Cookies() {
					if ck.Name == "rawgo_sid" && ck.Value != "" {
						issued = ck
					}
				}
				if issued == nil {
					t.Fatal("expected session cookie on login")
				}
				return issued
			}

			phoneCk := loginDevice("alice", "dev-phone", "iPhone 16", "198.51.100.10", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Version/18.0 Safari/604.1")
			tabletCk := loginDevice("alice", "dev-tablet", "iPad Pro", "198.51.100.11", "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) Version/18.0 Safari/604.1")
			laptopCk := loginDevice("alice", "dev-laptop", "MacBook Pro", "198.51.100.12", "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) Chrome/130.0.0.0 Safari/537.36")

			// Simulate an in-flight request on phoneCk loaded BEFORE epoch bump
			inFlightReq := httptest.NewRequest(http.MethodGet, "http://app.local/profile", nil)
			inFlightReq.AddCookie(phoneCk)
			inFlightSess, err := mgr.LoadRequest(inFlightReq)
			if err != nil {
				t.Fatalf("LoadRequest before bump failed: %v", err)
			}

			// 1. RotatePasswordAndPreserveCurrent on Laptop: bumps epoch to 1, keeps Laptop signed in, invalidates Phone & Tablet!
			var rotatedLaptopCk *http.Cookie
			var oldLaptopID, newLaptopID string
			rotateHandler := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s := session.FromContext(r.Context())
				oldLaptopID = s.ID()
				ep, rotErr := mgr.RotatePasswordAndPreserveCurrent(r.Context(), s)
				if rotErr != nil {
					t.Fatalf("RotatePasswordAndPreserveCurrent failed: %v", rotErr)
				}
				if ep != 1 {
					t.Fatalf("expected bumped epoch 1, got %d", ep)
				}
				newLaptopID = s.ID()
				w.WriteHeader(http.StatusOK)
			}))
			rotReq := httptest.NewRequest(http.MethodPost, "http://app.local/password/rotate", nil)
			rotReq.AddCookie(laptopCk)
			rotRec := httptest.NewRecorder()
			rotateHandler.ServeHTTP(rotRec, rotReq)
			if rotRec.Code != http.StatusOK {
				t.Fatalf("rotate handler status=%d", rotRec.Code)
			}
			if oldLaptopID == "" || newLaptopID == "" || oldLaptopID == newLaptopID {
				t.Fatalf("expected session ID rotation on password change, old=%q new=%q", oldLaptopID, newLaptopID)
			}
			for _, ck := range rotRec.Result().Cookies() {
				if ck.Name == "rawgo_sid" && ck.Value != "" {
					rotatedLaptopCk = ck
				}
			}
			if rotatedLaptopCk == nil {
				t.Fatal("expected rotated Set-Cookie for preserved current session")
			}

			// Verify Laptop stays seamlessly signed in at epoch 1!
			checkAuthed := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s := session.FromContext(r.Context())
				if s.UserID() != "alice" || s.SecurityEpoch() != 1 {
					t.Fatalf("expected alice at epoch 1, got user=%q epoch=%d", s.UserID(), s.SecurityEpoch())
				}
				w.WriteHeader(http.StatusOK)
			}))
			okReq := httptest.NewRequest(http.MethodGet, "http://app.local/dashboard", nil)
			okReq.AddCookie(rotatedLaptopCk)
			okRec := httptest.NewRecorder()
			checkAuthed.ServeHTTP(okRec, okReq)
			if okRec.Code != http.StatusOK {
				t.Fatalf("preserved laptop session failed with status %d", okRec.Code)
			}

			// Verify Tablet is rejected on Middleware load with ErrSessionEpochRevoked and cleared cookie!
			lastMiddlewareErr = nil
			tabReq := httptest.NewRequest(http.MethodGet, "http://app.local/dashboard", nil)
			tabReq.AddCookie(tabletCk)
			tabRec := httptest.NewRecorder()
			checkAuthed.ServeHTTP(tabRec, tabReq)
			if tabRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 for stale-epoch tablet session, got %d", tabRec.Code)
			}
			if !errors.Is(lastMiddlewareErr, session.ErrSessionEpochRevoked) {
				t.Fatalf("expected ErrSessionEpochRevoked, got %v", lastMiddlewareErr)
			}
			var cleared bool
			for _, ck := range tabRec.Result().Cookies() {
				if ck.Name == "rawgo_sid" && ck.MaxAge < 0 {
					cleared = true
				}
			}
			if !cleared {
				t.Fatal("expected stale-epoch middleware response to clear client cookie")
			}

			// Verify in-flight Phone session attempting Commit AFTER epoch bump fails with ErrSessionEpochRevoked!
			inFlightSess.Set("draft", "stale-write")
			commitRec := httptest.NewRecorder()
			commitErr := mgr.Commit(context.Background(), commitRec, inFlightSess)
			if !errors.Is(commitErr, session.ErrSessionEpochRevoked) {
				t.Fatalf("expected Commit of stale in-flight session to return ErrSessionEpochRevoked, got %v", commitErr)
			}

			// 2. BumpUserSecurityEpoch directly to epoch 2 invalidates even rotatedLaptopCk!
			ep2, err := mgr.BumpUserSecurityEpoch(context.Background(), "alice")
			if err != nil || ep2 != 2 {
				t.Fatalf("expected epoch 2, got %d (err=%v)", ep2, err)
			}
			gotEp, err := mgr.UserSecurityEpoch(context.Background(), "alice")
			if err != nil || gotEp != 2 {
				t.Fatalf("UserSecurityEpoch mismatch: got %d err=%v", gotEp, err)
			}
			staleLapReq := httptest.NewRequest(http.MethodGet, "http://app.local/dashboard", nil)
			staleLapReq.AddCookie(rotatedLaptopCk)
			staleLapRec := httptest.NewRecorder()
			checkAuthed.ServeHTTP(staleLapRec, staleLapReq)
			if staleLapRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected rotatedLaptopCk to be revoked after bump to epoch 2, got %d", staleLapRec.Code)
			}

			// 3. Fresh login after bump stamps epoch 2 automatically and succeeds!
			freshCk := loginDevice("alice", "dev-fresh", "Fresh Browser", "198.51.100.55", "Mozilla/5.0 Chrome/131.0")
			freshReq := httptest.NewRequest(http.MethodGet, "http://app.local/dashboard", nil)
			freshReq.AddCookie(freshCk)
			loadedFresh, err := mgr.LoadRequest(freshReq)
			if err != nil || loadedFresh.SecurityEpoch() != 2 {
				t.Fatalf("expected fresh login stamped at epoch 2, got epoch=%d err=%v", loadedFresh.SecurityEpoch(), err)
			}
		})
	}
}

func TestDeviceFleetInventoryAndSelectiveRevocationAcrossStores(t *testing.T) {
	secret := []byte("abcdef0123456789abcdef0123456789")

	for _, tc := range buildAllThreeStores(t) {
		t.Run(tc.name, func(t *testing.T) {
			mgr, err := session.NewManager(session.Options{
				Store:         tc.store,
				Secret:        secret,
				TouchInterval: time.Minute,
			})
			if err != nil {
				t.Fatalf("NewManager failed: %v", err)
			}

			createDevice := func(devID, name, platform, ip, uaFam, assurance string) string {
				var sid string
				h := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					s := session.FromContext(r.Context())
					s.SetUserID("user-fleet")
					s.SetDeviceMetadata(session.DeviceMetadata{
						DeviceID:        devID,
						DeviceName:      name,
						Platform:        platform,
						LastIP:          ip,
						UserAgentFamily: uaFam,
						AssuranceLevel:  assurance,
					})
					sid = s.ID()
					w.WriteHeader(http.StatusOK)
				}))
				req := httptest.NewRequest(http.MethodPost, "http://app.local/auth", nil)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				return sid
			}

			sid1 := createDevice("d-1", "Work MacBook", "macOS", "10.0.1.10", "Chrome", session.AssuranceAAL3)
			sid2 := createDevice("d-2", "Personal Phone", "iOS", "172.16.4.20", "Safari", session.AssuranceAAL2)
			sid3 := createDevice("d-3", "Linux Workstation", "Linux", "192.168.9.30", "Firefox", session.AssuranceAAL2)

			fleet, err := mgr.ListUserDeviceSessions(context.Background(), "user-fleet", sid2)
			if err != nil {
				t.Fatalf("ListUserDeviceSessions failed: %v", err)
			}
			if len(fleet) != 3 {
				t.Fatalf("expected 3 device sessions, got %d", len(fleet))
			}

			currentCount := 0
			byDevID := make(map[string]session.DeviceSessionInfo, 3)
			for _, info := range fleet {
				byDevID[info.DeviceID] = info
				if info.IsCurrent {
					currentCount++
					if info.SessionID != sid2 {
						t.Fatalf("expected sid2 marked IsCurrent, got %s", info.SessionID)
					}
				}
			}
			if currentCount != 1 {
				t.Fatalf("expected exactly 1 IsCurrent session, got %d", currentCount)
			}
			if byDevID["d-1"].AssuranceLevel != session.AssuranceAAL3 || byDevID["d-1"].Platform != "macOS" {
				t.Fatalf("unexpected metadata for d-1: %+v", byDevID["d-1"])
			}

			// Selectively revoke all sessions except sid2
			revoked, err := mgr.RevokeOtherUserSessions(context.Background(), "user-fleet", sid2)
			if err != nil {
				t.Fatalf("RevokeOtherUserSessions failed: %v", err)
			}
			if revoked != 2 {
				t.Fatalf("expected 2 revoked sessions, got %d", revoked)
			}

			remaining, err := mgr.ListUserDeviceSessions(context.Background(), "user-fleet", sid2)
			if err != nil {
				t.Fatalf("ListUserDeviceSessions after revoke failed: %v", err)
			}
			if len(remaining) != 1 || remaining[0].SessionID != sid2 || !remaining[0].IsCurrent {
				t.Fatalf("expected only sid2 to remain active, got %+v", remaining)
			}

			// Verify sid1 and sid3 are tombstoned in store
			if _, err := tc.store.Load(context.Background(), sid1); !errors.Is(err, session.ErrSessionNotFound) {
				t.Fatalf("expected sid1 deleted, got %v", err)
			}
			if _, err := tc.store.Load(context.Background(), sid3); !errors.Is(err, session.ErrSessionNotFound) {
				t.Fatalf("expected sid3 deleted, got %v", err)
			}
		})
	}
}

func TestMidSessionAnomalyPolicyAndMiddleware(t *testing.T) {
	base := session.SessionSignals{
		ClientIP:       "198.51.100.25",
		UserAgent:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36",
		DeviceID:       "dev-mac-1",
		AssuranceLevel: session.AssuranceAAL2,
	}

	// 1. Benign minor Chrome upgrade on same /24 -> Allow
	decAllow := session.EvaluateSessionRisk(base, session.SessionSignals{
		ClientIP:       "198.51.100.99",
		UserAgent:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) AppleWebKit/537.36 Chrome/131.0.6778.85 Safari/537.36",
		DeviceID:       "dev-mac-1",
		AssuranceLevel: session.AssuranceAAL2,
	})
	if decAllow.Action != session.RiskActionAllow {
		t.Fatalf("expected RiskActionAllow on minor UA bump, got %+v", decAllow)
	}

	// 2. Assurance downgrade (aal2 -> aal1) -> RequireStepUp
	decStepUp := session.EvaluateSessionRisk(base, session.SessionSignals{
		ClientIP:       "198.51.100.25",
		UserAgent:      base.UserAgent,
		DeviceID:       "dev-mac-1",
		AssuranceLevel: session.AssuranceAAL1,
	})
	if decStepUp.Action != session.RiskActionRequireStepUp || !decStepUp.AssuranceDowngraded {
		t.Fatalf("expected RiskActionRequireStepUp on assurance downgrade, got %+v", decStepUp)
	}

	// 3. Simultaneous IP-prefix + User-Agent family drift -> RevokeSession
	decRevoke := session.EvaluateSessionRisk(base, session.SessionSignals{
		ClientIP:       "203.0.113.77",
		UserAgent:      "curl/8.7.1",
		AssuranceLevel: session.AssuranceAAL2,
	})
	if decRevoke.Action != session.RiskActionRevokeSession || !decRevoke.IPPrefixChanged || !decRevoke.UAFamilyChanged {
		t.Fatalf("expected RiskActionRevokeSession on IP+UA drift, got %+v", decRevoke)
	}

	// 4. End-to-end HTTP AnomalyGuardMiddleware enforcement
	mgr, err := session.NewManager(session.Options{
		Store:         session.NewMemoryStore(),
		Secret:        []byte("0123456789abcdef0123456789abcdef"),
		TouchInterval: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	guard := mgr.AnomalyGuardMiddleware(session.SessionAnomalyPolicy{})
	app := mgr.Middleware(guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if r.URL.Path == "/login" {
			s.SetUserID("sec-user")
			s.SetDeviceMetadata(session.DeviceMetadata{
				DeviceID:        "dev-mac-1",
				DeviceName:      "MacBook",
				Platform:        "macOS",
				LastIP:          "198.51.100.10",
				UserAgentFamily: "Chrome",
				AssuranceLevel:  session.AssuranceAAL2,
			})
		}
		w.WriteHeader(http.StatusOK)
	})))

	// Login from macOS Chrome @ 198.51.100.10
	loginReq := httptest.NewRequest(http.MethodPost, "http://app.local/login", nil)
	loginReq.RemoteAddr = "198.51.100.10:50000"
	loginReq.Header.Set("User-Agent", base.UserAgent)
	loginRec := httptest.NewRecorder()
	app.ServeHTTP(loginRec, loginReq)
	var sessCk *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == "rawgo_sid" && ck.Value != "" {
			sessCk = ck
		}
	}
	if sessCk == nil {
		t.Fatal("missing session cookie")
	}

	// Assurance downgrade triggers 403 step-up without revoking session
	stepReq := httptest.NewRequest(http.MethodGet, "http://app.local/billing", nil)
	stepReq.RemoteAddr = "198.51.100.14:50001"
	stepReq.Header.Set("User-Agent", base.UserAgent)
	stepReq.Header.Set("X-Session-Assurance", session.AssuranceAAL1)
	stepReq.AddCookie(sessCk)
	stepRec := httptest.NewRecorder()
	app.ServeHTTP(stepRec, stepReq)
	if stepRec.Code != http.StatusForbidden || stepRec.Header().Get("X-Session-Risk-Action") != string(session.RiskActionRequireStepUp) {
		t.Fatalf("expected 403 step-up challenge, got status=%d hdr=%q",
			stepRec.Code, stepRec.Header().Get("X-Session-Risk-Action"))
	}

	// Normal request with AAL2 still succeeds!
	okReq := httptest.NewRequest(http.MethodGet, "http://app.local/billing", nil)
	okReq.RemoteAddr = "198.51.100.14:50002"
	okReq.Header.Set("User-Agent", base.UserAgent)
	okReq.AddCookie(sessCk)
	okRec := httptest.NewRecorder()
	app.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected normal request to pass after step-up challenge, got %d", okRec.Code)
	}

	// Hijacked replay from foreign IP subnet + curl UA revokes and tombstones session!
	hijackReq := httptest.NewRequest(http.MethodGet, "http://app.local/billing", nil)
	hijackReq.RemoteAddr = "203.0.113.200:60000"
	hijackReq.Header.Set("User-Agent", "curl/8.6.0")
	hijackReq.AddCookie(sessCk)
	hijackRec := httptest.NewRecorder()
	app.ServeHTTP(hijackRec, hijackReq)
	if hijackRec.Code != http.StatusUnauthorized || hijackRec.Header().Get("X-Session-Risk-Action") != string(session.RiskActionRevokeSession) {
		t.Fatalf("expected 401 session revocation on hijack drift, got status=%d hdr=%q",
			hijackRec.Code, hijackRec.Header().Get("X-Session-Risk-Action"))
	}

	// Subsequent request even from original IP/UA now loads a blank unauthenticated session because cookie was tombstoned!
	afterReq := httptest.NewRequest(http.MethodGet, "http://app.local/billing", nil)
	afterReq.RemoteAddr = "198.51.100.10:50003"
	afterReq.Header.Set("User-Agent", base.UserAgent)
	afterReq.AddCookie(sessCk)
	afterSess, err := mgr.LoadRequest(afterReq)
	if err != nil {
		t.Fatalf("LoadRequest after revocation failed: %v", err)
	}
	if !afterSess.IsNew() || afterSess.UserID() != "" {
		t.Fatalf("expected revoked session cookie to be tombstoned, got IsNew=%t UserID=%q",
			afterSess.IsNew(), afterSess.UserID())
	}
}

func BenchmarkSecurityEpochLookupMemoryStore(b *testing.B) {
	st := session.NewMemoryStore()
	ctx := context.Background()
	_, _ = st.BumpUserSecurityEpoch(ctx, "user-bench-1")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = st.GetUserSecurityEpoch(ctx, "user-bench-1")
	}
}

func BenchmarkBumpUserSecurityEpochMemoryStore(b *testing.B) {
	st := session.NewMemoryStore()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = st.BumpUserSecurityEpoch(ctx, "user-bench-1")
	}
}

func BenchmarkEvaluateSessionRisk(b *testing.B) {
	prev := session.SessionSignals{
		ClientIP:        "198.51.100.10",
		IPPrefix:        "198.51.100.0/24",
		UserAgentFamily: "Chrome",
		Platform:        "macOS",
		DeviceID:        "dev-01",
		AssuranceLevel:  session.AssuranceAAL2,
	}
	curr := session.SessionSignals{
		ClientIP:        "198.51.100.42",
		IPPrefix:        "198.51.100.0/24",
		UserAgentFamily: "Chrome",
		Platform:        "macOS",
		DeviceID:        "dev-01",
		AssuranceLevel:  session.AssuranceAAL2,
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink session.SessionRiskDecision
	for i := 0; i < b.N; i++ {
		sink = session.EvaluateSessionRisk(prev, curr)
	}
	_ = sink
}
