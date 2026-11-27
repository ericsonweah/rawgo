package mvc

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

type mvcOrderQuoteReq struct {
	CustomerID  string `json:"customer_id"`
	AmountCents int64  `json:"amount_cents"`
}

func (r mvcOrderQuoteReq) Validate() error {
	if r.CustomerID == "" || r.AmountCents <= 0 {
		return errors.New("customer_id and positive amount_cents are required")
	}
	return nil
}

type mvcOrderQuoteResp struct {
	QuoteID           string `json:"quote_id"`
	TotalWithTaxCents int64  `json:"total_with_tax_cents"`
	NegotiatedVersion string `json:"negotiated_version"`
}

func TestMVCRPCIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RPCMVCApp")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "super-secret-mvc-rpc-key-1234567890")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	// Verify "rpc" is listed in IntegratedPrimitives()
	foundPrimitive := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "rpc" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/rpc" && p.Version == "v0.1.0" {
			foundPrimitive = true
			break
		}
	}
	if !foundPrimitive {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/rpc v0.1.0 in IntegratedPrimitives()")
	}

	var completedEvents atomic.Int32
	app.Events.Subscribe("rpc.call.completed", func(_ context.Context, _ event.Event) error {
		completedEvents.Add(1)
		return nil
	})

	// Register a typed RPC method on app.RPCServer using rawgo-rpc's public API
	err = rpc.RegisterServerMethod(app.RPCServer, rpc.MethodSpec{
		Service:              "billing.QuoteService",
		Method:               "CalculateQuote",
		Version:              "v1.1",
		MinCompatibleVersion: "v1.0",
		Idempotent:           true,
	}, func(ctx context.Context, req mvcOrderQuoteReq) (mvcOrderQuoteResp, error) {
		info, _ := rpc.CallInfoFromContext(ctx)
		return mvcOrderQuoteResp{
			QuoteID:           "Q-" + req.CustomerID,
			TotalWithTaxCents: req.AmountCents + (req.AmountCents / 10),
			NegotiatedVersion: info.NegotiatedVersion,
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterServerMethod: %v", err)
	}

	// 1. Invoke via app.RPCClient (in-process client bound to app.RPCServer)
	ctx := context.Background()
	resp, err := rpc.CallTyped[mvcOrderQuoteReq, mvcOrderQuoteResp](ctx, app.RPCClient, "billing.QuoteService", "CalculateQuote", mvcOrderQuoteReq{
		CustomerID:  "cust-42",
		AmountCents: 1000,
	}, rpc.CallOptions{
		Version:        "v1.0",
		IdempotencyKey: "mvc-idem-1",
	})
	if err != nil {
		t.Fatalf("CallTyped via app.RPCClient: %v", err)
	}
	if resp.QuoteID != "Q-cust-42" || resp.TotalWithTaxCents != 1100 || resp.NegotiatedVersion != "v1.1" {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// 2. Invoke via reusable MVC operation "rpc.call"
	opOut, err := app.ExecuteOperation(ctx, "rpc.call", map[string]any{
		"service": "billing.QuoteService",
		"method":  "CalculateQuote",
		"version": "v1.1",
		"payload": map[string]any{
			"customer_id":  "cust-99",
			"amount_cents": 2000,
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(rpc.call): %v", err)
	}
	opMap, ok := opOut.(map[string]any)
	if !ok {
		t.Fatalf("unexpected opOut type: %T", opOut)
	}
	dataMap, ok := opMap["data"].(map[string]any)
	if !ok || dataMap["quote_id"] != "Q-cust-99" {
		t.Fatalf("unexpected opOut data: %+v", opMap)
	}

	// 3. Mount RPC endpoints on app.Router and invoke over HTTP
	app.MountRPCEndpoints("/api/rpc")
	ts := httptest.NewServer(app)
	defer ts.Close()

	httpCli, err := app.NewRPCClient(rpc.DefaultClientConfig(ts.URL + "/api/rpc"))
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	defer httpCli.Close()

	token, err := app.TokenSigner.Sign("rpc-caller", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpResp, err := rpc.CallTyped[mvcOrderQuoteReq, mvcOrderQuoteResp](ctx, httpCli, "billing.QuoteService", "CalculateQuote", mvcOrderQuoteReq{
		CustomerID:  "cust-http",
		AmountCents: 500,
	}, rpc.CallOptions{
		Version: "v1.0",
		Metadata: rpc.Metadata{
			rpc.MetaKeyAuthToken: "Bearer " + token,
		},
	})
	if err != nil {
		t.Fatalf("HTTP RPC CallTyped: %v", err)
	}
	if httpResp.QuoteID != "Q-cust-http" || httpResp.TotalWithTaxCents != 550 {
		t.Fatalf("unexpected httpResp: %+v", httpResp)
	}

	// Verify telemetry events and metrics
	if completedEvents.Load() < 3 {
		t.Fatalf("expected >= 3 rpc.call.completed events, got %d", completedEvents.Load())
	}
	if app.Metrics.Counter("rawgo_rpc_calls_total").Value() < 3 {
		t.Fatalf("expected rawgo_rpc_calls_total >= 3, got %d", app.Metrics.Counter("rawgo_rpc_calls_total").Value())
	}
}
