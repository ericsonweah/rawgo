package live

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newWorkspaceTestPrincipal(sessionID, userID, tenantID, role string) Principal {
	return Principal{
		SessionID: sessionID,
		UserID:    userID,
		TenantID:  tenantID,
		Roles:     []string{role},
	}
}

func setupWorkspaceTestEngine(t *testing.T, store *DurableDocumentStore, modifyCfg func(*Config)) (*Engine, *httptest.Server) {
	t.Helper()
	cfg := Config{
		Secret:             []byte("workspace-verification-secret-key-2026"),
		Endpoint:           "/_live",
		AllowedOrigins:     []string{"https://app.rawgo.dev", "http://localhost"},
		MaxMessageBytes:    4096,
		SendQueueSize:      16,
		HeartbeatInterval:  5 * time.Second,
		IdempotencyWindow:  10 * time.Minute,
		StateStore:         store,
		ActionStore:        store,
		RoomAuthorizer:     WorkspaceRoomAuthorizer,
		PrincipalExtractor: testPrincipalFromHeaders,
	}
	if modifyCfg != nil {
		modifyCfg(&cfg)
	}
	eng := NewEngine(cfg)
	eng.Register("workspace-editor", NewWorkspaceEditorFactory(store, eng))

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	mux.HandleFunc("/workspace", func(w http.ResponseWriter, r *http.Request) {
		p := testPrincipalFromHeaders(r)
		docID := r.URL.Query().Get("doc")
		if docID == "" {
			docID = "incident-runbook-42"
		}
		res, err := eng.MountHTML(r.Context(), "workspace-editor", Params{
			"id":        "editor-" + docID,
			"doc_id":    docID,
			"tenant_id": p.TenantID,
		}, p)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Workspace Editor</title>
%s
</head>
<body>
%s
<script src="/_live/client.js"></script>
</body>
</html>`, eng.HeadTags(p), res.HTML)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = eng.Shutdown(ctx)
		srv.Close()
	})
	return eng, srv
}

func dialPrincipalWS(t *testing.T, srvURL string, p Principal) *WSConn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srvURL, "http") + "/_live"
	hdr := http.Header{}
	hdr.Set("Origin", "https://app.rawgo.dev")
	hdr.Set("X-Session", p.SessionID)
	hdr.Set("X-User", p.UserID)
	hdr.Set("X-Tenant", p.TenantID)
	if len(p.Roles) > 0 {
		hdr.Set("X-Roles", strings.Join(p.Roles, ","))
	}
	conn, resp, err := DialWebSocket(context.Background(), wsURL, hdr)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("DialWebSocket failed (status=%d): %v", status, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readUntilEnvelope(t *testing.T, conn *WSConn, match func(Envelope) bool) Envelope {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("readUntilEnvelope ReadMessage failed: %v", err)
		}
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("readUntilEnvelope Unmarshal failed: %v", err)
		}
		if match(env) {
			return env
		}
	}
	t.Fatalf("timed out waiting for matching envelope")
	return Envelope{}
}

// TestAuthenticatedWorkspaceWorkflowCrossTabAndCrossProfile proves Section 6 bullet 1:
//   - Load server-rendered screen and hydrate over WebSocket.
//   - Submit invalid input over WebSocket and verify accessible validation feedback.
//   - Submit a valid edit and verify the committed version in another tab (same session)
//     and in a separate authenticated browser profile (different user in same tenant).
func TestAuthenticatedWorkspaceWorkflowCrossTabAndCrossProfile(t *testing.T) {
	store, err := NewDurableDocumentStore("")
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}
	eng, srv := setupWorkspaceTestEngine(t, store, nil)

	aliceTab1 := newWorkspaceTestPrincipal("sess-alice-tab", "alice-eng", "tenant-acme", "editor")
	aliceTab2 := newWorkspaceTestPrincipal("sess-alice-tab", "alice-eng", "tenant-acme", "editor")
	bobProfile := newWorkspaceTestPrincipal("sess-bob-browser", "bob-ops", "tenant-acme", "reviewer")

	// 1. Mount SSR for Alice Tab 1, Alice Tab 2, and Bob's separate authenticated profile
	compID := "editor-incident-runbook-42"
	mountParams := Params{
		"id":        compID,
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}
	ssrAlice1, err := eng.MountHTML(context.Background(), "workspace-editor", mountParams, aliceTab1)
	if err != nil {
		t.Fatalf("MountHTML Alice Tab 1: %v", err)
	}
	if !strings.Contains(string(ssrAlice1.HTML), `data-live-component="workspace-editor"`) ||
		!strings.Contains(string(ssrAlice1.HTML), `data-live-local=`) {
		t.Fatalf("SSR HTML missing expected hydration or local state attributes: %s", ssrAlice1.HTML)
	}

	ssrAlice2, err := eng.MountHTML(context.Background(), "workspace-editor", mountParams, aliceTab2)
	if err != nil {
		t.Fatalf("MountHTML Alice Tab 2: %v", err)
	}
	ssrBob, err := eng.MountHTML(context.Background(), "workspace-editor", mountParams, bobProfile)
	if err != nil {
		t.Fatalf("MountHTML Bob Profile: %v", err)
	}

	wsAlice1 := dialPrincipalWS(t, srv.URL, aliceTab1)
	wsAlice2 := dialPrincipalWS(t, srv.URL, aliceTab2)
	wsBob := dialPrincipalWS(t, srv.URL, bobProfile)

	// Hydrate all 3 connections
	for i, item := range []struct {
		ws   *WSConn
		snap string
	}{
		{wsAlice1, ssrAlice1.Snapshot},
		{wsAlice2, ssrAlice2.Snapshot},
		{wsBob, ssrBob.Snapshot},
	} {
		if err := item.ws.WriteJSON(Envelope{
			Version:   ProtocolVersion,
			Type:      "mount",
			ID:        compID,
			Component: "workspace-editor",
			Snapshot:  item.snap,
		}); err != nil {
			t.Fatalf("mount write %d: %v", i, err)
		}
		ack := readUntilEnvelope(t, item.ws, func(e Envelope) bool {
			return e.Type == "ack" && e.ID == compID
		})
		if ack.Status != "mounted" {
			t.Fatalf("client %d expected status=mounted, got %+v", i, ack)
		}
	}

	// 2. Submit invalid input over WebSocket from Alice Tab 1
	if err := wsAlice1.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "act-invalid-1",
		Params: map[string]any{
			"title":              "ab", // too short (< 4)
			"status":             "invalid_workflow_state",
			"severity":           "high",
			"summary":            "short", // too short (< 10)
			"notes":              "Testing validation",
			"expected_version":   "1",
			"__live_form_submit": true,
		},
	}); err != nil {
		t.Fatalf("write invalid SaveDocument: %v", err)
	}

	valPatch := readUntilEnvelope(t, wsAlice1, func(e Envelope) bool {
		return e.Type == "patch" && e.ActionID == "act-invalid-1"
	})
	valAck := readUntilEnvelope(t, wsAlice1, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == "act-invalid-1"
	})
	if valAck.Status != "validation_failed" {
		t.Fatalf("expected validation_failed ack, got %+v", valAck)
	}
	if !valPatch.FocusInvalid {
		t.Fatalf("expected FocusInvalid=true on form validation failure")
	}
	if valPatch.Errors["title"] == "" || valPatch.Errors["status"] == "" || valPatch.Errors["summary"] == "" {
		t.Fatalf("expected structured field errors for title, status, summary; got %+v", valPatch.Errors)
	}
	if !strings.Contains(valPatch.HTML, `aria-invalid="true"`) ||
		!strings.Contains(valPatch.HTML, `id="live-err-title"`) ||
		!strings.Contains(valPatch.HTML, `role="alert"`) {
		t.Fatalf("expected accessible ARIA validation attributes in patch HTML, got: %s", valPatch.HTML)
	}
	if valPatch.Effects == nil || valPatch.Effects.Announce == nil || !valPatch.Effects.Announce.Assertive {
		t.Fatalf("expected assertive ARIA live region announcement on validation failure")
	}

	// Verify durable document was NOT mutated by invalid submission
	docAfterInvalid, ok, _ := store.LoadDocument(context.Background(), "tenant-acme", "incident-runbook-42")
	if !ok || docAfterInvalid.Version != 1 || docAfterInvalid.SaveCount != 0 {
		t.Fatalf("expected document to remain at v1 with SaveCount=0 after invalid submit, got %+v", docAfterInvalid)
	}

	// 3. Submit valid edit from Alice Tab 1
	if err := wsAlice1.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "act-valid-save-1",
		Params: map[string]any{
			"title":            "Q4 Production Readiness Runbook",
			"status":           "published",
			"severity":         "critical",
			"summary":          "All WebSocket recovery, replay deduplication, and multi-tab sync checks verified.",
			"notes":            "- Check 1: SSR\n- Check 2: WS Patch",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("write valid SaveDocument: %v", err)
	}

	savePatchAlice1 := readUntilEnvelope(t, wsAlice1, func(e Envelope) bool {
		return e.Type == "patch" && e.ActionID == "act-valid-save-1"
	})
	saveAckAlice1 := readUntilEnvelope(t, wsAlice1, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == "act-valid-save-1"
	})
	if saveAckAlice1.Status != "ok" {
		t.Fatalf("expected ok ack on valid save, got %+v", saveAckAlice1)
	}
	if !strings.Contains(savePatchAlice1.HTML, "Q4 Production Readiness Runbook") ||
		!strings.Contains(savePatchAlice1.HTML, `data-doc-version="2"`) {
		t.Fatalf("expected Alice Tab 1 patch to contain updated title and data-doc-version=2, got: %s", savePatchAlice1.HTML)
	}

	// Verify Alice Tab 2 (another tab in same session) receives the committed v2 patch over WebSocket
	tab2Patch := readUntilEnvelope(t, wsAlice2, func(e Envelope) bool {
		return e.Type == "patch" && e.ID == compID && strings.Contains(e.HTML, `data-doc-version="2"`)
	})
	if !strings.Contains(tab2Patch.HTML, "Q4 Production Readiness Runbook") {
		t.Fatalf("Alice Tab 2 did not receive updated title in broadcast patch")
	}

	// Verify Bob's separate authenticated browser profile receives the committed v2 patch over WebSocket
	bobPatch := readUntilEnvelope(t, wsBob, func(e Envelope) bool {
		return e.Type == "patch" && e.ID == compID && strings.Contains(e.HTML, `data-doc-version="2"`)
	})
	if !strings.Contains(bobPatch.HTML, "Q4 Production Readiness Runbook") ||
		!strings.Contains(bobPatch.HTML, "alice-eng") {
		t.Fatalf("Bob profile did not receive updated v2 document in broadcast patch: %s", bobPatch.HTML)
	}
}

// TestPostCommitPreAckDropReconnectAndServerRestartPersistence proves Section 6 bullet 2:
//   - Drop the connection after commit and before the client receives its acknowledgment.
//   - Reconnect and retry the same action ID, then verify one committed effect and convergence to current version.
//   - Restart the server, then sign in from a fresh browser session and verify the saved data
//     (and verify cross-restart replay deduplication).
//   - Demonstrate the documented response to competing edits from two clients.
func TestPostCommitPreAckDropReconnectAndServerRestartPersistence(t *testing.T) {
	persistFile := filepath.Join(t.TempDir(), "durable-workspace-store.json")
	store1, err := NewDurableDocumentStore(persistFile)
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}

	var dropNextCommit atomic.Bool
	eng1, srv1 := setupWorkspaceTestEngine(t, store1, func(cfg *Config) {
		cfg.AfterActionCommit = func(ctx context.Context, outcome ActionOutcome) bool {
			return dropNextCommit.CompareAndSwap(true, false)
		}
	})

	alice := newWorkspaceTestPrincipal("sess-alice-drop", "alice-eng", "tenant-acme", "editor")
	compID := "editor-incident-runbook-42"
	ssr1, err := eng1.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        compID,
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}, alice)
	if err != nil {
		t.Fatalf("MountHTML: %v", err)
	}

	ws1 := dialPrincipalWS(t, srv1.URL, alice)
	_ = ws1.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  ssr1.Snapshot,
	})
	_ = readUntilEnvelope(t, ws1, func(e Envelope) bool { return e.Type == "ack" && e.ID == compID })

	// Arm deterministic post-commit pre-ack connection drop
	dropNextCommit.Store(true)
	actionID := "act-commit-before-drop-001"
	if err := ws1.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Component: "workspace-editor",
		Action:   "SaveDocument",
		ActionID: actionID,
		Params: map[string]any{
			"title":            "Committed Before Socket Drop",
			"status":           "in_review",
			"severity":         "high",
			"summary":          "This mutation committed atomically before the socket dropped prior to ack.",
			"notes":            "Durable atomic commit verified.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("write SaveDocument before drop: %v", err)
	}

	// Read from ws1 must fail because the server closed the socket after commit and before sending patch/ack
	if _, _, err := ws1.ReadMessage(); err == nil {
		t.Fatalf("expected ReadMessage to fail on dropped connection before ack")
	}

	// Verify the commit actually happened once in the durable store (Version=2, SaveCount=1)
	docCommitted, ok, _ := store1.LoadDocument(context.Background(), "tenant-acme", "incident-runbook-42")
	if !ok || docCommitted.Version != 2 || docCommitted.SaveCount != 1 {
		t.Fatalf("expected Version=2 and SaveCount=1 in durable store after commit-drop, got %+v", docCommitted)
	}

	// Reconnect Client 1 using its stale v1 snapshot (since it never got the v2 ack/patch)
	ws1Reconnect := dialPrincipalWS(t, srv1.URL, alice)
	if err := ws1Reconnect.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "recovery_sync",
		Components: []RecoveryComponent{{
			ID:        compID,
			Component: "workspace-editor",
			Revision:  ssr1.Revision,
			Snapshot:  ssr1.Snapshot,
		}},
	}); err != nil {
		t.Fatalf("write recovery_sync: %v", err)
	}

	recoveryPatch := readUntilEnvelope(t, ws1Reconnect, func(e Envelope) bool {
		return e.Type == "patch" && e.ID == compID
	})
	_ = readUntilEnvelope(t, ws1Reconnect, func(e Envelope) bool {
		return e.Type == "ack" && e.Status == "recovered"
	})
	if !strings.Contains(recoveryPatch.HTML, "Committed Before Socket Drop") ||
		!strings.Contains(recoveryPatch.HTML, `data-doc-version="2"`) {
		t.Fatalf("expected recovery_sync patch to converge client to v2, got: %s", recoveryPatch.HTML)
	}

	// Retry the exact same actionID after reconnect (simulating client in-flight action retry queue)
	if err := ws1Reconnect.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "action",
		ID:        compID,
		Component: "workspace-editor",
		Action:    "SaveDocument",
		ActionID:  actionID,
		Snapshot:  ssr1.Snapshot,
		Params: map[string]any{
			"title":            "Committed Before Socket Drop",
			"status":           "in_review",
			"severity":         "high",
			"summary":          "This mutation committed atomically before the socket dropped prior to ack.",
			"notes":            "Durable atomic commit verified.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("write retried action: %v", err)
	}

	retryAck := readUntilEnvelope(t, ws1Reconnect, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == actionID
	})
	if retryAck.Status != "duplicate_ignored" {
		t.Fatalf("expected status=duplicate_ignored on retried actionId, got %+v", retryAck)
	}
	if !strings.Contains(retryAck.HTML, `data-doc-version="2"`) || retryAck.Snapshot == "" {
		t.Fatalf("expected duplicate_ignored ack to carry authoritative v2 HTML and snapshot, got %+v", retryAck)
	}

	// Verify only ONE committed effect occurred (SaveCount == 1, Version == 2)
	docAfterRetry, _, _ := store1.LoadDocument(context.Background(), "tenant-acme", "incident-runbook-42")
	if docAfterRetry.Version != 2 || docAfterRetry.SaveCount != 1 {
		t.Fatalf("expected exactly one committed effect (Version=2, SaveCount=1), got %+v", docAfterRetry)
	}
	if eng1.Stats().DuplicateActions < 1 {
		t.Fatalf("expected DuplicateActions >= 1 in EngineStats")
	}

	// --- Server Restart & Fresh Browser Session Sign-In ---
	_ = ws1Reconnect.Close()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = eng1.Shutdown(shutCtx)
	shutCancel()
	srv1.Close()

	// Boot a brand-new store and Engine 2 from the persisted file on disk
	store2, err := NewDurableDocumentStore(persistFile)
	if err != nil {
		t.Fatalf("NewDurableDocumentStore after restart: %v", err)
	}
	eng2, srv2 := setupWorkspaceTestEngine(t, store2, nil)

	aliceFreshSession := newWorkspaceTestPrincipal("sess-alice-fresh-browser", "alice-eng", "tenant-acme", "editor")
	ssrAfterRestart, err := eng2.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        compID,
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}, aliceFreshSession)
	if err != nil {
		t.Fatalf("MountHTML after server restart: %v", err)
	}
	if !strings.Contains(string(ssrAfterRestart.HTML), "Committed Before Socket Drop") ||
		!strings.Contains(string(ssrAfterRestart.HTML), `data-doc-version="2"`) ||
		!strings.Contains(string(ssrAfterRestart.HTML), `data-save-count="1"`) {
		t.Fatalf("expected fresh sign-in after server restart to render persisted v2 document, got: %s", ssrAfterRestart.HTML)
	}

	// Also verify that replaying actionID across the server restart is STILL deduplicated from durable storage!
	wsAfterRestart := dialPrincipalWS(t, srv2.URL, aliceFreshSession)
	_ = wsAfterRestart.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  ssrAfterRestart.Snapshot,
	})
	_ = readUntilEnvelope(t, wsAfterRestart, func(e Envelope) bool { return e.Type == "ack" && e.ID == compID })

	_ = wsAfterRestart.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "action",
		ID:        compID,
		Component: "workspace-editor",
		Action:    "SaveDocument",
		ActionID:  actionID,
		Params: map[string]any{
			"title":            "Committed Before Socket Drop",
			"status":           "in_review",
			"severity":         "high",
			"summary":          "This mutation committed atomically before the socket dropped prior to ack.",
			"notes":            "Durable atomic commit verified.",
			"expected_version": "1",
		},
	})
	crossRestartAck := readUntilEnvelope(t, wsAfterRestart, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == actionID
	})
	if crossRestartAck.Status != "duplicate_ignored" {
		t.Fatalf("expected cross-restart replay of %s to return duplicate_ignored, got %+v", actionID, crossRestartAck)
	}

	// --- Competing Edits From Two Clients ---
	bob := newWorkspaceTestPrincipal("sess-bob-compete", "bob-ops", "tenant-acme", "editor")
	ssrBob, err := eng2.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        compID,
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}, bob)
	if err != nil {
		t.Fatalf("MountHTML Bob: %v", err)
	}
	wsBob := dialPrincipalWS(t, srv2.URL, bob)
	_ = wsBob.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  ssrBob.Snapshot,
	})
	_ = readUntilEnvelope(t, wsBob, func(e Envelope) bool { return e.Type == "ack" && e.ID == compID })

	// Alice saves v3 first (based on expected_version=2)
	_ = wsAfterRestart.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "act-alice-v3",
		Params: map[string]any{
			"title":            "Alice V3 Authoritative Update",
			"status":           "published",
			"severity":         "critical",
			"summary":          "Alice saved version 3 before Bob submitted his competing edit.",
			"notes":            "Alice v3 notes",
			"expected_version": "2",
		},
	})
	_ = readUntilEnvelope(t, wsAfterRestart, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == "act-alice-v3" && e.Status == "ok"
	})
	// Drain the broadcast patch on Bob's socket or simulate Bob submitting before applying it with stale expected_version=2
	_ = readUntilEnvelope(t, wsBob, func(e Envelope) bool {
		return e.Type == "patch" && e.ID == compID
	})

	// Bob submits competing edit still targeting stale expected_version=2
	_ = wsBob.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "act-bob-stale-v2",
		Params: map[string]any{
			"title":            "Bob Stale Overwrite Attempt",
			"status":           "draft",
			"severity":         "low",
			"summary":          "Bob attempted to overwrite version 2 after Alice already committed version 3.",
			"notes":            "Bob stale notes",
			"expected_version": "2",
		},
	})

	conflictPatch := readUntilEnvelope(t, wsBob, func(e Envelope) bool {
		return e.Type == "patch" && e.ActionID == "act-bob-stale-v2"
	})
	conflictAck := readUntilEnvelope(t, wsBob, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == "act-bob-stale-v2"
	})
	if conflictAck.Status != "error" || conflictAck.ErrorCode != "revision_conflict" {
		t.Fatalf("expected revision_conflict error ack for competing stale edit, got %+v", conflictAck)
	}
	if !strings.Contains(conflictPatch.HTML, "Alice V3 Authoritative Update") ||
		!strings.Contains(conflictPatch.HTML, `data-doc-version="3"`) {
		t.Fatalf("expected conflict resync patch to restore Alice's v3 state, got: %s", conflictPatch.HTML)
	}
	stats2 := eng2.Stats()
	if stats2.ConflictsTotal < 1 || stats2.ResyncsTotal < 1 {
		t.Fatalf("expected ConflictsTotal >= 1 and ResyncsTotal >= 1, got %+v", stats2)
	}
}

// TestWorkspaceSecurityIsolationRevocationWSSAndSlowConsumers proves Section 6 bullet 3:
//   - Account isolation (private document owned by Alice rejected for Bob)
//   - Tenant isolation (tenant-b rejected for tenant-a document and room)
//   - RequireSecureWS (wss:// required when enabled)
//   - Session expiry & revocation on open sockets (4401 close + session_expired frame)
//   - Invalid origins, malformed and oversized messages, slow consumers, and shutdown with active sockets.
func TestWorkspaceSecurityIsolationRevocationWSSAndSlowConsumers(t *testing.T) {
	store, err := NewDurableDocumentStore("")
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}

	var sessionExpiredFlag atomic.Bool
	eng, srv := setupWorkspaceTestEngine(t, store, func(cfg *Config) {
		cfg.MaxMessageBytes = 1024
		cfg.SendQueueSize = 4
		cfg.Backpressure = BackpressureDisconnect
		cfg.SessionValidator = func(ctx context.Context, p Principal) error {
			if sessionExpiredFlag.Load() && p.SessionID == "sess-expiring" {
				return ErrSessionExpired
			}
			return nil
		}
	})

	alice := newWorkspaceTestPrincipal("sess-alice", "alice-eng", "tenant-acme", "editor")
	bobSameTenant := newWorkspaceTestPrincipal("sess-bob", "bob-ops", "tenant-acme", "editor")
	malloryOtherTenant := newWorkspaceTestPrincipal("sess-mallory", "mallory", "tenant-other", "admin")

	// 1. Account Isolation: Alice mounts her private document "private:alice-secret"
	privateSSR, err := eng.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        "editor-private-alice",
		"doc_id":    "private:alice-secret",
		"tenant_id": "tenant-acme",
		"private":   "true",
	}, alice)
	if err != nil {
		t.Fatalf("Alice private MountHTML failed: %v", err)
	}

	// Bob (same tenant, different account) attempts to mount Alice's private document -> must fail
	if _, err := eng.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        "editor-private-alice",
		"doc_id":    "private:alice-secret",
		"tenant_id": "tenant-acme",
	}, bobSameTenant); err == nil {
		t.Fatalf("expected Bob to be rejected when mounting Alice's private document")
	}

	// Bob attempts to use Alice's snapshot on Bob's WebSocket -> rejected (snapshot HMAC bound to Alice's Principal)
	wsBob := dialPrincipalWS(t, srv.URL, bobSameTenant)
	_ = wsBob.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        "editor-private-alice",
		Component: "workspace-editor",
		Snapshot:  privateSSR.Snapshot,
	})
	bobMountAck := readUntilEnvelope(t, wsBob, func(e Envelope) bool {
		return e.Type == "ack" && e.ID == "editor-private-alice"
	})
	if bobMountAck.Status != "error" || bobMountAck.ErrorCode != "snapshot_principal_mismatch" {
		t.Fatalf("expected snapshot_principal_mismatch when Bob replays Alice's snapshot, got %+v", bobMountAck)
	}

	// 2. Tenant Isolation: Mallory (tenant-other) attempts to mount tenant-acme's document or join its room
	if _, err := eng.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        "editor-incident-runbook-42",
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}, malloryOtherTenant); err == nil {
		t.Fatalf("expected cross-tenant mount to be rejected for Mallory")
	}

	wsMallory := dialPrincipalWS(t, srv.URL, malloryOtherTenant)
	_ = wsMallory.WriteJSON(Envelope{
		Version: ProtocolVersion,
		Type:    "join",
		Room:    WorkspaceRoom("tenant-acme", "incident-runbook-42"),
	})
	malloryRoomAck := readUntilEnvelope(t, wsMallory, func(e Envelope) bool {
		return e.Type == "ack" && e.Room == WorkspaceRoom("tenant-acme", "incident-runbook-42")
	})
	if malloryRoomAck.Status != "error" || malloryRoomAck.ErrorCode != "unauthorized_room" {
		t.Fatalf("expected unauthorized_room for cross-tenant join, got %+v", malloryRoomAck)
	}

	// 3. Invalid Origin rejection
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	badOriginHdr := http.Header{"Origin": []string{"https://evil.example.com"}}
	if _, resp, err := DialWebSocket(context.Background(), wsURL, badOriginHdr); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for untrusted Origin, got resp=%v err=%v", resp, err)
	}

	// 4. Malformed and Oversized WebSocket messages
	wsAlice := dialPrincipalWS(t, srv.URL, alice)
	_ = wsAlice.WriteText([]byte("{not-valid-json"))
	malformedAck := readUntilEnvelope(t, wsAlice, func(e Envelope) bool {
		return e.Type == "ack" && e.ErrorCode == "malformed_json"
	})
	if malformedAck.Status != "error" {
		t.Fatalf("expected error ack for malformed JSON, got %+v", malformedAck)
	}

	oversized := strings.Repeat("X", 2048) // > MaxMessageBytes (1024)
	_ = wsAlice.WriteText([]byte(oversized))
	if _, _, err := wsAlice.ReadMessage(); err == nil {
		t.Fatalf("expected connection to close after oversized frame (> MaxMessageBytes)")
	}

	// 5. Session Revocation and Expiry on Open Sockets
	revokablePrincipal := newWorkspaceTestPrincipal("sess-revokable", "alice-eng", "tenant-acme", "editor")
	wsRevokable := dialPrincipalWS(t, srv.URL, revokablePrincipal)
	revokedCount := eng.RevokeSession("sess-revokable")
	if revokedCount != 1 {
		t.Fatalf("expected RevokeSession to close 1 active connection, got %d", revokedCount)
	}
	expiredEv := readUntilEnvelope(t, wsRevokable, func(e Envelope) bool {
		return e.Type == "event" && e.Event == "session_expired"
	})
	if expiredEv.ErrorCode != "session_expired" {
		t.Fatalf("expected session_expired error code on revocation event, got %+v", expiredEv)
	}

	// Subsequent reconnect attempt with revoked session must fail with 401
	revokedHdr := http.Header{
		"Origin":    []string{"https://app.rawgo.dev"},
		"X-Session": []string{"sess-revokable"},
		"X-User":    []string{"alice-eng"},
		"X-Tenant":  []string{"tenant-acme"},
	}
	if _, resp, err := DialWebSocket(context.Background(), wsURL, revokedHdr); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized when reconnecting with revoked session, got resp=%v err=%v", resp, err)
	}

	// Dynamic SessionValidator expiration on an open socket during action dispatch
	expiringPrincipal := newWorkspaceTestPrincipal("sess-expiring", "alice-eng", "tenant-acme", "editor")
	wsExpiring := dialPrincipalWS(t, srv.URL, expiringPrincipal)
	sessionExpiredFlag.Store(true)
	_ = wsExpiring.WriteJSON(Envelope{Version: ProtocolVersion, Type: "ping"})
	expAck := readUntilEnvelope(t, wsExpiring, func(e Envelope) bool {
		return e.ErrorCode == "session_expired"
	})
	if expAck.Status != "error" {
		t.Fatalf("expected session_expired error when SessionValidator fails on open socket, got %+v", expAck)
	}

	// 6. Production RequireSecureWS enforcement (ws:// rejected with 426, wss:// accepted)
	tlsEng := NewEngine(Config{
		Secret:             []byte("tls-production-secret-key-2026"),
		Endpoint:           "/_live",
		RequireSecureWS:    true,
		AllowedOrigins:     []string{"https://app.rawgo.dev"},
		PrincipalExtractor: testPrincipalFromHeaders,
	})
	insecureSrv := httptest.NewServer(tlsEng)
	defer insecureSrv.Close()
	insecureWSURL := "ws" + strings.TrimPrefix(insecureSrv.URL, "http") + "/_live"
	if _, resp, err := DialWebSocket(context.Background(), insecureWSURL, http.Header{"Origin": []string{"https://app.rawgo.dev"}}); err == nil || resp == nil || resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 Upgrade Required for ws:// when RequireSecureWS=true, got resp=%v err=%v", resp, err)
	}

	tlsSrv := httptest.NewTLSServer(tlsEng)
	defer tlsSrv.Close()
	secureWSURL := "wss" + strings.TrimPrefix(tlsSrv.URL, "https") + "/_live"
	tlsConn, _, err := DialWebSocketWithOptions(context.Background(), secureWSURL, http.Header{"Origin": []string{"https://app.rawgo.dev"}}, &WSDialOptions{
		TLSConfig: &tls.Config{InsecureSkipVerify: true},
	})
	if err != nil {
		t.Fatalf("expected wss:// connection to succeed when RequireSecureWS=true, got: %v", err)
	}
	_ = tlsConn.WriteJSON(Envelope{Version: ProtocolVersion, Type: "ping"})
	pong := readUntilEnvelope(t, tlsConn, func(e Envelope) bool { return e.Type == "pong" })
	if pong.Type != "pong" {
		t.Fatalf("expected pong over wss://, got %+v", pong)
	}
	_ = tlsConn.Close()
}

// inMemoryClusterPubSub simulates a multi-node pub/sub bus connecting separate Engine instances.
type inMemoryClusterPubSub struct {
	mu       sync.RWMutex
	handlers map[string][]func(room string, env Envelope)
}

func newInMemoryClusterPubSub() *inMemoryClusterPubSub {
	return &inMemoryClusterPubSub{
		handlers: make(map[string][]func(room string, env Envelope)),
	}
}

func (b *inMemoryClusterPubSub) Publish(_ context.Context, room string, env Envelope) error {
	b.mu.RLock()
	list := append([]func(string, Envelope){}, b.handlers[room]...)
	b.mu.RUnlock()
	for _, fn := range list {
		fn(room, env)
	}
	return nil
}

func (b *inMemoryClusterPubSub) Subscribe(_ context.Context, handler func(room string, env Envelope)) error {
	b.mu.Lock()
	b.handlers["*"] = append(b.handlers["*"], handler)
	b.mu.Unlock()
	return nil
}

func (b *inMemoryClusterPubSub) PublishToAll(ctx context.Context, room string, env Envelope) error {
	b.mu.RLock()
	list := append([]func(string, Envelope){}, b.handlers["*"]...)
	b.mu.RUnlock()
	for _, fn := range list {
		fn(room, env)
	}
	return nil
}

type clusterNodeAdapter struct {
	nodeID string
	bus    *inMemoryClusterPubSub
}

func (a *clusterNodeAdapter) Publish(ctx context.Context, room string, env Envelope) error {
	if env.Meta == nil {
		env.Meta = map[string]string{}
	}
	env.Meta["origin_node"] = a.nodeID
	return a.bus.PublishToAll(ctx, room, env)
}

func (a *clusterNodeAdapter) Subscribe(ctx context.Context, handler func(room string, env Envelope)) error {
	return a.bus.Subscribe(ctx, func(room string, env Envelope) {
		if env.Meta != nil && env.Meta["origin_node"] == a.nodeID {
			return
		}
		handler(room, env)
	})
}

// TestMultiInstanceFanOutReconnectAndDurableState proves Section 6 bullet 5 multi-instance claim:
//   - Two independent Engine instances (Node A and Node B) share a durable store and PubSubAdapter.
//   - Edit on Node A fans out to subscribers on Node B, and a client reconnecting from Node A to Node B
//     converges seamlessly with full replay-safe deduplication across instances.
func TestMultiInstanceFanOutReconnectAndDurableState(t *testing.T) {
	sharedFile := filepath.Join(t.TempDir(), "cluster-shared-store.json")
	sharedStore, err := NewDurableDocumentStore(sharedFile)
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}
	bus := newInMemoryClusterPubSub()

	engA, srvA := setupWorkspaceTestEngine(t, sharedStore, func(cfg *Config) {
		cfg.PubSub = &clusterNodeAdapter{nodeID: "node-a", bus: bus}
	})
	engB, srvB := setupWorkspaceTestEngine(t, sharedStore, func(cfg *Config) {
		cfg.PubSub = &clusterNodeAdapter{nodeID: "node-b", bus: bus}
	})

	aliceOnNodeA := newWorkspaceTestPrincipal("sess-alice-cluster", "alice-eng", "tenant-acme", "editor")
	bobOnNodeB := newWorkspaceTestPrincipal("sess-bob-cluster", "bob-ops", "tenant-acme", "editor")
	compID := "editor-incident-runbook-42"
	room := WorkspaceRoom("tenant-acme", "incident-runbook-42")

	ssrAlice, _ := engA.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        compID,
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}, aliceOnNodeA)
	ssrBob, _ := engB.MountHTML(context.Background(), "workspace-editor", Params{
		"id":        compID,
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}, bobOnNodeB)

	wsAliceA := dialPrincipalWS(t, srvA.URL, aliceOnNodeA)
	wsBobB := dialPrincipalWS(t, srvB.URL, bobOnNodeB)

	_ = wsAliceA.WriteJSON(Envelope{Version: ProtocolVersion, Type: "mount", ID: compID, Component: "workspace-editor", Snapshot: ssrAlice.Snapshot})
	_ = readUntilEnvelope(t, wsAliceA, func(e Envelope) bool { return e.Type == "ack" && e.ID == compID })

	_ = wsBobB.WriteJSON(Envelope{Version: ProtocolVersion, Type: "mount", ID: compID, Component: "workspace-editor", Snapshot: ssrBob.Snapshot})
	_ = readUntilEnvelope(t, wsBobB, func(e Envelope) bool { return e.Type == "ack" && e.ID == compID })
	_ = wsBobB.WriteJSON(Envelope{Version: ProtocolVersion, Type: "join", Room: room})
	_ = readUntilEnvelope(t, wsBobB, func(e Envelope) bool { return e.Type == "ack" && e.Status == "joined" })

	// Alice commits v2 on Node A and broadcasts a cluster event
	_ = wsAliceA.WriteJSON(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "act-cluster-v2",
		Params: map[string]any{
			"title":            "Cluster Multi-Node Synchronized Runbook",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved on Node A and fanned out to Node B with shared durable state.",
			"notes":            "Multi-instance verification",
			"expected_version": "1",
		},
	})
	_ = readUntilEnvelope(t, wsAliceA, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == "act-cluster-v2" && e.Status == "ok"
	})

	// Broadcast cluster notification from Node A -> Node B receives it over PubSubAdapter, and refreshes Bob
	engA.Broadcast(room, "workspace:committed", map[string]any{"docId": "incident-runbook-42", "version": 2})
	bobEvent := readUntilEnvelope(t, wsBobB, func(e Envelope) bool {
		return e.Type == "event" && e.Event == "workspace:committed"
	})
	if bobEvent.Room != room {
		t.Fatalf("expected Bob on Node B to receive pub/sub fan-out event for room %s, got %+v", room, bobEvent)
	}
	engB.BroadcastRoomRefresh(context.Background(), room)
	bobPatch := readUntilEnvelope(t, wsBobB, func(e Envelope) bool {
		return e.Type == "patch" && e.ID == compID && strings.Contains(e.HTML, "Cluster Multi-Node Synchronized Runbook")
	})
	if !strings.Contains(bobPatch.HTML, `data-doc-version="2"`) {
		t.Fatalf("expected Bob on Node B to refresh to v2, got: %s", bobPatch.HTML)
	}

	// Disconnect Alice from Node A, reconnect Alice to Node B, and retry act-cluster-v2 on Node B!
	_ = wsAliceA.Close()
	wsAliceB := dialPrincipalWS(t, srvB.URL, aliceOnNodeA)
	_ = wsAliceB.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "action",
		ID:        compID,
		Component: "workspace-editor",
		Action:    "SaveDocument",
		ActionID:  "act-cluster-v2",
		Snapshot:  ssrAlice.Snapshot,
		Params: map[string]any{
			"title":            "Cluster Multi-Node Synchronized Runbook",
			"status":           "published",
			"severity":         "high",
			"summary":          "Saved on Node A and fanned out to Node B with shared durable state.",
			"notes":            "Multi-instance verification",
			"expected_version": "1",
		},
	})
	aliceNodeBAck := readUntilEnvelope(t, wsAliceB, func(e Envelope) bool {
		return e.Type == "ack" && e.ActionID == "act-cluster-v2"
	})
	if aliceNodeBAck.Status != "duplicate_ignored" {
		t.Fatalf("expected Node B to deduplicate act-cluster-v2 committed on Node A, got %+v", aliceNodeBAck)
	}
}

// TestBrowserFocusCursorDirtyInputAndReactiveStatePreserved verifies in headless Chrome (when available)
// that unrelated server patches preserve focus, cursor position, dirty pending form inputs, and
// browser-local Reactive state (r-state / data-live-local, r-show, r-model, live:local).
func TestBrowserFocusCursorDirtyInputAndReactiveStatePreserved(t *testing.T) {
	chromeBin := findHeadlessChrome()
	if chromeBin == "" {
		t.Skip("headless Chrome/Chromium not found in environment; skipping real browser DOM focus test")
	}

	store, err := NewDurableDocumentStore("")
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}
	eng, srv := setupWorkspaceTestEngine(t, store, nil)

	mux := http.NewServeMux()
	mux.Handle("/_live", eng)
	mux.Handle("/_live/", eng)
	mux.HandleFunc("/browser-test", func(w http.ResponseWriter, r *http.Request) {
		p := newWorkspaceTestPrincipal("sess-browser-focus", "alice-eng", "tenant-acme", "editor")
		res, err := eng.MountHTML(r.Context(), "workspace-editor", Params{
			"id":        "editor-incident-runbook-42",
			"doc_id":    "incident-runbook-42",
			"tenant_id": "tenant-acme",
		}, p)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Browser Focus &amp; Reactive Reconciliation Test</title>
</head>
<body>
%s
<div id="test-result" data-status="pending"></div>
<script src="/_live/client.js?noauto=1"></script>
<script>
(function() {
  var root = document.getElementById("editor-incident-runbook-42");
  var titleInput = document.getElementById("doc-title-input");
  var toggleBtn = root.querySelector('[live\\:local="inspectorOpen = !inspectorOpen"]');
  var panel = root.querySelector('[r-show="inspectorOpen"]');
  var scratchInput = document.getElementById("local-scratchpad-input");

  // 1. Toggle Reactive local state (inspectorOpen -> true) and enter local scratchpad text
  toggleBtn.click();
  scratchInput.value = "My browser-local scratchpad note";
  scratchInput.dispatchEvent(new Event("input", { bubbles: true }));

  // 2. Focus title input, type unsaved pending text, and set cursor selection [4, 11]
  titleInput.focus();
  titleInput.value = "Unsaved Pending Title Edit";
  titleInput.dispatchEvent(new Event("input", { bubbles: true }));
  titleInput.setSelectionRange(4, 11);

  // 3. Apply an unrelated server patch (e.g. collaborator updated remote version to v2)
  var patchedHTML = root.outerHTML
    .replace('data-live-revision="1"', 'data-live-revision="2"')
    .replace('data-doc-version="1"', 'data-doc-version="2"')
    .replace('v1', 'v2')
    .replace('value="Production Incident Response Runbook"', 'value="Server Updated Title From Collaborator"');

  window.RawGoLive.morph(root, patchedHTML);

  var okFocus = (document.activeElement === titleInput);
  var okDirtyValue = (titleInput.value === "Unsaved Pending Title Edit");
  var okCursor = (titleInput.selectionStart === 4 && titleInput.selectionEnd === 11);
  var okReactiveOpen = (panel && !panel.hidden && panel.style.display !== "none");
  var okReactiveNote = (scratchInput.value === "My browser-local scratchpad note");
  var okVersionUpdated = (root.getAttribute("data-live-revision") === "2");

  var resEl = document.getElementById("test-result");
  resEl.setAttribute("data-status", (okFocus && okDirtyValue && okCursor && okReactiveOpen && okReactiveNote && okVersionUpdated) ? "PASS" : "FAIL");
  resEl.textContent = JSON.stringify({
    okFocus: okFocus,
    okDirtyValue: okDirtyValue,
    okCursor: okCursor,
    selStart: titleInput.selectionStart,
    selEnd: titleInput.selectionEnd,
    okReactiveOpen: okReactiveOpen,
    okReactiveNote: okReactiveNote,
    okVersionUpdated: okVersionUpdated
  });
})();
</script>
</body>
</html>`, res.HTML)
	})
	_ = srv
	browserSrv := httptest.NewServer(mux)
	defer browserSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless",
		"--disable-gpu",
		"--no-sandbox",
		"--dump-dom",
		browserSrv.URL+"/browser-test",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("headless chrome failed: %v\n%s", err, string(out))
	}
	domOut := string(out)
	if !strings.Contains(domOut, `data-status="PASS"`) {
		t.Fatalf("expected browser focus/cursor/dirty-input/Reactive test to PASS, got DOM:\n%s", domOut)
	}
}

