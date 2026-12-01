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

type contextKVTestBackend struct {
	mu      sync.RWMutex
	data    map[string]string
	failErr error
}

func newContextKVTestBackend() *contextKVTestBackend {
	return &contextKVTestBackend{data: make(map[string]string)}
}

func (b *contextKVTestBackend) setFailure(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failErr = err
}

func (b *contextKVTestBackend) GetContext(ctx context.Context, key string) (string, bool, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.failErr != nil {
		return "", false, b.failErr
	}
	v, ok := b.data[key]
	return v, ok, nil
}

func (b *contextKVTestBackend) SetContext(ctx context.Context, key, val string, ttl time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return b.failErr
	}
	b.data[key] = val
	return nil
}

func (b *contextKVTestBackend) DelContext(ctx context.Context, keys ...string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return 0, b.failErr
	}
	removed := 0
	for _, k := range keys {
		if _, ok := b.data[k]; ok {
			delete(b.data, k)
			removed++
		}
	}
	return removed, nil
}

// TestStoreConformanceSuite runs a unified storage contract suite across MemoryStore,
// BoundedMemoryStore, FileStore, KVStore (legacy KVBackend), and ContextKVStore.
func TestStoreConformanceSuite(t *testing.T) {
	factories := []struct {
		name string
		make func(t *testing.T) session.UserSessionStore
	}{
		{
			name: "MemoryStore",
			make: func(t *testing.T) session.UserSessionStore {
				return session.NewMemoryStore()
			},
		},
		{
			name: "BoundedMemoryStore",
			make: func(t *testing.T) session.UserSessionStore {
				return session.NewBoundedMemoryStore(512)
			},
		},
		{
			name: "FileStore",
			make: func(t *testing.T) session.UserSessionStore {
				fs, err := session.NewFileStore(t.TempDir())
				if err != nil {
					t.Fatalf("NewFileStore: %v", err)
				}
				return fs
			},
		},
		{
			name: "KVStore_LegacyBackend",
			make: func(t *testing.T) session.UserSessionStore {
				return session.NewKVStore(newMockKV(), "conf:legacy:")
			},
		},
		{
			name: "KVStore_ContextBackend",
			make: func(t *testing.T) session.UserSessionStore {
				return session.NewContextKVStore(newContextKVTestBackend(), "conf:ctx:")
			},
		},
		{
			name: "KVStore_AtomicBackend",
			make: func(t *testing.T) session.UserSessionStore {
				return session.NewContextKVStore(newAtomicKVTestBackend(), "conf:atomic:")
			},
		},
		{
			name: "SQLStore",
			make: func(t *testing.T) session.UserSessionStore {
				return newIsolatedTestSQLStore(t, session.SQLDialectQuestion)
			},
		},
	}

	for _, tc := range factories {
		t.Run(tc.name, func(t *testing.T) {
			runStoreConformance(t, tc.make(t))
		})
	}
}

func validID(b byte) string {
	out := make([]byte, 64)
	for i := range out {
		out[i] = b
	}
	return string(out)
}

