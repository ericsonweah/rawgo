package mvc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func extractMVCAttr(htmlStr, attr string) string {
	re := regexp.MustCompile(regexp.QuoteMeta(attr) + `="([^"]*)"`)
	m := re.FindStringSubmatch(htmlStr)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func newLiveTestMVCApp(t *testing.T, dataDir string, afterActionCommit func(ctx context.Context, env live.Envelope, outcome live.ActionOutcome) bool, sessionStores ...session.Store) *App {
	t.Helper()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "RawGoLiveMVC",
		"APP_ENV":      "test",
		"APP_SECRET":   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"STORE_PATH":   filepath.Join(dataDir, "store.json"),
		"STORAGE_DIR":  filepath.Join(dataDir, "storage"),
		"UNIFIED_ADDR": "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	var sessionStore session.Store
	if len(sessionStores) > 0 {
		sessionStore = sessionStores[0]
	}
	app, err := New(Options{
		Config:  cfg,
		DataDir: dataDir,
		SessionStore: sessionStore,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if afterActionCommit != nil {
		app.LiveEngine.SetAfterActionCommit(afterActionCommit)
	}

	app.MountLiveWorkspaceRoutes("/workspace")

	// Register test login/logout endpoints using MVC session management
	app.Router.Handle(http.MethodGet, "/test/login", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid := strings.TrimSpace(r.URL.Query().Get("user"))
		tid := strings.TrimSpace(r.URL.Query().Get("tenant"))
		if tid == "" {
			tid = "acme"
		}
		sess, err := app.LoginSession(r, uid, "BrowserProfile-"+uid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sess.Set("tenant_id", tid)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"session_id": sess.ID(),
			"user_id":    uid,
			"tenant_id":  tid,
		})
	}))

	app.Router.Handle(http.MethodPost, "/test/logout", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := app.LogoutSession(r); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	return app
}

type mvcBrowserProfile struct {
	client    *http.Client
	baseURL   string
	wsURL     string
	cookieHdr string
	sessionID string
	userID    string
	tenantID  string
}

func signInMVCProfile(t *testing.T, baseURL, wsURL, userID, tenantID string) *mvcBrowserProfile {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	resp, err := client.Get(baseURL + "/test/login?user=" + userID + "&tenant=" + tenantID)
	if err != nil {
		t.Fatalf("login %s: %v", userID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	var info map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&info)

	var cookieParts []string
	for _, c := range resp.Cookies() {
		cookieParts = append(cookieParts, c.Name+"="+c.Value)
	}
	return &mvcBrowserProfile{
		client:    client,
		baseURL:   baseURL,
		wsURL:     wsURL,
		cookieHdr: strings.Join(cookieParts, "; "),
		sessionID: info["session_id"],
		userID:    userID,
		tenantID:  tenantID,
	}
}

func (bp *mvcBrowserProfile) loadWorkspaceHTML(t *testing.T, docID string) (string, string, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, bp.baseURL+"/workspace?doc_id="+docID, nil)
	req.Header.Set("X-Tenant-ID", bp.tenantID)
	resp, err := bp.client.Do(req)
	if err != nil {
		t.Fatalf("GET /workspace: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /workspace status=%d body=%s", resp.StatusCode, string(raw))
	}
	page := string(raw)
	compID := extractMVCAttr(page, "data-live-id")
	snap := extractMVCAttr(page, "data-live-snapshot")
	if compID == "" || snap == "" {
		t.Fatalf("missing data-live-id or data-live-snapshot in MVC page: %s", page)
	}
	return page, compID, snap
}

func (bp *mvcBrowserProfile) connectLiveWS(t *testing.T) *live.WSConn {
	t.Helper()
	headers := http.Header{}
	headers.Set("Origin", bp.baseURL)
	if bp.cookieHdr != "" {
		headers.Set("Cookie", bp.cookieHdr)
	}
	headers.Set("X-Tenant-ID", bp.tenantID)
	conn, err := live.DialWebSocketWithOptions(bp.wsURL, live.DialWebSocketOptions{
		Headers:     headers,
		ReadTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket on unified server (%s): %v", bp.wsURL, err)
	}
	return conn
}

func readUntilMVCEnvelope(t *testing.T, conn *live.WSConn, match func(live.Envelope) bool) live.Envelope {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var env live.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			t.Fatalf("ReadJSON waiting for matching envelope: %v", err)
		}
		if match(env) {
			return env
		}
	}
	t.Fatalf("timed out waiting for matching envelope")
	return live.Envelope{}
}

