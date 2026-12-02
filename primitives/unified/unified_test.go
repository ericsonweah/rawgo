package unified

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
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// generateTestPKI creates an in-memory ECDSA CA, server certificate, and client certificate
// for testing TLS 1.2/1.3, ALPN, HTTPS/h2, WSS, and mTLS without external files or tools.
func generateTestPKI(t *testing.T) (caPEM, srvCertPEM, srvKeyPEM, cliCertPEM, cliKeyPEM []byte) {
	t.Helper()

	caPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Unified Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caPriv.PublicKey, caPriv)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	// Server Cert
	srvPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvPriv.PublicKey, caPriv)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	srvKeyDER, _ := x509.MarshalECPrivateKey(srvPriv)
	srvCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	srvKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: srvKeyDER})

	// Client Cert
	cliPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cliTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "unified-mtls-client", Organization: []string{"RawGo"}},
		DNSNames:     []string{"client.rawgo.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, &cliPriv.PublicKey, caPriv)
	if err != nil {
		t.Fatalf("create client cert: %v", err)
	}
	cliKeyDER, _ := x509.MarshalECPrivateKey(cliPriv)
	cliCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER})
	cliKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: cliKeyDER})
	return
}

// TestUnifiedSinglePortAllFourProtocolsConcurrent verifies that HTTP, WebSocket, RawGo TCP
// Envelope v1, custom framed/raw TCP services, RawGo UDP Envelope v1 (including cookie challenges
// and multi-datagram fragmentation), and custom raw UDP datagram services operate simultaneously
// on the exact same resolved IP address and numeric port.
func TestUnifiedSinglePortAllFourProtocolsConcurrent(t *testing.T) {
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithUnencryptedHTTP2(true),
		WithHTTPConcurrency(128, 64, 2*time.Second),
		WithUDPConcurrency(64, OverloadReject),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// 1. Configure HTTP routes on srv.HTTP()
	srv.HTTP().Use(RecoveryMiddleware(), RequestIDMiddleware(), SecurityHeadersMiddleware())
	srv.HTTP().Get("/healthz", srv.HealthHandler())
	srv.HTTP().Get("/readyz", srv.ReadinessHandler())
	srv.HTTP().Get("/metrics", srv.MetricsHandler())
	srv.HTTP().Get("/protocols", srv.ProtocolsHandler())

	srv.HTTP().Post("/api/orders/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := ParamInt(r, "id")
		type orderReq struct {
			Item string `json:"item"`
			Qty  int    `json:"qty"`
		}
		body, err := DecodeJSON[orderReq](w, r)
		if err != nil {
			_ = WriteHTTPError(w, r, err)
			return
		}
		_ = JSON(w, http.StatusCreated, map[string]any{
			"order_id": id,
			"item":     body.Item,
			"qty":      body.Qty,
			"proto":    "http",
			"port":     srv.Port(),
		})
	})

	// 2. Configure WebSocket routes on srv.WS()
	srv.WS().On("echo.rpc", func(c *WSContext) error {
		var in map[string]any
		if err := c.Bind(&in); err != nil {
			return err
		}
		return c.Reply(200, map[string]any{
			"echo":  in["msg"],
			"proto": "ws",
			"port":  srv.Port(),
		})
	})

	// 3. Configure RawGo TCP Envelope v1 routes on srv.TCP()
	assembler := NewTCPStreamAssembler(32, 1<<20, 5*time.Second)
	srv.TCP().Use(TCPStreamAssemblerMiddleware(assembler))
	srv.TCP().Route("KV.GET :ns/:key", func(c *TCPContext) error {
		return c.ReplyJSON(200, map[string]any{
			"ns":    c.Param("ns"),
			"key":   c.Param("key"),
			"proto": "tcp-envelope-v1",
			"port":  srv.Port(),
		})
	})
	srv.TCP().Route("STREAM.UPLOAD", func(c *TCPContext) error {
		return c.ReplyString(200, fmt.Sprintf("assembled:%d", len(c.Envelope.Payload)))
	})

	// 4. Register two additional custom TCP services on the exact same port:
	//    (a) "kv-line": Line-framed text protocol selected by prefix "LINE "
	lineRouter := NewTCPRouter()
	lineRouter.Route("LINE PING :token", func(c *TCPContext) error {
		return c.Conn.SendFrame([]byte("PONG " + c.Param("token")))
	})
	if err := srv.RegisterTCPService(TCPService{
		Name:       "kv-line",
		Prefix:     []byte("LINE "),
		Framer:     NewTCPLineFramer('\n'),
		Classifier: TCPCommandLineClassifier{},
		Router:     lineRouter,
	}); err != nil {
		t.Fatalf("RegisterTCPService(kv-line) failed: %v", err)
	}

	//    (b) "bin-halfclose": Custom binary prefix 0xCA 0xFE that reads until client half-closes (CloseWrite)
	if err := srv.RegisterTCPService(TCPService{
		Name:   "bin-halfclose",
		Prefix: []byte{0xCA, 0xFE},
		RawHandler: func(_ context.Context, conn *TCPConn) error {
			data, err := io.ReadAll(conn.Reader())
			if err != nil {
				return err
			}
			// Verify the initial 0xCA 0xFE classification prefix was 100% preserved!
			if len(data) < 2 || data[0] != 0xCA || data[1] != 0xFE {
				return fmt.Errorf("missing preserved prefix: %x", data)
			}
			_, err = conn.RawConn().Write(append([]byte("ACK:"), data[2:]...))
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterTCPService(bin-halfclose) failed: %v", err)
	}

	// 5. Configure RawGo UDP Envelope v1 routes on srv.UDP() + custom UDP service
	fragAssembler := NewUDPFragmentAssembler(DefaultUDPFragmentAssemblerConfig())
	cookieProtector, err := NewUDPCookieProtector([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
	if err != nil {
		t.Fatalf("NewUDPCookieProtector: %v", err)
	}
	srv.UDP().Use(UDPFragmentAssemblerMiddleware(fragAssembler))
	srv.UDP().Route("METRIC :region :name", func(c *UDPContext) error {
		valPreview := string(c.Payload)
		if len(valPreview) > 32 {
			valPreview = fmt.Sprintf("len:%d", len(c.Payload))
		}
		return c.ReplyJSON(UDPStatusOK, map[string]any{
			"region": c.Param("region"),
			"name":   c.Param("name"),
			"val":    valPreview,
			"proto":  "udp-envelope-v1",
			"port":   srv.Port(),
		})
	})
	srv.UDP().Route("EXPORT.REPORT", func(c *UDPContext) error {
		// Returns a 600-byte payload (>3x incoming request size), permitted because CookieChallengeMiddleware verified the source IP!
		return c.ReplyBytes(UDPStatusOK, bytes.Repeat([]byte("R"), 600))
	}, UDPCookieChallengeMiddleware(cookieProtector))

	if err := srv.RegisterUDPService(UDPService{
		Name:   "raw-ping",
		Prefix: []byte("RAWUDP:"),
		Handler: func(_ context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			reply := append([]byte("RAWACK:"), packet[len("RAWUDP:"):]...)
			_, err := pc.WriteTo(reply, remoteAddr)
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterUDPService failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			t.Errorf("Shutdown failed: %v", err)
		}
	}()

	// Verify exact same IP and numeric port across TCP and UDP!
	sharedAddr := srv.Addr()
	sharedPort := srv.Port()
	if sharedPort <= 0 {
		t.Fatalf("expected positive shared port, got %d", sharedPort)
	}
	if srv.TCPAddr().String() != srv.UDPAddr().String() {
		t.Fatalf("TCPAddr (%s) != UDPAddr (%s)", srv.TCPAddr(), srv.UDPAddr())
	}

	// Prepare reusable clients targeting the exact same sharedAddr
	wsURL := fmt.Sprintf("ws://%s/ws", sharedAddr)
	wsCli, err := DialWS(ctx, wsURL, DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS(%s) failed: %v", wsURL, err)
	}
	defer wsCli.Close(CloseNormalClosure, "test complete")

	tcpCli, err := NewTCPClient(DefaultTCPClientConfig(sharedAddr))
	if err != nil {
		t.Fatalf("NewTCPClient(%s) failed: %v", sharedAddr, err)
	}
	defer tcpCli.Close()

	udpCli, err := NewUDPClient(DefaultUDPClientConfig(sharedAddr))
	if err != nil {
		t.Fatalf("NewUDPClient(%s) failed: %v", sharedAddr, err)
	}
	defer udpCli.Close()

	// Exercise all protocols concurrently under mixed traffic!
	const workersPerProtocol = 12
	var wg sync.WaitGroup
	var errCount atomic.Int32
	recordErr := func(format string, args ...any) {
		errCount.Add(1)
		t.Errorf(format, args...)
	}

	// Protocol 1: HTTP/1.1 POST & GET
	for i := 0; i < workersPerProtocol; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			reqBody := fmt.Sprintf(`{"item":"server-%d","qty":%d}`, idx, idx+1)
			url := fmt.Sprintf("http://%s/api/orders/%d", sharedAddr, 100+idx)
			resp, err := http.Post(url, "application/json", strings.NewReader(reqBody))
			if err != nil {
				recordErr("HTTP POST failed: %v", err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				recordErr("HTTP status = %d, want 201", resp.StatusCode)
				return
			}
			var out map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				recordErr("HTTP JSON decode failed: %v", err)
				return
			}
			if int(out["port"].(float64)) != sharedPort {
				recordErr("HTTP port = %v, want %d", out["port"], sharedPort)
			}
		}(i)
	}

	// Protocol 2: WebSocket RPC & Room Pub/Sub
	if err := wsCli.Subscribe(ctx, "general"); err != nil {
		t.Fatalf("wsCli.Subscribe failed: %v", err)
	}
	for i := 0; i < workersPerProtocol; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			msg := fmt.Sprintf("ws-hello-%d", idx)
			env, err := wsCli.Call(ctx, "echo.rpc", map[string]any{"msg": msg})
			if err != nil {
				recordErr("WS Call failed: %v", err)
				return
			}
			var out map[string]any
			if err := json.Unmarshal(env.Payload, &out); err != nil {
				recordErr("WS payload decode: %v", err)
				return
			}
			if out["echo"] != msg || int(out["port"].(float64)) != sharedPort {
				recordErr("unexpected WS reply: %v", out)
			}
		}(i)
	}

	// Protocol 3A: RawGo TCP Envelope v1 Multiplexed RPC & Multi-Chunk Streaming
	for i := 0; i < workersPerProtocol; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var out map[string]any
			route := fmt.Sprintf("KV.GET tenant%d/key%d", idx, idx)
			if _, err := tcpCli.CallJSON(ctx, route, nil, &out); err != nil {
				recordErr("TCP CallJSON failed: %v", err)
				return
			}
			if out["key"] != fmt.Sprintf("key%d", idx) || int(out["port"].(float64)) != sharedPort {
				recordErr("unexpected TCP reply: %v", out)
			}
			if idx == 0 {
				streamData := bytes.Repeat([]byte("chunk-payload-"), 200)
				nSent, err := tcpCli.SendStream(ctx, "STREAM.UPLOAD", bytes.NewReader(streamData), 512)
				if err != nil {
					recordErr("TCP SendStream failed: %v", err)
					return
				}
				if int(nSent) != len(streamData) {
					recordErr("TCP SendStream nSent = %d, want %d", nSent, len(streamData))
				}
			}
		}(i)
	}

	// Protocol 3B: Custom Line-Framed TCP Service ("LINE ") & Binary Half-Close TCP Service (0xCA 0xFE)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			// Line service
			c1, err := net.DialTimeout("tcp", sharedAddr, 2*time.Second)
			if err != nil {
				recordErr("Dial line TCP failed: %v", err)
				return
			}
			defer c1.Close()
			_ = c1.SetDeadline(time.Now().Add(2 * time.Second))
			tok := fmt.Sprintf("tok-%d", idx)
			if _, err := c1.Write([]byte("LINE PING " + tok + "\n")); err != nil {
				recordErr("Write line TCP failed: %v", err)
				return
			}
			line, err := bufio.NewReader(c1).ReadString('\n')
			if err != nil {
				recordErr("Read line TCP failed: %v", err)
				return
			}
			if strings.TrimSpace(line) != "PONG "+tok {
				recordErr("line TCP reply = %q, want %q", strings.TrimSpace(line), "PONG "+tok)
			}

			// Binary half-close service
			c2, err := net.DialTimeout("tcp", sharedAddr, 2*time.Second)
			if err != nil {
				recordErr("Dial binary TCP failed: %v", err)
				return
			}
			defer c2.Close()
			_ = c2.SetDeadline(time.Now().Add(2 * time.Second))
			payload := fmt.Sprintf("halfclose-body-%d", idx)
			if _, err := c2.Write(append([]byte{0xCA, 0xFE}, []byte(payload)...)); err != nil {
				recordErr("Write binary TCP failed: %v", err)
				return
			}
			if tc, ok := c2.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
			reply, err := io.ReadAll(c2)
			if err != nil {
				recordErr("ReadAll binary TCP failed: %v", err)
				return
			}
			if string(reply) != "ACK:"+payload {
				recordErr("binary TCP reply = %q, want %q", string(reply), "ACK:"+payload)
			}
		}(i)
	}

	// Protocol 4A & 4B: RawGo UDP Envelope v1 (RPC + Cookie Challenge + Fragmented) & Custom Raw UDP
	for i := 0; i < workersPerProtocol; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := udpCli.Call(ctx, UDPRequest{
				Route:      fmt.Sprintf("METRIC us-east-%d cpu", idx),
				Payload:    []byte("0.85"),
				Idempotent: true,
			})
			if err != nil {
				recordErr("UDP Call failed: %v", err)
				return
			}
			var out map[string]any
			if err := json.Unmarshal(res.Payload, &out); err != nil {
				recordErr("UDP JSON decode: %v", err)
				return
			}
			if out["val"] != "0.85" || int(out["port"].(float64)) != sharedPort {
				recordErr("unexpected UDP reply: %v", out)
			}

			if idx == 0 {
				// Exercise stateless cookie challenge (>3x amplification allowed after challenge solved)
				repRes, err := udpCli.Call(ctx, UDPRequest{
					Route:      "EXPORT.REPORT",
					Payload:    []byte("get"),
					Idempotent: true,
				})
				if err != nil || len(repRes.Payload) != 600 {
					recordErr("UDP cookie-challenged Call failed: err=%v len=%d", err, len(repRes.Payload))
				}

				// Exercise multi-datagram fragmentation & reassembly
				largeBlob := bytes.Repeat([]byte("U"), 3200)
				fragRes, err := udpCli.CallFragmented(ctx, UDPRequest{
					Route:      "METRIC global large_blob",
					Payload:    largeBlob,
					Idempotent: true,
				}, 900)
				if err != nil || fragRes.StatusCode != UDPStatusOK {
					recordErr("UDP CallFragmented failed: %v", err)
				}

				// Exercise custom raw UDP datagram service on the same port
				rawConn, err := net.DialTimeout("udp", sharedAddr, 2*time.Second)
				if err != nil {
					recordErr("Dial raw UDP: %v", err)
					return
				}
				defer rawConn.Close()
				_ = rawConn.SetDeadline(time.Now().Add(2 * time.Second))
				_, _ = rawConn.Write([]byte("RAWUDP:hello-datagram"))
				buf := make([]byte, 128)
				n, err := rawConn.Read(buf)
				if err != nil || string(buf[:n]) != "RAWACK:hello-datagram" {
					recordErr("raw UDP reply = %q, err = %v", string(buf[:n]), err)
				}
			}
		}(i)
	}

	wg.Wait()
	if errCount.Load() > 0 {
		t.Fatalf("concurrent multiprotocol test had %d errors", errCount.Load())
	}

	snap := srv.MetricsSnapshot()
	if snap.BoundPort != sharedPort {
		t.Fatalf("snap.BoundPort = %d, want %d", snap.BoundPort, sharedPort)
	}
	if snap.ClassifiedHTTP1Conns == 0 || snap.ClassifiedTCPEnvelopeConns == 0 || snap.ClassifiedCustomTCPConns == 0 {
		t.Fatalf("expected non-zero classifications across HTTP1 (%d), TCPEnvelope (%d), CustomTCP (%d)",
			snap.ClassifiedHTTP1Conns, snap.ClassifiedTCPEnvelopeConns, snap.ClassifiedCustomTCPConns)
	}
	if snap.WS.TotalUpgrades == 0 || snap.UDP.PacketsReceived == 0 || snap.CustomUDPPacketsHandled == 0 {
		t.Fatalf("expected non-zero WS upgrades (%d), UDP packets (%d), custom UDP (%d)",
			snap.WS.TotalUpgrades, snap.UDP.PacketsReceived, snap.CustomUDPPacketsHandled)
	}
}

