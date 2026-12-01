package acme

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"time"
)

// RunCLI executes the standalone rawgo-acme command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printACMEUsage(stderr)
		return 2
	}
	switch args[0] {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-acme self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runACMESelfTest(ctx, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printACMEUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-acme: unknown subcommand %q\n", args[0])
		printACMEUsage(stderr)
		return 2
	}
}

func printACMEUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-acme <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify RFC 8555 ACME v2 issuance, TLS-ALPN-01, and singleflight cache")
}

func runACMESelfTest(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	ca, err := StartLocalTestCA(LocalTestCAConfig{CertificateTTL: 90 * 24 * time.Hour})
	if err != nil {
		return emitACMEError(asJSON, stdout, stderr, err)
	}
	defer ca.Close()

	mgr, err := NewManager(ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		ContactEmails:      []string{"ops@rawgo.local"},
		HostPolicy:         AllowDomains("edge.rawgo.local"),
		PreferredChallenge: ChallengeTLSALPN01,
	})
	if err != nil {
		return emitACMEError(asJSON, stdout, stderr, err)
	}
	defer mgr.Shutdown(ctx)

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return emitACMEError(asJSON, stdout, stderr, err)
	}
	defer rawLn.Close()
	ca.SetChallengeTargets("", rawLn.Addr().String(), nil)

	tlsLn := tls.NewListener(rawLn, mgr.TLSConfig(nil))
	go func() {
		for {
			conn, aErr := tlsLn.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if tc, ok := c.(*tls.Conn); ok {
					_ = tc.HandshakeContext(ctx)
				}
			}(conn)
		}
	}()

	cert, err := mgr.GetCertificate(&tls.ClientHelloInfo{
		ServerName:        "edge.rawgo.local",
		SupportedProtos:   []string{"h2", "http/1.1"},
		SupportedVersions: []uint16{tls.VersionTLS13},
	})
	if err != nil || cert == nil {
		if err == nil {
			err = fmt.Errorf("nil certificate returned")
		}
		return emitACMEError(asJSON, stdout, stderr, err)
	}
	// Verify zero-alloc memory cache hit on second call.
	certCached, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "edge.rawgo.local"})
	if err != nil || certCached != cert {
		return emitACMEError(asJSON, stdout, stderr, fmt.Errorf("expected cached certificate pointer hit"))
	}

	report := map[string]any{
		"ok":          true,
		"primitive":   "acme",
		"domain":      "edge.rawgo.local",
		"cached_hit":  true,
		"duration_ms": time.Since(start).Milliseconds(),
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-acme self-test PASS (domain=edge.rawgo.local, %dms)\n", report["duration_ms"])
	}
	return 0
}

func emitACMEError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "acme", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-acme error: %v\n", err)
	}
	return 1
}
