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
	case "checkout":
		return cmdCheckout(args, stdout, stderr)
	case "archive-settled":
		return cmdArchiveSettled(args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q (supported: serve, selfcheck, stats, checkout, archive-settled)\n", sub)
		return 2
	}
}

func openConfiguredCommerce(dataDir string) (*CommerceApp, error) {
	cfg := config.New()
	dotEnvDir := ""
	if _, err := os.Stat(".env"); err == nil {
		dotEnvDir = "."
	}
	if dataDir == "" {
		dataDir = os.Getenv("DATA_DIR")
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "var", "rawcommerce")
	}
	if addr := strings.TrimSpace(os.Getenv("HTTP_ADDR")); addr != "" {
		cfg.Set("HTTP_ADDR", addr)
	}
	if sec := strings.TrimSpace(os.Getenv("APP_SECRET")); sec != "" {
		cfg.Set("APP_SECRET", sec)
	}
	if loc := strings.TrimSpace(os.Getenv("DEFAULT_LOCALE")); loc != "" {
		cfg.Set("DEFAULT_LOCALE", loc)
	}
	return NewCommerceApp(CommerceOptions{
		Config:    cfg,
		DotEnvDir: dotEnvDir,
		DataDir:   dataDir,
	})
}

func cmdServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8090", "TCP HTTP listen address")
	dataDir := fs.String("data-dir", "./var/rawcommerce", "Durable data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawCommerce Sovereign Multi-Currency Storefront")
	cfg.Set("HTTP_ADDR", *addr)
	sec := strings.TrimSpace(os.Getenv("APP_SECRET"))
	if len(sec) < 16 {
		sec = "rawcommerce-local-dev-secret-2026"
	}
	cfg.Set("APP_SECRET", sec)

	app, err := NewCommerceApp(CommerceOptions{
		Config:  cfg,
		DataDir: *dataDir,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawcommerce init failed: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcommerce start failed: %v\n", err)
		return 1
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(shutCtx)
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.Core.HTTPServer.ListenAndServe(ctx)
	}()

	fmt.Fprintf(stdout, "RawCommerce listening on http://%s (MCP: http://%s/_mcp, OTLP: http://%s/_packs/observability/traces/otlp)\n", *addr, *addr, *addr)
	fmt.Fprintf(stdout, "Demo Merchant Admin: %s / %s\n", DemoMerchantEmail, DemoMerchantPass)
	fmt.Fprintf(stdout, "Demo Buyer:          %s / %s\n", DemoBuyerEmail, DemoBuyerPass)

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Core.HTTPServer.Shutdown(shutCtx)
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
	asJSON := fs.Bool("json", false, "Emit stats as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	app, err := openConfiguredCommerce(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "rawcommerce init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcommerce start failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(ctx) }()

	res, err := ExecCommerceStats(ctx, app.Core, nil)
	if err != nil {
		fmt.Fprintf(stderr, "commerce.stats failed: %v\n", err)
		return 1
	}
	st, _ := res.(CommerceStats)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	}
	fmt.Fprintf(stdout, "%s: primitives=%d products=%d paid=%d fulfilled=%d refunded=%d ledger_events=%d\n",
		st.AppName, st.ActivePrimitives, st.ProductsCount, st.PaidOrders, st.FulfilledOrders, st.RefundedOrders, st.LedgerEvents)
	return 0
}