// TestUnifiedTLSAndALPNCoexistenceAndSecurityPolicy verifies TLS 1.2/1.3 across HTTPS (h2 & http/1.1),
// WSS, ALPN-negotiated Server-First Custom TCP, mTLS client identity extraction, plaintext rejection
// under TLSModeRequired, unexpected TLS rejection under TLSModeDisabled, TLSModeMixedOptional behavior,
// and independent AES-256-GCM UDP packet protection on the same port.
func TestUnifiedTLSAndALPNCoexistenceAndSecurityPolicy(t *testing.T) {
	caPEM, srvCertPEM, srvKeyPEM, cliCertPEM, cliKeyPEM := generateTestPKI(t)

	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caPEM)
	cliCert, err := tls.X509KeyPair(cliCertPEM, cliKeyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair client: %v", err)
	}

	t.Run("TLSModeRequired_H2_HTTPS_WSS_ALPNServerFirstTCP_And_AESGCM_UDP", func(t *testing.T) {
		srv, err := New(
			WithAddr("127.0.0.1:0"),
			WithTLS(TLSConfig{
				CertPEM:     srvCertPEM,
				KeyPEM:      srvKeyPEM,
				ClientAuth:  tls.VerifyClientCertIfGiven,
				ClientCAPEM: caPEM,
			}),
		)
		if err != nil {
			t.Fatalf("New TLS server failed: %v", err)
		}

		srv.HTTP().Get("/tls-info", func(w http.ResponseWriter, r *http.Request) {
			cn := ""
			if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
				cn = r.TLS.PeerCertificates[0].Subject.CommonName
			}
			_ = JSON(w, http.StatusOK, map[string]any{
				"proto":      r.Proto,
				"proto_maj":  r.ProtoMajor,
				"tls":        r.TLS != nil,
				"client_cn":  cn,
				"sharedPort": srv.Port(),
			})
		})

		srv.WS().On("secure.ping", func(c *WSContext) error {
			return c.Reply(200, map[string]any{"pong": "wss-ok", "port": srv.Port()})
		})

		srv.TCP().Route("SECURE.OP", func(c *TCPContext) error {
			cn := ""
			if id := c.Conn.Identity(); id != nil {
				cn = id.CommonName
			}
			return c.ReplyJSON(200, map[string]any{
				"status":    "tcp-tls-ok",
				"client_cn": cn,
			})
		})

		// Register a Server-Speaks-First custom TCP service negotiated via TLS ALPN ("banner-v1").
		// Because ALPN selects this service during the TLS handshake, zero post-handshake bytes are
		// peeked and the server immediately sends its greeting banner!
		if err := srv.RegisterTCPService(TCPService{
			Name:        "alpn-banner",
			ALPNProtos:  []string{"banner-v1"},
			ServerFirst: true,
			ConnHandler: func(_ context.Context, conn net.Conn) error {
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				if _, err := conn.Write([]byte("HELLO-FROM-SERVER-FIRST\n")); err != nil {
					return err
				}
				line, err := ReadLineHelper(conn, 256)
				if err != nil {
					return err
				}
				_, err = conn.Write([]byte("ECHO:" + line + "\n"))
				return err
			},
		}); err != nil {
			t.Fatalf("RegisterTCPService(alpn-banner) failed: %v", err)
		}

		// Configure AES-256-GCM PacketProtector on the companion UDP endpoint
		udpKey := []byte("0123456789abcdef0123456789abcdef")
		protector, err := NewUDPPacketProtector(UDPSecurityModeAESGCM, "k1", udpKey, time.Minute, 4096)
		if err != nil {
			t.Fatalf("NewUDPPacketProtector: %v", err)
		}
		srv.UDP().Route("VAULT.SECRET", func(c *UDPContext) error {
			return c.ReplyBytes(UDPStatusOK, []byte("decrypted:"+string(c.Payload)))
		}, UDPAuthMiddleware(protector))

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := srv.Start(ctx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}
		defer func() {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer shutCancel()
			_ = srv.Shutdown(shutCtx)
		}()

		addr := srv.Addr()

		// 1. Verify HTTP/2 (h2) + mTLS over TLS on the shared port
		h2Client := &http.Client{
			Transport: &http.Transport{
				ForceAttemptHTTP2: true,
				TLSClientConfig: &tls.Config{
					RootCAs:      caPool,
					Certificates: []tls.Certificate{cliCert},
					ServerName:   "localhost",
				},
			},
		}
		resp, err := h2Client.Get("https://" + addr + "/tls-info")
		if err != nil {
			t.Fatalf("HTTPS h2 GET failed: %v", err)
		}
		var h2Info map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&h2Info)
		_ = resp.Body.Close()
		if resp.ProtoMajor != 2 || h2Info["client_cn"] != "unified-mtls-client" {
			t.Fatalf("expected HTTP/2 with mTLS client_cn, got proto=%s info=%v", resp.Proto, h2Info)
		}

		// 2. Verify WSS (WebSocket over TLS) on the exact same port
		wsCfg := DefaultWSClientConfig()
		wsCfg.TLSConfig = &tls.Config{
			RootCAs:    caPool,
			ServerName: "localhost",
		}
		wsCli, err := DialWS(ctx, "wss://"+addr+"/ws", wsCfg)
		if err != nil {
			t.Fatalf("DialWS wss:// failed: %v", err)
		}
		defer wsCli.Close(CloseNormalClosure, "done")
		wsEnv, err := wsCli.Call(ctx, "secure.ping", nil)
		if err != nil || !strings.Contains(string(wsEnv.Payload), "wss-ok") {
			t.Fatalf("WSS Call failed: env=%v err=%v", wsEnv, err)
		}

		// 3. Verify Server-Speaks-First Custom TCP service via TLS ALPN "banner-v1"
		alpnConn, err := tls.Dial("tcp", addr, &tls.Config{
			RootCAs:    caPool,
			ServerName: "localhost",
			NextProtos: []string{"banner-v1"},
		})
		if err != nil {
			t.Fatalf("tls.Dial banner-v1 failed: %v", err)
		}
		defer alpnConn.Close()
		_ = alpnConn.SetDeadline(time.Now().Add(2 * time.Second))
		br := bufio.NewReader(alpnConn)
		greeting, err := br.ReadString('\n')
		if err != nil || strings.TrimSpace(greeting) != "HELLO-FROM-SERVER-FIRST" {
			t.Fatalf("ALPN server-first greeting = %q, err = %v", greeting, err)
		}
		_, _ = alpnConn.Write([]byte("client-ack\n"))
		echoLine, err := br.ReadString('\n')
		if err != nil || strings.TrimSpace(echoLine) != "ECHO:client-ack" {
			t.Fatalf("ALPN server-first echo = %q, err = %v", echoLine, err)
		}

		// 4. Verify RawGo TCP Envelope v1 over TLS + mTLS identity extraction
		tcpCfg := DefaultTCPClientConfig(addr)
		tcpCfg.TLS = &TCPTLSConfig{
			CAPEM:      caPEM,
			CertPEM:    cliCertPEM,
			KeyPEM:     cliKeyPEM,
			ServerName: "localhost",
		}
		tcpCli, err := NewTCPClient(tcpCfg)
		if err != nil {
			t.Fatalf("NewTCPClient TLS: %v", err)
		}
		defer tcpCli.Close()
		var tcpOut map[string]any
		if _, err := tcpCli.CallJSON(ctx, "SECURE.OP", nil, &tcpOut); err != nil {
			t.Fatalf("TCP TLS CallJSON failed: %v", err)
		}
		if tcpOut["client_cn"] != "unified-mtls-client" {
			t.Fatalf("expected TCP mTLS client_cn='unified-mtls-client', got %v", tcpOut)
		}

		// 5. Verify Plaintext Rejection on TLSModeRequired (never silently downgrades)
		plainConn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatalf("Dial plaintext: %v", err)
		}
		_ = plainConn.SetDeadline(time.Now().Add(time.Second))
		_, _ = plainConn.Write([]byte("GET /tls-info HTTP/1.1\r\nHost: localhost\r\n\r\n"))
		plainBuf := make([]byte, 64)
		n, readErr := plainConn.Read(plainBuf)
		_ = plainConn.Close()
		if n > 0 && strings.Contains(string(plainBuf[:n]), "200 OK") {
			t.Fatalf("SECURITY VIOLATION: plaintext HTTP succeeded on TLSModeRequired server!")
		}
		_ = readErr

		// 6. Verify AES-256-GCM Protected UDP on the same port
		udpCfg := DefaultUDPClientConfig(addr)
		udpCfg.Protector = protector
		udpCli, err := NewUDPClient(udpCfg)
		if err != nil {
			t.Fatalf("NewUDPClient AES-GCM: %v", err)
		}
		defer udpCli.Close()
		udpRes, err := udpCli.Call(ctx, UDPRequest{
			Route:      "VAULT.SECRET",
			Payload:    []byte("top-secret-payload"),
			Idempotent: true,
		})
		if err != nil || string(udpRes.Payload) != "decrypted:top-secret-payload" {
			t.Fatalf("UDP AES-GCM Call failed: res=%v err=%v", udpRes, err)
		}

		snap := srv.MetricsSnapshot()
		if snap.PlaintextRejections == 0 {
			t.Fatalf("expected PlaintextRejections > 0, got 0")
		}
		if snap.ClassifiedH2Conns == 0 {
			t.Fatalf("expected ClassifiedH2Conns > 0, got 0")
		}
	})

	t.Run("TLSModeDisabled_RejectsUnexpectedTLSClientHello", func(t *testing.T) {
		srv, err := New(WithAddr("127.0.0.1:0"))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv.HTTP().Get("/ok", srv.HealthHandler())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := srv.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = srv.Shutdown(context.Background()) }()

		// Attempt TLS handshake against a plaintext-only server
		tlsConn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", srv.Addr(), &tls.Config{
			InsecureSkipVerify: true,
		})
		if err == nil {
			_ = tlsConn.Close()
			t.Fatalf("expected TLS dial to plaintext server to fail")
		}
		snap := srv.MetricsSnapshot()
		if snap.UnexpectedTLSRejections == 0 {
			t.Fatalf("expected UnexpectedTLSRejections > 0, got 0")
		}
	})

	t.Run("TLSModeMixedOptional_EnforcesRequireTLSPerServiceAndNeverDowngradesFailedTLS", func(t *testing.T) {
		srv, err := New(
			WithAddr("127.0.0.1:0"),
			WithTLS(TLSConfig{
				CertPEM: srvCertPEM,
				KeyPEM:  srvKeyPEM,
			}),
			WithAllowMixedPlaintext(true),
		)
		if err != nil {
			t.Fatalf("New mixed server: %v", err)
		}
		srv.HTTP().Get("/mixed", func(w http.ResponseWriter, r *http.Request) {
			_ = JSON(w, http.StatusOK, map[string]bool{"tls": r.TLS != nil})
		})
		if err := srv.RegisterTCPService(TCPService{
			Name:       "tls-only-svc",
			Prefix:     []byte("SECURE "),
			RequireTLS: true,
			ConnHandler: func(_ context.Context, conn net.Conn) error {
				_, err := conn.Write([]byte("ALLOWED\n"))
				return err
			},
		}); err != nil {
			t.Fatalf("RegisterTCPService: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := srv.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = srv.Shutdown(context.Background()) }()

		// Plaintext HTTP works in mixed mode
		resp, err := http.Get("http://" + srv.Addr() + "/mixed")
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("plaintext HTTP on mixed failed: %v", err)
		}
		_ = resp.Body.Close()

		// Plaintext connection to RequireTLS=true TCPService is rejected!
		c, _ := net.DialTimeout("tcp", srv.Addr(), time.Second)
		_ = c.SetDeadline(time.Now().Add(time.Second))
		_, _ = c.Write([]byte("SECURE secret\n"))
		plainOut, _ := io.ReadAll(c)
		_ = c.Close()
		if len(plainOut) > 0 && strings.Contains(string(plainOut), "ALLOWED") {
			t.Fatalf("RequireTLS service allowed plaintext connection!")
		}

		// Corrupt TLS record header (0x16 0x03 0x03 0x00 0x05 + garbage) must fail TLS handshake and never fall back.
		// Drain to EOF so the server completes performTLSHandshake (which sends a TLS alert first, then increments
		// TLSHandshakeFailures, then closes the TCP connection).
		cBadTLS, _ := net.DialTimeout("tcp", srv.Addr(), time.Second)
		_ = cBadTLS.SetDeadline(time.Now().Add(time.Second))
		_, _ = cBadTLS.Write([]byte{0x16, 0x03, 0x03, 0x00, 0x05, 'G', 'E', 'T', ' ', '/'})
		_, _ = io.ReadAll(cBadTLS)
		_ = cBadTLS.Close()

		snap := srv.MetricsSnapshot()
		for deadline := time.Now().Add(500 * time.Millisecond); (snap.PlaintextRejections == 0 || snap.TLSHandshakeFailures == 0) && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
			snap = srv.MetricsSnapshot()
		}
		if snap.PlaintextRejections == 0 || snap.TLSHandshakeFailures == 0 {
			t.Fatalf("expected PlaintextRejections > 0 (%d) and TLSHandshakeFailures > 0 (%d)",
				snap.PlaintextRejections, snap.TLSHandshakeFailures)
		}
	})
}

