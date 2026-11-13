package notify_test

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/notify"
)

func ExampleDispatcher_Send() {
	disp := notify.MustNew(notify.DefaultConfig())
	_ = disp.RegisterHandler(notify.ChannelConfig{
		Name:               "email",
		Enabled:            true,
		RequireDestination: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{
					ProviderMessageID: "smtp_9001",
					Confirmed:         true,
				}, nil
			},
		},
	})

	rep, err := disp.Send(context.Background(), notify.Request{
		RecipientID:  "user_42",
		Destinations: map[string]string{"email": "Alice.Example@Example.ORG"},
		Channels:     []string{"email"},
		Title:        "Deployment Complete",
		Body:         "Release v0.2.0 is live.",
	})
	if err != nil {
		panic(err)
	}
	out := rep.Recipients[0].Outcomes[0]
	fmt.Printf("outcome=%s reason=%s masked=%s msg_id=%s\n",
		out.Outcome, out.Reason, out.MaskedDestination, out.ProviderMessageID)
	// Output:
	// outcome=confirmed reason=handler_confirmed masked=a***e@example.org msg_id=smtp_9001
}

func ExampleDispatcher_Plan() {
	prefStore := notify.NewMemoryPreferenceStore()
	prefStore.Set(notify.RecipientPreferences{
		RecipientID:       "user_ny",
		PreferredChannels: []string{"sms"},
		TimeZone:          "America/New_York",
		Destinations:      map[string]string{"sms": "+1 (415) 555-2671"},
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
		Name:    "sms",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "sms",
			Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{Confirmed: true}, nil
			},
		},
	})

	nyLoc, _ := time.LoadLocation("America/New_York")
	lateNight := time.Date(2026, 6, 15, 23, 30, 0, 0, nyLoc)

	plan, err := disp.Plan(context.Background(), notify.Request{
		RecipientID: "user_ny",
		Category:    "digest",
		Title:       "Nightly Digest",
		Now:         lateNight,
	})
	if err != nil {
		panic(err)
	}
	dec := plan.Recipients[0].Decisions[0]
	fmt.Printf("outcome=%s reason=%s next_utc=%s\n",
		dec.Outcome, dec.Reason, dec.NextEligibleAt.Format(time.RFC3339))
	// Output:
	// outcome=deferred reason=quiet_hours next_utc=2026-06-16T11:00:00Z
}
