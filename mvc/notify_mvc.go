package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/router"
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
	app.NotificationInbox = app.Notifications.InboxStore()

	app.Notifications.SetPreferenceProvider(prefStore)
	app.Notifications.SetOutboxStore(outboxStore)

	// Register first-class "in_app" channel that delivers authorized realtime push to the recipient's
	// private user room ("user:<recipientID>") while Dispatcher persists the formatted item in NotificationInbox.
	app.Notifications.RegisterChannel(notify.ChannelFunc{
		ChannelName: "in_app",
		Fn: func(ctx context.Context, n notify.Notification) error {
			recip := strings.TrimSpace(n.RecipientID)
			if recip == "" {
				return notify.ErrInvalidNotification
			}
			topic := "user:" + recip
			payload := map[string]any{
				"id":            n.ID,
				"tenant_id":     n.TenantID,
				"title":         n.Title,
				"body":          n.Body,
				"html_body":     n.HTMLBody,
				"markdown_body": n.MarkdownBody,
				"action_url":    n.ActionURL,
				"category":      n.Category,
				"created_at":    n.CreatedAt,
			}
			if app.Realtime != nil {
				_, _ = app.Realtime.Publish(topic, "notification.in_app", payload)
			}
			if app.LiveEngine != nil {
				app.LiveEngine.BroadcastRoom(ctx, NormalizeRealtimeRoomTopic(topic), "notification.in_app", payload)
			}
			if app.Events != nil {
				ev := app.EnrichEventEnvelopeFromContext(ctx, event.Event{
					Name:    "notify.in_app.delivered",
					Source:  "notify",
					Payload: event.RedactPayload(payload),
					Metadata: map[string]any{
						"broadcast_topic": topic,
						"tenant_id":       n.TenantID,
						"recipient_id":    recip,
					},
				}, event.KindRealtime, event.GuaranteeBestEffort)
				_ = app.Events.Publish(ctx, ev)
			}
			return nil
		},
	})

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
			ev := app.EnrichEventEnvelopeFromContext(context.Background(), event.Event{
				Name:     "notify.attempt.completed",
				Source:   "notify",
				Payload:  meta,
				Metadata: meta,
			}, event.KindOperational, event.GuaranteeBestEffort)
			_ = app.Events.Publish(context.Background(), ev)
		},
		OnFallback: func(tenantID, _ string, fromChannel, toChannel string, reason notify.DecisionReason) {
			app.Metrics.Counter("rawgo_notify_fallbacks_total").Inc()
			meta := map[string]any{
				"tenant_id":    tenantID,
				"from_channel": fromChannel,
				"to_channel":   toChannel,
				"reason":       string(reason),
			}
			ev := app.EnrichEventEnvelopeFromContext(context.Background(), event.Event{
				Name:     "notify.fallback.triggered",
				Source:   "notify",
				Payload:  meta,
				Metadata: meta,
			}, event.KindOperational, event.GuaranteeBestEffort)
			_ = app.Events.Publish(context.Background(), ev)
		},
		OnOverload: func(tenantID, category string, policy notify.OverloadPolicy) {
			app.Metrics.Counter("rawgo_notify_overloads_total").Inc()
		},
	})

	app.RegisterNotificationOperations()
	app.mountRecipientInboxRoutes()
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

// mountRecipientInboxRoutes mounts recipient-authenticated, tenant-isolated in-app notification
// inbox endpoints so each user can only read, mark-read, or dismiss their own notifications.
func (app *App) mountRecipientInboxRoutes() {
	if app == nil || app.Router == nil || app.NotificationInbox == nil {
		return
	}

	resolveRecipient := func(w http.ResponseWriter, r *http.Request) (string, string, bool) {
		uid, tenantID, _, _ := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return "", "", false
		}
		if tenantID == "default" {
			// Check whether items were stored under empty tenant or "default"
			cnt, _ := app.NotificationInbox.UnreadCount("default", uid)
			if cnt == 0 {
				if emptyPage, err := app.NotificationInbox.ListInboxPage("", uid, notify.InboxPageOptions{Limit: 1}); err == nil && emptyPage.TotalCount > 0 {
					tenantID = ""
				}
			}
		}
		return tenantID, uid, true
	}

	app.Router.Get("/api/notifications/inbox", func(w http.ResponseWriter, r *http.Request) {
		tenantID, uid, ok := resolveRecipient(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 25
		}
		page, err := app.NotificationInbox.ListInboxPage(tenantID, uid, notify.InboxPageOptions{
			Limit:            limit,
			Cursor:           strings.TrimSpace(q.Get("cursor")),
			UnreadOnly:       q.Get("unread_only") == "true",
			IncludeDismissed: q.Get("include_dismissed") == "true",
		})
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_CURSOR", Title: "Bad Request", Detail: err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, page)
	}).Name("notify.inbox.index")

	app.Router.Post("/api/notifications/inbox/read-all", func(w http.ResponseWriter, r *http.Request) {
		tenantID, uid, ok := resolveRecipient(w, r)
		if !ok {
			return
		}
		updated, err := app.NotificationInbox.MarkAllRead(tenantID, uid, time.Now().UTC())
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "INBOX_ERROR", Title: "Inbox Error", Detail: err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"marked_read": updated})
	}).Name("notify.inbox.read_all")

	app.Router.Post("/api/notifications/inbox/:id/read", func(w http.ResponseWriter, r *http.Request) {
		tenantID, uid, ok := resolveRecipient(w, r)
		if !ok {
			return
		}
		id := strings.TrimSpace(router.Param(r, "id"))
		changed, err := app.NotificationInbox.MarkRead(tenantID, uid, id, time.Now().UTC())
		if err != nil || !changed {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "NOTIFICATION_NOT_FOUND", Title: "Not Found", Detail: "notification not found for recipient"})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"read": true, "id": id})
	}).Name("notify.inbox.mark_read")

	app.Router.Post("/api/notifications/inbox/:id/dismiss", func(w http.ResponseWriter, r *http.Request) {
		tenantID, uid, ok := resolveRecipient(w, r)
		if !ok {
			return
		}
		id := strings.TrimSpace(router.Param(r, "id"))
		changed, err := app.NotificationInbox.Dismiss(tenantID, uid, id)
		if err != nil || !changed {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "NOTIFICATION_NOT_FOUND", Title: "Not Found", Detail: "notification not found for recipient"})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"dismissed": true, "id": id})
	}).Name("notify.inbox.dismiss")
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
