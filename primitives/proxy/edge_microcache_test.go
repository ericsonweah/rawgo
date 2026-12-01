package proxy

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
)

func TestEdgeMicrocacheHitETagSWRStaleIfErrorAndPurge(t *testing.T) {
	mc := NewEdgeMicrocache()
	if err := mc.SetHostPolicy(EdgeCachePolicy{
		Enabled:                 true,
		FreshTTLSec:             1,
		StaleWhileRevalidateSec: 1,
		StaleIfErrorSec:         10,
		PathPrefixes:            []string{"/catalog"},
	}, "shop.acme.test"); err != nil {
		t.Fatalf("SetHostPolicy: %v", err)
	}

	var originCalls atomic.Int32
	var failOrigin atomic.Bool
	handler := mc.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := originCalls.Add(1)
		if failOrigin.Load() {
			http.Error(w, "upstream overloaded", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"version":%d}`, n)
	}))

	doGet := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://shop.acme.test"+path, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. First request -> MISS (origin call #1)
	r1 := doGet("/catalog/items", nil)
	if r1.Code != http.StatusOK || r1.Header().Get("X-RawGo-Cache") != "MISS" || r1.Body.String() != `{"version":1}` {
		t.Fatalf("expected MISS version 1, got code=%d hdr=%q body=%s", r1.Code, r1.Header().Get("X-RawGo-Cache"), r1.Body.String())
	}
	etag := r1.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected generated ETag")
	}

	// 2. Second request within FreshTTL -> HIT (zero origin calls!)
	r2 := doGet("/catalog/items", nil)
	if r2.Code != http.StatusOK || r2.Header().Get("X-RawGo-Cache") != "HIT" || originCalls.Load() != 1 {
		t.Fatalf("expected HIT without origin call, got hdr=%q calls=%d", r2.Header().Get("X-RawGo-Cache"), originCalls.Load())
	}

	// 3. Conditional If-None-Match -> 304 Not Modified
	r304 := doGet("/catalog/items", map[string]string{"If-None-Match": etag})
	if r304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", r304.Code)
	}

	// 4. Authenticated Cookie/Authorization request MUST bypass shared public cache!
	rAuth := doGet("/catalog/items", map[string]string{"Authorization": "Bearer secret"})
	if rAuth.Header().Get("X-RawGo-Cache") != "BYPASS" || originCalls.Load() != 2 {
		t.Fatalf("expected BYPASS on authenticated request, got %q calls=%d", rAuth.Header().Get("X-RawGo-Cache"), originCalls.Load())
	}

	// 5. Wait past 1s FreshTTL into SWR window -> serves STALE immediately and refreshes asynchronously!
	time.Sleep(1100 * time.Millisecond)
	rStale := doGet("/catalog/items", nil)
	if rStale.Header().Get("X-RawGo-Cache") != "STALE" || rStale.Body.String() != `{"version":1}` {
		t.Fatalf("expected STALE v1 response during SWR window, got hdr=%q body=%s", rStale.Header().Get("X-RawGo-Cache"), rStale.Body.String())
	}
	mc.WaitBackgroundRevalidations()

	rRefreshed := doGet("/catalog/items", nil)
	if rRefreshed.Header().Get("X-RawGo-Cache") != "HIT" || rRefreshed.Body.String() != `{"version":3}` {
		t.Fatalf("expected refreshed HIT v3 after SWR revalidation, got hdr=%q body=%s", rRefreshed.Header().Get("X-RawGo-Cache"), rRefreshed.Body.String())
	}

	// 6. Wait past Fresh+SWR (2.1s) and trip upstream 502 -> Stale-If-Error Origin Shield serves 200 OK!
	time.Sleep(2100 * time.Millisecond)
	failOrigin.Store(true)
	rShield := doGet("/catalog/items", nil)
	if rShield.Code != http.StatusOK || rShield.Header().Get("X-RawGo-Cache") != "STALE-IF-ERROR" || rShield.Body.String() != `{"version":3}` {
		t.Fatalf("expected 200 STALE-IF-ERROR origin shield, got code=%d hdr=%q body=%s", rShield.Code, rShield.Header().Get("X-RawGo-Cache"), rShield.Body.String())
	}

	// 7. Instant Purge clears host cache!
	failOrigin.Store(false)
	evicted := mc.Purge("shop.acme.test", "")
	if evicted != 1 {
		t.Fatalf("expected 1 evicted entry on Purge, got %d", evicted)
	}
	rAfterPurge := doGet("/catalog/items", nil)
	if rAfterPurge.Header().Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("expected MISS immediately after Purge, got %q", rAfterPurge.Header().Get("X-RawGo-Cache"))
	}
}

func TestEdgeMicrocacheSingleflightStampedeCoalescingAndCLI(t *testing.T) {
	mc := NewEdgeMicrocache()
	if err := mc.SetHostPolicy(EdgeCachePolicy{
		Enabled:      true,
		FreshTTLSec:  30,
		PathPrefixes: []string{"/"},
	}, "stampede.acme.test"); err != nil {
		t.Fatal(err)
	}

	var originHits atomic.Int32
	gate := make(chan struct{})
	handler := mc.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/private" {
			originHits.Add(1)
			w.Header().Set("Set-Cookie", fmt.Sprintf("sid=%d", originHits.Load()))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("user-specific"))
			return
		}
		originHits.Add(1)
		<-gate
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"coalesced":true}`))
	}))

	// 1. Launch 48 concurrent cold-cache requests: strictly 1 origin call must execute!
	const callers = 48
	var wg sync.WaitGroup
	wg.Add(callers)
	startBarrier := make(chan struct{})
	statuses := make([]int, callers)
	for i := range callers {
		go func(idx int) {
			defer wg.Done()
			<-startBarrier
			req := httptest.NewRequest(http.MethodGet, "http://stampede.acme.test/feed", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			statuses[idx] = rec.Code
		}(i)
	}
	close(startBarrier)
	deadline := time.Now().Add(time.Second)
	for originHits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(15 * time.Millisecond) // Let all followers join the in-flight leader
	close(gate)
	wg.Wait()

	if got := originHits.Load(); got != 1 {
		t.Fatalf("expected singleflight stampede protection to invoke origin strictly 1 time across %d callers, got %d", callers, got)
	}
	for i, code := range statuses {
		if code != http.StatusOK {
			t.Fatalf("caller %d got status %d", i, code)
		}
	}
	m := mc.Metrics("stampede.acme.test")
	if m.MissesTotal != 1 || m.CoalescedTotal == 0 {
		t.Fatalf("expected MissesTotal=1 and CoalescedTotal>0, got %+v", m)
	}

	// 2. Verify Set-Cookie responses are NEVER shared across coalesced followers!
	originHits.Store(0)
	rPriv1 := httptest.NewRecorder()
	handler.ServeHTTP(rPriv1, httptest.NewRequest(http.MethodGet, "http://stampede.acme.test/private", nil))
	rPriv2 := httptest.NewRecorder()
	handler.ServeHTTP(rPriv2, httptest.NewRequest(http.MethodGet, "http://stampede.acme.test/private", nil))
	if rPriv1.Header().Get("Set-Cookie") == rPriv2.Header().Get("Set-Cookie") || originHits.Load() != 2 {
		t.Fatalf("Set-Cookie response must never be cached or shared: c1=%q c2=%q hits=%d",
			rPriv1.Header().Get("Set-Cookie"), rPriv2.Header().Get("Set-Cookie"), originHits.Load())
	}

	// 3. Verify standalone rawgo-proxy CLI self-test --json.
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo-proxy self-test failed code=%d stderr=%s", code, errBuf.String())
	}
	var cliRep map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &cliRep); err != nil || cliRep["status"] != "ok" {
		t.Fatalf("unexpected CLI self-test output: %+v err=%v", cliRep, err)
	}
}

func BenchmarkEdgeMicrocacheHitLockFree(b *testing.B) {
	mc := NewEdgeMicrocache()
	_ = mc.SetHostPolicy(EdgeCachePolicy{
		Enabled:      true,
		FreshTTLSec:  600,
		PathPrefixes: []string{"/"},
	}, "bench.acme.test")
	handler := mc.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	// Warm cache
	warmReq := httptest.NewRequest(http.MethodGet, "http://bench.acme.test/api/items", nil)
	handler.ServeHTTP(httptest.NewRecorder(), warmReq)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "http://bench.acme.test/api/items", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}
