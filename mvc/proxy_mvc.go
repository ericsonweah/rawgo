package mvc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/proxy"
)

// configureProxyIntegration composes github.com/ericsonweah/rawgo/primitives/proxy into the MVC App
// using its public API.
//
// MVC-specific defaults:
//   - When APP_ENV != "production" and optsCfg is nil, DestinationPolicy permits loopback,
//     private networks, and arbitrary ports so local development and test upstreams work
//     immediately. In "production", proxy.DefaultDestinationPolicy() remains strictly enforced.
//   - Proxy operational hooks are wired to app.Metrics, app.Logger, and app.Events while
//     preserving any user-supplied Hooks callbacks on optsCfg.
func (app *App) configureProxyIntegration(optsCfg *proxy.Config) error {
	if app == nil {
		return nil
	}

	var cfg proxy.Config
	if optsCfg != nil {
		cfg = *optsCfg
	} else {
		httpAddr := "127.0.0.1:8080"
		if app.Config != nil {
			if v := strings.TrimSpace(app.Config.String("HTTP_ADDR", "127.0.0.1:8080")); v != "" {
				httpAddr = v
			}
		}
		if strings.HasPrefix(httpAddr, ":") {
			httpAddr = "127.0.0.1" + httpAddr
		} else if strings.HasPrefix(httpAddr, "0.0.0.0:") {
			httpAddr = "127.0.0.1:" + strings.TrimPrefix(httpAddr, "0.0.0.0:")
		} else if strings.HasPrefix(httpAddr, "[::]:") {
			httpAddr = "127.0.0.1:" + strings.TrimPrefix(httpAddr, "[::]:")
		}
		defaultTarget := httpAddr
		if !strings.HasPrefix(defaultTarget, "http://") && !strings.HasPrefix(defaultTarget, "https://") {
			defaultTarget = "http://" + defaultTarget
		}
		var err error
		cfg, err = proxy.SingleTargetConfig(defaultTarget)
		if err != nil {
			cfg, _ = proxy.SingleTargetConfig("http://127.0.0.1:8080")
		}
		if app.Config != nil && app.Config.String("APP_ENV", "development") == "production" {
			cfg.DestinationPolicy = proxy.DefaultDestinationPolicy()
			cfg.DestinationPolicy.AllowedHosts = []string{"127.0.0.1", "localhost"}
			cfg.DestinationPolicy.AllowLoopback = true
			cfg.DestinationPolicy.AllowAnyPort = true
		}
	}

	userHooks := cfg.Hooks
	cfg.Hooks = proxy.Hooks{
		OnRequestComplete: func(ev proxy.RequestEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_proxy_requests_total").Inc()
				if ev.UncertainOutcome {
					app.Metrics.Counter("rawgo_proxy_uncertain_outcomes_total").Inc()
				}
			}
			if app.Events != nil {
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:   "proxy.request.completed",
					Source: "proxy",
					Payload: map[string]any{
						"route_id":          ev.RouteID,
						"pool_name":         ev.Pool,
						"backend_id":        ev.BackendID,
						"method":            ev.Method,
						"path":              ev.Path,
						"status":            ev.StatusCode,
						"outcome":           string(ev.Outcome),
						"attempts":          ev.Attempts,
						"uncertain_outcome": ev.UncertainOutcome,
						"upgraded":          ev.IsUpgrade,
					},
				})
			}
			if userHooks.OnRequestComplete != nil {
				userHooks.OnRequestComplete(ev)
			}
		},
		OnRetry: func(ev proxy.RetryEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_proxy_retries_total").Inc()
			}
			if userHooks.OnRetry != nil {
				userHooks.OnRetry(ev)
			}
		},
		OnHealthChange: func(ev proxy.HealthTransitionEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_proxy_health_changes_total").Inc()
			}
			if app.Logger != nil {
				app.Logger.InfoContext(context.Background(), "proxy backend health transition",
					slog.String("pool", ev.Pool),
					slog.String("backend_id", ev.BackendID),
					slog.String("previous", string(ev.Previous)),
					slog.String("current", string(ev.Current)),
					slog.String("reason", ev.Reason),
				)
			}
			if app.Events != nil {
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:   "proxy.health.changed",
					Source: "proxy",
					Payload: map[string]any{
						"pool_name":  ev.Pool,
						"backend_id": ev.BackendID,
						"previous":   string(ev.Previous),
						"current":    string(ev.Current),
						"reason":     ev.Reason,
					},
				})
			}
			if userHooks.OnHealthChange != nil {
				userHooks.OnHealthChange(ev)
			}
		},
		OnDrainChange: func(ev proxy.DrainEvent) {
			if app.Events != nil {
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:   "proxy.drain." + ev.Phase,
					Source: "proxy",
					Payload: map[string]any{
						"pool_name":  ev.Pool,
						"backend_id": ev.BackendID,
						"phase":      ev.Phase,
						"in_flight":  ev.InFlight,
						"reason":     ev.Reason,
					},
				})
			}
			if userHooks.OnDrainChange != nil {
				userHooks.OnDrainChange(ev)
			}
		},
		OnConfigReload: func(ev proxy.ConfigReloadEvent) {
			if app.Events != nil {
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:   "proxy.config.reloaded",
					Source: "proxy",
					Payload: map[string]any{
						"revision": ev.Revision,
						"applied":  ev.Applied,
						"pools":    ev.Pools,
						"routes":   ev.Routes,
					},
				})
			}
			if userHooks.OnConfigReload != nil {
				userHooks.OnConfigReload(ev)
			}
		},
		OnShutdown: userHooks.OnShutdown,
	}

	px, err := proxy.New(cfg)
	if err != nil {
		return err
	}
	app.Proxy = px

	if app.Health != nil {
		app.Health.Register("proxy", func(_ context.Context) error {
			if app.Proxy == nil {
				return errors.New("proxy instance not initialized")
			}
			snap := app.Proxy.Snapshot()
			if snap.State == proxy.StateStopped {
				return errors.New("proxy is stopped")
			}
			for _, p := range snap.Pools {
				if p.TotalBackends > 0 && p.HealthyBackends == 0 {
					return fmt.Errorf("proxy pool %q has 0 healthy backends", p.Name)
				}
			}
			return nil
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue workers
	app.RegisterOperation("proxy.snapshot", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		if a.Proxy == nil {
			return nil, errors.New("mvc: proxy not initialized")
		}
		return a.Proxy.Snapshot(), nil
	})

	app.RegisterOperation("proxy.drain_backend", func(_ context.Context, a *App, input map[string]any) (any, error) {
		poolName, _ := input["pool"].(string)
		backendID, _ := input["backend_id"].(string)
		if err := a.Proxy.DrainBackend(poolName, backendID); err != nil {
			return nil, err
		}
		return map[string]any{"pool": poolName, "backend_id": backendID, "state": string(proxy.BackendDraining)}, nil
	})

	app.RegisterOperation("proxy.undrain_backend", func(_ context.Context, a *App, input map[string]any) (any, error) {
		poolName, _ := input["pool"].(string)
		backendID, _ := input["backend_id"].(string)
		if err := a.Proxy.UndrainBackend(poolName, backendID); err != nil {
			return nil, err
		}
		return map[string]any{"pool": poolName, "backend_id": backendID, "state": string(proxy.BackendHealthy)}, nil
	})

	app.RegisterOperation("proxy.set_backend_health", func(_ context.Context, a *App, input map[string]any) (any, error) {
		poolName, _ := input["pool"].(string)
		backendID, _ := input["backend_id"].(string)
		healthy, _ := input["healthy"].(bool)
		reason, _ := input["reason"].(string)
		if err := a.Proxy.SetBackendHealth(poolName, backendID, healthy, reason); err != nil {
			return nil, err
		}
		return map[string]any{"pool": poolName, "backend_id": backendID, "healthy": healthy}, nil
	})

	app.RegisterOperation("proxy.sync_discovery_pool", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ns, _ := input["namespace"].(string)
		svc, _ := input["service"].(string)
		poolName, _ := input["pool"].(string)
		count, err := a.SyncDiscoveryToProxyPool(ctx, ns, svc, poolName)
		if err != nil {
			return nil, err
		}
		return map[string]any{"pool": poolName, "service": svc, "synced_backends": count}, nil
	})

	return nil
}

