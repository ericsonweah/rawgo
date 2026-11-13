package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func (app *App) configureNotificationIntegration() error {
	if app.Notifications == nil {
		return nil
	}
	prefStore := notify.NewMemoryPreferenceStore()
	outboxStore := notify.NewMemoryOutboxStore()
	app.NotificationPreferences = prefStore
	app.NotificationOutbox = outboxStore

	app.Notifications.SetPreferenceProvider(prefStore)
	app.Notifications.SetOutboxStore(outboxStore)

	app.Notifications.SetHooks(notify.ObservationHooks{
		OnDecision: func(out notify.ChannelOutcome) {
			switch out.Outcome {
			case notify.OutcomeAccepted:
				app.Metrics.Counter("rawgo_notify_accepted_total").Inc()
			case notify.OutcomeConfirmed:
				app.Metrics.Counter("rawgo_notify_confirmed_total").Inc()
			case notify.OutcomeSuppressed:
				app.Metrics.Counter("rawgo_notify_suppressed_total").Inc()
			case notify.OutcomeDeferred:
				app.Metrics.Counter("rawgo_notify_deferred_total").Inc()
			case notify.OutcomeRejected:
				app.Metrics.Counter("rawgo_notify_rejected_total").Inc()
			case notify.OutcomeFailedTransient, notify.OutcomeFailedPermanent:
				app.Metrics.Counter("rawgo_notify_failed_total").Inc()
			case notify.OutcomeUncertain:
				app.Metrics.Counter("rawgo_notify_uncertain_total").Inc()
			}
		},
		OnAttemptComplete: func(out notify.ChannelOutcome) {
			meta := map[string]any{
				"notification_id":    out.NotificationID,
				"correlation_id":     out.CorrelationID,
				"attempt_id":         out.AttemptID,
				"tenant_id":          out.TenantID,
				"channel":            out.Channel,
				"outcome":            string(out.Outcome),
				"reason":             string(out.Reason),
				"masked_destination": out.MaskedDestination,
				"attempts":           out.Attempts,
				"is_fallback":        out.IsFallback,
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:     "notify.attempt.completed",
				Source:   "notify",
				Payload:  meta,
				Metadata: meta,
			})
		},
		OnFallback: func(tenantID, _ string, fromChannel, toChannel string, reason notify.DecisionReason) {
			app.Metrics.Counter("rawgo_notify_fallbacks_total").Inc()
			meta := map[string]any{
				"tenant_id":    tenantID,
				"from_channel": fromChannel,
				"to_channel":   toChannel,
				"reason":       string(reason),
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:     "notify.fallback.triggered",
				Source:   "notify",
				Payload:  meta,
				Metadata: meta,
			})
		},
		OnOverload: func(tenantID, category string, policy notify.OverloadPolicy) {
			app.Metrics.Counter("rawgo_notify_overloads_total").Inc()
		},
	})

	app.RegisterNotificationOperations()
	return nil
}

// RegisterNotificationOperations registers reusable MVC business operations for
// planning, sending, managing recipient preferences, inspecting stats/outcomes,
// and processing durable outbox records so HTTP controllers, CLI commands, and
// background jobs can invoke them identically.
func (app *App) RegisterNotificationOperations() {
	app.RegisterOperation("notify.plan", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		req, err := decodeNotifyRequest(input)
		if err != nil {
			return nil, err
		}
		return a.Notifications.Plan(ctx, req)
	})

	app.RegisterOperation("notify.send", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		req, err := decodeNotifyRequest(input)
		if err != nil {
			return nil, err
		}
		return a.Notifications.Send(ctx, req)
	})

	app.RegisterOperation("notify.preferences.set", func(_ context.Context, a *App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var prefs notify.RecipientPreferences
		if err := json.Unmarshal(raw, &prefs); err != nil {
			return nil, err
		}
		a.NotificationPreferences.Set(prefs)
		return prefs, nil
	})

	app.RegisterOperation("notify.preferences.get", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		recipientID, _ := input["recipient_id"].(string)
		prefs, found, err := a.NotificationPreferences.LookupPreferences(ctx, tenantID, recipientID)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"found":       found,
			"preferences": prefs,
		}, nil
	})

	app.RegisterOperation("notify.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.Notifications.Stats(), nil
	})

	app.RegisterOperation("notify.recent", func(_ context.Context, a *App, input map[string]any) (any, error) {
		limit, _ := input["limit"].(int)
		if limit <= 0 {
			limit = 25
		}
		return a.Notifications.RecentOutcomes(limit), nil
	})

	app.RegisterOperation("notify.outbox.process", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		limit, _ := input["limit"].(int)
		if limit <= 0 {
			limit = 32
		}
		return a.Notifications.ProcessOutboxPending(ctx, limit)
	})
}

func decodeNotifyRequest(input map[string]any) (notify.Request, error) {
	if reqObj, ok := input["request"].(notify.Request); ok {
		return reqObj, nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return notify.Request{}, err
	}
	var req notify.Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return notify.Request{}, err
	}
	return req, nil
}

// MountNotificationEndpoints mounts authenticated JSON diagnostic endpoints for
// app.Notifications under basePath (default "/_notifications").
func (app *App) MountNotificationEndpoints(basePath string) {
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/_notifications"
	}
	authMW := security.RequireAuthMiddleware("/login")

	app.Router.Handle(http.MethodGet, prefix+"/stats", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(app.Notifications.Stats())
	}), authMW).Name("notify.stats")

	app.Router.Handle(http.MethodGet, prefix+"/recent", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 25
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(app.Notifications.RecentOutcomes(limit))
	}), authMW).Name("notify.recent")
}