// TestFragmentedClassificationInitialBytePreservationAndUpgradeBufferHandoff tests:
// 1. 1-byte-at-a-time fragmented TCP classification for HTTP and Custom TCP.
// 2. Pipelined post-upgrade WebSocket frames already buffered by net/http's bufio.ReadWriter.
// 3. Unknown protocols, truncated handshakes, silent clients, and zero unsafe fallback.
func TestFragmentedClassificationInitialBytePreservationAndUpgradeBufferHandoff(t *testing.T) {
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithClassificationBounds(250*time.Millisecond, 64, 64),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	srv.HTTP().Get("/dribbled", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "dribbled-http-ok")
	})

	srv.WS().On("pipelined.echo", func(c *WSContext) error {
		return c.Reply(200, map[string]string{"pipelined": string(c.Envelope().Payload)})
	})

	if err := srv.RegisterTCPService(TCPService{
		Name:   "frag-custom",
		Prefix: []byte("FRAG:"),
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			line, err := ReadLineHelper(conn, 256)
			if err != nil {
				return err
			}
			_, err = conn.Write([]byte("GOT:" + line + "\n"))
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterTCPService: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	addr := srv.Addr()

	// 1. Dribble HTTP request 1 byte at a time across classification boundary
	httpConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer httpConn.Close()
	_ = httpConn.SetDeadline(time.Now().Add(3 * time.Second))
	rawReq := "GET /dribbled HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
	for i := 0; i < 6; i++ {
		if _, err := httpConn.Write([]byte{rawReq[i]}); err != nil {
			t.Fatalf("dribble byte %d: %v", i, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, _ = httpConn.Write([]byte(rawReq[6:]))
	httpRespBytes, err := io.ReadAll(httpConn)
	if err != nil || !strings.Contains(string(httpRespBytes), "dribbled-http-ok") {
		t.Fatalf("dribbled HTTP response = %q, err = %v", string(httpRespBytes), err)
	}

	// 2. Dribble Custom TCP service 1 byte at a time across classification boundary
	tcpConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("Dial custom TCP: %v", err)
	}
	defer tcpConn.Close()
	_ = tcpConn.SetDeadline(time.Now().Add(3 * time.Second))
	customMsg := "FRAG:preserved-every-byte\n"
	for i := 0; i < len(customMsg); i++ {
		_, _ = tcpConn.Write([]byte{customMsg[i]})
		if i < 6 {
			time.Sleep(4 * time.Millisecond)
		}
	}
	replyLine, err := bufio.NewReader(tcpConn).ReadString('\n')
	if err != nil || strings.TrimSpace(replyLine) != "GOT:FRAG:preserved-every-byte" {
		t.Fatalf("dribbled custom TCP reply = %q, err = %v", replyLine, err)
	}

	// 3. Pipelined WebSocket Upgrade + Masked RFC 6455 Frame in a SINGLE Write syscall!
	// This proves that bytes buffered inside net/http's bufio.ReadWriter during upgrade header
	// parsing are preserved and handed off to the WebSocket frame reader without loss.
	wsRawConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("Dial WS pipelined: %v", err)
	}
	defer wsRawConn.Close()
	_ = wsRawConn.SetDeadline(time.Now().Add(3 * time.Second))

	wsKey := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	upgradeHTTP := fmt.Sprintf(
		"GET /ws HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n",
		addr, wsKey,
	)
	envJSON := `{"v":1,"kind":"request","id":"pipe-1","route":"pipelined.echo","payload":"buffered-ok"}`
	maskedFrame := buildClientMaskedTextFrame([]byte(envJSON))

	// Send HTTP upgrade request AND the first WebSocket frame in one single TCP write!
	combinedPacket := append([]byte(upgradeHTTP), maskedFrame...)
	if _, err := wsRawConn.Write(combinedPacket); err != nil {
		t.Fatalf("Write combined upgrade+frame: %v", err)
	}

	wsBR := bufio.NewReader(wsRawConn)
	// Read 101 Switching Protocols headers
	for {
		line, err := wsBR.ReadString('\n')
		if err != nil {
			t.Fatalf("reading 101 headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	// Read the server's WebSocket response frame to our pipelined request!
	opcode, framePayload, err := readUnmaskedServerFrame(wsBR)
	if err != nil {
		t.Fatalf("reading pipelined WS response frame: %v", err)
	}
	if opcode != byte(WSOpcodeText) || !strings.Contains(string(framePayload), "pipe-1") {
		t.Fatalf("unexpected pipelined WS response (opcode=%d): %s", opcode, string(framePayload))
	}

	// 4. Unknown protocol bytes -> rejected deterministically
	uConn, _ := net.DialTimeout("tcp", addr, time.Second)
	_, _ = uConn.Write([]byte("UNKNOWN_PROTOCOL_SIGNATURE\r\n"))
	_ = uConn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	_, _ = io.ReadAll(uConn)
	_ = uConn.Close()

	// 5. Truncated prefix (send "FR" and close immediately) -> TruncatedHandshakes incremented
	tConn, _ := net.DialTimeout("tcp", addr, time.Second)
	_, _ = tConn.Write([]byte("FR"))
	_ = tConn.Close()

	// 6. Silent client (send 0 bytes until ClassificationTimeout expires) -> SilentClientRejections incremented
	sConn, _ := net.DialTimeout("tcp", addr, time.Second)
	_ = sConn.SetDeadline(time.Now().Add(600 * time.Millisecond))
	_, _ = io.ReadAll(sConn)
	_ = sConn.Close()

	// Wait briefly for server goroutines to record metrics
	time.Sleep(50 * time.Millisecond)
	snap := srv.MetricsSnapshot()
	if snap.UnknownProtocolRejections == 0 {
		t.Fatalf("expected UnknownProtocolRejections > 0")
	}
	if snap.TruncatedHandshakes == 0 {
		t.Fatalf("expected TruncatedHandshakes > 0")
	}
	if snap.SilentClientRejections == 0 {
		t.Fatalf("expected SilentClientRejections > 0")
	}
}

func buildClientMaskedTextFrame(payload []byte) []byte {
	maskKey := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	var out []byte
	out = append(out, 0x81) // FIN=1, Opcode=1 (Text)
	if len(payload) < 126 {
		out = append(out, 0x80|byte(len(payload)))
	} else {
		out = append(out, 0x80|126, byte(len(payload)>>8), byte(len(payload)))
	}
	out = append(out, maskKey[:]...)
	for i, b := range payload {
		out = append(out, b^maskKey[i%4])
	}
	return out
}

func readUnmaskedServerFrame(r *bufio.Reader) (byte, []byte, error) {
	b0, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	b1, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	opcode := b0 & 0x0F
	length := int(b1 & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return opcode, payload, nil
}

// TestRegistrationConflictDetection verifies that ambiguous, overlapping, or reserved
// TCP and UDP protocol selectors are rejected before serving.
func TestRegistrationConflictDetection(t *testing.T) {
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	noopConnHandler := func(_ context.Context, c net.Conn) error { return c.Close() }

	// 1. Reserved name
	if err := srv.RegisterTCPService(TCPService{
		Name:        "http/1.1",
		Prefix:      []byte("CUSTOM "),
		ConnHandler: noopConnHandler,
	}); !errors.Is(err, ErrConflictingProtocolSelector) {
		t.Fatalf("expected ErrConflictingProtocolSelector for reserved name, got %v", err)
	}

	// 2. Prefix colliding with HTTP ("GET")
	if err := srv.RegisterTCPService(TCPService{
		Name:        "bad-http-overlap",
		Prefix:      []byte("GET"),
		ConnHandler: noopConnHandler,
	}); !errors.Is(err, ErrConflictingProtocolSelector) {
		t.Fatalf("expected ErrConflictingProtocolSelector for 'GET' prefix, got %v", err)
	}

	// 3. Prefix colliding with RawGo TCP Envelope v1 ("RT")
	if err := srv.RegisterTCPService(TCPService{
		Name:        "bad-rt-overlap",
		Prefix:      []byte("RT"),
		ConnHandler: noopConnHandler,
	}); !errors.Is(err, ErrConflictingProtocolSelector) {
		t.Fatalf("expected ErrConflictingProtocolSelector for 'RT' prefix, got %v", err)
	}

	// 4. Prefix colliding with TLS handshake record (0x16 0x03)
	if err := srv.RegisterTCPService(TCPService{
		Name:        "bad-tls-overlap",
		Prefix:      []byte{0x16, 0x03, 0x01},
		ConnHandler: noopConnHandler,
	}); !errors.Is(err, ErrConflictingProtocolSelector) {
		t.Fatalf("expected ErrConflictingProtocolSelector for TLS header prefix, got %v", err)
	}

	// 5. Two custom TCP services with overlapping prefixes ("SVC" and "SVC_EXT")
	if err := srv.RegisterTCPService(TCPService{
		Name:        "svc-1",
		Prefix:      []byte("SVC"),
		ConnHandler: noopConnHandler,
	}); err != nil {
		t.Fatalf("valid RegisterTCPService(svc-1) failed: %v", err)
	}
	if err := srv.RegisterTCPService(TCPService{
		Name:        "svc-2",
		Prefix:      []byte("SVC_EXT"),
		ConnHandler: noopConnHandler,
	}); !errors.Is(err, ErrConflictingProtocolSelector) {
		t.Fatalf("expected ErrConflictingProtocolSelector for overlapping custom prefix, got %v", err)
	}

	// 6. UDP service colliding with RawGo UDP Envelope v1 ("RU\x01")
	if err := srv.RegisterUDPService(UDPService{
		Name:   "bad-udp-env",
		Prefix: []byte{'R', 'U'},
		Handler: func(_ context.Context, _ net.PacketConn, _ net.Addr, _ []byte) error {
			return nil
		},
	}); !errors.Is(err, ErrConflictingProtocolSelector) {
		t.Fatalf("expected ErrConflictingProtocolSelector for UDP 'RU' prefix, got %v", err)
	}
}

// TestStartupRollbackOccupiedPortsAndIPv4IPv6Bindings verifies:
// - Occupied TCP port returns ErrTCPPortOccupied
// - Occupied UDP port returns ErrUDPPortOccupied AND rolls back (closes) the already-bound TCP listener
// - ServeListeners rejects mismatched TCP and UDP ports with ErrPortMismatch
// - IPv4 ("127.0.0.1:0"), IPv6 ("[::1]:0"), and wildcard (":0") bindings work properly.
func TestStartupRollbackOccupiedPortsAndIPv4IPv6Bindings(t *testing.T) {
	ctx := context.Background()

	// 1. Occupied TCP Port
	occupiedTCP, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer occupiedTCP.Close()

	srv1, _ := New(WithAddr(occupiedTCP.Addr().String()))
	if err := srv1.Start(ctx); !errors.Is(err, ErrTCPPortOccupied) {
		t.Fatalf("expected ErrTCPPortOccupied, got %v", err)
	}

	// 2. Occupied UDP Port -> Must Roll Back TCP Listener!
	// Allocate a free TCP port, close it to get the port number, then occupy ONLY the UDP side of that port.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe Listen: %v", err)
	}
	targetAddr := probeLn.Addr().String()
	_ = probeLn.Close()

	occupiedUDP, err := net.ListenPacket("udp", targetAddr)
	if err != nil {
		t.Fatalf("ListenPacket(%s): %v", targetAddr, err)
	}
	defer occupiedUDP.Close()

	var rollbackEventObserved atomic.Bool
	srv2, _ := New(
		WithAddr(targetAddr),
		WithEventHook(func(ev DiagnosticEvent) {
			if ev.Type == EventServerStartupRollback {
				rollbackEventObserved.Store(true)
			}
		}),
	)
	if err := srv2.Start(ctx); !errors.Is(err, ErrUDPPortOccupied) {
		t.Fatalf("expected ErrUDPPortOccupied, got %v", err)
	}
	if !rollbackEventObserved.Load() {
		t.Fatalf("expected EventServerStartupRollback diagnostic event")
	}

	// Prove the TCP listener acquired during srv2.Start was closed and rolled back by binding TCP on targetAddr now!
	verifyTCPRollback, err := net.Listen("tcp", targetAddr)
	if err != nil {
		t.Fatalf("TCP port %s remained leaked after UDP startup failure: %v", targetAddr, err)
	}
	_ = verifyTCPRollback.Close()

	// 3. Port mismatch in ServeListeners
	lnA, _ := net.Listen("tcp", "127.0.0.1:0")
	defer lnA.Close()
	pcB, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer pcB.Close()

	srv3, _ := New()
	if err := srv3.ServeListeners(ctx, lnA, pcB, false); !errors.Is(err, ErrPortMismatch) {
		t.Fatalf("expected ErrPortMismatch, got %v", err)
	}

	// 4. IPv6 Loopback ("[::1]:0") and Wildcard (":0") Coordinated Bindings
	if ln6, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		_ = ln6.Close()
		srv6, err := New(WithAddr("[::1]:0"), WithNetwork("ipv6"))
		if err != nil {
			t.Fatalf("New ipv6: %v", err)
		}
		srv6.HTTP().Get("/v6", srv6.HealthHandler())
		if err := srv6.Start(ctx); err != nil {
			t.Fatalf("Start ipv6: %v", err)
		}
		if srv6.Port() <= 0 || extractPort(srv6.TCPAddr()) != extractPort(srv6.UDPAddr()) {
			t.Fatalf("IPv6 port mismatch: tcp=%v udp=%v", srv6.TCPAddr(), srv6.UDPAddr())
		}
		resp, err := http.Get(fmt.Sprintf("http://[::1]:%d/v6", srv6.Port()))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("IPv6 HTTP GET failed: %v", err)
		}
		_ = resp.Body.Close()
		_ = srv6.Shutdown(ctx)
	}

	srvWild, err := New(WithAddr(":0"))
	if err != nil {
		t.Fatalf("New wildcard: %v", err)
	}
	srvWild.HTTP().Get("/wild", srvWild.HealthHandler())
	if err := srvWild.Start(ctx); err != nil {
		t.Fatalf("Start wildcard: %v", err)
	}
	if srvWild.Port() <= 0 || extractPort(srvWild.TCPAddr()) != extractPort(srvWild.UDPAddr()) {
		t.Fatalf("Wildcard port mismatch: tcp=%v udp=%v", srvWild.TCPAddr(), srvWild.UDPAddr())
	}
	_ = srvWild.Shutdown(ctx)
}

// TestShutdownUnderMixedTrafficActiveWebSocketsAndPortReuse verifies that Shutdown drains
// active HTTP SSE streams, hijacked WebSocket connections, TCP Envelope connections, and UDP
// handlers within the deadline, is safe to call repeatedly, and releases the TCP and UDP ports
// for immediate reuse.
func TestShutdownUnderMixedTrafficActiveWebSocketsAndPortReuse(t *testing.T) {
	srv, err := New(WithAddr("127.0.0.1:0"), WithShutdownTimeout(3*time.Second))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	sseStarted := make(chan struct{})
	srv.HTTP().Get("/events", func(w http.ResponseWriter, r *http.Request) {
		_ = ServeSSE(w, r, func(stream *SSEStream) error {
			_ = stream.Send(SSEEvent{Event: "ready", Data: "1"})
			close(sseStarted)
			select {
			case <-r.Context().Done():
				return nil
			case <-srv.HTTPServer().ShutdownChan():
				return nil
			}
		})
	})
	srv.WS().On("ping", func(c *WSContext) error {
		return c.Reply(200, "pong")
	})
	srv.TCP().Route("PING", func(c *TCPContext) error {
		return c.ReplyString(200, "PONG")
	})
	srv.UDP().Route("PING", func(c *UDPContext) error {
		return c.ReplyBytes(UDPStatusOK, []byte("PONG"))
	})

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	boundAddr := srv.Addr()

	// 1. Open an active hijacked WebSocket connection
	wsCli, err := DialWS(ctx, "ws://"+boundAddr+"/ws", DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer wsCli.Close(CloseNormalClosure, "bye")

	// 2. Open an active SSE stream
	sseResp, err := http.Get("http://" + boundAddr + "/events")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer sseResp.Body.Close()
	<-sseStarted

	// 3. Open an active TCP Envelope client connection
	tcpCli, err := NewTCPClient(DefaultTCPClientConfig(boundAddr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpCli.Close()
	if _, err := tcpCli.Call(ctx, TCPRequest{Route: "PING"}); err != nil {
		t.Fatalf("TCP Call: %v", err)
	}

	// 4. Initiate coordinated Shutdown
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	// Verify repeated Shutdown calls are idempotent
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("second Shutdown call failed: %v", err)
	}

	// 5. Verify immediate port reuse by starting a new unified Server on the exact same boundAddr!
	srvReuse, err := New(WithAddr(boundAddr))
	if err != nil {
		t.Fatalf("New reuse: %v", err)
	}
	if err := srvReuse.Start(ctx); err != nil {
		t.Fatalf("Failed to reuse TCP+UDP port %s after Shutdown: %v", boundAddr, err)
	}
	_ = srvReuse.Shutdown(ctx)
}

// TestSecurityAbuseResistanceAndProtocolIsolation verifies:
// - HTTP CORS preflight vs WebSocket Origin validation
// - Trusted proxy X-Forwarded-For boundary enforcement
// - WebSocket unsupported subprotocol rejection & unmasked client frame rejection
// - UDP amplification limit (>3x blocked for unverified peer) & oversized datagram drop
func TestSecurityAbuseResistanceAndProtocolIsolation(t *testing.T) {
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Configure CORS on HTTP
	corsPolicy, err := NewCORSPolicy(CORSConfig{
		AllowedOrigins:   []string{"https://app.example.com"},
		AllowedMethods:   []string{"GET", "POST"},
		AllowedHeaders:   []string{"Content-Type", "X-Custom"},
		AllowCredentials: true,
	})
	if err != nil {
		t.Fatalf("NewCORSPolicy: %v", err)
	}
	srv.HTTP().Use(corsPolicy.Middleware())
	srv.HTTP().Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
		// Default TrustedProxies is empty: X-Forwarded-For from untrusted peer MUST NOT be trusted
		id := ResolveClientIdentity(r, TrustedProxyConfig{})
		_ = JSON(w, http.StatusOK, map[string]string{"ip": id.ClientIP})
	})

	// Configure strict WebSocket Origin allowlist & Subprotocol list
	upCfg := DefaultWSUpgraderConfig()
	upCfg.Subprotocols = []string{"rawgo.v1"}
	upCfg.OriginPolicy = WSOriginPolicy{
		Mode:               WSOriginAllowList,
		AllowedOrigins:     []string{"https://app.example.com"},
		AllowMissingOrigin: true,
	}
	srv.WSServer().SetUpgrader(*NewWSUpgrader(upCfg))

	// Configure UDP route that attempts >3x amplification without cookie verification
	srv.UDP().Route("AMPLIFY.RAW", func(c *UDPContext) error {
		return c.ReplyBytes(UDPStatusOK, bytes.Repeat([]byte("A"), 500))
	})

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	addr := srv.Addr()

	// 1. Verify CORS preflight
	preReq, _ := http.NewRequest(http.MethodOptions, "http://"+addr+"/whoami", nil)
	preReq.Header.Set("Origin", "https://app.example.com")
	preReq.Header.Set("Access-Control-Request-Method", "POST")
	preResp, err := http.DefaultClient.Do(preReq)
	if err != nil {
		t.Fatalf("CORS preflight: %v", err)
	}
	_ = preResp.Body.Close()
	if preResp.Header.Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("CORS Allow-Origin = %q", preResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// 2. Verify untrusted X-Forwarded-For spoofing is ignored
	spoofReq, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/whoami", nil)
	spoofReq.Header.Set("X-Forwarded-For", "203.0.113.99")
	spoofResp, err := http.DefaultClient.Do(spoofReq)
	if err != nil {
		t.Fatalf("GET /whoami: %v", err)
	}
	var who map[string]string
	_ = json.NewDecoder(spoofResp.Body).Decode(&who)
	_ = spoofResp.Body.Close()
	if who["ip"] == "203.0.113.99" {
		t.Fatalf("SECURITY VIOLATION: untrusted X-Forwarded-For was trusted!")
	}

	// 3. Verify WebSocket rejects disallowed browser Origin (403) and unsupported Subprotocol (400)
	badOriginReq, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/ws", nil)
	badOriginReq.Header.Set("Connection", "Upgrade")
	badOriginReq.Header.Set("Upgrade", "websocket")
	badOriginReq.Header.Set("Sec-WebSocket-Version", "13")
	badOriginReq.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")))
	badOriginReq.Header.Set("Origin", "https://evil.example.org")
	badOriginResp, err := http.DefaultClient.Do(badOriginReq)
	if err != nil {
		t.Fatalf("WS bad origin request: %v", err)
	}
	_ = badOriginResp.Body.Close()
	if badOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("WS bad origin status = %d, want 403", badOriginResp.StatusCode)
	}

	badProtoReq, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/ws", nil)
	badProtoReq.Header.Set("Connection", "Upgrade")
	badProtoReq.Header.Set("Upgrade", "websocket")
	badProtoReq.Header.Set("Sec-WebSocket-Version", "13")
	badProtoReq.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")))
	badProtoReq.Header.Set("Origin", "https://app.example.com")
	badProtoReq.Header.Set("Sec-WebSocket-Protocol", "unsupported.v99")
	badProtoResp, err := http.DefaultClient.Do(badProtoReq)
	if err != nil {
		t.Fatalf("WS bad subprotocol request: %v", err)
	}
	_ = badProtoResp.Body.Close()
	if badProtoResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("WS unsupported subprotocol status = %d, want 400", badProtoResp.StatusCode)
	}

	// 4. Verify UDP amplification defense blocks >3x response to unverified peer
	udpCfg := DefaultUDPClientConfig(addr)
	udpCfg.DefaultTimeout = 150 * time.Millisecond
	udpCfg.RetryPolicy.MaxAttempts = 1
	udpCli, _ := NewUDPClient(udpCfg)
	defer udpCli.Close()
	_, err = udpCli.Call(ctx, UDPRequest{
		Route:   "AMPLIFY.RAW",
		Payload: []byte("tiny"),
	})
	if err == nil {
		t.Fatalf("expected unverified >3x UDP amplification to be blocked")
	}
	if srv.MetricsSnapshot().UDP.AmplificationBlocked == 0 {
		t.Fatalf("expected UDP AmplificationBlocked > 0")
	}

	// 5. Verify oversized UDP datagram (> DefaultMaxUDPPacketBytes 4096) is dropped and counted
	rawUDP, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatalf("Dial udp: %v", err)
	}
	defer rawUDP.Close()
	_, _ = rawUDP.Write(bytes.Repeat([]byte("X"), 5000))
	time.Sleep(30 * time.Millisecond)
	snap := srv.MetricsSnapshot()
	if snap.UDP.OversizedDropped == 0 && snap.UDP.TruncatedDropped == 0 {
		t.Fatalf("expected OversizedDropped or TruncatedDropped > 0")
	}
}

// TestMixedTrafficAntiStarvationAndShutdownTimeout verifies:
// 1. Slowloris clients stalling in TCP classification and saturated UDP workers do not starve
//    HTTP, WebSocket, or RawGo TCP Envelope traffic on the shared port.
// 2. When a handler ignores cancellation past the Shutdown deadline, Shutdown returns
//    ErrShutdownTimeout, increments ShutdownTimeouts, and still releases the bound sockets.
func TestMixedTrafficAntiStarvationAndShutdownTimeout(t *testing.T) {
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithClassificationBounds(400*time.Millisecond, 64, 8),
		WithUDPConcurrency(2, OverloadReject),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	srv.HTTP().Get("/fast", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "fast-http")
	})
	srv.WS().On("fast.ws", func(c *WSContext) error {
		return c.Reply(200, "fast-ws")
	})
	srv.TCP().Route("FAST.TCP", func(c *TCPContext) error {
		return c.ReplyString(200, "fast-tcp")
	})

	udpBlocked := make(chan struct{})
	releaseUDP := make(chan struct{})
	var once sync.Once
	srv.UDP().Route("SLOW.UDP", func(c *UDPContext) error {
		once.Do(func() { close(udpBlocked) })
		<-releaseUDP
		return c.ReplyBytes(UDPStatusOK, []byte("done"))
	})

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := srv.Addr()

	// Saturate both UDP worker slots (MaxInFlight = 2)
	for i := 0; i < 4; i++ {
		go func() {
			uCli, err := NewUDPClient(DefaultUDPClientConfig(addr))
			if err != nil {
				return
			}
			defer uCli.Close()
			cCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			_, _ = uCli.Call(cCtx, UDPRequest{Route: "SLOW.UDP", Payload: []byte("1")})
		}()
	}
	<-udpBlocked

	// Open 4 slowloris TCP connections that send only 1 byte ("G") and stall
	var slowConns []net.Conn
	for i := 0; i < 4; i++ {
		sc, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_, _ = sc.Write([]byte("G"))
			slowConns = append(slowConns, sc)
		}
	}
	defer func() {
		for _, sc := range slowConns {
			_ = sc.Close()
		}
	}()

	// Verify HTTP, WebSocket, and TCP Envelope requests still complete rapidly (< 200ms)!
	startFast := time.Now()
	resp, err := http.Get("http://" + addr + "/fast")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("HTTP starved under UDP/TCP pressure: %v", err)
	}
	_ = resp.Body.Close()

	wsCli, err := DialWS(ctx, "ws://"+addr+"/ws", DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("WS starved under pressure: %v", err)
	}
	defer wsCli.Close(CloseNormalClosure, "done")
	if _, err := wsCli.Call(ctx, "fast.ws", "hi"); err != nil {
		t.Fatalf("WS Call starved: %v", err)
	}

	tcpCli, err := NewTCPClient(DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("TCP client failed: %v", err)
	}
	defer tcpCli.Close()
	if _, err := tcpCli.Call(ctx, TCPRequest{Route: "FAST.TCP"}); err != nil {
		t.Fatalf("TCP Call starved: %v", err)
	}

	if elapsed := time.Since(startFast); elapsed > 500*time.Millisecond {
		t.Fatalf("fast protocols took too long under pressure: %v", elapsed)
	}

	// Now test Shutdown timeout while SLOW.UDP is still blocked
	shortShutCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	shutErr := srv.Shutdown(shortShutCtx)
	close(releaseUDP)
	if !errors.Is(shutErr, ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout when handler blocks past deadline, got %v", shutErr)
	}
	if srv.MetricsSnapshot().ShutdownTimeouts == 0 {
		t.Fatalf("expected ShutdownTimeouts > 0")
	}
}

