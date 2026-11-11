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
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHitlessSCMRightsListenerHandoffZeroDrops(t *testing.T) {
	ctx := context.Background()

	slowEntered := make(chan struct{})
	allowSlowFinish := make(chan struct{})

	srv1, err := New(WithAddr("127.0.0.1:0"), WithShutdownTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("New srv1: %v", err)
	}
	srv1.HTTP().Get("/gen", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "gen-1")
	})
	srv1.HTTP().Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(slowEntered)
		<-allowSlowFinish
		_ = Text(w, http.StatusOK, "gen-1-slow-drained")
	})
	if err := srv1.RegisterUDPService(UDPService{
		Name:   "ping",
		Prefix: []byte("PING:"),
		Handler: func(_ context.Context, pc net.PacketConn, raddr net.Addr, pkt []byte) error {
			_, err := pc.WriteTo([]byte("G1:"+string(pkt[5:])), raddr)
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterUDPService srv1: %v", err)
	}

	if err := srv1.Start(ctx); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer srv1.Shutdown(context.Background())

	sharedAddr := srv1.Addr()
	sharedPort := srv1.Port()

	// Start an in-flight slow request on srv1 BEFORE handoff.
	slowResultCh := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + sharedAddr + "/slow")
		if err != nil {
			slowResultCh <- "ERR:" + err.Error()
			return
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		slowResultCh <- string(b)
	}()
	<-slowEntered

	// Export listener FDs from srv1 and pass over a real Unix domain socket via SCM_RIGHTS!
	tcpExport, udpExport, err := srv1.ExportListenerFiles()
	if err != nil {
		t.Fatalf("ExportListenerFiles: %v", err)
	}
	defer tcpExport.Close()
	defer udpExport.Close()

	sockPath := filepath.Join("/tmp", fmt.Sprintf("u-scm-%d.sock", time.Now().UnixNano()))
	unixAddr := &net.UnixAddr{Name: sockPath, Net: "unix"}
	unixLn, err := net.ListenUnix("unix", unixAddr)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer unixLn.Close()

	type inheritedPair struct {
		tcp * net.TCPAddr
		tf  interface{ Close() error }
	}
	_ = inheritedPair{}

	recvDone := make(chan error, 1)
	var srv2 *Server
	go func() {
		uConn, aErr := unixLn.AcceptUnix()
		if aErr != nil {
			recvDone <- aErr
			return
		}
		defer uConn.Close()
		rxTCP, rxUDP, rErr := RecvListenersUnix(uConn)
		if rErr != nil {
			recvDone <- rErr
			return
		}
		defer rxTCP.Close()
		defer rxUDP.Close()

		var nErr error
		srv2, nErr = New(WithAddr(sharedAddr), WithShutdownTimeout(5*time.Second))
		if nErr != nil {
			recvDone <- nErr
			return
		}
		srv2.HTTP().Get("/gen", func(w http.ResponseWriter, _ *http.Request) {
			_ = Text(w, http.StatusOK, "gen-2")
		})
		_ = srv2.RegisterUDPService(UDPService{
			Name:   "ping",
			Prefix: []byte("PING:"),
			Handler: func(_ context.Context, pc net.PacketConn, raddr net.Addr, pkt []byte) error {
				_, wErr := pc.WriteTo([]byte("G2:"+string(pkt[5:])), raddr)
				return wErr
			},
		})
		recvDone <- srv2.StartInheritedFiles(ctx, rxTCP, rxUDP, true)
	}()

	uDial, err := net.DialUnix("unix", nil, unixAddr)
	if err != nil {
		t.Fatalf("DialUnix: %v", err)
	}
	if err := SendListenersUnix(uDial, tcpExport, udpExport); err != nil {
		_ = uDial.Close()
		t.Fatalf("SendListenersUnix: %v", err)
	}
	_ = uDial.Close()

	if err := <-recvDone; err != nil {
		t.Fatalf("srv2 StartInheritedFiles via SCM_RIGHTS failed: %v", err)
	}
	defer srv2.Shutdown(context.Background())

	if srv2.Port() != sharedPort {
		t.Fatalf("expected srv2 inherited port %d, got %d", sharedPort, srv2.Port())
	}

	// Hammer HTTP on sharedAddr continuously while retiring srv1!
	var reqTotal, reqErrors, gen2Seen atomic.Int64
	stopLoad := make(chan struct{})
	var loadWG sync.WaitGroup
	for w := 0; w < 4; w++ {
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			cli := &http.Client{
				Timeout:   2 * time.Second,
				Transport: &http.Transport{DisableKeepAlives: true},
			}
			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				resp, gErr := cli.Get("http://" + sharedAddr + "/gen")
				reqTotal.Add(1)
				if gErr != nil {
					reqErrors.Add(1)
					continue
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if string(body) == "gen-2" {
					gen2Seen.Add(1)
				}
			}
		}()
	}

	// Drain srv1 gracefully while release of slow stream completes mid-drain.
	go func() {
		time.Sleep(40 * time.Millisecond)
		close(allowSlowFinish)
	}()
	if err := srv1.Shutdown(ctx); err != nil {
		t.Fatalf("srv1.Shutdown failed: %v", err)
	}

	time.Sleep(60 * time.Millisecond)
	close(stopLoad)
	loadWG.Wait()

	if gotSlow := <-slowResultCh; gotSlow != "gen-1-slow-drained" {
		t.Fatalf("expected in-flight gen-1 slow stream to drain cleanly, got %q", gotSlow)
	}
	if reqErrors.Load() != 0 {
		t.Fatalf("expected ZERO dropped HTTP requests across hitless handoff, got %d errors out of %d", reqErrors.Load(), reqTotal.Load())
	}
	if gen2Seen.Load() == 0 {
		t.Fatalf("expected srv2 (gen-2) to serve traffic after srv1 retirement")
	}

	// Verify UDP on sharedAddr is now served by srv2 (G2:ok).
	udpCli, err := net.DialTimeout("udp", sharedAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial UDP: %v", err)
	}
	defer udpCli.Close()
	_ = udpCli.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := udpCli.Write([]byte("PING:cutover")); err != nil {
		t.Fatalf("UDP write: %v", err)
	}
	var ubuf [64]byte
	un, err := udpCli.Read(ubuf[:])
	if err != nil || string(ubuf[:un]) != "G2:cutover" {
		t.Fatalf("expected UDP G2:cutover from srv2 after srv1 shutdown, got %q (%v)", string(ubuf[:un]), err)
	}
}