// MountProxy mounts app.Proxy onto app.Router under prefix (e.g. "/gateway").
func (app *App) MountProxy(prefix string) {
	if app == nil || app.Router == nil || app.Proxy == nil {
		return
	}
	clean := "/" + strings.Trim(strings.TrimSpace(prefix), "/")
	app.Router.Mount(clean, app.Proxy)
}

// SyncDiscoveryToProxyPool resolves healthy endpoints for service from app.Discovery
// (rawgo-discovery) and atomically updates the target pool in app.Proxy (rawgo-proxy)
// in the MVC composition layer without coupling the two standalone primitives.
func (app *App) SyncDiscoveryToProxyPool(ctx context.Context, namespace, service, poolName string) (int, error) {
	if app == nil || app.Discovery == nil || app.Proxy == nil {
		return 0, errors.New("mvc: discovery and proxy must both be initialized")
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = discovery.DefaultNamespace
	}
	res, err := app.Discovery.Resolve(ctx, discovery.ResolveQuery{
		Namespace: ns,
		Service:   strings.TrimSpace(service),
	})
	if err != nil {
		return 0, err
	}
	backends := make([]proxy.BackendConfig, 0, len(res.Instances))
	for _, inst := range res.Instances {
		addr := strings.TrimSpace(inst.Addr())
		if addr == "" {
			continue
		}
		if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
			scheme := "http"
			if len(inst.Endpoints) > 0 && strings.EqualFold(inst.Endpoints[0].Protocol, "https") {
				scheme = "https"
			}
			addr = scheme + "://" + addr
		}
		w := inst.Weight
		if w <= 0 {
			w = 1
		}
		backends = append(backends, proxy.BackendConfig{
			ID:       inst.InstanceID,
			URL:      addr,
			Weight:   w,
			Draining: inst.Lifecycle == discovery.LifecycleDraining,
			Metadata: inst.Metadata,
		})
	}
	if err := app.Proxy.UpdatePoolBackends(poolName, backends); err != nil {
		return 0, err
	}
	return len(backends), nil
}

// BuildMaglevTable constructs an immutable O(1) Google Maglev consistent-hash lookup table
// (defaulting tableSize to proxy.DefaultMaglevTableSize = 65537 when tableSize <= 0).
func (app *App) BuildMaglevTable(backends []proxy.MaglevBackend, tableSize int) (*proxy.MaglevTable, error) {
	return proxy.BuildMaglevTable(backends, tableSize)
}

// NewProxyOutlierDetector creates a passive statistical Z-score + consecutive-5xx
// proxy.OutlierDetector with panic-threshold protection.
func (app *App) NewProxyOutlierDetector(cfg proxy.OutlierDetectionConfig, initialBackendIDs ...string) *proxy.OutlierDetector {
	return proxy.NewOutlierDetector(cfg, initialBackendIDs...)
}

// NewProxyShadowMirror creates a bounded non-blocking dark-launch proxy.ShadowMirror
// using proxy.DefaultDestinationPolicy() in production when DestinationPolicy is unset.
func (app *App) NewProxyShadowMirror(cfg proxy.ShadowMirrorConfig) (*proxy.ShadowMirror, error) {
	return proxy.NewShadowMirror(cfg)
}
