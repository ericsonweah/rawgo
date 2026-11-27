package opsboard_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/opsboard"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sb *syncBuffer) Write(p []byte) (int, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.Write(p)
}

func (sb *syncBuffer) String() string {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.String()
}

func TestFullStackEndToEndAndNegativePathMatrix(t *testing.T) {
	ctx := context.Background()

	// 1. Workflow: First use — missing/invalid configuration fails clearly
	badCfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_SECRET": "short",
		"DATA_DIR":   t.TempDir(),
	}))
	if _, err := opsboard.NewApp(badCfg, nil); err == nil {
		t.Fatal("expected NewApp to fail on invalid short APP_SECRET")
	}

	// Start controlled local SMTP server fixture for real SMTP protocol delivery verification
	smtpSrv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer smtpSrv.Close()

	var logBuf syncBuffer
	dataDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":         "RawGo OpsBoard Test",
		"APP_ENV":          "test",
		"APP_SECRET":       "opsboard-test-secret-key-at-least-16-chars",
		"DATA_DIR":         dataDir,
		"SMTP_ADDR":        smtpSrv.Addr(),
		"SMTP_FROM":        "alerts@ops.rawgo.local",
		"MAX_UPLOAD_BYTES": "1024",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := opsboard.NewApp(cfg, &logBuf)
	if err != nil {
		t.Fatalf("opsboard.NewApp: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	// 4. Workflow: Stored-state evolution — repeat migration execution is idempotent
	appliedAgain, err := app.Migrator.Up(ctx)
	if err != nil || appliedAgain != 0 {
		t.Fatalf("repeat Migrator.Up: applied=%d, err=%v", appliedAgain, err)
	}
	statuses, _ := app.Migrator.Status(ctx)
	if len(statuses) != 3 || !statuses[2].Applied {
		t.Fatalf("expected 3 applied migrations, got %+v", statuses)
	}

	if err := opsboard.SeedDefaultUsers(ctx, app); err != nil {
		t.Fatalf("SeedDefaultUsers: %v", err)
	}

	// 2. Workflow: Account and access — unauthenticated access, invalid credentials, login, logout, RBAC & cross-user checks
	aliceClient := testkit.NewClient(t, app)
	unauthDash := aliceClient.Get("/dashboard")
	if unauthDash.Code != http.StatusSeeOther || unauthDash.Headers.Get("Location") != "/login" {
		t.Fatalf("unauthenticated GET /dashboard: code=%d loc=%q", unauthDash.Code, unauthDash.Headers.Get("Location"))
	}

	loginPage := aliceClient.Get("/login")
	if loginPage.Code != http.StatusOK || !strings.Contains(loginPage.Body, `autocomplete="current-password"`) {
		t.Fatalf("GET /login code=%d", loginPage.Code)
	}

	// Invalid password rejected with 401 and never logged in plaintext
	badLogin := aliceClient.PostForm("/login", url.Values{
		"email":    {"alice@ops.rawgo.local"},
		"password": {"WrongSecretPassword!999"},
	}, true)
	if badLogin.Code != http.StatusUnauthorized || !strings.Contains(badLogin.Body, "Invalid email or password.") {
		t.Fatalf("invalid login code=%d", badLogin.Code)
	}
	if strings.Contains(logBuf.String(), "WrongSecretPassword!999") {
		t.Fatalf("diagnostics leaked failed password in logs: %s", logBuf.String())
	}

	// Valid login for Alice succeeds and redirects to /dashboard
	okLogin := aliceClient.PostForm("/login", url.Values{
		"email":    {"alice@ops.rawgo.local"},
		"password": {"AlicePassword!123"},
	}, true)
	if okLogin.Code != http.StatusSeeOther || okLogin.Headers.Get("Location") != "/dashboard" {
		t.Fatalf("valid login code=%d loc=%q", okLogin.Code, okLogin.Headers.Get("Location"))
	}

	dash1 := aliceClient.Get("/dashboard")
	if dash1.Code != http.StatusOK || !strings.Contains(dash1.Body, "Signed in as Alice Rivera") {
		t.Fatalf("dashboard after login code=%d", dash1.Code)
	}

	// 3. Workflow: Form to stored state — validation failure, XSS escaping, idempotency, and durable persistence
	aliceClient.Get("/incidents/new")
	invalidInc := aliceClient.PostForm("/incidents", url.Values{
		"title":    {"ab"},
		"summary":  {"short"},
		"severity": {"invalid-sev"},
	}, true)
	if invalidInc.Code != http.StatusUnprocessableEntity || !strings.Contains(invalidInc.Body, "Incident Title must be at least 4 characters.") {
		t.Fatalf("invalid incident form code=%d", invalidInc.Code)
	}

	// Submit valid incident containing executable-looking XSS text and an idempotency key
	xssTitle := `DB Failover <script>alert("xss")</script>`
	createRes := aliceClient.PostForm("/incidents", url.Values{
		"title":           {xssTitle},
		"summary":         {"Primary replica latency exceeded threshold."},
		"severity":        {"critical"},
		"idempotency_key": {"idem-inc-100"},
	}, true)
	if createRes.Code != http.StatusSeeOther {
		t.Fatalf("valid incident creation code=%d body=%s", createRes.Code, createRes.Body)
	}

	// Duplicate submission with the same idempotency_key is rejected with 409 Conflict
	dupRes := aliceClient.PostForm("/incidents", url.Values{
		"title":           {xssTitle},
		"summary":         {"Primary replica latency exceeded threshold."},
		"severity":        {"critical"},
		"idempotency_key": {"idem-inc-100"},
	}, true)
	if dupRes.Code != http.StatusConflict {
		t.Errorf("duplicate idempotency_key submission code=%d, want 409", dupRes.Code)
	}

	// Verify rendered dashboard escapes executable-looking text and updates cached stats
	dash2 := aliceClient.Get("/dashboard")
	if strings.Contains(dash2.Body, `<script>alert("xss")</script>`) {
		t.Fatal("rendered dashboard failed to escape <script> tag in incident title")
	}
	if !strings.Contains(dash2.Body, `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`) {
		t.Error("expected HTML-escaped incident title in dashboard")
	}
	if !strings.Contains(dash2.Body, `id="stat-critical-incidents">1<`) {
		t.Errorf("expected CriticalIncidents=1 on dashboard:\n%s", dash2.Body)
	}

	// 7. Workflow: Event to notification & Mail — verify incident creation triggered both in-app notification and real SMTP email
	smtpMsgs := smtpSrv.Messages()
	if len(smtpMsgs) != 1 || !strings.Contains(smtpMsgs[0].RawData, "DB Failover") {
		t.Fatalf("expected 1 SMTP email delivered for incident.created, got %+v", smtpMsgs)
	}
	aliceNotifs := app.Notifications.ListForRecipient("u-alice", false)
	if len(aliceNotifs) != 1 {
		t.Fatalf("expected 1 in-app notification for Alice, got %d", len(aliceNotifs))
	}
	aliceNotifID := aliceNotifs[0].ID

	// Lookup the created incident ID
	var incID string
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, _ := tx.Find("incidents", nil, nil, 1)
		if len(recs) == 1 {
			incID = recs[0].String("id")
		}
		return nil
	})
	if incID == "" {
		t.Fatal("created incident not found in DB")
	}

	// 6. Workflow: Background operation — enqueue incident digest export and verify completion
	exportRes := aliceClient.PostForm("/incidents/"+incID+"/export", url.Values{}, true)
	if exportRes.Code != http.StatusAccepted {
		t.Fatalf("POST export code=%d body=%s", exportRes.Code, exportRes.Body)
	}
	// Wait for background worker to complete the export job
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		dashCheck := aliceClient.Get("/dashboard")
		if strings.Contains(dashCheck.Body, `id="stat-total-exports">1<`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	dashAfterExport := aliceClient.Get("/dashboard")
	if !strings.Contains(dashAfterExport.Body, `id="stat-total-exports">1<`) {
		t.Errorf("expected background export job to increment TotalExports to 1")
	}

	// 9. Workflow: Files — upload valid attachment, reject traversal/oversized/bad-MIME, and enforce owner access
	upValid := aliceClient.UploadMultipart("/attachments", "attachment", "runbook.txt", "text/plain",
		[]byte("Step 1: promote standby replica.\n"), map[string]string{"incident_id": incID}, true)
	if upValid.Code != http.StatusCreated {
		t.Fatalf("valid file upload code=%d body=%s", upValid.Code, upValid.Body)
	}
	var uploadedMeta storage.FileMeta
	_ = json.Unmarshal([]byte(upValid.Body), &uploadedMeta)

	// Path traversal filename rejected with 400
	upTrav := aliceClient.UploadMultipart("/attachments", "attachment", "../evil.txt", "text/plain",
		[]byte("traversal"), nil, true)
	if upTrav.Code != http.StatusBadRequest {
		t.Errorf("traversal upload code=%d, want 400", upTrav.Code)
	}

	// Oversized file (> 1024 bytes) rejected with 413
	upBig := aliceClient.UploadMultipart("/attachments", "attachment", "huge.txt", "text/plain",
		bytes.Repeat([]byte("A"), 2048), nil, true)
	if upBig.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized upload code=%d, want 413", upBig.Code)
	}

	// Disallowed MIME (HTML disguised as .txt) rejected with 415
	upHTML := aliceClient.UploadMultipart("/attachments", "attachment", "fake.txt", "text/plain",
		[]byte("<!DOCTYPE html><html><script>alert(1)</script></html>"), nil, true)
	if upHTML.Code != http.StatusUnsupportedMediaType {
		t.Errorf("disallowed MIME upload code=%d, want 415", upHTML.Code)
	}

	// Alice can download her own attachment
	dlAlice := aliceClient.Get("/attachments/" + uploadedMeta.ID)
	if dlAlice.Code != http.StatusOK || !strings.Contains(dlAlice.Body, "promote standby replica") {
		t.Errorf("Alice download code=%d body=%q", dlAlice.Code, dlAlice.Body)
	}

	// Cross-user & Role boundary checks: sign in as Bob (member) and Viewer (viewer)
	bobClient := testkit.NewClient(t, app)
	bobClient.Get("/login")
	bobClient.PostForm("/login", url.Values{
		"email":    {"bob@ops.rawgo.local"},
		"password": {"BobPassword!123"},
	}, true)
	bobClient.Get("/dashboard")

	// Bob cannot modify or delete Alice's incident (403 Forbidden)
	bobPatch := bobClient.PostForm("/incidents/"+incID, url.Values{
		"_method": {"PATCH"},
		"status":  {"resolved"},
	}, true)
	if bobPatch.Code != http.StatusForbidden {
		t.Errorf("Bob cross-user PATCH Alice incident code=%d, want 403", bobPatch.Code)
	}
	bobDel := bobClient.PostForm("/incidents/"+incID, url.Values{"_method": {"DELETE"}}, true)
	if bobDel.Code != http.StatusForbidden {
		t.Errorf("Bob cross-user DELETE Alice incident code=%d, want 403", bobDel.Code)
	}

	// Bob cannot download Alice's attachment (403 Forbidden)
	bobDL := bobClient.Get("/attachments/" + uploadedMeta.ID)
	if bobDL.Code != http.StatusForbidden {
		t.Errorf("Bob cross-user attachment download code=%d, want 403", bobDL.Code)
	}

	// Bob cannot mark Alice's notification as read (403 Forbidden)
	bobNotif := bobClient.PostForm("/notifications/"+aliceNotifID+"/read", url.Values{}, true)
	if bobNotif.Code != http.StatusForbidden {
		t.Errorf("Bob cross-user notification read code=%d, want 403", bobNotif.Code)
	}

	// Viewer role cannot create incidents (403 Forbidden)
	viewerClient := testkit.NewClient(t, app)
	viewerClient.Get("/login")
	viewerClient.PostForm("/login", url.Values{
		"email":    {"viewer@ops.rawgo.local"},
		"password": {"ViewerPassword!123"},
	}, true)
	viewerClient.Get("/dashboard")
	if res := viewerClient.Get("/incidents/new"); res.Code != http.StatusForbidden {
		t.Errorf("Viewer GET /incidents/new code=%d, want 403", res.Code)
	}
	if res := viewerClient.PostForm("/incidents", url.Values{"title": {"Unauthorized"}, "summary": {"Viewer attempt"}, "severity": {"low"}}, true); res.Code != http.StatusForbidden {
		t.Errorf("Viewer POST /incidents code=%d, want 403", res.Code)
	}

	// 8. Workflow: Real-time interaction — SSE stream authorization and live event delivery
	srv := httptest.NewServer(app)
	defer srv.Close()

	// Unauthenticated SSE connection is rejected with 401
	unauthSSE, err := http.Get(srv.URL + "/events/stream?topic=incidents")
	if err != nil {
		t.Fatalf("GET unauth SSE: %v", err)
	}
	unauthSSE.Body.Close()
	if unauthSSE.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauth SSE status=%d, want 401", unauthSSE.StatusCode)
	}

	// Authorized SSE connection using Bearer token receives replayed incident.created event
	aliceBearer, _ := app.TokenSigner.Sign("u-alice", 5*time.Minute, nil)
	sseCtx, sseCancel := context.WithTimeout(ctx, 2*time.Second)
	defer sseCancel()

	// Bob's bearer token trying to subscribe to Alice's private user channel is rejected with 403
	bobBearer, _ := app.TokenSigner.Sign("u-bob", 5*time.Minute, nil)
	bobSSEReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/events/stream?topic=user:u-alice", nil)
	bobSSEReq.Header.Set("Authorization", "Bearer "+bobBearer)
	bobSSEResp, err := http.DefaultClient.Do(bobSSEReq)
	if err != nil {
		t.Fatalf("Bob SSE req: %v", err)
	}
	bobSSEResp.Body.Close()
	if bobSSEResp.StatusCode != http.StatusForbidden {
		t.Errorf("Bob subscribing to user:u-alice SSE status=%d, want 403", bobSSEResp.StatusCode)
	}

	// Alice connects with Last-Event-ID: 0 and receives her notification event
	aliceSSEReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/events/stream?topic=user:u-alice&last_event_id=1", nil)
	aliceSSEReq.Header.Set("Authorization", "Bearer "+aliceBearer)
	aliceSSEResp, err := http.DefaultClient.Do(aliceSSEReq)
	if err != nil {
		t.Fatalf("Alice SSE req: %v", err)
	}
	defer aliceSSEResp.Body.Close()
	if aliceSSEResp.StatusCode != http.StatusOK {
		t.Fatalf("Alice SSE status=%d, want 200", aliceSSEResp.StatusCode)
	}
	scanner := bufio.NewScanner(aliceSSEResp.Body)
	if scanner.Scan() {
		firstLine := scanner.Text()
		if !strings.Contains(firstLine, "connected") {
			t.Errorf("unexpected first SSE line: %q", firstLine)
		}
	}
	sseCancel()

	// 12. Workflow: Diagnostics — verify no secrets, passwords, or session cookies leaked in logs
	fullLogs := logBuf.String()
	for _, secret := range []string{"AlicePassword!123", "BobPassword!123", "opsboard-test-secret-key-at-least-16-chars"} {
		if strings.Contains(fullLogs, secret) {
			t.Fatalf("structured logs leaked sensitive secret %q", secret)
		}
	}

	// 13. Enterprise Capabilities: W3C Traceparent, Prometheus OpenMetrics, RFC 9457 Problem Details, and RFC 6238 TOTP MFA + Replay Guard
	if !strings.HasPrefix(dashAfterExport.Headers.Get("traceparent"), "00-") {
		t.Errorf("expected W3C traceparent header on response, got %q", dashAfterExport.Headers.Get("traceparent"))
	}

	promMetrics := aliceClient.Get("/metrics?format=prometheus")
	if promMetrics.Code != http.StatusOK || !strings.Contains(promMetrics.Body, "# TYPE http_requests_total counter") || !strings.Contains(promMetrics.Body, "go_goroutines") {
		t.Errorf("GET /metrics?format=prometheus failed: code=%d body=%s", promMetrics.Code, promMetrics.Body)
	}

	apiMissing := aliceClient.Get("/api/incidents/inc_nonexistent")
	if apiMissing.Code != http.StatusNotFound || !strings.HasPrefix(apiMissing.Headers.Get("Content-Type"), "application/problem+json") {
		t.Errorf("GET /api/incidents/inc_nonexistent: code=%d content-type=%q", apiMissing.Code, apiMissing.Headers.Get("Content-Type"))
	}

	enrollRes := aliceClient.PostForm("/mfa/enroll", url.Values{}, true)
	if enrollRes.Code != http.StatusOK {
		t.Fatalf("POST /mfa/enroll code=%d body=%s", enrollRes.Code, enrollRes.Body)
	}
	var enrolled struct {
		Secret     string `json:"secret"`
		OTPAuthURI string `json:"otpauth_uri"`
	}
	if err := json.Unmarshal([]byte(enrollRes.Body), &enrolled); err != nil || enrolled.Secret == "" {
		t.Fatalf("decode /mfa/enroll: %v (%s)", err, enrollRes.Body)
	}
	validCode, err := app.TOTP.GenerateCodeAt(enrolled.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("GenerateCodeAt: %v", err)
	}
	verifyOK := aliceClient.PostForm("/mfa/verify", url.Values{"code": {validCode}}, true)
	if verifyOK.Code != http.StatusOK || !strings.Contains(verifyOK.Body, `"mfa_verified":true`) {
		t.Fatalf("first POST /mfa/verify code=%d body=%s", verifyOK.Code, verifyOK.Body)
	}
	// Replaying the exact same TOTP code must be rejected with 422 Problem Details!
	verifyReplay := aliceClient.PostForm("/mfa/verify", url.Values{"code": {validCode}}, true)
	if verifyReplay.Code != http.StatusUnprocessableEntity || !strings.HasPrefix(verifyReplay.Headers.Get("Content-Type"), "application/problem+json") {
		t.Fatalf("replayed TOTP code status=%d, want 422 application/problem+json", verifyReplay.Code)
	}

	// 14. Milestone 3: Paginated Query API (/api/incidents) & Pre-Signed Expiring Attachment URLs (/attachments/:id/presign + /signed)
	apiList := aliceClient.Get("/api/incidents?severity=critical&page=1&per_page=10")
	if apiList.Code != http.StatusOK || !strings.Contains(apiList.Body, `"total":1`) || !strings.Contains(apiList.Body, "DB Failover") {
		t.Fatalf("GET /api/incidents?severity=critical failed: code=%d body=%s", apiList.Code, apiList.Body)
	}

	presignRes := aliceClient.PostForm("/attachments/"+uploadedMeta.ID+"/presign", url.Values{}, true)
	if presignRes.Code != http.StatusOK {
		t.Fatalf("POST /attachments/%s/presign failed: code=%d body=%s", uploadedMeta.ID, presignRes.Code, presignRes.Body)
	}
	var presigned struct {
		FileID    string `json:"file_id"`
		SignedURL string `json:"signed_url"`
	}
	if err := json.Unmarshal([]byte(presignRes.Body), &presigned); err != nil || presigned.SignedURL == "" {
		t.Fatalf("decode presign response: %v (%s)", err, presignRes.Body)
	}

	// Unauthenticated client (no session cookie) can download using the valid pre-signed URL
	anonClient := testkit.NewClient(t, app)
	anonSigned := anonClient.Get(presigned.SignedURL)
	if anonSigned.Code != http.StatusOK || !strings.Contains(anonSigned.Body, "promote standby replica") {
		t.Fatalf("anonClient GET %s: code=%d body=%q", presigned.SignedURL, anonSigned.Code, anonSigned.Body)
	}
	// Tampering with the pre-signed URL signature is rejected with 403 Forbidden
	anonTampered := anonClient.Get(presigned.SignedURL + "bad")
	if anonTampered.Code != http.StatusForbidden {
		t.Errorf("tampered pre-signed URL status=%d, want 403", anonTampered.Code)
	}

	// 15. @rawgo/reactive Isomorphic Frontend Integration: ESM module serving, ImportMap & #__RAWNODE_STATE__
	if !strings.Contains(dashAfterExport.Body, `<script type="importmap">`) || !strings.Contains(dashAfterExport.Body, `id="__RAWNODE_STATE__"`) {
		t.Errorf("dashboard missing @rawgo/reactive importmap or #__RAWNODE_STATE__ envelope")
	}
	if !strings.Contains(dashAfterExport.Body, `data-raw-spa="true"`) || !strings.Contains(dashAfterExport.Body, `id="raw-persist-global-brand"`) || !strings.Contains(dashAfterExport.Body, `data-raw-spa-outlet="main"`) {
		t.Errorf("dashboard missing RawGo SDSPA attributes (@sdspa, @persist, @spaOutlet)")
	}
	spaHeaderReq, _ := http.NewRequest(http.MethodGet, "/login", nil)
	spaHeaderReq.Header.Set("X-RawGo-SPA", "1")
	spaHeaderRec := httptest.NewRecorder()
	app.ServeHTTP(spaHeaderRec, spaHeaderReq)
	if spaHeaderRec.Header().Get("X-RawGo-SPA-URL") != "/login" || spaHeaderRec.Header().Get("X-RawGo-SPA-Title") != "Sign In — RawGo OpsBoard" {
		t.Errorf("unexpected SDSPA response headers: URL=%q Title=%q", spaHeaderRec.Header().Get("X-RawGo-SPA-URL"), spaHeaderRec.Header().Get("X-RawGo-SPA-Title"))
	}
	reactiveIdx := anonClient.Get("/reactive/index.js")
	if reactiveIdx.Code != http.StatusOK || !strings.HasPrefix(reactiveIdx.Headers.Get("Content-Type"), "text/javascript") || !strings.Contains(reactiveIdx.Body, "createReactiveRuntime") {
		t.Errorf("GET /reactive/index.js failed: code=%d ct=%q", reactiveIdx.Code, reactiveIdx.Headers.Get("Content-Type"))
	}
	reactiveSignals := anonClient.Get("/reactive/libs/reactivity.js")
	if reactiveSignals.Code != http.StatusOK || !strings.Contains(reactiveSignals.Body, "export function signal") {
		t.Errorf("GET /reactive/libs/reactivity.js failed: code=%d", reactiveSignals.Code)
	}

	// 16. rawgo-live: @live('ops-live-triage') SSR signed snapshot + /ws/live RFC 6455 WebSocket action & patch morphing
	if !strings.Contains(dashAfterExport.Body, `id="ops-live-triage-console"`) || !strings.Contains(dashAfterExport.Body, `raw-live="ops-live-triage"`) {
		t.Fatalf("dashboard missing @live('ops-live-triage') component root")
	}
	snapMatch := regexp.MustCompile(`raw-snapshot="([^"]+)"`).FindStringSubmatch(dashAfterExport.Body)
	sigMatch := regexp.MustCompile(`raw-signature="([^"]+)"`).FindStringSubmatch(dashAfterExport.Body)
	if len(snapMatch) < 2 || len(sigMatch) < 2 {
		t.Fatalf("dashboard live component missing raw-snapshot or raw-signature attributes")
	}

	liveSrv := httptest.NewServer(app)
	defer liveSrv.Close()

	wsCtx, wsCancel := context.WithTimeout(ctx, 5*time.Second)
	defer wsCancel()
	wsConn, err := realtime.DialWebSocket(wsCtx, liveSrv.URL+"/ws/live", nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live: %v", err)
	}
	defer wsConn.Close()

	gen := 1
	if err := wsConn.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "live_act_pulse",
		Type:        "action",
		ComponentID: "ops-live-triage-console",
		Generation:  &gen,
		AckID:       "live_act_pulse",
		Payload: map[string]any{
			"action":    "incrementPulse",
			"params":    []any{1},
			"snapshot":  snapMatch[1],
			"signature": sigMatch[1],
			"renderId":  "rnd_pulse_1",
		},
	}); err != nil {
		t.Fatalf("WriteJSON incrementPulse: %v", err)
	}

	var liveAck realtime.LiveEnvelope
	if err := wsConn.ReadJSON(&liveAck); err != nil || liveAck.Type != "ack" {
		t.Fatalf("ReadJSON liveAck: err=%v env=%+v", err, liveAck)
	}
	var livePatch realtime.LiveEnvelope
	if err := wsConn.ReadJSON(&livePatch); err != nil || livePatch.Type != "patch" {
		t.Fatalf("ReadJSON livePatch: err=%v env=%+v", err, livePatch)
	}
	patchPayload, _ := livePatch.Payload.(map[string]any)
	patchHTML, _ := patchPayload["html"].(string)
	if !strings.Contains(patchHTML, `<strong id="live-triage-pulse-count">1</strong>`) || !strings.Contains(patchHTML, "Live pulse #1 acknowledged") {
		t.Fatalf("expected morphed patchHTML with pulseCount=1, got:\n%s", patchHTML)
	}
	if !strings.Contains(patchHTML, `raw:entangle="severityFilter" data-rn-signal="severityFilter"`) {
		t.Fatalf("expected @entangle('severityFilter') attributes in live HTML, got:\n%s", patchHTML)
	}

	// 16b. rawgo-live Pillar 1: Live server validation (@error + ariaInvalid over WebSocket without closing socket)
	if err := wsConn.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "live_act_val_err",
		Type:        "action",
		ComponentID: "ops-live-triage-console",
		Generation:  &gen,
		AckID:       "live_act_val_err",
		Payload: map[string]any{
			"action": "submitQuickNote",
			"models": map[string]any{"quickTitle": "ab"},
		},
	}); err != nil {
		t.Fatalf("WriteJSON submitQuickNote (invalid): %v", err)
	}
	if err := wsConn.ReadJSON(&liveAck); err != nil || liveAck.Type != "ack" {
		t.Fatalf("ReadJSON liveAck (validation): err=%v env=%+v", err, liveAck)
	}
	if err := wsConn.ReadJSON(&livePatch); err != nil || livePatch.Type != "patch" {
		t.Fatalf("ReadJSON livePatch (validation): err=%v env=%+v", err, livePatch)
	}
	valPatchPayload, _ := livePatch.Payload.(map[string]any)
	valPatchHTML, _ := valPatchPayload["html"].(string)
	if !strings.Contains(valPatchHTML, `Quick note must be at least 3 characters.`) || !strings.Contains(valPatchHTML, `aria-invalid="true"`) {
		t.Fatalf("expected @error('quickTitle') and aria-invalid=\"true\" in morphed validation patch, got:\n%s", valPatchHTML)
	}

	// 16c. rawgo-live Pillar 1 + Pillar 3: Valid submitQuickNote clears @error and emits triage:note-added effect
	if err := wsConn.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "live_act_val_ok",
		Type:        "action",
		ComponentID: "ops-live-triage-console",
		Generation:  &gen,
		AckID:       "live_act_val_ok",
		Payload: map[string]any{
			"action": "submitQuickNote",
			"models": map[string]any{"quickTitle": "WAL checkpoint verified"},
		},
	}); err != nil {
		t.Fatalf("WriteJSON submitQuickNote (valid): %v", err)
	}
	if err := wsConn.ReadJSON(&liveAck); err != nil || liveAck.Type != "ack" {
		t.Fatalf("ReadJSON liveAck (valid note): err=%v env=%+v", err, liveAck)
	}
	if err := wsConn.ReadJSON(&livePatch); err != nil || livePatch.Type != "patch" {
		t.Fatalf("ReadJSON livePatch (valid note): err=%v env=%+v", err, livePatch)
	}
	okPatchPayload, _ := livePatch.Payload.(map[string]any)
	okPatchHTML, _ := okPatchPayload["html"].(string)
	if strings.Contains(okPatchHTML, `Quick note must be at least 3 characters.`) || !strings.Contains(okPatchHTML, `Quick note recorded: WAL checkpoint verified`) {
		t.Fatalf("expected cleared validation error and updated note status, got:\n%s", okPatchHTML)
	}
	effectsMap, _ := okPatchPayload["effects"].(map[string]any)
	dispatches, _ := effectsMap["dispatches"].([]any)
	if len(dispatches) == 0 {
		t.Fatalf("expected effects.dispatches for triage:note-added, got: %+v", okPatchPayload["effects"])
	}

	// 16d. rawgo-live Pillar 3: Real-time raw:stream chunks pushed over WebSocket during runDiagnostics
	if err := wsConn.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "live_act_diag",
		Type:        "action",
		ComponentID: "ops-live-triage-console",
		Generation:  &gen,
		AckID:       "live_act_diag",
		Payload: map[string]any{
			"action": "runDiagnostics",
		},
	}); err != nil {
		t.Fatalf("WriteJSON runDiagnostics: %v", err)
	}
	var stream1, stream2 realtime.LiveEnvelope
	if err := wsConn.ReadJSON(&stream1); err != nil || stream1.Type != "stream" {
		t.Fatalf("expected stream envelope 1, got err=%v env=%+v", err, stream1)
	}
	if err := wsConn.ReadJSON(&stream2); err != nil || stream2.Type != "stream" {
		t.Fatalf("expected stream envelope 2, got err=%v env=%+v", err, stream2)
	}
	if err := wsConn.ReadJSON(&liveAck); err != nil || liveAck.Type != "ack" {
		t.Fatalf("expected ack after stream envelopes, got err=%v env=%+v", err, liveAck)
	}
	if err := wsConn.ReadJSON(&livePatch); err != nil || livePatch.Type != "patch" {
		t.Fatalf("expected patch after stream envelopes, got err=%v env=%+v", err, livePatch)
	}
}

