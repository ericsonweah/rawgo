package quic

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func generateTestTLSCert(t testing.TB) (serverCfg, clientCfg *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(20261111),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		IsCA:         true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        cert,
	}
	serverCfg = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{tlsCert},
		NextProtos:   []string{NextProtoH3},
	}
	clientCfg = &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{NextProtoH3},
	}
	return serverCfg, clientCfg
}

func TestRFC9001InitialVectorsAndChaCha20Poly1305RFC8439(t *testing.T) {
	// 1. Official IETF RFC 9001 Appendix A.1 Initial Key Derivation Vector
	dcid, _ := hex.DecodeString("8394c8f03e515708")
	cKeys, sKeys, err := DeriveInitialKeyPair(dcid)
	if err != nil {
		t.Fatalf("DeriveInitialKeyPair failed: %v", err)
	}
	if got, want := hex.EncodeToString(cKeys.IV[:]), "fa044b2f42a3fd3b46fb255c"; got != want {
		t.Fatalf("RFC 9001 client Initial IV mismatch: got %s, want %s", got, want)
	}
	if got, want := hex.EncodeToString(sKeys.IV[:]), "0ac1493ca1905853b0bba03e"; got != want {
		t.Fatalf("RFC 9001 server Initial IV mismatch: got %s, want %s", got, want)
	}

	// 2. Official IETF RFC 8439 Section 2.8.2 ChaCha20-Poly1305 AEAD Vector
	key, _ := hex.DecodeString("808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	nonce, _ := hex.DecodeString("070000004041424344454647")
	aad, _ := hex.DecodeString("50515253c0c1c2c3c4c5c6c7")
	plaintext := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	aead := newChaCha20Poly1305AEAD(key)
	sealed := aead.Seal(nil, nonce, plaintext, aad)
	wantTag := "1ae10b594f09e26a7e902ecbd0600691"
	if gotTag := hex.EncodeToString(sealed[len(sealed)-16:]); gotTag != wantTag {
		t.Fatalf("RFC 8439 Poly1305 tag mismatch: got %s, want %s", gotTag, wantTag)
	}
	opened, err := aead.Open(nil, nonce, sealed, aad)
	if err != nil || !bytes.Equal(opened, plaintext) {
		t.Fatalf("ChaCha20-Poly1305 Open mismatch: err=%v", err)
	}

	// Verify ChaCha20 QUIC packet protection round-trip
	chachaKeys, err := DerivePacketProtectionKeys(tls.TLS_CHACHA20_POLY1305_SHA256, key)
	if err != nil {
		t.Fatalf("DerivePacketProtectionKeys(ChaCha20): %v", err)
	}
	shortPkt, err := SealShortHeaderPacket([]byte("12345678"), 42, []WireFrame{{
		Type:   wireFrameStreamBase,
		Stream: &StreamFrame{StreamID: 0, Offset: 0, Fin: true, Data: []byte("chacha-1rtt-ok")},
	}}, chachaKeys)
	if err != nil {
		t.Fatalf("SealShortHeaderPacket(ChaCha20): %v", err)
	}
	decPkt, err := OpenWirePacket(shortPkt, 8, chachaKeys)
	if err != nil || len(decPkt.Frames) != 1 || string(decPkt.Frames[0].Stream.Data) != "chacha-1rtt-ok" {
		t.Fatalf("OpenWirePacket(ChaCha20) mismatch: %+v err=%v", decPkt, err)
	}
}

func TestLiveTLS13QUICHTTP3MultiplexingAndWebTransport(t *testing.T) {
	serverTLS, clientTLS := generateTestTLSCert(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Proto", r.Proto)
		w.Header().Set("X-TLS-ALPN", r.TLS.NegotiatedProtocol)
		_, _ = fmt.Fprintf(w, `{"method":%q,"echo":%q}`, r.Method, string(body))
	})
	mux.HandleFunc("/api/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for i := 1; i <= 3; i++ {
			_, _ = fmt.Fprintf(w, "data: chunk-%d\n\n", i)
			if flusher != nil {
				flusher.Flush()
			}
		}
	})
	mux.HandleFunc("/wt/realtime", func(w http.ResponseWriter, r *http.Request) {
		sess, err := UpgradeWebTransport(w, r)
		if err != nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// 1. Echo bidirectional WebTransport stream
			st, err := sess.AcceptStream(ctx)
			if err == nil {
				in, _ := io.ReadAll(st)
				_, _ = st.Write(append([]byte("wt-stream:"), in...))
				_ = st.CloseWrite()
			}
			// 2. Echo unreliable WebTransport datagram
			dg, err := sess.ReceiveDatagram(ctx)
			if err == nil {
				_ = sess.SendDatagram(append([]byte("wt-dgram:"), dg...))
			}
		}()
	})

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	h3Srv := NewHTTP3Server(mux, serverTLS)
	if err := h3Srv.StartPacketConn(pc, true); err != nil {
		t.Fatalf("StartPacketConn: %v", err)
	}
	defer h3Srv.Close()

	addr := h3Srv.Addr().String()
	tr := NewHTTP3Transport(clientTLS)
	defer tr.Close()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}

	// 1. Concurrent multiplexed HTTP/3 POST requests over single pooled TLS 1.3 QUIC connection
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := fmt.Sprintf("msg-%d", idx)
			resp, rErr := client.Post("https://"+addr+"/api/echo", "text/plain", strings.NewReader(payload))
			if rErr != nil {
				errCh <- fmt.Errorf("POST %d failed: %w", idx, rErr)
				return
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.Proto != "HTTP/3.0" || resp.ProtoMajor != 3 {
				errCh <- fmt.Errorf("unexpected proto: %s", resp.Proto)
				return
			}
			if resp.Header.Get("X-TLS-ALPN") != "h3" {
				errCh <- fmt.Errorf("unexpected ALPN: %q", resp.Header.Get("X-TLS-ALPN"))
				return
			}
			if !strings.Contains(string(raw), payload) {
				errCh <- fmt.Errorf("body mismatch: %s", string(raw))
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	// 2. Streaming HTTP/3 response (DATA frames)
	sResp, err := client.Get("https://" + addr + "/api/stream")
	if err != nil {
		t.Fatalf("GET /api/stream: %v", err)
	}
	sBody, _ := io.ReadAll(sResp.Body)
	_ = sResp.Body.Close()
	if !strings.Contains(string(sBody), "chunk-1") || !strings.Contains(string(sBody), "chunk-3") {
		t.Fatalf("unexpected stream body: %q", string(sBody))
	}

	// 3. Negative path: untrusted CA must fail TLS 1.3 QUIC handshake!
	untrustedTLS := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: "localhost",
		NextProtos: []string{NextProtoH3},
		RootCAs:    x509.NewCertPool(), // empty pool
	}
	ctxBad, cancelBad := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelBad()
	if _, badErr := DialAddr(ctxBad, addr, untrustedTLS); badErr == nil {
		t.Fatal("expected TLS certificate verification failure with empty RootCAs")
	}

	// 4. RFC 9297 WebTransport over HTTP/3 (Bidirectional stream + HTTP/3 Datagram)
	wtCtx, wtCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer wtCancel()
	wtSess, err := DialWebTransport(wtCtx, "https://"+addr+"/wt/realtime", clientTLS)
	if err != nil {
		t.Fatalf("DialWebTransport: %v", err)
	}
	defer wtSess.Close()

	wtSt, err := wtSess.OpenStream()
	if err != nil {
		t.Fatalf("wtSess.OpenStream: %v", err)
	}
	_, _ = wtSt.Write([]byte("hello-bidi"))
	_ = wtSt.CloseWrite()
	echoedStream, err := io.ReadAll(wtSt)
	if err != nil || string(echoedStream) != "wt-stream:hello-bidi" {
		t.Fatalf("WebTransport stream mismatch: got %q err=%v", string(echoedStream), err)
	}

	if err := wtSess.SendDatagram([]byte("fast-tick-42")); err != nil {
		t.Fatalf("wtSess.SendDatagram: %v", err)
	}
	echoedDgram, err := wtSess.ReceiveDatagram(wtCtx)
	if err != nil || string(echoedDgram) != "wt-dgram:fast-tick-42" {
		t.Fatalf("WebTransport datagram mismatch: got %q err=%v", string(echoedDgram), err)
	}
}

func FuzzWirePacketAndQPACK(f *testing.F) {
	f.Add([]byte{0x00, 0x00, 0xc0 | 17, 0xc0 | 1, 0xc0 | 23})
	f.Add([]byte{0xc3, 0x00, 0x00, 0x00, 0x01, 0x08, 1, 2, 3, 4, 5, 6, 7, 8, 0x08, 8, 7, 6, 5, 4, 3, 2, 1, 0x00, 0x14})
	dcid := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	cKeys, _, _ := DeriveInitialKeyPair(dcid)
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeQPACKFieldSection(data)
		_, _ = DecodeWireFrames(data)
		_, _, _, _, _ = PeekWireHeader(data, 8)
		_, _ = OpenWirePacket(data, 8, cKeys)
	})
}