func TestProxyProtocolV1V2AndUntrustedSpoofRejection(t *testing.T) {
	ctx := context.Background()

	// 1. Trusted loopback proxy: verify PROXY v1 (IPv4) and PROXY v2 (IPv6) across HTTP and Custom TCP.
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithProxyProtocol(ProxyProtocolConfig{
			Enabled:      true,
			TrustedCIDRs: []string{"127.0.0.1/32"},
		}),
	)
	if err != nil {
		t.Fatalf("New trusted proxy server: %v", err)
	}
	srv.HTTP().Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, r.RemoteAddr)
	})
	if err := srv.RegisterTCPService(TCPService{
		Name:   "echo-ip",
		Prefix: []byte("WHO\n"),
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			buf := make([]byte, 4)
			if _, err := io.ReadFull(conn, buf); err != nil {
				return err
			}
			_, err := io.WriteString(conn, conn.RemoteAddr().String()+"\n")
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterTCPService: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	// Send PROXY v1 + HTTP/1.1 GET /whoami
	c1, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial c1: %v", err)
	}
	v1Hdr, _ := EncodeProxyV1Header(
		&net.TCPAddr{IP: net.ParseIP("198.51.100.77"), Port: 41234},
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: srv.Port()},
	)
	_, _ = c1.Write(append(v1Hdr, []byte("GET /whoami HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n")...))
	rawHTTPResp, _ := io.ReadAll(c1)
	_ = c1.Close()
	if !strings.Contains(string(rawHTTPResp), "198.51.100.77:41234") {
		t.Fatalf("expected HTTP handler to see PROXY v1 client IP 198.51.100.77:41234, got %q", string(rawHTTPResp))
	}

	// Send binary PROXY v2 (IPv6) + custom TCP "WHO\n"
	c2, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial c2: %v", err)
	}
	v2Hdr, err := EncodeProxyV2Header(
		&net.TCPAddr{IP: net.ParseIP("2001:db8::cafe"), Port: 55111},
		&net.TCPAddr{IP: net.ParseIP("::1"), Port: srv.Port()},
	)
	if err != nil {
		t.Fatalf("EncodeProxyV2Header: %v", err)
	}
	_, _ = c2.Write(append(v2Hdr, []byte("WHO\n")...))
	line, err := ReadLineHelper(c2, 256)
	_ = c2.Close()
	if err != nil || strings.TrimSpace(line) != "[2001:db8::cafe]:55111" {
		t.Fatalf("expected custom TCP service to see PROXY v2 client IP [2001:db8::cafe]:55111, got %q (%v)", line, err)
	}
	if srv.MetricsSnapshot().ProxyAcceptedConns != 2 {
		t.Fatalf("expected ProxyAcceptedConns == 2, got %d", srv.MetricsSnapshot().ProxyAcceptedConns)
	}

	// 2. Untrusted peer (127.0.0.1 NOT in 10.250.0.0/16) with AllowDirectUntrusted=true:
	//    - Direct HTTP request succeeds with real loopback IP.
	//    - Forged PROXY v1 & v2 headers are immediately rejected!
	srvUntrusted, err := New(
		WithAddr("127.0.0.1:0"),
		WithProxyProtocol(ProxyProtocolConfig{
			Enabled:              true,
			TrustedCIDRs:         []string{"10.250.0.0/16"},
			AllowDirectUntrusted: true,
		}),
	)
	if err != nil {
		t.Fatalf("New srvUntrusted: %v", err)
	}
	srvUntrusted.HTTP().Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, r.RemoteAddr)
	})
	if err := srvUntrusted.Start(ctx); err != nil {
		t.Fatalf("srvUntrusted.Start: %v", err)
	}
	defer srvUntrusted.Shutdown(context.Background())

	directResp, err := http.Get("http://" + srvUntrusted.Addr() + "/whoami")
	if err != nil {
		t.Fatalf("direct HTTP request failed: %v", err)
	}
	directBody, _ := io.ReadAll(directResp.Body)
	_ = directResp.Body.Close()
	if !strings.HasPrefix(string(directBody), "127.0.0.1:") {
		t.Fatalf("expected authentic 127.0.0.1 RemoteAddr on direct untrusted request, got %q", string(directBody))
	}

	// Forged PROXY v1 from untrusted 127.0.0.1 must be rejected!
	forged1, _ := net.DialTimeout("tcp", srvUntrusted.Addr(), 2*time.Second)
	_, _ = forged1.Write(append(v1Hdr, []byte("GET /whoami HTTP/1.1\r\nHost: x\r\n\r\n")...))
	f1Out, _ := io.ReadAll(forged1)
	_ = forged1.Close()
	if len(f1Out) != 0 {
		t.Fatalf("expected forged PROXY v1 connection to be closed immediately with 0 response bytes, got %q", string(f1Out))
	}

	// Forged PROXY v2 from untrusted 127.0.0.1 must be rejected!
	forged2, _ := net.DialTimeout("tcp", srvUntrusted.Addr(), 2*time.Second)
	_, _ = forged2.Write(append(v2Hdr, []byte("GET /whoami HTTP/1.1\r\nHost: x\r\n\r\n")...))
	f2Out, _ := io.ReadAll(forged2)
	_ = forged2.Close()
	if len(f2Out) != 0 {
		t.Fatalf("expected forged PROXY v2 connection to be closed immediately with 0 response bytes, got %q", string(f2Out))
	}
	if srvUntrusted.MetricsSnapshot().ProxyRejectedConns != 2 {
		t.Fatalf("expected ProxyRejectedConns == 2, got %d", srvUntrusted.MetricsSnapshot().ProxyRejectedConns)
	}
}

