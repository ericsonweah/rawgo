package mvc

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/push"
)

func TestPushMVCIntegrationAndOperations(t *testing.T) {
	// Verify manifest registration
	foundInManifest := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "push" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/push" && p.Version == "v0.1.1" {
			foundInManifest = true
			break
		}
	}
	if !foundInManifest {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/push v0.1.0 in IntegratedPrimitives()")
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoPushMVCTest")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg.Set("APP_PREVIOUS_SECRET", "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
	cfg.Set("VAPID_SUBJECT", "mailto:ops@rawgo.local")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	if app.Push == nil || app.PushKeyRing == nil || app.PushSubscriptions == nil {
		t.Fatalf("expected app.Push, app.PushKeyRing, and app.PushSubscriptions to be initialized")
	}

	// Verify VAPID public key operation
	vapidInfoRaw, err := app.ExecuteOperation(context.Background(), "push.vapid_public_key", nil)
	if err != nil {
		t.Fatalf("push.vapid_public_key failed: %v", err)
	}
	vapidInfo := vapidInfoRaw.(map[string]any)
	appServerKey, _ := vapidInfo["application_server_key"].(string)
	if len(appServerKey) == 0 {
		t.Fatalf("expected non-empty application_server_key")
	}

	// Set up a simulated RFC 8030 HTTPS Push Service
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	var authSecret [16]byte
	if _, err := rand.Read(authSecret[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	var receivedCiphertext []byte
	var staleMode atomic.Bool
	pushSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if staleMode.Load() {
			w.WriteHeader(http.StatusGone)
			return
		}
		body, _ := io.ReadAll(r.Body)
		receivedCiphertext = body
		w.Header().Set("Location", "https://push.example/m/mvc-1")
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushSrv.Close()

	// Allow local test TLS certificate on app.Push by re-configuring with pushSrv.Client().Transport
	customPolicy := push.NewLoopbackTestDestinationPolicy(false, nil)
	customCfg := push.SenderConfig{
		VAPIDKeyRing:      app.PushKeyRing,
		VAPIDSubject:      "mailto:ops@rawgo.local",
		DestinationPolicy: customPolicy,
		HTTPClient:        pushSrv.Client(),
		SubscriptionHook: push.SubscriptionLifecycleHook{
			OnStaleSubscription: func(ctx context.Context, sub push.Subscription, res push.DeliveryResult) {
				app.PushSubscriptions.RemoveByEndpoint(sub.Endpoint)
				_ = app.Events.Publish(ctx, event.Event{
					Name:   "push.stale_subscription",
					Source: "push",
				})
			},
		},
	}
	customSender, err := push.NewSender(customCfg)
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	_ = app.Push.Close()
	app.Push = customSender

	// Subscribe via MVC operation
	endpoint := pushSrv.URL + "/wpush/mvc-sub-1"
	p256dh := base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes())
	authB64 := base64.RawURLEncoding.EncodeToString(authSecret[:])

	_, err = app.ExecuteOperation(context.Background(), "push.subscribe", map[string]any{
		"user_id":   "alice",
		"tenant_id": "acme",
		"device_id": "macbook-safari",
		"endpoint":  endpoint,
		"p256dh":    p256dh,
		"auth":      authB64,
	})
	if err != nil {
		t.Fatalf("push.subscribe failed: %v", err)
	}

	// Reconcile revisit state via MVC operation
	recRaw, err := app.ExecuteOperation(context.Background(), "push.reconcile", map[string]any{
		"user_id":    "alice",
		"tenant_id":  "acme",
		"permission": "granted",
		"subscription": push.Subscription{
			Endpoint: endpoint,
			Keys:     push.SubscriptionKeys{P256DH: p256dh, Auth: authB64},
		},
	})
	if err != nil {
		t.Fatalf("push.reconcile failed: %v", err)
	}
	recDec := recRaw.(ReconcileDecision)
	if recDec.Action != ReconcileActionHealthy {
		t.Fatalf("expected ReconcileActionHealthy, got %s (%s)", recDec.Action, recDec.Reason)
	}

	// Send via MVC operation "push.send"
	sendRaw, err := app.ExecuteOperation(context.Background(), "push.send", map[string]any{
		"user_id":   "alice",
		"tenant_id": "acme",
		"title":     "MVC Alert",
		"body":      "Composed from rawgo-push",
		"url":       "/incidents/42",
		"urgency":   "high",
		"topic":     "incident-42",
	})
	if err != nil {
		t.Fatalf("push.send failed: %v", err)
	}
	report := sendRaw.(push.BulkResult)
	if report.AcceptedCount != 1 {
		t.Fatalf("expected 1 accepted target, got %+v", report)
	}

	// Decrypt received payload with simulated browser keys
	plaintext, err := push.DecryptWebPush(receivedCiphertext, uaPriv.Bytes(), authSecret[:])
	if err != nil {
		t.Fatalf("DecryptWebPush failed: %v", err)
	}
	parsedPayload, err := push.ParseNotificationPayload(plaintext, false)
	if err != nil {
		t.Fatalf("ParseNotificationPayload: %v", err)
	}
	if parsedPayload.Title != "MVC Alert" || parsedPayload.Body != "Composed from rawgo-push" {
		t.Fatalf("unexpected decrypted payload: %+v", parsedPayload)
	}

	// Verify cross-primitive orchestration via app.Notifications ("push" channel)
	dispReport, err := app.Notifications.Send(context.Background(), notify.Request{
		TenantID: "acme",
		Title:    "Via Notify Dispatcher",
		Body:     "Delivered through push channel",
		Channels: []string{"push"},
		Recipients: []notify.RecipientTarget{
			{RecipientID: "alice"},
		},
	})
	if err != nil {
		t.Fatalf("Notifications.Send failed: %v", err)
	}
	if dispReport.AcceptedCount != 1 {
		t.Fatalf("expected Notifications.Send AcceptedCount=1, got %+v", dispReport)
	}

	// Verify 410 Gone triggers automatic stale cleanup
	staleMode.Store(true)
	_, err = app.ExecuteOperation(context.Background(), "push.send", map[string]any{
		"user_id":   "alice",
		"tenant_id": "acme",
		"title":     "Stale Probe",
		"body":      "Should clean up",
	})
	if err != nil {
		t.Fatalf("push.send (stale probe) failed: %v", err)
	}
	if remaining := app.PushSubscriptions.ListForUser("acme", "alice"); len(remaining) != 0 {
		t.Fatalf("expected 0 remaining subscriptions after 410 Gone, got %d", len(remaining))
	}
}
