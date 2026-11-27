package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func TestMVCWebSocketIntegrationEndToEnd(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "WSMVCTest",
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
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.WSServer == nil {
		t.Fatalf("expected app.WSServer to be initialized")
	}

	// Register a reusable MVC domain operation and invoke it over WebSocket RPC!
	app.RegisterOperation("incidents.ack", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		return map[string]any{
			"incident_id": input["incident_id"],
			"status":      "acknowledged",
		}, nil
	})

	// Also register a custom application route on app.WSServer.Router()
	app.WSServer.Router().On("incidents.notify", func(c *rawws.Context) error {
		var body map[string]string
		if err := c.Bind(&body); err != nil {
			return err
		}
		return c.Reply(200, map[string]string{
			"notified":  body["team"],
			"principal": c.Session().Principal(),
		})
	})

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/v2"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{
			ID:         userID,
			Attributes: map[string]string{"tenant_id": "prod-us"},
		}, nil
	})
	wsTok, err := app.TokenSigner.Sign("oncall-engineer", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	cli, err := app.DialWS(ctx, wsURL, func(cCfg *rawws.ClientConfig) {
		cCfg.Headers = http.Header{
			"Authorization": []string{"Bearer " + wsTok},
			"X-Tenant":      []string{"prod-us"},
		}
	})
	if err != nil {
		t.Fatalf("app.DialWS failed: %v", err)
	}
	defer cli.Close(rawws.CloseNormalClosure, "test done")

	// 1. Invoke MVC reusable domain operation over WebSocket RPC ("op.exec.incidents.ack")
	resp, err := cli.Call(ctx, "op.exec.incidents.ack", map[string]any{"incident_id": "INC-900"})
	if err != nil {
		t.Fatalf("Call op.exec.incidents.ack failed: %v", err)
	}
	var opReply struct {
		Operation string         `json:"operation"`
		Result    map[string]any `json:"result"`
	}
	if err := json.Unmarshal(resp.Payload, &opReply); err != nil {
		t.Fatalf("unmarshal opReply failed: %v", err)
	}
	if opReply.Operation != "incidents.ack" || opReply.Result["status"] != "acknowledged" {
		t.Fatalf("unexpected operation reply: %+v", opReply)
	}

	// 2. Invoke custom route on app.WSServer.Router()
	resp2, err := cli.Call(ctx, "incidents.notify", map[string]string{"team": "sre"})
	if err != nil {
		t.Fatalf("Call incidents.notify failed: %v", err)
	}
	var notifyReply map[string]string
	_ = json.Unmarshal(resp2.Payload, &notifyReply)
	if notifyReply["notified"] != "sre" || notifyReply["principal"] != "oncall-engineer" {
		t.Fatalf("unexpected notify reply: %+v", notifyReply)
	}

	// 3. Verify /assets/rawgo-ws.js and /api/ws/metrics HTTP routes
	jsResp, err := http.Get(ts.URL + "/assets/rawgo-ws.js")
	if err != nil || jsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/rawgo-ws.js failed: status=%v err=%v", jsResp, err)
	}
	_ = jsResp.Body.Close()

	metricsReq, err := http.NewRequest(http.MethodGet, ts.URL+"/api/ws/metrics", nil)
	if err != nil {
		t.Fatalf("NewRequest /api/ws/metrics: %v", err)
	}
	metricsReq.Header.Set("Authorization", "Bearer "+wsTok)
	metricsResp, err := http.DefaultClient.Do(metricsReq)
	if err != nil || metricsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/ws/metrics failed: status=%v err=%v", metricsResp, err)
	}
	var snap rawws.MetricsSnapshot
	if err := json.NewDecoder(metricsResp.Body).Decode(&snap); err != nil {
		t.Fatalf("Decode MetricsSnapshot failed: %v", err)
	}
	_ = metricsResp.Body.Close()
	if snap.TotalUpgrades < 1 || snap.TotalRPCRequests < 2 {
		t.Fatalf("expected TotalUpgrades >= 1 and TotalRPCRequests >= 2, got %+v", snap)
	}
}
