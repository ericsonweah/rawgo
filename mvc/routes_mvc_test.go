package mvc_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/router"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func TestMVCRoutesV2CrossTransportComposition(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RoutesMVCV2Test",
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer func() { _ = app.Shutdown(ctx) }()

	// Verify IntegratedPrimitives reports github.com/ericsonweah/rawgo/primitives/router v0.3.0.
	foundV3 := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "router" && p.Version == "v0.3.0" {
			foundV3 = true
			break
		}
	}
	if !foundV3 {
		t.Fatal("expected IntegratedPrimitives to report router v0.3.0")
	}

	// Register one reusable business operation and expose it across HTTP + WS + TCP + UDP via rawgo-routes!
	app.RegisterOperation("rollout.promote", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{
			"service": input["service"],
			"stage":   input["stage"],
			"ok":      true,
		}, nil
	})
	app.RegisterOperationOnDispatchers("rollouts.:service.promote", "ROLLOUT PROMOTE :service", "rollout.promote")

	app.Router.PostErr("/api/rollouts/{service}/promote", func(w http.ResponseWriter, r *http.Request) error {
		out, err := app.ExecuteOperation(r.Context(), "rollout.promote", map[string]any{
			"service": router.Param(r, "service"),
			"stage":   "canary",
		})
		if err != nil {
			return err
		}
		return router.JSON(w, http.StatusOK, out)
	})

	// 1. HTTP route execution
	httpSrv := httptest.NewServer(app.Router)
	defer httpSrv.Close()

	reqHTTP, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/rollouts/payments/promote", nil)
	reqHTTP.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, reqHTTP)
	respHTTP, err := httpSrv.Client().Do(reqHTTP)
	if err != nil {
		t.Fatalf("POST HTTP rollout: %v", err)
	}
	var httpOut map[string]any
	_ = json.NewDecoder(respHTTP.Body).Decode(&httpOut)
	_ = respHTTP.Body.Close()
	if respHTTP.StatusCode != http.StatusOK || httpOut["service"] != "payments" {
		t.Fatalf("HTTP rollout = %d %+v", respHTTP.StatusCode, httpOut)
	}

	// 2. WebSocket server (primitives/ws) -> rawgo-routes MessageDispatcher ("dispatch.rollouts.payments.promote")
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/ws/v2"
	wsCli, err := app.DialWS(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer wsCli.Close(rawws.CloseNormalClosure, "done")

	wsEnv, err := wsCli.Call(ctx, "dispatch.rollouts.payments.promote", map[string]any{"stage": "prod"})
	if err != nil {
		t.Fatalf("ws Call dispatch.*: %v", err)
	}
	var wsOut map[string]any
	if err := json.Unmarshal(wsEnv.Payload, &wsOut); err != nil {
		t.Fatalf("ws unmarshal: %v", err)
	}
	if wsOut["service"] != "payments" || wsOut["stage"] != "prod" {
		t.Fatalf("ws dispatched payload = %+v", wsOut)
	}

	// 3. Framed TCP server (primitives/tcp) -> rawgo-routes CommandDispatcher ("DISPATCH ROLLOUT PROMOTE billing")
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("tcp listen: %v", err)
	}
	go func() { _ = app.TCPServer.Serve(ctx, tcpLn) }()
	tcpCli, err := app.NewTCPClient(tcpLn.Addr().String())
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpCli.Close()

	var tcpOut map[string]any
	if _, err := tcpCli.CallJSON(ctx, "DISPATCH ROLLOUT PROMOTE billing", map[string]any{"stage": "eu"}, &tcpOut); err != nil {
		t.Fatalf("TCP CallJSON DISPATCH: %v", err)
	}
	if tcpOut["service"] != "billing" || tcpOut["stage"] != "eu" {
		t.Fatalf("TCP dispatched payload = %+v", tcpOut)
	}

	// 4. Decoded UDP server (primitives/udp) -> rawgo-routes CommandDispatcher ("DISPATCH ROLLOUT PROMOTE auth")
	udpPC, err := app.UDPServer.Listen()
	if err != nil {
		t.Fatalf("UDPServer.Listen: %v", err)
	}
	go func() { _ = app.UDPServer.ServePacketConn(ctx, udpPC, true) }()
	udpCli, err := app.NewUDPClient(app.UDPServer.Addr().String())
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpCli.Close() }()

	udpRes, err := udpCli.Call(ctx, rawudp.Request{
		Route:      "DISPATCH ROLLOUT PROMOTE auth",
		Payload:    []byte(`{"stage":"global"}`),
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("UDP Call DISPATCH: %v", err)
	}
	var udpOut map[string]any
	if err := udpRes.DecodeJSON(&udpOut); err != nil {
		t.Fatalf("UDP DecodeJSON: %v", err)
	}
	if udpOut["service"] != "auth" || udpOut["stage"] != "global" {
		t.Fatalf("UDP dispatched payload = %+v", udpOut)
	}
}