func TestMVCLiveUnifiedWebSocketWorkflowCacheEventsAndRevocation(t *testing.T) {
	dataDir := t.TempDir()
	app := newLiveTestMVCApp(t, dataDir, nil)
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	var committedEvents atomic.Int64
	var lastEventMu sync.Mutex
	var lastEventPayload map[string]any
	app.Events.Subscribe("live.document.committed", func(_ context.Context, ev event.Event) error {
		committedEvents.Add(1)
		if mp, ok := ev.Payload.(map[string]any); ok {
			lastEventMu.Lock()
			lastEventPayload = mp
			lastEventMu.Unlock()
		}
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	tcpAddr := app.UnifiedServer.TCPAddr().String()
	baseURL := "http://" + tcpAddr
	wsURL := "ws://" + tcpAddr + "/_live"

	if err := app.LiveStore.SeedDocument(ctx, live.WorkspaceDocument{
		ID:        "doc-mvc-1",
		TenantID:  "acme",
		OwnerID:   "user-alice",
		Title:     "Initial Unified Spec",
		Status:    "in_review",
		Severity:  "high",
		Summary:   "Initial summary rendered over rawgo-unified and rawgo-view Blade.",
		Version:   1,
		UpdatedBy: "user-alice",
	}); err != nil {
		t.Fatalf("SeedDocument: %v", err)
	}

	// Sign in Alice (2 tabs) and Bob (separate authenticated browser profile) on the SAME unified host:port
	alice := signInMVCProfile(t, baseURL, wsURL, "user-alice", "acme")
	bob := signInMVCProfile(t, baseURL, wsURL, "user-bob", "acme")

	pageA1, compID, snapA1 := alice.loadWorkspaceHTML(t, "doc-mvc-1")
	if !strings.Contains(pageA1, `data-rendered-by="rawgo-view-blade"`) {
		t.Fatalf("expected MVC page to render WorkspaceEditorComponent via shared rawgo-view Blade template, got: %s", pageA1)
	}
	_, _, snapA2 := alice.loadWorkspaceHTML(t, "doc-mvc-1")
	_, _, snapBob := bob.loadWorkspaceHTML(t, "doc-mvc-1")

	// Verify read-through cache hits on subsequent loads
	hits, misses, _ := app.LiveStore.CacheStats()
	if hits == 0 || misses == 0 {
		t.Fatalf("expected both cache misses and cache hits on MVCLiveStore, got hits=%d misses=%d", hits, misses)
	}

	wsA1 := alice.connectLiveWS(t)
	defer wsA1.Close()
	wsA2 := alice.connectLiveWS(t)
	defer wsA2.Close()
	wsBob := bob.connectLiveWS(t)
	defer wsBob.Close()

	// Hydrate all 3 sockets over /_live on the unified server
	for _, item := range []struct {
		conn *live.WSConn
		snap string
	}{
		{wsA1, snapA1},
		{wsA2, snapA2},
		{wsBob, snapBob},
	} {
		if err := item.conn.WriteJSON(live.Envelope{
			Version:   live.ProtocolVersion,
			Type:      "mount",
			ID:        compID,
			Component: "workspace-editor",
			Snapshot:  item.snap,
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		ack := readUntilMVCEnvelope(t, item.conn, func(e live.Envelope) bool {
			return e.Type == "ack" && e.ID == compID
		})
		if ack.Status != "mounted" {
			t.Fatalf("expected status=mounted, got %+v", ack)
		}
	}

	// 1. Submit invalid input over WebSocket and verify accessible validation feedback
	if err := wsA1.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-act-invalid-1",
		Revision: 1,
		Params: map[string]any{
			"title":              "No",
			"status":             "in_review",
			"severity":           "high",
			"summary":            "Short",
			"expected_version":   "1",
			"__live_form_submit": true,
		},
	}); err != nil {
		t.Fatalf("write invalid action: %v", err)
	}
	invPatch := readUntilMVCEnvelope(t, wsA1, func(e live.Envelope) bool {
		return e.Type == "patch" && e.ActionID == "mvc-act-invalid-1"
	})
	if !invPatch.FocusInvalid || !strings.Contains(invPatch.HTML, `aria-invalid="true"`) || !strings.Contains(invPatch.HTML, `role="alert"`) {
		t.Fatalf("expected accessible validation error patch with FocusInvalid=true, got focus=%v html=%s", invPatch.FocusInvalid, invPatch.HTML)
	}

	// 2. Test post-commit cache failure resilience + valid edit synchronization across Tab 2 and Bob's profile
	app.LiveStore.SetSimulateCacheError(true)
	if err := wsA1.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-act-valid-1",
		Revision: invPatch.Revision,
		Params: map[string]any{
			"title":            "Unified WebSocket Architecture v2",
			"status":           "published",
			"severity":         "critical",
			"summary":          "Verified end-to-end across tabs and profiles over rawgo-unified.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("write valid action: %v", err)
	}
	app.LiveStore.SetSimulateCacheError(false)

	validPatchA1 := readUntilMVCEnvelope(t, wsA1, func(e live.Envelope) bool {
		return e.Type == "patch" && e.ActionID == "mvc-act-valid-1"
	})
	if !strings.Contains(validPatchA1.HTML, `data-committed-version="2"`) || !strings.Contains(validPatchA1.HTML, `data-rendered-by="rawgo-view-blade"`) {
		t.Fatalf("expected committed v2 rendered by Blade on A1, got: %s", validPatchA1.HTML)
	}

	patchA2 := readUntilMVCEnvelope(t, wsA2, func(e live.Envelope) bool {
		return e.Type == "patch" && strings.Contains(e.HTML, "Unified WebSocket Architecture v2")
	})
	if !strings.Contains(patchA2.HTML, `data-committed-version="2"`) {
		t.Fatalf("expected Alice Tab 2 to receive v2 broadcast patch, got: %s", patchA2.HTML)
	}

	patchBob := readUntilMVCEnvelope(t, wsBob, func(e live.Envelope) bool {
		return e.Type == "patch" && strings.Contains(e.HTML, "Unified WebSocket Architecture v2")
	})
	if !strings.Contains(patchBob.HTML, `data-committed-version="2"`) {
		t.Fatalf("expected Bob profile to receive v2 broadcast patch, got: %s", patchBob.HTML)
	}

	if committedEvents.Load() < 1 {
		t.Fatalf("expected live.document.committed event to be published on app.Events after commit")
	}
	lastEventMu.Lock()
	evVer := lastEventPayload["version"]
	lastEventMu.Unlock()
	if evVer != uint64(2) {
		t.Fatalf("expected event payload version=2, got %v", evVer)
	}

	// 3. Competing edit from Bob using stale expected_version=1
	if err := wsBob.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-act-bob-conflict",
		Revision: patchBob.Revision,
		Params: map[string]any{
			"title":            "Bob Stale Overwrite",
			"status":           "draft",
			"severity":         "low",
			"summary":          "Bob stale edit based on version 1.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("write competing action: %v", err)
	}
	conflictPatch := readUntilMVCEnvelope(t, wsBob, func(e live.Envelope) bool {
		return e.Type == "patch" && e.ActionID == "mvc-act-bob-conflict"
	})
	if !strings.Contains(conflictPatch.HTML, `data-testid="conflict-banner"`) || !strings.Contains(conflictPatch.HTML, "Unified WebSocket Architecture v2") {
		t.Fatalf("expected Bob to receive conflict banner and resynced v2 state, got: %s", conflictPatch.HTML)
	}

	// 4. Revoke Bob's session via app.RevokeAllUserDevices and verify Bob's active socket is terminated
	if _, err := app.RevokeAllUserDevices(ctx, "user-bob"); err != nil {
		t.Fatalf("RevokeAllUserDevices: %v", err)
	}
	_ = wsBob.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "ReloadLatest",
		ActionID: "mvc-act-bob-after-revoke",
		Revision: conflictPatch.Revision,
	})
	var revokedEnv live.Envelope
	err := wsBob.ReadJSON(&revokedEnv)
	for err == nil && revokedEnv.Type != "error" {
		err = wsBob.ReadJSON(&revokedEnv)
	}
	if err == nil && revokedEnv.ErrorCode != "session_expired" {
		t.Fatalf("expected Bob's revoked socket to close or return session_expired, got %+v", revokedEnv)
	}
}

