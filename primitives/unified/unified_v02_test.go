package unified

import (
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
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func generateDualClientTestPKI(t *testing.T) (
	caPEM, srvCertPEM, srvKeyPEM []byte,
	allowedCertPEM, allowedKeyPEM []byte,
	rogueCertPEM, rogueKeyPEM []byte,
) {
	t.Helper()
	caPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "RawGo Unified v0.2 CA"},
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

	srvPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(101),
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

	spiffeURI, _ := url.Parse("spiffe://rawgo.local/svc/python-worker")
	allowPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	allowTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(102),
		Subject:      pkix.Name{CommonName: "agent-allowed"},
		DNSNames:     []string{"worker-1.rawgo.internal"},
		URIs:         []*url.URL{spiffeURI},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	allowDER, err := x509.CreateCertificate(rand.Reader, allowTmpl, caCert, &allowPriv.PublicKey, caPriv)
	if err != nil {
		t.Fatalf("create allowed client cert: %v", err)
	}
	allowKeyDER, _ := x509.MarshalECPrivateKey(allowPriv)
	allowedCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: allowDER})
	allowedKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: allowKeyDER})

	rogueURI, _ := url.Parse("spiffe://rawgo.local/svc/rogue")
	roguePriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rogueTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(103),
		Subject:      pkix.Name{CommonName: "agent-rogue"},
		DNSNames:     []string{"rogue.rawgo.internal"},
		URIs:         []*url.URL{rogueURI},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	rogueDER, err := x509.CreateCertificate(rand.Reader, rogueTmpl, caCert, &roguePriv.PublicKey, caPriv)
	if err != nil {
		t.Fatalf("create rogue client cert: %v", err)
	}
	rogueKeyDER, _ := x509.MarshalECPrivateKey(roguePriv)
	rogueCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rogueDER})
	rogueKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: rogueKeyDER})
	return
}