func runStoreConformance(t *testing.T, st session.UserSessionStore) {
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. Reject invalid session IDs
	if _, err := st.Load(ctx, "invalid-short-id"); !errors.Is(err, session.ErrInvalidSessionID) {
		t.Fatalf("expected ErrInvalidSessionID on malformed Load, got %v", err)
	}
	if err := st.Save(ctx, &session.Data{ID: "UPPERCASE_NOT_HEX"}); !errors.Is(err, session.ErrInvalidSessionID) {
		t.Fatalf("expected ErrInvalidSessionID on malformed Save, got %v", err)
	}

	// 2. Missing session returns ErrSessionNotFound
	id1 := validID('a')
	if _, err := st.Load(ctx, id1); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for absent ID, got %v", err)
	}

	// 3. Save, Load, Version increment, and defensive copy isolation
	d1 := &session.Data{
		ID:                id1,
		UserID:            "user-conformance-1",
		Values:            map[string]string{"k1": "v1"},
		CreatedAt:         now,
		LastActiveAt:      now,
		ExpiresAt:         now.Add(10 * time.Minute),
		AbsoluteExpiresAt: now.Add(time.Hour),
	}
	if err := st.Save(ctx, d1); err != nil {
		t.Fatalf("Save d1: %v", err)
	}
	if d1.Version != 1 {
		t.Fatalf("expected initial Version=1, got %d", d1.Version)
	}

	loaded1, err := st.Load(ctx, id1)
	if err != nil {
		t.Fatalf("Load d1: %v", err)
	}
	if loaded1.Values["k1"] != "v1" || loaded1.Version != 1 {
		t.Fatalf("unexpected loaded1: %+v", loaded1)
	}
	// Mutating returned Data must not mutate store state
	loaded1.Values["k1"] = "mutated-in-memory"
	loaded1Again, err := st.Load(ctx, id1)
	if err != nil || loaded1Again.Values["k1"] != "v1" {
		t.Fatalf("store did not isolate returned Data map: %+v", loaded1Again)
	}

	// 4. Second Save increments Version to 2
	loaded1Again.Values["k2"] = "v2"
	if err := st.Save(ctx, loaded1Again); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if loaded1Again.Version != 2 {
		t.Fatalf("expected Version=2 after second Save, got %d", loaded1Again.Version)
	}

	// 5. User indexing (ListByUser & DeleteByUser)
	id2 := validID('b')
	d2 := &session.Data{
		ID:                id2,
		UserID:            "user-conformance-1",
		Values:            map[string]string{"device": "mobile"},
		CreatedAt:         now,
		LastActiveAt:      now.Add(time.Second),
		ExpiresAt:         now.Add(10 * time.Minute),
		AbsoluteExpiresAt: now.Add(time.Hour),
	}
	if err := st.Save(ctx, d2); err != nil {
		t.Fatalf("Save d2: %v", err)
	}
	userSessions, err := st.ListByUser(ctx, "user-conformance-1")
	if err != nil || len(userSessions) != 2 {
		t.Fatalf("ListByUser count=%d err=%v; want 2", len(userSessions), err)
	}
	if userSessions[0].ID != id2 {
		t.Fatalf("expected newest LastActiveAt (id2) first, got %s", userSessions[0].ID)
	}

	// DeleteByUser keeping id2 deletes id1 and tombstones id1
	deleted, err := st.DeleteByUser(ctx, "user-conformance-1", id2)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteByUser = %d, err=%v; want 1", deleted, err)
	}

	// 6. Attempting to re-save tombstoned id1 must fail with ErrSessionRevoked!
	if err := st.Save(ctx, loaded1Again); !errors.Is(err, session.ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked when saving deleted session id1, got %v", err)
	}
}

