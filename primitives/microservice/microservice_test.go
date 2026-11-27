package microservice_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/microservice"
)

type OrderQuoteReq struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

func (r OrderQuoteReq) Validate() error {
	if strings.TrimSpace(r.SKU) == "" {
		return errors.New("sku is required")
	}
	if r.Quantity <= 0 {
		return errors.New("quantity must be > 0")
	}
	return nil
}

type OrderQuoteResp struct {
	SKU         string `json:"sku"`
	Quantity    int    `json:"quantity"`
	UnitCents   int    `json:"unit_cents"`
	TotalCents  int    `json:"total_cents"`
	Currency    string `json:"currency,omitempty"` // Added in v2
	InstanceID  string `json:"instance_id"`
	TraceID     string `json:"trace_id"`
	CallerID    string `json:"caller_id,omitempty"`
}

// Scenario A: Standalone service lifecycle, versioned contracts (v1 & v2), validation,
// idempotency caching, NDJSON streaming, and diagnostic endpoints.
func TestScenarioA_StandaloneServiceLifecycleContractsAndStreaming(t *testing.T) {
	ctx := context.Background()

	var depReady atomic.Bool
	svc, err := microservice.NewService(microservice.ServiceConfig{
		ID:      "pricing-1",
		Name:    "pricing-service",
		Version: "v1",
		Zone:    "us-east-1a",
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if svc.State() != microservice.StateCreated {
		t.Fatalf("initial state = %s, want created", svc.State())
	}

	svc.RegisterDependency("catalog-db", func(ctx context.Context) error {
		if !depReady.Load() {
			return errors.New("catalog-db warming up")
		}
		return nil
	})
	svc.RegisterLivenessCheck("memory", func(ctx context.Context) error { return nil })

	// Start before dependency is ready must fail cleanly
	if err := svc.Start(ctx); err == nil {
		t.Fatalf("expected Start to fail while dependency is not ready")
	}
	if svc.State() != microservice.StateFailed {
		t.Fatalf("state after failed Start = %s, want failed", svc.State())
	}

	// Mark dependency ready in background and use WaitForDependencies
	go func() {
		time.Sleep(25 * time.Millisecond)
		depReady.Store(true)
	}()
	if err := svc.WaitForDependencies(ctx, 10*time.Millisecond); err != nil {
		t.Fatalf("WaitForDependencies: %v", err)
	}

	// Re-create clean service now that dependency is ready
	svc, err = microservice.NewService(microservice.ServiceConfig{
		ID:      "pricing-1",
		Name:    "pricing-service",
		Version: "v1",
		Zone:    "us-east-1a",
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	var v1ExecutionCount atomic.Int32
	// Register v1 contract
	err = microservice.RegisterTypedEndpoint(svc, microservice.EndpointSpec{
		Name:   "quote.calculate",
		Method: http.MethodPost,
		Path:   "/quotes",
		Version: "v1",
	}, func(ctx context.Context, req OrderQuoteReq, meta microservice.CallMetadata) (OrderQuoteResp, error) {
		v1ExecutionCount.Add(1)
		return OrderQuoteResp{
			SKU:        req.SKU,
			Quantity:   req.Quantity,
			UnitCents:  1500,
			TotalCents: req.Quantity * 1500,
			InstanceID: svc.ID(),
			TraceID:    meta.Trace.TraceID,
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedEndpoint v1: %v", err)
	}

	// Register v2 contract on the same route with Currency field
	err = microservice.RegisterTypedEndpoint(svc, microservice.EndpointSpec{
		Name:    "quote.calculate",
		Method:  http.MethodPost,
		Path:    "/quotes",
		Version: "v2",
	}, func(ctx context.Context, req OrderQuoteReq, meta microservice.CallMetadata) (OrderQuoteResp, error) {
		return OrderQuoteResp{
			SKU:        req.SKU,
			Quantity:   req.Quantity,
			UnitCents:  1400,
			TotalCents: req.Quantity * 1400,
			Currency:   "USD",
			InstanceID: svc.ID(),
			TraceID:    meta.Trace.TraceID,
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedEndpoint v2: %v", err)
	}

	// Register NDJSON streaming endpoint
	err = svc.RegisterStreamEndpoint(microservice.EndpointSpec{
		Name:    "quote.stream_ticks",
		Method:  http.MethodPost,
		Path:    "/quotes/stream",
		Version: "v1",
	}, func(ctx context.Context, req *microservice.Request, stream *microservice.StreamWriter) error {
		for i := 1; i <= 3; i++ {
			if err := stream.SendJSON(map[string]any{"tick": i, "price_cents": 1500 - i*10}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RegisterStreamEndpoint: %v", err)
	}

	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer svc.Shutdown(ctx)

	if svc.State() != microservice.StateRunning || svc.Addr() == "" {
		t.Fatalf("unexpected running state=%s addr=%q", svc.State(), svc.Addr())
	}

	// Verify /_ms/healthz, /_ms/readyz, /_ms/info, and /_ms/metrics
	for _, ep := range []string{"/_ms/healthz", "/_ms/readyz", "/_ms/info", "/_ms/metrics?format=prometheus"} {
		resp, err := http.Get(svc.Addr() + ep)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", ep, resp.StatusCode)
		}
	}

	resolver := microservice.NewStaticResolver(map[string][]string{
		"pricing-service": {svc.Addr()},
	})
	client, err := microservice.NewClient(microservice.ClientConfig{
		CallerService: "checkout-service",
		Resolver:      resolver,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.CloseIdleConnections()

	// 1. Call v1 with IdempotencyKey twice -> handler runs once, second call replays cached response
	q1, err := microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, client, "pricing-service", http.MethodPost, "/quotes", OrderQuoteReq{
		SKU:      "PRO-PLAN",
		Quantity: 2,
	}, microservice.CallOptions{Version: "v1", IdempotencyKey: "idem-quote-1"})
	if err != nil {
		t.Fatalf("CallTyped v1: %v", err)
	}
	if q1.TotalCents != 3000 || q1.Currency != "" {
		t.Fatalf("unexpected v1 response: %+v", q1)
	}
	q1Dup, err := microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, client, "pricing-service", http.MethodPost, "/quotes", OrderQuoteReq{
		SKU:      "PRO-PLAN",
		Quantity: 2,
	}, microservice.CallOptions{Version: "v1", IdempotencyKey: "idem-quote-1"})
	if err != nil || q1Dup.TotalCents != 3000 {
		t.Fatalf("CallTyped v1 duplicate: %v %+v", err, q1Dup)
	}
	if v1ExecutionCount.Load() != 1 {
		t.Fatalf("expected idempotent replay to execute handler once, got %d", v1ExecutionCount.Load())
	}

	// 2. Call v2 -> returns Currency="USD" and discounted TotalCents=2800
	q2, err := microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, client, "pricing-service", http.MethodPost, "/quotes", OrderQuoteReq{
		SKU:      "PRO-PLAN",
		Quantity: 2,
	}, microservice.CallOptions{Version: "v2"})
	if err != nil {
		t.Fatalf("CallTyped v2: %v", err)
	}
	if q2.TotalCents != 2800 || q2.Currency != "USD" {
		t.Fatalf("unexpected v2 response: %+v", q2)
	}

	// 3. Call unsupported version v99 -> returns CodeUnsupportedVersion
	_, err = microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, client, "pricing-service", http.MethodPost, "/quotes", OrderQuoteReq{
		SKU:      "PRO-PLAN",
		Quantity: 1,
	}, microservice.CallOptions{Version: "v99"})
	var ce *microservice.ContractError
	if !errors.As(err, &ce) || ce.Code != microservice.CodeUnsupportedVersion {
		t.Fatalf("expected CodeUnsupportedVersion for v99, got %v", err)
	}

	// 4. Invalid request input fails contract validation with CodeInvalidArgument
	_, err = microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, client, "pricing-service", http.MethodPost, "/quotes", OrderQuoteReq{
		SKU:      "",
		Quantity: 0,
	}, microservice.CallOptions{Version: "v1"})
	if !errors.As(err, &ce) || ce.Code != microservice.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument, got %v", err)
	}

	// 5. Streaming NDJSON call receives all 3 frames
	var ticks []int
	err = client.CallStream(ctx, "pricing-service", http.MethodPost, "/quotes/stream", map[string]string{"sku": "PRO-PLAN"}, microservice.CallOptions{Version: "v1"}, func(frame []byte) error {
		var item struct {
			Tick int `json:"tick"`
		}
		if err := json.Unmarshal(frame, &item); err != nil {
			return err
		}
		ticks = append(ticks, item.Tick)
		return nil
	})
	if err != nil || len(ticks) != 3 || ticks[0] != 1 || ticks[2] != 3 {
		t.Fatalf("CallStream err=%v ticks=%v", err, ticks)
	}
}

// Scenario B & G: Multiple communicating services with dynamic HTTP registry discovery,
// zone-aware / weighted load balancing, mTLS + HMAC-SHA256 authentication, replay protection,
// deadline propagation, and hybrid in-process CallLocal vs network CallTyped.
func TestScenarioBAndG_MultiServiceDiscoverySecurityAndHybridExecution(t *testing.T) {
	ctx := context.Background()

	// Start HTTP ServiceRegistry server
	memReg := microservice.NewInMemoryRegistry()
	regSrv := httptest.NewServer(memReg)
	defer regSrv.Close()
	regClient := microservice.NewHTTPRegistryClient(regSrv.URL, nil)

	// Shared mTLS certificate & CertPool + HMAC authenticator
	cert, pool, err := microservice.GenerateSelfSignedServiceCert("inventory-service", time.Hour)
	if err != nil {
		t.Fatalf("GenerateSelfSignedServiceCert: %v", err)
	}
	serverTLS := microservice.BuildMTLSConfig(cert, pool, true)
	clientTLS := microservice.BuildMTLSConfig(cert, pool, false)

	secret := []byte("super-secret-hmac-key-for-service-mesh-2026")
	serverAuth, err := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:       "inventory-service",
		PrimarySecret:   secret,
		AllowedServices: []string{"order-service"},
	})
	if err != nil {
		t.Fatalf("NewServiceAuthenticator server: %v", err)
	}
	clientAuth, err := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:     "order-service",
		PrimarySecret: secret,
	})
	if err != nil {
		t.Fatalf("NewServiceAuthenticator client: %v", err)
	}

	// Start 2 replicas of inventory-service registered via HTTPRegistryClient
	startInventoryReplica := func(id, zone string, weight int, delay time.Duration) *microservice.Service {
		svc, err := microservice.NewService(microservice.ServiceConfig{
			ID:            id,
			Name:          "inventory-service",
			Version:       "v1",
			Zone:          zone,
			TLSConfig:     serverTLS,
			Authenticator: serverAuth,
			Registry:      regClient,
			InstanceWeight: weight,
		})
		if err != nil {
			t.Fatalf("NewService(%s): %v", id, err)
		}
		_ = microservice.RegisterTypedEndpoint(svc, microservice.EndpointSpec{
			Name:        "inventory.reserve",
			Method:      http.MethodPost,
			Path:        "/reserve",
			Version:     "v1",
			RequireAuth: true,
		}, func(ctx context.Context, req OrderQuoteReq, meta microservice.CallMetadata) (OrderQuoteResp, error) {
			if delay > 0 {
				select {
				case <-ctx.Done():
					return OrderQuoteResp{}, ctx.Err()
				case <-time.After(delay):
				}
			}
			return OrderQuoteResp{
				SKU:        req.SKU,
				Quantity:   req.Quantity,
				TotalCents: req.Quantity * 100,
				InstanceID: svc.ID(),
				TraceID:    meta.Trace.TraceID,
				CallerID:   meta.Caller.ServiceID + ":" + meta.Caller.AuthMethod,
			}, nil
		})
		if err := svc.Start(ctx); err != nil {
			t.Fatalf("Start(%s): %v", id, err)
		}
		return svc
	}

	inv1 := startInventoryReplica("inv-east-1", "us-east-1a", 3, 0)
	defer inv1.Shutdown(ctx)
	inv2 := startInventoryReplica("inv-west-1", "us-west-2a", 1, 0)
	defer inv2.Shutdown(ctx)

	// Client configured with ZoneAwareBalancer preferring "us-east-1a"
	client, err := microservice.NewClient(microservice.ClientConfig{
		CallerService: "order-service",
		Resolver:      regClient,
		LoadBalancer:  microservice.NewZoneAwareBalancer("us-east-1a", microservice.NewRoundRobinBalancer()),
		Authenticator: clientAuth,
		TLSConfig:     clientTLS,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.CloseIdleConnections()

	// 1. Network call with W3C TraceContext routes to local zone ("inv-east-1") over mTLS+HMAC
	rootTrace := microservice.NewTraceContext()
	traceCtx := microservice.WithTraceContext(ctx, rootTrace)
	respNet, err := microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](traceCtx, client, "inventory-service", http.MethodPost, "/reserve", OrderQuoteReq{
		SKU:      "ITEM-77",
		Quantity: 3,
	}, microservice.CallOptions{Version: "v1", Idempotent: true})
	if err != nil {
		t.Fatalf("CallTyped network: %v", err)
	}
	if respNet.InstanceID != "inv-east-1" {
		t.Errorf("ZoneAwareBalancer selected %q, want inv-east-1", respNet.InstanceID)
	}
	if respNet.TraceID != rootTrace.TraceID {
		t.Errorf("propagated TraceID = %q, want %q", respNet.TraceID, rootTrace.TraceID)
	}
	if respNet.CallerID != "order-service:mtls+hmac" {
		t.Errorf("CallerID = %q, want order-service:mtls+hmac", respNet.CallerID)
	}

	// 2. Hybrid Architecture (Scenario G): invoke the exact same service endpoint in-process via CallLocalTyped
	respLocal, err := microservice.CallLocalTyped[OrderQuoteReq, OrderQuoteResp](traceCtx, inv1, "inventory.reserve", "v1", OrderQuoteReq{
		SKU:      "ITEM-77",
		Quantity: 3,
	})
	if err != nil {
		t.Fatalf("CallLocalTyped: %v", err)
	}
	if respLocal.TotalCents != respNet.TotalCents || respLocal.TraceID != rootTrace.TraceID {
		t.Fatalf("mismatch between hybrid local and network execution: local=%+v net=%+v", respLocal, respNet)
	}

	// 3. Replay Attack Protection: re-sending identical signed HTTP headers is blocked with ErrReplayDetected
	rawReq, _ := http.NewRequest(http.MethodPost, inv1.Addr()+"/reserve", strings.NewReader(`{"sku":"ITEM-1","quantity":1}`))
	_ = clientAuth.SignRequest(rawReq, []byte(`{"sku":"ITEM-1","quantity":1}`))
	if _, err := serverAuth.VerifyRequest(rawReq, []byte(`{"sku":"ITEM-1","quantity":1}`)); err != nil {
		t.Fatalf("first VerifyRequest failed: %v", err)
	}
	if _, err := serverAuth.VerifyRequest(rawReq, []byte(`{"sku":"ITEM-1","quantity":1}`)); !errors.Is(err, microservice.ErrReplayDetected) {
		t.Fatalf("second VerifyRequest with same nonce = %v, want ErrReplayDetected", err)
	}

	// 4. Unauthorized caller service not in AllowedServices is rejected with CodePermissionDenied
	rogueAuth, _ := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:     "rogue-service",
		PrimarySecret: secret,
	})
	rogueClient, _ := microservice.NewClient(microservice.ClientConfig{
		CallerService: "rogue-service",
		Resolver:      regClient,
		Authenticator: rogueAuth,
		TLSConfig:     clientTLS,
	})
	defer rogueClient.CloseIdleConnections()
	_, err = microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, rogueClient, "inventory-service", http.MethodPost, "/reserve", OrderQuoteReq{
		SKU:      "ITEM-77",
		Quantity: 1,
	}, microservice.CallOptions{Version: "v1"})
	var ce *microservice.ContractError
	if !errors.As(err, &ce) || ce.Code != microservice.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied for rogue caller, got %v", err)
	}

	// 5. Deadline propagation: slow replica times out with CodeDeadlineExceeded
	slowSvc := startInventoryReplica("inv-slow", "us-east-1a", 1, 120*time.Millisecond)
	defer slowSvc.Shutdown(ctx)
	slowClient, _ := microservice.NewClient(microservice.ClientConfig{
		CallerService: "order-service",
		Resolver:      microservice.NewStaticResolver(map[string][]string{"slow-inv": {slowSvc.Addr()}}),
		Authenticator: clientAuth,
		TLSConfig:     clientTLS,
	})
	defer slowClient.CloseIdleConnections()
	_, err = microservice.CallTyped[OrderQuoteReq, OrderQuoteResp](ctx, slowClient, "slow-inv", http.MethodPost, "/reserve", OrderQuoteReq{
		SKU:      "ITEM-77",
		Quantity: 1,
	}, microservice.CallOptions{Version: "v1", Timeout: 25 * time.Millisecond, MaxAttempts: 1})
	if !errors.As(err, &ce) || ce.Code != microservice.CodeDeadlineExceeded {
		t.Fatalf("expected CodeDeadlineExceeded, got %v", err)
	}
}

