package bridge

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
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func generateBridgeTestPKI(t *testing.T) (caPEM, goodCertPEM, goodKeyPEM, badCertPEM, badKeyPEM []byte) {
	t.Helper()
	caPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Bridge Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caPriv.PublicKey, caPriv)
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	mkServer := func(serial int64, cn, dns string) ([]byte, []byte) {
		priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			DNSNames:     []string{dns, "localhost"},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, caCert, &priv.PublicKey, caPriv)
		keyDER, _ := x509.MarshalECPrivateKey(priv)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	}
	goodCertPEM, goodKeyPEM = mkServer(2, "php-worker-trusted", "php.rawgo.internal")
	badCertPEM, badKeyPEM = mkServer(3, "untrusted-peer", "rogue.rawgo.internal")
	return
}

func TestDestinationPolicySSRFUnixAndUpstreamMTLSIdentity(t *testing.T) {
	sockDir := t.TempDir()
	policy := DefaultLocalWorkerPolicy()
	policy.AllowedUnixSocketPrefixes = []string{sockDir}
	policy.AllowedPorts = []int{8080, 9000}

	ctx := context.Background()

	forbidden := []TargetEndpoint{
		{Network: "tcp", Address: "169.254.169.254:8080"}, // Cloud metadata IPv4
		{Network: "tcp", Address: "[fe80::1]:8080"},       // Link-local IPv6
		{Network: "tcp", Address: "0.0.0.0:8080"},         // Unspecified
		{Network: "tcp", Address: "255.255.255.255:8080"}, // Broadcast
		{Network: "tcp", Address: "10.0.0.8:8080"},        // RFC1918 private
		{Network: "tcp", Address: "192.168.1.20:8080"},    // RFC1918 private
		{Network: "tcp", Address: "100.64.1.2:8080"},      // CGNAT RFC6598
		{Network: "tcp", Address: "8.8.8.8:8080"},         // Public internet
		{Network: "tcp", Address: "127.0.0.1:22"},         // Disallowed port
		{Network: "unix", Address: "relative/worker.sock"},
		{Network: "unix", Address: filepath.Join(sockDir, "..", "escape.sock")},
		{Network: "unix", Address: "/var/run/outside.sock"},
	}

	for _, ep := range forbidden {
		err := policy.ValidateTarget(ctx, ep)
		if err == nil || !errors.Is(err, ErrDestinationForbidden) {
			t.Fatalf("expected ErrDestinationForbidden for %s, got %v", ep, err)
		}
	}

	// Valid loopback & canonical Unix socket inside AllowedUnixSocketPrefixes succeed.
	if err := policy.ValidateTarget(ctx, TargetEndpoint{Network: "tcp", Address: "127.0.0.1:8080"}); err != nil {
		t.Fatalf("expected valid loopback target, got %v", err)
	}
	if err := policy.ValidateTarget(ctx, TargetEndpoint{Network: "unix", Address: filepath.Join(sockDir, "worker.sock")}); err != nil {
		t.Fatalf("expected valid unix socket target, got %v", err)
	}

	// Verify upstream TLS peer identity check (AllowedPeerCNs / AllowedPeerDNSNames).
	caPEM, goodCertPEM, goodKeyPEM, badCertPEM, badKeyPEM := generateBridgeTestPKI(t)
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caPEM)
	goodCert, _ := tls.X509KeyPair(goodCertPEM, goodKeyPEM)
	badCert, _ := tls.X509KeyPair(badCertPEM, badKeyPEM)

	startTLSUpstream := func(cert tls.Certificate) (string, func()) {
		ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		})
		if err != nil {
			t.Fatalf("tls.Listen: %v", err)
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					defer func() { _ = conn.Close() }()
					_, _ = conn.Write([]byte("ok"))
				}(c)
			}
		}()
		return ln.Addr().String(), func() { _ = ln.Close() }
	}

	goodAddr, closeGood := startTLSUpstream(goodCert)
	defer closeGood()
	badAddr, closeBad := startTLSUpstream(badCert)
	defer closeBad()

	tlsPolicy := DefaultLocalWorkerPolicy()
	goodConn, err := DialValidatedStream(ctx, TargetEndpoint{
		Network:        "tcp",
		Address:        goodAddr,
		TLSConfig:      &tls.Config{RootCAs: caPool, ServerName: "localhost"},
		AllowedPeerCNs: []string{"php-worker-trusted"},
	}, tlsPolicy, 2*time.Second)
	if err != nil {
		t.Fatalf("expected trusted upstream TLS dial to succeed, got %v", err)
	}
	_ = goodConn.Close()

	_, badErr := DialValidatedStream(ctx, TargetEndpoint{
		Network:        "tcp",
		Address:        badAddr,
		TLSConfig:      &tls.Config{RootCAs: caPool, ServerName: "localhost"},
		AllowedPeerCNs: []string{"php-worker-trusted"},
	}, tlsPolicy, 2*time.Second)
	if badErr == nil || CategoryOf(badErr) != CategoryPolicyRejected {
		t.Fatalf("expected untrusted upstream peer CN to be rejected with POLICY_REJECTED, got %v", badErr)
	}
}

