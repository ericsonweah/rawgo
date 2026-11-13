package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-console/console"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8095", "HTTP listen address for RawX Operator Console")
	dataDir := flag.String("data-dir", "", "Durable state directory (defaults to temporary directory)")
	selfTest := flag.Bool("self-test", false, "Run end-to-end console + WCAG 2.2 AA self-test and exit")
	asJSON := flag.Bool("json", false, "Emit JSON report in --self-test mode")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	workDir := *dataDir
	var cleanup func()
	if workDir == "" {
		tmp, err := os.MkdirTemp("", "rawx-console-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "rawx-console: mkdirtemp: %v\n", err)
			os.Exit(1)
		}
		workDir = tmp
		cleanup = func() { _ = os.RemoveAll(tmp) }
	}
	if cleanup != nil {
		defer cleanup()
	}

	wb, err := console.Open(ctx, console.Options{DataDir: workDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "rawx-console: open workbench: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = wb.Shutdown(shutCtx)
	}()

	if *selfTest {
		snap := wb.Snapshot(ctx)
		rendered := console.RenderConsolePageHTML(snap)
		a11y := live.AuditComponentHTML("rawx-console", "RawXOperatorConsole", rendered)
		report := map[string]any{
			"ok":                  len(a11y.Violations) == 0,
			"profiles_count":      len(snap.Profiles),
			"forge_active":        snap.ForgeEnv.ActiveReleaseID,
			"cloud_tenants_count": len(snap.CloudTenants),
			"a11y_violations":     len(a11y.Violations),
			"host_os":             snap.HostCapabilities.GOOS + "/" + snap.HostCapabilities.GOARCH,
		}
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(report)
		} else {
			fmt.Printf("rawx-console self-test OK: profiles=%d forge=%s tenants=%d a11y_violations=%d\n",
				len(snap.Profiles), snap.ForgeEnv.ActiveReleaseID, len(snap.CloudTenants), len(a11y.Violations))
		}
		if len(a11y.Violations) > 0 {
			os.Exit(1)
		}
		return
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rawx-console: listen %s: %v\n", *addr, err)
		os.Exit(1)
	}
	srv := &http.Server{
		Handler:           wb.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Printf("RawX Operator Console listening at http://%s\n", ln.Addr().String())
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "rawx-console: serve: %v\n", err)
		os.Exit(1)
	}
}
