package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/push"
)

func TestPushShowcaseEndToEndWorkflowAndSecurityControls(t *testing.T) {
	var uaPrivBytes []byte
	var authSecretBytes []byte
	var decryptedPayload *push.WebPushNotificationPayload

	var pushProviderSrv *httptest.Server
	pushProviderSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stale-device") {
			w.WriteHeader(http.StatusGone)
			return
		}
		tok, pubB64, err := push.ParseVAPIDAuthorizationHeader(r.Header.Get("Authorization"))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if _, err := push.VerifyVAPIDToken(tok, pubB64, pushProviderSrv.URL, time.Now().UTC()); err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, _ := io.ReadAll(r.Body)
		plain, err := push.DecryptWebPush(body, uaPrivBytes, authSecretBytes)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		parsed, err := push.ParseNotificationPayload(plain, false)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		decryptedPayload = parsed
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushProviderSrv.Close()

	app, err := NewShowcaseApp(ShowcaseOptions{
		AllowLocalTLS: pushProviderSrv.Client().Transport.(*http.Transport).TLSClientConfig,
	})
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	defer app.Close()

	h := app.Handler()

	// 1. Verify GET /, GET /sw.js, and GET /push-client.js
	recRoot := httptest.NewRecorder()
	h.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "/", nil))
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "Enable Push Notifications") {
		t.Fatalf("GET / unexpected response: code=%d", recRoot.Code)
	}

	recSW := httptest.NewRecorder()
	h.ServeHTTP(recSW, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if recSW.Code != http.StatusOK || recSW.Header().Get("Service-Worker-Allowed") != "/" || !strings.Contains(recSW.Body.String(), "showNotification") {
		t.Fatalf("GET /sw.js unexpected response: code=%d", recSW.Code)
	}

	recClient := httptest.NewRecorder()
	h.ServeHTTP(recClient, httptest.NewRequest(http.MethodGet, "/push-client.js", nil))
	if recClient.Code != http.StatusOK || !strings.Contains(recClient.Body.String(), "reconcileSubscription") {
		t.Fatalf("GET /push-client.js unexpected response: code=%d", recClient.Code)
	}

	// 2. Verify unauthenticated or CSRF-missing requests are rejected
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodPost, "/api/push/send", strings.NewReader(`{"title":"hi"}`)))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated send, got %d", recUnauth.Code)
	}

	aliceCookie, aliceCSRF := app.IssueSessionCookie("tenant_acme", "user_alice")
	bobCookie, bobCSRF := app.IssueSessionCookie("tenant_acme", "user_bob")

	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/api/push/send", strings.NewReader(`{"title":"hi"}`))
	reqNoCSRF.AddCookie(aliceCookie)
	recNoCSRF := httptest.NewRecorder()
	h.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on missing CSRF header, got %d", recNoCSRF.Code)
	}

	// 3. Register a valid browser subscription for Alice (and verify forged user_id is rejected)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	uaPrivBytes = uaPriv.Bytes()
	var authSec [16]byte
	_, _ = rand.Read(authSec[:])
	authSecretBytes = authSec[:]

	p256dhB64 := base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes())
	authB64 := base64.RawURLEncoding.EncodeToString(authSec[:])

	// Attempt forged user_id="user_bob" under Alice's session -> 403 Forbidden
	forgedBody, _ := json.Marshal(map[string]any{
		"user_id":  "user_bob",
		"endpoint": pushProviderSrv.URL + "/push/alice-device-1",
		"keys":     map[string]string{"p256dh": p256dhB64, "auth": authB64},
	})
	reqForged := httptest.NewRequest(http.MethodPost, "/api/push/subscribe", bytes.NewReader(forgedBody))
	reqForged.AddCookie(aliceCookie)
	reqForged.Header.Set("X-CSRF-Token", aliceCSRF)
	recForged := httptest.NewRecorder()
	h.ServeHTTP(recForged, reqForged)
	if recForged.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on forged user_id, got %d: %s", recForged.Code, recForged.Body.String())
	}

	// Register valid active device + stale device for Alice
	for _, epPath := range []string{"/push/alice-device-1", "/push/stale-device"} {
		subBody, _ := json.Marshal(map[string]any{
			"endpoint":     pushProviderSrv.URL + epPath,
			"vapid_key_id": app.Sender.VAPIDPrimaryKeyID(),
			"keys":         map[string]string{"p256dh": p256dhB64, "auth": authB64},
		})
		reqSub := httptest.NewRequest(http.MethodPost, "/api/push/subscribe", bytes.NewReader(subBody))
		reqSub.AddCookie(aliceCookie)
		reqSub.Header.Set("X-CSRF-Token", aliceCSRF)
		recSub := httptest.NewRecorder()
		h.ServeHTTP(recSub, reqSub)
		if recSub.Code != http.StatusCreated {
			t.Fatalf("subscribe %s failed: %d %s", epPath, recSub.Code, recSub.Body.String())
		}
	}

	// 4. Bob cannot unsubscribe Alice's endpoint
	bobUnsubBody, _ := json.Marshal(map[string]string{"endpoint": pushProviderSrv.URL + "/push/alice-device-1"})
	reqBobUnsub := httptest.NewRequest(http.MethodPost, "/api/push/unsubscribe", bytes.NewReader(bobUnsubBody))
	reqBobUnsub.AddCookie(bobCookie)
	reqBobUnsub.Header.Set("X-CSRF-Token", bobCSRF)
	recBobUnsub := httptest.NewRecorder()
	h.ServeHTTP(recBobUnsub, reqBobUnsub)
	if !strings.Contains(recBobUnsub.Body.String(), `"removed":false`) {
		t.Fatalf("expected Bob unsubscribe of Alice endpoint to report removed:false, got %s", recBobUnsub.Body.String())
	}

	// 5. Reject unsafe javascript: click navigation URL on /api/push/send
	badSendBody, _ := json.Marshal(map[string]any{
		"title":      "XSS Attempt",
		"action_url": "javascript:alert(1)",
	})
	reqBadSend := httptest.NewRequest(http.MethodPost, "/api/push/send", bytes.NewReader(badSendBody))
	reqBadSend.AddCookie(aliceCookie)
	reqBadSend.Header.Set("X-CSRF-Token", aliceCSRF)
	recBadSend := httptest.NewRecorder()
	h.ServeHTTP(recBadSend, reqBadSend)
	if recBadSend.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on javascript: action_url, got %d", recBadSend.Code)
	}

	// 6. Send real encrypted push to Alice's 2 devices (1 accepted 201, 1 stale 410 auto-pruned!)
	sendBody, _ := json.Marshal(map[string]any{
		"title":      "Cluster Failover Complete",
		"body":       "Primary promoted in 1.2s",
		"action_url": "/incidents/99",
		"topic":      "failover-99",
		"urgency":    "high",
	})
	reqSend := httptest.NewRequest(http.MethodPost, "/api/push/send", bytes.NewReader(sendBody))
	reqSend.AddCookie(aliceCookie)
	reqSend.Header.Set("X-CSRF-Token", aliceCSRF)
	recSend := httptest.NewRecorder()
	h.ServeHTTP(recSend, reqSend)
	if recSend.Code != http.StatusOK {
		t.Fatalf("POST /api/push/send failed: %d %s", recSend.Code, recSend.Body.String())
	}
	if decryptedPayload == nil || decryptedPayload.Title != "Cluster Failover Complete" || decryptedPayload.ActionURL != "/incidents/99" {
		t.Fatalf("unexpected decrypted payload at provider: %+v", decryptedPayload)
	}
	// Verify the 410 Gone stale subscription was automatically removed from Alice's store
	remainingSubs := app.Subscriptions.ListForPrincipal("tenant_acme", "user_alice")
	if len(remainingSubs) != 1 || !strings.HasSuffix(remainingSubs[0].Endpoint, "/push/alice-device-1") {
		t.Fatalf("expected stale subscription to be pruned leaving 1 active subscription, got %d", len(remainingSubs))
	}

	// 7. Rotate VAPID key and retire old key -> revisit /api/push/reconcile signals should_resubscribe: true
	oldKeyID := app.Sender.VAPIDPrimaryKeyID()
	newKey, _ := push.GenerateVAPIDKey()
	_ = app.KeyRing.AddKey(newKey, true)
	_ = app.KeyRing.RemoveKey(oldKeyID)

	reconcileBody, _ := json.Marshal(map[string]any{
		"endpoint":     pushProviderSrv.URL + "/push/alice-device-1",
		"vapid_key_id": oldKeyID,
		"keys":         map[string]string{"p256dh": p256dhB64, "auth": authB64},
	})
	reqRec := httptest.NewRequest(http.MethodPost, "/api/push/reconcile", bytes.NewReader(reconcileBody))
	reqRec.AddCookie(aliceCookie)
	reqRec.Header.Set("X-CSRF-Token", aliceCSRF)
	recReconcile := httptest.NewRecorder()
	h.ServeHTTP(recReconcile, reqRec)
	if recReconcile.Code != http.StatusOK || !strings.Contains(recReconcile.Body.String(), `"should_resubscribe":true`) {
		t.Fatalf("expected reconcile after VAPID key retirement to return should_resubscribe:true, got %d %s", recReconcile.Code, recReconcile.Body.String())
	}
}
