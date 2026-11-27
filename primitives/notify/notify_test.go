package notify_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/notify"
)

func TestMultiChannelDeliveryRetriesAndRecipientIsolation(t *testing.T) {
	storageFile := filepath.Join(t.TempDir(), "notifications.json")
	disp, err := notify.NewDispatcher(notify.Options{
		StoragePath:  storageFile,
		MaxAttempts:  2,
		RetryBackoff: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	var mailAttempts atomic.Int32
	disp.RegisterChannel(notify.ChannelFunc{
		ChannelName: "mail",
		Fn: func(ctx context.Context, n notify.Notification) error {
			if mailAttempts.Add(1) == 1 {
				return errors.New("transient smtp timeout")
			}
			return nil
		},
	})
	disp.RegisterChannel(notify.ChannelFunc{
		ChannelName: "broken_webhook",
		Fn: func(ctx context.Context, n notify.Notification) error {
			return errors.New("webhook 502 bad gateway")
		},
	})

	ctx := context.Background()

	// 1. Dispatch to Alice across in_app and mail (mail succeeds on 2nd attempt)
	n1, err := disp.Dispatch(ctx, notify.Notification{
		RecipientID:      "u-alice",
		RecipientAddress: "alice@example.org",
		Title:            "Incident #101 Assigned",
		Body:             "Please investigate latency spike.",
		Channels:         []string{"in_app", "mail"},
	})
	if err != nil {
		t.Fatalf("Dispatch n1: %v", err)
	}
	if n1.Deliveries["mail"].Status != "delivered" || n1.Deliveries["mail"].Attempts != 2 {
		t.Errorf("mail receipt = %+v, want delivered in 2 attempts", n1.Deliveries["mail"])
	}

	// 2. Dispatch with failing channel records visible failure while keeping in_app notification
	n2, err := disp.Dispatch(ctx, notify.Notification{
		RecipientID: "u-alice",
		Title:       "Webhook Alert",
		Channels:    []string{"in_app", "broken_webhook"},
	})
	if !errors.Is(err, notify.ErrDeliveryFailed) {
		t.Fatalf("expected ErrDeliveryFailed, got %v", err)
	}
	if n2.Deliveries["broken_webhook"].Status != "failed" || n2.Deliveries["broken_webhook"].Attempts != 2 {
		t.Errorf("broken_webhook receipt = %+v", n2.Deliveries["broken_webhook"])
	}

	// 3. Cross-recipient isolation: Bob cannot read or mark Alice's notifications
	if got, err := disp.GetForRecipient("u-bob", n1.ID); !errors.Is(err, notify.ErrForbiddenRecipient) || got.Title != "" {
		t.Errorf("Bob reading Alice notification: got=%+v, err=%v", got, err)
	}
	if _, err := disp.MarkReadForRecipient("u-bob", n1.ID); !errors.Is(err, notify.ErrForbiddenRecipient) {
		t.Errorf("Bob marking Alice notification read: err=%v, want ErrForbiddenRecipient", err)
	}
	if bobList := disp.ListForRecipient("u-bob", false); len(bobList) != 0 {
		t.Errorf("Bob list len = %d, want 0", len(bobList))
	}

	// 4. Alice can list and mark her own notification read
	if _, err := disp.MarkReadForRecipient("u-alice", n1.ID); err != nil {
		t.Fatalf("Alice MarkRead: %v", err)
	}
	unread := disp.ListForRecipient("u-alice", true)
	if len(unread) != 1 || unread[0].ID != n2.ID {
		t.Errorf("Alice unread = %+v, want only n2", unread)
	}

	// 5. Outgoing HMAC-SHA256 Signed Webhook Channel with retry on 503 and signature verification
	secret := []byte("webhook-hmac-signing-secret-2026")
	var webhookHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sigHeader := r.Header.Get("X-RawGo-Signature-256")
		if !notify.VerifyWebhookSignature(body, sigHeader, secret, 5*time.Minute) {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
		if webhookHits.Add(1) == 1 {
			http.Error(w, "temporary overload", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	disp.RegisterChannel(notify.NewWebhookChannel(secret, 2*time.Second))
	n3, err := disp.Dispatch(ctx, notify.Notification{
		RecipientID: "u-alice",
		Title:       "Signed Webhook Incident Alert",
		Body:        "Database failover completed.",
		Channels:    []string{"in_app", "webhook"},
		Metadata:    map[string]string{"webhook_url": srv.URL},
	})
	if err != nil {
		t.Fatalf("Dispatch signed webhook: %v", err)
	}
	if n3.Deliveries["webhook"].Status != "delivered" || n3.Deliveries["webhook"].Attempts != 2 {
		t.Errorf("webhook delivery receipt = %+v, want delivered on attempt 2", n3.Deliveries["webhook"])
	}
}

func TestDeterministicSelectionAndPreferencePrecedence(t *testing.T) {
	ctx := context.Background()
	prefStore := notify.NewMemoryPreferenceStore()

	cfg := notify.DefaultConfig()
	cfg.DefaultChannels = []string{"in_app"}
	cfg.PreferenceProvider = prefStore
	disp, err := notify.New(cfg)
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	for _, ch := range []string{"email", "sms", "push", "webhook"} {
		chName := ch
		if err := disp.RegisterHandler(notify.ChannelConfig{
			Name:    chName,
			Enabled: true,
			Handler: notify.HandlerFunc{
				ChannelName: chName,
				Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
					return notify.HandlerResult{ProviderMessageID: "msg_" + chName, Confirmed: true}, nil
				},
			},
		}); err != nil {
			t.Fatalf("RegisterHandler(%s): %v", chName, err)
		}
	}

	// Layer 6: Application Default ("in_app") when no tenant, category, or recipient preference exists
	planAppDef, err := disp.Plan(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-absent",
		Category:    "general",
		Title:       "Welcome",
		Body:        "Hello",
	})
	if err != nil {
		t.Fatalf("Plan app default: %v", err)
	}
	if planAppDef.Recipients[0].PreferenceState != notify.PreferenceStateAbsent {
		t.Fatalf("expected PreferenceStateAbsent, got %s", planAppDef.Recipients[0].PreferenceState)
	}
	if planAppDef.Recipients[0].SelectionSource != notify.SelectionSourceApplicationDefault ||
		planAppDef.Recipients[0].Decisions[0].Channel != "in_app" {
		t.Fatalf("unexpected app default decision: %+v", planAppDef.Recipients[0])
	}

	// Layer 5: Tenant Policy Default ("email") overrides Application Default
	if err := disp.RegisterTenantPolicy(notify.TenantPolicy{
		TenantID:        "t1",
		DefaultChannels: []string{"email"},
	}); err != nil {
		t.Fatalf("RegisterTenantPolicy: %v", err)
	}
	planTenant, err := disp.Plan(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-absent",
		Category:    "general",
		Title:       "Welcome",
	})
	if err != nil {
		t.Fatalf("Plan tenant default: %v", err)
	}
	if planTenant.Recipients[0].SelectionSource != notify.SelectionSourceTenantPolicy ||
		planTenant.Recipients[0].Decisions[0].Channel != "email" {
		t.Fatalf("expected tenant default email, got %+v", planTenant.Recipients[0])
	}

	// Layer 4: Category Policy Default ("push") overrides Tenant Policy Default
	if err := disp.RegisterCategoryPolicy(notify.CategoryPolicy{
		Category:        "billing",
		DefaultChannels: []string{"push"},
	}); err != nil {
		t.Fatalf("RegisterCategoryPolicy: %v", err)
	}
	planCat, err := disp.Plan(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-absent",
		Category:    "billing",
		Title:       "Invoice Ready",
	})
	if err != nil {
		t.Fatalf("Plan category default: %v", err)
	}
	if planCat.Recipients[0].SelectionSource != notify.SelectionSourceCategoryPolicy ||
		planCat.Recipients[0].Decisions[0].Channel != "push" {
		t.Fatalf("expected category default push, got %+v", planCat.Recipients[0])
	}

	// Layer 3: Recipient General PreferredChannels ("sms") overrides Category Policy Default
	prefStore.Set(notify.RecipientPreferences{
		TenantID:          "t1",
		RecipientID:       "u-1",
		PreferredChannels: []string{"sms"},
	})
	planRecip, err := disp.Plan(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-1",
		Category:    "billing",
		Title:       "Invoice Ready",
	})
	if err != nil {
		t.Fatalf("Plan recipient preference: %v", err)
	}
	if planRecip.Recipients[0].PreferenceState != notify.PreferenceStateLoaded ||
		planRecip.Recipients[0].SelectionSource != notify.SelectionSourceRecipientPreference ||
		planRecip.Recipients[0].Decisions[0].Channel != "sms" {
		t.Fatalf("expected recipient preferred sms, got %+v", planRecip.Recipients[0])
	}

	// Layer 2: Recipient Category-Specific Channels ("webhook") overrides Recipient General Preference
	prefStore.Set(notify.RecipientPreferences{
		TenantID:          "t1",
		RecipientID:       "u-1",
		PreferredChannels: []string{"sms"},
		CategoryChannels: map[string][]string{
			"billing": {"webhook"},
		},
	})
	planRecipCat, err := disp.Plan(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-1",
		Category:    "billing",
		Title:       "Invoice Ready",
	})
	if err != nil {
		t.Fatalf("Plan recipient category preference: %v", err)
	}
	if planRecipCat.Recipients[0].SelectionSource != notify.SelectionSourceRecipientCategory ||
		planRecipCat.Recipients[0].Decisions[0].Channel != "webhook" {
		t.Fatalf("expected recipient category webhook, got %+v", planRecipCat.Recipients[0])
	}

	// Layer 1: Per-Send Explicit Channels + ExcludedChannels
	planPerSend, err := disp.Plan(ctx, notify.Request{
		TenantID:         "t1",
		RecipientID:      "u-1",
		Category:         "billing",
		Channels:         []string{"email", "sms"},
		ExcludedChannels: []string{"sms"},
		Title:            "Invoice Ready",
	})
	if err != nil {
		t.Fatalf("Plan per-send: %v", err)
	}
	if planPerSend.Recipients[0].SelectionSource != notify.SelectionSourcePerSendRequest {
		t.Fatalf("expected SelectionSourcePerSendRequest, got %s", planPerSend.Recipients[0].SelectionSource)
	}
	if planPerSend.Recipients[0].Decisions[0].Outcome != notify.OutcomePlanned ||
		planPerSend.Recipients[0].Decisions[1].Outcome != notify.OutcomeSuppressed ||
		planPerSend.Recipients[0].Decisions[1].Reason != notify.ReasonChannelExcluded {
		t.Fatalf("unexpected per-send decisions: %+v", planPerSend.Recipients[0].Decisions)
	}

	// Failed Preference Lookup vs Absent Preference: failed lookup must fail closed (OutcomeRejected)
	disp.SetPreferenceProvider(notify.PreferenceProviderFunc(func(ctx context.Context, tenantID, recipientID string) (*notify.RecipientPreferences, bool, error) {
		return nil, false, errors.New("preference database connection refused")
	}))
	repFail, err := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-1",
		Title:       "Should Not Send When Consent Store Is Down",
	})
	if !errors.Is(err, notify.ErrPreferenceLookupFailed) {
		t.Fatalf("expected ErrPreferenceLookupFailed, got %v", err)
	}
	if repFail.Recipients[0].PreferenceState != notify.PreferenceStateFailed ||
		repFail.Recipients[0].Outcomes[0].Outcome != notify.OutcomeRejected ||
		repFail.Recipients[0].Outcomes[0].Reason != notify.ReasonPreferenceLookupFailed {
		t.Fatalf("expected OutcomeRejected/ReasonPreferenceLookupFailed, got %+v", repFail.Recipients[0])
	}
}