func TestMVCLivePostCommitPreAckDropReconnectAndAppRestartPersistence(t *testing.T) {
	dataDir := t.TempDir()

	var dropNextAck atomic.Bool
	app1 := newLiveTestMVCApp(t, dataDir, func(_ context.Context, env live.Envelope, _ live.ActionOutcome) bool {
		if env.ActionID == "mvc-durable-retry-1" && dropNextAck.CompareAndSwap(true, false) {
			return false
		}
		return true
	})

	ctx1, cancel1 := context.WithCancel(context.Background())
	if err := app1.UnifiedServer.Start(ctx1); err != nil {
		t.Fatalf("app1 UnifiedServer.Start: %v", err)
	}
	addr1 := app1.UnifiedServer.TCPAddr().String()
	baseURL1 := "http://" + addr1
	wsURL1 := "ws://" + addr1 + "/_live"

	if err := app1.LiveStore.SeedDocument(ctx1, live.WorkspaceDocument{
		ID:        "doc-restart-mvc",
		TenantID:  "acme",
		OwnerID:   "user-alice",
		Title:     "Pre-Drop Title",
		Status:    "draft",
		Severity:  "medium",
		Summary:   "Initial summary before pre-ack drop and full MVC restart.",
		Version:   1,
		UpdatedBy: "user-alice",
	}); err != nil {
		t.Fatalf("SeedDocument: %v", err)
	}

	alice1 := signInMVCProfile(t, baseURL1, wsURL1, "user-alice", "acme")
	_, compID, snap1 := alice1.loadWorkspaceHTML(t, "doc-restart-mvc")

	ws1 := alice1.connectLiveWS(t)

	if err := ws1.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  snap1,
	}); err != nil {
		t.Fatalf("mount ws1: %v", err)
	}
	_ = readUntilMVCEnvelope(t, ws1, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ID == compID
	})

	// Drop connection AFTER commit in store.DB and BEFORE client receives ack/patch
	dropNextAck.Store(true)
	_ = ws1.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-durable-retry-1",
		Revision: 1,
		Params: map[string]any{
			"title":            "Committed Across Pre-Ack Drop & Restart",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved exactly once and persisted in store.DB across full MVC restart.",
			"expected_version": "1",
		},
	})
	for {
		var preDropEnv live.Envelope
		err := ws1.ReadJSON(&preDropEnv)
		if err != nil {
			break
		}
		if preDropEnv.ActionID == "mvc-durable-retry-1" {
			t.Fatalf("expected socket to drop BEFORE receiving ack/patch for mvc-durable-retry-1, got %+v", preDropEnv)
		}
	}

	// Reconnect on app1 and retry the exact same actionID
	ws2 := alice1.connectLiveWS(t)
	if err := ws2.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  snap1,
	}); err != nil {
		t.Fatalf("mount ws2: %v", err)
	}
	_ = readUntilMVCEnvelope(t, ws2, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ID == compID
	})

	if err := ws2.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-durable-retry-1",
		Revision: 1,
		Params: map[string]any{
			"title":            "Committed Across Pre-Ack Drop & Restart",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved exactly once and persisted in store.DB across full MVC restart.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("retry action on ws2: %v", err)
	}
	retryAck := readUntilMVCEnvelope(t, ws2, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ActionID == "mvc-durable-retry-1"
	})
	if retryAck.Status != "duplicate_ignored" {
		t.Fatalf("expected duplicate_ignored on retry, got %+v", retryAck)
	}
	_ = ws2.Close()

	// Shut down app1 completely (closing store.DB, LiveEngine, UnifiedServer)
	cancel1()
	if err := app1.Shutdown(context.Background()); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	// Start a brand-new MVC App instance (app2) backed by the same dataDir
	app2 := newLiveTestMVCApp(t, dataDir, nil)
	defer func() {
		_ = app2.Shutdown(context.Background())
	}()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	if err := app2.UnifiedServer.Start(ctx2); err != nil {
		t.Fatalf("app2 UnifiedServer.Start: %v", err)
	}
	addr2 := app2.UnifiedServer.TCPAddr().String()
	baseURL2 := "http://" + addr2
	wsURL2 := "ws://" + addr2 + "/_live"

	// Sign in from a fresh browser session after server restart and verify saved data
	aliceFresh := signInMVCProfile(t, baseURL2, wsURL2, "user-alice", "acme")
	freshHTML, freshCompID, freshSnap := aliceFresh.loadWorkspaceHTML(t, "doc-restart-mvc")
	if !strings.Contains(freshHTML, "Committed Across Pre-Ack Drop &amp; Restart") && !strings.Contains(freshHTML, "Committed Across Pre-Ack Drop & Restart") {
		t.Fatalf("expected saved title on fresh sign-in after restart, got: %s", freshHTML)
	}
	if !strings.Contains(freshHTML, `data-committed-version="2"`) || !strings.Contains(freshHTML, `data-save-count="1"`) {
		t.Fatalf("expected exactly 1 committed mutation (version=2, saveCount=1) after restart, got: %s", freshHTML)
	}

	// Verify that replaying the same actionId even after a full MVC App restart is still deduplicated via store.DB
	wsFresh := aliceFresh.connectLiveWS(t)
	defer wsFresh.Close()
	_ = wsFresh.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        freshCompID,
		Component: "workspace-editor",
		Snapshot:  freshSnap,
	})
	_ = readUntilMVCEnvelope(t, wsFresh, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ID == freshCompID
	})

	_ = wsFresh.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       freshCompID,
		Action:   "Save",
		ActionID: "mvc-durable-retry-1",
		Revision: 1,
		Params: map[string]any{
			"title":            "Committed Across Pre-Ack Drop & Restart",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved exactly once and persisted in store.DB across full MVC restart.",
			"expected_version": "1",
		},
	})
	postRestartAck := readUntilMVCEnvelope(t, wsFresh, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ActionID == "mvc-durable-retry-1"
	})
	if postRestartAck.Status != "duplicate_ignored" {
		t.Fatalf("expected cross-restart duplicate_ignored from store.DB ActionRecordStore, got %+v", postRestartAck)
	}
}
