package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"time"

	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/quic"
)

func cmdH3Inspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("h3-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run RFC 9001 TLS 1.3 QUIC + RFC 9114 HTTP/3 + RFC 9297 WebTransport self-test")
	asJSON := fs.Bool("json", false, "Emit report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "h3-inspect: pass --self-test to run live UDP TLS 1.3 HTTP/3 & WebTransport verification")
		return 2
	}

	// 1. Verify RFC 9001 Appendix A.1 Initial vector
	dcid, _ := hex.DecodeString("8394c8f03e515708")
	cKeys, sKeys, err := quic.DeriveInitialKeyPair(dcid)
	if err != nil {
		fmt.Fprintf(stderr, "h3-inspect FAILED DeriveInitialKeyPair: %v\n", err)
		return 1
	}
	if hex.EncodeToString(cKeys.IV[:]) != "fa044b2f42a3fd3b46fb255c" || hex.EncodeToString(sKeys.IV[:]) != "0ac1493ca1905853b0bba03e" {
		fmt.Fprintln(stderr, "h3-inspect FAILED RFC 9001 Initial IV vector check")
		return 1
	}

	// 2. Live TLS 1.3 QUIC + HTTP/3 + WebTransport over UDP
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		fmt.Fprintf(stderr, "h3-inspect FAILED keygen: %v\n", err)
		return 1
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
		fmt.Fprintf(stderr, "h3-inspect FAILED cert: %v\n", err)
		return 1
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)

	srvTLS := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}},
		NextProtos:   []string{quic.NextProtoH3},
	}
	cliTLS := &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{quic.NextProtoH3},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		in, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Proto", r.Proto)
		_, _ = fmt.Fprintf(w, "%s:%s", r.Proto, string(in))
	})
	mux.HandleFunc("/wt", func(w http.ResponseWriter, r *http.Request) {
		sess, uerr := quic.UpgradeWebTransport(w, r)
		if uerr != nil {
			return
		}
		go func() {
			rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if dg, derr := sess.ReceiveDatagram(rctx); derr == nil {
				_ = sess.SendDatagram(append([]byte("wt-ack:"), dg...))
			}
		}()
	})

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(stderr, "h3-inspect FAILED ListenPacket: %v\n", err)
		return 1
	}
	h3Srv := quic.NewHTTP3Server(mux, srvTLS)
	if err := h3Srv.StartPacketConn(pc, true); err != nil {
		fmt.Fprintf(stderr, "h3-inspect FAILED StartPacketConn: %v\n", err)
		return 1
	}
	defer h3Srv.Close()

	tr := quic.NewHTTP3Transport(cliTLS)
	defer tr.Close()
	hc := &http.Client{Transport: tr, Timeout: 3 * time.Second}

	resp, err := hc.Post("https://"+h3Srv.Addr().String()+"/ping", "text/plain", strings.NewReader("rfc9114"))
	if err != nil {
		fmt.Fprintf(stderr, "h3-inspect FAILED HTTP/3 POST: %v\n", err)
		return 1
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "HTTP/3.0:rfc9114" {
		fmt.Fprintf(stderr, "h3-inspect unexpected HTTP/3 body: %q\n", string(body))
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wt, err := quic.DialWebTransport(ctx, "https://"+h3Srv.Addr().String()+"/wt", cliTLS)
	if err != nil {
		fmt.Fprintf(stderr, "h3-inspect FAILED DialWebTransport: %v\n", err)
		return 1
	}
	defer wt.Close()
	_ = wt.SendDatagram([]byte("frame-1"))
	wtOut, err := wt.ReceiveDatagram(ctx)
	if err != nil || string(wtOut) != "wt-ack:frame-1" {
		fmt.Fprintf(stderr, "h3-inspect WebTransport datagram mismatch: %q err=%v\n", string(wtOut), err)
		return 1
	}

	// 3. Verify QUIC v0.3.0 RFC 9000 §9 PATH_CHALLENGE/PATH_RESPONSE migration,
	// RFC 9001 0-RTT AntiReplayStrikeRegister, and RFC 9221/9297 DATAGRAM frames.
	v030Rep, err := protocolpack.ProbeQUICV030MigrationZeroRTTAndDatagram()
	if err != nil || !v030Rep.AllVerified {
		fmt.Fprintf(stderr, "h3-inspect FAILED QUIC v0.3.0 migration/0-RTT/datagram check: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":                             "ok",
			"quic_version":                       quic.Version,
			"rfc9001_iv":                         "verified",
			"http3_proto":                        resp.Proto,
			"webtransport":                       string(wtOut),
			"qpack_enabled":                      true,
			"v030_migration_verified":            v030Rep.PathChallengeResponseVerified && v030Rep.AntiAmplificationEnforced,
			"v030_zero_rtt_anti_replay_verified": v030Rep.ZeroRTTFirstAccepted && v030Rep.ZeroRTTReplayRejected && v030Rep.ZeroRTTUnsafeMethodRejected,
			"v030_datagram_verified":             v030Rep.DatagramRoundTripVerified,
			"negotiated_max_datagram_size":       v030Rep.NegotiatedMaxDatagramSize,
		})
		return 0
	}
	fmt.Fprintf(stdout, "h3-inspect self-test OK: version=%s rfc9001=PASS proto=%s webtransport=%s migration=PASS zero_rtt=PASS datagram=PASS\n",
		quic.Version, resp.Proto, string(wtOut))
	return 0
}