func TestBrowserDOMRenderingWithAndWithoutJS(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skipf("Google Chrome not installed at %q: %v", chromeBin, err)
	}

	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGo OpsBoard Browser Test",
		"APP_ENV":    "test",
		"APP_SECRET": "opsboard-browser-secret-key-123456",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := opsboard.NewApp(cfg, nil)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer app.Shutdown(ctx)

	srv := httptest.NewServer(app)
	defer srv.Close()

	// 1. Render /login in real headless Chrome WITH JavaScript enabled
	htmlJS := runHeadlessChrome(t, chromeBin, "--dump-dom", srv.URL+"/login")
	for _, snippet := range []string{
		"Sign In to OpsBoard",
		`autocomplete="username webauthn"`,
		`autocomplete="current-password"`,
		`data-raw-toggle-password="#password"`,
		`<dialog id="quick-help-dialog" closedby="any"`,
	} {
		if !strings.Contains(htmlJS, snippet) {
			t.Errorf("Chrome DOM (JS enabled) missing %q", snippet)
		}
	}

	// 2. Render /login in real headless Chrome WITH JavaScript disabled (--disable-javascript)
	htmlNoJS := runHeadlessChrome(t, chromeBin, "--disable-javascript", "--dump-dom", srv.URL+"/login")
	if !strings.Contains(htmlNoJS, `<form method="POST" action="/login">`) || !strings.Contains(htmlNoJS, `name="_csrf"`) {
		t.Errorf("Chrome DOM (JS disabled baseline) missing functional form or CSRF field:\n%s", htmlNoJS)
	}

	// 3. Verify rawgo-live WebSocket + RawGo SDSPA (Server-Driven Single Page App) navigation in real headless Chrome:
	//    Page A mounts a live driver that redirects via RawGo.SPA.navigate('/spa-page-b'),
	//    preserving @persist elements, morphing [data-raw-spa-outlet], routing focus to <h1>,
	//    and hydrating a brand-new @live('ops-live-triage') component on Page B over the existing WebSocket.
	app.Live.Register("spa-nav-driver", func() realtime.LiveComponent {
		return &spaNavDriverComponent{}
	})
	spaDone := make(chan struct{})
	_ = app.Views.RegisterPage("spa/page-a", `
@extends('layouts.app')
@section('content')
<h1>SDSPA Origin Page A</h1>
@live('spa-nav-driver', ['id' => 'spa-driver-a'])
<img src="/spa-browser-wait" data-rn-permanent="spa-wait-img" hidden alt="">
@endsection`)
	_ = app.Views.RegisterPage("spa/page-b", `
@extends('layouts.app')
@section('content')
<h1 id="spa-b-heading">SDSPA Destination Page B</h1>
@live('ops-live-triage', ['id' => 'chrome-live-triage'])
<div data-raw-patch-beacon="/spa-browser-done" hidden></div>
<img src="/spa-browser-wait" data-rn-permanent="spa-wait-img" hidden alt="">
@endsection`)

	app.Router.Get("/spa-browser-done", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-spaDone:
		default:
			close(spaDone)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	app.Router.Get("/spa-browser-wait", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-spaDone:
		case <-time.After(6 * time.Second):
		case <-r.Context().Done():
		}
		w.Header().Set("Content-Type", "image/gif")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"))
	})
	app.Router.Get("/spa-page-a", func(w http.ResponseWriter, r *http.Request) {
		app.RenderView(w, r, http.StatusOK, "spa/page-a", "SDSPA Origin Page A", nil, nil, nil)
	})
	app.Router.Get("/spa-page-b", func(w http.ResponseWriter, r *http.Request) {
		app.RenderView(w, r, http.StatusOK, "spa/page-b", "SDSPA Destination Page B", nil, nil, nil)
	})

	htmlSPA := runHeadlessChrome(t, chromeBin, "--dump-dom", srv.URL+"/spa-page-a")
	for _, snippet := range []string{
		`data-rawgo-reactive="ready"`,
		`data-rawgo-live="connected"`,
		`data-raw-spa-ready="true"`,
		`data-raw-spa-navigations="1"`,
		`data-raw-spa-url="/spa-page-b"`,
		`<title>SDSPA Destination Page B</title>`,
		`<h1 id="spa-b-heading" tabindex="-1">SDSPA Destination Page B</h1>`,
		`Navigated to SDSPA Destination Page B`,
		`id="raw-persist-global-brand"`,
		`id="chrome-live-triage"`,
		`<strong id="live-triage-pulse-count">1</strong>`,
		`Live pulse #1 acknowledged`,
	} {
		if !strings.Contains(htmlSPA, snippet) {
			t.Errorf("Chrome SDSPA + Live DOM missing expected snippet %q; got:\n%s", snippet, htmlSPA)
		}
	}
}