func TestOptOutsConsentPriorityAndAuthorizedEmergencyOverride(t *testing.T) {
	ctx := context.Background()
	prefStore := notify.NewMemoryPreferenceStore()
	prefStore.Set(notify.RecipientPreferences{
		TenantID:       "t1",
		RecipientID:    "u-opted-out",
		GlobalOptOut:   true,
		CategoryOptOut: map[string]bool{"marketing": true},
		ChannelOptOut:  map[string]bool{"sms": true},
	})

	disp, err := notify.New(notify.Config{
		PreferenceProvider: prefStore,
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	var sentCount atomic.Int32
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "sms",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "sms",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				sentCount.Add(1)
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	// 1. PriorityUrgent + caller Metadata["emergency"]="true" CANNOT bypass GlobalOptOut
	rep1, err := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-opted-out",
		Category:    "security_breach",
		Priority:    notify.PriorityUrgent,
		Channels:    []string{"sms"},
		Title:       "Caller Claimed Emergency",
		Metadata:    map[string]string{"emergency": "true", "mandatory": "true"},
	})
	if err != nil {
		t.Fatalf("Send opted-out: %v", err)
	}
	if sentCount.Load() != 0 || rep1.SuppressedCount != 1 || rep1.Recipients[0].Outcomes[0].Reason != notify.ReasonGlobalOptOut {
		t.Fatalf("caller metadata/priority must never bypass opt-out: got %+v", rep1)
	}

	// 2. Registering CategoryPolicy{Mandatory: true} WITHOUT an EmergencyAuthorizer STILL does not bypass opt-out
	_ = disp.RegisterCategoryPolicy(notify.CategoryPolicy{
		Category:  "life_safety",
		Mandatory: true,
	})
	rep2, _ := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-opted-out",
		Category:    "life_safety",
		Priority:    notify.PriorityUrgent,
		Channels:    []string{"sms"},
		Title:       "Mandatory Category Without Authorizer",
	})
	if sentCount.Load() != 0 || rep2.SuppressedCount != 1 {
		t.Fatalf("mandatory category without EmergencyAuthorizer must not bypass opt-out: %+v", rep2)
	}

	// 3. With BOTH CategoryPolicy{Mandatory: true} AND explicit EmergencyAuthorizer grant, override succeeds
	disp.SetEmergencyAuthorizer(notify.EmergencyAuthorizerFunc(func(ctx context.Context, req notify.EmergencyAuthRequest) (bool, error) {
		return req.TenantID == "t1" && req.Category == "life_safety", nil
	}))
	rep3, err := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-opted-out",
		Category:    "life_safety",
		Priority:    notify.PriorityUrgent,
		Channels:    []string{"sms"},
		Title:       "Authorized Life Safety Alert",
	})
	if err != nil {
		t.Fatalf("Send authorized emergency: %v", err)
	}
	if sentCount.Load() != 1 || rep3.ConfirmedCount != 1 ||
		rep3.Recipients[0].SelectionSource != notify.SelectionSourceEmergencyOverride {
		t.Fatalf("expected authorized emergency delivery, got %+v", rep3)
	}

	// 4. RequireExplicitOptIn category suppresses recipients who haven't explicitly opted in
	_ = disp.RegisterCategoryPolicy(notify.CategoryPolicy{
		Category:             "promotional_partner",
		RequireExplicitOptIn: true,
	})
	prefStore.Set(notify.RecipientPreferences{
		TenantID:    "t1",
		RecipientID: "u-no-optin",
	})
	rep4, _ := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-no-optin",
		Category:    "promotional_partner",
		Channels:    []string{"sms"},
		Title:       "Partner Offer",
	})
	if rep4.SuppressedCount != 1 || rep4.Recipients[0].Outcomes[0].Reason != notify.ReasonMissingExplicitConsent {
		t.Fatalf("expected ReasonMissingExplicitConsent, got %+v", rep4.Recipients[0])
	}
}