// Scenario C & D: Fault tolerance, retries, circuit breaker state machine, retry budget,
// fallback degradation, and concurrent bulkhead admission control.
func TestScenarioCAndD_ResilienceCircuitBreakerRetriesAndBulkheadConcurrency(t *testing.T) {
	ctx := context.Background()

	var failMode atomic.Bool
	failMode.Store(true)
	var attemptsSeen atomic.Int32

	svc, err := microservice.NewService(microservice.ServiceConfig{
		Name:            "payment-service",
		Version:         "v1",
		MaxConcurrentIn: 2,
		MaxWaitQueueIn:  0, // Reject immediately when >2 concurrent requests arrive
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	_ = svc.RegisterEndpoint(microservice.EndpointSpec{
		Name:       "payment.charge",
		Method:     http.MethodPost,
		Path:       "/charge",
		Version:    "v1",
		Idempotent: false,
	}, func(ctx context.Context, req *microservice.Request) (*microservice.Response, error) {
		n := attemptsSeen.Add(1)
		if failMode.Load() {
			return nil, microservice.NewContractError(microservice.CodeUnavailable, fmt.Sprintf("gateway unavailable (attempt %d)", n), true)
		}
		return microservice.NewJSONResponse(http.StatusOK, map[string]any{"status": "charged", "attempt": n})
	})

	_ = svc.RegisterEndpoint(microservice.EndpointSpec{
		Name:       "payment.slow",
		Method:     http.MethodGet,
		Path:       "/slow",
		Version:    "v1",
		Idempotent: true,
	}, func(ctx context.Context, req *microservice.Request) (*microservice.Response, error) {
		time.Sleep(80 * time.Millisecond)
		return microservice.NewJSONResponse(http.StatusOK, map[string]string{"status": "done"})
	})

	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer svc.Shutdown(ctx)

	client, err := microservice.NewClient(microservice.ClientConfig{
		CallerService: "checkout-service",
		Resolver:      microservice.NewStaticResolver(map[string][]string{"payment-service": {svc.Addr()}}),
		RetryPolicy: microservice.RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   10 * time.Millisecond,
			MaxDelay:    40 * time.Millisecond,
			Budget:      microservice.NewRetryBudget(0.5, 10),
		},
		CircuitBreakerCfg: microservice.CircuitBreakerConfig{
			FailureThreshold: 3,
			SuccessThreshold: 1,
			OpenTimeout:      60 * time.Millisecond,
			HalfOpenMaxCalls: 1,
		},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.CloseIdleConnections()

	// 1. Non-idempotent POST without IdempotencyKey must NOT retry even thoughMaxAttempts=3!
	_, err = client.Call(ctx, "payment-service", http.MethodPost, "/charge", map[string]int{"amount": 500}, microservice.CallOptions{})
	if err == nil {
		t.Fatalf("expected failure when failMode=true")
	}
	if attemptsSeen.Load() != 1 {
		t.Fatalf("non-idempotent call was retried: attempts=%d, want 1", attemptsSeen.Load())
	}

	// 2. Two more failing calls trip the CircuitBreaker (FailureThreshold=3)
	_, _ = client.Call(ctx, "payment-service", http.MethodPost, "/charge", map[string]int{"amount": 500}, microservice.CallOptions{})
	_, _ = client.Call(ctx, "payment-service", http.MethodPost, "/charge", map[string]int{"amount": 500}, microservice.CallOptions{})

	if st := client.BreakerState("payment-service"); st != microservice.CircuitOpen {
		t.Fatalf("breaker state = %s, want open", st)
	}

	// 3. While circuit is Open, call fails fast without hitting server and invokes Fallback if provided
	prevAttempts := attemptsSeen.Load()
	fbResp, err := client.Call(ctx, "payment-service", http.MethodPost, "/charge", map[string]int{"amount": 500}, microservice.CallOptions{
		Fallback: func(ctx context.Context, err error) (*microservice.Response, error) {
			return microservice.NewJSONResponse(http.StatusAccepted, map[string]string{"status": "queued_for_later"})
		},
	})
	if err != nil || fbResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected fallback response when circuit open, got err=%v resp=%+v", err, fbResp)
	}
	if attemptsSeen.Load() != prevAttempts {
		t.Fatalf("open circuit allowed request to reach server")
	}

	// 4. Wait for OpenTimeout (60ms), recover server, and verify Half-Open -> Closed recovery
	time.Sleep(75 * time.Millisecond)
	failMode.Store(false)
	recResp, err := client.Call(ctx, "payment-service", http.MethodPost, "/charge", map[string]int{"amount": 500}, microservice.CallOptions{
		IdempotencyKey: "charge-recover-1",
	})
	if err != nil || recResp.StatusCode != http.StatusOK {
		t.Fatalf("recovery call failed: err=%v resp=%+v", err, recResp)
	}
	if st := client.BreakerState("payment-service"); st != microservice.CircuitClosed {
		t.Fatalf("breaker state after recovery = %s, want closed", st)
	}

	// 5. Scenario D: Concurrent workload exceeding Inbound Bulkhead (MaxConcurrentIn=2) rejects overflow with CodeResourceExhausted
	var wg sync.WaitGroup
	var rejected atomic.Int32
	var succeeded atomic.Int32
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, callErr := client.Call(ctx, "payment-service", http.MethodGet, "/slow", nil, microservice.CallOptions{MaxAttempts: 1})
			if callErr != nil {
				var ce *microservice.ContractError
				if errors.As(callErr, &ce) && ce.Code == microservice.CodeResourceExhausted {
					rejected.Add(1)
				}
			} else {
				succeeded.Add(1)
			}
		}()
	}
	wg.Wait()
	if succeeded.Load() < 1 || rejected.Load() < 1 {
		t.Fatalf("expected both accepted and bulkhead-rejected calls under overload: succeeded=%d rejected=%d", succeeded.Load(), rejected.Load())
	}
}