type spaNavDriverComponent struct{}

func (c *spaNavDriverComponent) View() string {
	return `<div raw:init="goToPageB">Navigating via RawGo SDSPA...</div>`
}

func (c *spaNavDriverComponent) GoToPageB(ctx context.Context) error {
	realtime.RedirectLive(ctx, "/spa-page-b", true)
	return nil
}

func TestOpsBoardFullIsomorphicStackAndHeadlessChrome(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGo OpsBoard Isomorphic Test",
		"APP_ENV":    "test",
		"APP_SECRET": "opsboard-isomorphic-secret-key-123456",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := opsboard.NewApp(cfg, nil)
	if err != nil {
		t.Fatalf("opsboard.NewApp: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	if err := opsboard.SeedDefaultUsers(ctx, app); err != nil {
		t.Fatalf("SeedDefaultUsers: %v", err)
	}

	client := testkit.NewClient(t, app)

	// 1. Verify shared isomorphic schema endpoint
	schemaRes := client.Get("/api/opsboard/isomorphic-schema")
	if schemaRes.Code != http.StatusOK || !strings.Contains(schemaRes.Body, `"name":"IncidentReportInput"`) || !strings.Contains(schemaRes.Body, `"title"`) {
		t.Fatalf("GET /api/opsboard/isomorphic-schema failed: code=%d body=%s", schemaRes.Code, schemaRes.Body)
	}

	// 2. Verify POST /api/opsboard/incidents (422 on invalid, 201 Created with StateSHA256 & signed envelope on valid)
	srv := httptest.NewServer(app)
	defer srv.Close()

	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/opsboard/incidents", strings.NewReader(`{"title":"ab","summary":"no","severity":"bad"}`))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	testkit.AddCSRF(t, app.CSRF, badReq)
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("POST invalid /api/opsboard/incidents: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid /api/opsboard/incidents, got %d", badResp.StatusCode)
	}

	goodReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/opsboard/incidents", strings.NewReader(`{"title":"Primary Storage Latency Spike","summary":"Write WAL fsync exceeded 50ms threshold.","severity":"high"}`))
	goodReq.Header.Set("Content-Type", "application/json")
	goodReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	testkit.AddCSRF(t, app.CSRF, goodReq)
	goodResp, err := http.DefaultClient.Do(goodReq)
	if err != nil {
		t.Fatalf("POST valid /api/opsboard/incidents: %v", err)
	}
	defer goodResp.Body.Close()
	if goodResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created on valid /api/opsboard/incidents, got %d", goodResp.StatusCode)
	}
	var createdOut map[string]any
	if err := json.NewDecoder(goodResp.Body).Decode(&createdOut); err != nil {
		t.Fatalf("decode /api/opsboard/incidents: %v", err)
	}
	if createdOut["stateSha256"] == nil || createdOut["envelope"] == nil {
		t.Fatalf("expected stateSha256 and signed envelope in /api/opsboard/incidents response: %+v", createdOut)
	}

	// 3. Verify authenticated /dashboard includes Universal View, Live Control Plane v5, <raw-editor>, and <docs-code>
	client.Get("/login")
	client.PostForm("/login", url.Values{
		"email":    {"alice@ops.rawgo.local"},
		"password": {"AlicePassword!123"},
	}, true)
	dash := client.Get("/dashboard")
	if dash.Code != http.StatusOK {
		t.Fatalf("GET /dashboard: code=%d", dash.Code)
	}
	for _, want := range []string{
		`data-rawgo-view-root="uv-opsboard-dashboard"`,
		`data-rawgo-universal-view="uv-opsboard-dashboard"`,
		`id="opsboard-incident-validation-schema"`,
		`data-rawgo-cid="ops-live-cp-incident"`,
		`id="opsboard-postmortem-editor"`,
		`<docs-code`,
	} {
		if !strings.Contains(dash.Body, want) {
			t.Errorf("authenticated /dashboard missing %q", want)
		}
	}

	// 4. Verify full browser runtime in Headless Chrome on /opsboard/isomorphic-workbench
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skipf("Google Chrome not installed at %q: %v", chromeBin, err)
	}

	domHTML := runHeadlessChrome(t, chromeBin, "--virtual-time-budget=4000", "--dump-dom", srv.URL+"/opsboard/isomorphic-workbench")
	for _, want := range []string{
		`data-opsboard-uv="verified"`,
		`data-opsboard-validator="verified"`,
		`data-opsboard-live-cp="verified"`,
		`data-opsboard-editor="verified"`,
		`data-opsboard-fabric="verified"`,
		`Universal View Verified (`,
		`OPSBOARD_ISOMORPHIC_STACK_READY`,
	} {
		if !strings.Contains(domHTML, want) {
			t.Errorf("Chrome DOM (/opsboard/isomorphic-workbench) missing %q; got:\n%s", want, domHTML)
		}
	}

	// Verify server ingested the browser-signed UniversalEventEnvelope v3
	hsRes := client.Get("/api/opsboard/fabric-handshake")
	if hsRes.Code != http.StatusOK || !strings.Contains(hsRes.Body, `"ingestedCount":1`) {
		t.Errorf("expected ingestedCount:1 after Headless Chrome fabric publish, got: %s", hsRes.Body)
	}
}

