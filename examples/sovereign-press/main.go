package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
)

func main() {
	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}

	switch cmd {
	case "serve":
		os.Exit(runServe(args))
	case "stats":
		os.Exit(runStats(args))
	case "export-static":
		os.Exit(runExportStatic(args))
	case "selfcheck":
		os.Exit(runSelfCheck())
	default:
		fmt.Fprintf(os.Stderr, "sovereign-press: unknown command %q (expected serve, stats, export-static, or selfcheck)\n", cmd)
		os.Exit(2)
	}
}

func runServe(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", envOr("ADDR", "127.0.0.1:8096"), "HTTP listen address")
	dataDir := fs.String("data-dir", envOr("PRESS_DATA_DIR", "./tmp/sovereign-press-data"), "SQLite and media data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	siteURL := "http://" + *addr
	sp, err := NewSovereignPressApp(PressOptions{
		DataDir: *dataDir,
		SiteURL: siteURL,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "sovereign-press init error: %v\n", err)
		return 1
	}

	ctx := context.Background()
	if err := sp.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "sovereign-press start error: %v\n", err)
		return 1
	}
	defer func() { _ = sp.Shutdown(ctx) }()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           sp.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("Sovereign Press (%s) listening on %s\n", rawadmin.Version, siteURL)
		fmt.Printf("  Storefront (EN): %s/\n", siteURL)
		fmt.Printf("  Storefront (ES): %s/?lang=es\n", siteURL)
		fmt.Printf("  Sign In / Demo : %s/login\n", siteURL)
		fmt.Printf("  Editorial Admin: %s/admin\n", siteURL)
		if lErr := srv.ListenAndServe(); lErr != nil && lErr != http.ErrServerClosed {
			errCh <- lErr
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		fmt.Printf("\nReceived %s, shutting down Sovereign Press...\n", sig)
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return 0
	case lErr := <-errCh:
		if lErr != nil {
			fmt.Fprintf(os.Stderr, "server error: %v\n", lErr)
			return 1
		}
		return 0
	}
}

func runStats(args []string) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	dataDir := fs.String("data-dir", envOr("PRESS_DATA_DIR", "./tmp/sovereign-press-data"), "Data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	sp, err := NewSovereignPressApp(PressOptions{DataDir: *dataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats error: %v\n", err)
		return 1
	}
	defer func() { _ = sp.Shutdown(context.Background()) }()

	posts := sp.AdminPack.Panel.ListContent(pressTenantID, "post", string(rawadmin.StatusPublished), "")
	subs := sp.AdminPack.Panel.ListFormSubmissions(pressTenantID, "newsletter", "")
	analytics := sp.AdminPack.Panel.AnalyticsReport(pressTenantID)
	out := map[string]any{
		"admin_version":          rawadmin.Version,
		"published_posts":        len(posts),
		"locales":                len(sp.AdminPack.Panel.Locales()),
		"newsletter_subscribers": len(subs),
		"total_views":            analytics.TotalViews,
		"read_completions":       analytics.TotalReadCompletions,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func runExportStatic(args []string) int {
	fs := flag.NewFlagSet("export-static", flag.ContinueOnError)
	dataDir := fs.String("data-dir", envOr("PRESS_DATA_DIR", "./tmp/sovereign-press-data"), "Data directory")
	outDir := fs.String("out", "./dist-press", "Output directory for static HTML + localized pages + feeds")
	siteURL := fs.String("site-url", "https://press.rawgo.example", "Canonical site URL")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	sp, err := NewSovereignPressApp(PressOptions{DataDir: *dataDir, SiteURL: *siteURL})
	if err != nil {
		fmt.Fprintf(os.Stderr, "export-static error: %v\n", err)
		return 1
	}
	ctx := context.Background()
	defer func() { _ = sp.Shutdown(ctx) }()

	sys := &rawadmin.Principal{ID: "cli-exporter", TenantID: pressTenantID, IsSuperAdmin: true}
	man, err := sp.AdminPack.Panel.ExportStaticSite(ctx, sys, rawadmin.StaticExportOptions{
		SiteURL:   *siteURL,
		TenantID:  pressTenantID,
		OutputDir: filepath.Clean(*outDir),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "export-static failed: %v\n", err)
		return 1
	}
	fmt.Printf("Exported %d published entries (%d files) to %s\n", man.PublishedCount, len(man.Files), *outDir)
	return 0
}

func runSelfCheck() int {
	tmpDir, err := os.MkdirTemp("", "sovereign-press-selfcheck-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfcheck tempdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	sp, err := NewSovereignPressApp(PressOptions{DataDir: tmpDir, SiteURL: "https://press.rawgo.local"})
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfcheck init failed: %v\n", err)
		return 1
	}
	ctx := context.Background()
	if err := sp.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "selfcheck start failed: %v\n", err)
		return 1
	}
	defer func() { _ = sp.Shutdown(ctx) }()

	h := sp.Handler()
	for _, path := range []string{"/", "/?lang=es", "/posts/zero-dependency-publishing-2026", "/feed.xml", "/sitemap.xml", "/login"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			fmt.Fprintf(os.Stderr, "selfcheck GET %s returned %d\n", path, rec.Code)
			return 1
		}
	}

	res, err := sp.Core.ExecuteOperation(ctx, "press.newsletter.broadcast", map[string]any{
		"post_id": "post_sovereign_web",
		"locale":  "es",
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfcheck newsletter broadcast failed: %v\n", err)
		return 1
	}

	// Wait briefly for asynchronous queue worker delivery
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(sp.Outbox.SentMessages()) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if len(sp.Outbox.SentMessages()) == 0 {
		fmt.Fprintln(os.Stderr, "selfcheck expected queued newsletter email in Outbox")
		return 1
	}

	fmt.Printf("sovereign-press selfcheck PASSED: primitives/admin %s + Core MVC + Multilingual Storefront + Moderated Comments + Queued Markdown Newsletter (%v, %d emails delivered)\n",
		rawadmin.Version, res, len(sp.Outbox.SentMessages()))
	return 0
}

func envOr(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}
