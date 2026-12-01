package mvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func TestDistributedSessionFailoverConcurrentCASAndRealtimeRevocation(t *testing.T) {
	t.Run("RedisMiniServer_TwoNodeCluster", func(t *testing.T) {
		mini, err := redis.NewMiniServer()
		if err != nil {
			t.Fatalf("redis.NewMiniServer: %v", err)
		}
		defer func() { _ = mini.Close() }()

		runTwoNodeMVCDistributedSessionScenario(t, func(t *testing.T, nodeName string) *mvc.App {
			t.Helper()
			cfg := config.New()
			cfg.Set("APP_NAME", nodeName)
			cfg.Set("APP_SECRET", "distributed-mvc-cluster-secret-key-2026!")
			cfg.Set("DATA_DIR", t.TempDir())
			cfg.Set("REDIS_URL", "redis://"+mini.Addr())
			return mustBootDistributedSessionNode(t, nodeName, mvc.Options{
				Config:                  cfg,
				LogWriter:               io.Discard,
				EnableRedisSessionStore: true,
			})
		})
	})

	t.Run("SQLiteSQLStore_TwoNodeCluster", func(t *testing.T) {
		sqlPath := filepath.Join(t.TempDir(), "mvc_cluster_sessions.sqlite")
		sqlDB, err := sqlite.Open(sqlPath)
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()

		sharedSQLStore, err := session.NewSQLStore(context.Background(), sqlDB, session.SQLStoreOptions{
			TablePrefix: "mvc_dist_",
			Dialect:     session.SQLDialectQuestion,
		})
		if err != nil {
			t.Fatalf("session.NewSQLStore: %v", err)
		}

		runTwoNodeMVCDistributedSessionScenario(t, func(t *testing.T, nodeName string) *mvc.App {
			t.Helper()
			cfg := config.New()
			cfg.Set("APP_NAME", nodeName)
			cfg.Set("APP_SECRET", "distributed-mvc-cluster-secret-key-2026!")
			cfg.Set("DATA_DIR", t.TempDir())
			return mustBootDistributedSessionNode(t, nodeName, mvc.Options{
				Config:       cfg,
				LogWriter:    io.Discard,
				SessionStore: sharedSQLStore,
			})
		})
	})
}

func mustBootDistributedSessionNode(t *testing.T, nodeName string, opts mvc.Options) *mvc.App {
	t.Helper()
	opts.PrincipalResolver = func(_ context.Context, userID string) (*security.Principal, error) {
		if userID == "cluster-admin" {
			return &security.Principal{
				ID:         userID,
				Roles:      []string{"admin"},
				Attributes: map[string]string{"tenant_id": "alpha"},
			}, nil
		}
		return &security.Principal{
			ID:         userID,
			Roles:      []string{"member"},
			Attributes: map[string]string{"tenant_id": "alpha"},
		}, nil
	}

	app, err := mvc.New(opts)
	if err != nil {
		t.Fatalf("mvc.New(%s): %v", nodeName, err)
	}
	if err := app.Start(context.Background()); err != nil {
		_ = app.Shutdown(context.Background())
		t.Fatalf("app.Start(%s): %v", nodeName, err)
	}

	app.Router.Get("/cluster/csrf-bootstrap", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, security.CSRFTokenFromContext(r.Context()))
	})

	app.Router.Post("/cluster/login", func(w http.ResponseWriter, r *http.Request) {
		uid := strings.TrimSpace(r.URL.Query().Get("uid"))
		dev := strings.TrimSpace(r.URL.Query().Get("device"))
		if dev == "" {
			dev = nodeName + "-browser"
		}
		sess, lErr := app.LoginSession(r, uid, dev)
		if lErr != nil {
			http.Error(w, lErr.Error(), http.StatusInternalServerError)
			return
		}
		sess.Set("origin_node", nodeName)
		sess.Set("tenant_id", "alpha")
		sess.AddFlash("info", "signed-in-on-"+nodeName)
		w.WriteHeader(http.StatusNoContent)
	})

	app.Router.Get("/cluster/state", func(w http.ResponseWriter, r *http.Request) {
		sess := session.FromContext(r.Context())
		flashes := sess.PopFlashes()
		var flashMsgs []string
		for _, f := range flashes {
			flashMsgs = append(flashMsgs, f.Message)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"served_by":  nodeName,
			"user_id":    sess.UserID(),
			"version":    sess.Version(),
			"csrf_token": security.CSRFTokenFromContext(r.Context()),
			"flashes":    flashMsgs,
			"values":     sess.All(),
		})
	})

	app.Router.Post("/cluster/kv", func(w http.ResponseWriter, r *http.Request) {
		sess := session.FromContext(r.Context())
		k := strings.TrimSpace(r.URL.Query().Get("k"))
		v := r.URL.Query().Get("v")
		sess.Set(k, v)
		w.WriteHeader(http.StatusNoContent)
	})

	return app
}

