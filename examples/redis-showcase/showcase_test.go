package showcase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	showcase "github.com/ericsonweah/rawgo/examples/redis-showcase"
	"github.com/ericsonweah/rawgo/primitives/redis"
)

func TestStandaloneShowcaseZeroOversellStreamsRateLimitAndLocks(t *testing.T) {
	mini, err := redis.NewMiniServer(redis.MiniServerOptions{})
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer mini.Close()

	rdb := redis.NewClient(redis.Options{
		Addr:         mini.Addr(),
		Protocol:     3,
		MaxConns:     24,
		MinIdleConns: 6,
	})

	svc, err := showcase.NewService(showcase.ServiceConfig{
		Redis:           rdb,
		RateLimitPerSec: 100,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutCancel()
		_ = svc.Shutdown(shutCtx)
	}()

	// Seed 10 units of stock
	if err := svc.SeedProduct(ctx, showcase.Product{
		SKU:        "limited-edition",
		Name:       "Mechanical Keyboard",
		PriceCents: 18900,
		Stock:      10,
	}); err != nil {
		t.Fatalf("SeedProduct: %v", err)
	}

	ts := httptest.NewServer(svc.Handler())
	defer ts.Close()

	// 1. Launch 25 concurrent buyers attempting to purchase 1 unit each -> EXACTLY 10 must succeed!
	const buyers = 25
	var succeeded atomic.Int32
	var soldOut atomic.Int32
	var orderIDs sync.Map

	var wg sync.WaitGroup
	for i := 0; i < buyers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload, _ := json.Marshal(showcase.CheckoutRequest{
				SKU:      "limited-edition",
				Quantity: 1,
				BuyerID:  fmt.Sprintf("buyer-%d", i),
			})
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/checkout", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Client-ID", fmt.Sprintf("ip-%d", i))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("POST /checkout: %v", err)
				return
			}
			defer resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusCreated:
				var co showcase.CheckoutResponse
				_ = json.NewDecoder(resp.Body).Decode(&co)
				orderIDs.Store(co.OrderID, true)
				succeeded.Add(1)
			case http.StatusConflict:
				soldOut.Add(1)
			default:
				t.Errorf("unexpected status %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()

	if succeeded.Load() != 10 || soldOut.Load() != 15 {
		t.Fatalf("expected exact 10 sales and 15 out-of-stock responses, got succeeded=%d soldOut=%d", succeeded.Load(), soldOut.Load())
	}

	// 2. Verify cache-aside GET /products/limited-edition reflects 0 remaining stock
	pResp, err := http.Get(ts.URL + "/products/limited-edition")
	if err != nil || pResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /products/limited-edition failed: %v", err)
	}
	var prod showcase.Product
	_ = json.NewDecoder(pResp.Body).Decode(&prod)
	_ = pResp.Body.Close()
	if prod.Stock != 0 {
		t.Fatalf("expected remaining stock 0, got %d", prod.Stock)
	}

	// 3. Verify StreamWorker fulfilled all 10 orders asynchronously via Consumer Group + XACK
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		allReady := true
		orderIDs.Range(func(k, _ any) bool {
			id := k.(string)
			r, err := http.Get(ts.URL + "/orders/" + id)
			if err != nil || r.StatusCode != http.StatusOK {
				allReady = false
				if r != nil {
					_ = r.Body.Close()
				}
				return false
			}
			_ = r.Body.Close()
			return true
		})
		if allReady {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	recResp, err := http.Post(ts.URL+"/admin/reconcile", "application/json", nil)
	if err != nil || recResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /admin/reconcile failed: %v", err)
	}
	var recBody map[string]any
	_ = json.NewDecoder(recResp.Body).Decode(&recBody)
	_ = recResp.Body.Close()
	if int(recBody["receipts_count"].(float64)) != 10 {
		t.Fatalf("expected 10 reconciled receipts, got %v", recBody)
	}

	// 4. Verify sliding-window rate limiter enforces per-client threshold
	tightSvc, _ := showcase.NewService(showcase.ServiceConfig{
		Redis:           redis.NewClient(redis.Options{Addr: mini.Addr(), Protocol: 3}),
		RateLimitPerSec: 2,
	})
	_ = tightSvc.Start(ctx)
	defer func() { _ = tightSvc.Shutdown(ctx) }()
	tightTS := httptest.NewServer(tightSvc.Handler())
	defer tightTS.Close()

	saw429 := false
	for i := 0; i < 4; i++ {
		req, _ := http.NewRequest(http.MethodGet, tightTS.URL+"/products/limited-edition", nil)
		req.Header.Set("X-Client-ID", "burst-caller")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("tight request: %v", err)
		}
		if r.StatusCode == http.StatusTooManyRequests {
			saw429 = true
		}
		_ = r.Body.Close()
	}
	if !saw429 {
		t.Fatalf("expected 429 Too Many Requests from Redis sliding-window middleware")
	}
}
