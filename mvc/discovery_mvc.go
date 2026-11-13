package mvc

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/microservice"
)

func (app *App) configureDiscoveryIntegration() error {
	if app == nil {
		return nil
	}
	appName := "rawgo-mvc"
	if app.Config != nil {
		appName = app.Config.String("APP_NAME", "rawgo-mvc")
	}

	reg, err := discovery.NewRegistry(discovery.RegistryConfig{
		Hooks: discovery.Hooks{
			OnLifecycleChange: func(ev discovery.LifecycleTransition) {
				if app.Metrics != nil {
					app.Metrics.Counter("rawgo_discovery_lifecycle_events_total").Inc()
				}
				var ns, svc, id string
				if ev.Current != nil {
					ns, svc, id = ev.Current.Namespace, ev.Current.Service, ev.Current.InstanceID
				} else if ev.Previous != nil {
					ns, svc, id = ev.Previous.Namespace, ev.Previous.Service, ev.Previous.InstanceID
				}
				if app.Logger != nil {
					app.Logger.InfoContext(context.Background(), "discovery lifecycle transition",
						slog.String("reason", ev.Reason),
						slog.String("namespace", ns),
						slog.String("service", svc),
						slog.String("instance_id", id),
						slog.Uint64("revision", ev.Revision),
					)
				}
				if app.Events != nil {
					_ = app.Events.Publish(context.Background(), event.Event{
						Name:   "discovery." + ev.Reason,
						Source: "discovery",
						Payload: map[string]any{
							"reason":      ev.Reason,
							"namespace":   ns,
							"service":     svc,
							"instance_id": id,
							"revision":    ev.Revision,
							"registry_id": ev.RegistryID,
						},
					})
				}
			},
			OnLeaseExpired: func(inst discovery.Instance) {
				if app.Metrics != nil {
					app.Metrics.Counter("rawgo_discovery_expiries_total").Inc()
				}
				if app.Events != nil {
					_ = app.Events.Publish(context.Background(), event.Event{
						Name:   "discovery.lease_expired",
						Source: "discovery",
						Payload: map[string]any{
							"namespace":   inst.Namespace,
							"service":     inst.Service,
							"instance_id": inst.InstanceID,
							"generation":  inst.Generation,
						},
					})
				}
			},
			OnResolve: func(_, _ string, _ int, _ time.Duration, err error) {
				if app.Metrics != nil {
					app.Metrics.Counter("rawgo_discovery_resolves_total").Inc()
					if err != nil && !errors.Is(err, discovery.ErrNoEligibleEndpoints) {
						app.Metrics.Counter("rawgo_discovery_resolve_errors_total").Inc()
					}
				}
			},
		},
	})
	if err != nil {
		return err
	}
	app.Discovery = reg

	cacheRes, err := discovery.NewCachingResolver(reg, discovery.DefaultCacheConfig())
	if err != nil {
		return err
	}
	app.DiscoveryCache = cacheRes

	agent, err := discovery.NewAgent(discovery.DefaultAgentConfig(reg, appName))
	if err != nil {
		return err
	}
	app.DiscoveryAgent = agent

	srv, err := discovery.NewServer(discovery.ServerConfig{
		Registry: reg,
	})
	if err != nil {
		return err
	}
	app.DiscoveryServer = srv

	if app.Health != nil {
		app.Health.Register("discovery", func(_ context.Context) error {
			if app.Discovery == nil {
				return errors.New("discovery registry not initialized")
			}
			return nil
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue workers
	app.RegisterOperation("discovery.register", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ns, _ := input["namespace"].(string)
		svc, _ := input["service"].(string)
		id, _ := input["instance_id"].(string)
		addr, _ := input["address"].(string)
		proto, _ := input["protocol"].(string)
		version, _ := input["version"].(string)
		zone, _ := input["zone"].(string)
		owner, _ := input["owner_id"].(string)
		return a.Discovery.Register(ctx, discovery.RegisterRequest{
			OwnerID: owner,
			Instance: discovery.Instance{
				Namespace:  ns,
				Service:    svc,
				InstanceID: id,
				Version:    version,
				Zone:       zone,
				Endpoints: []discovery.Endpoint{
					{Name: "default", Protocol: proto, Address: addr},
				},
			},
		})
	})

	app.RegisterOperation("discovery.drain", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ns, _ := input["namespace"].(string)
		svc, _ := input["service"].(string)
		id, _ := input["instance_id"].(string)
		lease, _ := input["lease_id"].(string)
		return a.Discovery.SetLifecycle(ctx, ns, svc, id, lease, discovery.LifecycleDraining)
	})

	app.RegisterOperation("discovery.deregister", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ns, _ := input["namespace"].(string)
		svc, _ := input["service"].(string)
		id, _ := input["instance_id"].(string)
		lease, _ := input["lease_id"].(string)
		owner, _ := input["owner_id"].(string)
		return a.Discovery.Deregister(ctx, discovery.DeregisterRequest{
			Namespace:  ns,
			Service:    svc,
			InstanceID: id,
			LeaseID:    lease,
			OwnerID:    owner,
		})
	})

	app.RegisterOperation("discovery.resolve", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ns, _ := input["namespace"].(string)
		svc, _ := input["service"].(string)
		zone, _ := input["zone"].(string)
		version, _ := input["version"].(string)
		return a.Discovery.Resolve(ctx, discovery.ResolveQuery{
			Namespace: ns,
			Service:   svc,
			Zone:      zone,
			Version:   version,
		})
	})

	app.RegisterOperation("discovery.services", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ns, _ := input["namespace"].(string)
		return a.Discovery.ListServices(ctx, discovery.ListServicesQuery{Namespace: ns})
	})

	app.RegisterOperation("discovery.metrics", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.Discovery.MetricsSnapshot(), nil
	})

	return nil
}

