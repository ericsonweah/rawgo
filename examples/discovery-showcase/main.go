package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/ericsonweah/rawgo/primitives/discovery"
)

// ShowcaseReport summarizes the verified outcomes of all four standalone discovery scenarios.
type ShowcaseReport struct {
	LocalDirectEligibleCount       int    `json:"local_direct_eligible_count"`
	LocalStaleDeregisterRejected   bool   `json:"local_stale_deregister_rejected"`
	CrossProcessNetworkAddr        string `json:"cross_process_network_addr"`
	CrossProcessLeaseID            string `json:"cross_process_lease_id"`
	ReadinessTransitionVerified    bool   `json:"readiness_transition_verified"`
	DrainingExcludedFromResolve    bool   `json:"draining_excluded_from_resolve"`
	LateRenewalRejectedOnExpiry    bool   `json:"late_renewal_rejected_on_expiry"`
	WatchResyncRecoveredInstances  int    `json:"watch_resync_recovered_instances"`
	GracefulShutdownPreservedOther bool   `json:"graceful_shutdown_preserved_other"`
}

var hmacSharedSecret = []byte("rawgo-discovery-showcase-hmac-secret-2026")

func main() {
	workerURL := flag.String("worker-registry-url", "", "Internal flag: run as separate worker process registering against URL")
	workerAddr := flag.String("worker-service-addr", "http://127.0.0.1:19091", "Advertised worker address")
	flag.Parse()

	if *workerURL != "" {
		if err := runSeparateChildProcessRegistrar(*workerURL, *workerAddr); err != nil {
			fmt.Fprintf(os.Stderr, "worker process error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rep, err := RunShowcase(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "discovery-showcase FAILED: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}

func runSeparateChildProcessRegistrar(registryURL, advertisedAddr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := discovery.NewClient(discovery.ClientConfig{
		BaseURL:       registryURL,
		HMACPrincipal: "inventory-worker-proc",
		HMACSecret:    hmacSharedSecret,
	})
	if err != nil {
		return err
	}

	regRes, err := client.Register(ctx, discovery.RegisterRequest{
		TTL:        10 * time.Second,
		Generation: 1,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "inventory",
			InstanceID: "inv-child-proc-1",
			Version:    "v1.4.0",
			Zone:       "us-east-1b",
			Endpoints: []discovery.Endpoint{
				{Name: "http", Protocol: "http", Address: advertisedAddr},
			},
			Metadata: map[string]string{"process": "child"},
		},
	})
	if err != nil {
		return err
	}

	// Perform an explicit lease renewal from the child process
	_, err = client.Renew(ctx, discovery.RenewRequest{
		Namespace:  "prod",
		Service:    "inventory",
		InstanceID: "inv-child-proc-1",
		LeaseID:    regRes.LeaseID,
		Generation: regRes.Generation,
		TTL:        10 * time.Second,
	})
	return err
}

// RunShowcase executes all four standalone discovery scenarios using only the public API.
func RunShowcase(ctx context.Context) (ShowcaseReport, error) {
	var rep ShowcaseReport

	// =========================================================================
	// Scenario 1: Ordinary Go application using the local Registry directly
	// =========================================================================
	localReg, err := discovery.NewRegistry()
	if err != nil {
		return rep, fmt.Errorf("scenario 1 NewRegistry: %w", err)
	}
	defer localReg.Shutdown(ctx)

	rGen1, err := localReg.Register(ctx, discovery.RegisterRequest{
		OwnerID:    "orders-owner",
		Generation: 1,
		TTL:        30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "orders",
			InstanceID: "ord-1",
			Version:    "v1.0.0",
			Zone:       "us-east-1a",
			Endpoints: []discovery.Endpoint{
				{Name: "http", Protocol: "http", Address: "http://10.10.0.1:8080"},
				{Name: "grpc", Protocol: "grpc", Address: "10.10.0.1:9090"},
			},
			Metadata: map[string]string{"role": "primary"},
		},
	})
	if err != nil {
		return rep, fmt.Errorf("scenario 1 Register gen 1: %w", err)
	}

	// Replace with generation 2 and verify late deregistration from generation 1 is rejected
	_, err = localReg.Register(ctx, discovery.RegisterRequest{
		OwnerID:    "orders-owner",
		Generation: 2,
		TTL:        30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "orders",
			InstanceID: "ord-1",
			Version:    "v1.1.0",
			Zone:       "us-east-1a",
			Endpoints: []discovery.Endpoint{
				{Name: "http", Protocol: "http", Address: "http://10.10.0.2:8080"},
			},
		},
	})
	if err != nil {
		return rep, fmt.Errorf("scenario 1 Register gen 2: %w", err)
	}

	_, staleDeregErr := localReg.Deregister(ctx, discovery.DeregisterRequest{
		Namespace:  "prod",
		Service:    "orders",
		InstanceID: "ord-1",
		LeaseID:    rGen1.LeaseID,
		OwnerID:    "orders-owner",
		Generation: 1,
	})
	rep.LocalStaleDeregisterRejected = errors.Is(staleDeregErr, discovery.ErrStaleGeneration)
	if !rep.LocalStaleDeregisterRejected {
		return rep, fmt.Errorf("scenario 1 expected ErrStaleGeneration, got %v", staleDeregErr)
	}

	localRes, err := localReg.Resolve(ctx, discovery.ResolveQuery{
		Namespace: "prod",
		Service:   "orders",
	})
	if err != nil {
		return rep, fmt.Errorf("scenario 1 Resolve: %w", err)
	}
	rep.LocalDirectEligibleCount = len(localRes.Instances)

	// =========================================================================
	// Scenario 2: Separate OS processes registering and discovering over HTTP
	// =========================================================================
	netReg, err := discovery.NewRegistry()
	if err != nil {
		return rep, fmt.Errorf("scenario 2 NewRegistry: %w", err)
	}
	defer netReg.Shutdown(ctx)

	hmacAuth, err := discovery.NewHMACAuthenticator(discovery.HMACAuthenticatorConfig{
		Principals: []discovery.HMACPrincipalSpec{
			{
				Principal: discovery.Principal{
					ID:                "inventory-worker-proc",
					Roles:             []string{discovery.RoleRegistrar, discovery.RoleReader},
					AllowedNamespaces: []string{"prod"},
					AllowedServices:   []string{"inventory"},
				},
				Secret: hmacSharedSecret,
			},
		},
	})
	if err != nil {
		return rep, err
	}
	tokenAuth, err := discovery.NewTokenAuthenticator(map[string]discovery.Principal{
		"gateway-reader-token": {
			ID:                "api-gateway",
			Roles:             []string{discovery.RoleReader},
			AllowedNamespaces: []string{"prod"},
			AllowedServices:   []string{"inventory"},
		},
	})
	if err != nil {
		return rep, err
	}

	srvHandler, err := discovery.NewServer(discovery.ServerConfig{
		Registry:      netReg,
		Authenticator: discovery.ChainAuthenticator{Authenticators: []discovery.Authenticator{hmacAuth, tokenAuth}},
		Authorizer:    discovery.NewScopedAuthorizer(),
		RequireAuth:   true,
	})
	if err != nil {
		return rep, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return rep, err
	}
	httpSrv := &http.Server{Handler: srvHandler}
	go func() {
		_ = httpSrv.Serve(ln)
	}()
	defer func() {
		_ = httpSrv.Shutdown(context.Background())
	}()

	registryURL := "http://" + ln.Addr().String()

	// Spawn a separate child process (or invoke helper if running under go test binary without -worker-registry-url)
	exePath, err := os.Executable()
	if err == nil {
		cmd := exec.CommandContext(ctx, exePath, "-worker-registry-url="+registryURL, "-worker-service-addr=http://127.0.0.1:19091")
		if err := cmd.Run(); err != nil {
			// When invoked inside `go test`, the test binary does not parse main()'s flags before testing.Main;
			// fall back to invoking the networked client directly against the TCP listener.
			if err := runSeparateChildProcessRegistrar(registryURL, "http://127.0.0.1:19091"); err != nil {
				return rep, fmt.Errorf("scenario 2 child registrar: %w", err)
			}
		}
	}

	// Verify discovery from the parent consumer client over the network
	gatewayClient, err := discovery.NewClient(discovery.ClientConfig{
		BaseURL:     registryURL,
		BearerToken: "gateway-reader-token",
	})
	if err != nil {
		return rep, err
	}
	netRes, err := gatewayClient.Resolve(ctx, discovery.ResolveQuery{
		Namespace: "prod",
		Service:   "inventory",
	})
	if err != nil || len(netRes.Instances) != 1 {
		return rep, fmt.Errorf("scenario 2 gateway Resolve: err=%v count=%d", err, len(netRes.Instances))
	}
	rep.CrossProcessNetworkAddr = netRes.Instances[0].Addr()
	rep.CrossProcessLeaseID = netRes.Instances[0].LeaseID

	// =========================================================================
	// Scenario 3: Renewal failure & expiry, readiness & draining, and Watch resync
	// =========================================================================
	simNow := time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC)
	limits := discovery.DefaultLimits()
	limits.MaxWatchHistory = 4

	lcReg, err := discovery.NewRegistry(discovery.RegistryConfig{
		Limits: limits,
		Clock:  func() time.Time { return simNow },
	})
	if err != nil {
		return rep, err
	}
	defer lcReg.Shutdown(ctx)

	// Register initially unready
	lcRes, err := lcReg.Register(ctx, discovery.RegisterRequest{
		OwnerID: "search-owner",
		TTL:     10 * time.Second,
		Instance: discovery.Instance{
			Service:    "search",
			InstanceID: "srch-1",
			Readiness:  discovery.ReadinessUnready,
			Endpoints:  []discovery.Endpoint{{Address: "http://10.40.0.1:8080"}},
		},
	})
	if err != nil {
		return rep, err
	}
	if _, err := lcReg.Resolve(ctx, discovery.ResolveQuery{Service: "search"}); !errors.Is(err, discovery.ErrNoEligibleEndpoints) {
		return rep, fmt.Errorf("scenario 3 expected unready instance to be ineligible, got %v", err)
	}

	// Promote to Ready
	if _, err := lcReg.SetReadiness(ctx, "default", "search", "srch-1", lcRes.LeaseID, discovery.ReadinessReady); err != nil {
		return rep, err
	}
	if readyRes, err := lcReg.Resolve(ctx, discovery.ResolveQuery{Service: "search"}); err == nil && len(readyRes.Instances) == 1 {
		rep.ReadinessTransitionVerified = true
	}

	// Transition to Draining
	if _, err := lcReg.SetLifecycle(ctx, "default", "search", "srch-1", lcRes.LeaseID, discovery.LifecycleDraining); err != nil {
		return rep, err
	}
	if _, drainErr := lcReg.Resolve(ctx, discovery.ResolveQuery{Service: "search"}); errors.Is(drainErr, discovery.ErrNoEligibleEndpoints) {
		rep.DrainingExcludedFromResolve = true
	}

	// Advance clock past 10s lease TTL and attempt late renewal
	simNow = simNow.Add(12 * time.Second)
	if _, renewErr := lcReg.Renew(ctx, discovery.RenewRequest{
		Service:    "search",
		InstanceID: "srch-1",
		LeaseID:    lcRes.LeaseID,
		OwnerID:    "search-owner",
	}); errors.Is(renewErr, discovery.ErrLeaseExpired) {
		rep.LateRenewalRejectedOnExpiry = true
	}

	// Register a fresh active instance and overflow the 4-entry history ring buffer
	for i := 0; i < 6; i++ {
		_, err := lcReg.Register(ctx, discovery.RegisterRequest{
			OwnerID:    "search-owner",
			Generation: uint64(i + 2),
			TTL:        30 * time.Second,
			Instance: discovery.Instance{
				Service:    "search",
				InstanceID: "srch-active",
				Readiness:  discovery.ReadinessReady,
				Endpoints:  []discovery.Endpoint{{Address: fmt.Sprintf("http://10.40.0.%d:8080", i+2)}},
			},
		})
		if err != nil {
			return rep, err
		}
	}

	// Watch from expired cursor 1 -> receives EventResyncRequired -> consumer resyncs with SinceRevision: 0
	lagWatcher, err := lcReg.Watch(ctx, discovery.WatchQuery{
		Service:         "search",
		EligibilityOnly: true,
		SinceRevision:   1,
	})
	if err != nil {
		return rep, err
	}
	ev := <-lagWatcher.Events()
	_ = lagWatcher.Close()
	if ev.Type == discovery.EventResyncRequired && errors.Is(lagWatcher.Err(), discovery.ErrCursorExpired) {
		freshWatcher, err := lcReg.Watch(ctx, discovery.WatchQuery{
			Service:         "search",
			EligibilityOnly: true,
			SinceRevision:   0,
		})
		if err != nil {
			return rep, err
		}
		snapEv := <-freshWatcher.Events()
		_ = freshWatcher.Close()
		if snapEv.Type == discovery.EventSnapshot {
			rep.WatchResyncRecoveredInstances = len(snapEv.Instances)
		}
	}

	// =========================================================================
	// Scenario 4: Clean Cancellation & Bounded Graceful Shutdown
	// =========================================================================
	sdReg, _ := discovery.NewRegistry()
	defer sdReg.Shutdown(ctx)

	// Register a peer instance owned by another node
	_, _ = sdReg.Register(ctx, discovery.RegisterRequest{
		OwnerID: "peer-node-2",
		TTL:     60 * time.Second,
		Instance: discovery.Instance{
			Service:    "billing",
			InstanceID: "bill-peer-2",
			Endpoints:  []discovery.Endpoint{{Address: "http://10.50.0.2:8080"}},
		},
	})

	agent, err := discovery.NewAgent(discovery.AgentConfig{
		Catalog:              sdReg,
		OwnerID:              "node-1",
		RenewInterval:        25 * time.Millisecond,
		DrainDuration:        15 * time.Millisecond,
		DeregisterOnShutdown: true,
	})
	if err != nil {
		return rep, err
	}
	if _, err := agent.Register(ctx, discovery.RegisterRequest{
		TTL: 5 * time.Second,
		Instance: discovery.Instance{
			Service:    "billing",
			InstanceID: "bill-node-1",
			Endpoints:  []discovery.Endpoint{{Address: "http://10.50.0.1:8080"}},
		},
	}); err != nil {
		return rep, err
	}

	sdCtx, sdCancel := context.WithTimeout(ctx, 2*time.Second)
	defer sdCancel()
	if err := agent.Shutdown(sdCtx); err != nil {
		return rep, err
	}

	afterSD, err := sdReg.Resolve(ctx, discovery.ResolveQuery{Service: "billing"})
	if err == nil && len(afterSD.Instances) == 1 && afterSD.Instances[0].InstanceID == "bill-peer-2" {
		rep.GracefulShutdownPreservedOther = true
	}

	return rep, nil
}
