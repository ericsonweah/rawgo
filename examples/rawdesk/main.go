package main

import (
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
	"github.com/ericsonweah/rawgo/primitives/quic"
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
	case "stats":
		return cmdStats(args, stdout, stderr)
	case "search-kb":
		return cmdSearchKB(args, stdout, stderr)
	case "create-ticket":
		return cmdCreateTicket(args, stdout, stderr)
	case "selfcheck":
		return cmdSelfCheck(args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q (supported: serve, stats, search-kb, create-ticket, selfcheck)\n", sub)
		return 2
	}
}

func openConfiguredDesk(dataDir string, enableHTTP3 bool) (*DeskApp, error) {
	cfg := config.New()
	dotEnvDir := ""
	if _, err := os.Stat(".env"); err == nil {
		dotEnvDir = "."
	}
	if dataDir == "" {
		dataDir = os.Getenv("DATA_DIR")
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "var", "rawdesk")
	}
	if addr := strings.TrimSpace(os.Getenv("HTTP_ADDR")); addr != "" {
		cfg.Set("HTTP_ADDR", addr)
	}
	if sec := strings.TrimSpace(os.Getenv("APP_SECRET")); sec != "" {
		cfg.Set("APP_SECRET", sec)
	}
	return NewDeskApp(DeskOptions{
		Config:      cfg,
		DotEnvDir:   dotEnvDir,
		DataDir:     dataDir,
		EnableHTTP3: enableHTTP3,
		HTTP3Addr:   os.Getenv("HTTP3_ADDR"),
	})
}

func cmdServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8094", "TCP HTTP/1.1 listen address")
	dataDir := fs.String("data-dir", "./var/rawdesk", "Durable data directory")
	enableH3 := fs.Bool("http3", true, "Enable ephemeral TLS 1.3 QUIC HTTP/3 & WebTransport listener")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawDesk AI Issue & Knowledge Workspace")
	cfg.Set("HTTP_ADDR", *addr)
	sec := strings.TrimSpace(os.Getenv("APP_SECRET"))
	if len(sec) < 16 {
		sec = "rawdesk-local-dev-secret-key-2026"
	}
	cfg.Set("APP_SECRET", sec)

	desk, err := NewDeskApp(DeskOptions{
		Config:      cfg,
		DataDir:     *dataDir,
		EnableHTTP3: *enableH3,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawdesk init failed: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := desk.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawdesk start failed: %v\n", err)
		return 1
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = desk.Shutdown(shutCtx)
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- desk.Core.HTTPServer.ListenAndServe(ctx)
	}()

	fmt.Fprintf(stdout, "RawDesk listening on http://%s (MCP: http://%s/_mcp", *addr, *addr)
	if h3 := desk.Protocol.HTTP3Addr(); h3 != "" {
		fmt.Fprintf(stdout, ", HTTP/3 UDP: https://%s", h3)
	}
	fmt.Fprintf(stdout, ")\nDemo Admin: %s / %s\n", DemoAdminEmail, DemoAdminPass)

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = desk.Core.HTTPServer.Shutdown(shutCtx)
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
	dataDir := fs.String("data-dir", "", "Data directory")
	asJSON := fs.Bool("json", true, "Emit stats as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	desk, err := openConfiguredDesk(*dataDir, false)
	if err != nil {
		fmt.Fprintf(stderr, "rawdesk stats failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := desk.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawdesk start failed: %v\n", err)
		return 1
	}
	defer func() { _ = desk.Shutdown(ctx) }()

	res, err := ExecDeskStats(ctx, desk.Core, nil)
	if err != nil {
		fmt.Fprintf(stderr, "desk.stats error: %v\n", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}
	st, _ := res.(*DeskStats)
	fmt.Fprintf(stdout, "%s: primitives=%d open=%d triaged=%d resolved=%d kb=%d\n",
		st.AppName, st.ActivePrimitives, st.OpenTickets, st.TriagedTickets, st.ResolvedTickets, st.KBArticles)
	return 0
}

func cmdSearchKB(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search-kb", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Data directory")
	query := fs.String("q", "WebTransport UDP datagram", "Hybrid BM25F + HNSW search query")
	category := fs.String("category", "", "Optional category filter")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	desk, err := openConfiguredDesk(*dataDir, false)
	if err != nil {
		fmt.Fprintf(stderr, "rawdesk init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := desk.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawdesk start failed: %v\n", err)
		return 1
	}
	defer func() { _ = desk.Shutdown(ctx) }()

	res, err := ExecKbHybridSearch(ctx, desk.Core, map[string]any{
		"query":    *query,
		"category": *category,
		"limit":    5,
	})
	if err != nil {
		fmt.Fprintf(stderr, "kb.hybrid_search failed: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}

func cmdCreateTicket(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("create-ticket", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Data directory")
	title := fs.String("title", "", "Ticket summary title")
	severity := fs.String("severity", "high", "Severity (low|medium|high|critical)")
	component := fs.String("component", "protocol", "Component name")
	description := fs.String("description", "", "Detailed symptom description")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	desk, err := openConfiguredDesk(*dataDir, false)
	if err != nil {
		fmt.Fprintf(stderr, "rawdesk init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := desk.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawdesk start failed: %v\n", err)
		return 1
	}
	defer func() { _ = desk.Shutdown(ctx) }()

	created, err := ExecTicketCreate(ctx, desk.Core, map[string]any{
		"title":             *title,
		"severity":          *severity,
		"component":         *component,
		"description":       *description,
		"reporter_email":    DemoAdminEmail,
		"skip_async_triage": "true",
	})
	if err != nil {
		fmt.Fprintf(stderr, "ticket.create failed: %v\n", err)
		return 1
	}
	rec, _ := created.(TicketRecord)
	triaged, err := ExecTicketAiTriage(ctx, desk.Core, map[string]any{
		"code":  rec.Code,
		"actor": "cli",
	})
	if err != nil {
		fmt.Fprintf(stderr, "ticket.ai_triage failed: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(triaged)
	return 0
}

func cmdSelfCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("selfcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit self-check verification report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawdesk-selfcheck-*")
	if err != nil {
		fmt.Fprintf(stderr, "mkdirtemp: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cfg := config.New()
	cfg.Set("APP_NAME", "RawDesk SelfCheck")
	cfg.Set("APP_SECRET", "rawdesk-selfcheck-secret-value-2026")

	desk, err := NewDeskApp(DeskOptions{
		Config:      cfg,
		DataDir:     tmpDir,
		EnableHTTP3: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "NewDeskApp failed: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := desk.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "Start failed: %v\n", err)
		return 1
	}

	ts := httptest.NewServer(desk.Core.Handler())
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		ts.Close()
		_ = desk.Shutdown(ctx)
		fmt.Fprintf(stderr, "mcp.DialHTTP failed: %v\n", err)
		return 1
	}

	createRes, err := mcpCli.CallTool(ctx, "desk.create_ticket", map[string]any{
		"title":       "UDP port 8443 QUIC datagram drops in edge POP",
		"severity":    "critical",
		"component":   "protocol",
		"description": "Edge POP drops WebTransport Extended CONNECT datagrams before ALPN h3 completes.",
	})
	if err != nil || createRes.IsError {
		_ = mcpCli.Close()
		ts.Close()
		_ = desk.Shutdown(ctx)
		fmt.Fprintf(stderr, "MCP desk.create_ticket failed: %v\n", err)
		return 1
	}

	// Wait briefly for background core.Queue worker to complete ticket.ai_triage
	var triagedTicket *TicketRecord
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		t, gerr := desk.getTicketByCode(ctx, "DESK-104")
		if gerr == nil && t.Status == "triaged" {
			triagedTicket = t
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = mcpCli.Close()
	ts.Close()

	// Verify live TLS 1.3 HTTP/3 UDP transport against /api/stats
	h3Tr := quic.NewHTTP3Transport(desk.ClientTLS)
	h3Client := &http.Client{Transport: h3Tr, Timeout: 5 * time.Second}
	h3Resp, err := h3Client.Get("https://" + desk.Protocol.HTTP3Addr() + RouteApiDeskStats())
	h3Proto := ""
	if err == nil {
		h3Proto = h3Resp.Proto
		_ = h3Resp.Body.Close()
	}
	_ = h3Tr.Close()

	stats, _ := desk.computeStats(ctx)
	sqlitePath := desk.Data.SQLitePath
	if err := desk.Shutdown(ctx); err != nil {
		fmt.Fprintf(stderr, "Shutdown failed: %v\n", err)
		return 1
	}

	// Inspect closed pure-Go SQLite3 file header & B-Tree integrity
	checkDB, err := sqlite.Open(sqlitePath)
	integrity := "error"
	if err == nil {
		_ = checkDB.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity)
		_ = checkDB.Close()
	}

	if triagedTicket == nil || triagedTicket.SuggestedKBCode != "KB-QUIC-01" || h3Proto != "HTTP/3.0" || integrity != "ok" {
		fmt.Fprintf(stderr, "selfcheck invariant failed: ticket=%+v h3=%q integrity=%q\n", triagedTicket, h3Proto, integrity)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":            "PASS",
			"kernel":            stats.Kernel,
			"active_primitives": stats.ActivePrimitives,
			"extensions":        stats.Extensions,
			"triaged_ticket":    triagedTicket.Code,
			"suggested_kb":      triagedTicket.SuggestedKBCode,
			"http3_proto":       h3Proto,
			"sqlite_integrity":  integrity,
		})
		return 0
	}

	fmt.Fprintf(stdout, "rawdesk selfcheck PASS: active_primitives=%d extensions=%v ticket=%s->%s http3=%s sqlite_integrity=%s\n",
		stats.ActivePrimitives, stats.Extensions, triagedTicket.Code, triagedTicket.SuggestedKBCode, h3Proto, integrity)
	return 0
}