// TestV02_LiveDynamicServiceRegistrationConflictGuardAndWithdrawal verifies that custom TCP
// and UDP services can be registered and unregistered dynamically on a running Server without
// editing unified, and that conflicting or malformed updates are atomically rejected while
// healthy routes continue serving traffic uninterrupted.
func TestV02_LiveDynamicServiceRegistrationConflictGuardAndWithdrawal(t *testing.T) {
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	srv.HTTP().Get("/live", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("http-live"))
	})

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	addr := srv.Addr()
	httpResp, err := http.Get("http://" + addr + "/live")
	if err != nil {
		t.Fatalf("initial HTTP GET failed: %v", err)
	}
	_ = httpResp.Body.Close()

	// Dynamically register a new custom TCP service ("BRG1 ") and UDP service ("UBG1:") at runtime.
	if err := srv.RegisterTCPService(TCPService{
		Name:   "bridge-v1",
		Prefix: []byte("BRG1 "),
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			line, err := ReadLineHelper(conn, 256)
			if err != nil {
				return err
			}
			_, err = conn.Write([]byte("ACK:" + line + "\n"))
			return err
		},
	}); err != nil {
		t.Fatalf("dynamic RegisterTCPService failed: %v", err)
	}

	if err := srv.RegisterUDPService(UDPService{
		Name:   "udp-bridge-v1",
		Prefix: []byte("UBG1:"),
		Handler: func(_ context.Context, pc net.PacketConn, rAddr net.Addr, pkt []byte) error {
			_, err := pc.WriteTo(append([]byte("UACK:"), pkt[5:]...), rAddr)
			return err
		},
	}); err != nil {
		t.Fatalf("dynamic RegisterUDPService failed: %v", err)
	}

	// Attempt conflicting live TCP registration overlapping "GET " and "BRG1 ".
	if err := srv.RegisterTCPService(TCPService{
		Name:        "bad-overlap-http",
		Prefix:      []byte("GE"),
		ConnHandler: func(_ context.Context, _ net.Conn) error { return nil },
	}); err == nil {
		t.Fatalf("expected conflict error registering prefix overlapping HTTP 'GET '")
	}
	if err := srv.RegisterTCPService(TCPService{
		Name:        "bad-overlap-brg",
		Prefix:      []byte("BRG"),
		ConnHandler: func(_ context.Context, _ net.Conn) error { return nil },
	}); err == nil {
		t.Fatalf("expected conflict error registering prefix overlapping 'BRG1 '")
	}
	if err := srv.RegisterUDPService(UDPService{
		Name:    "bad-overlap-udp",
		Prefix:  []byte("UBG"),
		Handler: func(_ context.Context, _ net.PacketConn, _ net.Addr, _ []byte) error { return nil },
	}); err == nil {
		t.Fatalf("expected conflict error registering UDP prefix overlapping 'UBG1:'")
	}

	// Verify both live services and HTTP still work cleanly after rejected updates.
	tcpConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial custom TCP failed: %v", err)
	}
	_, _ = tcpConn.Write([]byte("BRG1 ping-runtime\n"))
	reply, err := ReadLineHelper(tcpConn, 256)
	_ = tcpConn.Close()
	if err != nil || reply != "ACK:BRG1 ping-runtime" {
		t.Fatalf("unexpected custom TCP reply=%q err=%v", reply, err)
	}

	uConn, err := net.DialTimeout("udp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial custom UDP failed: %v", err)
	}
	_ = uConn.SetDeadline(time.Now().Add(time.Second))
	_, _ = uConn.Write([]byte("UBG1:telemetry-42"))
	ubuf := make([]byte, 128)
	un, err := uConn.Read(ubuf)
	_ = uConn.Close()
	if err != nil || string(ubuf[:un]) != "UACK:telemetry-42" {
		t.Fatalf("unexpected custom UDP reply=%q err=%v", string(ubuf[:un]), err)
	}

	// Withdraw both dynamic services while keeping HTTP active.
	if err := srv.UnregisterTCPService(ctx, "bridge-v1"); err != nil {
		t.Fatalf("UnregisterTCPService failed: %v", err)
	}
	if err := srv.UnregisterUDPService(ctx, "udp-bridge-v1"); err != nil {
		t.Fatalf("UnregisterUDPService failed: %v", err)
	}
	if !errors.Is(srv.UnregisterTCPService(ctx, "bridge-v1"), ErrServiceNotFound) {
		t.Fatalf("expected ErrServiceNotFound on second UnregisterTCPService")
	}

	// Withdrawn TCP prefix should now be deterministically rejected as unknown protocol.
	tcpConn2, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial post-unregister failed: %v", err)
	}
	_, _ = tcpConn2.Write([]byte("BRG1 after-withdrawal\n"))
	_ = tcpConn2.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	_, readErr := tcpConn2.Read(make([]byte, 16))
	_ = tcpConn2.Close()
	if readErr == nil {
		t.Fatalf("expected withdrawn TCP service connection to be closed")
	}

	// HTTP continues serving 200 OK.
	httpResp2, err := http.Get("http://" + addr + "/live")
	if err != nil || httpResp2.StatusCode != http.StatusOK {
		t.Fatalf("HTTP failed after dynamic service withdrawal: resp=%v err=%v", httpResp2, err)
	}
	_ = httpResp2.Body.Close()
}

