package mvc_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
)

func TestMVCNotificationIntegrationPreferencesFallbackAndOutbox(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":             "NotifyMVCTest",
		"APP_ENV":              "test",
		"APP_SECRET":           "notify-mvc-integration-secret-key-32b",
		"DATA_DIR":             t.TempDir(),
		"PHONE_DEFAULT_REGION": "US",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	var attemptEvents atomic.Int32
	var fallbackEvents atomic.Int32

	app.Events.Subscribe("notify.attempt.completed", func(_ context.Context, evt event.Event) error {
		attemptEvents.Add(1)
		if md, _ := evt.Metadata["masked_destination"].(string); md != "" && !strings.Contains(md, "*") {
			t.Errorf("expected masked destination in notify.attempt.completed event, got %q", md)
		}
		return nil
	})
	app.Events.Subscribe("notify.fallback.triggered", func(_ context.Context, _ event.Event) error {
		fallbackEvents.Add(1)
		return nil
	})

	// 1. Set recipient preferences via reusable MVC operation ("notify.preferences.set")
	// User opts out of "mail" and prefers "sms" with fallback to "in_app".
	_, err = app.ExecuteOperation(ctx, "notify.preferences.set", map[string]any{
		"tenant_id":          "tenant_mvc",
		"recipient_id":       "u_mvc_1",
		"preferred_channels": []string{"mail"},
		"channel_opt_out":    map[string]bool{"mail": true},
		"destinations": map[string]string{
			"mail": "alice.mvc@example.org",
			"sms":  "(415) 555-2671",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(notify.preferences.set): %v", err)
	}

	// 2. Preview via "notify.plan": primary "mail" is suppressed due to channel opt-out,
	// so fallback "sms" is planned!
	planOut, err := app.ExecuteOperation(ctx, "notify.plan", map[string]any{
		"request": notify.Request{
			TenantID:         "tenant_mvc",
			RecipientID:      "u_mvc_1",
			Category:         "security",
			FallbackChannels: []string{"sms"},
			FallbackMode:     notify.FallbackOnPolicyOrPreHandoff,
			Title:            "MVC Security Alert",
			Body:             "New API token created.",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(notify.plan): %v", err)
	}
	plan := planOut.(*notify.DispatchPlan)
	if plan.Suppressed != 1 || plan.EligibleCount != 1 {
		t.Fatalf("expected 1 suppressed (mail) and 1 eligible fallback (sms) in plan, got %+v", plan)
	}

	// 3. Dispatch via "notify.send": primary "mail" is suppressed, fallback triggers "sms" via rawgo-phone!
	sendOut, err := app.ExecuteOperation(ctx, "notify.send", map[string]any{
		"request": notify.Request{
			TenantID:         "tenant_mvc",
			RecipientID:      "u_mvc_1",
			Category:         "security",
			FallbackChannels: []string{"sms"},
			FallbackMode:     notify.FallbackOnPolicyOrPreHandoff,
			Title:            "MVC Security Alert",
			Body:             "New API token created.",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(notify.send): %v", err)
	}
	rep := sendOut.(notify.DispatchReport)
	if rep.SuppressedCount != 1 || rep.AcceptedCount != 1 {
		t.Fatalf("expected 1 suppressed and 1 accepted in report, got %+v", rep)
	}
	if len(app.PhoneProvider.SentSMS()) != 1 {
		t.Fatalf("expected 1 SMS delivered through app.PhoneProvider, got %d", len(app.PhoneProvider.SentSMS()))
	}
	if attemptEvents.Load() == 0 || fallbackEvents.Load() != 1 {
		t.Fatalf("expected attemptEvents > 0 and fallbackEvents == 1, got attempts=%d fallbacks=%d",
			attemptEvents.Load(), fallbackEvents.Load())
	}

	// 4. Outbox staging & processing via "notify.outbox.process"
	if err := app.NotificationOutbox.Stage(ctx, notify.OutboxRecord{
		SchemaVersion: notify.OutboxSchemaVersion,
		OutboxID:      "obx_mvc_1",
		TenantID:      "tenant_mvc",
		Request: notify.Request{
			TenantID:    "tenant_mvc",
			RecipientID: "u_mvc_2",
			Channels:    []string{"in_app", "realtime"},
			Title:       "Outbox Staged Broadcast",
			Body:        "Processed by MVC outbox operation.",
		},
		StagedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("NotificationOutbox.Stage: %v", err)
	}

	procOut, err := app.ExecuteOperation(ctx, "notify.outbox.process", map[string]any{"limit": 10})
	if err != nil || procOut.(int) != 1 {
		t.Fatalf("ExecuteOperation(notify.outbox.process): out=%v err=%v", procOut, err)
	}
}