func TestHeaderSanitizationAndSecretRedaction(t *testing.T) {
	in := make(http.Header)
	in.Set("Connection", "keep-alive, X-Custom-Hop")
	in.Set("X-Custom-Hop", "drop-me")
	in.Set("X-Raw-Secret", "spoofed-by-attacker")
	in.Set("X-Rawgo-Internal-Role", "spoofed-root")
	in.Set("X-Forwarded-For", "1.2.3.4")
	in.Set("X-Forwarded-Proto", "https")
	in.Set("Authorization", "Bearer user-jwt")

	hp := DefaultForwardedHeaderPolicy()
	hp.InjectUpstreamHeaders = map[string]string{
		"X-Raw-Secret": "trusted-bridge-secret",
	}

	san := SanitizeForwardedHeaders(in, "203.0.113.9:51234", "app.example.test", false, false, hp)
	if san.Get("X-Custom-Hop") != "" || san.Get("Connection") != "" {
		t.Fatalf("hop-by-hop headers were not stripped: %v", san)
	}
	if san.Get("X-Rawgo-Internal-Role") != "" {
		t.Fatalf("spoofed X-Rawgo-Internal-* header was not stripped")
	}
	if san.Get("X-Raw-Secret") != "trusted-bridge-secret" {
		t.Fatalf("expected injected X-Raw-Secret, got %q", san.Get("X-Raw-Secret"))
	}
	if san.Get("X-Forwarded-For") != "203.0.113.9" || san.Get("X-Forwarded-Proto") != "http" {
		t.Fatalf("spoofed X-Forwarded-* headers were not overwritten: %v", san)
	}

	redacted := RedactHeaders(san)
	if redacted["Authorization"] != "[REDACTED]" || redacted["X-Raw-Secret"] != "[REDACTED]" {
		t.Fatalf("secrets not redacted in diagnostic headers: %v", redacted)
	}
}

