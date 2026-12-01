package mvc

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/pwa"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func (app *App) registerPWATemplateFuncs(funcs template.FuncMap) {
	funcs["pwaHead"] = func(nonce ...string) template.HTML {
		if app == nil || app.PWA == nil {
			return ""
		}
		n := ""
		if len(nonce) > 0 {
			n = nonce[0]
		}
		return template.HTML(app.PWA.HeadHTML(n))
	}
	funcs["pwaStatusWidget"] = func() template.HTML {
		if app == nil || app.PWA == nil {
			return ""
		}
		return template.HTML(app.PWA.StatusWidgetHTML())
	}
}

func deriveDeterministicVAPIDKeys(secret []byte) (pwa.VAPIDKeys, error) {
	seed := sha256.Sum256(append(append([]byte(nil), secret...), []byte(":rawgo-mvc-pwa-vapid-v1")...))
	priv, err := ecdh.P256().NewPrivateKey(seed[:])
	if err != nil {
		return pwa.GenerateVAPIDKeys()
	}
	return pwa.VAPIDKeys{
		PublicKey:  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv.Bytes()),
	}, nil
}

func (app *App) configurePWAIntegration(customCfg *pwa.Config, secretBytes []byte) error {
	appName := app.Config.String("APP_NAME", "RawGo Application")
	var cfg pwa.Config
	if customCfg != nil {
		cfg = *customCfg
	}
	if strings.TrimSpace(cfg.Namespace) == "" {
		cfg.Namespace = "rawgo-mvc"
	}
	if strings.TrimSpace(cfg.AppVersion) == "" {
		cfg.AppVersion = app.Config.String("APP_VERSION", "v0.1.0")
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		cfg.Endpoint = "/_pwa"
	}
	if strings.TrimSpace(cfg.Manifest.Name) == "" {
		cfg.Manifest.Name = appName
	}
	if customCfg == nil {
		cfg.ServiceWorker.Enabled = true
		cfg.ServiceWorker.ActivationPolicy = pwa.ActivationPrompt
		cfg.Outbox.Enabled = true
		cfg.Outbox.ClearOnLogout = true
		if len(cfg.Outbox.Operations) == 0 {
			cfg.Outbox.Operations = []pwa.OutboxOperationSpec{
				{
					Name:           "mvc.outbox.submit",
					Method:         http.MethodPost,
					PathPrefix:     "/api/",
					RequireAuth:    false,
					ConflictPolicy: pwa.ConflictManual,
				},
			}
		}
		cfg.Push.Enabled = true
		cfg.Push.AllowLoopbackPushTest = app.Config.String("APP_ENV", "") != "production"
	}
	if cfg.Outbox.StoragePath == "" && app.DataDir != "" {
		cfg.Outbox.StoragePath = filepath.Join(app.DataDir, "pwa", "outbox_receipts.json")
	}
	if cfg.Push.Enabled {
		if cfg.Push.StoragePath == "" && app.DataDir != "" {
			cfg.Push.StoragePath = filepath.Join(app.DataDir, "pwa", "push_subscriptions.json")
		}
		if strings.TrimSpace(cfg.Push.VAPIDSubject) == "" {
			from := app.Config.String("SMTP_FROM", "admin@rawgo.local")
			if !strings.HasPrefix(from, "mailto:") && !strings.HasPrefix(from, "https://") {
				from = "mailto:" + from
			}
			cfg.Push.VAPIDSubject = from
		}
		if strings.TrimSpace(cfg.Push.VAPIDKeys.PrivateKey) == "" {
			keys, err := deriveDeterministicVAPIDKeys(secretBytes)
			if err != nil {
				return err
			}
			cfg.Push.VAPIDKeys = keys
		}
	}

	if cfg.ExtractPrincipal == nil {
		cfg.ExtractPrincipal = func(r *http.Request) string {
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.ID != "" {
				return sp.ID
			}
			if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
				return sess.UserID()
			}
			return "anon"
		}
	}
	if cfg.ExtractEpoch == nil {
		var epochCache atomic.Pointer[map[string]string]
		var epochMu sync.Mutex
		resolveUserEpoch := func(id string) string {
			if m := epochCache.Load(); m != nil {
				if v, ok := (*m)[id]; ok {
					return v
				}
			}
			ep := "user:" + id
			epochMu.Lock()
			cur := epochCache.Load()
			curLen := 0
			if cur != nil {
				if v, ok := (*cur)[id]; ok {
					epochMu.Unlock()
					return v
				}
				curLen = len(*cur)
			}
			if curLen < 4096 {
				nextMap := make(map[string]string, curLen+8)
				if cur != nil {
					for k, v := range *cur {
						nextMap[k] = v
					}
				}
				nextMap[id] = ep
				epochCache.Store(&nextMap)
			}
			epochMu.Unlock()
			return ep
		}
		cfg.ExtractEpoch = func(r *http.Request) string {
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.ID != "" {
				return resolveUserEpoch(sp.ID)
			}
			if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
				return resolveUserEpoch(sess.UserID())
			}
			return "guest"
		}
	}
	if cfg.ExtractCSRFToken == nil {
		cfg.ExtractCSRFToken = func(r *http.Request) string {
			return security.CSRFTokenFromContext(r.Context())
		}
	}
	if cfg.VerifyCSRF == nil {
		cfg.VerifyCSRF = func(r *http.Request) bool {
			expected := security.CSRFTokenFromContext(r.Context())
			if expected == "" {
				return true
			}
			provided := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
			if provided == "" {
				provided = strings.TrimSpace(r.FormValue("_csrf"))
			}
			return app.CSRF.VerifyTokens(expected, provided)
		}
	}

	userDiagHook := cfg.Hooks.OnDiagnostic
	cfg.Hooks.OnDiagnostic = func(ev pwa.DiagnosticEvent) {
		if userDiagHook != nil {
			userDiagHook(ev)
		}
		app.Metrics.Counter("rawgo_pwa_diagnostics_total").Inc()
		app.Metrics.Counter(fmt.Sprintf("rawgo_pwa_events_by_type_total{category=%q,type=%q}", ev.Category, ev.Type)).Inc()
		app.Logger.InfoContext(context.Background(), "pwa diagnostic event",
			slog.String("category", ev.Category),
			slog.String("type", ev.Type),
			slog.String("message", ev.Message),
		)
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "pwa." + ev.Category + "." + ev.Type,
			Source: "pwa",
			Payload: map[string]any{
				"category": ev.Category,
				"type":     ev.Type,
				"message":  ev.Message,
				"version":  ev.Version,
				"metadata": ev.Metadata,
			},
		})
	}

	eng, err := pwa.NewEngine(cfg)
	if err != nil {
		return err
	}
	app.PWA = eng

	// Register "pwa-push" notification channel on app.Notifications
	if app.Notifications != nil && eng.Push != nil {
		app.Notifications.RegisterChannel(notify.ChannelFunc{
			ChannelName: "pwa-push",
			Fn: func(ctx context.Context, n notify.Notification) error {
				principalID := strings.TrimSpace(n.RecipientID)
				if principalID == "" {
					principalID = strings.TrimSpace(n.RecipientAddress)
				}
				if principalID == "" {
					return errors.New("mvc/pwa: recipient_id is required for pwa-push notification channel")
				}
				urlTarget := "/"
				if u, ok := n.Metadata["url"]; ok && strings.TrimSpace(u) != "" {
					urlTarget = strings.TrimSpace(u)
				}
				_, err := eng.Push.SendToPrincipal(ctx, principalID, pwa.PushMessage{
					Title: n.Title,
					Body:  n.Body,
					URL:   urlTarget,
					Tag:   n.IdempotencyKey,
				})
				return err
			},
		})
	}

	// Register reusable MVC operations for HTTP, CLI, and background jobs
	app.RegisterOperation("pwa.manifest", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		m := a.PWA.Manifest()
		return map[string]any{
			"manifest":       m,
			"installability": pwa.AuditInstallability(m),
			"build_hash":     a.PWA.BuildHash(),
		}, nil
	})

	app.RegisterOperation("pwa.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return map[string]any{
			"stats":       a.PWA.Stats(),
			"diagnostics": a.PWA.RecentDiagnostics(),
		}, nil
	})

	app.RegisterOperation("pwa.outbox.lookup", func(_ context.Context, a *App, input map[string]any) (any, error) {
		principalID, _ := input["principal_id"].(string)
		operationID, _ := input["operation_id"].(string)
		if strings.TrimSpace(operationID) == "" {
			return nil, errors.New("mvc/pwa: operation_id is required")
		}
		rec, ok := a.PWA.Outbox.LookupReceipt(principalID, operationID)
		return map[string]any{
			"known":   ok,
			"receipt": rec,
		}, nil
	})

	app.RegisterOperation("pwa.push.send", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if a.PWA.Push == nil {
			return nil, errors.New("mvc/pwa: web push is not enabled")
		}
		principalID, _ := input["principal_id"].(string)
		title, _ := input["title"].(string)
		body, _ := input["body"].(string)
		targetURL, _ := input["url"].(string)
		if strings.TrimSpace(principalID) == "" {
			return nil, errors.New("mvc/pwa: principal_id is required")
		}
		if strings.TrimSpace(title) == "" {
			title = a.Config.String("APP_NAME", "RawGo Notification")
		}
		if strings.TrimSpace(targetURL) == "" {
			targetURL = "/"
		}
		results, err := a.PWA.Push.SendToPrincipal(ctx, principalID, pwa.PushMessage{
			Title: title,
			Body:  body,
			URL:   targetURL,
		})
		return map[string]any{
			"results": results,
		}, err
	})

	app.RegisterOperation("pwa.recover", func(_ context.Context, a *App, input map[string]any) (any, error) {
		active, _ := input["kill_switch"].(bool)
		a.PWA.SetKillSwitch(active)
		return map[string]any{
			"kill_switch_active": a.PWA.IsKillSwitchActive(),
		}, nil
	})

	return nil
}