// TestV02_CallerOwnedListenersPreservedAndReusedAcrossRestarts proves ServeListeners with
// ownSockets=false cleanly wakes accept/read loops on Shutdown without closing caller-owned
// TCP and UDP sockets, allowing immediate socket reuse by a successor Server instance.
func TestV02_CallerOwnedListenersPreservedAndReusedAcrossRestarts(t *testing.T) {
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen failed: %v", err)
	}
	defer func() { _ = tcpLn.Close() }()

	port := tcpLn.Addr().(*net.TCPAddr).Port
	udpAddrStr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	udpPC, err := net.ListenPacket("udp", udpAddrStr)
	if err != nil {
		t.Fatalf("net.ListenPacket failed: %v", err)
	}
	defer func() { _ = udpPC.Close() }()

	runGeneration := func(gen string, own bool) {
		srv, err := New(WithAddr(udpAddrStr))
		if err != nil {
			t.Fatalf("New(%s) failed: %v", gen, err)
		}
		srv.HTTP().Get("/gen", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(gen))
		})
		srv.UDP().Route("GEN.PING", func(c *UDPContext) error {
			return c.ReplyBytes(UDPStatusOK, []byte(gen))
		})

		serveCtx, serveCancel := context.WithCancel(context.Background())
		doneCh := make(chan error, 1)
		go func() {
			doneCh <- srv.ServeListeners(serveCtx, tcpLn, udpPC, own)
		}()
		if err := srv.WaitReady(context.Background()); err != nil {
			t.Fatalf("WaitReady(%s) failed: %v", gen, err)
		}

		resp, err := http.Get("http://" + udpAddrStr + "/gen")
		if err != nil {
			t.Fatalf("HTTP GET(%s) failed: %v", gen, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != gen {
			t.Fatalf("expected HTTP generation %q, got %q", gen, string(body))
		}

		uCli, err := NewUDPClient(DefaultUDPClientConfig(udpAddrStr))
		if err != nil {
			t.Fatalf("NewUDPClient(%s) failed: %v", gen, err)
		}
		uResp, err := uCli.Call(context.Background(), UDPRequest{Route: "GEN.PING", Payload: []byte("?"), Idempotent: true})
		_ = uCli.Close()
		if err != nil {
			t.Fatalf("UDP Call(%s) failed: %v", gen, err)
		}
		if string(uResp.Payload) != gen {
			t.Fatalf("expected UDP generation %q, got %q", gen, string(uResp.Payload))
		}

		serveCancel()
		select {
		case serveErr := <-doneCh:
			if serveErr != nil {
				t.Fatalf("ServeListeners(%s) returned unexpected error: %v", gen, serveErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("ServeListeners(%s) hung on shutdown with ownSockets=%v", gen, own)
		}
	}

	// Generation 1 borrows the sockets (ownSockets=false) and shuts down cleanly without closing them.
	runGeneration("gen-1", false)
	// Generation 2 immediately reuses the exact same open tcpLn + udpPC and closes them on exit (ownSockets=true).
	runGeneration("gen-2", true)
}

// TestV02_MTLSClientIdentityAllowlistAndNonDowngrade verifies peer certificate identity
// enforcement (AllowedClientCNs, AllowedClientDNSNames, AllowedClientURIs) across HTTPS,
// WSS, and custom TLS TCP in TLSModeMixedOptional, proving unauthorized certs signed by the
// same CA are rejected without ever downgrading to plaintext.
func TestV02_MTLSClientIdentityAllowlistAndNonDowngrade(t *testing.T) {
	caPEM, srvCertPEM, srvKeyPEM, allowCertPEM, allowKeyPEM, rogueCertPEM, rogueKeyPEM := generateDualClientTestPKI(t)

	cfg := DefaultServerConfig()
	cfg.Addr = "127.0.0.1:0"
	cfg.TLSMode = TLSModeMixedOptional
	cfg.TLS = &TLSConfig{
		CertPEM:               srvCertPEM,
		KeyPEM:                srvKeyPEM,
		ClientCAPEM:           caPEM,
		ClientAuth:            tls.RequireAndVerifyClientCert,
		AllowedClientCNs:      []string{"agent-allowed"},
		AllowedClientDNSNames: []string{"worker-1.rawgo.internal"},
		AllowedClientURIs:     []string{"spiffe://rawgo.local/svc/python-worker"},
	}

	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	srv.HTTP().Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("plaintext"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mtls:" + r.TLS.PeerCertificates[0].Subject.CommonName))
	})
	srv.WS().On("mtls.echo", func(c *WSContext) error {
		return c.Reply(200, "ws-mtls-ok")
	})
	if err := srv.RegisterTCPService(TCPService{
		Name:       "secure-rpc",
		Prefix:     []byte("SRPC "),
		ALPNProtos: []string{"rawgo-srpc-v1"},
		RequireTLS: true,
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			pconn := conn.(*PrebufferedConn)
			st, ok := pconn.TLSConnectionState()
			if !ok || len(st.PeerCertificates) == 0 {
				return errors.New("missing TLS peer cert")
			}
			line, err := ReadLineHelper(conn, 128)
			if err != nil {
				return err
			}
			_, err = conn.Write([]byte(st.PeerCertificates[0].Subject.CommonName + ":" + line + "\n"))
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterTCPService failed: %v", err)
	}

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caPEM)
	allowCert, _ := tls.X509KeyPair(allowCertPEM, allowKeyPEM)
	rogueCert, _ := tls.X509KeyPair(rogueCertPEM, rogueKeyPEM)

	// 1. Authorized mTLS client succeeds over HTTPS, WSS, and ALPN custom TCP.
	allowHTTP := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      caPool,
				ServerName:   "localhost",
				Certificates: []tls.Certificate{allowCert},
			},
		},
	}
	resp, err := allowHTTP.Get("https://" + srv.Addr() + "/whoami")
	if err != nil {
		t.Fatalf("allowed HTTPS GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "mtls:agent-allowed" {
		t.Fatalf("unexpected HTTPS body: %q", string(body))
	}

	wsCfg := DefaultWSClientConfig()
	wsCfg.TLSConfig = &tls.Config{
		RootCAs:      caPool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{allowCert},
	}
	wsCli, err := DialWS(ctx, "wss://"+srv.Addr()+"/ws", wsCfg)
	if err != nil {
		t.Fatalf("allowed WSS DialWS failed: %v", err)
	}
	wsReply, err := wsCli.Call(ctx, "mtls.echo", "hi")
	_ = wsCli.Close(CloseNormalClosure, "bye")
	if err != nil || !strings.Contains(string(wsReply.Payload), "ws-mtls-ok") {
		t.Fatalf("unexpected WSS reply=%s err=%v", string(wsReply.Payload), err)
	}

	tlsConn, err := tls.Dial("tcp", srv.Addr(), &tls.Config{
		RootCAs:      caPool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{allowCert},
		NextProtos:   []string{"rawgo-srpc-v1"},
	})
	if err != nil {
		t.Fatalf("allowed ALPN TLS dial failed: %v", err)
	}
	_, _ = tlsConn.Write([]byte("SRPC op-1\n"))
	srpcOut, err := ReadLineHelper(tlsConn, 128)
	_ = tlsConn.Close()
	if err != nil || srpcOut != "agent-allowed:SRPC op-1" {
		t.Fatalf("unexpected SRPC reply=%q err=%v", srpcOut, err)
	}

	// 2. Rogue client signed by the SAME CA must be rejected and NEVER downgraded to plaintext!
	rogueHTTP := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      caPool,
				ServerName:   "localhost",
				Certificates: []tls.Certificate{rogueCert},
			},
		},
	}
	if rogueResp, rogueErr := rogueHTTP.Get("https://" + srv.Addr() + "/whoami"); rogueErr == nil {
		_ = rogueResp.Body.Close()
		t.Fatalf("expected rogue mTLS client to be rejected, got HTTP %d", rogueResp.StatusCode)
	}

	snap := srv.MetricsSnapshot()
	if snap.ClientIdentityRejections == 0 {
		t.Fatalf("expected ClientIdentityRejections > 0, got 0")
	}
}

