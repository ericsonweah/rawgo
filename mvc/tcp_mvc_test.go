package mvc_test

import (
	"context"
	"fmt"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
)

func TestMVCTCPIntegration(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "TCPMVCTest",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatal(err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Register a reusable business operation on app and verify it can be called
	// identically from direct Go code AND over app.TCPServer ("OP.EXEC :name").
	app.RegisterOperation("inventory.reserve", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		sku, _ := input["sku"].(string)
		return fmt.Sprintf("reserved:%s", sku), nil
	})

	app.TCPServer.Router().Route("CLUSTER.NODE :id", func(c *rawtcp.Context) error {
		return c.ReplyJSON(200, map[string]string{
			"node_id": c.Param("id"),
			"status":  "healthy",
		})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = app.TCPServer.Serve(ctx, ln) }()

	client, err := app.NewTCPClient(ln.Addr().String())
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer client.Close()

	// 2. Call custom route on app.TCPServer.
	var nodeOut map[string]string
	if _, err := client.CallJSON(ctx, "CLUSTER.NODE east-1", nil, &nodeOut); err != nil {
		t.Fatalf("CallJSON CLUSTER.NODE: %v", err)
	}
	if nodeOut["node_id"] != "east-1" || nodeOut["status"] != "healthy" {
		t.Fatalf("unexpected CLUSTER.NODE output: %+v", nodeOut)
	}

	// 3. Call reusable MVC operation via OP.EXEC inventory.reserve over TCP.
	var opOut map[string]any
	if _, err := client.CallJSON(ctx, "OP.EXEC inventory.reserve", map[string]any{"sku": "SERVER-42"}, &opOut); err != nil {
		t.Fatalf("CallJSON OP.EXEC: %v", err)
	}
	if opOut["result"] != "reserved:SERVER-42" {
		t.Fatalf("unexpected OP.EXEC output: %+v", opOut)
	}

	// 4. Verify /api/tcp/metrics endpoint on app.Router.
	req := httptest.NewRequest(http.MethodGet, "/api/tcp/metrics", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/tcp/metrics, got %d", rec.Code)
	}
}
