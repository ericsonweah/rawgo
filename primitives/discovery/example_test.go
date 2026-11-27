package discovery_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/discovery"
)

// Example_localRegistry demonstrates an ordinary Go application using the
// process-local Registry directly without MVC or network servers.
func Example_localRegistry() {
	ctx := context.Background()
	reg, err := discovery.NewRegistry()
	if err != nil {
		panic(err)
	}
	defer reg.Shutdown(ctx)

	regRes, err := reg.Register(ctx, discovery.RegisterRequest{
		OwnerID:    "checkout-proc-1",
		Generation: 1,
		TTL:        30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "checkout",
			InstanceID: "chk-1",
			Version:    "v1.2.0",
			Zone:       "us-east-1a",
			Endpoints: []discovery.Endpoint{
				{Name: "http", Protocol: "http", Address: "http://10.10.1.15:8080"},
			},
			Metadata: map[string]string{"tier": "edge"},
		},
	})
	if err != nil {
		panic(err)
	}

	resolved, err := reg.Resolve(ctx, discovery.ResolveQuery{
		Namespace: "prod",
		Service:   "checkout",
		Zone:      "us-east-1a",
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("service=%s eligible=%d addr=%s gen=%d source=%s\n",
		resolved.Service, len(resolved.Instances), resolved.Instances[0].Addr(),
		regRes.Generation, resolved.Freshness.Source)
	// Output:
	// service=checkout eligible=1 addr=http://10.10.1.15:8080 gen=1 source=authoritative
}

// Example_networkedClientAndServer demonstrates separate services registering
// and discovering endpoints over the authenticated HTTP control plane.
func Example_networkedClientAndServer() {
	ctx := context.Background()
	reg, _ := discovery.NewRegistry()
	defer reg.Shutdown(ctx)

	auth, _ := discovery.NewTokenAuthenticator(map[string]discovery.Principal{
		"svc-registrar-secret": {
			ID:                "payments-node-1",
			Roles:             []string{discovery.RoleRegistrar, discovery.RoleReader},
			AllowedNamespaces: []string{"prod"},
			AllowedServices:   []string{"payments"},
		},
	})
	srv, _ := discovery.NewServer(discovery.ServerConfig{
		Registry:      reg,
		Authenticator: auth,
		RequireAuth:   true,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	client, _ := discovery.NewClient(discovery.ClientConfig{
		BaseURL:     ts.URL,
		BearerToken: "svc-registrar-secret",
	})

	_, err := client.Register(ctx, discovery.RegisterRequest{
		TTL: 30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "payments",
			InstanceID: "pay-1",
			Endpoints: []discovery.Endpoint{
				{Name: "http", Protocol: "http", Address: "http://10.20.0.5:9090"},
			},
		},
	})
	if err != nil {
		panic(err)
	}

	res, err := client.Resolve(ctx, discovery.ResolveQuery{
		Namespace: "prod",
		Service:   "payments",
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("network resolved %s/%s: %s (eligible=%v)\n",
		res.Namespace, res.Service, res.Instances[0].Addr(), res.Instances[0].Eligible)
	// Output:
	// network resolved prod/payments: http://10.20.0.5:9090 (eligible=true)
}

// Example_lifecycleExpiryDrainingAndWatchResync demonstrates readiness changes,
// graceful draining, lease expiry protection, and watch consumer resynchronization.
func Example_lifecycleExpiryDrainingAndWatchResync() {
	ctx := context.Background()
	now := time.Date(2026, 11, 5, 20, 0, 0, 0, time.UTC)
	limits := discovery.DefaultLimits()
	limits.MaxWatchHistory = 4

	reg, _ := discovery.NewRegistry(discovery.RegistryConfig{
		Limits: limits,
		Clock:  func() time.Time { return now },
	})
	defer reg.Shutdown(ctx)

	// 1. Register instance as initially unready
	r1, _ := reg.Register(ctx, discovery.RegisterRequest{
		OwnerID: "worker-1",
		TTL:     10 * time.Second,
		Instance: discovery.Instance{
			Service:    "indexer",
			InstanceID: "idx-1",
			Readiness:  discovery.ReadinessUnready,
			Endpoints:  []discovery.Endpoint{{Address: "http://10.0.0.10:8080"}},
		},
	})

	// 2. Promote to Ready -> becomes eligible
	_, _ = reg.SetReadiness(ctx, "default", "indexer", "idx-1", r1.LeaseID, discovery.ReadinessReady)
	resReady, _ := reg.Resolve(ctx, discovery.ResolveQuery{Service: "indexer"})

	// 3. Transition to Draining -> immediately excluded from normal Resolve
	_, _ = reg.SetLifecycle(ctx, "default", "indexer", "idx-1", r1.LeaseID, discovery.LifecycleDraining)
	_, errDraining := reg.Resolve(ctx, discovery.ResolveQuery{Service: "indexer"})

	// 4. Advance clock past TTL -> late renewal is rejected with ErrLeaseExpired
	now = now.Add(15 * time.Second)
	_, errLateRenew := reg.Renew(ctx, discovery.RenewRequest{
		Service:    "indexer",
		InstanceID: "idx-1",
		LeaseID:    r1.LeaseID,
		OwnerID:    "worker-1",
	})

	// 5. Watch consumer with an obsolete RegistryID detects authority restart and resynchronizes
	staleWatcher, _ := reg.Watch(ctx, discovery.WatchQuery{
		Service:       "indexer",
		SinceRevision: 1,
		RegistryID:    "obsolete-registry-id",
	})
	ev := <-staleWatcher.Events()
	_ = staleWatcher.Close()

	fmt.Printf("ready_count=%d draining_excluded=%v late_renew_expired=%v watch_event=%s err_restarted=%v\n",
		len(resReady.Instances),
		errors.Is(errDraining, discovery.ErrNoEligibleEndpoints),
		errors.Is(errLateRenew, discovery.ErrLeaseExpired),
		ev.Type,
		errors.Is(staleWatcher.Err(), discovery.ErrRegistryRestarted),
	)
	// Output:
	// ready_count=1 draining_excluded=true late_renew_expired=true watch_event=resync_required err_restarted=true
}

// Example_gracefulShutdownAndCancellation demonstrates coordinated Agent and Registry shutdown.
func Example_gracefulShutdownAndCancellation() {
	ctx := context.Background()
	reg, _ := discovery.NewRegistry()
	defer reg.Shutdown(ctx)

	agent, _ := discovery.NewAgent(discovery.AgentConfig{
		Catalog:              reg,
		OwnerID:              "shipping-proc-1",
		RenewInterval:        50 * time.Millisecond,
		DrainDuration:        10 * time.Millisecond,
		DeregisterOnShutdown: true,
	})

	handle, err := agent.Register(ctx, discovery.RegisterRequest{
		TTL: 5 * time.Second,
		Instance: discovery.Instance{
			Service:    "shipping",
			InstanceID: "shp-1",
			Endpoints:  []discovery.Endpoint{{Address: "http://10.30.0.1:8080"}},
		},
	})
	if err != nil {
		panic(err)
	}

	before, _ := reg.Resolve(ctx, discovery.ResolveQuery{Service: "shipping"})

	shutdownCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = agent.Shutdown(shutdownCtx)
	_ = handle

	_, afterErr := reg.Resolve(ctx, discovery.ResolveQuery{Service: "shipping"})
	fmt.Printf("before_shutdown=%d after_shutdown_empty=%v\n",
		len(before.Instances), errors.Is(afterErr, discovery.ErrNoEligibleEndpoints))
	// Output:
	// before_shutdown=1 after_shutdown_empty=true
}
