package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/push"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// ReconcileAction classifies the recommended browser subscription action on page revisit.
type ReconcileAction string

const (
	ReconcileActionHealthy     ReconcileAction = "healthy"
	ReconcileActionResubscribe ReconcileAction = "resubscribe"
	ReconcileActionUnsubscribe ReconcileAction = "unsubscribe"
)

// ReconcileDecision reports the server-side evaluation of a browser's current subscription state.
type ReconcileDecision struct {
	Action            ReconcileAction `json:"action"`
	ShouldResubscribe bool            `json:"should_resubscribe"`
	Reason            string          `json:"reason"`
}

// MVCSubscriptionRegistry manages authenticated user/tenant Web Push subscriptions
// in the MVC composition layer while keeping persistence outside the standalone
// github.com/ericsonweah/rawgo/primitives/push module.
type MVCSubscriptionRegistry struct {
	mu      sync.RWMutex
	records map[string]push.Subscription // key: endpoint
}

// NewMVCSubscriptionRegistry creates a concurrency-safe subscription registry.
func NewMVCSubscriptionRegistry() *MVCSubscriptionRegistry {
	return &MVCSubscriptionRegistry{
		records: make(map[string]push.Subscription),
	}
}

// Upsert validates and stores a subscription bound to its UserID and TenantID.
// If an existing subscription shares the same UserID, TenantID, and DeviceID, it is replaced.
func (r *MVCSubscriptionRegistry) Upsert(sub push.Subscription) (push.Subscription, bool, error) {
	now := time.Now().UTC()
	sub.UserID = strings.TrimSpace(sub.UserID)
	sub.TenantID = strings.TrimSpace(sub.TenantID)
	if sub.TenantID == "" {
		sub.TenantID = "default"
	}
	if sub.UserID == "" {
		return push.Subscription{}, false, errors.New("mvc/push: authenticated user_id is required")
	}
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now
	if err := sub.Normalize(now); err != nil {
		return push.Subscription{}, false, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	replaced := false
	if existing, ok := r.records[sub.Endpoint]; ok {
		if existing.UserID != sub.UserID || existing.TenantID != sub.TenantID {
			return push.Subscription{}, false, errors.New("mvc/push: endpoint already bound to a different principal")
		}
		sub.CreatedAt = existing.CreatedAt
		replaced = true
	}
	if sub.DeviceID != "" {
		for ep, existing := range r.records {
			if ep != sub.Endpoint && existing.UserID == sub.UserID && existing.TenantID == sub.TenantID && existing.DeviceID == sub.DeviceID {
				delete(r.records, ep)
				replaced = true
			}
		}
	}
	r.records[sub.Endpoint] = sub.Clone()
	return sub.Clone(), replaced, nil
}

// Remove deletes a subscription owned by (tenantID, userID) matching endpoint.
func (r *MVCSubscriptionRegistry) Remove(tenantID, userID, endpoint string) bool {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	userID = strings.TrimSpace(userID)
	endpoint = strings.TrimSpace(endpoint)

	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.records[endpoint]
	if !ok || existing.UserID != userID || existing.TenantID != tenantID {
		return false
	}
	delete(r.records, endpoint)
	return true
}

// RemoveByEndpoint deletes a subscription by endpoint (used by automatic stale cleanup hooks).
func (r *MVCSubscriptionRegistry) RemoveByEndpoint(endpoint string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.records[endpoint]; !ok {
		return false
	}
	delete(r.records, endpoint)
	return true
}

// ListForUser returns cloned active subscriptions for (tenantID, userID), pruning expired entries.
func (r *MVCSubscriptionRegistry) ListForUser(tenantID, userID string) []push.Subscription {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	userID = strings.TrimSpace(userID)
	now := time.Now().UTC()

	r.mu.Lock()
	defer r.mu.Unlock()
	var out []push.Subscription
	for ep, sub := range r.records {
		if sub.ExpirationTime != nil && *sub.ExpirationTime > 0 && now.UnixMilli() >= *sub.ExpirationTime {
			delete(r.records, ep)
			continue
		}
		if sub.TenantID == tenantID && sub.UserID == userID {
			out = append(out, sub.Clone())
		}
	}
	return out
}

func deriveDeterministicVAPIDKey(secret []byte, keyID string) (*push.VAPIDKey, error) {
	scalar, err := security.DeriveKey(secret, "rawgo-mvc-push-vapid-p256", 32)
	if err != nil {
		return nil, err
	}
	return push.NewVAPIDKeyFromScalar(scalar, keyID)
}

func (app *App) configurePushIntegration(secretBytes []byte, prevSecretBytes [][]byte) error {
	subject := strings.TrimSpace(app.Config.String("VAPID_SUBJECT", ""))
	if subject == "" {
		subject = "mailto:push@rawgo.local"
	}

	var activeKey *push.VAPIDKey
	var err error
	if explicitPriv := strings.TrimSpace(app.Config.String("VAPID_PRIVATE_KEY", "")); explicitPriv != "" {
		activeKey, err = push.ParseVAPIDKeys(explicitPriv, "", "")
		if err != nil {
			return fmt.Errorf("mvc: invalid VAPID_PRIVATE_KEY: %w", err)
		}
	} else {
		activeKey, err = deriveDeterministicVAPIDKey(secretBytes, "")
		if err != nil {
			return fmt.Errorf("mvc: derive VAPID key: %w", err)
		}
	}

	var historical []*push.VAPIDKey
	for _, prevSec := range prevSecretBytes {
		if len(prevSec) == 0 {
			continue
		}
		if prevKey, err := deriveDeterministicVAPIDKey(prevSec, ""); err == nil && prevKey.KeyID() != activeKey.KeyID() {
			historical = append(historical, prevKey)
		}
	}
	keyRing, err := push.NewVAPIDKeyRing(activeKey, historical...)
	if err != nil {
		return err
	}

	destPolicy := push.DefaultDestinationPolicy()
	env := strings.ToLower(strings.TrimSpace(app.Config.String("APP_ENV", "")))
	if env == "test" || env == "testing" || app.Config.String("PUSH_ALLOW_LOOPBACK", "") == "true" {
		destPolicy = push.NewLoopbackTestDestinationPolicy(false, nil)
	}

	registry := NewMVCSubscriptionRegistry()
	app.PushKeyRing = keyRing
	app.PushSubscriptions = registry

	senderCfg := push.SenderConfig{
		VAPIDKeyRing:      keyRing,
		VAPIDSubject:      subject,
		DestinationPolicy: destPolicy,
		Hooks: push.ObservabilityHooks{
			OnResult: func(ev push.ResultEvent) {
				res := ev.Result
				app.Metrics.Counter("rawgo_push_attempts_total").Inc()
				app.Metrics.Counter(fmt.Sprintf("rawgo_push_outcomes_total{status=%q}", res.Outcome)).Inc()
				evName := "push.sent"
				if res.Outcome != push.OutcomeAccepted {
					evName = "push.failed"
				}
				meta := map[string]any{
					"status":                  string(res.Outcome),
					"http_status":             res.StatusCode,
					"redacted_endpoint":       res.RedactedEndpoint,
					"subscription_fingerprint": res.SubscriptionFingerprint,
					"subscription_id":         res.SubscriptionID,
					"vapid_key_id":            res.VAPIDKeyID,
					"attempts":                res.Attempts,
					"stale":                   res.ShouldDeleteSubscription,
					"duration_ms":             float64(res.Duration.Microseconds()) / 1000.0,
				}
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:     evName,
					Source:   "push",
					Payload:  meta,
					Metadata: meta,
				})
			},
		},
		SubscriptionHook: push.SubscriptionLifecycleHook{
			OnStaleSubscription: func(ctx context.Context, sub push.Subscription, res push.DeliveryResult) {
				if ctx == nil {
					ctx = context.Background()
				}
				registry.RemoveByEndpoint(sub.Endpoint)
				app.Metrics.Counter("rawgo_push_stale_removed_total").Inc()
				meta := map[string]any{
					"subscription_fingerprint": res.SubscriptionFingerprint,
					"redacted_endpoint":        res.RedactedEndpoint,
					"user_id":                  sub.UserID,
					"tenant_id":                sub.TenantID,
					"http_status":              res.StatusCode,
				}
				_ = app.Events.Publish(ctx, event.Event{
					Name:     "push.stale_subscription",
					Source:   "push",
					Payload:  meta,
					Metadata: meta,
				})
			},
		},
	}

	sender, err := push.NewSender(senderCfg)
	if err != nil {
		return err
	}
	app.Push = sender

	// Register "push" delivery channel on app.Notifications via public APIs
	if app.Notifications != nil {
		_ = app.Notifications.ReplaceHandler(notify.ChannelConfig{
			Name:               "push",
			Enabled:            true,
			RequireDestination: false,
			Handler: notify.HandlerFunc{
				ChannelName: "push",
				Fn: func(ctx context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
					tenantID := strings.TrimSpace(env.TenantID)
					if tenantID == "" {
						tenantID = "default"
					}
					subs := registry.ListForUser(tenantID, env.RecipientID)
					if len(subs) == 0 {
						nonRetry := false
						return notify.HandlerResult{
							Retryable: &nonRetry,
						}, errors.New("mvc/push: no active web push subscriptions for recipient")
					}
					payload := push.WebPushNotificationPayload{
						Title:     env.Title,
						Body:      env.Body,
						ActionURL: env.ActionURL,
						Tag:       env.Category,
						Timestamp: env.DispatchedAt.UnixMilli(),
					}
					rawPayload, err := payload.NormalizeAndValidate(false)
					if err != nil {
						nonRetry := false
						return notify.HandlerResult{
							Retryable: &nonRetry,
						}, err
					}
					urgency := push.UrgencyNormal
					if env.Priority == notify.PriorityUrgent || env.Priority == notify.PriorityHigh {
						urgency = push.UrgencyHigh
					} else if env.Priority == notify.PriorityLow {
						urgency = push.UrgencyLow
					}
					report := app.Push.SendBulk(ctx, subs, push.Message{
						Payload: rawPayload,
						TTL:     3600,
						TTLSet:  true,
						Urgency: urgency,
					})
					if report.AcceptedCount > 0 {
						return notify.HandlerResult{
							ProviderMessageID: fmt.Sprintf("accepted:%d/%d", report.AcceptedCount, report.TotalTargets),
						}, nil
					}
					if report.UncertainCount > 0 {
						nonRetry := false
						return notify.HandlerResult{
							Retryable: &nonRetry,
						}, fmt.Errorf("%w: web push post-transmission outcome uncertain", notify.ErrUncertainDelivery)
					}
					retryable := true
					return notify.HandlerResult{
						Retryable: &retryable,
					}, errors.New("mvc/push: all web push targets failed")
				},
			},
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue jobs
	app.RegisterOperation("push.vapid_public_key", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		active := a.PushKeyRing.Primary()
		return map[string]any{
			"key_id":                 active.KeyID(),
			"application_server_key": active.PublicKeyBase64URL(),
			"subject":                subject,
		}, nil
	})

	app.RegisterOperation("push.subscribe", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		userID, _ := input["user_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		deviceID, _ := input["device_id"].(string)
		endpoint, _ := input["endpoint"].(string)
		p256dh, _ := input["p256dh"].(string)
		authSecret, _ := input["auth"].(string)

		if rawJSON, ok := input["subscription_json"].(string); ok && strings.TrimSpace(rawJSON) != "" {
			parsed, err := push.ParseSubscriptionJSON([]byte(rawJSON))
			if err != nil {
				return nil, err
			}
			parsed.UserID = userID
			parsed.TenantID = tenantID
			if deviceID != "" {
				parsed.DeviceID = deviceID
			}
			if parsed.VAPIDKeyID == "" {
				parsed.VAPIDKeyID = a.PushKeyRing.Primary().KeyID()
			}
			stored, replaced, err := a.PushSubscriptions.Upsert(parsed)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"subscription": stored.String(),
				"replaced":     replaced,
			}, nil
		}

		sub := push.Subscription{
			Endpoint: endpoint,
			Keys: push.SubscriptionKeys{
				P256DH: p256dh,
				Auth:   authSecret,
			},
			UserID:     userID,
			TenantID:   tenantID,
			DeviceID:   deviceID,
			VAPIDKeyID: a.PushKeyRing.Primary().KeyID(),
		}
		stored, replaced, err := a.PushSubscriptions.Upsert(sub)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"subscription": stored.String(),
			"replaced":     replaced,
		}, nil
	})

	app.RegisterOperation("push.unsubscribe", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		userID, _ := input["user_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		endpoint, _ := input["endpoint"].(string)
		removed := a.PushSubscriptions.Remove(tenantID, userID, endpoint)
		return map[string]any{"removed": removed}, nil
	})

	app.RegisterOperation("push.reconcile", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		userID, _ := input["user_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		permission, _ := input["permission"].(string)
		if permission == "" {
			permission = "granted"
		}
		if permission == "denied" {
			return ReconcileDecision{
				Action:            ReconcileActionUnsubscribe,
				ShouldResubscribe: false,
				Reason:            "browser notification permission denied",
			}, nil
		}
		var browserSub *push.Subscription
		if rawSub, ok := input["subscription"].(push.Subscription); ok {
			cp := rawSub.Clone()
			browserSub = &cp
		} else if rawJSON, ok := input["subscription_json"].(string); ok && strings.TrimSpace(rawJSON) != "" {
			parsed, err := push.ParseSubscriptionJSON([]byte(rawJSON))
			if err != nil {
				return nil, err
			}
			browserSub = &parsed
		}
		if browserSub == nil {
			return ReconcileDecision{
				Action:            ReconcileActionResubscribe,
				ShouldResubscribe: true,
				Reason:            "no active browser subscription present",
			}, nil
		}
		existing := a.PushSubscriptions.ListForUser(tenantID, userID)
		var storedRef *push.Subscription
		for i := range existing {
			if existing[i].Endpoint == browserSub.Endpoint {
				storedRef = &existing[i]
				break
			}
		}
		if storedRef == nil {
			return ReconcileDecision{
				Action:            ReconcileActionResubscribe,
				ShouldResubscribe: true,
				Reason:            "subscription not registered on server",
			}, nil
		}
		if _, err := a.PushKeyRing.ResolveKey(*storedRef, storedRef.VAPIDKeyID); err != nil {
			return ReconcileDecision{
				Action:            ReconcileActionResubscribe,
				ShouldResubscribe: true,
				Reason:            err.Error(),
			}, nil
		}
		return ReconcileDecision{
			Action:            ReconcileActionHealthy,
			ShouldResubscribe: false,
			Reason:            "subscription active and VAPID key verified",
		}, nil
	})

	app.RegisterOperation("push.send", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		userID, _ := input["user_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		title, _ := input["title"].(string)
		body, _ := input["body"].(string)
		urlStr, _ := input["url"].(string)
		topic, _ := input["topic"].(string)
		urgencyStr, _ := input["urgency"].(string)

		subs := a.PushSubscriptions.ListForUser(tenantID, userID)
		if len(subs) == 0 {
			return nil, errors.New("mvc/push: no active subscriptions for recipient")
		}
		wpPayload := push.WebPushNotificationPayload{
			Title:     title,
			Body:      body,
			ActionURL: urlStr,
			Timestamp: time.Now().UTC().UnixMilli(),
		}
		payloadBytes, err := wpPayload.NormalizeAndValidate(false)
		if err != nil {
			return nil, err
		}
		if rawData, ok := input["raw_payload"].([]byte); ok && len(rawData) > 0 {
			payloadBytes = rawData
		} else if rawMap, ok := input["payload"].(map[string]any); ok {
			if b, err := json.Marshal(rawMap); err == nil {
				payloadBytes = b
			}
		}
		msg := push.Message{
			Payload: payloadBytes,
			TTL:     3600,
			TTLSet:  true,
			Urgency: push.Urgency(urgencyStr),
			Topic:   topic,
		}
		report := a.Push.SendBulk(ctx, subs, msg)
		return report, nil
	})

	app.RegisterOperation("push.metrics", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		return a.Push.Metrics(), nil
	})

	return nil
}
