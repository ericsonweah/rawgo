package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	pwashowcase "github.com/ericsonweah/rawgo/examples/pwa-showcase"
	"github.com/ericsonweah/rawgo/primitives/pwa"
)

func main() {
	addr := flag.String("addr", ":8092", "HTTP listen address")
	flag.Parse()

	app, err := pwashowcase.NewApp(pwa.VAPIDKeys{}, false)
	if err != nil {
		log.Fatalf("pwa-showcase init failed: %v", err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		fmt.Printf("RawGo PWA Showcase listening on http://localhost%s\n", *addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen failed: %v", err)
		}
	}()

	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	_ = app.Shutdown(shutCtx)
}
