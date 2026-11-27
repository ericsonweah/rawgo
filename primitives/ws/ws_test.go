package rawws

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func startTestServer(t *testing.T, cfg ServerConfig, router *Router) (*Server, string) {
	t.Helper()
	cfg.Addr = "127.0.0.1:0"
	if cfg.HeartbeatInterval == 0 {
		cfg.HeartbeatInterval = 10 * time.Second
	}
	srv := NewServer(cfg, router)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
		<-done
	})
	return srv, "ws://" + ln.Addr().String()
}

func TestRFC6455AcceptKeyAndWireCloseCodes(t *testing.T) {
	// RFC 6455 Section 1.3 test vector
	const rfcKey = "dGhlIHNhbXBsZSBub25jZQ=="
	const expectedAccept = "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got := ComputeAcceptKey(rfcKey); got != expectedAccept {
		t.Fatalf("ComputeAcceptKey = %q, want %q", got, expectedAccept)
	}

	validCodes := []uint16{1000, 1001, 1002, 1003, 1007, 1008, 1009, 1010, 1011, 1012, 1013, 1014, 3000, 3999, 4000, 4999}
	for _, code := range validCodes {
		if !IsValidWireCloseCode(code) {
			t.Errorf("expected close code %d to be valid on the wire", code)
		}
	}

	invalidCodes := []uint16{0, 999, 1004, 1005, 1006, 1015, 1016, 1999, 2000, 2999, 5000, 65535}
	for _, code := range invalidCodes {
		if IsValidWireCloseCode(code) {
			t.Errorf("expected close code %d to be invalid on the wire", code)
		}
	}
}

func TestHandshakeRejectionsAndSubprotocolNegotiation(t *testing.T) {
	router := NewRouter()
	cfg := DefaultServerConfig()
	cfg.Upgrader = *NewUpgrader(UpgraderConfig{
		Subprotocols: []string{"rawgo.v1", "chat.v2"},
		OriginPolicy: DefaultOriginPolicy(),
	})
	_, wsURL := startTestServer(t, cfg, router)
	httpURL := "http" + strings.TrimPrefix(wsURL, "ws")

	// 1. Non-GET method -> 405
	resp, err := http.Post(httpURL, "text/plain", strings.NewReader("hi"))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", resp.StatusCode)
	}

	// 2. Missing Upgrade headers -> 400
	resp, err = http.Get(httpURL)
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET status = %d, want 400", resp.StatusCode)
	}

	// 3. Unsupported Sec-WebSocket-Version -> 426 with Sec-WebSocket-Version: 13
	req, _ := http.NewRequest(http.MethodGet, httpURL, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "8")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired || resp.Header.Get("Sec-WebSocket-Version") != "13" {
		t.Fatalf("version 8 status = %d (hdr=%q), want 426 (hdr=13)", resp.StatusCode, resp.Header.Get("Sec-WebSocket-Version"))
	}

	// 4. Invalid Sec-WebSocket-Key (not 16 bytes decoded) -> 400
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "c2hvcnQ=") // "short"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("short key status = %d, want 400", resp.StatusCode)
	}

	// 5. Valid subprotocol negotiation
	cliCfg := DefaultClientConfig()
	cliCfg.Subprotocols = []string{"other.v1", "chat.v2"}
	cli, err := Dial(context.Background(), wsURL, cliCfg)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")
	if cli.Subprotocol() != "chat.v2" {
		t.Fatalf("negotiated subprotocol = %q, want %q", cli.Subprotocol(), "chat.v2")
	}
}

func TestOriginPolicyValidationAndCSWSHDefense(t *testing.T) {
	router := NewRouter()
	cfg := DefaultServerConfig()
	cfg.Upgrader = *NewUpgrader(UpgraderConfig{
		OriginPolicy: OriginPolicy{
			Mode:               OriginSameHost,
			AllowMissingOrigin: false,
			AllowNullOrigin:    false,
		},
	})
	_, wsURL := startTestServer(t, cfg, router)
	uHost := strings.TrimPrefix(wsURL, "ws://")

	// 1. Missing Origin rejected when AllowMissingOrigin=false
	cliCfg := DefaultClientConfig()
	if _, err := Dial(context.Background(), wsURL, cliCfg); err == nil {
		t.Fatalf("expected missing Origin to be rejected")
	}

	// 2. Origin: null rejected
	cliCfg.Headers = http.Header{"Origin": []string{"null"}}
	if _, err := Dial(context.Background(), wsURL, cliCfg); err == nil {
		t.Fatalf("expected Origin: null to be rejected")
	}

	// 3. Cross-origin rejected
	cliCfg.Headers = http.Header{"Origin": []string{"https://evil.example.com"}}
	if _, err := Dial(context.Background(), wsURL, cliCfg); err == nil {
		t.Fatalf("expected cross-origin to be rejected")
	}

	// 4. Mismatched port rejected
	cliCfg.Headers = http.Header{"Origin": []string{"http://127.0.0.1:9999"}}
	if _, err := Dial(context.Background(), wsURL, cliCfg); err == nil {
		t.Fatalf("expected mismatched port Origin to be rejected")
	}

	// 5. Matching Same-Host-and-Port Origin accepted
	cliCfg.Headers = http.Header{"Origin": []string{"http://" + uHost}}
	cli, err := Dial(context.Background(), wsURL, cliCfg)
	if err != nil {
		t.Fatalf("expected matching origin to succeed, got: %v", err)
	}
	_ = cli.Close(CloseNormalClosure, "ok")

	// 6. Test OriginAllowList with wildcard subdomain
	allowPol := OriginPolicy{
		Mode:           OriginAllowList,
		AllowedOrigins: []string{"https://app.example.com", "*.tenant.example.com"},
	}
	req1, _ := http.NewRequest(http.MethodGet, "http://api.example.com/ws", nil)
	req1.Header.Set("Origin", "https://alpha.tenant.example.com")
	if !allowPol.Validate(req1) {
		t.Fatalf("expected wildcard subdomain to be allowed")
	}
	req2, _ := http.NewRequest(http.MethodGet, "http://api.example.com/ws", nil)
	req2.Header.Set("Origin", "https://tenant.example.com.attacker.org")
	if allowPol.Validate(req2) {
		t.Fatalf("expected lookalike domain to be rejected")
	}
}

