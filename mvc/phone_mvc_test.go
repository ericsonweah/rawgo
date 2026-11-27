package mvc_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/phone"
)

func TestMVCPhoneIntegrationOperationsNotificationsAndVerification(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":             "PhoneMVCTest",
		"APP_ENV":              "test",
		"APP_SECRET":           "phone-mvc-integration-secret-key-32b",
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

	var startedEvents atomic.Int32
	var verifiedEvents atomic.Int32
	var smsEvents atomic.Int32

	app.Events.Subscribe("phone.verification.started", func(_ context.Context, evt event.Event) error {
		startedEvents.Add(1)
		if md, _ := evt.Metadata["masked_destination"].(string); !strings.Contains(md, "*") {
			t.Errorf("expected masked destination in event metadata, got %q", md)
		}
		return nil
	})
	app.Events.Subscribe("phone.verification.verified", func(_ context.Context, _ event.Event) error {
		verifiedEvents.Add(1)
		return nil
	})
	app.Events.Subscribe("phone.sms.sent", func(_ context.Context, _ event.Event) error {
		smsEvents.Add(1)
		return nil
	})

	// 1. Test reusable "phone.parse" operation
	parsedOut, err := app.ExecuteOperation(ctx, "phone.parse", map[string]any{
		"phone":  "(415) 555-2671",
		"region": "US",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(phone.parse) failed: %v", err)
	}
	parsedMap := parsedOut.(map[string]any)
	if parsedMap["e164"] != "+14155552671" || parsedMap["region_iso2"] != "US" {
		t.Fatalf("unexpected phone.parse output: %+v", parsedMap)
	}

	// 2. Test reusable "phone.verify.start" and "phone.verify.check" operations
	chOut, err := app.ExecuteOperation(ctx, "phone.verify.start", map[string]any{
		"phone":           "07400 123456",
		"region":          "GB",
		"channel":         "sms",
		"purpose":         "mvc_mfa",
		"client_ip":       "198.51.100.42",
		"consent_granted": true,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(phone.verify.start) failed: %v", err)
	}
	ch := chOut.(phone.VerificationChallenge)
	if ch.Phone.E164 != "+447400123456" {
		t.Fatalf("unexpected challenge phone: %+v", ch)
	}

	otpCode, ok := app.PhoneProvider.LastOTPCodeFor("+447400123456")
	if !ok || otpCode == "" {
		t.Fatalf("expected OTP code in app.PhoneProvider")
	}

	attOut, err := app.ExecuteOperation(ctx, "phone.verify.check", map[string]any{
		"challenge_id": ch.ChallengeID,
		"phone":        "+44 7400 123456",
		"region":       "GB",
		"code":         otpCode,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(phone.verify.check) failed: %v", err)
	}
	att := attOut.(phone.OwnershipAttestation)
	if err := app.PhoneVerifier.VerifyAttestation(att); err != nil {
		t.Fatalf("VerifyAttestation failed: %v", err)
	}

	// 3. Test Notification dispatcher integration for "sms" and "voice" channels
	if _, err := app.Notifications.Dispatch(ctx, notify.Notification{
		ID:               "notif_sms_1",
		RecipientID:      "u_1",
		RecipientAddress: "(416) 555-2671",
		Title:            "Security Alert",
		Body:             "New login detected on your RawGo account.",
		Channels:         []string{"sms", "voice"},
	}); err != nil {
		t.Fatalf("Notifications.Dispatch(sms, voice) failed: %v", err)
	}

	if len(app.PhoneProvider.SentSMS()) < 2 {
		t.Fatalf("expected at least 2 SMS messages (1 OTP + 1 notification), got %d", len(app.PhoneProvider.SentSMS()))
	}
	if len(app.PhoneProvider.InitiatedCalls()) != 1 {
		t.Fatalf("expected 1 voice call notification, got %d", len(app.PhoneProvider.InitiatedCalls()))
	}

	if startedEvents.Load() != 1 || verifiedEvents.Load() != 1 || smsEvents.Load() != 1 {
		t.Fatalf("unexpected event counts: started=%d verified=%d sms=%d",
			startedEvents.Load(), verifiedEvents.Load(), smsEvents.Load())
	}

	// 4. Test progressive-enhancement HTML widget rendering
	rendered := string(app.RenderPhoneInput(phone.PhoneInputConfig{
		IDPrefix:  "profile-phone",
		FieldName: "phone",
		Required:  true,
	}))
	if !strings.Contains(rendered, `id="profile-phone-input"`) {
		t.Fatalf("unexpected RenderPhoneInput HTML: %s", rendered)
	}
}
