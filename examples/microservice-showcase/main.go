package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/microservice"
)

type ReserveItemReq struct {
	OrderID  string `json:"order_id"`
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

func (r ReserveItemReq) Validate() error {
	if strings.TrimSpace(r.OrderID) == "" || strings.TrimSpace(r.SKU) == "" || r.Quantity <= 0 {
		return errors.New("order_id, sku, and quantity > 0 are required")
	}
	return nil
}

type ReserveItemResp struct {
	ReservationID string `json:"reservation_id"`
	ServiceID     string `json:"service_id"`
	Version       string `json:"version"`
	TraceID       string `json:"trace_id"`
}

// ShowcaseReport summarizes the standalone microservice workflows verified by RunShowcase.
type ShowcaseReport struct {
	ServiceRegistered   bool                      `json:"service_registered"`
	NetworkCallOK       bool                      `json:"network_call_ok"`
	HybridLocalCallOK   bool                      `json:"hybrid_local_call_ok"`
	CircuitRecoveredOK  bool                      `json:"circuit_recovered_ok"`
	EventDeliveredCount int                       `json:"event_delivered_count"`
	SagaStatus          microservice.SagaStatus   `json:"saga_status"`
	Telemetry           microservice.TelemetrySnapshot `json:"telemetry"`
}

// RunShowcase executes end-to-end standalone microservice scenarios (Discovery, mTLS+HMAC Auth,
// Versioned Contracts, Hybrid Local vs Network calls, Circuit Breaker recovery, EventBroker, and Saga compensation).
func RunShowcase(ctx context.Context, spoolDir string) (*ShowcaseReport, error) {
	registry := microservice.NewInMemoryRegistry()

	cert, pool, err := microservice.GenerateSelfSignedServiceCert("inventory-service", time.Hour)
	if err != nil {
		return nil, err
	}
	serverTLS := microservice.BuildMTLSConfig(cert, pool, true)
	clientTLS := microservice.BuildMTLSConfig(cert, pool, false)

	secret := []byte("showcase-hmac-secret-key-2026-rawgo")
	serverAuth, err := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:       "inventory-service",
		PrimarySecret:   secret,
		AllowedServices: []string{"checkout-service"},
	})
	if err != nil {
		return nil, err
	}
	clientAuth, err := microservice.NewServiceAuthenticator(microservice.ServiceAuthConfig{
		ServiceID:     "checkout-service",
		PrimarySecret: secret,
	})
	if err != nil {
		return nil, err
	}

	var failOnce atomic.Bool
	invSvc, err := microservice.NewService(microservice.ServiceConfig{
		ID:            "inv-node-1",
		Name:          "inventory-service",
		Version:       "v1",
		Zone:          "us-east-1a",
		TLSConfig:     serverTLS,
		Authenticator: serverAuth,
		Registry:      registry,
	})
	if err != nil {
		return nil, err
	}

	err = microservice.RegisterTypedEndpoint(invSvc, microservice.EndpointSpec{
		Name:        "inventory.reserve",
		Method:      http.MethodPost,
		Path:        "/reserve",
		Version:     "v1",
		RequireAuth: true,
		Idempotent:  true,
	}, func(ctx context.Context, req ReserveItemReq, meta microservice.CallMetadata) (ReserveItemResp, error) {
		if failOnce.CompareAndSwap(true, false) {
			return ReserveItemResp{}, microservice.NewContractError(microservice.CodeUnavailable, "transient storage lock", true)
		}
		return ReserveItemResp{
			ReservationID: "res_" + req.OrderID,
			ServiceID:     invSvc.ID(),
			Version:       meta.ContractVersion,
			TraceID:       meta.Trace.TraceID,
		}, nil
	})
	if err != nil {
		return nil, err
	}

	if err := invSvc.Start(ctx); err != nil {
		return nil, err
	}
	defer invSvc.Shutdown(ctx)

	client, err := microservice.NewClient(microservice.ClientConfig{
		CallerService: "checkout-service",
		Resolver:      registry,
		LoadBalancer:  microservice.NewLeastLoadedBalancer(),
		Authenticator: clientAuth,
		TLSConfig:     clientTLS,
		RetryPolicy: microservice.RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   10 * time.Millisecond,
			MaxDelay:    50 * time.Millisecond,
			Budget:      microservice.NewRetryBudget(0.5, 10),
		},
	})
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()

	// 1. Network call with transient 503 failure automatically recovered via retry
	failOnce.Store(true)
	netResp, err := microservice.CallTyped[ReserveItemReq, ReserveItemResp](ctx, client, "inventory-service", http.MethodPost, "/reserve", ReserveItemReq{
		OrderID:  "ORD-101",
		SKU:      "SERVER-BLADE",
		Quantity: 2,
	}, microservice.CallOptions{Version: "v1", IdempotencyKey: "idem-ord-101"})
	if err != nil {
		return nil, err
	}

	// 2. Hybrid in-process CallLocalTyped on the same Service instance
	localResp, err := microservice.CallLocalTyped[ReserveItemReq, ReserveItemResp](ctx, invSvc, "inventory.reserve", "v1", ReserveItemReq{
		OrderID:  "ORD-102",
		SKU:      "SERVER-BLADE",
		Quantity: 1,
	})
	if err != nil {
		return nil, err
	}

	// 3. Asynchronous EventBroker with partition-key ordering and durable spooling
	broker, err := microservice.NewEventBroker(microservice.EventBrokerConfig{
		SpoolDir:  spoolDir,
		Telemetry: invSvc.Telemetry(),
	})
	if err != nil {
		return nil, err
	}
	var delivered atomic.Int32
	_ = broker.Subscribe("order.reserved", microservice.ConsumerOptions{
		Group:                 "audit-group",
		Concurrency:           2,
		OrderedByPartitionKey: true,
	}, func(ctx context.Context, d *microservice.DeliveryContext) error {
		delivered.Add(1)
		d.Ack()
		return nil
	})
	broker.Start(ctx)
	defer broker.Shutdown(ctx)

	_, err = broker.PublishJSON(ctx, "order.reserved", "checkout-service", netResp, "ORD-101", "ev-ord-101")
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && delivered.Load() < 1 {
		time.Sleep(10 * time.Millisecond)
	}

	// 4. Multi-step SagaOrchestrator with compensating rollback when shipping step fails
	orch := microservice.NewSagaOrchestrator()
	sagaRep, _ := orch.Execute(ctx, "saga-ord-101", "order_fulfillment", map[string]any{"order_id": "ORD-101"}, []microservice.SagaStep{
		{
			Name:   "reserve_stock",
			Action: func(ctx context.Context, state map[string]any) error { state["reserved"] = true; return nil },
			Compensate: func(ctx context.Context, state map[string]any) error {
				state["reserved"] = false
				return nil
			},
		},
		{
			Name:   "dispatch_carrier",
			Action: func(ctx context.Context, state map[string]any) error { return errors.New("carrier offline") },
		},
	})

	return &ShowcaseReport{
		ServiceRegistered:   invSvc.Addr() != "",
		NetworkCallOK:       netResp.ReservationID == "res_ORD-101",
		HybridLocalCallOK:   localResp.ReservationID == "res_ORD-102",
		CircuitRecoveredOK:  client.BreakerState("inventory-service") == microservice.CircuitClosed,
		EventDeliveredCount: int(delivered.Load()),
		SagaStatus:          sagaRep.Status,
		Telemetry:           invSvc.Telemetry().Snapshot(),
	}, nil
}

func main() {
	tmpDir, err := os.MkdirTemp("", "rawgo-microservice-showcase-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	rep, err := RunShowcase(context.Background(), tmpDir)
	if err != nil {
		panic(err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	fmt.Print("")
}
