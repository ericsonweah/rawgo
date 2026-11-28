package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	sub := "selfcheck"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}

	switch sub {
	case "serve":
		return cmdServe(args, stdout, stderr)
	case "selfcheck":
		return cmdSelfCheck(args, stdout, stderr)
	case "stats":
		return cmdStats(args, stdout, stderr)
	case "rotate-secret":
		return cmdRotateSecret(args, stdout, stderr)
	case "snapshot-compliance":
		return cmdSnapshotCompliance(args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q (supported: serve, selfcheck, stats, rotate-secret, snapshot-compliance)\n", sub)
		return 2
	}
}

func openConfiguredCloud(dataDir string, enableHTTP3, enableLocalACME bool) (*CloudApp, error) {
	cfg := config.New()
	dotEnvDir := ""
	if _, err := os.Stat(".env"); err == nil {
		dotEnvDir = "."
	}
	if dataDir == "" {
		dataDir = os.Getenv("DATA_DIR")
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "var", "rawcloud")
	}
	if addr := strings.TrimSpace(os.Getenv("HTTP_ADDR")); addr != "" {
		cfg.Set("HTTP_ADDR", addr)
	}
	if sec := strings.TrimSpace(os.Getenv("APP_SECRET")); sec != "" {
		cfg.Set("APP_SECRET", sec)
	}
	return NewCloudApp(CloudOptions{
		Config:          cfg,
		DotEnvDir:       dotEnvDir,
		DataDir:         dataDir,
		EnableHTTP3:     enableHTTP3,
		HTTP3Addr:       os.Getenv("HTTP3_ADDR"),
		EnableLocalACME: enableLocalACME,
	})
}

func cmdServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8096", "TCP HTTP/1.1 listen address")
	dataDir := fs.String("data-dir", "./var/rawcloud", "Durable data directory")
	enableH3 := fs.Bool("http3", true, "Enable ephemeral TLS 1.3 QUIC HTTP/3 & WebTransport listener")
	localACME := fs.Bool("local-acme", true, "Enable local RFC 8555 ACME test CA when ACME_DIRECTORY_URL is unset")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawCloud Sovereign Zero-Trust Control Plane")
	cfg.Set("HTTP_ADDR", *addr)
	sec := strings.TrimSpace(os.Getenv("APP_SECRET"))
	if len(sec) < 16 {
		sec = "rawcloud-local-dev-secret-key-2026"
	}
	cfg.Set("APP_SECRET", sec)

	cloud, err := NewCloudApp(CloudOptions{
		Config:          cfg,
		DataDir:         *dataDir,
		EnableHTTP3:     *enableH3,
		EnableLocalACME: *localACME,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawcloud init failed: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := cloud.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcloud start failed: %v\n", err)
		return 1
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = cloud.Shutdown(shutCtx)
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- cloud.Core.HTTPServer.ListenAndServe(ctx)
	}()

	fmt.Fprintf(stdout, "RawCloud listening on http://%s (MCP: http://%s/_mcp, RPC: http://%s/_rpc", *addr, *addr, *addr)
	if h3 := cloud.Protocol.HTTP3Addr(); h3 != "" {
		fmt.Fprintf(stdout, ", HTTP/3 UDP: https://%s", h3)
	}
	fmt.Fprintf(stdout, ")\nSRE Admin: %s / %s\nSOC2 Auditor: %s / %s\n", DemoSREEmail, DemoSREPass, DemoAuditorEmail, DemoAuditorPass)

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = cloud.Core.HTTPServer.Shutdown(shutCtx)
		return 0
	case srvErr := <-errCh:
		if srvErr != nil {
			fmt.Fprintf(stderr, "http server error: %v\n", srvErr)
			return 1
		}
		return 0
	}
}

