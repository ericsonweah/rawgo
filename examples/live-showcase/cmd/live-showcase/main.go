package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	showcase "rawgo.local/examples/live-showcase"
)

func main() {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8090"
	}
	secret := os.Getenv("LIVE_SECRET")
	app, err := showcase.NewShowcaseApp([]byte(secret))
	if err != nil {
		fmt.Fprintf(os.Stderr, "live-showcase init failed: %v\n", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.Mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Engine.Shutdown(shutCtx)
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Printf("RawGo Live Showcase listening on http://%s\n", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