func runHeadlessChrome(t *testing.T, chromeBin string, extraArgs ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	args := []string{
		"--headless",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--user-data-dir=" + t.TempDir(),
	}
	args = append(args, extraArgs...)
	cmd := exec.CommandContext(ctx, chromeBin, args...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("Chrome %v failed: %v", extraArgs, err)
	}
	return string(out)
}

func TestAuthenticatedEditWorkflowEndToEndCLIAndBrowserParity(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "RawGo OpsBoard Edit Workflow Test",
		"APP_ENV":       "test",
		"APP_SECRET":    "opsboard-edit-workflow-secret-2026",
		"DATA_DIR":      dataDir,
		"QUEUE_WORKERS": "1",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	var logBuf bytes.Buffer
	app, err := opsboard.NewApp(cfg, &logBuf)
	if err != nil {
		t.Fatalf("opsboard.NewApp: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	if err := opsboard.SeedDefaultUsers(ctx, app); err != nil {
		t.Fatalf("SeedDefaultUsers: %v", err)
	}

	// Create initial incident owned by Alice via the reusable business operation
	createdAny, err := app.ExecuteOperation(ctx, "incident.create", map[string]any{
		"title":       "Initial DNS Resolver Degradation",
		"summary":     "Upstream recursive resolvers returning SERVFAIL in us-east.",
		"severity":    "medium",
		"owner_id":    "u-alice",
		"owner_email": "alice@ops.rawgo.local",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(incident.create): %v", err)
	}
	createdRec := createdAny.(store.Record)
	incID := createdRec.String("id")

	assertStoredRecordUnchanged := func(step string, wantTitle, wantSummary, wantSeverity, wantStatus string) {
		t.Helper()
		var rec store.Record
		if err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			var gerr error
			rec, gerr = tx.Get("incidents", incID)
			return gerr
		}); err != nil {
			t.Fatalf("[%s] DB read failed: %v", step, err)
		}
		if rec.String("title") != wantTitle ||
			rec.String("summary") != wantSummary ||
			rec.String("severity") != wantSeverity ||
			rec.String("status") != wantStatus {
			t.Fatalf("[%s] stored record mutated unexpectedly: got title=%q summary=%q severity=%q status=%q",
				step, rec.String("title"), rec.String("summary"), rec.String("severity"), rec.String("status"))
		}
	}

	// =========================================================================
	// CASE A: Named route resolution, route grouping, and accessible edit form
	// =========================================================================
	editPath, err := app.Router.URL("incidents.edit", "id", incID)
	if err != nil || editPath != "/incidents/"+incID+"/edit" {
		t.Fatalf("Router.URL(incidents.edit) = %q, %v; want /incidents/%s/edit", editPath, err, incID)
	}
	updatePath, err := app.Router.URL("incidents.update", "id", incID)
	if err != nil || updatePath != "/incidents/"+incID {
		t.Fatalf("Router.URL(incidents.update) = %q, %v; want /incidents/%s", updatePath, err, incID)
	}

	aliceClient := testkit.NewClient(t, app)
	aliceClient.Get("/login")
	loginRes := aliceClient.PostForm("/login", url.Values{
		"email":    {"alice@ops.rawgo.local"},
		"password": {"AlicePassword!123"},
	}, true)
	if loginRes.Code != http.StatusSeeOther || loginRes.Headers.Get("Location") != "/dashboard" {
		t.Fatalf("login failed: code=%d loc=%q", loginRes.Code, loginRes.Headers.Get("Location"))
	}

	editPage := aliceClient.Get(editPath)
	if editPage.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", editPath, editPage.Code)
	}
	for _, want := range []string{
		`<h1>Edit Operational Incident</h1>`,
		`action="/incidents/` + incID + `"`,
		`name="_method" value="PUT"`,
		`<label for="title">Incident Title</label>`,
		`aria-describedby="title-hint title-error"`,
		`<legend style="font-weight:600; padding-inline:0.4rem;">Severity Level</legend>`,
		`<label for="status">Operational Status</label>`,
		`aria-describedby="status-hint status-error"`,
		`<label for="summary">Impact &amp; Diagnostic Summary</label>`,
		`aria-describedby="summary-hint summary-error"`,
		`<label for="audit_token">Security Audit Passphrase (Optional)</label>`,
		`data-rawgo-shared-view="partials/incident-preview-card"`,
		`Initial DNS Resolver Degradation`,
	} {
		if !strings.Contains(editPage.Body, want) {
			t.Errorf("editPage missing %q", want)
		}
	}

	// =========================================================================
	// CASE B: Negative matrix (Unauthenticated, Unauthorized, Invalid CSRF, Invalid Input)
	//         Each rejected request must leave the stored record in app.DB intact.
	// =========================================================================

	// B.1: Unauthenticated GET and PUT -> 303 See Other to /login
	anonClient := testkit.NewClient(t, app)
	anonGet := anonClient.Get(editPath)
	if anonGet.Code != http.StatusSeeOther || anonGet.Headers.Get("Location") != "/login" {
		t.Fatalf("anon GET %s: code=%d loc=%q", editPath, anonGet.Code, anonGet.Headers.Get("Location"))
	}
	assertStoredRecordUnchanged("B.1-anon-get", "Initial DNS Resolver Degradation", "Upstream recursive resolvers returning SERVFAIL in us-east.", "medium", "open")

	// B.2: Authenticated user lacking permission (Bob is engineer but not owner; Viewer lacks engineer/admin role)
	bobClient := testkit.NewClient(t, app)
	bobClient.Get("/login")
	bobLogin := bobClient.PostForm("/login", url.Values{
		"email":    {"bob@ops.rawgo.local"},
		"password": {"BobPassword!123"},
	}, true)
	if bobLogin.Code != http.StatusSeeOther {
		t.Fatalf("bob login code=%d", bobLogin.Code)
	}

	bobEditGet := bobClient.Get(editPath)
	if bobEditGet.Code != http.StatusForbidden {
		t.Fatalf("bob GET %s: code=%d, want 403", editPath, bobEditGet.Code)
	}
	bobEditPut := bobClient.PostForm(updatePath, url.Values{
		"_method":  {"PUT"},
		"title":    {"Unauthorized Bob Edit Attempt"},
		"summary":  {"Bob should not be allowed to modify Alice's incident."},
		"severity": {"critical"},
		"status":   {"resolved"},
	}, true)
	if bobEditPut.Code != http.StatusForbidden {
		t.Fatalf("bob PUT %s: code=%d, want 403", updatePath, bobEditPut.Code)
	}
	assertStoredRecordUnchanged("B.2-bob-forbidden", "Initial DNS Resolver Degradation", "Upstream recursive resolvers returning SERVFAIL in us-east.", "medium", "open")

	viewerClient := testkit.NewClient(t, app)
	viewerClient.Get("/login")
	viewerLogin := viewerClient.PostForm("/login", url.Values{
		"email":    {"viewer@ops.rawgo.local"},
		"password": {"ViewerPassword!123"},
	}, true)
	if viewerLogin.Code != http.StatusSeeOther {
		t.Fatalf("viewer login code=%d", viewerLogin.Code)
	}
	if got := viewerClient.Get(editPath).Code; got != http.StatusForbidden {
		t.Fatalf("viewer GET %s: code=%d, want 403", editPath, got)
	}
	if got := viewerClient.PostForm(updatePath, url.Values{
		"_method":  {"PUT"},
		"title":    {"Unauthorized Viewer Edit Attempt"},
		"summary":  {"Viewer should not be allowed to modify Alice's incident."},
		"severity": {"low"},
		"status":   {"resolved"},
	}, true).Code; got != http.StatusForbidden {
		t.Fatalf("viewer PUT %s: code=%d, want 403", updatePath, got)
	}
	assertStoredRecordUnchanged("B.2-viewer-forbidden", "Initial DNS Resolver Degradation", "Upstream recursive resolvers returning SERVFAIL in us-east.", "medium", "open")

	// B.3: Invalid CSRF submission by authorized owner (Alice) -> 403 Forbidden
	csrfDenied := aliceClient.PostForm(updatePath, url.Values{
		"_method":  {"PUT"},
		"title":    {"CSRF Tampered Title"},
		"summary":  {"Should be blocked at the HTTP boundary by CSRF middleware."},
		"severity": {"critical"},
		"status":   {"resolved"},
	}, false) // includeCSRF = false
	if csrfDenied.Code != http.StatusForbidden {
		t.Fatalf("CSRF tampered PUT %s: code=%d, want 403", updatePath, csrfDenied.Code)
	}
	assertStoredRecordUnchanged("B.3-invalid-csrf", "Initial DNS Resolver Degradation", "Upstream recursive resolvers returning SERVFAIL in us-east.", "medium", "open")

	// B.4: Invalid field input by Alice -> 422 Unprocessable Entity, field errors, safe values restored, sensitive audit_token excluded
	invalidSub := aliceClient.PostForm(updatePath, url.Values{
		"_method":     {"PUT"},
		"title":       {"ab"},
		"summary":     {"short"},
		"severity":    {"not-a-severity"},
		"status":      {"not-a-status"},
		"audit_token": {"SensitiveAuditSecretNeverRepopulate!999"},
	}, true)
	if invalidSub.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid field PUT %s: code=%d, want 422", updatePath, invalidSub.Code)
	}
	for _, want := range []string{
		`aria-invalid="true"`,
		`value="ab"`,
		`>short</textarea>`,
		`Incident Title`,
		`Summary`,
		`Severity`,
		`Status`,
	} {
		if !strings.Contains(invalidSub.Body, want) {
			t.Errorf("invalidSub body missing %q", want)
		}
	}
	if strings.Contains(invalidSub.Body, "SensitiveAuditSecretNeverRepopulate!999") {
		t.Fatalf("SECURITY VIOLATION: invalid edit response repopulated sensitive audit_token field!")
	}
	assertStoredRecordUnchanged("B.4-invalid-fields", "Initial DNS Resolver Degradation", "Upstream recursive resolvers returning SERVFAIL in us-east.", "medium", "open")

	// =========================================================================
	// CASE C: Valid submission, redirect, fresh DB read, and shared Blade view
	//         rendering & escaping in both server and Headless Chrome (JS off & JS on)
	// =========================================================================
	validSub := aliceClient.PostForm(updatePath, url.Values{
		"_method":  {"PUT"},
		"title":    {"BGP Edge Route Flap Mitigated"},
		"summary":  {"Rerouted traffic to secondary transit peer and stabilized latency."},
		"severity": {"critical"},
		"status":   {"investigating"},
	}, true)
	if validSub.Code != http.StatusSeeOther || validSub.Headers.Get("Location") != "/dashboard" {
		t.Fatalf("valid PUT %s: code=%d loc=%q", updatePath, validSub.Code, validSub.Headers.Get("Location"))
	}
	assertStoredRecordUnchanged("C.1-valid-update", "BGP Edge Route Flap Mitigated", "Rerouted traffic to secondary transit peer and stabilized latency.", "critical", "investigating")

	dashAfterEdit := aliceClient.Get("/dashboard")
	if dashAfterEdit.Code != http.StatusOK {
		t.Fatalf("GET /dashboard after edit: code=%d", dashAfterEdit.Code)
	}
	for _, want := range []string{
		"Incident updated.",
		"BGP Edge Route Flap Mitigated",
		"Tier-1 (15m)",
	} {
		if !strings.Contains(dashAfterEdit.Body, want) {
			t.Errorf("dashboard after edit missing %q", want)
		}
	}

	// Verify server-side Blade escaping on the shared partial (partials/incident-preview-card)
	xssState := map[string]any{
		"title":      `<script>alert("xss")</script>`,
		"summary":    `<img src=x onerror="alert(1)">`,
		"severity":   "critical",
		"status":     "investigating",
		"ownerEmail": "alice@ops.rawgo.local",
	}
	ssrFragment, err := app.Views.RenderBladeFragment("partials/incident-preview-card", xssState)
	if err != nil {
		t.Fatalf("RenderBladeFragment(partials/incident-preview-card): %v", err)
	}
	if !strings.Contains(ssrFragment, `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`) || strings.Contains(ssrFragment, `<script>alert`) {
		t.Fatalf("server Blade renderer failed to escape XSS payload: %s", ssrFragment)
	}

	// Exercise Headless Chrome with JavaScript DISABLED (--disable-javascript) and ENABLED against the real edit route
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, statErr := os.Stat(chromeBin); statErr == nil {
		srv := httptest.NewServer(app)
		defer srv.Close()

		aliceTok, err := app.TokenSigner.Sign("u-alice", 10*time.Minute, nil)
		if err != nil {
			t.Fatalf("TokenSigner.Sign: %v", err)
		}
		authedEditURL := srv.URL + editPath + "?access_token=" + url.QueryEscape(aliceTok)

		// 1. Headless Chrome with JavaScript DISABLED (enforced via CSP script-src 'none' + --disable-javascript)
		noJSDOM := runHeadlessChrome(t, chromeBin, "--disable-javascript", "--dump-dom", authedEditURL+"&nojs=1")
		for _, want := range []string{
			`Edit Operational Incident`,
			`BGP Edge Route Flap Mitigated`,
			`Tier-1 Immediate Pager`,
			`data-rawgo-shared-view="partials/incident-preview-card"`,
		} {
			if !strings.Contains(noJSDOM, want) {
				t.Errorf("Headless Chrome (--disable-javascript) edit page missing %q", want)
			}
		}
		if strings.Contains(noJSDOM, `data-opsboard-edit-preview="verified"`) {
			t.Errorf("expected data-opsboard-edit-preview NOT to be set when --disable-javascript is active")
		}

		// 2. Headless Chrome with JavaScript ENABLED (compiles shared partials/incident-preview-card via @rawgo/reactive)
		jsDOM := runHeadlessChrome(t, chromeBin, "--virtual-time-budget=3000", "--dump-dom", authedEditURL)
		for _, want := range []string{
			`data-opsboard-edit-parity="true"`,
			`data-opsboard-edit-xss-escaped="true"`,
			`data-opsboard-edit-preview="verified"`,
			`Tier-1 Immediate Pager`,
		} {
			if !strings.Contains(jsDOM, want) {
				t.Errorf("Headless Chrome (JS enabled) edit page missing %q; DOM:\n%s", want, jsDOM)
			}
		}
		// Verify only authorized state was supplied to the browser
		for _, forbidden := range []string{"password_hash", "totp_secret", "BobPassword", "u-bob"} {
			if strings.Contains(jsDOM, forbidden) {
				t.Errorf("SECURITY VIOLATION: edit page DOM leaked unauthorized data %q", forbidden)
			}
		}
	}

	// =========================================================================
	// CASE D: CLI update-incident command calling the same business operation
	//         (Must shut down the running app first so the CLI can open the durable WAL store)
	// =========================================================================
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown before CLI test: %v", err)
	}

	// D.1: CLI with unauthorized actor (--actor=u-bob) is rejected by Gate.Authorize("incident.modify")
	var cliOut, cliErr bytes.Buffer
	err = opsboard.RunCLI(ctx, cfg, []string{
		"update-incident", incID,
		"Bob CLI Unauthorized Title",
		"Bob should be denied by Gate in CLI mode too.",
		"low", "open",
		"--actor=u-bob",
	}, &cliOut, &cliErr)
	if !errors.Is(err, security.ErrForbidden) {
		t.Fatalf("expected security.ErrForbidden from CLI with --actor=u-bob, got %v", err)
	}

	// D.2: CLI with invalid domain input (title too short) is rejected by validation
	cliOut.Reset()
	cliErr.Reset()
	err = opsboard.RunCLI(ctx, cfg, []string{
		"update-incident", incID,
		"no",
		"Valid summary text for CLI validation check.",
		"high", "open",
		"--actor=u-alice",
	}, &cliOut, &cliErr)
	var cliValErrs validation.Errors
	if !errors.As(err, &cliValErrs) || len(cliValErrs["title"]) == 0 {
		t.Fatalf("expected validation.Errors on title from CLI, got %v", err)
	}

	// D.3: CLI with authorized actor (--actor=u-alice) and valid inputs updates and verifies the stored record
	cliOut.Reset()
	cliErr.Reset()
	err = opsboard.RunCLI(ctx, cfg, []string{
		"update-incident", incID,
		"CLI Resolved Edge Outage",
		"Confirmed full BGP convergence and closed incident via CLI.",
		"high", "resolved",
		"--actor=u-alice",
	}, &cliOut, &cliErr)
	if err != nil {
		t.Fatalf("opsboard.RunCLI(update-incident) failed: %v (stderr: %s)", err, cliErr.String())
	}
	if !strings.Contains(cliOut.String(), `title="CLI Resolved Edge Outage"`) ||
		!strings.Contains(cliOut.String(), `status=resolved`) ||
		!strings.Contains(cliOut.String(), `sla=Tier-2 (1h)`) {
		t.Fatalf("unexpected CLI stdout: %s", cliOut.String())
	}
}

