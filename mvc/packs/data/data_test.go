package data_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestDataPackSQLiteV0120StrictExpressionIndexAndPercentiles(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "pack_v0120.sqlite")

	eng, err := sqlite.OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("sqlite.OpenEngine: %v", err)
	}
	probe, err := datapack.ProbeSQLiteV0120Capabilities(ctx, eng)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("ProbeSQLiteV0120Capabilities: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}
	if probe.Version != "v0.17.0" || !probe.StrictTypeEnforced || probe.CoveringExprIndexTableLookups != 0 ||
		probe.PercentileContP50 != 25.0 || probe.MedianValue != 25.0 || probe.ModeStatus != "ok" {
		t.Fatalf("unexpected ProbeSQLiteV0120Capabilities result: %+v", probe)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-pack-v0120-secret-0123456789")
	pack := datapack.New(datapack.Options{DatabaseFile: dbPath})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if got := pack.Primitives()[0].Version; got != "v0.17.1" {
		t.Fatalf("pack.Primitives()[0].Version = %q, want v0.17.1", got)
	}
	if got := len(pack.Primitives()); got != 48 {
		t.Fatalf("len(pack.Primitives()) = %d, want 48", got)
	}

	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_packs/data/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_packs/data/status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status["sqlite_version"] != "v0.17.0" ||
		status["expression_indexes_supported"] != true ||
		status["strict_tables_supported"] != true ||
		status["ordered_set_percentiles_supported"] != true ||
		status["vectorized_batch_supported"] != true ||
		status["window_exclude_supported"] != true ||
		status["row_value_seek_supported"] != true {
		t.Fatalf("unexpected /_packs/data/status payload: %+v", status)
	}
}

func TestCoreMVCSQLiteSessionStoreMultiInstanceFailoverAndEpochRevocation(t *testing.T) {
	ctx := context.Background()
	sharedDir := t.TempDir()
	sharedDB, err := sqlite.Open(filepath.Join(sharedDir, "shared_sessions.sqlite"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = sharedDB.Close() }()

	sharedStore, err := session.NewSQLStore(ctx, sharedDB, session.SQLStoreOptions{
		TablePrefix: "core_sess_",
		Dialect:     session.SQLDialectQuestion,
	})
	if err != nil {
		t.Fatalf("session.NewSQLStore: %v", err)
	}

	buildCoreNode := func(nodeName string) *core.App {
		cfg := config.New()
		cfg.Set("APP_NAME", nodeName)
		cfg.Set("APP_SECRET", "shared-core-mvc-cluster-secret-2026!!")
		nodeDir := t.TempDir()
		pack := datapack.New(datapack.Options{DatabaseFile: filepath.Join(nodeDir, "node.sqlite")})
		app, nErr := core.New(core.Options{
			Config:       cfg,
			DataDir:      nodeDir,
			SessionStore: sharedStore,
			Extensions:   []core.Extension{pack},
		})
		if nErr != nil {
			t.Fatalf("core.New(%s): %v", nodeName, nErr)
		}
		// Also verify (*Pack).NewSQLiteSessionStore, NewSQLiteQueueBroker, and NewSQLiteSchedulerLeaseCoordinator helpers
		if _, pErr := pack.NewSQLiteSessionStore(ctx, "pack_sess_"); pErr != nil {
			t.Fatalf("pack.NewSQLiteSessionStore: %v", pErr)
		}
		if _, pErr := pack.NewSQLiteQueueBroker(ctx, "pack_q_"); pErr != nil {
			t.Fatalf("pack.NewSQLiteQueueBroker: %v", pErr)
		}
		if _, pErr := pack.NewSQLiteSchedulerLeaseCoordinator(ctx, "pack_sched_", nodeName); pErr != nil {
			t.Fatalf("pack.NewSQLiteSchedulerLeaseCoordinator: %v", pErr)
		}
		app.Router.Post("/test-login", func(w http.ResponseWriter, r *http.Request) {
			sess := session.FromContext(r.Context())
			if err := sess.Regenerate(r.Context()); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			sess.SetUserID("operator-42")
			sess.Set("origin_node", nodeName)
			sess.AddFlash("notice", "welcome-from-"+nodeName)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "node": nodeName})
		})
		app.Router.Get("/test-whoami", func(w http.ResponseWriter, r *http.Request) {
			sess := session.FromContext(r.Context())
			flashes := sess.PopFlashes()
			flashMsg := ""
			if len(flashes) > 0 {
				flashMsg = flashes[0].Message
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user_id":     sess.UserID(),
				"origin_node": sess.Get("origin_node"),
				"flash":       flashMsg,
				"served_by":   nodeName,
			})
		})
		return app
	}

	nodeA := buildCoreNode("core-node-a")
	nodeB := buildCoreNode("core-node-b")
	defer func() { _ = nodeB.Shutdown(ctx) }()

	// Sign in on nodeA with genuine signed CSRF exchange
	loginReq := httptest.NewRequest(http.MethodPost, "/test-login", nil)
	testkit.AddCSRF(t, nodeA.CSRF, loginReq)
	recLogin := httptest.NewRecorder()
	nodeA.Handler().ServeHTTP(recLogin, loginReq)
	if recLogin.Code != http.StatusOK {
		t.Fatalf("POST /test-login on nodeA = %d, body=%s", recLogin.Code, recLogin.Body.String())
	}
	var authCookie *http.Cookie
	for _, ck := range recLogin.Result().Cookies() {
		if ck.Name == "rawgo_sid" && ck.Value != "" {
			authCookie = ck
		}
	}
	if authCookie == nil {
		t.Fatal("missing signed rawgo_sid cookie from nodeA login")
	}

	// Shut down nodeA completely and route traffic to nodeB with the signed cookie!
	if err := nodeA.Shutdown(ctx); err != nil {
		t.Fatalf("nodeA.Shutdown: %v", err)
	}

	reqWho := httptest.NewRequest(http.MethodGet, "/test-whoami", nil)
	reqWho.AddCookie(authCookie)
	recWho := httptest.NewRecorder()
	nodeB.Handler().ServeHTTP(recWho, reqWho)
	if recWho.Code != http.StatusOK {
		t.Fatalf("GET /test-whoami on nodeB = %d, body=%s", recWho.Code, recWho.Body.String())
	}
	var who map[string]any
	_ = json.Unmarshal(recWho.Body.Bytes(), &who)
	if who["user_id"] != "operator-42" || who["origin_node"] != "core-node-a" || who["flash"] != "welcome-from-core-node-a" {
		t.Fatalf("nodeB failed to resume SQLite session from nodeA: %+v", who)
	}

	// Flash must be consumed exactly once across nodes
	reqWho2 := httptest.NewRequest(http.MethodGet, "/test-whoami", nil)
	reqWho2.AddCookie(authCookie)
	recWho2 := httptest.NewRecorder()
	nodeB.Handler().ServeHTTP(recWho2, reqWho2)
	var who2 map[string]any
	_ = json.Unmarshal(recWho2.Body.Bytes(), &who2)
	if who2["flash"] != "" {
		t.Fatalf("expected flash to be consumed once across nodes, got %+v", who2)
	}

	// BumpUserSecurityEpoch via shared SQLStore invalidates cookie on nodeB immediately (401 + clearing Set-Cookie)
	if _, err := nodeB.Sessions.BumpUserSecurityEpoch(ctx, "operator-42"); err != nil {
		t.Fatalf("BumpUserSecurityEpoch: %v", err)
	}
	reqRevoked := httptest.NewRequest(http.MethodGet, "/test-whoami", nil)
	reqRevoked.AddCookie(authCookie)
	recRevoked := httptest.NewRecorder()
	nodeB.Handler().ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for epoch-bumped session on nodeB, got %d (%s)", recRevoked.Code, recRevoked.Body.String())
	}
}
