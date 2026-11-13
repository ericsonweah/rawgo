package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	cacheshowcase "github.com/ericsonweah/rawgo/examples/cache-showcase"
	"github.com/ericsonweah/rawgo/primitives/cache"
)

func main() {
	demo := flag.Bool("demo", false, "Run self-contained standalone demonstration and exit")
	addr := flag.String("addr", "127.0.0.1:8094", "HTTP listen address")
	flag.Parse()

	encKey := []byte("0123456789abcdef0123456789abcdef")
	defer cache.ZeroizeBytes(encKey)

	if *demo {
		tmpDir, err := os.MkdirTemp("", "rawgo-cache-showcase-*")
		if err != nil {
			log.Fatal(err)
		}
		defer os.RemoveAll(tmpDir)

		svc, err := cacheshowcase.NewService(filepath.Join(tmpDir, "catalog.rcdb"), encKey)
		if err != nil {
			log.Fatal(err)
		}
		defer svc.Close()

		h := svc.Handler()
		for i := 0; i < 4; i++ {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/catalog", nil))
		}
		for i := 0; i < 3; i++ {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/products/p-100", nil))
		}
		out, _ := json.MarshalIndent(map[string]any{
			"mode":        "standalone-cache-showcase",
			"origin_hits": svc.OriginHits(),
			"stats":       svc.Cache.Stats(),
			"health":      svc.Cache.CheckHealth(context.Background()),
		}, "", "  ")
		fmt.Println(string(out))
		return
	}

	svc, err := cacheshowcase.NewService("./.cache-showcase/catalog.rcdb", encKey)
	if err != nil {
		log.Fatal(err)
	}
	defer svc.Close()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           svc.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("rawgo-cache standalone showcase listening on http://%s", *addr)
	log.Fatal(srv.ListenAndServe())
}
