package main

import (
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
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/quic"
)

func generateEphemeralLoopbackTLS() (*tls.Config, *tls.Config, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)

	srvTLS := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}},
		NextProtos:   []string{"h3"},
	}
	cliTLS := &tls.Config{
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{"h3"},
	}
	return srvTLS, cliTLS, nil
}

func runDemo() (string, int, string, string, error) {
	secret := []byte("rawgo-quic-secret-key-0123456789")
	mux := quic.NewMultiplexer(secret, 1200)
	now := time.Now()

	pkt := quic.Packet{
		Header: quic.PacketHeader{
			Type:         quic.PacketTypeOneRTT,
			DestConnID:   0x1001,
			SrcConnID:    0x2002,
			PacketNumber: 1,
		},
		Frames: []quic.Frame{
			{
				Type: quic.FrameTypeStream,
				Stream: &quic.StreamFrame{
					StreamID: 0,
					Offset:   0,
					Fin:      true,
					Data:     []byte("HTTP/3-over-QUIC"),
				},
			},
		},
	}
	raw := quic.SealPacket(pkt, secret)
	mux.Congestion().OnPacketSent(1, len(raw), now)
	mux.Congestion().OnAckReceived(quic.AckFrame{
		LargestAcked: 1,
		AckDelay:     500 * time.Microsecond,
		Ranges:       []quic.AckRange{{Smallest: 1, Largest: 1}},
	}, now.Add(12*time.Millisecond))

	_, delivered, err := mux.IngestPacket(raw, now)
	if err != nil {
		return "", 0, "", "", err
	}

	// Live v0.2.0 RFC 9000/9001 TLS 1.3 QUIC + RFC 9114 HTTP/3 + RFC 9297 WebTransport over UDP
	srvTLS, cliTLS, err := generateEphemeralLoopbackTLS()
	if err != nil {
		return "", 0, "", "", err
	}
	httpMux := http.NewServeMux()
	httpMux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Proto", r.Proto)
		_, _ = fmt.Fprintf(w, "%s:%s", r.Proto, string(body))
	})
	httpMux.HandleFunc("/wt", func(w http.ResponseWriter, r *http.Request) {
		sess, err := quic.UpgradeWebTransport(w, r)
		if err != nil {
			return
		}
		go func() {
			rCtx, rCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer rCancel()
			dgram, err := sess.ReceiveDatagram(rCtx)
			if err == nil {
				_ = sess.SendDatagram(append([]byte("wt:"), dgram...))
			}
		}()
	})

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return "", 0, "", "", err
	}
	h3Srv := quic.NewHTTP3Server(httpMux, srvTLS)
	if err := h3Srv.StartPacketConn(pc, true); err != nil {
		return "", 0, "", "", err
	}
	defer h3Srv.Close()
	addr := h3Srv.Addr().String()

	h3Tr := quic.NewHTTP3Transport(cliTLS)
	defer h3Tr.Close()
	client := &http.Client{Transport: h3Tr, Timeout: 3 * time.Second}

	resp, err := client.Post("https://"+addr+"/hello", "text/plain", strings.NewReader("live-tls13-udp"))
	if err != nil {
		return "", 0, "", "", err
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wtSess, err := quic.DialWebTransport(ctx, "https://"+addr+"/wt", cliTLS)
	if err != nil {
		return "", 0, "", "", err
	}
	defer wtSess.Close()
	if err := wtSess.SendDatagram([]byte("ping")); err != nil {
		return "", 0, "", "", err
	}
	wtEcho, err := wtSess.ReceiveDatagram(ctx)
	if err != nil {
		return "", 0, "", "", err
	}

	return string(delivered[0]), mux.Congestion().Stats().Cwnd, string(respBody), string(wtEcho), nil
}

func main() {
	msg, cwnd, h3Body, wtEcho, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("quic-showcase msg=%s cwnd=%d h3=%s wt=%s\n", msg, cwnd, h3Body, wtEcho)
}