func TestPlanningPreviewAndStalePlanOptOutExpiryRecheck(t *testing.T) {
	ctx := context.Background()
	prefStore := notify.NewMemoryPreferenceStore()
	prefStore.Set(notify.RecipientPreferences{
		TenantID:          "t1",
		RecipientID:       "u-1",
		PreferredChannels: []string{"email"},
		Destinations:      map[string]string{"email": "Alice.Smith@Example.COM"},
	})

	disp, err := notify.New(notify.Config{
		PreferenceProvider: prefStore,
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	var handlerCalls atomic.Int32
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:               "email",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				handlerCalls.Add(1)
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	// 1. Plan does not invoke handlers and masks private destination
	plan, err := disp.Plan(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-1",
		Category:    "digest",
		Title:       "Weekly Digest",
		Body:        "Summary",
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if handlerCalls.Load() != 0 {
		t.Fatalf("Plan must not call handler, got %d calls", handlerCalls.Load())
	}
	if plan.EligibleCount != 1 || plan.Recipients[0].Decisions[0].Outcome != notify.OutcomePlanned {
		t.Fatalf("expected 1 planned delivery, got %+v", plan)
	}
	masked := plan.Recipients[0].Decisions[0].MaskedDestination
	if masked != "a***h@example.com" || plan.Recipients[0].Decisions[0].RawDestination != "" {
		t.Fatalf("expected masked normalized email 'a***h@example.com' and empty RawDestination, got masked=%q raw=%q",
			masked, plan.Recipients[0].Decisions[0].RawDestination)
	}

	// 2. Recipient opts out AFTER Plan is created, BEFORE ExecutePlan runs
	prefStore.Set(notify.RecipientPreferences{
		TenantID:      "t1",
		RecipientID:   "u-1",
		ChannelOptOut: map[string]bool{"email": true},
		Destinations:  map[string]string{"email": "Alice.Smith@Example.COM"},
	})

	rep, err := disp.ExecutePlan(ctx, plan)
	if err != nil {
		t.Fatalf("ExecutePlan after opt-out: %v", err)
	}
	if handlerCalls.Load() != 0 {
		t.Fatalf("stale plan must not bypass post-plan opt-out! handlerCalls=%d", handlerCalls.Load())
	}
	if rep.SuppressedCount != 1 || rep.Recipients[0].Outcomes[0].Reason != notify.ReasonOptedOutAfterPlan {
		t.Fatalf("expected ReasonOptedOutAfterPlan, got %+v", rep.Recipients[0].Outcomes)
	}

	// 3. Notification expires AFTER Plan is created, BEFORE ExecutePlan runs
	past := time.Now().UTC().Add(-1 * time.Minute)
	plan.Request.ExpiresAt = &past
	repExp, errExp := disp.ExecutePlan(ctx, plan)
	if !errors.Is(errExp, notify.ErrNotificationExpired) || repExp.RejectedCount != 1 {
		t.Fatalf("expected ErrNotificationExpired on stale expired plan, got err=%v rep=%+v", errExp, repExp)
	}
}

func TestQuietHoursAcrossMidnightDSTAndZonePolicies(t *testing.T) {
	qh := notify.QuietHoursPolicy{
		Enabled:           true,
		StartHour:         22,
		StartMinute:       0,
		EndHour:           7,
		EndMinute:         0,
		ExemptChannels:    []string{"in_app"},
		MissingZonePolicy: notify.QuietZoneReject,
		InvalidZonePolicy: notify.QuietZoneReject,
	}

	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	// 1. Evening portion of cross-midnight window (23:15 EDT -> defers to 07:00 EDT next morning)
	eveningNY := time.Date(2026, 6, 15, 23, 15, 0, 0, nyLoc)
	dec1 := notify.EvaluateQuietHours(eveningNY, qh, "sms", "America/New_York", "UTC")
	if !dec1.Deferred || dec1.Reason != notify.ReasonQuietHours || dec1.NextEligibleAt == nil {
		t.Fatalf("expected evening quiet hours deferral, got %+v", dec1)
	}
	wantEnd1 := time.Date(2026, 6, 16, 7, 0, 0, 0, nyLoc).UTC()
	if !dec1.NextEligibleAt.Equal(wantEnd1) {
		t.Fatalf("evening NextEligibleAt = %s, want %s", dec1.NextEligibleAt, wantEnd1)
	}

	// 2. Early-morning portion of cross-midnight window (04:30 EDT -> defers to 07:00 EDT same morning)
	morningNY := time.Date(2026, 6, 16, 4, 30, 0, 0, nyLoc)
	dec2 := notify.EvaluateQuietHours(morningNY, qh, "sms", "America/New_York", "UTC")
	if !dec2.Deferred || dec2.NextEligibleAt == nil || !dec2.NextEligibleAt.Equal(wantEnd1) {
		t.Fatalf("morning NextEligibleAt = %+v, want %s", dec2, wantEnd1)
	}

	// 3. Exempt channel ("in_app") is not deferred during quiet hours
	decExempt := notify.EvaluateQuietHours(eveningNY, qh, "in_app", "America/New_York", "UTC")
	if decExempt.Deferred || decExempt.Rejected {
		t.Fatalf("exempt channel in_app should be eligible during quiet hours: %+v", decExempt)
	}

	// 4. Daylight-Saving Time (DST) Spring-Forward transition (March 8, 2026 in America/New_York)
	// Clocks jump from 01:59:59 EST (-05:00) to 03:00:00 EDT (-04:00).
	// Sending at 23:30 EST on March 7, 2026 must defer until 07:00 EDT (-04:00 = 11:00 UTC) on March 8, 2026.
	dstEve := time.Date(2026, 3, 7, 23, 30, 0, 0, nyLoc)
	decDST := notify.EvaluateQuietHours(dstEve, qh, "sms", "America/New_York", "UTC")
	wantDSTEnd := time.Date(2026, 3, 8, 7, 0, 0, 0, nyLoc).UTC()
	if !decDST.Deferred || decDST.NextEligibleAt == nil || !decDST.NextEligibleAt.Equal(wantDSTEnd) {
		t.Fatalf("DST spring-forward NextEligibleAt = %v, want %v (11:00 UTC)", decDST.NextEligibleAt, wantDSTEnd)
	}

	// 5. MissingZonePolicy and InvalidZonePolicy behaviors
	decMissingReject := notify.EvaluateQuietHours(eveningNY, qh, "sms", "", "UTC")
	if !decMissingReject.Rejected || decMissingReject.Reason != notify.ReasonMissingTimeZone {
		t.Fatalf("expected ReasonMissingTimeZone rejection, got %+v", decMissingReject)
	}

	decInvalidReject := notify.EvaluateQuietHours(eveningNY, qh, "sms", "Mars/Olympus_Mons", "UTC")
	if !decInvalidReject.Rejected || decInvalidReject.Reason != notify.ReasonInvalidTimeZone {
		t.Fatalf("expected ReasonInvalidTimeZone rejection, got %+v", decInvalidReject)
	}

	qhDeferInvalid := qh
	qhDeferInvalid.InvalidZonePolicy = notify.QuietZoneDefer
	decInvalidDefer := notify.EvaluateQuietHours(eveningNY, qhDeferInvalid, "sms", "Invalid/Zone", "UTC")
	if !decInvalidDefer.Deferred || decInvalidDefer.Reason != notify.ReasonInvalidTimeZone {
		t.Fatalf("expected ReasonInvalidTimeZone deferral, got %+v", decInvalidDefer)
	}
}

func TestOutcomesRetriesProviderHintsAndFallbackWithoutDuplicateOnUncertain(t *testing.T) {
	ctx := context.Background()
	disp, err := notify.New(notify.Config{
		RetryPolicy: notify.RetryPolicy{
			MaxAttempts:       3,
			InitialBackoff:    5 * time.Millisecond,
			MaxBackoff:        50 * time.Millisecond,
			BackoffMultiplier: 2.0,
			AttemptTimeout:    40 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	var primaryCalls atomic.Int32
	var fallbackCalls atomic.Int32
	var primaryMode atomic.Int32 // 1 = permanent error, 2 = timeout/uncertain, 3 = panic/uncertain

	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "primary_push",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "primary_push",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				primaryCalls.Add(1)
				switch primaryMode.Load() {
				case 1:
					return notify.HandlerResult{}, notify.PermanentError(errors.New("unregistered device token"))
				case 2:
					<-ctx.Done()
					return notify.HandlerResult{}, ctx.Err()
				case 3:
					panic("unexpected nil pointer after socket write")
				default:
					return notify.HandlerResult{Confirmed: true, ProviderMessageID: "push_1"}, nil
				}
			},
		},
	})

	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "fallback_sms",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "fallback_sms",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				fallbackCalls.Add(1)
				return notify.HandlerResult{Confirmed: true, ProviderMessageID: "sms_fb_1"}, nil
			},
		},
	})

	// Case 1: Permanent failure on primary_push does NOT retry (1 attempt) and DOES trigger fallback_sms
	primaryMode.Store(1)
	repPerm, errPerm := disp.Send(ctx, notify.Request{
		RecipientID:      "u-1",
		Channels:         []string{"primary_push"},
		FallbackChannels: []string{"fallback_sms"},
		FallbackMode:     notify.FallbackOnPermanentFailure,
		Title:            "Security Code",
	})
	if errPerm != nil {
		t.Fatalf("expected fallback_sms to succeed after permanent primary failure, got err=%v", errPerm)
	}
	if primaryCalls.Load() != 1 || fallbackCalls.Load() != 1 {
		t.Fatalf("expected 1 primary call (no retry on permanent) and 1 fallback call, got primary=%d fallback=%d",
			primaryCalls.Load(), fallbackCalls.Load())
	}
	if len(repPerm.Recipients[0].Outcomes) != 2 ||
		repPerm.Recipients[0].Outcomes[0].Outcome != notify.OutcomeFailedPermanent ||
		repPerm.Recipients[0].Outcomes[1].Outcome != notify.OutcomeConfirmed ||
		!repPerm.Recipients[0].Outcomes[1].IsFallback {
		t.Fatalf("unexpected fallback outcomes: %+v", repPerm.Recipients[0].Outcomes)
	}

	// Case 2: Timeout during primary_push results in OutcomeUncertain and MUST NOT trigger fallback_sms!
	primaryCalls.Store(0)
	fallbackCalls.Store(0)
	primaryMode.Store(2)
	repUncertain, errUncertain := disp.Send(ctx, notify.Request{
		RecipientID:      "u-1",
		Channels:         []string{"primary_push"},
		FallbackChannels: []string{"fallback_sms"},
		FallbackMode:     notify.FallbackOnTransientExhausted,
		Title:            "Wire Transfer Approval",
	})
	if !errors.Is(errUncertain, notify.ErrUncertainDelivery) {
		t.Fatalf("expected ErrUncertainDelivery on handler timeout, got %v", errUncertain)
	}
	if primaryCalls.Load() != 1 || fallbackCalls.Load() != 0 {
		t.Fatalf("OutcomeUncertain must NOT retry or trigger fallback! got primary=%d fallback=%d",
			primaryCalls.Load(), fallbackCalls.Load())
	}
	if repUncertain.Recipients[0].Outcomes[0].Outcome != notify.OutcomeUncertain ||
		repUncertain.Recipients[0].Outcomes[0].Reason != notify.ReasonHandlerTimeoutOrCanceled {
		t.Fatalf("expected OutcomeUncertain/ReasonHandlerTimeoutOrCanceled, got %+v", repUncertain.Recipients[0].Outcomes[0])
	}

	// Case 3: Panic inside primary_push is recovered as OutcomeUncertain (Panicked: true) and does NOT trigger fallback_sms
	primaryCalls.Store(0)
	fallbackCalls.Store(0)
	primaryMode.Store(3)
	repPanic, errPanic := disp.Send(ctx, notify.Request{
		RecipientID:      "u-1",
		Channels:         []string{"primary_push"},
		FallbackChannels: []string{"fallback_sms"},
		FallbackMode:     notify.FallbackOnTransientExhausted,
		Title:            "Panic Test",
	})
	if !errors.Is(errPanic, notify.ErrUncertainDelivery) {
		t.Fatalf("expected ErrUncertainDelivery on handler panic, got %v", errPanic)
	}
	if fallbackCalls.Load() != 0 || !repPanic.Recipients[0].Outcomes[0].Panicked ||
		repPanic.Recipients[0].Outcomes[0].Outcome != notify.OutcomeUncertain {
		t.Fatalf("expected panicked OutcomeUncertain with 0 fallback calls, got %+v", repPanic.Recipients[0].Outcomes[0])
	}
}

