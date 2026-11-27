package mvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/microservice"
)

func TestMVCMicroserviceHybridLocalNetworkAndSagaIntegration(t *testing.T) {
	ctx := context.Background()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-mvc-gateway")
	cfg.Set("APP_SECRET", "mvc-microservice-test-secret-2026")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	// Verify IntegratedPrimitives reports microservice v0.2.0
	foundMS := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "microservice" && p.Version == "v0.2.0" {
			foundMS = true
			break
		}
	}
	if !foundMS {
		t.Fatalf("expected IntegratedPrimitives to report microservice v0.2.0")
	}

	var callModes []string
	app.Events.Subscribe("microservice.call.completed", func(_ context.Context, ev event.Event) error {
		if m, ok := ev.Metadata["mode"].(string); ok {
			callModes = append(callModes, m)
		}
		return nil
	})

	// 1. Create a service via app.NewMicroservice and invoke it in Hybrid Local Mode (before Start binds a TCP port)
	billingSvc, err := app.NewMicroservice("billing-service", "v1")
	if err != nil {
		t.Fatalf("NewMicroservice: %v", err)
	}
	type InvoiceReq struct {
		AccountID string `json:"account_id"`
		Cents     int    `json:"cents"`
	}
	type InvoiceResp struct {
		InvoiceID string `json:"invoice_id"`
		Mode      string `json:"mode"`
	}
	err = microservice.RegisterTypedEndpoint(billingSvc, microservice.EndpointSpec{
		Name:        "invoice.create",
		Method:      http.MethodPost,
		Path:        "/rpc/invoice.create",
		Version:     "v1",
		RequireAuth: true,
		Idempotent:  true,
	}, func(ctx context.Context, req InvoiceReq, meta microservice.CallMetadata) (InvoiceResp, error) {
		mode := "network"
		if meta.IsLocalCall {
			mode = "local"
		}
		return InvoiceResp{
			InvoiceID: "inv_" + req.AccountID,
			Mode:      mode,
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedEndpoint: %v", err)
	}

	rawLocal, err := app.CallService(ctx, "billing-service", "invoice.create", "v1", InvoiceReq{
		AccountID: "acct-10",
		Cents:     4900,
	}, microservice.CallOptions{})
	if err != nil {
		t.Fatalf("CallService (local mode): %v", err)
	}
	var respLocal InvoiceResp
	_ = json.Unmarshal(rawLocal, &respLocal)
	if respLocal.InvoiceID != "inv_acct-10" || respLocal.Mode != "local" {
		t.Fatalf("unexpected local response: %+v", respLocal)
	}

	// 2. Now start billingSvc on a network port (registering in app.ServiceRegistry) and call via Network Mode!
	if err := billingSvc.Start(ctx); err != nil {
		t.Fatalf("billingSvc.Start: %v", err)
	}
	defer billingSvc.Shutdown(ctx)

	rawNet, err := app.CallService(ctx, "billing-service", "invoice.create", "v1", InvoiceReq{
		AccountID: "acct-20",
		Cents:     9900,
	}, microservice.CallOptions{IdempotencyKey: "mvc-net-1"})
	if err != nil {
		t.Fatalf("CallService (network mode): %v", err)
	}
	var respNet InvoiceResp
	_ = json.Unmarshal(rawNet, &respNet)
	if respNet.InvoiceID != "inv_acct-20" || respNet.Mode != "network" {
		t.Fatalf("unexpected network response: %+v", respNet)
	}
	if len(callModes) != 2 || callModes[0] != "local" || callModes[1] != "network" {
		t.Fatalf("expected callModes=[local network], got %v", callModes)
	}

	// 3. ExecuteSaga and ServiceBroker integration in MVC
	var sagaCompensatedEvent bool
	app.Events.Subscribe("microservice.saga.compensated", func(_ context.Context, ev event.Event) error {
		sagaCompensatedEvent = true
		return nil
	})

	rep, err := app.ExecuteSaga(ctx, "mvc-saga-1", "upgrade_subscription", map[string]any{"user": "u-1"}, []microservice.SagaStep{
		{
			Name:       "lock_seat",
			Action:     func(ctx context.Context, state map[string]any) error { state["locked"] = true; return nil },
			Compensate: func(ctx context.Context, state map[string]any) error { state["locked"] = false; return nil },
		},
		{
			Name:   "charge_card",
			Action: func(ctx context.Context, state map[string]any) error { return errors.New("card declined") },
		},
	})
	if err == nil || rep.Status != microservice.SagaCompensated || !sagaCompensatedEvent {
		t.Fatalf("expected compensated saga in MVC, got err=%v rep=%+v event=%v", err, rep, sagaCompensatedEvent)
	}

	var brokerDelivered atomic.Bool
	_ = app.ServiceBroker.Subscribe("subscription.failed", microservice.ConsumerOptions{
		Concurrency: 1,
	}, func(ctx context.Context, d *microservice.DeliveryContext) error {
		brokerDelivered.Store(true)
		d.Ack()
		return nil
	})
	_, err = app.ServiceBroker.PublishJSON(ctx, "subscription.failed", "rawgo-mvc-gateway", map[string]string{"saga_id": rep.SagaID}, "u-1", "idem-sub-fail-1")
	if err != nil {
		t.Fatalf("ServiceBroker.PublishJSON: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !brokerDelivered.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !brokerDelivered.Load() {
		t.Fatalf("expected ServiceBroker subscriber to receive published event")
	}
}