func runTwoNodeMVCDistributedSessionScenario(t *testing.T, makeNode func(t *testing.T, nodeName string) *mvc.App) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	appA := makeNode(t, "node-a")
	appAStopped := false
	defer func() {
		if !appAStopped {
			_ = appA.Shutdown(context.Background())
		}
	}()

	appB := makeNode(t, "node-b")
	defer func() { _ = appB.Shutdown(context.Background()) }()

	extractCookie := func(cookies []*http.Cookie, substr string, exact bool) *http.Cookie {
		for _, c := range cookies {
			if exact && c.Name == substr && c.Value != "" {
				return c
			}
			if !exact && strings.Contains(strings.ToLower(c.Name), substr) && c.Value != "" {
				return c
			}
		}
		return nil
	}

	// 1. Bootstrap CSRF + Login on Node A (Primary Desktop Device)
	bootW := httptest.NewRecorder()
	appA.ServeHTTP(bootW, httptest.NewRequest(http.MethodGet, "/cluster/csrf-bootstrap", nil))
	csrfCookie := extractCookie(bootW.Result().Cookies(), "csrf", false)
	if csrfCookie == nil {
		t.Fatalf("missing CSRF cookie on node-a bootstrap: %+v", bootW.Result().Cookies())
	}
	tokReq := httptest.NewRequest(http.MethodGet, "/cluster/csrf-bootstrap", nil)
	tokReq.AddCookie(csrfCookie)
	tokW := httptest.NewRecorder()
	appA.ServeHTTP(tokW, tokReq)
	csrfToken := strings.TrimSpace(tokW.Body.String())

	loginReq := httptest.NewRequest(http.MethodPost, "/cluster/login?uid=cluster-admin&device=MacBookPro", nil)
	loginReq.AddCookie(csrfCookie)
	loginReq.Header.Set("X-CSRF-Token", csrfToken)
	loginW := httptest.NewRecorder()
	appA.ServeHTTP(loginW, loginReq)
	if loginW.Code != http.StatusNoContent {
		t.Fatalf("node-a login failed: %d %s", loginW.Code, loginW.Body.String())
	}
	var sessCookie *http.Cookie
	for _, c := range loginW.Result().Cookies() {
		if c.Name != csrfCookie.Name && c.Value != "" {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatalf("missing signed session cookie after node-a login: %+v", loginW.Result().Cookies())
	}

	// 2. Sign in a second device directly on Node B and verify cross-node device inventory
	bootBW := httptest.NewRecorder()
	appB.ServeHTTP(bootBW, httptest.NewRequest(http.MethodGet, "/cluster/csrf-bootstrap", nil))
	csrfCookieB := extractCookie(bootBW.Result().Cookies(), "csrf", false)
	tokBReq := httptest.NewRequest(http.MethodGet, "/cluster/csrf-bootstrap", nil)
	tokBReq.AddCookie(csrfCookieB)
	tokBW := httptest.NewRecorder()
	appB.ServeHTTP(tokBW, tokBReq)
	csrfTokenB := strings.TrimSpace(tokBW.Body.String())

	loginB := httptest.NewRequest(http.MethodPost, "/cluster/login?uid=cluster-admin&device=iPhone", nil)
	loginB.AddCookie(csrfCookieB)
	loginB.Header.Set("X-CSRF-Token", csrfTokenB)
	loginBW := httptest.NewRecorder()
	appB.ServeHTTP(loginBW, loginB)
	if loginBW.Code != http.StatusNoContent {
		t.Fatalf("node-b second-device login failed: %d %s", loginBW.Code, loginBW.Body.String())
	}

	devicesOnA, err := appA.Sessions.ListUserDeviceSessions(ctx, "cluster-admin", "")
	if err != nil || len(devicesOnA) != 2 {
		t.Fatalf("expected node-a to observe 2 distributed device sessions, got len=%d err=%v", len(devicesOnA), err)
	}

	// 3. Route Desktop cookie to Node B: verify auth identity, one-time flash pop, and CSRF enforcement
	stateReq1 := httptest.NewRequest(http.MethodGet, "/cluster/state", nil)
	stateReq1.AddCookie(sessCookie)
	stateReq1.AddCookie(csrfCookie)
	stateW1 := httptest.NewRecorder()
	appB.ServeHTTP(stateW1, stateReq1)
	if stateW1.Code != http.StatusOK {
		t.Fatalf("node-b /cluster/state failed: %d %s", stateW1.Code, stateW1.Body.String())
	}
	var st1 struct {
		ServedBy  string            `json:"served_by"`
		UserID    string            `json:"user_id"`
		CSRFToken string            `json:"csrf_token"`
		Flashes   []string          `json:"flashes"`
		Values    map[string]string `json:"values"`
	}
	if err := json.Unmarshal(stateW1.Body.Bytes(), &st1); err != nil {
		t.Fatal(err)
	}
	if st1.UserID != "cluster-admin" || st1.Values["origin_node"] != "node-a" || len(st1.Flashes) != 1 || st1.Flashes[0] != "signed-in-on-node-a" {
		t.Fatalf("unexpected cross-node state on node-b: %+v", st1)
	}

	// Flash must already be popped globally (not re-read on Node A!)
	stateReq2 := httptest.NewRequest(http.MethodGet, "/cluster/state", nil)
	stateReq2.AddCookie(sessCookie)
	stateReq2.AddCookie(csrfCookie)
	stateW2 := httptest.NewRecorder()
	appA.ServeHTTP(stateW2, stateReq2)
	var st2 struct {
		Flashes []string `json:"flashes"`
	}
	_ = json.Unmarshal(stateW2.Body.Bytes(), &st2)
	if len(st2.Flashes) != 0 {
		t.Fatalf("expected flash popped on node-b to be absent on node-a, got %v", st2.Flashes)
	}

	// Unsafe POST to Node B without CSRF token must return 403 Forbidden
	noCSRFPost := httptest.NewRequest(http.MethodPost, "/cluster/kv?k=unprotected&v=1", nil)
	noCSRFPost.AddCookie(sessCookie)
	noCSRFPost.AddCookie(csrfCookie)
	noCSRFW := httptest.NewRecorder()
	appB.ServeHTTP(noCSRFW, noCSRFPost)
	if noCSRFW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF on node-b, got %d", noCSRFW.Code)
	}

	// 4. Barrier-synchronized 12 concurrent mutations split across Node A and Node B
	// (Proving distributed optimistic CAS + rebaseData loses zero concurrent updates!)
	const concurrentWriters = 12
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, concurrentWriters)
	for i := 0; i < concurrentWriters; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			targetApp := appA
			if idx%2 == 1 {
				targetApp = appB
			}
			r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/cluster/kv?k=cas_%02d&v=ok_%02d", idx, idx), nil)
			r.AddCookie(sessCookie)
			r.AddCookie(csrfCookie)
			r.Header.Set("X-CSRF-Token", st1.CSRFToken)
			w := httptest.NewRecorder()
			<-barrier
			targetApp.ServeHTTP(w, r)
			if w.Code != http.StatusNoContent {
				errs <- fmt.Errorf("concurrent POST %d status=%d body=%s", idx, w.Code, w.Body.String())
			}
		}(i)
	}
	close(barrier)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// Verify all 12 concurrent keys survived across both nodes
	verifyW := httptest.NewRecorder()
	verifyReq := httptest.NewRequest(http.MethodGet, "/cluster/state", nil)
	verifyReq.AddCookie(sessCookie)
	verifyReq.AddCookie(csrfCookie)
	appB.ServeHTTP(verifyW, verifyReq)
	var stMerged struct {
		Values map[string]string `json:"values"`
	}
	_ = json.Unmarshal(verifyW.Body.Bytes(), &stMerged)
	for i := 0; i < concurrentWriters; i++ {
		k := fmt.Sprintf("cas_%02d", i)
		want := fmt.Sprintf("ok_%02d", i)
		if stMerged.Values[k] != want {
			t.Fatalf("lost cross-node concurrent key %s: got %q, want %q (all=%v)", k, stMerged.Values[k], want, stMerged.Values)
		}
	}

	// 5. Open live /ws/v2 WebSocket on Node B using cookie minted on Node A,
	// then bump SecurityEpoch on Node A and shut down Node A completely!
	srvB := httptest.NewServer(appB)
	defer srvB.Close()
	wsURL := "ws" + strings.TrimPrefix(srvB.URL, "http") + "/ws/v2"

	wsCli, err := appB.DialWS(ctx, wsURL, func(cc *rawws.ClientConfig) {
		cc.Headers = http.Header{"Cookie": {sessCookie.Name + "=" + sessCookie.Value}}
	})
	if err != nil {
		t.Fatalf("DialWS to node-b with node-a session cookie failed: %v", err)
	}
	defer func() { _ = wsCli.Close(1000, "done") }()

	if _, err := wsCli.Call(ctx, "system.ping", nil); err != nil {
		t.Fatalf("initial /ws/v2 system.ping on node-b failed: %v", err)
	}

	// Node B also grants admin HTTP access to /_rawgo/inspector/snapshot prior to epoch bump
	inspBefore := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/snapshot", nil)
	inspBefore.AddCookie(sessCookie)
	inspBeforeW := httptest.NewRecorder()
	appB.ServeHTTP(inspBeforeW, inspBefore)
	if inspBeforeW.Code != http.StatusOK {
		t.Fatalf("expected 200 on node-b inspector before epoch bump, got %d", inspBeforeW.Code)
	}

	// Bump SecurityEpoch on Node A (O(1) fleet invalidation!) and shut down Node A
	newEpoch, err := appA.Sessions.BumpUserSecurityEpoch(ctx, "cluster-admin")
	if err != nil || newEpoch != 1 {
		t.Fatalf("appA.Sessions.BumpUserSecurityEpoch = (%d, %v), want (1, nil)", newEpoch, err)
	}
	if err := appA.Shutdown(ctx); err != nil {
		t.Fatalf("appA.Shutdown: %v", err)
	}
	appAStopped = true

	// Verify Node B immediately rejects both HTTP and active /ws/v2 RPC for the epoch-revoked session!
	inspAfter := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/snapshot", nil)
	inspAfter.AddCookie(sessCookie)
	inspAfterW := httptest.NewRecorder()
	appB.ServeHTTP(inspAfterW, inspAfter)
	if inspAfterW.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on node-b HTTP after cross-node SecurityEpoch bump, got %d (%s)", inspAfterW.Code, inspAfterW.Body.String())
	}

	callCtx, callCancel := context.WithTimeout(ctx, 3*time.Second)
	defer callCancel()
	if _, wsErr := wsCli.Call(callCtx, "system.ping", nil); wsErr == nil {
		t.Fatal("expected active /ws/v2 connection on node-b to reject system.ping after cross-node SecurityEpoch bump on node-a")
	}
}