// MountDiscoveryEndpoints mounts the discovery HTTP control plane onto app.Router under basePath.
func (app *App) MountDiscoveryEndpoints(basePath string) {
	if app == nil || app.Router == nil || app.DiscoveryServer == nil {
		return
	}
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/api/discovery"
	}
	app.Router.Mount(prefix, app.DiscoveryServer)
}

// MicroserviceDiscoveryBridge adapts a standalone discovery.Resolver into a microservice.Resolver
// in the MVC composition layer without coupling primitives/discovery and primitives/microservice.
type MicroserviceDiscoveryBridge struct {
	Resolver  discovery.Resolver
	Namespace string
}

// NewMicroserviceDiscoveryBridge creates a bridge resolving microservice endpoints from r.
func NewMicroserviceDiscoveryBridge(r discovery.Resolver, namespace string) *MicroserviceDiscoveryBridge {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = discovery.DefaultNamespace
	}
	return &MicroserviceDiscoveryBridge{
		Resolver:  r,
		Namespace: ns,
	}
}

// Resolve implements microservice.Resolver using discovery.Resolver.
func (b *MicroserviceDiscoveryBridge) Resolve(ctx context.Context, serviceName string) ([]*microservice.EndpointInstance, error) {
	res, err := b.Resolver.Resolve(ctx, discovery.ResolveQuery{
		Namespace: b.Namespace,
		Service:   serviceName,
	})
	if err != nil {
		if errors.Is(err, discovery.ErrNoEligibleEndpoints) {
			return nil, microservice.ErrNoHealthyEndpoints
		}
		return nil, err
	}
	out := make([]*microservice.EndpointInstance, 0, len(res.Instances))
	for _, inst := range res.Instances {
		out = append(out, &microservice.EndpointInstance{
			ID:            inst.InstanceID,
			ServiceName:   inst.Service,
			Version:       inst.Version,
			Addr:          inst.Addr(),
			Weight:        inst.Weight,
			Healthy:       inst.Eligible,
			Zone:          inst.Zone,
			Metadata:      inst.Metadata,
			LastHeartbeat: inst.RenewedAt,
			TTL:           inst.TTL,
		})
	}
	return out, nil
}