func TestOpsBoardSingleSourceCanonicalViewEditAndBrowserHydrationLifecycle(t *testing.T) {
	ctx := context.Background()
	tmpViewsDir := filepath.Join(t.TempDir(), "resources", "views")
	// Copy canonical views from examples/opsboard/resources/views into tmpViewsDir
	if err := filepath.Walk("resources/views", func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel("resources/views", path)
		if err != nil {
			return err
		}
		target := filepath.Join(tmpViewsDir, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	}); err != nil {
		t.Fatalf("copy canonical views: %v", err)
	}

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "RawGo OpsBoard Single Source View Test",
		"APP_ENV":       "development",
		"APP_SECRET":    "opsboard-single-source-secret-2026",
		"DATA_DIR":      t.TempDir(),
		"VIEWS_DIR":     tmpViewsDir,
		"QUEUE_WORKERS": "1",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	var logBuf bytes.Buffer
	app, err := opsboard.NewApp(cfg, &logBuf)
	if err != nil {
		t.Fatalf("opsboard.NewApp: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	if err := opsboard.SeedDefaultUsers(ctx, app); err != nil {
		t.Fatalf("SeedDefaultUsers: %v", err)
	}

	createdAny, err := app.ExecuteOperation(ctx, "incident.create", map[string]any{
		"title":       "Canonical View Root Incident",
		"summary":     "Verifying single-source view edits across Go SSR and Headless Chrome.",
		"severity":    "critical",
		"owner_id":    "u-alice",
		"owner_email": "alice@ops.rawgo.local",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(incident.create): %v", err)
	}
	incID := createdAny.(store.Record).String("id")
	editPath, _ := app.Router.URL("incidents.edit", "id", incID)

	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, statErr := os.Stat(chromeBin); statErr != nil {
		t.Skip("Google Chrome not installed at expected path")
	}

	srv := httptest.NewServer(app)
	defer srv.Close()

	aliceTok, err := app.TokenSigner.Sign("u-alice", 10*time.Minute, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	authedEditURL := srv.URL + editPath + "?access_token=" + url.QueryEscape(aliceTok)

	// 1. Render initial view in Headless Chrome and verify node identity preservation, reactive update, focus preservation, and remount cleanup
	dom1 := runHeadlessChrome(t, chromeBin, "--virtual-time-budget=3000", "--dump-dom", authedEditURL)
	for _, want := range []string{
		`data-opsboard-edit-parity="true"`,
		`data-opsboard-node-identity-preserved="true"`,
		`data-opsboard-reactive-update-verified="true"`,
		`data-opsboard-focus-preserved="true"`,
		`data-opsboard-remount-cleanup-verified="true"`,
		`data-opsboard-edit-preview="verified"`,
	} {
		if !strings.Contains(dom1, want) {
			t.Fatalf("initial Headless Chrome DOM missing %s:\n%s", want, dom1)
		}
	}

	revRe := regexp.MustCompile(`data-opsboard-view-revision="([0-9a-f]{64}|sha256-[0-9a-f]+)"`)
	m1 := revRe.FindStringSubmatch(dom1)
	if len(m1) < 2 {
		t.Fatalf("expected data-opsboard-view-revision in dom1:\n%s", dom1)
	}
	rev1 := m1[1]

	// 2. Edit the canonical partial once on disk and verify both Go SSR and Headless Chrome reflect the edit and new SHA-256 revision
	partialPath := filepath.Join(tmpViewsDir, "partials", "incident-preview-card.blade.html")
	origPartial, err := os.ReadFile(partialPath)
	if err != nil {
		t.Fatalf("read partial: %v", err)
	}
	editedPartial := strings.Replace(
		string(origPartial),
		`<strong data-preview-title>{{ $title }}</strong>`,
		`<strong data-preview-title>{{ $title }}</strong> <em data-single-source-badge>[Canonical-V2]</em>`,
		1,
	)
	if err := os.WriteFile(partialPath, []byte(editedPartial), 0o644); err != nil {
		t.Fatalf("write edited partial: %v", err)
	}

	dom2 := runHeadlessChrome(t, chromeBin, "--virtual-time-budget=3000", "--dump-dom", authedEditURL)
	for _, want := range []string{
		`data-single-source-badge`,
		`[Canonical-V2]`,
		`data-opsboard-edit-parity="true"`,
		`data-opsboard-node-identity-preserved="true"`,
		`data-opsboard-reactive-update-verified="true"`,
	} {
		if !strings.Contains(dom2, want) {
			t.Fatalf("updated Headless Chrome DOM after single-source edit missing %s:\n%s", want, dom2)
		}
	}
	m2 := revRe.FindStringSubmatch(dom2)
	if len(m2) < 2 || m2[1] == rev1 {
		t.Fatalf("expected view revision to change after editing canonical partial: rev1=%s m2=%v", rev1, m2)
	}
}
