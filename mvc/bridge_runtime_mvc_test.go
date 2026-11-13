package mvc

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	rawbridge "github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestMVCBridgeUnifiedCompositionThroughPublicAPIs(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-MVC-Bridge-Unified-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("DB_DRIVER", "memory")
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	app.RegisterOperation("invoice.calculate", func(_ context.Context, _ *App, in map[string]any) (any, error) {
		qty, _ := in["qty"].(float64)
		unit, _ := in["unit"].(float64)
		return map[string]any{"total": qty * unit}, nil
	})

	// Stand up a local upstream HTTP backend and mount it via app.MountBridgeHTTPRoute.
	upMux := http.NewServeMux()
	upMux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"bridged_path":"` + r.URL.Path + `"}`))
	})
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
	}
	upSrv := &http.Server{Handler: upMux}
	go func() { _ = upSrv.Serve(upLn) }()
	defer func() { _ = upSrv.Close() }()

	hCfg := rawbridge.DefaultHTTPRelayConfig(rawbridge.TargetEndpoint{
		Network: "tcp",
		Address: upLn.Addr().String(),
	})
	hCfg.StripPathPrefix = "/ext"
	httpRelay, err := app.MountBridgeHTTPRoute("/ext", hCfg)
	if err != nil {
		t.Fatalf("MountBridgeHTTPRoute: %v", err)
	}
	defer func() { _ = httpRelay.Shutdown(context.Background()) }()

	// Mount rawgo.bridge/v1 ("RBG1") operations server onto the exact same MVC UnifiedServer port!
	if _, err := app.MountBridgeV1OperationsServer("mvc-bridge-ops"); err != nil {
		t.Fatalf("MountBridgeV1OperationsServer: %v", err)
	}

	ctx := context.Background()
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = app.UnifiedServer.Shutdown(shutCtx)
	}()

	addr := app.UnifiedServer.Addr()

	// 1. Verify bridged HTTP request on the shared MVC unified port.
	resp, err := http.Get("http://" + addr + "/ext/echo")
	if err != nil {
		t.Fatalf("GET /ext/echo failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), `"/echo"`) {
		t.Fatalf("unexpected bridged HTTP body: %s", string(body))
	}

	// 2. Verify rawgo.bridge/v1 client calling MVC's reusable operation on the EXACT SAME port!
	pool, err := app.NewBridgeWorkerPool(rawbridge.DefaultClientConfig(rawbridge.TargetEndpoint{
		Network: "tcp",
		Address: addr,
	}))
	if err != nil {
		t.Fatalf("NewBridgeWorkerPool: %v", err)
	}
	defer func() { _ = pool.Close() }()

	reqBytes, _ := json.Marshal(map[string]any{
		"operation": "invoice.calculate",
		"input":     map[string]any{"qty": 4, "unit": 25},
	})
	callResp, err := pool.Call(ctx, rawbridge.CallRequest{
		Operation: "op.exec",
		Payload:   reqBytes,
	})
	if err != nil {
		t.Fatalf("pool.Call(op.exec) failed: %v", err)
	}
	if !strings.Contains(string(callResp.Payload), `"total":100`) {
		t.Fatalf("unexpected bridge v1 MVC operation reply: %s", string(callResp.Payload))
	}
}
