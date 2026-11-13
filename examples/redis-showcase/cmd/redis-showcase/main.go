package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"syscall"
	"time"

	showcase "github.com/ericsonweah/rawgo/examples/redis-showcase"
	"github.com/ericsonweah/rawgo/primitives/redis"
)

func main() {
	addrFlag := flag.String("http", "127.0.0.1:8094", "HTTP listen address")
	redisURL := flag.String("redis-url", os.Getenv("REDIS_URL"), "Optional redis:// or rediss:// URL (starts embedded MiniServer when empty)")
	demoMode := flag.Bool("demo", false, "Run a self-contained end-to-end checkout, Streams, Pub/Sub, lock, and metrics demonstration and exit")
	flag.Parse()

	var mini *redis.MiniServer
	var rdb *redis.Client
	if *redisURL != "" {
		var err error
		rdb, err = redis.NewClientFromURL(*redisURL)
		if err != nil {
			log.Fatalf("invalid --redis-url: %v", err)
		}
	} else {
		var err error
		mini, err = redis.NewMiniServer(redis.MiniServerOptions{})
		if err != nil {
			log.Fatalf("failed to start embedded Redis MiniServer: %v", err)
		}
		defer mini.Close()
		rdb = redis.NewClient(redis.Options{
			Addr:         mini.Addr(),
			Protocol:     3,
			MaxConns:     16,
			MinIdleConns: 4,
			ClientName:   "redis-showcase",
		})
	}

	svc, err := showcase.NewService(showcase.ServiceConfig{
		Redis:           rdb,
		RateLimitPerSec: 100,
	})
	if err != nil {
		log.Fatalf("NewService: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := svc.Start(ctx); err != nil {
		cancel()
		log.Fatalf("Start: %v", err)
	}
	cancel()

	_ = svc.SeedProduct(context.Background(), showcase.Product{
		SKU:        "gpu-h200",
		Name:       "RawGo Compute Accelerator",
		PriceCents: 299900,
		Stock:      5,
	})

	if *demoMode {
		runSelfContainedDemo(svc)
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = svc.Shutdown(shutCtx)
		shutCancel()
		return
	}

	httpSrv := &http.Server{
		Addr:              *addrFlag,
		Handler:           svc.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = httpSrv.Shutdown(shutCtx)
		_ = svc.Shutdown(shutCtx)
	}()

	log.Printf("rawgo-redis standalone showcase listening on http://%s (redis=%s)", *addrFlag, rdb.Options().RedactedURL())
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("ListenAndServe: %v", err)
	}
}

func runSelfContainedDemo(svc *showcase.Service) {
	ts := httptest.NewServer(svc.Handler())
	defer ts.Close()

	body, _ := json.Marshal(showcase.CheckoutRequest{
		SKU:      "gpu-h200",
		Quantity: 2,
		BuyerID:  "usr_ada",
	})
	resp, err := http.Post(ts.URL+"/checkout", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Fatalf("demo checkout failed: %v", err)
	}
	var co showcase.CheckoutResponse
	_ = json.NewDecoder(resp.Body).Decode(&co)
	_ = resp.Body.Close()

	// Wait briefly for asynchronous Redis Streams worker to fulfill receipt
	var receipt map[string]string
	for i := 0; i < 40; i++ {
		rResp, err := http.Get(ts.URL + "/orders/" + co.OrderID)
		if err == nil && rResp.StatusCode == http.StatusOK {
			_ = json.NewDecoder(rResp.Body).Decode(&receipt)
			_ = rResp.Body.Close()
			break
		}
		if rResp != nil {
			_ = rResp.Body.Close()
		}
		time.Sleep(25 * time.Millisecond)
	}

	mResp, _ := http.Get(ts.URL + "/metrics/redis")
	mRaw, _ := io.ReadAll(mResp.Body)
	_ = mResp.Body.Close()

	summary := map[string]any{
		"checkout": co,
		"receipt":  receipt,
		"metrics":  json.RawMessage(mRaw),
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
	fmt.Println("Demo completed cleanly using stdlib net/http + rawgo-redis.")
}