// TestConcurrencyOutcome1_StaleRequestCannotResurrectDestroyedSession verifies that
// across MemoryStore, FileStore, and KVStore, an in-flight request that loaded a
// session before a concurrent Destroy cannot re-create the session on Commit.
func TestConcurrencyOutcome1_StaleRequestCannotResurrectDestroyedSession(t *testing.T) {
	stores := map[string]session.Store{
		"MemoryStore":           session.NewMemoryStore(),
		"KVStore":               session.NewContextKVStore(newContextKVTestBackend(), "c1:"),
		"KVStore_AtomicBackend": session.NewContextKVStore(newAtomicKVTestBackend(), "c1a:"),
		"SQLStore":              newIsolatedTestSQLStore(t, session.SQLDialectQuestion),
	}
	fs, err := session.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	stores["FileStore"] = fs

	for name, st := range stores {
		t.Run(name, func(t *testing.T) {
			mgr, err := session.NewManager(session.Options{
				Store:         st,
				Secret:        []byte("concurrency-1-secret-key-16bytes!"),
				TouchInterval: time.Minute,
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}

			// Step 1: Create authenticated session
			loginReq := httptest.NewRequest(http.MethodPost, "/login", nil)
			sLogin, _ := mgr.LoadRequest(loginReq)
			sLogin.SetUserID("user-victim")
			sLogin.Set("role", "owner")
			loginRec := httptest.NewRecorder()
			if err := mgr.Commit(loginReq.Context(), loginRec, sLogin); err != nil {
				t.Fatalf("initial Commit: %v", err)
			}
			sessCookie := loginRec.Result().Cookies()[0]

			// Step 2: Request A (slow background request) loads the session
			reqA := httptest.NewRequest(http.MethodPost, "/slow-save", nil)
			reqA.AddCookie(sessCookie)
			sessA, err := mgr.LoadRequest(reqA)
			if err != nil || sessA.UserID() != "user-victim" {
				t.Fatalf("Request A failed to load session: %v", err)
			}

			// Step 3: Request B (concurrent logout) loads and destroys the session
			reqB := httptest.NewRequest(http.MethodPost, "/logout", nil)
			reqB.AddCookie(sessCookie)
			sessB, _ := mgr.LoadRequest(reqB)
			if err := sessB.Destroy(reqB.Context()); err != nil {
				t.Fatalf("Request B Destroy: %v", err)
			}
			recB := httptest.NewRecorder()
			if err := mgr.Commit(reqB.Context(), recB, sessB); err != nil {
				t.Fatalf("Request B Commit: %v", err)
			}

			// Step 4: Slow Request A now mutates a key and tries to Commit
			sessA.Set("late_mutation", "should_not_resurrect")
			recA := httptest.NewRecorder()
			errA := mgr.Commit(reqA.Context(), recA, sessA)
			if !errors.Is(errA, session.ErrSessionRevoked) {
				t.Fatalf("expected Request A Commit to return ErrSessionRevoked, got %v", errA)
			}
			// Verify Request A emitted a cookie-clearing Set-Cookie (MaxAge < 0), not a live cookie
			if cks := recA.Result().Cookies(); len(cks) == 0 || cks[0].MaxAge >= 0 {
				t.Fatalf("expected Request A to emit clearing cookie on ErrSessionRevoked, got %+v", cks)
			}

			// Step 5: Subsequent Request C with the original cookie must NOT see the session resurrected
			reqC := httptest.NewRequest(http.MethodGet, "/profile", nil)
			reqC.AddCookie(sessCookie)
			sessC, _ := mgr.LoadRequest(reqC)
			if sessC.UserID() != "" || sessC.Get("late_mutation") != "" {
				t.Fatalf("zombie session resurrected! UserID=%q late_mutation=%q", sessC.UserID(), sessC.Get("late_mutation"))
			}
		})
	}
}

// TestConcurrencyOutcome2_MergeAndStrictVersionPolicies verifies both
// ConcurrencyLastWriteWins (delta merge preserving security state) and
// ConcurrencyStrictVersion (returning ErrSessionConflict).
func TestConcurrencyOutcome2_MergeAndStrictVersionPolicies(t *testing.T) {
	t.Run("LastWriteWins_DeltaMergeAndSecurityPreservation", func(t *testing.T) {
		clock := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
		var clockMu sync.Mutex
		nowFn := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			clock = clock.Add(d)
			clockMu.Unlock()
		}

		mgr, err := session.NewManager(session.Options{
			Secret:            []byte("concurrency-2-secret-key-16bytes!"),
			TouchInterval:     time.Minute,
			ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
			Now:               nowFn,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		// Create initial session with two keys
		req0 := httptest.NewRequest(http.MethodPost, "/init", nil)
		s0, _ := mgr.LoadRequest(req0)
		s0.SetUserID("user-merge")
		s0.Set("shared", "v0")
		s0.Set("obsolete", "remove-me")
		rec0 := httptest.NewRecorder()
		_ = mgr.Commit(req0.Context(), rec0, s0)
		ck := rec0.Result().Cookies()[0]

		// Request A and Request B both load Version 1 concurrently
		reqA := httptest.NewRequest(http.MethodPost, "/reqA", nil)
		reqA.AddCookie(ck)
		sA, _ := mgr.LoadRequest(reqA)

		reqB := httptest.NewRequest(http.MethodPost, "/reqB", nil)
		reqB.AddCookie(ck)
		sB, _ := mgr.LoadRequest(reqB)

		// Request B advances step-up auth time, sets keyB, and commits first (Version -> 2)
		advance(10 * time.Second)
		sB.MarkAuthenticatedNow()
		expectedAuthTime := sB.AuthTime()
		sB.Set("keyB", "fromB")
		if err := mgr.Commit(reqB.Context(), httptest.NewRecorder(), sB); err != nil {
			t.Fatalf("Commit B: %v", err)
		}

		// Request A sets keyA, deletes "obsolete", and commits second (Version -> 3)
		advance(5 * time.Second)
		sA.Set("keyA", "fromA")
		sA.DeleteKey("obsolete")
		if err := mgr.Commit(reqA.Context(), httptest.NewRecorder(), sA); err != nil {
			t.Fatalf("Commit A: %v", err)
		}

		// Verify merged state has keyA, keyB, obsolete removed, and Request B's newer AuthAt preserved
		reqCheck := httptest.NewRequest(http.MethodGet, "/check", nil)
		reqCheck.AddCookie(ck)
		sCheck, _ := mgr.LoadRequest(reqCheck)
		if sCheck.Get("keyA") != "fromA" || sCheck.Get("keyB") != "fromB" || sCheck.Has("obsolete") {
			t.Fatalf("unexpected merged values: %+v", sCheck.All())
		}
		if !sCheck.AuthTime().Equal(expectedAuthTime) {
			t.Fatalf("security state AuthAt lost during concurrent merge: got %v, want %v", sCheck.AuthTime(), expectedAuthTime)
		}
	})

	t.Run("StrictVersion_DetectsConflict", func(t *testing.T) {
		mgr, err := session.NewManager(session.Options{
			Secret:            []byte("concurrency-strict-secret-16bytes"),
			TouchInterval:     time.Minute,
			ConcurrencyPolicy: session.ConcurrencyStrictVersion,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		req0 := httptest.NewRequest(http.MethodPost, "/init", nil)
		s0, _ := mgr.LoadRequest(req0)
		s0.Set("counter", "1")
		rec0 := httptest.NewRecorder()
		_ = mgr.Commit(req0.Context(), rec0, s0)
		ck := rec0.Result().Cookies()[0]

		reqA := httptest.NewRequest(http.MethodPost, "/a", nil)
		reqA.AddCookie(ck)
		sA, _ := mgr.LoadRequest(reqA)

		reqB := httptest.NewRequest(http.MethodPost, "/b", nil)
		reqB.AddCookie(ck)
		sB, _ := mgr.LoadRequest(reqB)

		sB.Set("counter", "2")
		if err := mgr.Commit(reqB.Context(), httptest.NewRecorder(), sB); err != nil {
			t.Fatalf("Commit B: %v", err)
		}

		sA.Set("counter", "3")
		errA := mgr.Commit(reqA.Context(), httptest.NewRecorder(), sA)
		if !errors.Is(errA, session.ErrSessionConflict) {
			t.Fatalf("expected ErrSessionConflict under ConcurrencyStrictVersion, got %v", errA)
		}
		if mgr.Stats().ConflictsTotal != 1 {
			t.Fatalf("expected ConflictsTotal=1, got %d", mgr.Stats().ConflictsTotal)
		}
	})
}

// TestConcurrencyOutcome3And4_RegenerateInvalidatesOldIDAndPreservesAbsoluteLifetime
// verifies that Regenerate immediately invalidates and tombstones the old ID, prevents
// late requests from restoring the old ID, and never extends AbsoluteLifetime.
func TestConcurrencyOutcome3And4_RegenerateInvalidatesOldIDAndPreservesAbsoluteLifetime(t *testing.T) {
	clock := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return clock }

	mgr, err := session.NewManager(session.Options{
		Secret:           []byte("regen-lifetime-secret-16-bytes!!"),
		IdleTimeout:      90 * time.Minute,
		AbsoluteLifetime: 2 * time.Hour,
		TouchInterval:    time.Minute,
		Now:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// 1. Create initial pre-auth session at T=0
	req0 := httptest.NewRequest(http.MethodPost, "/start", nil)
	s0, _ := mgr.LoadRequest(req0)
	s0.Set("pre_auth_cart", "item-99")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(req0.Context(), rec0, s0)
	oldCookie := rec0.Result().Cookies()[0]
	origCreatedAt := s0.CreatedAt()
	origAbsDeadline := s0.AbsoluteExpiresAt()

	// 2. Concurrent slow Request A loads oldCookie at T=45m
	clock = clock.Add(45 * time.Minute)
	reqSlow := httptest.NewRequest(http.MethodPost, "/slow", nil)
	reqSlow.AddCookie(oldCookie)
	sSlow, _ := mgr.LoadRequest(reqSlow)

	// 3. Login Request B loads oldCookie at T=60m and calls Regenerate
	clock = clock.Add(15 * time.Minute) // T=60m
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", nil)
	reqLogin.AddCookie(oldCookie)
	sLogin, _ := mgr.LoadRequest(reqLogin)
	if err := sLogin.Regenerate(reqLogin.Context()); err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	sLogin.SetUserID("user-regen")
	recLogin := httptest.NewRecorder()
	if err := mgr.Commit(reqLogin.Context(), recLogin, sLogin); err != nil {
		t.Fatalf("Commit login: %v", err)
	}
	newCookie := recLogin.Result().Cookies()[0]

	// Verify CreatedAt and AbsoluteExpiresAt were preserved (NOT reset to T=60m!)
	if !sLogin.CreatedAt().Equal(origCreatedAt) {
		t.Fatalf("Regenerate reset CreatedAt: got %v, want %v", sLogin.CreatedAt(), origCreatedAt)
	}
	if !sLogin.AbsoluteExpiresAt().Equal(origAbsDeadline) {
		t.Fatalf("Regenerate extended AbsoluteExpiresAt: got %v, want %v", sLogin.AbsoluteExpiresAt(), origAbsDeadline)
	}

	// Verify slow Request A attempting to commit old ID fails with ErrSessionRevoked
	sSlow.Set("hijack_attempt", "1")
	recSlow := httptest.NewRecorder()
	if err := mgr.Commit(reqSlow.Context(), recSlow, sSlow); !errors.Is(err, session.ErrSessionRevoked) {
		t.Fatalf("expected slow request on pre-regeneration ID to fail with ErrSessionRevoked, got %v", err)
	}

	// Advance clock to T=2h01m (past original 2h AbsoluteLifetime, even though only 61m since Regenerate!)
	clock = origCreatedAt.Add(2*time.Hour + time.Minute)
	reqAfterAbs := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqAfterAbs.AddCookie(newCookie)
	sAfterAbs, _ := mgr.LoadRequest(reqAfterAbs)
	if !sAfterAbs.IsNew() || sAfterAbs.UserID() != "" {
		t.Fatalf("session survived past original AbsoluteLifetime after Regenerate! UserID=%q", sAfterAbs.UserID())
	}
}

// TestConcurrencyOutcome5_FlashConsumptionUnderOverlappingRequests verifies that
// when Request B pops a flash message, a concurrent Request A that only updates a
// normal session key does NOT re-save the already-consumed flash message.
func TestConcurrencyOutcome5_FlashConsumptionUnderOverlappingRequests(t *testing.T) {
	mgr, _ := session.NewManager(session.Options{
		Secret:        []byte("flash-concurrency-secret-16bytes"),
		TouchInterval: time.Minute,
	})

	// Seed session with a flash message and a named FlashValue
	req0 := httptest.NewRequest(http.MethodPost, "/seed", nil)
	s0, _ := mgr.LoadRequest(req0)
	s0.AddFlash("info", "One-time banner")
	s0.FlashValue("once_token", "tok-123")
	rec0 := httptest.NewRecorder()
	_ = mgr.Commit(req0.Context(), rec0, s0)
	ck := rec0.Result().Cookies()[0]

	// Overlapping Request A and Request B both load the session while the flash is queued
	reqA := httptest.NewRequest(http.MethodPost, "/ajax-preference", nil)
	reqA.AddCookie(ck)
	sA, _ := mgr.LoadRequest(reqA)

	reqB := httptest.NewRequest(http.MethodGet, "/page-render", nil)
	reqB.AddCookie(ck)
	sB, _ := mgr.LoadRequest(reqB)

	// Request B pops the flashes and commits first
	popped := sB.PopFlashes()
	val, ok := sB.PopFlashValue("once_token")
	if len(popped) != 1 || !ok || val != "tok-123" {
		t.Fatalf("Request B failed to pop flashes: %+v, val=%q", popped, val)
	}
	if err := mgr.Commit(reqB.Context(), httptest.NewRecorder(), sB); err != nil {
		t.Fatalf("Commit B: %v", err)
	}

	// Request A does NOT touch flashes, only updates "sidebar" = "collapsed", and commits second
	sA.Set("sidebar", "collapsed")
	if err := mgr.Commit(reqA.Context(), httptest.NewRecorder(), sA); err != nil {
		t.Fatalf("Commit A: %v", err)
	}

	// Subsequent Request C must see sidebar="collapsed" AND zero flashes (not resurrected!)
	reqC := httptest.NewRequest(http.MethodGet, "/next-page", nil)
	reqC.AddCookie(ck)
	sC, _ := mgr.LoadRequest(reqC)
	if sC.Get("sidebar") != "collapsed" {
		t.Fatalf("sidebar update lost: %q", sC.Get("sidebar"))
	}
	if again := sC.PopFlashes(); len(again) != 0 {
		t.Fatalf("consumed flash was resurrected by overlapping Request A: %+v", again)
	}
	if v, ok := sC.PopFlashValue("once_token"); ok {
		t.Fatalf("consumed FlashValue was resurrected by overlapping Request A: %q", v)
	}
}

// TestConcurrencyOutcome6_MultiInstanceCrossProcessCoherence verifies that two
// separate Manager instances sharing a FileStore directory or a KVBackend stay
// coherent on updates, revocations, and user session listings without stale L1 resurrection.
func TestConcurrencyOutcome6_MultiInstanceCrossProcessCoherence(t *testing.T) {
	secret := []byte("multi-instance-secret-16-bytes!!")
	dir := t.TempDir()

	fsNode1, err := session.NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore 1: %v", err)
	}
	fsNode2, err := session.NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore 2: %v", err)
	}

	mgr1, _ := session.NewManager(session.Options{Store: fsNode1, Secret: secret, TouchInterval: time.Minute})
	mgr2, _ := session.NewManager(session.Options{Store: fsNode2, Secret: secret, TouchInterval: time.Minute})

	// 1. Node 1 creates session and caches it in Node 1's L1
	r1 := httptest.NewRequest(http.MethodPost, "/login", nil)
	s1, _ := mgr1.LoadRequest(r1)
	s1.SetUserID("user-multi")
	s1.Set("step", "node1-created")
	rec1 := httptest.NewRecorder()
	_ = mgr1.Commit(r1.Context(), rec1, s1)
	ck := rec1.Result().Cookies()[0]

	// 2. Node 2 loads session from shared directory, updates "step", and commits
	time.Sleep(2 * time.Millisecond)
	r2 := httptest.NewRequest(http.MethodPost, "/update", nil)
	r2.AddCookie(ck)
	s2, _ := mgr2.LoadRequest(r2)
	if s2.Get("step") != "node1-created" {
		t.Fatalf("Node 2 did not load session created on Node 1: %q", s2.Get("step"))
	}
	s2.Set("step", "node2-updated")
	_ = mgr2.Commit(r2.Context(), httptest.NewRecorder(), s2)

	// 3. Node 1 loads session again — must observe "node2-updated", NOT stale L1 "node1-created"!
	r3 := httptest.NewRequest(http.MethodGet, "/read", nil)
	r3.AddCookie(ck)
	s3, _ := mgr1.LoadRequest(r3)
	if s3.Get("step") != "node2-updated" {
		t.Fatalf("Node 1 served stale L1 data: got %q, want node2-updated", s3.Get("step"))
	}

	// 4. Node 2 revokes all sessions for "user-multi" via DestroyUserSessions
	revoked, err := mgr2.DestroyUserSessions(context.Background(), "user-multi")
	if err != nil || revoked != 1 {
		t.Fatalf("Node 2 DestroyUserSessions = %d, err=%v; want 1", revoked, err)
	}

	// 5. Node 1 must immediately recognize the session is revoked (even though it was in Node 1's L1)
	r4 := httptest.NewRequest(http.MethodGet, "/read-after-revoke", nil)
	r4.AddCookie(ck)
	s4, _ := mgr1.LoadRequest(r4)
	if !s4.IsNew() || s4.UserID() != "" {
		t.Fatalf("Node 1 failed to observe cross-process revocation from Node 2! UserID=%q", s4.UserID())
	}

	// 6. And if s3 (loaded on Node 1 before Node 2's revocation) tries to commit now, it must fail with ErrSessionRevoked!
	s3.Set("zombie", "attempt")
	if err := mgr1.Commit(r3.Context(), httptest.NewRecorder(), s3); !errors.Is(err, session.ErrSessionRevoked) {
		t.Fatalf("expected stale Node 1 commit after Node 2 revocation to return ErrSessionRevoked, got %v", err)
	}
}

func TestSessionCOWBaseLazyMultiCommitAndConcurrentSetUserID(t *testing.T) {
	mgr, err := session.NewManager(session.Options{
		Store:         session.NewMemoryStore(),
		Secret:        []byte("cow-base-lazy-secret-key-32bytes"),
		TouchInterval: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mgr.BumpUserSecurityEpoch(context.Background(), "user-cow")

	r0 := httptest.NewRequest(http.MethodPost, "/init", nil)
	s0, _ := mgr.LoadRequest(r0)
	s0.Set("init", "1")
	rec0 := httptest.NewRecorder()
	if err := mgr.Commit(r0.Context(), rec0, s0); err != nil {
		t.Fatal(err)
	}
	ck := rec0.Result().Cookies()[0]

	// Load s1 (starts with baseLazy=true because TouchInterval=1m)
	r1 := httptest.NewRequest(http.MethodPost, "/step", nil)
	r1.AddCookie(ck)
	s1, err := mgr.LoadRequest(r1)
	if err != nil {
		t.Fatal(err)
	}

	// Mutate key1 and commit #1 on s1 (sets baseLazy=true again at end of Commit)
	s1.Set("k1", "v1")
	if err := mgr.Commit(r1.Context(), httptest.NewRecorder(), s1); err != nil {
		t.Fatalf("Commit #1 failed: %v", err)
	}

	// Concurrent sibling request s2 updates "sibling_key"="v_sib" in store
	r2 := httptest.NewRequest(http.MethodPost, "/sibling", nil)
	r2.AddCookie(ck)
	s2, _ := mgr.LoadRequest(r2)
	s2.Set("sibling_key", "v_sib")
	if err := mgr.Commit(r2.Context(), httptest.NewRecorder(), s2); err != nil {
		t.Fatalf("Commit sibling failed: %v", err)
	}

	// Now exercise concurrent Get / SetUserID / Set on the SAME *Session s1, then Commit #2
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = s1.Get("k1")
			_ = s1.Keys()
		}
	}()
	go func() {
		defer wg.Done()
		s1.SetUserID("user-cow")
	}()
	go func() {
		defer wg.Done()
		s1.Set("k2", "v2")
	}()
	wg.Wait()

	if err := mgr.Commit(r1.Context(), httptest.NewRecorder(), s1); err != nil {
		t.Fatalf("Commit #2 after multi-mutation failed: %v", err)
	}

	// Reload and verify k1, k2, sibling_key, and UserID all survived rebase!
	rCheck := httptest.NewRequest(http.MethodGet, "/verify", nil)
	rCheck.AddCookie(ck)
	sCheck, err := mgr.LoadRequest(rCheck)
	if err != nil {
		t.Fatalf("LoadRequest verify failed: %v", err)
	}
	if sCheck.Get("k1") != "v1" || sCheck.Get("k2") != "v2" || sCheck.Get("sibling_key") != "v_sib" || sCheck.UserID() != "user-cow" {
		t.Fatalf("unexpected merged session state: all=%v user=%q", sCheck.All(), sCheck.UserID())
	}
}