func TestBufferedPostUpgradeBytesPreserved(t *testing.T) {
	received := make(chan string, 1)
	router := NewRouter()
	router.OnText(func(ctx context.Context, session *Session, text string) error {
		received <- text
		return nil
	})
	_, wsURL := startTestServer(t, DefaultServerConfig(), router)
	hostPort := strings.TrimPrefix(wsURL, "ws://")

	rawConn, err := net.DialTimeout("tcp", hostPort, 2*time.Second)
	if err != nil {
		t.Fatalf("net.Dial failed: %v", err)
	}
	defer rawConn.Close()

	// Build HTTP upgrade request AND a masked RFC 6455 text frame ("pipelined-hello") in a single buffer
	// so the server's HTTP reader buffers the WebSocket frame bytes during the upgrade!
	upgradeReq := "GET / HTTP/1.1\r\n" +
		"Host: " + hostPort + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"

	msg := []byte("pipelined-hello")
	maskKey := [4]byte{0x12, 0x34, 0x56, 0x78}
	frame := make([]byte, 2+4+len(msg))
	frame[0] = 0x80 | OpText
	frame[1] = 0x80 | byte(len(msg))
	copy(frame[2:6], maskKey[:])
	for i := range msg {
		frame[6+i] = msg[i] ^ maskKey[i&3]
	}

	combined := append([]byte(upgradeReq), frame...)
	if _, err := rawConn.Write(combined); err != nil {
		t.Fatalf("Write combined failed: %v", err)
	}

	select {
	case got := <-received:
		if got != "pipelined-hello" {
			t.Fatalf("pipelined message = %q, want %q", got, "pipelined-hello")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pipelined post-upgrade frame")
	}
}

func TestFramingLengthsFragmentationInterleavedPingAndUTF8(t *testing.T) {
	router := NewRouter()
	router.OnBinary(func(ctx context.Context, session *Session, data []byte) error {
		return session.SendBinary(data)
	})
	router.OnText(func(ctx context.Context, session *Session, text string) error {
		return session.SendText(text)
	})

	cfg := DefaultServerConfig()
	upCfg := DefaultUpgraderConfig()
	upCfg.MaxMessageBytes = 256 * 1024
	upCfg.EnableCompression = false
	cfg.Upgrader = *NewUpgrader(upCfg)
	cfg.MaxOutboundBytes = 512 * 1024

	_, wsURL := startTestServer(t, cfg, router)
	cliCfg := DefaultClientConfig()
	cliCfg.DisableReadLoop = true
	cliCfg.MaxMessageBytes = 256 * 1024
	cli, err := Dial(context.Background(), wsURL, cliCfg)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")
	conn := cli.Conn()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Test payload sizes across all 3 RFC 6455 length encodings:
	//    <=125 bytes (7-bit), 126..65535 bytes (16-bit), >=65536 bytes (64-bit)
	for _, size := range []int{0, 1, 125, 126, 1024, 65535, 65536, 70000} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte((i * 31) & 0xff)
		}
		if err := conn.WriteBinary(ctx, payload); err != nil {
			t.Fatalf("WriteBinary(%d) failed: %v", size, err)
		}
		op, got, err := conn.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("ReadMessage(%d) failed: %v", size, err)
		}
		if op != OpcodeBinary || !bytes.Equal(got, payload) {
			t.Fatalf("size %d mismatch: op=%v len=%d", size, op, len(got))
		}
	}

	// 2. Test multi-frame fragmentation with a 4-byte UTF-8 emoji ("🚀" = F0 9F 9A 80)
	//    split across fragment boundaries AND an interleaved Ping control frame!
	textPayload := "Hello-🚀-Fragmented-World"
	rawBytes := []byte(textPayload)
	// Split right in the middle of the 4-byte rocket emoji (index 6..10)
	part1 := rawBytes[:8]   // "Hello-" + first 2 bytes of 🚀
	part2 := rawBytes[8:15] // remaining 2 bytes of 🚀 + "-Frag"
	part3 := rawBytes[15:]  // "mented-World"

	pongCh := make(chan string, 1)
	conn.SetPongHandler(func(appData []byte) {
		pongCh <- string(appData)
	})

	if err := conn.writeRawFrame(ctx, false, false, OpText, part1); err != nil {
		t.Fatalf("fragment 1 write failed: %v", err)
	}
	// Send interleaved Ping in the middle of fragmentation!
	if err := conn.WritePing(ctx, []byte("mid-frag-ping")); err != nil {
		t.Fatalf("interleaved WritePing failed: %v", err)
	}
	if err := conn.writeRawFrame(ctx, false, false, OpContinuation, part2); err != nil {
		t.Fatalf("fragment 2 write failed: %v", err)
	}
	if err := conn.writeRawFrame(ctx, true, false, OpContinuation, part3); err != nil {
		t.Fatalf("fragment 3 write failed: %v", err)
	}

	op, echoed, err := conn.ReadMessage(ctx)
	if err != nil {
		t.Fatalf("ReadMessage after fragmentation failed: %v", err)
	}
	if op != OpcodeText || string(echoed) != textPayload {
		t.Fatalf("reassembled text = %q, want %q", string(echoed), textPayload)
	}

	select {
	case pongData := <-pongCh:
		if pongData != "mid-frag-ping" {
			t.Fatalf("pong payload = %q, want %q", pongData, "mid-frag-ping")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("did not receive Pong for interleaved Ping")
	}
}