func TestDynamicGetCertificateACMETALPNAndSharedPortQUIC(t *testing.T) {
	ctx := context.Background()

	// Build two distinct self-signed certs: one for "acme-tls/1" ALPN and one for normal HTTPS.
	makeSelfCert := func(cn string) (*tls.Certificate, *x509.CertPool) {
		priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(99),
			Subject:      pkix.Name{CommonName: cn},
			DNSNames:     []string{"edge.rawgo.test"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatal(err)
		}
		leaf, _ := x509.ParseCertificate(der)
		pool := x509.NewCertPool()
		pool.AddCert(leaf)
		return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}, pool
	}
	acmeCert, _ := makeSelfCert("acme-validation-cert")
	appCert, appPool := makeSelfCert("app-production-cert")

	var alpnHandled atomic.Int64
	srv, err := New(
		WithAddr("127.0.0.1:0"),
		WithTLS(TLSConfig{
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				for _, p := range hello.SupportedProtos {
					if p == "acme-tls/1" {
						return acmeCert, nil
					}
				}
				return appCert, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.HTTP().Get("/hello", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, "https-ok")
	})
	if err := srv.RegisterTCPService(TCPService{
		Name:       "acme-tls-alpn",
		ALPNProtos: []string{"acme-tls/1"},
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			alpnHandled.Add(1)
			return conn.Close()
		},
	}); err != nil {
		t.Fatalf("RegisterTCPService acme-tls/1: %v", err)
	}

	// Register both QUIC and custom ASCII UDP service on the exact same shared UDP port!
	if err := srv.RegisterQUICService(func(_ context.Context, pc net.PacketConn, raddr net.Addr, pkt []byte) error {
		_, wErr := pc.WriteTo(append([]byte("QUIC-ACK:"), pkt[:4]...), raddr)
		return wErr
	}, 64); err != nil {
		t.Fatalf("RegisterQUICService: %v", err)
	}
	if err := srv.RegisterUDPService(UDPService{
		Name:   "utel",
		Prefix: []byte("UTEL:"),
		Handler: func(_ context.Context, pc net.PacketConn, raddr net.Addr, pkt []byte) error {
			_, wErr := pc.WriteTo([]byte("UTEL-ACK"), raddr)
			return wErr
		},
	}); err != nil {
		t.Fatalf("RegisterUDPService utel: %v", err)
	}
	srv.UDP().Route("ping", func(u *UDPContext) error {
		return u.ReplyBytes(UDPStatusOK, []byte("ENV-ACK"))
	})

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	// 1. Dial ALPN "acme-tls/1" -> must receive acme-validation-cert and route to acme-tls-alpn handler.
	alpnConn, err := tls.Dial("tcp", srv.Addr(), &tls.Config{
		ServerName:         "edge.rawgo.test",
		NextProtos:         []string{"acme-tls/1"},
		InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("tls.Dial acme-tls/1: %v", err)
	}
	st := alpnConn.ConnectionState()
	_, _ = io.ReadAll(alpnConn)
	_ = alpnConn.Close()
	if st.NegotiatedProtocol != "acme-tls/1" || st.PeerCertificates[0].Subject.CommonName != "acme-validation-cert" {
		t.Fatalf("unexpected acme-tls/1 cert/proto: proto=%q cn=%q", st.NegotiatedProtocol, st.PeerCertificates[0].Subject.CommonName)
	}
	if alpnHandled.Load() != 1 {
		t.Fatalf("expected alpnHandled == 1, got %d", alpnHandled.Load())
	}

	// 2. Dial HTTPS on the exact same port -> must receive app-production-cert!
	httpsCli := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    appPool,
				ServerName: "edge.rawgo.test",
			},
		},
	}
	resp, err := httpsCli.Get("https://" + srv.Addr() + "/hello")
	if err != nil {
		t.Fatalf("HTTPS GET /hello failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "https-ok" {
		t.Fatalf("expected https-ok, got %q", string(body))
	}

	// 3. Send RawGo-QUIC packet (type 0x01, 48 bytes), RFC 9000 Long Header packet (0xC3, 32 bytes),
	//    custom "UTEL:1" datagram, and RawGo UDP Envelope v1 RPC on the exact same UDP port!
	uConn, err := net.DialTimeout("udp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial UDP: %v", err)
	}
	defer uConn.Close()
	_ = uConn.SetDeadline(time.Now().Add(2 * time.Second))

	rawGoQuicPkt := bytes.Repeat([]byte{0xAA}, 48)
	rawGoQuicPkt[0] = 0x01 // RawGo-QUIC PacketTypeInitial
	_, _ = uConn.Write(rawGoQuicPkt)
	var rbuf [64]byte
	rn, err := uConn.Read(rbuf[:])
	if err != nil || !bytes.HasPrefix(rbuf[:rn], []byte("QUIC-ACK:\x01")) {
		t.Fatalf("expected QUIC-ACK for RawGo-QUIC packet, got %q (%v)", string(rbuf[:rn]), err)
	}

	ietfQuicPkt := bytes.Repeat([]byte{0xBB}, 32)
	ietfQuicPkt[0] = 0xC3 // RFC 9000 Long Header
	_, _ = uConn.Write(ietfQuicPkt)
	rn, err = uConn.Read(rbuf[:])
	if err != nil || !bytes.HasPrefix(rbuf[:rn], []byte("QUIC-ACK:\xC3")) {
		t.Fatalf("expected QUIC-ACK for RFC 9000 Long Header packet, got %q (%v)", string(rbuf[:rn]), err)
	}

	_, _ = uConn.Write([]byte("UTEL:metric=1"))
	rn, err = uConn.Read(rbuf[:])
	if err != nil || string(rbuf[:rn]) != "UTEL-ACK" {
		t.Fatalf("expected UTEL-ACK on shared UDP port, got %q (%v)", string(rbuf[:rn]), err)
	}

	udpEnvCli, err := NewUDPClient(DefaultUDPClientConfig(srv.Addr()))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer udpEnvCli.Close()
	envResp, err := udpEnvCli.Call(ctx, UDPRequest{Route: "ping", Payload: []byte("hi"), Idempotent: true})
	if err != nil || string(envResp.Payload) != "ENV-ACK" {
		t.Fatalf("expected ENV-ACK on shared UDP port, got %v (%v)", envResp, err)
	}

	if srv.MetricsSnapshot().QUICPacketsHandled != 2 {
		t.Fatalf("expected QUICPacketsHandled == 2, got %d", srv.MetricsSnapshot().QUICPacketsHandled)
	}
}

func FuzzProxyProtocolParsers(f *testing.F) {
	f.Add([]byte("PROXY TCP4 192.0.2.1 192.0.2.2 12345 443\r\nGET / HTTP/1.1\r\n"))
	f.Add([]byte("PROXY TCP6 2001:db8::1 2001:db8::2 54321 8443\r\n"))
	f.Add([]byte("PROXY UNKNOWN\r\n"))
	v2, _ := EncodeProxyV2Header(
		&net.TCPAddr{IP: net.ParseIP("198.51.100.1"), Port: 9000},
		&net.TCPAddr{IP: net.ParseIP("198.51.100.2"), Port: 443},
	)
	f.Add(v2)

	f.Fuzz(func(_ *testing.T, data []byte) {
		if idx := bytes.Index(data, []byte("\r\n")); idx >= 0 && idx <= 108 {
			_, _, _ = parseProxyV1Line(string(data[:idx]))
		}
		if len(data) >= 16 && bytes.HasPrefix(data, proxyV2Sig) {
			l := int(data[14])<<8 | int(data[15])
			if 16+l <= len(data) {
				_, _, _ = parseProxyV2Payload(data[12]&0x0F, data[13], data[16:16+l])
			}
		}
		_ = QUICPacketMatcher(data)
	})
}
