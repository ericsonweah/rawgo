package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified"
)

func TestShowcaseAllFourProtocolsOnSamePort(t *testing.T) {
	app, err := NewShowcaseApp("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewShowcaseApp failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := app.Server.Start(ctx); err != nil {
		t.Fatalf("Server.Start failed: %v", err)
	}
	defer func() { _ = app.Server.Shutdown(context.Background()) }()

	addr := app.Server.Addr()
	if app.Server.TCPAddr().String() != app.Server.UDPAddr().String() {
		t.Fatalf("TCPAddr (%s) != UDPAddr (%s)", app.Server.TCPAddr(), app.Server.UDPAddr())
	}

	// 1. Connect WebSocket client and join "ops.live" room on the unified port
	wsCli, err := unified.DialWS(ctx, "ws://"+addr+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer wsCli.Close(unified.CloseNormalClosure, "done")

	if _, err := wsCli.Call(ctx, "rooms.join", map[string]string{"room": "ops.live"}); err != nil {
		t.Fatalf("rooms.join failed: %v", err)
	}

	// 2. Verify native http.Handler mounted via HandleHTTP (/stdlib/echo)
	stdResp, err := http.Get("http://" + addr + "/stdlib/echo?mode=native")
	if err != nil {
		t.Fatalf("GET /stdlib/echo failed: %v", err)
	}
	stdBody, _ := io.ReadAll(stdResp.Body)
	_ = stdResp.Body.Close()
	if !strings.Contains(string(stdBody), "net/http.HandlerFunc") {
		t.Fatalf("unexpected /stdlib/echo body: %s", string(stdBody))
	}

	// 3. Execute domain operation via HTTP POST /api/op
	reqBytes, _ := json.Marshal(DomainOperationRequest{
		Action: "SET",
		Key:    "shared.key",
		Value:  "set-by-http",
	})
	httpResp, err := http.Post("http://"+addr+"/api/op", "application/json", bytes.NewReader(reqBytes))
	if err != nil {
		t.Fatalf("POST /api/op failed: %v", err)
	}
	var opRes DomainOperationResponse
	if err := json.NewDecoder(httpResp.Body).Decode(&opRes); err != nil {
		t.Fatalf("decode HTTP response failed: %v", err)
	}
	_ = httpResp.Body.Close()
	if opRes.Transport != "http" || opRes.Value != "set-by-http" {
		t.Fatalf("unexpected HTTP op response: %+v", opRes)
	}

	// 4. Read the shared key via RawGo TCP Envelope v1 on the exact same port
	tcpCli, err := unified.NewTCPClient(unified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpCli.Close()

	var tcpOpRes DomainOperationResponse
	if _, err := tcpCli.CallJSON(ctx, "OP.EXEC", DomainOperationRequest{Action: "GET", Key: "shared.key"}, &tcpOpRes); err != nil {
		t.Fatalf("tcpCli.CallJSON failed: %v", err)
	}
	if tcpOpRes.Transport != "tcp-envelope" || tcpOpRes.Value != "set-by-http" {
		t.Fatalf("expected TCP Envelope to read 'set-by-http', got %+v", tcpOpRes)
	}

	// 5. Update the shared key via Custom Line-Framed TCP ("LINE SET shared.key set-by-tcp-line") on the same port
	rawConn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("raw TCP dial failed: %v", err)
	}
	defer rawConn.Close()
	if _, err := rawConn.Write([]byte("LINE SET shared.key set-by-tcp-line\r\n")); err != nil {
		t.Fatalf("line TCP write failed: %v", err)
	}
	lineReply, err := bufio.NewReader(rawConn).ReadString('\n')
	if err != nil {
		t.Fatalf("line TCP read failed: %v", err)
	}
	if !strings.Contains(lineReply, "val=set-by-tcp-line") {
		t.Fatalf("unexpected line TCP reply: %q", lineReply)
	}

	// 6. Read & update via RawGo UDP Envelope v1 on the exact same IP and port
	udpCli, err := unified.NewUDPClient(unified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpCli.Close()

	var udpOpRes DomainOperationResponse
	if _, err := udpCli.CallJSON(ctx, "OP.EXEC", DomainOperationRequest{Action: "GET", Key: "shared.key"}, &udpOpRes); err != nil {
		t.Fatalf("udpCli.CallJSON failed: %v", err)
	}
	if udpOpRes.Transport != "udp-envelope" || udpOpRes.Value != "set-by-tcp-line" {
		t.Fatalf("expected UDP Envelope to read 'set-by-tcp-line', got %+v", udpOpRes)
	}

	// 7. Update via Custom Prefix UDP Datagram ("DGRAM:SET:shared.key:set-by-udp-dgram") on the same port
	uConn, err := net.DialTimeout("udp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("raw UDP dial failed: %v", err)
	}
	defer uConn.Close()
	_ = uConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := uConn.Write([]byte("DGRAM:SET:shared.key:set-by-udp-dgram")); err != nil {
		t.Fatalf("raw UDP write failed: %v", err)
	}
	dgramBuf := make([]byte, 256)
	n, err := uConn.Read(dgramBuf)
	if err != nil {
		t.Fatalf("raw UDP read failed: %v", err)
	}
	if !strings.Contains(string(dgramBuf[:n]), "DGRAM_ACK:udp-dgram:shared.key:set-by-udp-dgram:") {
		t.Fatalf("unexpected custom UDP datagram reply: %s", string(dgramBuf[:n]))
	}

	// 8. Verify final value over WebSocket RPC on the same port
	wsEnv, err := wsCli.Call(ctx, "ops.exec", DomainOperationRequest{Action: "GET", Key: "shared.key"})
	if err != nil {
		t.Fatalf("wsCli.Call ops.exec failed: %v", err)
	}
	if !strings.Contains(string(wsEnv.Payload), "set-by-udp-dgram") {
		t.Fatalf("expected WS RPC to see 'set-by-udp-dgram', got %s", string(wsEnv.Payload))
	}
}

func TestSecureShowcaseTLSAndUDPSecurity(t *testing.T) {
	bundle, err := NewSecureShowcaseServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewSecureShowcaseServer failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := bundle.Server.Start(ctx); err != nil {
		t.Fatalf("Server.Start failed: %v", err)
	}
	defer func() { _ = bundle.Server.Shutdown(context.Background()) }()

	addr := bundle.Server.Addr()

	// 1. HTTPS client on the unified port
	httpsClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: bundle.ClientTLS.Clone(),
		},
	}
	resp, err := httpsClient.Get("https://" + addr + "/secure/info")
	if err != nil {
		t.Fatalf("HTTPS GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), `"https":true`) {
		t.Fatalf("expected https:true, got %s", string(body))
	}

	// 2. WSS client on the unified port
	wsCfg := unified.DefaultWSClientConfig()
	wsCfg.TLSConfig = bundle.ClientTLS.Clone()
	wsCli, err := unified.DialWS(ctx, "wss://"+addr+"/ws", wsCfg)
	if err != nil {
		t.Fatalf("DialWS over WSS failed: %v", err)
	}
	defer wsCli.Close(unified.CloseNormalClosure, "done")

	wsReply, err := wsCli.Call(ctx, "secure.echo", map[string]string{"msg": "encrypted-ws"})
	if err != nil {
		t.Fatalf("WSS Call failed: %v", err)
	}
	if !strings.Contains(string(wsReply.Payload), "encrypted-ws") {
		t.Fatalf("unexpected WSS reply: %s", string(wsReply.Payload))
	}

	// 3. TLS ALPN TCP client ("rawgo-tcp-v1") on the unified port
	tcpCfg := unified.DefaultTCPClientConfig(addr)
	tcpCfg.TLS = &unified.TCPTLSConfig{
		CAPEM:      bundle.CertPEM,
		ServerName: "localhost",
		NextProtos: []string{"rawgo-tcp-v1"},
	}
	tcpCli, err := unified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpCli.Close()

	tcpReply, err := tcpCli.Call(ctx, unified.TCPRequest{Route: "SECURE.PING", Payload: []byte("tls-tcp")})
	if err != nil {
		t.Fatalf("TLS TCP Call failed: %v", err)
	}
	if !strings.Contains(string(tcpReply.Payload), `"alpn":"rawgo-tcp-v1"`) {
		t.Fatalf("expected alpn rawgo-tcp-v1, got %s", string(tcpReply.Payload))
	}

	// 4. Separate UDP Security (CookieProtector stateless challenge + AES-256-GCM PacketProtector) on the same port
	udpCfg := unified.DefaultUDPClientConfig(addr)
	udpCfg.Protector = bundle.UDPProtector
	udpCli, err := unified.NewUDPClient(udpCfg)
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpCli.Close()

	udpReply, err := udpCli.Call(ctx, unified.UDPRequest{
		Route:      "SECURE.UDP",
		Payload:    []byte("encrypted-udp-datagram"),
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("Secure UDP Call failed: %v", err)
	}
	if !strings.Contains(string(udpReply.Payload), `"encrypted":true`) {
		t.Fatalf("expected encrypted:true in UDP response, got %s", string(udpReply.Payload))
	}

	// 5. Verify plaintext TCP is rejected in TLSModeRequired (no silent downgrade)
	plainConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = plainConn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		_, _ = plainConn.Write([]byte("GET /secure/info HTTP/1.1\r\nHost: localhost\r\n\r\n"))
		buf := make([]byte, 64)
		n, _ := plainConn.Read(buf)
		_ = plainConn.Close()
		if n > 0 && strings.HasPrefix(string(buf[:n]), "HTTP/1.1 200") {
			t.Fatalf("plaintext HTTP unexpectedly succeeded on TLSModeRequired server")
		}
	}
	_ = tls.VersionTLS13
}

func TestShowcaseBrowserAndNativeClientsSamePort(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skipf("headless Chrome not found at %s: %v", chromeBin, err)
	}

	app, err := NewShowcaseApp("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewShowcaseApp failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := app.Server.Start(ctx); err != nil {
		t.Fatalf("Server.Start failed: %v", err)
	}
	defer func() { _ = app.Server.Shutdown(context.Background()) }()

	addr := app.Server.Addr()

	// Exercise Custom TCP and UDP on the shared port before/during headless browser render
	tcpCli, err := unified.NewTCPClient(unified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpCli.Close()
	var tcpOut DomainOperationResponse
	if _, err := tcpCli.CallJSON(ctx, "OP.EXEC", DomainOperationRequest{Action: "SET", Key: "browser.check", Value: "from-tcp"}, &tcpOut); err != nil {
		t.Fatalf("tcpCli.CallJSON failed: %v", err)
	}

	udpCli, err := unified.NewUDPClient(unified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpCli.Close()
	var udpOut DomainOperationResponse
	if _, err := udpCli.CallJSON(ctx, "OP.EXEC", DomainOperationRequest{Action: "GET", Key: "browser.check"}, &udpOut); err != nil {
		t.Fatalf("udpCli.CallJSON failed: %v", err)
	}
	if udpOut.Value != "from-tcp" {
		t.Fatalf("expected UDP to read 'from-tcp', got %q", udpOut.Value)
	}

	// Launch real headless Chromium against http://<addr>/ which loads /rawgo-ws.js,
	// opens a native WebSocket to ws://<addr>/ws, joins room "ops.live", fetches /metrics,
	// and posts the live rendered DOM back to /api/browser-report.
	chromeCtx, chromeCancel := context.WithTimeout(ctx, 15*time.Second)
	cmd := exec.CommandContext(chromeCtx, chromeBin,
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--user-data-dir="+t.TempDir(),
		"http://"+addr+"/",
	)
	if err := cmd.Start(); err != nil {
		chromeCancel()
		t.Fatalf("headless Chrome Start failed: %v", err)
	}
	defer func() {
		chromeCancel()
		_ = cmd.Wait()
	}()

	var dom string
	select {
	case dom = <-app.BrowserReportCh:
		chromeCancel()
	case <-chromeCtx.Done():
		t.Fatalf("timed out waiting for headless Chrome WebSocket + DOM report")
	}
	if !strings.Contains(dom, `<strong id="ws-status">connected</strong>`) {
		t.Fatalf("expected browser WebSocket status 'connected' in rendered DOM, got:\n%s", dom)
	}
	if !strings.Contains(dom, "from-tcp") {
		t.Fatalf("expected browser WS RPC output to contain 'from-tcp' written by TCP client, got:\n%s", dom)
	}
	if !strings.Contains(dom, addr) {
		t.Fatalf("expected unified address %s in rendered DOM", addr)
	}
}

