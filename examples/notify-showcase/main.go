// Package main demonstrates standalone usage of github.com/ericsonweah/rawgo/primitives/notify
// (rawgo-notification) without MVC or any sibling RawGo primitive:
//  1. Minimal single-recipient notification with an application-owned delivery handler.
//  2. Multi-channel preference precedence, partial results, and explicit fallback
//     (proving OutcomeUncertain does not trigger duplicate fallback).
//  3. Side-effect-free planning/preview, recipient-local quiet hours across midnight
//     and DST transitions, and post-plan opt-out safety re-verification.
//  4. Bounded batch fan-out with duplicate suppression, overload handoff, and
//     durable outbox crash-uncertainty recovery.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/notify"
)

// ShowcaseSummary captures the verified outcomes of all four standalone scenarios.
type ShowcaseSummary struct {
	// Scenario 1: Minimal single-recipient notification
	MinimalOutcome           notify.OutcomeStatus `json:"minimal_outcome"`
	MinimalProviderMessageID string               `json:"minimal_provider_message_id"`
	MinimalMaskedDestination string               `json:"minimal_masked_destination"`

	// Scenario 2: Multi-channel preferences, fallback, and uncertainty safety
	FallbackPrimaryOutcome   notify.OutcomeStatus `json:"fallback_primary_outcome"`
	FallbackSecondaryOutcome notify.OutcomeStatus `json:"fallback_secondary_outcome"`
	UncertainPrimaryOutcome  notify.OutcomeStatus `json:"uncertain_primary_outcome"`
	UncertainFallbackInvoked bool                 `json:"uncertain_fallback_invoked"`

	// Scenario 3: Planning, recipient-local quiet hours, and stale-plan safety recheck
	QuietHoursOutcome        notify.OutcomeStatus  `json:"quiet_hours_outcome"`
	QuietHoursNextEligibleAt string                `json:"quiet_hours_next_eligible_at"`
	StalePlanPostOptOut      notify.DecisionReason `json:"stale_plan_post_opt_out_reason"`

	// Scenario 4: Bounded batch fan-out and durable outbox crash recovery
	BatchConfirmedCount  int                    `json:"batch_confirmed_count"`
	BatchSuppressedCount int                    `json:"batch_suppressed_count"`
	BatchFailedCount     int                    `json:"batch_failed_count"`
	OutboxCrashRecovered notify.OutboxState     `json:"outbox_crash_recovered_state"`
	FinalStats           notify.DispatcherStats `json:"final_stats"`
}