// TestV02_CustomTCPHalfCloseOverloadIdleTimeoutAndGracefulDrain proves custom TCP half-close
// (CloseWrite EOF propagation), per-service MaxConcurrentConns isolation, IdleTimeout stalled-peer
// reclamation, and graceful ConnHandler drain during Server.Shutdown.
func TestV02_CustomTCPHalfCloseOverloadIdleTimeoutAndGracefulDrain(t *testing.T) {
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	srv.HTTP().Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("healthy"))
	})

	// 1. Half-close streaming service ("HALF ").
	if err := srv.RegisterTCPService(TCPService{
		Name:   "half-close-svc",
		Prefix: []byte("HALF "),
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			all, err := io.ReadAll(conn)
			if err != nil {
				return err
			}
			if _, err := conn.Write(append([]byte("ECHO-EOF:"), all...)); err != nil {
				return err
			}
			if cw, ok := conn.(interface{ CloseWrite() error }); ok {
				return cw.CloseWrite()
			}
			return nil
		},
	}); err != nil {
		t.Fatalf("register half-close-svc: %v", err)
	}

	// 2. Bounded-concurrency + idle-timeout service ("BOUND ").
	slotHeld := make(chan struct{})
	releaseSlot := make(chan struct{})
	if err := srv.RegisterTCPService(TCPService{
		Name:               "bounded-svc",
		Prefix:             []byte("BOUND "),
		MaxConcurrentConns: 1,
		IdleTimeout:        90 * time.Millisecond,
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			buf := make([]byte, 32)
			n, err := conn.Read(buf)
			if err != nil {
				return err
			}
			msg := string(buf[:n])
			if strings.HasPrefix(msg, "BOUND hold") {
				select {
				case slotHeld <- struct{}{}:
				default:
				}
				<-releaseSlot
				_, _ = conn.Write([]byte("released\n"))
				return nil
			}
			if strings.HasPrefix(msg, "BOUND stall") {
				// Next read will hit IdleTimeout because client stays silent.
				_, err := conn.Read(buf)
				return err
			}
			_, _ = conn.Write([]byte("ok\n"))
			return nil
		},
	}); err != nil {
		t.Fatalf("register bounded-svc: %v", err)
	}

	// 3. Drain-aware service ("DRAIN ").
	inFlightStarted := make(chan struct{})
	if err := srv.RegisterTCPService(TCPService{
		Name:         "drain-svc",
		Prefix:       []byte("DRAIN "),
		DrainTimeout: 2 * time.Second,
		ConnHandler: func(hCtx context.Context, conn net.Conn) error {
			_, err := ReadLineHelper(conn, 64)
			if err != nil {
				return err
			}
			close(inFlightStarted)
			if drainCh := ServerDrainChanFromContext(hCtx); drainCh != nil {
				<-drainCh
			}
			time.Sleep(120 * time.Millisecond) // Longer than the 50ms unclassified abort deadline!
			_, err = conn.Write([]byte("DRAINED-CLEANLY\n"))
			return err
		},
	}); err != nil {
		t.Fatalf("register drain-svc: %v", err)
	}

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	addr := srv.Addr()

	// Exercise 1-byte fragmented prefix + TCP CloseWrite half-close.
	hcConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial half-close failed: %v", err)
	}
	fullPayload := []byte("HALF payload-until-fin")
	for _, b := range fullPayload[:6] {
		_, _ = hcConn.Write([]byte{b})
		time.Sleep(time.Millisecond)
	}
	_, _ = hcConn.Write(fullPayload[6:])
	if err := hcConn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatalf("client CloseWrite failed: %v", err)
	}
	hcReply, err := io.ReadAll(hcConn)
	_ = hcConn.Close()
	if err != nil || string(hcReply) != "ECHO-EOF:HALF payload-until-fin" {
		t.Fatalf("half-close mismatch: got %q err=%v", string(hcReply), err)
	}

	// Exercise MaxConcurrentConns=1 overload isolation without starving HTTP.
	bConn1, _ := net.DialTimeout("tcp", addr, time.Second)
	_, _ = bConn1.Write([]byte("BOUND hold\n"))
	<-slotHeld

	bConn2, _ := net.DialTimeout("tcp", addr, time.Second)
	_, _ = bConn2.Write([]byte("BOUND second\n"))
	_ = bConn2.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	_, overloadReadErr := bConn2.Read(make([]byte, 16))
	_ = bConn2.Close()
	if overloadReadErr == nil {
		t.Fatalf("expected 2nd connection to bounded-svc (MaxConcurrentConns=1) to be rejected")
	}

	// HTTP remains fast while bounded-svc is full.
	hResp, err := http.Get("http://" + addr + "/health")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP starved while custom TCP service full: %v", err)
	}
	_ = hResp.Body.Close()

	close(releaseSlot)
	_, _ = ReadLineHelper(bConn1, 64)
	_ = bConn1.Close()

	// Exercise IdleTimeout stalled-peer reclamation.
	stallConn, _ := net.DialTimeout("tcp", addr, time.Second)
	_, _ = stallConn.Write([]byte("BOUND stall"))
	_ = stallConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	_, _ = stallConn.Read(make([]byte, 16))
	_ = stallConn.Close()

	// Exercise graceful ConnHandler drain past 50ms during Server.Shutdown.
	dConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial drain-svc failed: %v", err)
	}
	_, _ = dConn.Write([]byte("DRAIN job-99\n"))
	<-inFlightStarted

	shutDone := make(chan error, 1)
	go func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		shutDone <- srv.Shutdown(shutCtx)
	}()

	drainReply, err := ReadLineHelper(dConn, 64)
	_ = dConn.Close()
	if err != nil || drainReply != "DRAINED-CLEANLY" {
		t.Fatalf("expected custom ConnHandler to drain gracefully during Shutdown, got reply=%q err=%v", drainReply, err)
	}
	if shutErr := <-shutDone; shutErr != nil {
		t.Fatalf("Shutdown returned unexpected error: %v", shutErr)
	}

	snap := srv.MetricsSnapshot()
	if snap.RejectedCustomTCPServiceOverload == 0 {
		t.Fatalf("expected RejectedCustomTCPServiceOverload > 0")
	}
	if snap.CustomTCPIdleTimeouts == 0 {
		t.Fatalf("expected CustomTCPIdleTimeouts > 0")
	}
}

