package mvc

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/redis"
)

// SubscriptionWebhookMVCConfig configures signature-verified SaaS subscription webhook handling on App.
type SubscriptionWebhookMVCConfig struct {
	Provider  string
	Env       payment.Environment
	Secrets   [][]byte
	Tolerance time.Duration
	OnEvent   func(ctx context.Context, ev *payment.NormalizedSubscriptionWebhook) error
}

// HandleSubscriptionWebhookHTTP mounts an HTTP handler on App that verifies Stripe, LemonSqueezy, or
// Deterministic subscription webhooks using primitives/payment, publishes MVC events, and invokes cfg.OnEvent.
func (a *App) HandleSubscriptionWebhookHTTP(cfg SubscriptionWebhookMVCConfig) http.HandlerFunc {
	env := cfg.Env
	if env == "" {
		env = payment.EnvSandbox
	}
	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 5 * time.Minute
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "failed to read webhook body", http.StatusBadRequest)
			return
		}
		ev, err := payment.VerifyAndParseSubscriptionWebhook(cfg.Provider, env, rawBody, r.Header, cfg.Secrets, tol, time.Now().UTC())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if a.Events != nil {
			_ = a.Events.Publish(r.Context(), event.Event{
				Name:    "payment.subscription." + string(ev.State),
				Source:  "payment",
				Payload: ev,
				Metadata: map[string]any{
					"provider_name": ev.ProviderName,
					"event_id":      ev.EventID,
					"tenant_id":     ev.TenantID,
					"plan_code":     ev.PlanCode,
					"state":         string(ev.State),
					"live_mode":     ev.LiveMode,
				},
			})
		}
		if cfg.OnEvent != nil {
			if herr := cfg.OnEvent(r.Context(), ev); herr != nil {
				http.Error(w, herr.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

// ManagedMiniServerLifecycle coordinates online snapshot export/restore and zero-downtime credential
// rotation for a standalone redis.MiniServer composed into an MVC application.
type ManagedMiniServerLifecycle struct {
	Server *redis.MiniServer
}

// NewManagedMiniServerLifecycle wraps srv for reusable MVC operations and health checks.
func (a *App) NewManagedMiniServerLifecycle(name string, srv *redis.MiniServer) *ManagedMiniServerLifecycle {
	if name == "" {
		name = "redis_miniserver"
	}
	if a.Health != nil && srv != nil {
		a.Health.Register(name, func(_ context.Context) error {
			_ = srv.Stats()
			return nil
		})
	}
	m := &ManagedMiniServerLifecycle{Server: srv}
	a.RegisterOperation(name+".snapshot.export", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		path, _ := input["path"].(string)
		sha, sz, err := srv.ExportSnapshotFile(path)
		if err != nil {
			return nil, err
		}
		return map[string]any{"sha256": sha, "size_bytes": sz}, nil
	})
	a.RegisterOperation(name+".auth.rotate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		user, _ := input["username"].(string)
		pass, _ := input["password"].(string)
		graceSec, _ := input["grace_seconds"].(int)
		ver := srv.RotateCredentials(user, pass, "", time.Duration(graceSec)*time.Second)
		return map[string]any{"credential_version": ver, "stats": srv.Stats()}, nil
	})
	return m
}
