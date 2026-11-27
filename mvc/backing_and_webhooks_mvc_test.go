package mvc_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/redis"
)

func TestMVCManagedMiniServerAndSubscriptionWebhooks(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BackingAndWebhooksMVC",
		"APP_SECRET": "mvc-backing-and-webhooks-secret-2026",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	// 1. Verify MiniServer snapshot & hot credential rotation via MVC operations
	ms, err := redis.NewMiniServer(redis.MiniServerOptions{
		Username: "mvcuser",
		Password: "mvc-pass-1",
	})
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer ms.Close()

	cli := redis.NewClient(redis.Options{
		Addr:     ms.Addr(),
		Username: "mvcuser",
		Password: "mvc-pass-1",
	})
	defer cli.Close()
	if err := cli.Set(ctx, "mvc:key", "ready", 0); err != nil {
		t.Fatalf("cli.Set: %v", err)
	}

	_ = app.NewManagedMiniServerLifecycle("backing_kv", ms)
	snapFile := filepath.Join(t.TempDir(), "mvc.rgsnap")
	res, err := app.ExecuteOperation(ctx, "backing_kv.snapshot.export", map[string]any{"path": snapFile})
	if err != nil {
		t.Fatalf("ExecuteOperation(snapshot.export): %v", err)
	}
	outMap := res.(map[string]any)
	if outMap["sha256"].(string) == "" || outMap["size_bytes"].(int64) <= 0 {
		t.Fatalf("unexpected snapshot export result: %+v", outMap)
	}

	rotRes, err := app.ExecuteOperation(ctx, "backing_kv.auth.rotate", map[string]any{
		"username":      "mvcuser",
		"password":      "mvc-pass-2",
		"grace_seconds": 60,
	})
	if err != nil {
		t.Fatalf("RunOperation(auth.rotate): %v", err)
	}
	if rotRes.(map[string]any)["credential_version"].(uint64) != 1 {
		t.Fatalf("unexpected rotation result: %+v", rotRes)
	}

	// 2. Verify LemonSqueezy subscription webhook HTTP integration + MVC event dispatch
	var observedEvents atomic.Int32
	app.Events.Subscribe("payment.subscription.*", func(_ context.Context, _ event.Event) error {
		observedEvents.Add(1)
		return nil
	})

	lsSecret := []byte("mvc_ls_secret_2026")
	var syncedPlan string
	handler := app.HandleSubscriptionWebhookHTTP(mvc.SubscriptionWebhookMVCConfig{
		Provider: "lemonsqueezy",
		Env:      payment.EnvSandbox,
		Secrets:  [][]byte{lsSecret},
		OnEvent: func(_ context.Context, ev *payment.NormalizedSubscriptionWebhook) error {
			syncedPlan = ev.PlanCode
			return nil
		},
	})

	body := []byte(`{
		"meta": {"event_name": "subscription_created", "webhook_id": "wh_mvc_1", "test_mode": true, "custom_data": {"org_id": "org_1", "plan_code": "growth"}},
		"data": {"id": "771", "type": "subscriptions", "attributes": {"status": "active", "total": 4900, "currency": "USD"}}
	}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/lemonsqueezy", bytes.NewReader(body))
	req.Header.Set("X-Signature", payment.ComputeHexHMACSignature(lsSecret, body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || syncedPlan != "growth" || observedEvents.Load() != 1 {
		t.Fatalf("unexpected webhook result: code=%d plan=%q events=%d body=%s", rec.Code, syncedPlan, observedEvents.Load(), rec.Body.String())
	}
}