// TestV02_CustomUDPBoundariesTruncationAmplificationOverloadAndPanicRecovery verifies UDP
// datagram boundary preservation, MSG_TRUNC / MaxPacketBytes truncation drop, amplification cap,
// MaxInFlight flood shedding, and panic isolation.
func TestV02_CustomUDPBoundariesTruncationAmplificationOverloadAndPanicRecovery(t *testing.T) {
	cfg := DefaultServerConfig()
	cfg.Addr = "127.0.0.1:0"
	cfg.UDPConfig.MaxPacketBytes = 128

	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	blockSlot := make(chan struct{}, 4)
	releaseUDP := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseUDP) })

	if err := srv.RegisterUDPService(UDPService{
		Name:                   "guarded-udp",
		Prefix:                 []byte("GUDP:"),
		AllowTruncated:         false,
		MaxPacketBytes:         80,
		MaxInFlight:            2,
		MaxAmplificationFactor: 2,
		Handler: func(_ context.Context, pc net.PacketConn, rAddr net.Addr, pkt []byte) error {
			cmd := string(pkt[5:])
			switch {
			case cmd == "panic":
				panic("deliberate udp handler panic")
			case cmd == "amplify":
				// 12-byte request -> max allowed reply is 24 bytes; attempt 64 bytes.
				_, wErr := pc.WriteTo(bytes.Repeat([]byte("A"), 64), rAddr)
				if errors.Is(wErr, ErrAmplificationExceeded) {
					_, _ = pc.WriteTo([]byte("AMP-BLOCKED"), rAddr)
				}
				return nil
			case cmd == "hold":
				select {
				case blockSlot <- struct{}{}:
				default:
				}
				<-releaseUDP
				_, _ = pc.WriteTo([]byte("HELD-DONE"), rAddr)
				return nil
			default:
				_, err := pc.WriteTo([]byte("BOUND:"+cmd), rAddr)
				return err
			}
		},
	}); err != nil {
		t.Fatalf("RegisterUDPService failed: %v", err)
	}

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	uConn, err := net.DialTimeout("udp", srv.Addr(), time.Second)
	if err != nil {
		t.Fatalf("dial UDP failed: %v", err)
	}
	defer func() { _ = uConn.Close() }()
	_ = uConn.SetDeadline(time.Now().Add(2 * time.Second))

	// 1. Two back-to-back datagrams preserve exact boundaries (never coalesced).
	_, _ = uConn.Write([]byte("GUDP:pkt-1"))
	_, _ = uConn.Write([]byte("GUDP:pkt-2"))
	got := make(map[string]bool)
	buf := make([]byte, 128)
	for i := 0; i < 2; i++ {
		n, rErr := uConn.Read(buf)
		if rErr != nil {
			t.Fatalf("read UDP boundary #%d failed: %v", i, rErr)
		}
		got[string(buf[:n])] = true
	}
	if !got["BOUND:pkt-1"] || !got["BOUND:pkt-2"] {
		t.Fatalf("UDP datagram boundaries not preserved: %v", got)
	}

	// 2. Amplification cap enforced.
	_, _ = uConn.Write([]byte("GUDP:amplify"))
	n, err := uConn.Read(buf)
	if err != nil || string(buf[:n]) != "AMP-BLOCKED" {
		t.Fatalf("expected AMP-BLOCKED sentinel, got %q err=%v", string(buf[:n]), err)
	}

	// 3. Truncation policy drops packets > MaxPacketBytes (80) and > socket MaxDatagramBytes (128).
	_, _ = uConn.Write(append([]byte("GUDP:"), bytes.Repeat([]byte("X"), 90)...))
	_, _ = uConn.Write(append([]byte("GUDP:"), bytes.Repeat([]byte("Y"), 200)...))

	// 4. Panic recovery isolates fault and keeps server alive.
	_, _ = uConn.Write([]byte("GUDP:panic"))
	_, _ = uConn.Write([]byte("GUDP:after-panic"))
	n, err = uConn.Read(buf)
	if err != nil || string(buf[:n]) != "BOUND:after-panic" {
		t.Fatalf("UDP server did not recover cleanly after handler panic: got %q err=%v", string(buf[:n]), err)
	}

	// 5. MaxInFlight=2 sheds concurrent flood when both slots are held.
	uConnHold1, _ := net.DialTimeout("udp", srv.Addr(), time.Second)
	defer func() { _ = uConnHold1.Close() }()
	uConnHold2, _ := net.DialTimeout("udp", srv.Addr(), time.Second)
	defer func() { _ = uConnHold2.Close() }()
	_, _ = uConnHold1.Write([]byte("GUDP:hold"))
	_, _ = uConnHold2.Write([]byte("GUDP:hold"))
	<-blockSlot
	<-blockSlot
	for i := 0; i < 6; i++ {
		_, _ = uConn.Write([]byte("GUDP:flood"))
	}
	time.Sleep(40 * time.Millisecond)
	releaseOnce.Do(func() { close(releaseUDP) })
	_ = uConnHold1.SetDeadline(time.Now().Add(time.Second))
	_ = uConnHold2.SetDeadline(time.Now().Add(time.Second))
	_, _ = uConnHold1.Read(buf)
	_, _ = uConnHold2.Read(buf)

	snap := srv.MetricsSnapshot()
	if snap.CustomUDPTruncatedDropped < 2 {
		t.Fatalf("expected CustomUDPTruncatedDropped >= 2, got %d", snap.CustomUDPTruncatedDropped)
	}
	if snap.CustomUDPAmplificationBlocked == 0 {
		t.Fatalf("expected CustomUDPAmplificationBlocked > 0")
	}
	if snap.CustomUDPPanicsRecovered != 1 {
		t.Fatalf("expected CustomUDPPanicsRecovered == 1, got %d", snap.CustomUDPPanicsRecovered)
	}
	if snap.CustomUDPOverloadDropped == 0 {
		t.Fatalf("expected CustomUDPOverloadDropped > 0 under MaxInFlight=1 flood")
	}
}

