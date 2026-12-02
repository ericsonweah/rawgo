package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
)

var sensitiveEventMetadataFragments = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"apikey",
	"private_key",
	"authorization",
	"cookie",
	"credential",
}

func isSensitiveEventKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	for _, frag := range sensitiveEventMetadataFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func redactEventMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isSensitiveEventKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			out[k] = redactEventMap(sub)
		} else if subStr, ok := v.(map[string]string); ok {
			cp := make(map[string]string, len(subStr))
			for sk, sv := range subStr {
				if isSensitiveEventKey(sk) {
					cp[sk] = "[REDACTED]"
				} else {
					cp[sk] = sv
				}
			}
			out[k] = cp
		} else {
			out[k] = v
		}
	}
	return out
}

func redactRecordedEvents(recs []event.RecordedEvent) []event.RecordedEvent {
	if len(recs) == 0 {
		return nil
	}
	out := make([]event.RecordedEvent, len(recs))
	for i, r := range recs {
		cp := r
		if cp.Event.Metadata != nil {
			cp.Event.Metadata = redactEventMap(cp.Event.Metadata)
		}
		if m, ok := cp.Event.Payload.(map[string]any); ok {
			cp.Event.Payload = redactEventMap(m)
		}
		out[i] = cp
	}
	return out
}

// ConfigureEventAsync configures and starts (or updates before Start) the bounded
// asynchronous worker pool on app.Events using the standalone rawgo-events AsyncConfig.
// It also wires observation hooks into app.Metrics.
func (app *App) ConfigureEventAsync(cfg event.AsyncConfig) error {
	app.Events.SetHooks(event.ObservationHooks{
		SkipUnmatchedOnPublish: true,
		OnPublish: func(info event.PublishTelemetry) {
			switch info.Outcome {
			case event.OutcomeRejected:
				app.Metrics.Counter("rawgo_events_rejected_total").Inc()
			case event.OutcomeDropped:
				app.Metrics.Counter("rawgo_events_dropped_total").Inc()
			case event.OutcomeCoalesced:
				app.Metrics.Counter("rawgo_events_coalesced_total").Inc()
			case event.OutcomePartial:
				app.Metrics.Counter("rawgo_events_partial_total").Inc()
			}
		},
		OnDeliveryComplete: func(info event.DeliveryTelemetry) {
			switch info.Status {
			case event.StatusCompleted:
				app.Metrics.Counter("rawgo_events_deliveries_completed_total").Inc()
			case event.StatusFailed, event.StatusPanicked:
				app.Metrics.Counter("rawgo_events_deliveries_failed_total").Inc()
			case event.StatusCanceled:
				app.Metrics.Counter("rawgo_events_deliveries_canceled_total").Inc()
			case event.StatusAbandoned:
				app.Metrics.Counter("rawgo_events_deliveries_abandoned_total").Inc()
			}
		},
	})
	_ = app.Events.ShutdownAsyncWorkers(context.Background())
	return app.Events.StartAsync(cfg)
}

// EventStats returns a point-in-time snapshot of app.Events statistics.
func (app *App) EventStats() event.BusStats {
	return app.Events.Stats()
}

// RedactedRecentEvents returns up to limit recent flight-recorder entries from app.Events
// with sensitive metadata and map payload fields redacted as "[REDACTED]".
func (app *App) RedactedRecentEvents(limit int) []event.RecordedEvent {
	return redactRecordedEvents(app.Events.Recent(limit))
}

// RedactedDeadLetters returns all failed event dispatches retained by app.Events
// with sensitive metadata and map payload fields redacted as "[REDACTED]".
func (app *App) RedactedDeadLetters() []event.RecordedEvent {
	return redactRecordedEvents(app.Events.DeadLetters())
}

// RegisterEventOperations registers reusable MVC business operations ("events.stats",
// "events.recent", "events.dead_letters", "events.publish", and "events.publish_async")
// so HTTP controllers, CLI commands, and queue workers can invoke them identically.
func (app *App) RegisterEventOperations() {
	app.RegisterOperation("events.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.EventStats(), nil
	})
	app.RegisterOperation("events.recent", func(_ context.Context, a *App, input map[string]any) (any, error) {
		limit, _ := input["limit"].(int)
		if limit <= 0 {
			limit = 25
		}
		pattern, _ := input["pattern"].(string)
		if strings.TrimSpace(pattern) != "" {
			return redactRecordedEvents(a.Events.RecentByPattern(pattern, limit)), nil
		}
		return a.RedactedRecentEvents(limit), nil
	})
	app.RegisterOperation("events.dead_letters", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.RedactedDeadLetters(), nil
	})
	app.RegisterOperation("events.publish", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		source, _ := input["source"].(string)
		payload := input["payload"]
		meta, _ := input["metadata"].(map[string]any)
		rep, err := a.Events.PublishWithReport(ctx, event.Event{
			Name:     name,
			Source:   source,
			Payload:  payload,
			Metadata: meta,
		})
		return rep, err
	})
	app.RegisterOperation("events.publish_async", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		source, _ := input["source"].(string)
		payload := input["payload"]
		meta, _ := input["metadata"].(map[string]any)
		_, rep, err := a.Events.PublishAsyncWithReport(ctx, event.Event{
			Name:     name,
			Source:   source,
			Payload:  payload,
			Metadata: meta,
		})
		return rep, err
	})
}

// MountEventEndpoints mounts authenticated JSON diagnostic endpoints for app.Events
// under basePath (default "/_events") with automatic secret redaction.
func (app *App) MountEventEndpoints(basePath string) {
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/_events"
	}
	authMW := security.RequireAuthMiddleware("/login")

	app.Router.Handle(http.MethodGet, prefix+"/stats", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(app.EventStats())
	}), authMW).Name("events.stats")

	app.Router.Handle(http.MethodGet, prefix+"/recent", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 25
		}
		pattern := strings.TrimSpace(r.URL.Query().Get("pattern"))
		var events []event.RecordedEvent
		if pattern != "" {
			events = redactRecordedEvents(app.Events.RecentByPattern(pattern, limit))
		} else {
			events = app.RedactedRecentEvents(limit)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"events": events,
		})
	}), authMW).Name("events.recent")

	app.Router.Handle(http.MethodGet, prefix+"/dead-letters", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"dead_letters": app.RedactedDeadLetters(),
		})
	}), authMW).Name("events.dead_letters")
}