func TestProtocolViolationsCloseCodesAndInvalidUTF8(t *testing.T) {
	router := NewRouter()
	router.OnText(func(ctx context.Context, session *Session, text string) error {
		return session.SendText(text)
	})
	cfg := DefaultServerConfig()
	upCfg := DefaultUpgraderConfig()
	upCfg.EnableCompression = false
	cfg.Upgrader = *NewUpgrader(upCfg)
	_, wsURL := startTestServer(t, cfg, router)

	dialRawConn := func(t *testing.T) *Conn {
		t.Helper()
		cliCfg := DefaultClientConfig()
		cliCfg.DisableReadLoop = true
		cli, err := Dial(context.Background(), wsURL, cliCfg)
		if err != nil {
			t.Fatalf("Dial failed: %v", err)
		}
		t.Cleanup(func() { _ = cli.Close(CloseNormalClosure, "") })
		return cli.Conn()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. Invalid UTF-8 in Text Frame -> Server must close with 1007 (CloseInvalidFramePayloadData)
	{
		conn := dialRawConn(t)
		invalidUTF8 := []byte{0xff, 0xfe, 0xfd}
		if err := conn.writeRawFrame(ctx, true, false, OpText, invalidUTF8); err != nil {
			t.Fatalf("writeRawFrame failed: %v", err)
		}
		_, _, err := conn.ReadMessage(ctx)
		var closeErr *CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != CloseInvalidFramePayloadData {
			t.Fatalf("expected CloseError(1007) on invalid UTF-8 text, got: %v", err)
		}
	}

	// 2. Unmasked client-to-server frame -> Server must close with 1002 (CloseProtocolError)
	{
		conn := dialRawConn(t)
		// Manually write unmasked text frame: FIN=1, OpText=1, MASK=0, len=2, "hi"
		_, _ = conn.NetConn().Write([]byte{0x81, 0x02, 'h', 'i'})
		_, _, err := conn.ReadMessage(ctx)
		var closeErr *CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != CloseProtocolError {
			t.Fatalf("expected CloseError(1002) on unmasked client frame, got: %v", err)
		}
	}

	// 3. Invalid wire close code (1005 is reserved and forbidden on the wire) -> Server must close with 1002
	{
		conn := dialRawConn(t)
		badClose := make([]byte, 2)
		binary.BigEndian.PutUint16(badClose, 1005)
		_ = conn.writeRawFrame(ctx, true, false, OpClose, badClose)
		_, _, err := conn.ReadMessage(ctx)
		var closeErr *CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != CloseProtocolError {
			t.Fatalf("expected CloseError(1002) on reserved wire close code 1005, got: %v", err)
		}
	}

	// 4. Non-minimal 16-bit extended payload length (lenCode=126 with length=50 < 126) -> 1002
	{
		conn := dialRawConn(t)
		raw := make([]byte, 4+4+50)
		raw[0] = 0x82 // FIN + Binary
		raw[1] = 0x80 | 126
		binary.BigEndian.PutUint16(raw[2:4], 50) // non-minimal!
		_, _ = conn.NetConn().Write(raw)
		_, _, err := conn.ReadMessage(ctx)
		var closeErr *CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != CloseProtocolError {
			t.Fatalf("expected CloseError(1002) on non-minimal 16-bit length, got: %v", err)
		}
	}
}

func TestPermessageDeflateAndZipBombDefense(t *testing.T) {
	router := NewRouter()
	router.OnText(func(ctx context.Context, session *Session, text string) error {
		return session.SendText(text)
	})
	cfg := DefaultServerConfig()
	upCfg := DefaultUpgraderConfig()
	upCfg.EnableCompression = true
	upCfg.CompressionMinBytes = 64
	upCfg.MaxMessageBytes = 4096 // 4 KiB max decompressed message size
	cfg.Upgrader = *NewUpgrader(upCfg)
	_, wsURL := startTestServer(t, cfg, router)

	cliCfg := DefaultClientConfig()
	cliCfg.EnableCompression = true
	cliCfg.CompressionMinBytes = 64
	cliCfg.DisableReadLoop = true
	cli, err := Dial(context.Background(), wsURL, cliCfg)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")
	if !cli.CompressionEnabled() {
		t.Fatalf("expected permessage-deflate compression to be negotiated")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. Valid compressed message round-trip (2 KiB highly compressible string <= 4 KiB limit)
	msg := strings.Repeat("RawGo-WebSocket-Compression-", 60)
	if err := cli.Conn().WriteText(ctx, msg); err != nil {
		t.Fatalf("WriteText failed: %v", err)
	}
	_, echoed, err := cli.Conn().ReadMessage(ctx)
	if err != nil {
		t.Fatalf("ReadMessage failed: %v", err)
	}
	if string(echoed) != msg {
		t.Fatalf("decompressed round-trip mismatch")
	}

	// 2. Zip-Bomb defense: 32 KiB of 'A' compresses to <100 bytes on the wire,
	//    but expands past the server's 4 KiB MaxMessageBytes limit!
	bombPayload := []byte(strings.Repeat("A", 32*1024))
	compressedBomb, err := compressDeflate(bombPayload, 6)
	if err != nil {
		t.Fatalf("compressDeflate failed: %v", err)
	}
	if len(compressedBomb) > 512 {
		t.Fatalf("expected compressed bomb to be tiny on wire, got %d bytes", len(compressedBomb))
	}
	if err := cli.Conn().writeRawFrame(ctx, true, true, OpText, compressedBomb); err != nil {
		t.Fatalf("writeRawFrame bomb failed: %v", err)
	}
	_, _, err = cli.Conn().ReadMessage(ctx)
	var closeErr *CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != CloseMessageTooBig {
		t.Fatalf("expected CloseError(1009 CloseMessageTooBig) on zip bomb, got: %v", err)
	}
}

func TestRouterPrecedenceConflictsMiddlewareAndBinaryOpcodes(t *testing.T) {
	r := NewRouter()
	var orderMu sync.Mutex
	var order []string
	afterDone := make(chan struct{}, 4)
	appendOrder := func(step string) {
		orderMu.Lock()
		order = append(order, step)
		orderMu.Unlock()
	}

	r.Use(func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			appendOrder("global-before")
			err := next(ctx)
			appendOrder("global-after")
			select {
			case afterDone <- struct{}{}:
			default:
			}
			return err
		}
	})

	grp := r.Group("rooms", func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			appendOrder("group-before")
			return next(ctx)
		}
	})

	// Static route vs parameterized pattern route vs wildcard route
	grp.On("general.info", func(ctx *Context) error {
		appendOrder("static-handler")
		return ctx.Reply(200, map[string]string{"matched": "static"})
	})
	grp.On(":roomId.info", func(ctx *Context) error {
		appendOrder("param-handler:" + ctx.Param("roomId"))
		return ctx.Reply(200, map[string]string{"matched": "param", "roomId": ctx.Param("roomId")})
	})
	grp.On("*.info", func(ctx *Context) error {
		appendOrder("wildcard-handler")
		return ctx.Reply(200, map[string]string{"matched": "wildcard"})
	})
	grp.On("archive.**", func(ctx *Context) error {
		return ctx.Reply(200, map[string]string{"matched": "multi-wild", "rest": ctx.Param("*")})
	})

	// Ambiguous route registration must return ErrRouteConflict
	if err := grp.RegisterRoute("{otherName}.info", func(ctx *Context) error { return nil }); !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict on ambiguous pattern route, got: %v", err)
	}
	if err := grp.RegisterRoute("general.info", func(ctx *Context) error { return nil }); !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict on duplicate static route, got: %v", err)
	}

	// Binary opcode route
	const opTelemetry uint16 = 0x0201
	r.OnBinaryOpcode(opTelemetry, func(ctx context.Context, session *Session, op uint16, payload []byte) error {
		_, out, _ := (BinaryOpcodeCodec{}).Encode(Envelope{
			BinaryOp:  op + 1,
			RawBinary: append([]byte("ack:"), payload...),
		})
		return session.SendBinary(out)
	})

	r.Freeze()
	_, wsURL := startTestServer(t, DefaultServerConfig(), r)

	cli, err := Dial(context.Background(), wsURL, DefaultClientConfig())
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. Exact static route wins over :roomId.info
	resp, err := cli.Call(ctx, "rooms.general.info", nil)
	if err != nil {
		t.Fatalf("Call static failed: %v", err)
	}
	var body map[string]string
	_ = resp.DecodePayload(&body)
	if body["matched"] != "static" {
		t.Fatalf("expected static route match, got %v", body)
	}
	<-afterDone
	orderMu.Lock()
	gotOrder := strings.Join(order, ",")
	orderMu.Unlock()
	if gotOrder != "global-before,group-before,static-handler,global-after" {
		t.Fatalf("unexpected middleware execution order: %s", gotOrder)
	}

	// 2. Named parameter route wins over anonymous single wildcard
	resp, err = cli.Call(ctx, "rooms.engineering.info", nil)
	if err != nil {
		t.Fatalf("Call param failed: %v", err)
	}
	_ = resp.DecodePayload(&body)
	if body["matched"] != "param" || body["roomId"] != "engineering" {
		t.Fatalf("expected param match with roomId=engineering, got %v", body)
	}

	// 3. Multi-segment wildcard route
	resp, err = cli.Call(ctx, "rooms/archive/2026/11/logs", nil)
	if err != nil {
		t.Fatalf("Call multi-wild failed: %v", err)
	}
	_ = resp.DecodePayload(&body)
	if body["matched"] != "multi-wild" || body["rest"] != "2026/11/logs" {
		t.Fatalf("expected multi-wild rest=2026/11/logs, got %v", body)
	}

	// 4. Unknown route returns structured CodeUnknownRoute (404)
	_, err = cli.Call(ctx, "rooms.nonexistent.route", nil)
	var wsErr *WSError
	if !errors.As(err, &wsErr) || wsErr.Code != CodeUnknownRoute {
		t.Fatalf("expected CodeUnknownRoute on unknown route, got: %v", err)
	}

	// 5. Binary opcode route dispatch
	binAckCh := make(chan []byte, 1)
	cli.Router().OnBinary(func(ctx context.Context, _ *Session, data []byte) error {
		binAckCh <- data
		return nil
	})
	_, frameBytes, _ := (BinaryOpcodeCodec{}).Encode(Envelope{
		BinaryOp:  opTelemetry,
		RawBinary: []byte("cpu=42"),
	})
	if err := cli.WriteBinary(ctx, frameBytes); err != nil {
		t.Fatalf("WriteBinary opcode failed: %v", err)
	}
	select {
	case rawAck := <-binAckCh:
		dec, err := (BinaryOpcodeCodec{}).Decode(OpcodeBinary, rawAck)
		if err != nil || dec.BinaryOp != opTelemetry+1 || string(dec.RawBinary) != "ack:cpu=42" {
			t.Fatalf("unexpected binary opcode response: op=%d payload=%q err=%v", dec.BinaryOp, string(dec.RawBinary), err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for binary opcode response")
	}
}

func TestBidirectionalRPCAndRemoteCancellation(t *testing.T) {
	serverHandlerCancelled := make(chan struct{}, 1)
	router := NewRouter()

	// Route that blocks until context is cancelled (to verify KindCancel from client)
	router.On("jobs.slow", func(ctx *Context) error {
		<-ctx.Context().Done()
		select {
		case serverHandlerCancelled <- struct{}{}:
		default:
		}
		return ctx.Context().Err()
	})

	// Route where the Server makes a reverse RPC call (Session.Call) back to the Client!
	router.On("client.inspect", func(ctx *Context) error {
		cResp, err := ctx.Session().Call(ctx.Context(), "device.status", map[string]string{"query": "battery"})
		if err != nil {
			return err
		}
		var status map[string]any
		_ = cResp.DecodePayload(&status)
		return ctx.Reply(200, map[string]any{
			"client_reported": status["battery"],
		})
	})

	_, wsURL := startTestServer(t, DefaultServerConfig(), router)
	cli, err := Dial(context.Background(), wsURL, DefaultClientConfig())
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")

	// Register client-side RPC handler for server-initiated Session.Call
	cli.On("device.status", func(ctx *Context) error {
		return ctx.Reply(200, map[string]any{"battery": 98})
	})

	// 1. Test bidirectional RPC (Client calls Server -> Server calls Client -> Client replies -> Server replies)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := cli.Call(ctx, "client.inspect", nil)
	if err != nil {
		t.Fatalf("bidirectional Call failed: %v", err)
	}
	var out map[string]any
	_ = resp.DecodePayload(&out)
	if out["client_reported"] != float64(98) {
		t.Fatalf("expected client_reported=98, got %v", out)
	}

	// 2. Test explicit remote cancellation: Client cancels context after 60ms -> sends KindCancel -> Server handler ctx is cancelled immediately!
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer shortCancel()
	_, err = cli.Call(shortCtx, "jobs.slow", nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout on slow RPC, got: %v", err)
	}
	select {
	case <-serverHandlerCancelled:
		// Server handler context was promptly cancelled by KindCancel!
	case <-time.After(1500 * time.Millisecond):
		t.Fatalf("server handler context was not cancelled after client KindCancel")
	}
}

func TestMultiTenantRoomsPresenceAuthzAndSlowConsumerPolicies(t *testing.T) {
	router := NewRouter()
	cfg := DefaultServerConfig()
	cfg.Authenticator = func(r *http.Request) (string, string, map[string]string, time.Time, error) {
		user := r.Header.Get("X-User")
		tenant := r.Header.Get("X-Tenant")
		role := r.Header.Get("X-Role")
		if user == "" {
			return "", "", nil, time.Time{}, errors.New("missing X-User")
		}
		return user, tenant, map[string]string{
			"role":          role,
			"authorization": "Bearer super-secret-token", // should be redacted in presence/events
		}, time.Time{}, nil
	}
	cfg.RoomAuthorizer = func(ctx context.Context, session *Session, room string, perm RoomPermission) error {
		if strings.HasPrefix(room, "admin.") && session.GetMeta("role") != "admin" {
			return errors.New("admin role required")
		}
		if perm == PermPublish && session.GetMeta("role") == "readonly" {
			return errors.New("readonly principal cannot publish")
		}
		return nil
	}

	srv, wsURL := startTestServer(t, cfg, router)

	dialTenantUser := func(tenant, user, role string) *Client {
		cCfg := DefaultClientConfig()
		cCfg.Headers = http.Header{
			"X-Tenant": []string{tenant},
			"X-User":   []string{user},
			"X-Role":   []string{role},
		}
		c, err := Dial(context.Background(), wsURL, cCfg)
		if err != nil {
			t.Fatalf("Dial(%s/%s) failed: %v", tenant, user, err)
		}
		t.Cleanup(func() { _ = c.Close(CloseNormalClosure, "") })
		return c
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	aliceA := dialTenantUser("tenant-a", "alice", "admin")
	bobA := dialTenantUser("tenant-a", "bob", "readonly")
	eveB := dialTenantUser("tenant-b", "eve", "admin")

	bobEvents := make(chan string, 4)
	eveEvents := make(chan string, 4)
	bobA.On("chat.msg", func(c *Context) error {
		var m map[string]string
		_ = c.Bind(&m)
		bobEvents <- m["text"]
		return nil
	})
	eveB.On("chat.msg", func(c *Context) error {
		var m map[string]string
		_ = c.Bind(&m)
		eveEvents <- m["text"]
		return nil
	})

	// Subscribe all 3 to room "general" (in their respective tenant namespaces)
	if err := aliceA.Subscribe(ctx, "general"); err != nil {
		t.Fatalf("alice Subscribe failed: %v", err)
	}
	if err := bobA.Subscribe(ctx, "general"); err != nil {
		t.Fatalf("bob Subscribe failed: %v", err)
	}
	if err := eveB.Subscribe(ctx, "general"); err != nil {
		t.Fatalf("eve Subscribe failed: %v", err)
	}

	// Verify bob (readonly) is forbidden from subscribing to "admin.audit"
	if err := bobA.Subscribe(ctx, "admin.audit"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected bob to be forbidden from admin.audit, got: %v", err)
	}
	// Verify bob (readonly) is forbidden from publishing to "general"
	if err := bobA.Publish(ctx, "general", "chat.msg", map[string]string{"text": "hi"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected readonly bob to be forbidden from publishing, got: %v", err)
	}

	// Verify Presence in tenant-a "general" has alice and bob with redacted authorization metadata
	presenceA := srv.Hub().RoomPresence("tenant-a", "general")
	if len(presenceA) != 2 {
		t.Fatalf("tenant-a presence count = %d, want 2", len(presenceA))
	}
	for _, p := range presenceA {
		if p.Meta["authorization"] != "[REDACTED]" {
			t.Fatalf("expected sensitive metadata to be redacted in presence, got %q", p.Meta["authorization"])
		}
	}

	// Alice publishes to "general" in tenant-a -> Bob receives it, Eve in tenant-b does NOT!
	if err := aliceA.Publish(ctx, "general", "chat.msg", map[string]string{"text": "hello-tenant-a"}); err != nil {
		t.Fatalf("alice Publish failed: %v", err)
	}
	select {
	case msg := <-bobEvents:
		if msg != "hello-tenant-a" {
			t.Fatalf("bob got %q, want hello-tenant-a", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for bob to receive room broadcast")
	}
	select {
	case msg := <-eveEvents:
		t.Fatalf("tenant-b eve leaked message from tenant-a: %q", msg)
	case <-time.After(80 * time.Millisecond):
		// Properly isolated!
	}

	// Disconnect bob and verify presence cleans up automatically
	_ = bobA.Close(CloseNormalClosure, "leaving")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.Hub().RoomPresence("tenant-a", "general")) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := len(srv.Hub().RoomPresence("tenant-a", "general")); got != 1 {
		t.Fatalf("presence count after bob disconnect = %d, want 1", got)
	}
}

func TestSlowConsumerQueuePolicies(t *testing.T) {
	// Test SlowConsumerDropOldest and SlowConsumerDropNewest directly on a Session queue
	for _, policy := range []SlowConsumerPolicy{SlowConsumerDropNewest, SlowConsumerDropOldest} {
		s := newSession("test-sess", nil, nil, nil, DefaultJSONCodec(), 3, 1024, policy, 8, nil)
		_ = s.SendText("msg-1")
		_ = s.SendText("msg-2")
		_ = s.SendText("msg-3")

		if policy == SlowConsumerDropNewest {
			err := s.SendText("msg-4")
			if !errors.Is(err, ErrSlowConsumer) {
				t.Fatalf("DropNewest expected ErrSlowConsumer, got %v", err)
			}
			if string(s.queue[0].data) != "msg-1" || string(s.queue[2].data) != "msg-3" {
				t.Fatalf("DropNewest corrupted queue contents")
			}
		} else {
			if err := s.SendText("msg-4"); err != nil {
				t.Fatalf("DropOldest expected nil error, got %v", err)
			}
			if len(s.queue) != 3 || string(s.queue[0].data) != "msg-2" || string(s.queue[2].data) != "msg-4" {
				t.Fatalf("DropOldest did not evict oldest item msg-1: got %q..%q", string(s.queue[0].data), string(s.queue[2].data))
			}
		}
	}
}

func TestTLSWSSClientSSRFProtectionAndAutoReconnect(t *testing.T) {
	// 1. Verify SSRF protection (BlockPrivateDestinations blocks 127.0.0.1 and localhost)
	ssrfCfg := DefaultClientConfig()
	ssrfCfg.BlockPrivateDestinations = true
	_, err := Dial(context.Background(), "ws://127.0.0.1:8080/ws", ssrfCfg)
	if !errors.Is(err, ErrDestinationBlocked) {
		t.Fatalf("expected ErrDestinationBlocked when dialing loopback with BlockPrivateDestinations=true, got: %v", err)
	}

	// 2. Verify wss:// TLS 1.2+ server & client
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate failed: %v", err)
	}
	certPool := x509.NewCertPool()
	parsedCert, _ := x509.ParseCertificate(der)
	certPool.AddCert(parsedCert)

	router := NewRouter()
	router.On("tls.ping", func(ctx *Context) error {
		return ctx.Reply(200, map[string]string{"tls": "ok"})
	})
	wsSrv := NewServer(DefaultServerConfig(), router)
	ts := httptest.NewUnstartedServer(wsSrv)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
	}
	ts.StartTLS()
	defer ts.Close()

	wssURL := "wss" + strings.TrimPrefix(ts.URL, "https")
	cliCfg := DefaultClientConfig()
	cliCfg.TLSConfig = &tls.Config{
		RootCAs:    certPool,
		ServerName: "127.0.0.1",
	}
	cli, err := Dial(context.Background(), wssURL, cliCfg)
	if err != nil {
		t.Fatalf("wss:// Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")

	resp, err := cli.Call(context.Background(), "tls.ping", nil)
	if err != nil || resp.Status != 200 {
		t.Fatalf("wss:// Call failed: %v", err)
	}

	// 3. Verify AutoReconnect + AuthRefreshHook + Subscription Restoration
	var refreshCalls atomic.Int32
	reconnectedCh := make(chan struct{}, 1)
	srv2, wsURL2 := startTestServer(t, DefaultServerConfig(), router)

	reconCfg := DefaultClientConfig()
	reconCfg.AutoReconnect = true
	reconCfg.ReconnectMinBackoff = 20 * time.Millisecond
	reconCfg.ReconnectMaxBackoff = 50 * time.Millisecond
	reconCfg.RestoreSubscriptionsOnReconnect = true
	reconCfg.AuthRefreshHook = func(ctx context.Context) (http.Header, error) {
		n := refreshCalls.Add(1)
		return http.Header{"X-Refreshed-Token": []string{fmt.Sprintf("tok-%d", n)}}, nil
	}
	reconCfg.OnReconnect = func(c *Client) {
		select {
		case reconnectedCh <- struct{}{}:
		default:
		}
	}

	reconCli, err := Dial(context.Background(), wsURL2, reconCfg)
	if err != nil {
		t.Fatalf("Dial reconCli failed: %v", err)
	}
	defer reconCli.Close(CloseNormalClosure, "done")

	if err := reconCli.Subscribe(context.Background(), "alerts"); err != nil {
		t.Fatalf("Subscribe alerts failed: %v", err)
	}

	// Force-close all server sessions to trigger client AutoReconnect
	srv2.Hub().mu.RLock()
	for _, s := range srv2.Hub().sessions {
		_ = s.Conn().NetConn().Close()
	}
	srv2.Hub().mu.RUnlock()

	select {
	case <-reconnectedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for client AutoReconnect")
	}

	if refreshCalls.Load() < 2 {
		t.Fatalf("expected AuthRefreshHook to be called on initial dial and reconnect, got %d", refreshCalls.Load())
	}

	// Wait briefly for restored subscription frame to be processed by server Hub
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv2.Hub().RoomPresence("default", "alerts")) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := len(srv2.Hub().RoomPresence("default", "alerts")); got != 1 {
		t.Fatalf("expected room subscription 'alerts' to be automatically restored on reconnect, presence=%d", got)
	}
}

func TestCredentialExpirationAndRateLimiting(t *testing.T) {
	router := NewRouter()
	router.On("echo", func(ctx *Context) error {
		return ctx.Reply(200, map[string]bool{"ok": true})
	})

	cfg := DefaultServerConfig()
	cfg.RateLimitPerSec = 2
	cfg.RateLimitBurst = 2
	var allowRevalidate atomic.Bool
	allowRevalidate.Store(true)

	cfg.Authenticator = func(r *http.Request) (string, string, map[string]string, time.Time, error) {
		// Expire credentials 50ms after connect
		return "user-1", "default", nil, time.Now().Add(50 * time.Millisecond), nil
	}
	cfg.CredentialRevalidator = func(ctx context.Context, session *Session) (time.Time, error) {
		if allowRevalidate.Load() {
			return time.Now().Add(50 * time.Millisecond), nil
		}
		return time.Time{}, errors.New("token revoked")
	}

	srv, wsURL := startTestServer(t, cfg, router)
	cli, err := Dial(context.Background(), wsURL, DefaultClientConfig())
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer cli.Close(CloseNormalClosure, "done")

	// Wait 70ms so initial credential expires, but CredentialRevalidator extends it!
	time.Sleep(70 * time.Millisecond)
	if _, err := cli.Call(context.Background(), "echo", nil); err != nil {
		t.Fatalf("expected Call to succeed after CredentialRevalidator extension, got: %v", err)
	}

	// Send a burst of events exceeding RateLimitBurst (2) to trigger rate limiting
	for i := 0; i < 6; i++ {
		_ = cli.SendEvent(context.Background(), "echo", nil)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if srv.Metrics().RateLimitDrops > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if srv.Metrics().RateLimitDrops == 0 {
		t.Fatalf("expected RateLimitDrops > 0 when exceeding per-session token bucket")
	}

	// Now revoke revalidation and wait 70ms; next message must close the session!
	allowRevalidate.Store(false)
	time.Sleep(70 * time.Millisecond)
	_, err = cli.Call(context.Background(), "echo", nil)
	if err == nil {
		t.Fatalf("expected Call to fail when CredentialRevalidator rejects expired session")
	}
}

func TestBrowserClientHandlerAsset(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/rawgo-ws.js", nil)
	rec := httptest.NewRecorder()
	BrowserClientHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/javascript") {
		t.Fatalf("Content-Type = %q, want application/javascript", ct)
	}
	body := rec.Body.String()
	for _, symbol := range []string{"class RawGoWSClient", "new WebSocket", "subscribe(", "call(", "kind: \"cancel\""} {
		if !strings.Contains(body, symbol) {
			t.Fatalf("BrowserClientJS missing expected implementation symbol %q", symbol)
		}
	}
}

func TestConcurrentSessionsAndRaceSafety(t *testing.T) {
	router := NewRouter()
	router.On("work.compute", func(ctx *Context) error {
		var in map[string]int
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		return ctx.Reply(200, map[string]int{"result": in["n"] * 2})
	})

	srv, wsURL := startTestServer(t, DefaultServerConfig(), router)

	const numClients = 8
	const callsPerClient = 15
	var wg sync.WaitGroup
	errCh := make(chan error, numClients*callsPerClient)

	for i := 0; i < numClients; i++ {
		wg.Add(1)
		go func(cid int) {
			defer wg.Done()
			cli, err := Dial(context.Background(), wsURL, DefaultClientConfig())
			if err != nil {
				errCh <- err
				return
			}
			defer cli.Close(CloseNormalClosure, "done")

			_ = cli.Subscribe(context.Background(), "shared")
			for j := 0; j < callsPerClient; j++ {
				resp, err := cli.Call(context.Background(), "work.compute", map[string]int{"n": j})
				if err != nil {
					errCh <- err
					return
				}
				var out map[string]int
				if err := json.Unmarshal(resp.Payload, &out); err != nil || out["result"] != j*2 {
					errCh <- fmt.Errorf("unexpected result: %v (err=%v)", out, err)
					return
				}
			}
		}(i)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent worker error: %v", err)
	}

	m := srv.Metrics()
	if m.TotalUpgrades < numClients || m.TotalRPCRequests < numClients*callsPerClient {
		t.Fatalf("unexpected metrics snapshot: %+v", m)
	}
	_ = bufio.MaxScanTokenSize
	_ = io.EOF
}

func TestBrowserClientJSRealWebSocketInterop(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH; skipping live JS WebSocket interop test")
	}

	serverCancelled := make(chan struct{}, 1)
	router := NewRouter()
	router.On("math.add", func(ctx *Context) error {
		var in struct {
			A int `json:"a"`
			B int `json:"b"`
		}
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		// Also test Server -> Browser Client RPC inside this handler!
		jsResp, err := ctx.Session().Call(ctx.Context(), "browser.info", map[string]string{"ask": "ua"})
		if err != nil {
			return err
		}
		var jsData map[string]string
		_ = jsResp.DecodePayload(&jsData)
		return ctx.Reply(200, map[string]any{
			"sum":   in.A + in.B,
			"agent": jsData["agent"],
		})
	})

	router.On("slow.op", func(ctx *Context) error {
		<-ctx.Context().Done()
		select {
		case serverCancelled <- struct{}{}:
		default:
		}
		return ctx.Context().Err()
	})

	_, wsURL := startTestServer(t, DefaultServerConfig(), router)

	jsScript := BrowserClientJS + fmt.Sprintf(`
(async () => {
  if (typeof WebSocket === "undefined") {
    console.log("SKIP_NO_WEBSOCKET");
    process.exit(0);
  }
  const client = new RawGoWSClient(%q, { autoReconnect: false, heartbeatIntervalMs: 50 });
  const receivedRoomEvents = [];

  client.on("browser.info", async (payload) => {
    return { agent: "RawGo-JS-Test-" + payload.ask };
  });

  client.on("room.event", (payload) => {
    receivedRoomEvents.push(payload.msg);
  });

  await client.connect();

  // 1. Bidirectional RPC (JS -> Go -> JS -> Go -> JS)
  const rpcRes = await client.call("math.add", { a: 19, b: 23 });
  if (!rpcRes.payload || rpcRes.payload.sum !== 42 || rpcRes.payload.agent !== "RawGo-JS-Test-ua") {
    throw new Error("Unexpected RPC response: " + JSON.stringify(rpcRes));
  }

  // 2. Room subscribe + publish + event receipt
  await client.subscribe("live");
  await client.publish("live", "room.event", { msg: "from-browser-js" });
  await new Promise((r) => setTimeout(r, 40));
  if (receivedRoomEvents.length !== 1 || receivedRoomEvents[0] !== "from-browser-js") {
    throw new Error("Expected room.event, got: " + JSON.stringify(receivedRoomEvents));
  }

  // 3. AbortController cancellation sends KindCancel to Go server
  const ac = new AbortController();
  setTimeout(() => ac.abort(), 40);
  let abortedOk = false;
  try {
    await client.call("slow.op", {}, { signal: ac.signal });
  } catch (err) {
    abortedOk = true;
  }
  if (!abortedOk) {
    throw new Error("Expected aborted call to reject");
  }

  client.close(1000, "js test complete");
  console.log("JS_INTEROP_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`, wsURL)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, "-e", jsScript)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node execution of BrowserClientJS failed: %v\nOutput:\n%s", err, string(out))
	}
	if strings.Contains(string(out), "SKIP_NO_WEBSOCKET") {
		t.Skip("Node runtime does not expose global WebSocket")
	}
	if !strings.Contains(string(out), "JS_INTEROP_OK") {
		t.Fatalf("unexpected JS output: %s", string(out))
	}
	select {
	case <-serverCancelled:
	case <-time.After(time.Second):
		t.Fatalf("Go server handler was not cancelled by JS AbortSignal KindCancel frame")
	}
}