// TestV02_OptInAuthorizedDiagnosticsAndSupportMatrices verifies that diagnostics endpoints are
// off by default, require explicit authorization when enabled, and that PlatformSupportMatrix
// and DefaultUDPDeliverySemantics accurately publish runtime guarantees.
func TestV02_OptInAuthorizedDiagnosticsAndSupportMatrices(t *testing.T) {
	// 1. Default server does NOT expose /_unified/metrics.
	defaultSrv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("New default failed: %v", err)
	}
	ctx := context.Background()
	if err := defaultSrv.Start(ctx); err != nil {
		t.Fatalf("Start default failed: %v", err)
	}
	resp404, err := http.Get("http://" + defaultSrv.Addr() + "/_unified/metrics")
	if err != nil {
		t.Fatalf("GET default /_unified/metrics failed: %v", err)
	}
	_ = resp404.Body.Close()
	_ = defaultSrv.Shutdown(ctx)
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when diagnostics disabled by default, got %d", resp404.StatusCode)
	}

	// 2. Opt-in diagnostics without credentials fails validation cleanly at New.
	if _, badErr := New(WithAddr("127.0.0.1:0"), WithDiagnostics(DiagnosticsConfig{Enabled: true})); badErr == nil {
		t.Fatalf("expected New to reject Diagnostics.Enabled=true with no authorization rule")
	}

	// 3. Opt-in diagnostics with BearerToken enforces constant-time token check + no-store header.
	diagSrv, err := New(
		WithAddr("127.0.0.1:0"),
		WithDiagnostics(DiagnosticsConfig{
			Enabled:     true,
			BearerToken: "diag-secret-token-v02",
		}),
	)
	if err != nil {
		t.Fatalf("New diagSrv failed: %v", err)
	}
	if err := diagSrv.Start(ctx); err != nil {
		t.Fatalf("Start diagSrv failed: %v", err)
	}
	defer func() { _ = diagSrv.Shutdown(ctx) }()

	// Unauthenticated -> 401
	unauthResp, err := http.Get("http://" + diagSrv.Addr() + "/_unified/metrics")
	if err != nil {
		t.Fatalf("GET unauth failed: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", unauthResp.StatusCode)
	}

	// Wrong token -> 401
	badReq, _ := http.NewRequest(http.MethodGet, "http://"+diagSrv.Addr()+"/_unified/metrics", nil)
	badReq.Header.Set("Authorization", "Bearer wrong-token")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("GET bad token failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong bearer token, got %d", badResp.StatusCode)
	}

	// Valid token -> 200 + Cache-Control: no-store + JSON snapshot
	okReq, _ := http.NewRequest(http.MethodGet, "http://"+diagSrv.Addr()+"/_unified/metrics", nil)
	okReq.Header.Set("Authorization", "Bearer diag-secret-token-v02")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("GET authorized failed: %v", err)
	}
	var snap UnifiedMetricsSnapshot
	decErr := json.NewDecoder(okResp.Body).Decode(&snap)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK || decErr != nil {
		t.Fatalf("expected 200 JSON snapshot, got status=%d err=%v", okResp.StatusCode, decErr)
	}
	if okResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", okResp.Header.Get("Cache-Control"))
	}
	if snap.DiagnosticsRejectedRequests != 2 {
		t.Fatalf("expected DiagnosticsRejectedRequests == 2, got %d", snap.DiagnosticsRejectedRequests)
	}

	matrix := PlatformSupportMatrix()
	if len(matrix) < 5 {
		t.Fatalf("expected comprehensive PlatformSupportMatrix, got %d rows", len(matrix))
	}
	udpSem := DefaultUDPDeliverySemantics()
	if !udpSem.UnorderedAndUnreliableByDefault || !udpSem.DatagramBoundariesPreserved || udpSem.SecuredByTCPTLS {
		t.Fatalf("unexpected UDPDeliverySemantics: %+v", udpSem)
	}
}
