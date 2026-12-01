package quic

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"time"
)

// RunCLI executes the standalone rawgo-quic command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printQUICUsage(stderr)
		return 2
	}
	sub := args[0]
	switch sub {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-quic self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runQUICSelfTest(ctx, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printQUICUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-quic: unknown subcommand %q\n", sub)
		printQUICUsage(stderr)
		return 2
	}
}

func printQUICUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-quic <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify TLS 1.3 QUIC + HTTP/3 + graceful Shutdown in-memory/loopback")
}

func runQUICSelfTest(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	serverTLS, clientTLS, err := ephemeralLoopbackTLS()
	if err != nil {
		return emitQUICError(asJSON, stdout, stderr, err)
	}

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return emitQUICError(asJSON, stdout, stderr, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Second))
		w.Header().Set("X-Quic-Proto", NextProtoH3)
		_, _ = io.WriteString(w, "h3-pong")
	})
	srv := NewHTTP3Server(mux, serverTLS)
	if err := srv.StartPacketConn(pc, true); err != nil {
		_ = pc.Close()
		return emitQUICError(asJSON, stdout, stderr, err)
	}

	tr := NewHTTP3Transport(clientTLS)
	defer tr.Close()

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://"+srv.Addr().String()+"/ping", nil)
	if err != nil {
		_ = srv.Close()
		return emitQUICError(asJSON, stdout, stderr, err)
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		_ = srv.Close()
		return emitQUICError(asJSON, stdout, stderr, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	shutCtx, shutCancel := context.WithTimeout(ctx, 2*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		return emitQUICError(asJSON, stdout, stderr, err)
	}

	if resp.StatusCode != http.StatusOK || string(body) != "h3-pong" {
		return emitQUICError(asJSON, stdout, stderr, fmt.Errorf("unexpected HTTP/3 response: status=%d body=%q", resp.StatusCode, string(body)))
	}

	report := map[string]any{
		"ok":          true,
		"primitive":   "quic",
		"alpn":        NextProtoH3,
		"status_code": resp.StatusCode,
		"body":        string(body),
		"duration_ms": time.Since(start).Milliseconds(),
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-quic self-test PASS (%s, %dms)\n", NextProtoH3, report["duration_ms"])
	}
	return 0
}

func emitQUICError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "quic", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-quic error: %v\n", err)
	}
	return 1
}

func ephemeralLoopbackTLS() (*tls.Config, *tls.Config, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
		IsCA:                  true,
		BasicConstraintsValid: true,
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
	srvCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}},
		NextProtos:   []string{NextProtoH3},
	}
	cliCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{NextProtoH3},
	}
	return srvCfg, cliCfg, nil
}
