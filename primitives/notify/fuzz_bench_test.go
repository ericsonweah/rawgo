package notify_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/notify"
)

func FuzzVerifyWebhookSignature(f *testing.F) {
	f.Add([]byte(`{"id":"ntf_1","title":"Alert"}`), "t=1762390000,v1=deadbeef", []byte("secret-key"))
	f.Add([]byte{}, "", []byte{})
	f.Add([]byte("payload"), "t=notanint,v1=zzzz", []byte("key"))

	f.Fuzz(func(t *testing.T, payload []byte, sigHeader string, secret []byte) {
		_ = notify.VerifyWebhookSignature(payload, sigHeader, secret, 5*time.Minute)
	})
}

func FuzzMaskAndNormalizeDestination(f *testing.F) {
	f.Add("email", "Alice.User@Example.ORG")
	f.Add("sms", "+1 (415) 555-2671")
	f.Add("webhook", "https://hooks.example.com/services/T00/B00/X00?token=sec")
	f.Add("push", "apns_device_token_1234567890abcdef")

	f.Fuzz(func(t *testing.T, channel, raw string) {
		masked := notify.MaskDestination(channel, raw)
		if len(raw) > 8 && masked == raw {
			t.Fatalf("MaskDestination returned unmasked raw string for %q (%q)", channel, raw)
		}
		_, _ = notify.DefaultNormalizeDestination(channel, raw)
	})
}

func FuzzQuietHoursEvaluation(f *testing.F) {
	f.Add(22, 0, 7, 0, "America/New_York", int64(1762390000))
	f.Add(13, 30, 15, 45, "UTC", int64(1762350000))
	f.Add(23, 0, 6, 0, "Invalid/Zone", int64(1762390000))

	f.Fuzz(func(t *testing.T, sh, sm, eh, em int, zone string, unixSec int64) {
		qh := notify.QuietHoursPolicy{
			Enabled:           true,
			StartHour:         sh,
			StartMinute:       sm,
			EndHour:           eh,
			EndMinute:         em,
			MissingZonePolicy: notify.QuietZoneUseDefault,
			InvalidZonePolicy: notify.QuietZoneReject,
		}
		now := time.Unix(unixSec, 0).UTC()
		dec := notify.EvaluateQuietHours(now, qh, "email", zone, "UTC")
		if dec.Deferred && dec.NextEligibleAt == nil {
			t.Fatalf("Deferred quiet-hours decision must provide NextEligibleAt: %+v", dec)
		}
	})
}

func FuzzDispatchValidationAndPolicy(f *testing.F) {
	f.Add("t1", "u-1", "billing", "email", "user@example.com", "Invoice", "Body")
	f.Add("", "", "", "unknown", "bad-dest", "", "")

	disp := notify.MustNew(notify.DefaultConfig())
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:               "email",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	f.Fuzz(func(t *testing.T, tenantID, recipientID, category, channel, dest, title, body string) {
		ctx := context.Background()
		req := notify.Request{
			TenantID:     tenantID,
			RecipientID:  recipientID,
			Category:     category,
			Channels:     []string{channel},
			Destinations: map[string]string{channel: dest},
			Title:        title,
			Body:         body,
		}
		_, _ = disp.Plan(ctx, req)
		_, _ = disp.Send(ctx, req)
	})
}

func BenchmarkSingleRecipientSync(b *testing.B) {
	cfg := notify.DefaultConfig()
	cfg.HistoryLimit = 0
	disp := notify.MustNew(cfg)
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})
	ctx := context.Background()
	req := notify.Request{
		ID:               "ntf_bench",
		RecipientID:      "u-1",
		RecipientAddress: "u1@example.org",
		Channels:         []string{"email"},
		Title:            "Alert",
		Body:             "Body",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = disp.Send(ctx, req)
	}
}

func BenchmarkSingleRecipientV01Compat(b *testing.B) {
	disp, _ := notify.NewDispatcher(notify.Options{MaxAttempts: 1, MaxInbox: 1024})
	disp.RegisterChannel(notify.ChannelFunc{
		ChannelName: "mail",
		Fn:          func(ctx context.Context, n notify.Notification) error { return nil },
	})
	ctx := context.Background()
	n := notify.Notification{
		ID:               "ntf_bench",
		RecipientID:      "u-1",
		RecipientAddress: "u1@example.org",
		Title:            "Alert",
		Body:             "Body",
		Channels:         []string{"mail"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = disp.Dispatch(ctx, n)
	}
}

func BenchmarkPreferenceAndQuietHoursEvaluation(b *testing.B) {
	prefStore := notify.NewMemoryPreferenceStore()
	prefStore.Set(notify.RecipientPreferences{
		TenantID:          "t1",
		RecipientID:       "u-1",
		PreferredChannels: []string{"email"},
		TimeZone:          "America/New_York",
		Destinations:      map[string]string{"email": "alice@example.org"},
		QuietHours: &notify.QuietHoursPolicy{
			Enabled:     true,
			StartHour:   22,
			StartMinute: 0,
			EndHour:     7,
			EndMinute:   0,
		},
	})
	cfg := notify.DefaultConfig()
	cfg.PreferenceProvider = prefStore
	disp := notify.MustNew(cfg)
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})
	ctx := context.Background()
	nyLoc, _ := time.LoadLocation("America/New_York")
	noonNY := time.Date(2026, 6, 15, 12, 0, 0, 0, nyLoc)
	req := notify.Request{
		ID:          "ntf_plan_bench",
		TenantID:    "t1",
		RecipientID: "u-1",
		Category:    "alerts",
		Title:       "Alert",
		Body:        "Body",
		Now:         noonNY,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = disp.Plan(ctx, req)
	}
}

func BenchmarkBoundedBatchFanOut16(b *testing.B) {
	cfg := notify.DefaultConfig()
	cfg.HistoryLimit = 0
	disp := notify.MustNew(cfg)
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})
	recipients := make([]notify.RecipientTarget, 16)
	for i := range recipients {
		recipients[i] = notify.RecipientTarget{
			RecipientID:      fmt.Sprintf("u-%d", i),
			RecipientAddress: fmt.Sprintf("u%d@example.org", i),
		}
	}
	ctx := context.Background()
	req := notify.Request{
		ID:         "ntf_fanout",
		Recipients: recipients,
		Channels:   []string{"email"},
		Title:      "System Broadcast",
		Body:       "Maintenance window scheduled.",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = disp.Send(ctx, req)
	}
}

func BenchmarkSlowAndFailingHandlersFallback(b *testing.B) {
	cfg := notify.DefaultConfig()
	cfg.HistoryLimit = 0
	cfg.RetryPolicy.MaxAttempts = 1
	disp := notify.MustNew(cfg)
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "failing_push",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "failing_push",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{}, notify.PermanentError(errors.New("device token revoked"))
			},
		},
	})
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "fallback_email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "fallback_email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})
	ctx := context.Background()
	req := notify.Request{
		ID:               "ntf_fb_bench",
		RecipientID:      "u-1",
		RecipientAddress: "u1@example.org",
		Channels:         []string{"failing_push"},
		FallbackChannels: []string{"fallback_email"},
		FallbackMode:     notify.FallbackOnPermanentFailure,
		Title:            "Fallback Alert",
		Body:             "Body",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = disp.Send(ctx, req)
	}
}