func TestTCPRelayHalfCloseOverloadAndUncertainOutcomeNoReplay(t *testing.T) {
	// 1. Half-close TCP relay over Unix socket.
	sockPath := filepath.Join("/tmp", fmt.Sprintf("rawgo-tcprelay-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(sockPath)
	defer func() { _ = os.Remove(sockPath) }()

	unixLn, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = unixLn.Close() }()

	go func() {
		for {
			c, err := unixLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				payload, _ := io.ReadAll(conn) // Waits for CloseWrite EOF from relay!
				_, _ = conn.Write(append([]byte("UNIX-UPPER:"), bytes.ToUpper(payload)...))
				_ = halfCloseWrite(conn)
			}(c)
		}
	}()

	relay, err := NewTCPRelay(DefaultTCPRelayConfig(TargetEndpoint{Network: "unix", Address: sockPath}))
	if err != nil {
		t.Fatalf("NewTCPRelay: %v", err)
	}
	defer func() { _ = relay.Shutdown(context.Background()) }()

	frontLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer func() { _ = frontLn.Close() }()
	go func() {
		for {
			c, err := frontLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				_ = relay.HandleConn(context.Background(), conn)
			}(c)
		}
	}()

	cli, err := net.Dial("tcp", frontLn.Addr().String())
	if err != nil {
		t.Fatalf("dial front: %v", err)
	}
	_, _ = cli.Write([]byte("hello half close"))
	_ = cli.(*net.TCPConn).CloseWrite()
	out, err := io.ReadAll(cli)
	_ = cli.Close()
	if err != nil || string(out) != "UNIX-UPPER:HELLO HALF CLOSE" {
		t.Fatalf("unexpected TCP->Unix half-close result %q err=%v", string(out), err)
	}

	// 2. Upstream crash/RST after receiving bytes -> UncertainOutcome=true, attempts == 1 (NO replay).
	var upstreamAccepts atomic.Int32
	rstLn, _ := net.Listen("tcp", "127.0.0.1:0")
	defer func() { _ = rstLn.Close() }()
	go func() {
		for {
			c, err := rstLn.Accept()
			if err != nil {
				return
			}
			upstreamAccepts.Add(1)
			buf := make([]byte, 64)
			_, _ = c.Read(buf)
			// Force TCP RST after reading payload without sending response!
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
			_ = c.Close()
		}
	}()

	rstRelay, _ := NewTCPRelay(DefaultTCPRelayConfig(TargetEndpoint{Network: "tcp", Address: rstLn.Addr().String()}))
	defer func() { _ = rstRelay.Shutdown(context.Background()) }()

	c1, c2 := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- rstRelay.HandleConn(context.Background(), c2)
	}()
	_, _ = c1.Write([]byte("mutate-ledger-entry"))
	_ = c1.Close()

	relayErr := <-errCh
	if !IsUncertainOutcome(relayErr) || StageOf(relayErr) != StageDispatchedUncertain {
		t.Fatalf("expected StageDispatchedUncertain / UncertainOutcome=true on post-write upstream RST, got %v", relayErr)
	}
	if upstreamAccepts.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream attempt (zero silent replay), got %d", upstreamAccepts.Load())
	}
}