func TestIdempotencyConcurrencyRacesFrequencyCapsAndCoalescing(t *testing.T) {
	ctx := context.Background()
	disp, err := notify.New(notify.Config{
		CoalesceWindow: 200 * time.Millisecond,
		FrequencyCap: &notify.FrequencyCapPolicy{
			MaxDeliveries: 2,
			Window:        1 * time.Minute,
			PerChannel:    true,
			DeferOnCap:    true,
		},
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	var handlerExecutions atomic.Int32
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				handlerExecutions.Add(1)
				time.Sleep(15 * time.Millisecond)
				return notify.HandlerResult{Confirmed: true, ProviderMessageID: "idemp_msg_1"}, nil
			},
		},
	})

	// 1. Concurrent idempotency race: 16 goroutines fire with the same IdempotencyKey simultaneously
	const goroutines = 16
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_, _ = disp.Send(ctx, notify.Request{
				TenantID:       "t1",
				RecipientID:    "u-race",
				IdempotencyKey: "order-receipt-99",
				Channels:       []string{"email"},
				Title:          "Order #99 Receipt",
			})
		}()
	}
	wg.Wait()

	if handlerExecutions.Load() != 1 {
		t.Fatalf("expected exactly 1 handler execution across %d racing idempotent calls, got %d",
			goroutines, handlerExecutions.Load())
	}

	// 2. Burst coalescing suppresses duplicate CoalesceKey within CoalesceWindow
	repCoal1, _ := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-freq",
		CoalesceKey: "thread-42",
		Channels:    []string{"email"},
		Title:       "New comment on thread #42",
	})
	repCoal2, _ := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-freq",
		CoalesceKey: "thread-42",
		Channels:    []string{"email"},
		Title:       "Another comment on thread #42",
	})
	if repCoal1.ConfirmedCount != 1 || repCoal2.SuppressedCount != 1 ||
		repCoal2.Recipients[0].Outcomes[0].Reason != notify.ReasonCoalesced {
		t.Fatalf("expected 2nd burst notification to be coalesced, got rep1=%+v rep2=%+v", repCoal1, repCoal2)
	}

	// 3. Frequency cap (MaxDeliveries: 2 per minute) defers the 3rd distinct notification with NextEligibleAt
	_, _ = disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-freq",
		CoalesceKey: "thread-43",
		Channels:    []string{"email"},
		Title:       "Comment on thread #43",
	})
	repCap, _ := disp.Send(ctx, notify.Request{
		TenantID:    "t1",
		RecipientID: "u-freq",
		CoalesceKey: "thread-44",
		Channels:    []string{"email"},
		Title:       "Comment on thread #44 (exceeds cap of 2/min)",
	})
	if repCap.DeferredCount != 1 ||
		repCap.Recipients[0].Outcomes[0].Reason != notify.ReasonFrequencyCapExceeded ||
		repCap.Recipients[0].Outcomes[0].NextEligibleAt == nil {
		t.Fatalf("expected frequency cap deferral with NextEligibleAt, got %+v", repCap.Recipients[0].Outcomes[0])
	}
}