// RunShowcase executes all four standalone rawgo-notification scenarios.
func RunShowcase(ctx context.Context) (*ShowcaseSummary, error) {
	summary := &ShowcaseSummary{}

	// =========================================================================
	// Scenario 1: Minimal ordinary Go application with application-owned handler
	// =========================================================================
	disp1 := notify.MustNew(notify.DefaultConfig())
	if err := disp1.RegisterHandler(notify.ChannelConfig{
		Name:               "email",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{
					ProviderMessageID: "app_smtp_" + env.NotificationID,
					Confirmed:         true,
				}, nil
			},
		},
	}); err != nil {
		return nil, fmt.Errorf("scenario 1 RegisterHandler: %w", err)
	}

	rep1, err := disp1.Send(ctx, notify.Request{
		ID:           "ntf_minimal_1",
		RecipientID:  "u_minimal",
		Destinations: map[string]string{"email": "Developer@Example.ORG"},
		Channels:     []string{"email"},
		Title:        "Welcome to RawGo Notification",
		Body:         "Your standalone handler delivered this notification.",
	})
	if err != nil {
		return nil, fmt.Errorf("scenario 1 Send: %w", err)
	}
	out1 := rep1.Recipients[0].Outcomes[0]
	summary.MinimalOutcome = out1.Outcome
	summary.MinimalProviderMessageID = out1.ProviderMessageID
	summary.MinimalMaskedDestination = out1.MaskedDestination
	_ = disp1.Shutdown(ctx)

	// =========================================================================
	// Scenario 2: Multi-channel preferences, fallback, and uncertainty safety
	// =========================================================================
	prefStore2 := notify.NewMemoryPreferenceStore()
	prefStore2.Set(notify.RecipientPreferences{
		TenantID:          "acme",
		RecipientID:       "u_ops",
		PreferredChannels: []string{"push"},
		Destinations: map[string]string{
			"push": "apns_device_token_9988776655",
			"sms":  "+1 (415) 555-0199",
		},
	})

	disp2 := notify.MustNew(notify.Config{
		PreferenceProvider: prefStore2,
		RetryPolicy: notify.RetryPolicy{
			MaxAttempts:    2,
			InitialBackoff: 2 * time.Millisecond,
			AttemptTimeout: 25 * time.Millisecond,
		},
	})

	var pushBehavior atomic.Int32 // 1 = permanent error, 2 = timeout/uncertain
	var smsFallbackCount atomic.Int32

	_ = disp2.RegisterHandler(notify.ChannelConfig{
		Name:               "push",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "push",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				if pushBehavior.Load() == 1 {
					return notify.HandlerResult{}, notify.PermanentError(errors.New("device token unregistered"))
				}
				<-ctx.Done()
				return notify.HandlerResult{}, ctx.Err()
			},
		},
	})
	_ = disp2.RegisterHandler(notify.ChannelConfig{
		Name:               "sms",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "sms",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				smsFallbackCount.Add(1)
				return notify.HandlerResult{Confirmed: true, ProviderMessageID: "sms_fallback_ok"}, nil
			},
		},
	})

	// 2a: Permanent primary failure triggers explicit fallback to SMS
	pushBehavior.Store(1)
	rep2a, err := disp2.Send(ctx, notify.Request{
		TenantID:         "acme",
		RecipientID:      "u_ops",
		Category:         "security",
		FallbackChannels: []string{"sms"},
		FallbackMode:     notify.FallbackOnPermanentFailure,
		Title:            "SSH Key Added",
		Body:             "A new SSH key was added to your account.",
	})
	if err != nil {
		return nil, fmt.Errorf("scenario 2a Send: %w", err)
	}
	summary.FallbackPrimaryOutcome = rep2a.Recipients[0].Outcomes[0].Outcome
	summary.FallbackSecondaryOutcome = rep2a.Recipients[0].Outcomes[1].Outcome

	// 2b: Uncertain primary outcome (timeout mid-handler) MUST NOT trigger SMS fallback
	smsFallbackCount.Store(0)
	pushBehavior.Store(2)
	rep2b, err2b := disp2.Send(ctx, notify.Request{
		TenantID:         "acme",
		RecipientID:      "u_ops",
		Category:         "security",
		FallbackChannels: []string{"sms"},
		FallbackMode:     notify.FallbackOnTransientExhausted,
		Title:            "Payment Authorization",
		Body:             "Approve wire transfer #402.",
	})
	if !errors.Is(err2b, notify.ErrUncertainDelivery) {
		return nil, fmt.Errorf("scenario 2b expected ErrUncertainDelivery, got %v", err2b)
	}
	summary.UncertainPrimaryOutcome = rep2b.Recipients[0].Outcomes[0].Outcome
	summary.UncertainFallbackInvoked = smsFallbackCount.Load() > 0
	_ = disp2.Shutdown(ctx)

	// =========================================================================
	// Scenario 3: Planning, recipient-local quiet hours, and stale-plan recheck
	// =========================================================================
	prefStore3 := notify.NewMemoryPreferenceStore()
	prefStore3.Set(notify.RecipientPreferences{
		TenantID:          "acme",
		RecipientID:       "u_ny",
		PreferredChannels: []string{"email"},
		TimeZone:          "America/New_York",
		Destinations:      map[string]string{"email": "ny.user@example.org"},
		QuietHours: &notify.QuietHoursPolicy{
			Enabled:     true,
			StartHour:   22,
			StartMinute: 0,
			EndHour:     7,
			EndMinute:   0,
		},
	})
	disp3 := notify.MustNew(notify.Config{
		PreferenceProvider: prefStore3,
	})
	_ = disp3.RegisterHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, err
	}
	// 3a: Preview during cross-midnight DST spring-forward eve (2026-03-07 23:30 EST)
	dstEve := time.Date(2026, 3, 7, 23, 30, 0, 0, nyLoc)
	planQuiet, err := disp3.Plan(ctx, notify.Request{
		TenantID:    "acme",
		RecipientID: "u_ny",
		Category:    "digest",
		Title:       "Weekly Digest",
		Now:         dstEve,
	})
	if err != nil {
		return nil, fmt.Errorf("scenario 3a Plan: %w", err)
	}
	qDec := planQuiet.Recipients[0].Decisions[0]
	summary.QuietHoursOutcome = qDec.Outcome
	if qDec.NextEligibleAt != nil {
		summary.QuietHoursNextEligibleAt = qDec.NextEligibleAt.Format(time.RFC3339)
	}

	// 3b: Plan generated during daytime, then recipient opts out before ExecutePlan
	daytime := time.Date(2026, 6, 15, 14, 0, 0, 0, nyLoc)
	planDay, err := disp3.Plan(ctx, notify.Request{
		TenantID:    "acme",
		RecipientID: "u_ny",
		Category:    "digest",
		Title:       "Afternoon Update",
		Now:         daytime,
	})
	if err != nil {
		return nil, fmt.Errorf("scenario 3b Plan: %w", err)
	}
	// Recipient opts out of digest category after plan was previewed
	prefStore3.Set(notify.RecipientPreferences{
		TenantID:          "acme",
		RecipientID:       "u_ny",
		PreferredChannels: []string{"email"},
		CategoryOptOut:    map[string]bool{"digest": true},
	})
	repExecPlan, err := disp3.ExecutePlan(ctx, planDay)
	if err != nil {
		return nil, fmt.Errorf("scenario 3b ExecutePlan: %w", err)
	}
	summary.StalePlanPostOptOut = repExecPlan.Recipients[0].Outcomes[0].Reason
	_ = disp3.Shutdown(ctx)

	// =========================================================================
	// Scenario 4: Bounded batch fan-out & durable outbox crash recovery
	// =========================================================================
	outbox := notify.NewMemoryOutboxStore()
	disp4 := notify.MustNew(notify.Config{
		DeduplicateDestinations: true,
		OutboxStore:             outbox,
	})
	_ = disp4.RegisterHandler(notify.ChannelConfig{
		Name:               "email",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				if env.RecipientID == "u_bounced" {
					return notify.HandlerResult{}, notify.PermanentError(errors.New("550 mailbox unavailable"))
				}
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	batchRep, _ := disp4.DispatchBatch(ctx, notify.BatchRequest{
		BatchID:        "bat_showcase_1",
		TenantID:       "acme",
		MaxConcurrency: 2,
		Requests: []notify.Request{
			{
				Recipients: []notify.RecipientTarget{
					{RecipientID: "u_1", Destinations: map[string]string{"email": "Team@Example.org"}},
					{RecipientID: "u_1", Destinations: map[string]string{"email": "Team@Example.org"}}, // duplicate recipient
					{RecipientID: "u_2", Destinations: map[string]string{"email": "team@EXAMPLE.org"}}, // duplicate normalized destination
					{RecipientID: "u_3", Destinations: map[string]string{"email": "lead@example.org"}},
				},
				Channels: []string{"email"},
				Title:    "Release Window",
				Body:     "Maintenance starts at 02:00 UTC.",
			},
			{
				RecipientID:  "u_bounced",
				Destinations: map[string]string{"email": "bounced@example.org"},
				Channels:     []string{"email"},
				Title:        "Release Window",
				Body:         "Maintenance starts at 02:00 UTC.",
			},
		},
	})
	summary.BatchConfirmedCount = batchRep.ConfirmedCount
	summary.BatchSuppressedCount = batchRep.SuppressedCount
	summary.BatchFailedCount = batchRep.FailedCount

	// Outbox crash recovery: simulate a record marked Attempted before a worker crash
	_ = outbox.Stage(ctx, notify.OutboxRecord{
		SchemaVersion: notify.OutboxSchemaVersion,
		OutboxID:      "obx_crash_sim",
		TenantID:      "acme",
		Request: notify.Request{
			RecipientID:  "u_3",
			Destinations: map[string]string{"email": "lead@example.org"},
			Channels:     []string{"email"},
			Title:        "Outbox Handoff",
		},
	})
	_ = outbox.MarkAttempted(ctx, "obx_crash_sim", time.Now().UTC().Add(-10*time.Minute))
	_, _ = outbox.RecoverStaleAttempted(ctx, time.Now().UTC().Add(-1*time.Minute), time.Now().UTC())
	recoveredRec, err := outbox.Get(ctx, "obx_crash_sim")
	if err != nil {
		return nil, err
	}
	summary.OutboxCrashRecovered = recoveredRec.State
	summary.FinalStats = disp4.Stats()
	_ = disp4.Shutdown(ctx)

	return summary, nil
}

func main() {
	summary, err := RunShowcase(context.Background())
	if err != nil {
		fmt.Fprintf(os.Stderr, "notify-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