func TestUDPRelayBoundariesSessionCapAmplificationAndIdleSweep(t *testing.T) {
	upPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen upstream UDP: %v", err)
	}
	defer func() { _ = upPC.Close() }()

	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := upPC.ReadFrom(buf)
			if err != nil {
				return
			}
			msg := string(buf[:n])
			if msg == "AMPLIFY" {
				_, _ = upPC.WriteTo(bytes.Repeat([]byte("Z"), 64), addr)
				continue
			}
			_, _ = upPC.WriteTo([]byte("ECHO:"+msg), addr)
		}
	}()

	uCfg := DefaultUDPRelayConfig(TargetEndpoint{Network: "udp", Address: upPC.LocalAddr().String()})
	uCfg.MaxSessions = 2
	uCfg.SessionIdleTTL = 100 * time.Millisecond
	uCfg.MaxAmplificationFactor = 2

	relay, err := NewUDPRelay(uCfg)
	if err != nil {
		t.Fatalf("NewUDPRelay: %v", err)
	}
	defer func() { _ = relay.Shutdown(context.Background()) }()

	frontPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen front UDP: %v", err)
	}
	defer func() { _ = frontPC.Close() }()

	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := frontPC.ReadFrom(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			_ = relay.HandlePacket(context.Background(), frontPC, addr, pkt)
		}
	}()

	p1, _ := net.Dial("udp", frontPC.LocalAddr().String())
	defer func() { _ = p1.Close() }()
	_ = p1.SetDeadline(time.Now().Add(time.Second))

	// 1. Exact datagram boundaries preserved.
	_, _ = p1.Write([]byte("payload-one"))
	_, _ = p1.Write([]byte("payload-two"))
	seen := make(map[string]bool)
	rbuf := make([]byte, 128)
	for i := 0; i < 2; i++ {
		n, err := p1.Read(rbuf)
		if err != nil {
			t.Fatalf("UDP read #%d: %v", i, err)
		}
		seen[string(rbuf[:n])] = true
	}
	if !seen["ECHO:payload-one"] || !seen["ECHO:payload-two"] {
		t.Fatalf("UDP boundaries not preserved: %v", seen)
	}

	// 2. Amplification cap drops oversized upstream reply (7 bytes * 2 = 14 < 64).
	_, _ = p1.Write([]byte("AMPLIFY"))
	time.Sleep(40 * time.Millisecond)
	if relay.Metrics().Snapshot().UDPAmplificationDrops == 0 {
		t.Fatalf("expected UDPAmplificationDrops > 0")
	}

	// 3. MaxSessions=2 rejects 3rd distinct peer while first 2 sessions are active.
	p2, _ := net.Dial("udp", frontPC.LocalAddr().String())
	defer func() { _ = p2.Close() }()
	p3, _ := net.Dial("udp", frontPC.LocalAddr().String())
	defer func() { _ = p3.Close() }()
	_, _ = p2.Write([]byte("payload-peer2"))
	_ = p2.SetDeadline(time.Now().Add(time.Second))
	_, _ = p2.Read(rbuf)

	_, _ = p3.Write([]byte("peer3"))
	time.Sleep(30 * time.Millisecond)
	if relay.Metrics().Snapshot().OverloadRejections == 0 {
		t.Fatalf("expected OverloadRejections > 0 when 3rd peer exceeds MaxSessions=2")
	}

	// 4. Wait past SessionIdleTTL (100ms) and verify all upstream sockets are reclaimed.
	time.Sleep(220 * time.Millisecond)
	if active := relay.ActiveSessionCount(); active != 0 {
		t.Fatalf("expected 0 active UDP sessions after SessionIdleTTL sweep, got %d", active)
	}
}