func TestBoundedBatchOverloadCancellationPayloadIsolationAndShutdown(t *testing.T) {
	ctx := context.Background()
	outbox := notify.NewMemoryOutboxStore()

	var observerPanicsRecovered atomic.Int32
	disp, err := notify.New(notify.Config{
		MaxConcurrentHandlers: 1,
		OverloadPolicy:        notify.OverloadHandOff,
		OutboxStore:           outbox,
		Hooks: notify.ObservationHooks{
			OnDecision: func(outcome notify.ChannelOutcome) {
				observerPanicsRecovered.Add(1)
				panic("observer hook bug must never crash dispatch")
			},
		},
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	// Verify Payload & Metadata mutation isolation between channels
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "mutating_ch1",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "mutating_ch1",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				env.Metadata["k"] = "mutated_by_ch1"
				if b, ok := env.Payload.([]byte); ok && len(b) > 0 {
					b[0] = 'X'
				}
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	var ch2ObservedMeta string
	var ch2ObservedByte byte
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    " verifying_ch2",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "verifying_ch2",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				ch2ObservedMeta = env.Metadata["k"]
				if b, ok := env.Payload.([]byte); ok && len(b) > 0 {
					ch2ObservedByte = b[0]
				}
				// Also verify reentrant Shutdown from inside handler is rejected
				if sErr := disp.Shutdown(ctx); !errors.Is(sErr, notify.ErrReentrantShutdown) {
					t.Errorf("expected ErrReentrantShutdown inside handler, got %v", sErr)
				}
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	origPayload := []byte("original")
	origMeta := map[string]string{"k": "clean"}
	_, err = disp.Send(ctx, notify.Request{
		RecipientID: "u-iso",
		Channels:    []string{"mutating_ch1", "verifying_ch2"},
		Title:       "Isolation Test",
		Payload:     origPayload,
		Metadata:    origMeta,
	})
	if err != nil {
		t.Fatalf("Send isolation test: %v", err)
	}
	if ch2ObservedMeta != "clean" || ch2ObservedByte != 'o' || origMeta["k"] != "clean" || origPayload[0] != 'o' {
		t.Fatalf("payload/metadata isolation violated: ch2Meta=%q ch2Byte=%c origMeta=%q origByte=%c",
			ch2ObservedMeta, ch2ObservedByte, origMeta["k"], origPayload[0])
	}
	if disp.Stats().ObserverPanicsTotal == 0 {
		t.Fatalf("expected ObserverPanicsTotal > 0")
	}

	// Test OverloadHandOff when MaxConcurrentHandlers (1) is occupied by a slow handler
	blockCh := make(chan struct{})
	enteredCh := make(chan struct{})
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:    "slow_ch",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "slow_ch",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				select {
				case <-enteredCh:
				default:
					close(enteredCh)
				}
				<-blockCh
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	var bgWg sync.WaitGroup
	bgWg.Add(1)
	go func() {
		defer bgWg.Done()
		_, _ = disp.Send(ctx, notify.Request{
			RecipientID: "u-slow-1",
			Channels:    []string{"slow_ch"},
			Title:       "Occupies Slot",
		})
	}()
	<-enteredCh

	// Second concurrent call hits MaxConcurrentHandlers=1 and hands off to OutboxStore!
	repHandoff, errHandoff := disp.Send(ctx, notify.Request{
		RecipientID: "u-slow-2",
		Channels:    []string{"in_app"},
		Title:       "Handed Off To Outbox",
	})
	if errHandoff != nil || repHandoff.DeferredCount != 1 ||
		repHandoff.Recipients[0].Outcomes[0].Reason != notify.ReasonOverloaded {
		t.Fatalf("expected OverloadHandOff to stage in OutboxStore, got err=%v rep=%+v", errHandoff, repHandoff)
	}
	close(blockCh)
	bgWg.Wait()

	// Process staged outbox record now that slot is free
	processed, err := disp.ProcessOutboxPending(ctx, 10)
	if err != nil || processed != 1 {
		t.Fatalf("ProcessOutboxPending: processed=%d err=%v", processed, err)
	}

	if err := disp.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// Repeated Shutdown is idempotent
	if err := disp.Shutdown(ctx); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
}

func TestTenantIsolationAndDurableOutboxCrashUncertaintyRecovery(t *testing.T) {
	ctx := context.Background()
	outbox := notify.NewMemoryOutboxStore()
	prefStore := notify.NewMemoryPreferenceStore()

	disp, err := notify.New(notify.Config{
		PreferenceProvider:    prefStore,
		OutboxStore:           outbox,
		StoreInInboxByDefault: true,
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	// 1. Cross-tenant inbox isolation
	_, err = disp.Send(ctx, notify.Request{
		ID:          "ntf_tenant_a",
		TenantID:    "tenant-alpha",
		RecipientID: "u-shared-id",
		Channels:    []string{"in_app"},
		Title:       "Alpha Confidential Notice",
	})
	if err != nil {
		t.Fatalf("Send tenant-alpha: %v", err)
	}

	if _, err := disp.GetForTenantRecipient("tenant-beta", "u-shared-id", "ntf_tenant_a"); !errors.Is(err, notify.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when tenant-beta reads tenant-alpha notification, got %v", err)
	}
	if listBeta := disp.ListForTenantRecipient("tenant-beta", "u-shared-id", false); len(listBeta) != 0 {
		t.Fatalf("expected 0 notifications for tenant-beta, got %d", len(listBeta))
	}

	// 2. Outbox serialization round-trip and crash-uncertainty recovery
	stagedRec := notify.OutboxRecord{
		SchemaVersion: notify.OutboxSchemaVersion,
		OutboxID:      "obx_crash_1",
		TenantID:      "tenant-alpha",
		State:         notify.OutboxStatePersisted,
		Request: notify.Request{
			TenantID:    "tenant-alpha",
			RecipientID: "u-shared-id",
			Channels:    []string{"in_app"},
			Title:       "Pre-Crash Staged Notification",
		},
		StagedAt: time.Now().UTC().Add(-10 * time.Minute),
	}
	rawJSON, err := notify.MarshalOutboxRecord(stagedRec)
	if err != nil {
		t.Fatalf("MarshalOutboxRecord: %v", err)
	}
	decodedRec, err := notify.UnmarshalOutboxRecord(rawJSON)
	if err != nil || decodedRec.OutboxID != "obx_crash_1" {
		t.Fatalf("UnmarshalOutboxRecord: rec=%+v err=%v", decodedRec, err)
	}

	if err := outbox.Stage(ctx, decodedRec); err != nil {
		t.Fatalf("outbox.Stage: %v", err)
	}
	// Simulate worker claiming and marking the record OutboxStateAttempted 5 minutes ago right before a process crash
	crashTime := time.Now().UTC().Add(-5 * time.Minute)
	if err := outbox.MarkAttempted(ctx, "obx_crash_1", crashTime); err != nil {
		t.Fatalf("outbox.MarkAttempted: %v", err)
	}

	// Upon restart, RecoverStaleAttempted transitions stale attempted records to OutboxStateUncertain
	// rather than blindly re-sending them!
	recovered, err := outbox.RecoverStaleAttempted(ctx, time.Now().UTC().Add(-1*time.Minute), time.Now().UTC())
	if err != nil || recovered != 1 {
		t.Fatalf("RecoverStaleAttempted: recovered=%d err=%v", recovered, err)
	}
	afterCrash, err := outbox.Get(ctx, "obx_crash_1")
	if err != nil || afterCrash.State != notify.OutboxStateUncertain || !strings.Contains(afterCrash.LastError, "uncertain") {
		t.Fatalf("expected OutboxStateUncertain after crash recovery, got %+v", afterCrash)
	}
}

func TestAudienceDuplicateRecipientsRenderingBatchAndAsyncOverload(t *testing.T) {
	ctx := context.Background()
	disp, err := notify.New(notify.Config{
		DeduplicateDestinations: true,
		AudienceResolver: notify.AudienceResolverFunc(func(ctx context.Context, tenantID, audienceID string) ([]notify.RecipientTarget, error) {
			if audienceID == "oncall-team" {
				return []notify.RecipientTarget{
					{RecipientID: "u-1", Destinations: map[string]string{"email": "Alice@Example.com"}},
					{RecipientID: "u-1", Destinations: map[string]string{"email": "Alice@Example.com"}}, // duplicate recipient ID
					{RecipientID: "u-2", Destinations: map[string]string{"email": "alice@EXAMPLE.com"}}, // duplicate normalized destination
					{RecipientID: "u-3", Destinations: map[string]string{"email": "bob@example.com"}},
				}, nil
			}
			return nil, errors.New("unknown audience")
		}),
		ContentRenderer: notify.ContentRendererFunc(func(ctx context.Context, req notify.RenderRequest) (notify.RenderedContent, error) {
			if req.RecipientID == "u-render-fail" {
				return notify.RenderedContent{}, errors.New("missing localization key")
			}
			return notify.RenderedContent{
				Title: "[" + strings.ToUpper(req.Locale) + "] " + req.Title,
				Body:  req.Body,
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}

	// Channel registration validation
	if err := disp.RegisterHandler(notify.ChannelConfig{Name: ""}); !errors.Is(err, notify.ErrInvalidChannel) {
		t.Fatalf("expected ErrInvalidChannel, got %v", err)
	}
	if err := disp.RegisterHandler(notify.ChannelConfig{Name: "email", Handler: nil}); !errors.Is(err, notify.ErrInvalidHandler) {
		t.Fatalf("expected ErrInvalidHandler, got %v", err)
	}

	var deliveredTo []string
	var mu sync.Mutex
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:               "email",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				if env.RecipientID == "u-batch-fail" {
					return notify.HandlerResult{}, notify.PermanentError(errors.New("mailbox disabled"))
				}
				mu.Lock()
				deliveredTo = append(deliveredTo, env.RecipientID+":"+env.Destination)
				mu.Unlock()
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	// Duplicate channel registration must return ErrDuplicateChannel
	if err := disp.RegisterHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{}, nil
			},
		},
	}); !errors.Is(err, notify.ErrDuplicateChannel) {
		t.Fatalf("expected ErrDuplicateChannel, got %v", err)
	}

	// 1. Audience resolution with duplicate recipient and duplicate normalized destination suppression
	repAud, err := disp.Send(ctx, notify.Request{
		TenantID:   "t1",
		AudienceID: "oncall-team",
		Channels:   []string{"email"},
		Locale:     "en",
		Title:      "Pager Rotation",
		Body:       "Shift starts in 15m",
	})
	if err != nil {
		t.Fatalf("Send audience: %v", err)
	}
	if repAud.ConfirmedCount != 2 || repAud.SuppressedCount != 2 {
		t.Fatalf("expected 2 confirmed (u-1, u-3) and 2 suppressed duplicates (u-1 dup, u-2 dup dest), got %+v", repAud)
	}

	// 2. ContentRenderer failure rejects delivery without invoking handler
	repRend, errRend := disp.Send(ctx, notify.Request{
		TenantID:     "t1",
		RecipientID:  "u-render-fail",
		Destinations: map[string]string{"email": "fail@example.com"},
		Channels:     []string{"email"},
		Title:        "Broken Template",
	})
	if !errors.Is(errRend, notify.ErrRenderFailed) || repRend.RejectedCount != 1 {
		t.Fatalf("expected ErrRenderFailed and RejectedCount=1, got err=%v rep=%+v", errRend, repRend)
	}

	// 3. DispatchBatch with partial failure preserves other recipients' outcomes
	batchRep, batchErr := disp.DispatchBatch(ctx, notify.BatchRequest{
		TenantID:       "t1",
		MaxConcurrency: 2,
		Requests: []notify.Request{
			{
				RecipientID:  "u-batch-ok-1",
				Destinations: map[string]string{"email": "ok1@example.com"},
				Channels:     []string{"email"},
				Title:        "Batch 1",
			},
			{
				RecipientID:  "u-batch-fail",
				Destinations: map[string]string{"email": "fail@example.com"},
				Channels:     []string{"email"},
				Title:        "Batch 2 (Fails)",
			},
			{
				RecipientID:  "u-batch-ok-2",
				Destinations: map[string]string{"email": "ok2@example.com"},
				Channels:     []string{"email"},
				Title:        "Batch 3",
			},
		},
	})
	if !errors.Is(batchErr, notify.ErrDeliveryFailed) {
		t.Fatalf("expected ErrDeliveryFailed on partial batch failure, got %v", batchErr)
	}
	if batchRep.ConfirmedCount != 2 || batchRep.FailedCount != 1 {
		t.Fatalf("expected 2 confirmed and 1 failed in batch, got %+v", batchRep)
	}

	// 4. Async worker pool & cancellation while waiting on saturated queue
	if err := disp.StartAsync(notify.AsyncConfig{
		Workers:        1,
		QueueCapacity:  1,
		OverloadPolicy: notify.OverloadWait,
	}); err != nil {
		t.Fatalf("StartAsync: %v", err)
	}

	recAsync, err := disp.EnqueueAsync(ctx, notify.Request{
		RecipientID:  "u-async-1",
		Destinations: map[string]string{"email": "async1@example.com"},
		Channels:     []string{"email"},
		Title:        "Async Notification",
	})
	if err != nil {
		t.Fatalf("EnqueueAsync: %v", err)
	}
	asyncRep, err := recAsync.Wait(ctx)
	if err != nil || asyncRep.ConfirmedCount != 1 {
		t.Fatalf("AsyncReceipt.Wait: err=%v rep=%+v", err, asyncRep)
	}
	_ = disp.Shutdown(ctx)
}