func TestPrebufferedAndTrackedZeroCopyAndCLI(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	prefix := []byte("GET / HTTP/1.1\r\n")
	rest := []byte("Host: localhost\r\n\r\nbody-bytes")
	go func() {
		_, _ = c2.Write(rest)
		_ = c2.Close()
	}()

	tracked := &trackedHTTPConn{Conn: c1, closeCh: make(chan struct{})}
	pre := NewPrebufferedConn(tracked, prefix, nil, "http/1.1")

	// Read first 4 bytes so partial prefix remains before WriteTo flushes the rest + underlying stream.
	var first4 [4]byte
	if n, err := io.ReadFull(pre, first4[:]); err != nil || n != 4 {
		t.Fatalf("ReadFull(4): n=%d err=%v", n, err)
	}
	var dst bytes.Buffer
	written, err := pre.WriteTo(&dst)
	if err != nil {
		t.Fatalf("PrebufferedConn.WriteTo: %v", err)
	}
	wantRemaining := append(append([]byte(nil), prefix[4:]...), rest...)
	if written != int64(len(wantRemaining)) || !bytes.Equal(dst.Bytes(), wantRemaining) {
		t.Fatalf("WriteTo mismatch: written=%d got=%q want=%q", written, dst.String(), string(wantRemaining))
	}
	if pre.PrebufferedBytesRemaining() != 0 {
		t.Fatalf("expected 0 prebuffered bytes remaining, got %d", pre.PrebufferedBytesRemaining())
	}

	// Verify ReadFrom forwarding through PrebufferedConn -> trackedHTTPConn -> net.Conn.
	w1, w2 := net.Pipe()
	defer w1.Close()
	defer w2.Close()
	readDone := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(w2)
		readDone <- b
	}()
	preOut := NewPrebufferedConn(&trackedHTTPConn{Conn: w1, closeCh: make(chan struct{})}, nil, nil, "http/1.1")
	payload := []byte("sendfile-fastpath-payload-0123456789")
	rfN, err := preOut.ReadFrom(bytes.NewReader(payload))
	_ = preOut.Close()
	if err != nil || rfN != int64(len(payload)) {
		t.Fatalf("ReadFrom failed: n=%d err=%v", rfN, err)
	}
	if got := <-readDone; !bytes.Equal(got, payload) {
		t.Fatalf("ReadFrom payload mismatch: got=%q want=%q", string(got), string(payload))
	}

	// Verify static CLI self-test (--json and usage codes).
	var out, errBuf bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI(self-test --json) code=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected compact ok:true in JSON output, got %s", out.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := RunCLI(context.Background(), []string{"unknown-cmd"}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit code 2 on unknown command, got %d", code)
	}
}