func TestHTTPRelaySSEStreamingWebSocketBufferedFramesAndNonReplay(t *testing.T) {
	var postAttempts atomic.Int32

	upMux := http.NewServeMux()
	upMux.HandleFunc("/sse", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Raw-Secret", "never-leak-to-client")
		w.WriteHeader(http.StatusOK)
		rc := http.NewResponseController(w)
		for i := 1; i <= 3; i++ {
			_, _ = fmt.Fprintf(w, "data: tick-%d\n\n", i)
			_ = rc.Flush()
			time.Sleep(10 * time.Millisecond)
		}
	})
	upMux.HandleFunc("/crash-after-body", func(w http.ResponseWriter, r *http.Request) {
		postAttempts.Add(1)
		_, _ = io.ReadAll(r.Body)
		rc := http.NewResponseController(w)
		conn, _, err := rc.Hijack()
		if err == nil {
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
			_ = conn.Close()
		}
	})
	upMux.HandleFunc("/ws-pipe", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Raw-Secret") != "bridge-secret-1" {
			http.Error(w, "missing secret", http.StatusUnauthorized)
			return
		}
		rc := http.NewResponseController(w)
		conn, rw, err := rc.Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		// Send 101 AND an immediate post-101 server greeting in the SAME write!
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nSRV_IMMEDIATE|"))
		var firstBuf [14]byte
		if _, err := io.ReadFull(rw, firstBuf[:]); err == nil {
			_, _ = conn.Write(append([]byte("ECHO:"), firstBuf[:]...))
		}
	})

	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
	}
	upSrv := &http.Server{Handler: upMux}
	go func() { _ = upSrv.Serve(upLn) }()
	defer func() { _ = upSrv.Close() }()

	hCfg := DefaultHTTPRelayConfig(TargetEndpoint{Network: "tcp", Address: upLn.Addr().String()})
	hCfg.HeaderPolicy.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "bridge-secret-1"}
	relay, err := NewHTTPRelay(hCfg)
	if err != nil {
		t.Fatalf("NewHTTPRelay: %v", err)
	}
	defer func() { _ = relay.Shutdown(context.Background()) }()

	frontLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen front: %v", err)
	}
	frontSrv := &http.Server{Handler: relay}
	go func() { _ = frontSrv.Serve(frontLn) }()
	defer func() { _ = frontSrv.Close() }()

	frontAddr := frontLn.Addr().String()

	// 1. SSE streaming + secret header stripping.
	sseResp, err := http.Get("http://" + frontAddr + "/sse")
	if err != nil {
		t.Fatalf("GET /sse: %v", err)
	}
	if sseResp.Header.Get("X-Raw-Secret") != "" {
		t.Fatalf("HTTPRelay leaked internal X-Raw-Secret response header!")
	}
	sseBody, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if !strings.Contains(string(sseBody), "tick-1") || !strings.Contains(string(sseBody), "tick-3") {
		t.Fatalf("incomplete SSE stream: %q", string(sseBody))
	}

	// 2. WebSocket upgrade with BOTH client-pipelined AND server-pipelined post-handshake bytes!
	wsConn, err := net.Dial("tcp", frontAddr)
	if err != nil {
		t.Fatalf("dial ws front: %v", err)
	}
	pipelinedReq := "GET /ws-pipe HTTP/1.1\r\n" +
		"Host: " + frontAddr + "\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"X-Raw-Secret: attacker-forged\r\n\r\n" +
		"CLI_PIPELINED!"
	_, _ = wsConn.Write([]byte(pipelinedReq))

	wsReader := bufio.NewReader(wsConn)
	wsHTTPResp, err := http.ReadResponse(wsReader, nil)
	if err != nil || wsHTTPResp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got resp=%v err=%v", wsHTTPResp, err)
	}
	postUpgradeBytes := make([]byte, len("SRV_IMMEDIATE|ECHO:CLI_PIPELINED!"))
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(wsReader, postUpgradeBytes); err != nil {
		t.Fatalf("failed reading post-upgrade WS stream bytes: %v", err)
	}
	_ = wsConn.Close()
	if string(postUpgradeBytes) != "SRV_IMMEDIATE|ECHO:CLI_PIPELINED!" {
		t.Fatalf("buffered post-upgrade bytes lost: got %q", string(postUpgradeBytes))
	}

	// 3. Upstream crash after POST body dispatch -> 502 + Uncertain=true + ZERO replay!
	crashResp, err := http.Post("http://"+frontAddr+"/crash-after-body", "application/json", strings.NewReader(`{"charge":500}`))
	if err != nil {
		t.Fatalf("POST /crash-after-body transport err: %v", err)
	}
	_ = crashResp.Body.Close()
	if crashResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway, got %d", crashResp.StatusCode)
	}
	if crashResp.Header.Get("X-Rawgo-Bridge-Uncertain") != "true" ||
		crashResp.Header.Get("X-Rawgo-Bridge-Category") != string(CategoryUncertainOutcome) {
		t.Fatalf("expected uncertain outcome headers on crashed POST, got %v", crashResp.Header)
	}
	if postAttempts.Load() != 1 {
		t.Fatalf("expected 1 POST attempt (zero silent replay), got %d", postAttempts.Load())
	}
}