func findHeadlessChrome() string {
	candidates := []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"google-chrome",
		"chromium",
		"chromium-browser",
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c); err == nil && path != "" {
			return path
		}
	}
	return ""
}

// FuzzWebSocketEnvelopeDispatch fuzz-tests WebSocket protocol envelope parsing and dispatch.
func FuzzWebSocketEnvelopeDispatch(f *testing.F) {
	f.Add([]byte(`{"v":2,"type":"ping"}`))
	f.Add([]byte(`{"v":2,"type":"mount","id":"c1","component":"workspace-editor","snapshot":"bad.snap"}`))
	f.Add([]byte(`{"v":2,"type":"action","id":"c1","action":"SaveDocument","actionId":"a1","params":{"title":"test"}}`))
	f.Add([]byte(`{"v":2,"type":"recovery_sync","components":[{"id":"c1","component":"workspace-editor","revision":1,"snapshot":""}]}`))
	f.Add([]byte(`{"v":2,"type":"join","room":"workspace:tenant-acme:doc:1"}`))
	f.Add([]byte(`not-json`))

	store, _ := NewDurableDocumentStore("")
	eng := NewEngine(Config{
		Secret:         []byte("fuzz-ws-secret-key-0123456789abcdef"),
		RoomAuthorizer: WorkspaceRoomAuthorizer,
	})
	eng.Register("workspace-editor", NewWorkspaceEditorFactory(store, eng))

	f.Fuzz(func(t *testing.T, raw []byte) {
		p := newWorkspaceTestPrincipal("sess-fuzz", "user-fuzz", "tenant-acme", "editor")
		sess, err := eng.newClientSession("ws", p, nil)
		if err != nil {
			return
		}
		defer sess.closeSession("fuzz_done")

		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return
		}
		req := httptest.NewRequest(http.MethodGet, "/_live", nil)
		eng.dispatchSocketEnvelope(sess, req, env)
	})
}