// Scenario E: Asynchronous EventBroker (partition ordering, deduplication, Ack/Nack redelivery,
// durable disk spool recovery, dead-letter replay) and Distributed SagaOrchestrator compensation.
func TestScenarioE_EventBrokerDurabilityOrderingDLQAndSagaCompensation(t *testing.T) {
	ctx := context.Background()
	spoolDir := t.TempDir()

	broker, err := microservice.NewEventBroker(microservice.EventBrokerConfig{
		SpoolDir: spoolDir,
	})
	if err != nil {
		t.Fatalf("NewEventBroker: %v", err)
	}

	var mu sync.Mutex
	var orderAccountA []int
	var transientAttempts int

	err = broker.Subscribe("ledger.entry", microservice.ConsumerOptions{
		Group:                 "ledger-consumer",
		Concurrency:           4,
		BufferSize:            64,
		MaxDeliveries:         3,
		RetryDelay:            10 * time.Millisecond,
		OrderedByPartitionKey: true,
	}, func(ctx context.Context, d *microservice.DeliveryContext) error {
		var payload struct {
			Seq        int  `json:"seq"`
			FailTimes  int  `json:"fail_times"`
			PoisonPill bool `json:"poison_pill"`
		}
		if err := d.DecodeJSON(&payload); err != nil {
			d.Nack(false, "invalid json")
			return err
		}
		if payload.PoisonPill {
			d.Nack(false, "unrecoverable poison pill")
			return nil
		}
		mu.Lock()
		if payload.FailTimes > 0 && transientAttempts < payload.FailTimes {
			transientAttempts++
			mu.Unlock()
			d.Nack(true, "transient downstream lock")
			return nil
		}
		if d.Envelope.PartitionKey == "acct-A" {
			orderAccountA = append(orderAccountA, payload.Seq)
		}
		mu.Unlock()
		d.Ack()
		return nil
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	broker.Start(ctx)
	defer broker.Shutdown(ctx)

	// 1. Publish 5 ordered events for partition "acct-A" (including 1 transient failure + 1 duplicate IdempotencyKey)
	for seq := 1; seq <= 5; seq++ {
		failTimes := 0
		if seq == 2 {
			failTimes = 2
		}
		idemKey := fmt.Sprintf("ledger-acct-A-%d", seq)
		_, err := broker.PublishJSON(ctx, "ledger.entry", "billing-service", map[string]any{
			"seq":        seq,
			"fail_times": failTimes,
		}, "acct-A", idemKey)
		if err != nil {
			t.Fatalf("PublishJSON seq %d: %v", seq, err)
		}
		// Publish duplicate of seq 3 -> must be deduplicated by consumer
		if seq == 3 {
			_, _ = broker.PublishJSON(ctx, "ledger.entry", "billing-service", map[string]any{
				"seq": 3,
			}, "acct-A", idemKey)
		}
	}

	// 2. Publish a poison-pill event that immediately dead-letters (`Nack(requeue=false)`)
	poisonID, err := broker.PublishJSON(ctx, "ledger.entry", "billing-service", map[string]any{
		"seq":         999,
		"poison_pill": true,
	}, "acct-poison", "idem-poison-1")
	if err != nil {
		t.Fatalf("PublishJSON poison: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		doneCount := len(orderAccountA)
		mu.Unlock()
		if doneCount == 5 && len(broker.DeadLetters()) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	gotOrder := append([]int(nil), orderAccountA...)
	mu.Unlock()
	if len(gotOrder) != 5 {
		t.Fatalf("orderAccountA len=%d (%v), want 5", len(gotOrder), gotOrder)
	}
	for i, want := range []int{1, 2, 3, 4, 5} {
		if gotOrder[i] != want {
			t.Fatalf("partition order violated at index %d: got %v, want [1 2 3 4 5]", i, gotOrder)
		}
	}
	dlq := broker.DeadLetters()
	if len(dlq) != 1 || dlq[0].ID != poisonID {
		t.Fatalf("expected poison event %q in DLQ, got %+v", poisonID, dlq)
	}

	// 3. Distributed SagaOrchestrator: multi-service workflow with step 3 failure and reverse-order compensation
	orch := microservice.NewSagaOrchestrator()
	var traceOrder []string
	report, err := orch.Execute(ctx, "saga-order-500", "checkout_workflow", map[string]any{"order_id": "ord-500"}, []microservice.SagaStep{
		{
			Name: "reserve_inventory",
			Action: func(ctx context.Context, state map[string]any) error {
				traceOrder = append(traceOrder, "do:reserve_inventory")
				state["reservation_id"] = "res-1"
				return nil
			},
			Compensate: func(ctx context.Context, state map[string]any) error {
				traceOrder = append(traceOrder, "undo:reserve_inventory")
				state["reservation_released"] = true
				return nil
			},
		},
		{
			Name: "authorize_card",
			Action: func(ctx context.Context, state map[string]any) error {
				traceOrder = append(traceOrder, "do:authorize_card")
				state["auth_id"] = "auth-1"
				return nil
			},
			Compensate: func(ctx context.Context, state map[string]any) error {
				traceOrder = append(traceOrder, "undo:authorize_card")
				state["auth_voided"] = true
				return nil
			},
		},
		{
			Name:    "create_shipment",
			Retries: 1,
			Action: func(ctx context.Context, state map[string]any) error {
				traceOrder = append(traceOrder, "do:create_shipment")
				return errors.New("carrier API unavailable")
			},
		},
	})
	if err == nil {
		t.Fatalf("expected Saga to return error on step 3 failure")
	}
	if report == nil || report.Status != microservice.SagaCompensated || report.FailedStep != "create_shipment" {
		t.Fatalf("unexpected SagaReport: %+v", report)
	}
	wantTrace := strings.Join([]string{
		"do:reserve_inventory",
		"do:authorize_card",
		"do:create_shipment",
		"do:create_shipment", // 1 retry
		"undo:authorize_card",
		"undo:reserve_inventory",
	}, ",")
	if gotTrace := strings.Join(traceOrder, ","); gotTrace != wantTrace {
		t.Fatalf("saga execution/compensation order = %q, want %q", gotTrace, wantTrace)
	}
}
