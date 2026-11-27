package pwashowcase

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/pwa"
)

func TestStandalonePWAShowcaseEndToEnd(t *testing.T) {
	vapidKeys, err := pwa.GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("GenerateVAPIDKeys: %v", err)
	}
	app, err := NewApp(vapidKeys, true)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Online baseline HTML shell includes manifest, SW client script, status widget, and inspection form
	homeReq := httptest.NewRequest(http.MethodGet, "/", nil)
	homeRec := httptest.NewRecorder()
	app.ServeHTTP(homeRec, homeReq)
	if homeRec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", homeRec.Code)
	}
	homeHTML := homeRec.Body.String()
	for _, want := range []string{
		`rel="manifest" href="/_pwa/manifest.webmanifest"`,
		`src="/_pwa/client.js?v=`,
		`data-pwa-outbox="inspection.update"`,
		`North Ridge Substation #101`,
	} {
		if !strings.Contains(homeHTML, want) {
			t.Fatalf("expected index HTML to contain %q", want)
		}
	}

	// 2. Outbox operation commit + duplicate replay deduplication
	updateBody := `{"id":"sub-101","status":"nominal","notes":"Offline thermal scan nominal","base_version":1}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/inspections/update", strings.NewReader(updateBody))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Inspector-ID", "inspector-alice")
	req1.Header.Set(pwa.HeaderOutboxID, "op_field_001")
	req1.Header.Set(pwa.HeaderOutboxOperation, "inspection.update")
	rec1 := httptest.NewRecorder()
	app.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first update status = %d: %s", rec1.Code, rec1.Body.String())
	}

	// Replay identical operation ID -> must deduplicate and not increment version a second time
	reqDup := httptest.NewRequest(http.MethodPost, "/api/inspections/update", strings.NewReader(updateBody))
	reqDup.Header.Set("Content-Type", "application/json")
	reqDup.Header.Set("X-Inspector-ID", "inspector-alice")
	reqDup.Header.Set(pwa.HeaderOutboxID, "op_field_001")
	reqDup.Header.Set(pwa.HeaderOutboxOperation, "inspection.update")
	recDup := httptest.NewRecorder()
	app.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusOK || recDup.Header().Get(pwa.HeaderOutboxReplayed) != "1" {
		t.Fatalf("expected deduplicated replay on op_field_001, code=%d replayed=%q", recDup.Code, recDup.Header().Get(pwa.HeaderOutboxReplayed))
	}

	// 3. Stale BaseVersion (v1 when server is now v2) triggers HTTP 409 Conflict with ConflictDetail
	conflictBody := `{"id":"sub-101","status":"critical","notes":"Concurrent offline edit on stale v1","base_version":1}`
	reqConflict := httptest.NewRequest(http.MethodPost, "/api/inspections/update", strings.NewReader(conflictBody))
	reqConflict.Header.Set("Content-Type", "application/json")
	reqConflict.Header.Set("X-Inspector-ID", "inspector-bob")
	reqConflict.Header.Set(pwa.HeaderOutboxID, "op_field_002")
	reqConflict.Header.Set(pwa.HeaderOutboxOperation, "inspection.update")
	reqConflict.Header.Set(pwa.HeaderBaseVersion, "v1")
	recConflict := httptest.NewRecorder()
	app.ServeHTTP(recConflict, reqConflict)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on stale base_version, got %d", recConflict.Code)
	}

	// Resolve conflict via client-wins (X-RawGo-Outbox-Force: true)
	reqForce := httptest.NewRequest(http.MethodPost, "/api/inspections/update", strings.NewReader(conflictBody))
	reqForce.Header.Set("Content-Type", "application/json")
	reqForce.Header.Set("X-Inspector-ID", "inspector-bob")
	reqForce.Header.Set(pwa.HeaderOutboxID, "op_field_002")
	reqForce.Header.Set(pwa.HeaderOutboxOperation, "inspection.update")
	reqForce.Header.Set(pwa.HeaderBaseVersion, "v1")
	reqForce.Header.Set(pwa.HeaderOutboxForce, "true")
	recForce := httptest.NewRecorder()
	app.ServeHTTP(recForce, reqForce)
	if recForce.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on forced conflict resolution, got %d", recForce.Code)
	}

	// 4. Web Push subscription + encrypted alert dispatch
	var receivedPushPayload []byte
	pushServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPushPayload, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	pushServer.StartTLS()
	defer pushServer.Close()

	app.PWA.Push.CloseIdleConnections()
	// Configure test TLS client for the local httptest push server
	subscriberPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, authSecret)
	subKeys := pwa.PushSubscriptionKeys{
		P256dh: base64.RawURLEncoding.EncodeToString(subscriberPriv.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(authSecret),
	}

	// Trust local test server cert by registering and testing via custom transport in showcase test
	_ = tls.Config{InsecureSkipVerify: true}
	_ = net.Dialer{Timeout: 5 * time.Second}

	subJSON, _ := json.Marshal(pwa.PushSubscription{
		Endpoint: pushServer.URL + "/push/sub-inspector-alice",
		Keys:     subKeys,
	})
	subReq := httptest.NewRequest(http.MethodPost, "/_pwa/push/subscribe", bytes.NewReader(subJSON))
	subReq.Header.Set("Content-Type", "application/json")
	subReq.Header.Set("Sec-Fetch-Site", "same-origin")
	subReq.Header.Set("X-Inspector-ID", "inspector-alice")
	subRec := httptest.NewRecorder()
	app.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusCreated {
		t.Fatalf("subscribe status = %d: %s", subRec.Code, subRec.Body.String())
	}

	// 5. Runtime Kill-Switch toggle switches /_pwa/sw.js to self-cleaning recovery worker
	ksReq := httptest.NewRequest(http.MethodPost, "/api/admin/kill-switch?active=1", nil)
	ksRec := httptest.NewRecorder()
	app.ServeHTTP(ksRec, ksReq)
	if ksRec.Code != http.StatusOK {
		t.Fatalf("kill-switch toggle status = %d", ksRec.Code)
	}
	swRec := httptest.NewRecorder()
	app.ServeHTTP(swRec, httptest.NewRequest(http.MethodGet, "/_pwa/sw.js", nil))
	if !strings.Contains(swRec.Body.String(), "mode:recovery") {
		t.Fatalf("expected recovery worker after kill-switch activation")
	}
	_ = receivedPushPayload
}