func TestClientCustomHostHeaderAndCRLFRejection(t *testing.T) {
	var observedHost atomic.Value
	rtr := NewRouter()
	rtr.On("ping", func(c *Context) error {
		return c.Reply(200, map[string]string{"ok": "true"})
	})
	srv := NewServer(DefaultServerConfig(), rtr)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		observedHost.Store(r.Host)
		srv.ServeHTTP(w, r)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	wsURL := "ws://" + strings.TrimPrefix(ts.URL, "http://") + "/ws"

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Valid custom virtual-host header is sent as single Host header
	goodCfg := DefaultClientConfig()
	goodCfg.Headers = http.Header{"Host": []string{"tenant-a.forge.local"}}
	cli, err := Dial(ctx, wsURL, goodCfg)
	if err != nil {
		t.Fatalf("Dial with custom Host failed: %v", err)
	}
	env, err := cli.Call(ctx, "ping", map[string]string{})
	_ = cli.Close(CloseNormalClosure, "done")
	if err != nil || env.Status != 200 {
		t.Fatalf("Call(ping): env=%+v err=%v", env, err)
	}
	if got, _ := observedHost.Load().(string); got != "tenant-a.forge.local" {
		t.Fatalf("expected HTTP upgrade Host header tenant-a.forge.local, got %q", got)
	}

	// 2. CRLF header injection in Host or custom headers must be rejected before wire write
	badCfg := DefaultClientConfig()
	badCfg.Headers = http.Header{"Host": []string{"evil.local\r\nX-Injected: pwned"}}
	if _, err := Dial(ctx, wsURL, badCfg); err == nil {
		t.Fatalf("expected CRLF-injected Host header to be rejected")
	}
	badHdrCfg := DefaultClientConfig()
	badHdrCfg.Headers = http.Header{"X-Custom": []string{"ok\r\nX-Smuggled: 1"}}
	if _, err := Dial(ctx, wsURL, badHdrCfg); err == nil {
		t.Fatalf("expected CRLF-injected request header value to be rejected")
	}
}
