package main

import (
	"context"
	"fmt"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"io"
	"net/http/httptest"
	"os"
	"time"
)

func main() {
	dir, err := os.MkdirTemp("", "rawgo-audit-inspector-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	cfg := config.New()
	cfg.Set("APP_SECRET", "audit-disposable-inspector-secret")
	cfg.Set("DATA_DIR", dir)
	app, err := mvc.New(mvc.Options{Config: cfg, LogWriter: io.Discard})
	if err != nil {
		panic(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	}()
	for _, path := range []string{"/_rawgo/inspector", "/api/inspector/snapshot"} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		fmt.Printf("anonymous GET %s: HTTP %d, %d response bytes\n", path, rec.Code, rec.Body.Len())
	}
}
