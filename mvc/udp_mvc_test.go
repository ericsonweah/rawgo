package mvc_test

import (
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

func TestMVCUDPIntegration(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "UDPMVCTest",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	app, err := mvc.New(mvc.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// Register a reusable MVC domain operation
	app.RegisterOperation("sensor.ingest", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{
			"sensor_id": input["id"],
			"reading":   input["reading"],
			"status":    "ingested",
		}, nil
	})
	app.RegisterOperationAsUDPRoute("SENSOR.INGEST :id", "sensor.ingest")

	pc, err := app.UDPServer.Listen()
	if err != nil {
		t.Fatalf("UDPServer.Listen: %v", err)
	}
	go func() {
		_ = app.UDPServer.ServePacketConn(ctx, pc, true)
	}()

	cli, err := app.NewUDPClient(app.UDPServer.Addr().String())
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// 1. Invoke via built-in OP.EXEC :name bridge
	res1, err := cli.Call(ctx, rawudp.Request{
		Route:      "OP.EXEC sensor.ingest",
		Payload:    []byte(`{"id":"s-100","reading":42.5}`),
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("OP.EXEC Call: %v", err)
	}
	var body1 map[string]any
	if err := res1.DecodeJSON(&body1); err != nil {
		t.Fatalf("DecodeJSON 1: %v", err)
	}
	if body1["operation"] != "sensor.ingest" {
		t.Fatalf("unexpected OP.EXEC response: %+v", body1)
	}

	// 2. Invoke via RegisterOperationAsUDPRoute ("SENSOR.INGEST :id")
	res2, err := cli.Call(ctx, rawudp.Request{
		Route:      "SENSOR.INGEST s-200",
		Payload:    []byte(`{"reading":98.6}`),
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("SENSOR.INGEST Call: %v", err)
	}
	var body2 map[string]any
	if err := res2.DecodeJSON(&body2); err != nil {
		t.Fatalf("DecodeJSON 2: %v", err)
	}
	if body2["sensor_id"] != "s-200" || body2["status"] != "ingested" {
		t.Fatalf("unexpected SENSOR.INGEST response: %+v", body2)
	}

	// 3. Verify HTTP /api/udp/metrics endpoint
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, httptest.NewRequest(http.MethodGet, "/api/udp/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/udp/metrics status=%d body=%s", rec.Code, rec.Body.String())
	}
	var snap rawudp.MetricsSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal metrics snapshot: %v", err)
	}
	if snap.PacketsRouted < 2 {
		t.Fatalf("expected PacketsRouted >= 2, got %+v", snap)
	}
}