func cmdStats(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Durable data directory")
	asJSON := fs.Bool("json", true, "Emit stats as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cloud, err := openConfiguredCloud(*dataDir, false, false)
	if err != nil {
		fmt.Fprintf(stderr, "rawcloud stats init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cloud.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcloud stats start failed: %v\n", err)
		return 1
	}
	defer func() { _ = cloud.Shutdown(context.Background()) }()

	st, err := cloud.computeStats(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "rawcloud computeStats failed: %v\n", err)
		return 1
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(st, "", "  ")
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	fmt.Fprintf(stdout, "App: %s (%d primitives: %s)\nSecrets: %d (KEK v%d) | Rollouts: %d active / %d promoted | Runbooks: %d | Compliance: %d (cold=%d)\n",
		st.AppName, st.ActivePrimitives, st.ExtensionCSV, st.ManagedSecrets, st.LatestKEKVersion,
		st.ActiveRollouts, st.PromotedRollouts, st.IncidentRunbooks, st.ComplianceEvents, st.ColdArchivedEvents)
	return 0
}

func cmdRotateSecret(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rotate-secret", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Durable data directory")
	name := fs.String("name", "prod-postgres-dsn", "Managed secret name to rotate")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cloud, err := openConfiguredCloud(*dataDir, false, false)
	if err != nil {
		fmt.Fprintf(stderr, "rawcloud rotate-secret init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cloud.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcloud rotate-secret start failed: %v\n", err)
		return 1
	}
	defer func() { _ = cloud.Shutdown(context.Background()) }()

	res, err := ExecSecretRotate(ctx, cloud.Core, map[string]any{
		"name":  *name,
		"actor": "cli-sre@rawcloud.local",
	})
	if err != nil {
		fmt.Fprintf(stderr, "rotate-secret failed: %v\n", err)
		return 1
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func cmdSnapshotCompliance(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("snapshot-compliance", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Durable data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cloud, err := openConfiguredCloud(*dataDir, false, false)
	if err != nil {
		fmt.Fprintf(stderr, "rawcloud snapshot-compliance init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cloud.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcloud snapshot-compliance start failed: %v\n", err)
		return 1
	}
	defer func() { _ = cloud.Shutdown(context.Background()) }()

	res, err := ExecComplianceSnapshotCold(ctx, cloud.Core, map[string]any{
		"actor": "cli-sre@rawcloud.local",
	})
	if err != nil {
		fmt.Fprintf(stderr, "snapshot-compliance failed: %v\n", err)
		return 1
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func cmdSelfCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("selfcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit selfcheck report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawcloud-selfcheck-*")
	if err != nil {
		fmt.Fprintf(stderr, "mkdirtemp failed: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cfg := config.New()
	cfg.Set("APP_NAME", "RawCloud Sovereign SelfCheck")
	cfg.Set("APP_SECRET", "rawcloud-selfcheck-secret-key-2026")

	cloud, err := NewCloudApp(CloudOptions{
		Config:          cfg,
		DataDir:         tmpDir,
		EnableHTTP3:     true,
		EnableLocalACME: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "selfcheck NewCloudApp failed: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cloud.Start(ctx); err != nil {
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "selfcheck Start failed: %v\n", err)
		return 1
	}

	if got := len(cloud.Core.ActivePrimitives()); got < 127 {
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "expected >= 127 active primitives, got %d\n", got)
		return 1
	}
	if extCSV := strings.Join(cloud.Core.ExtensionNames(), ","); extCSV != "data,ai,protocol,ops,observability,commerce" {
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "unexpected extension names: %s\n", extCSV)
		return 1
	}

	ts := httptest.NewServer(cloud.Handler())

	// 1. Verify Edge WAF blocks /.env and /.git/config with 403
	for _, probe := range []string{"/.env", "/.git/config"} {
		resp, pErr := http.Get(ts.URL + probe)
		if pErr != nil {
			ts.Close()
			_ = cloud.Shutdown(context.Background())
			fmt.Fprintf(stderr, "WAF probe %s failed: %v\n", probe, pErr)
			return 1
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			ts.Close()
			_ = cloud.Shutdown(context.Background())
			fmt.Fprintf(stderr, "expected 403 on %s, got %d\n", probe, resp.StatusCode)
			return 1
		}
	}

	// 2. Verify MCP SRE tools (cloud.rotate_secret, cloud.advance_rollout, cloud.search_runbooks, cloud.snapshot_compliance)
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "mcp.DialHTTP failed: %v\n", err)
		return 1
	}
	if _, err := mcpCli.CallTool(ctx, "cloud.rotate_secret", map[string]any{"name": "prod-postgres-dsn"}); err != nil {
		_ = mcpCli.Close()
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "mcp cloud.rotate_secret failed: %v\n", err)
		return 1
	}
	if _, err := mcpCli.CallTool(ctx, "cloud.advance_rollout", map[string]any{"service_name": "edge-gateway"}); err != nil {
		_ = mcpCli.Close()
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "mcp cloud.advance_rollout failed: %v\n", err)
		return 1
	}
	if _, err := mcpCli.CallTool(ctx, "cloud.search_runbooks", map[string]any{"query": "vault rotation envelope", "limit": 2}); err != nil {
		_ = mcpCli.Close()
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "mcp cloud.search_runbooks failed: %v\n", err)
		return 1
	}
	if _, err := mcpCli.CallTool(ctx, "cloud.snapshot_compliance", map[string]any{}); err != nil {
		_ = mcpCli.Close()
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "mcp cloud.snapshot_compliance failed: %v\n", err)
		return 1
	}
	_ = mcpCli.Close()

	// 3. Verify typed RPC over /_rpc
	rpcCli, err := rpc.NewClient(rpc.DefaultClientConfig(ts.URL + "/_rpc"))
	if err != nil {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "rpc.NewClient failed: %v\n", err)
		return 1
	}
	rpcStats, err := rpc.CallTyped[rpcStatsRequest, CloudStats](ctx, rpcCli, "cloud.ControlPlane", "GetStats", rpcStatsRequest{IncludeCold: true})
	_ = rpcCli.Close()
	if err != nil || rpcStats.ActivePrimitives < 127 {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "rpc GetStats failed: err=%v stats=%+v\n", err, rpcStats)
		return 1
	}

	// 4. Verify PDF 1.7 Compliance Attestation
	pdfRes, err := cloud.renderComplianceAttestationPDF(ctx, DemoSREEmail)
	if err != nil || !bytes.HasPrefix(pdfRes.Bytes, []byte("%PDF-1.7")) {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "PDF 1.7 attestation failed: %v\n", err)
		return 1
	}
	if _, err := pdf.InspectPDF(pdfRes.Bytes); err != nil {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "InspectPDF failed: %v\n", err)
		return 1
	}

	// 5. Verify TLS 1.3 HTTP/3 + WebTransport /wt/events
	h3Addr := cloud.Protocol.HTTP3Addr()
	wtSess, err := quic.DialWebTransport(ctx, "https://"+h3Addr+"/wt/events", cloud.ClientTLS)
	if err != nil {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "DialWebTransport failed: %v\n", err)
		return 1
	}
	if err := wtSess.SendDatagram([]byte("probe")); err != nil {
		_ = wtSess.Close()
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "SendDatagram failed: %v\n", err)
		return 1
	}
	dgram, err := wtSess.ReceiveDatagram(ctx)
	_ = wtSess.Close()
	if err != nil || !strings.Contains(string(dgram), "primitives=") {
		ts.Close()
		_ = cloud.Shutdown(context.Background())
		fmt.Fprintf(stderr, "ReceiveDatagram unexpected: %q (%v)\n", string(dgram), err)
		return 1
	}

	mainDBPath := cloud.Data.SQLitePath
	coldDBPath := cloud.ColdDBPath
	ts.Close()
	if err := cloud.Shutdown(ctx); err != nil {
		fmt.Fprintf(stderr, "Shutdown failed: %v\n", err)
		return 1
	}

	rep, err := sqlite.InspectFile(mainDBPath)
	if err != nil || !rep.IntegrityOK || len(rep.Triggers) < 4 || len(rep.VirtualTables) < 1 {
		fmt.Fprintf(stderr, "sqlite.InspectFile(main) failed: err=%v rep=%+v\n", err, rep)
		return 1
	}
	coldRep, err := sqlite.InspectFile(coldDBPath)
	if err != nil || !coldRep.IntegrityOK {
		fmt.Fprintf(stderr, "sqlite.InspectFile(cold) failed: err=%v rep=%+v\n", err, coldRep)
		return 1
	}

	summary := map[string]any{
		"status":            "PASS",
		"kernel":            "github.com/ericsonweah/rawgo/mvc/core",
		"active_primitives": rpcStats.ActivePrimitives,
		"extensions":        rpcStats.Extensions,
		"sqlite_version":    sqlite.Version,
		"triggers":          len(rep.Triggers),
		"virtual_tables":    len(rep.VirtualTables),
		"cold_archived":     rpcStats.ColdArchivedEvents,
		"pdf_bytes":         pdfRes.ByteSize,
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(summary, "", "  ")
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	fmt.Fprintf(stdout, "RawCloud SelfCheck PASS: %d active primitives (%s), SQLite %s (triggers=%d, vtabs=%d), PDF=%d bytes\n",
		rpcStats.ActivePrimitives, rpcStats.ExtensionCSV, sqlite.Version, len(rep.Triggers), len(rep.VirtualTables), pdfRes.ByteSize)
	return 0
}
