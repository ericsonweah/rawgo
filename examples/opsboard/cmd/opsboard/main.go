// Command opsboard runs the flagship RawGo MVC reference application or executes
// operational CLI commands (migrate, seed, stats) sharing the same business logic.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/opsboard"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	defaultDataDir := filepath.Join(os.TempDir(), "rawgo-opsboard-data")
	cfg, err := config.Load(
		config.WithDefaults(map[string]string{
			"APP_NAME":   "RawGo OpsBoard",
			"APP_ENV":    "development",
			"HTTP_ADDR":  "127.0.0.1:8080",
			"APP_SECRET": "opsboard-local-dev-secret-key-2026",
			"DATA_DIR":   defaultDataDir,
		}),
		config.WithDotEnvFile(".env", true),
		config.WithEnv("RAWGO_", true),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "opsboard configuration error: %v\n", err)
		os.Exit(1)
	}

	if len(os.Args) > 1 {
		if err := opsboard.RunCLI(ctx, cfg, os.Args[1:], os.Stdout, os.Stderr); err != nil {
			os.Exit(1)
		}
		return
	}

	app, err := opsboard.NewApp(cfg, os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "opsboard initialization error: %v\n", err)
		os.Exit(1)
	}
	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "opsboard startup error: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(shutCtx)
	}()

	if err := opsboard.SeedDefaultUsers(ctx, app); err != nil {
		fmt.Fprintf(os.Stderr, "opsboard seed error: %v\n", err)
		os.Exit(1)
	}

	addr := cfg.String("HTTP_ADDR", "127.0.0.1:8080")
	fmt.Fprintf(os.Stdout, "RawGo OpsBoard listening on http://%s\n", addr)
	if err := app.ListenAndServeGraceful(ctx, addr); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