func TestWireV1NegotiationUnaryStreamingWireCancelIncompatiblePeerAndUncertainOutcome(t *testing.T) {
	sockPath := filepath.Join("/tmp", fmt.Sprintf("rawgo-bridgev1-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(sockPath)
	defer func() { _ = os.Remove(sockPath) }()

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srv := NewServer(DefaultServerConfig("test-worker"))
	srv.Handle("math.upper", func(_ context.Context, call *CallContext) (*CallResponse, error) {
		return &CallResponse{
			Status:      200,
			ContentType: "text/plain",
			Headers:     map[string]string{"worker": "go"},
			Payload:     bytes.ToUpper(call.Payload),
		}, nil
	})

	cancelObserved := make(chan struct{}, 1)
	srv.HandleStream("job.stream", func(cCtx context.Context, call *CallContext, sw *StreamWriter) (*CallResponse, error) {
		if string(call.Payload) == "wait-for-cancel" {
			_ = sw.Send("text/plain", []byte("started"))
			<-cCtx.Done()
			select {
			case cancelObserved <- struct{}{}:
			default:
			}
			return nil, cCtx.Err()
		}
		for i := 1; i <= 3; i++ {
			if err := sw.Send("application/json", []byte(fmt.Sprintf(`{"step":%d}`, i))); err != nil {
				return nil, err
			}
		}
		return &CallResponse{Status: 200, Payload: []byte(`{"done":true}`)}, nil
	})

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = srv.Serve(srvCtx, ln) }()

	pool, err := NewClientPool(DefaultClientConfig(TargetEndpoint{Network: "unix", Address: sockPath}))
	if err != nil {
		t.Fatalf("NewClientPool: %v", err)
	}
	defer func() { _ = pool.Close() }()

	// 1. Concurrent unary calls over multiplexed pool.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			msg := fmt.Sprintf("task-%d", idx)
			resp, cErr := pool.Call(context.Background(), CallRequest{
				Operation: "math.upper",
				Payload:   []byte(msg),
			})
			if cErr != nil || string(resp.Payload) != strings.ToUpper(msg) {
				t.Errorf("concurrent call %d failed: resp=%v err=%v", idx, resp, cErr)
			}
		}(i)
	}
	wg.Wait()

	// 2. Streaming chunks + terminal STREAM_END.
	var chunks []string
	endResp, err := pool.CallStream(context.Background(), CallRequest{
		Operation: "job.stream",
		Payload:   []byte("three-steps"),
	}, func(ch StreamChunk) error {
		chunks = append(chunks, string(ch.Payload))
		return nil
	})
	if err != nil || len(chunks) != 3 || string(endResp.Payload) != `{"done":true}` {
		t.Fatalf("streaming call mismatch: chunks=%v end=%v err=%v", chunks, endResp, err)
	}

	// 3. Cooperative cross-hop wire cancellation (FrameCancel).
	cCtx, cCancel := context.WithCancel(context.Background())
	_, streamErr := pool.CallStream(cCtx, CallRequest{
		Operation: "job.stream",
		Payload:   []byte("wait-for-cancel"),
	}, func(ch StreamChunk) error {
		if string(ch.Payload) == "started" {
			cCancel()
		}
		return nil
	})
	if streamErr == nil || CategoryOf(streamErr) != CategoryDownstreamCancelled {
		t.Fatalf("expected CategoryDownstreamCancelled, got %v", streamErr)
	}
	select {
	case <-cancelObserved:
	case <-time.After(time.Second):
		t.Fatalf("worker handler context was not cancelled by wire FrameCancel")
	}

	// 4. Incompatible peer rejection (missing capability & bad major version).
	incompCfg := DefaultClientConfig(TargetEndpoint{Network: "unix", Address: sockPath})
	incompCfg.RequiredCapabilities = []string{"quantum-accelerator-v9"}
	if _, err := DialClient(context.Background(), incompCfg); err == nil || CategoryOf(err) != CategoryIncompatibleContract {
		t.Fatalf("expected CategoryIncompatibleContract for missing capability, got %v", err)
	}

	rawBadVer, _ := net.Dial("unix", sockPath)
	badFrame := make([]byte, WireHeaderSize)
	copy(badFrame[0:4], WireMagicBytes[:])
	badFrame[4] = 9 // unsupported major version 9.0
	_, _ = rawBadVer.Write(badFrame)
	ackF, _ := DecodeFrame(rawBadVer, DefaultMaxMetaBytes, DefaultMaxPayloadBytes)
	_ = rawBadVer.Close()
	if ackF == nil || ackF.Type != FrameHelloAck {
		t.Fatalf("expected deterministic HELLO_ACK rejection frame on unsupported major version")
	}
	var rejAck HelloAckMeta
	_ = json.Unmarshal(ackF.Meta, &rejAck)
	if rejAck.Accepted || rejAck.RejectCode != "UNSUPPORTED_WIRE_VERSION" {
		t.Fatalf("unexpected version rejection ack: %+v", rejAck)
	}

	// 5. Worker crash mid-call -> UncertainOutcome=true, attempts==1 (never replayed), then recovery on next call!
	var crashWorkerCalls atomic.Int32
	crashSock := filepath.Join("/tmp", fmt.Sprintf("rawgo-bridgev1-crash-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(crashSock)
	defer func() { _ = os.Remove(crashSock) }()
	crashLn, _ := net.Listen("unix", crashSock)
	defer func() { _ = crashLn.Close() }()

	go func() {
		for {
			c, err := crashLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				hf, err := DecodeFrame(conn, DefaultMaxMetaBytes, DefaultMaxPayloadBytes)
				if err != nil || hf.Type != FrameHello {
					return
				}
				am, _ := marshalMeta(HelloAckMeta{
					Accepted:     true,
					Contract:     ContractName,
					Runtime:      "mock-worker",
					Capabilities: []string{CapUnary},
				})
				_ = EncodeFrame(conn, &Frame{Type: FrameHelloAck, Meta: am}, DefaultMaxMetaBytes, DefaultMaxPayloadBytes)
				for {
					cf, err := DecodeFrame(conn, DefaultMaxMetaBytes, DefaultMaxPayloadBytes)
					if err != nil {
						return
					}
					n := crashWorkerCalls.Add(1)
					if n == 1 {
						// Crash right after reading FrameCall #1!
						return
					}
					rm, _ := marshalMeta(ResponseMeta{Status: 200})
					_ = EncodeFrame(conn, &Frame{
						Type:          FrameResponse,
						CorrelationID: cf.CorrelationID,
						Meta:          rm,
						Payload:       []byte("recovered"),
					}, DefaultMaxMetaBytes, DefaultMaxPayloadBytes)
				}
			}(c)
		}
	}()

	cPoolCfg := DefaultClientConfig(TargetEndpoint{Network: "unix", Address: crashSock})
	cPoolCfg.MaxPoolSize = 1
	cPool, _ := NewClientPool(cPoolCfg)
	defer func() { _ = cPool.Close() }()

	_, firstErr := cPool.Call(context.Background(), CallRequest{Operation: "mutate.once", Payload: []byte("1")})
	if !IsUncertainOutcome(firstErr) || StageOf(firstErr) != StageDispatchedUncertain {
		t.Fatalf("expected StageDispatchedUncertain on worker crash in-flight, got %v", firstErr)
	}
	if crashWorkerCalls.Load() != 1 {
		t.Fatalf("expected 1 worker call (zero silent replay), got %d", crashWorkerCalls.Load())
	}

	// Next explicit caller invocation automatically replaces the dead connection and succeeds!
	recResp, recErr := cPool.Call(context.Background(), CallRequest{Operation: "mutate.once", Payload: []byte("2")})
	if recErr != nil || string(recResp.Payload) != "recovered" {
		t.Fatalf("expected pool recovery on subsequent new call, got resp=%v err=%v", recResp, recErr)
	}
}
