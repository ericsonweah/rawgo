package proxy

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
