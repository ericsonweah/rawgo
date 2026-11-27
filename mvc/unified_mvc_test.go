package mvc_test

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestMVCUnifiedAllFourProtocolsAndAdapter(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "UnifiedMVCTest",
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

	// Register a reusable MVC domain operation invoked across HTTP, WS, TCP, and UDP on the same port.
	app.RegisterOperation("order.quote", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{
			"sku":    input["sku"],
			"status": "quoted",
		}, nil
	})

	// Mount a standalone rawgo-tcp Server onto app.UnifiedServer via the MVC application-owned net.Conn adapter.
	standaloneCfg := rawtcp.DefaultServerConfig()
	standaloneCfg.AllowInsecurePlaintext = true
	standaloneCfg.Framer = rawtcp.NewLineFramer('\n')
	standaloneCfg.Classifier = rawtcp.CommandLineClassifier{}
	standaloneTCP, err := rawtcp.NewServer(standaloneCfg)
	if err != nil {
		t.Fatalf("rawtcp.NewServer: %v", err)
	}
	standaloneTCP.Router().Route("ADAPTER :token", func(c *rawtcp.Context) error {
		return c.Conn.SendFrame([]byte("STANDALONE_OK:" + c.Param("token")))
	})
	if err := app.MountStandaloneTCPServerOnUnified("mvc-tcp-adapter", []byte("ADAPTER "), standaloneTCP); err != nil {
		t.Fatalf("MountStandaloneTCPServerOnUnified: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}

	addr := app.UnifiedServer.Addr()
	if app.UnifiedServer.TCPAddr().String() != app.UnifiedServer.UDPAddr().String() {
		t.Fatalf("TCPAddr (%s) != UDPAddr (%s)", app.UnifiedServer.TCPAddr(), app.UnifiedServer.UDPAddr())
	}

	// 1. HTTP MVC route (/api/unified/protocols) served on the unified port
	resp, err := http.Get("http://" + addr + "/api/unified/protocols")
	if err != nil {
		t.Fatalf("HTTP GET /api/unified/protocols failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "HTTP/1.1") {
		t.Fatalf("unexpected /api/unified/protocols response: status=%d body=%s", resp.StatusCode, string(body))
	}

	// 2. WebSocket MVC operation ("op.exec") on the unified port
	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer wsCli.Close(rawunified.CloseNormalClosure, "done")

	wsEnv, err := wsCli.Call(ctx, "op.exec", map[string]any{
		"operation": "order.quote",
		"input":     map[string]any{"sku": "SKU-WS"},
	})
	if err != nil {
		t.Fatalf("wsCli.Call op.exec failed: %v", err)
	}
	if !strings.Contains(string(wsEnv.Payload), "SKU-WS") {
		t.Fatalf("unexpected WS op.exec payload: %s", string(wsEnv.Payload))
	}

	// 3. TCP Envelope v1 MVC operation ("OP.EXEC order.quote") on the unified port
	tcpCli, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpCli.Close()

	var tcpRes map[string]any
	if _, err := tcpCli.CallJSON(ctx, "OP.EXEC order.quote", map[string]any{"sku": "SKU-TCP"}, &tcpRes); err != nil {
		t.Fatalf("tcpCli.CallJSON failed: %v", err)
	}
	rawJSON, _ := json.Marshal(tcpRes)
	if !strings.Contains(string(rawJSON), "SKU-TCP") {
		t.Fatalf("unexpected TCP OP.EXEC result: %s", string(rawJSON))
	}

	// 4. Standalone rawgo-tcp Server mounted via application-owned net.Conn adapter on the same port
	rawConn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial TCP adapter failed: %v", err)
	}
	defer rawConn.Close()
	_, _ = rawConn.Write([]byte("ADAPTER mvc-bridge-99\n"))
	line, err := bufio.NewReader(rawConn).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "STANDALONE_OK:mvc-bridge-99" {
		t.Fatalf("unexpected standalone TCP adapter response: %q (err=%v)", line, err)
	}

	// 5. UDP Envelope v1 MVC operation ("OP.EXEC order.quote") on the unified port
	udpCli, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpCli.Close()

	var udpRes map[string]any
	if _, err := udpCli.CallJSON(ctx, "OP.EXEC order.quote", map[string]any{"sku": "SKU-UDP"}, &udpRes); err != nil {
		t.Fatalf("udpCli.CallJSON failed: %v", err)
	}
	udpJSON, _ := json.Marshal(udpRes)
	if !strings.Contains(string(udpJSON), "SKU-UDP") {
		t.Fatalf("unexpected UDP OP.EXEC result: %s", string(udpJSON))
	}
}