func cmdCheckout(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("checkout", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Data directory")
	sku := fs.String("sku", "SKU-HSM-01", "Catalog SKU to purchase")
	qty := fs.Int("qty", 1, "Quantity to purchase")
	currency := fs.String("currency", "USD", "Settlement currency (USD|EUR|GBP)")
	buyer := fs.String("buyer", DemoBuyerEmail, "Buyer email address")
	locale := fs.String("locale", "en-US", "Locale (en-US|fr-FR|es-ES)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	app, err := openConfiguredCommerce(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "rawcommerce init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcommerce start failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(ctx) }()

	res, err := ExecOrderCheckout(ctx, app.Core, map[string]any{
		"sku":         *sku,
		"qty":         *qty,
		"currency":    *currency,
		"buyer_email": *buyer,
		"locale":      *locale,
	})
	if err != nil {
		fmt.Fprintf(stderr, "order.checkout failed: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}

func cmdArchiveSettled(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("archive-settled", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	app, err := openConfiguredCommerce(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "rawcommerce init failed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "rawcommerce start failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(ctx) }()

	res, err := ExecLedgerArchiveSettled(ctx, app.Core, nil)
	if err != nil {
		fmt.Fprintf(stderr, "ledger.archive_settled failed: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}

func cmdSelfCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("selfcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit self-check verification report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawcommerce-selfcheck-*")
	if err != nil {
		fmt.Fprintf(stderr, "mkdirtemp: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cfg := config.New()
	cfg.Set("APP_NAME", "RawCommerce SelfCheck")
	cfg.Set("APP_SECRET", "rawcommerce-selfcheck-secret-value-2026")

	app, err := NewCommerceApp(CommerceOptions{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		fmt.Fprintf(stderr, "NewCommerceApp failed: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "Start failed: %v\n", err)
		return 1
	}

	ts := httptest.NewServer(app.Handler())

	// 1. Verify WAF blocks /.env with 403 and GET /login emits W3C traceparent
	wafResp, werr := http.Get(ts.URL + "/.env")
	wafCode := 0
	if werr == nil {
		wafCode = wafResp.StatusCode
		_ = wafResp.Body.Close()
	}
	loginResp, lerr := http.Get(ts.URL + RouteAuthLoginPage())
	traceParent := ""
	if lerr == nil {
		traceParent = loginResp.Header.Get("Traceparent")
		_ = loginResp.Body.Close()
	}

	// 2. Exercise MCP typed tools over /_mcp
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		ts.Close()
		_ = app.Shutdown(ctx)
		fmt.Fprintf(stderr, "mcp.DialHTTP failed: %v\n", err)
		return 1
	}

	searchRes, err := mcpCli.CallTool(ctx, "commerce.search_catalog", map[string]any{
		"query": "signing",
		"limit": 5,
	})
	if err != nil || searchRes.IsError {
		_ = mcpCli.Close()
		ts.Close()
		_ = app.Shutdown(ctx)
		fmt.Fprintf(stderr, "MCP commerce.search_catalog failed: %v\n", err)
		return 1
	}

	coRes, err := mcpCli.CallTool(ctx, "commerce.checkout", map[string]any{
		"sku":         "SKU-HSM-01",
		"qty":         1,
		"currency":    "USD",
		"buyer_email": DemoBuyerEmail,
		"locale":      "en-US",
	})
	if err != nil || coRes.IsError {
		_ = mcpCli.Close()
		ts.Close()
		_ = app.Shutdown(ctx)
		fmt.Fprintf(stderr, "MCP commerce.checkout failed: %v\n", err)
		return 1
	}

	archRes, err := mcpCli.CallTool(ctx, "commerce.archive_settled", map[string]any{})
	if err != nil || archRes.IsError {
		_ = mcpCli.Close()
		ts.Close()
		_ = app.Shutdown(ctx)
		fmt.Fprintf(stderr, "MCP commerce.archive_settled failed: %v\n", err)
		return 1
	}
	_ = mcpCli.Close()
	ts.Close()

	stats, _ := app.computeStats(ctx)
	sqlitePath := app.Data.SQLitePath
	archivePath := filepath.Join(tmpDir, "sqlite", "settlement_archive.sqlite")
	if err := app.Shutdown(ctx); err != nil {
		fmt.Fprintf(stderr, "Shutdown failed: %v\n", err)
		return 1
	}

	repMain, mErr := sqlite.InspectFile(sqlitePath)
	repArch, aErr := sqlite.InspectFile(archivePath)
	integrityOK := mErr == nil && aErr == nil && repMain.IntegrityOK && repArch.IntegrityOK

	if stats.ActivePrimitives != 79 || wafCode != http.StatusForbidden || traceParent == "" || !integrityOK {
		fmt.Fprintf(stderr, "selfcheck invariant failed: primitives=%d waf=%d traceparent=%q integrityOK=%v (mainErr=%v archErr=%v)\n",
			stats.ActivePrimitives, wafCode, traceParent, integrityOK, mErr, aErr)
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
			"paid_orders":       stats.PaidOrders,
			"ledger_events":     stats.LedgerEvents,
			"waf_env_status":    wafCode,
			"traceparent":       traceParent != "",
			"sqlite_integrity":  "ok",
		})
		return 0
	}

	fmt.Fprintf(stdout, "rawcommerce selfcheck PASS: active_primitives=%d extensions=%v paid_orders=%d ledger_events=%d waf=%d sqlite_integrity=ok\n",
		stats.ActivePrimitives, stats.Extensions, stats.PaidOrders, stats.LedgerEvents, wafCode)
	return 0
}
