package cache_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
)

func TestHTTPMiddlewareRFC5861StaleIfErrorSurrogateKeysAndIfModifiedSince(t *testing.T) {
	ctx := context.Background()
	c := cache.New(1024)
	defer c.Close()

	var originDown atomic.Bool
	var originCalls atomic.Int32
	lastMod := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC).Format(http.TimeFormat)

	mw := c.HTTPMiddleware(cache.HTTPCacheOptions{
		TTL:                       40 * time.Millisecond,
		StaleIfErrorTTL:           2 * time.Second,
		RespectOriginCacheControl: true,
		ExtractSurrogateKeys:      true,
		StripSurrogateKeyHeader:   true,
	})
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		originCalls.Add(1)
		if originDown.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"bad_gateway"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Last-Modified", lastMod)
		w.Header().Set("Surrogate-Key", "org:42, project:alpha")
		w.Header().Add("Cache-Tag", "feed:home")
		w.Header().Set("Cache-Control", "public, s-maxage=1, stale-if-error=30")
		// Override with shorter test TTL via query if requested
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"healthy","seq":1}`))
	}))

	// 1. MISS -> caches response, strips Surrogate-Key & Cache-Tag from client response.
	r1 := httptest.NewRequest(http.MethodGet, "/v1/feed", nil)
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK || w1.Header().Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("step 1: code=%d cache=%q", w1.Code, w1.Header().Get("X-RawGo-Cache"))
	}
	if w1.Header().Get("Surrogate-Key") != "" || w1.Header().Get("Cache-Tag") != "" {
		t.Fatalf("expected Surrogate-Key and Cache-Tag stripped, got %v", w1.Header())
	}

	// 2. Conditional If-Modified-Since (without If-None-Match) -> 304 Not Modified HIT.
	r2 := httptest.NewRequest(http.MethodGet, "/v1/feed", nil)
	r2.Header.Set("If-Modified-Since", lastMod)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusNotModified || w2.Header().Get("X-RawGo-Cache") != "HIT" {
		t.Fatalf("step 2 If-Modified-Since: expected 304 HIT, got %d (%s)", w2.Code, w2.Header().Get("X-RawGo-Cache"))
	}

	// 3. Wait past s-maxage=1s so primary entry expires, then fail origin with 502 across 16 concurrent callers.
	time.Sleep(1100 * time.Millisecond)
	originDown.Store(true)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/v1/feed", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("X-RawGo-Cache") != "STALE-IF-ERROR" {
				t.Errorf("concurrent stale-if-error: code=%d cache=%q body=%q", rec.Code, rec.Header().Get("X-RawGo-Cache"), rec.Body.String())
			}
			if !strings.Contains(rec.Header().Get("Warning"), "111") {
				t.Errorf("expected RFC Warning 111 header, got %q", rec.Header().Get("Warning"))
			}
		}()
	}
	wg.Wait()

	// 4. Purging extracted Surrogate-Key "project:alpha" evicts the stale-if-error backup immediately,
	// so subsequent 502 surfaces as 502 BYPASS instead of stale data.
	purged, err := c.InvalidateTag(ctx, "project:alpha")
	if err != nil || purged == 0 {
		t.Fatalf("InvalidateTag(project:alpha) = %d, err=%v", purged, err)
	}
	r4 := httptest.NewRequest(http.MethodGet, "/v1/feed", nil)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, r4)
	if w4.Code != http.StatusBadGateway || w4.Header().Get("X-RawGo-Cache") != "BYPASS" {
		t.Fatalf("after Surrogate-Key purge expected 502 BYPASS, got %d (%s)", w4.Code, w4.Header().Get("X-RawGo-Cache"))
	}
}

func TestFileBackendTrimTornTailAndCLI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "torn.rcdb")

	fb, err := cache.NewFileBackend(cache.FileBackendOptions{Path: dbPath, SyncWrites: true})
	if err != nil {
		t.Fatalf("NewFileBackend: %v", err)
	}
	if err := fb.Set(ctx, "k1", "v1", time.Minute); err != nil {
		t.Fatalf("Set k1: %v", err)
	}
	if err := fb.Set(ctx, "k2", "v2", time.Minute); err != nil {
		t.Fatalf("Set k2: %v", err)
	}
	_ = fb.Close()

	// Append an incomplete 9-byte crash tail frame.
	f, err := os.OpenFile(dbPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("OpenFile append: %v", err)
	}
	_, _ = f.Write([]byte{1, 2, 3, 4, 1, 0, 0, 0, 0})
	_ = f.Close()

	rep, err := cache.InspectFileBackend(dbPath)
	if err != nil || !rep.CRC32Valid || rep.ValidRecords != 2 || rep.TornTailBytes != 9 {
		t.Fatalf("InspectFileBackend on torn tail: rep=%+v err=%v", rep, err)
	}

	// Reopening with TrimTornTail=true recovers k1 & k2 and truncates the 9-byte torn tail cleanly.
	fb2, err := cache.NewFileBackend(cache.FileBackendOptions{Path: dbPath, TrimTornTail: true})
	if err != nil {
		t.Fatalf("NewFileBackend(TrimTornTail): %v", err)
	}
	v1, ok1, _ := fb2.Get(ctx, "k1")
	v2, ok2, _ := fb2.Get(ctx, "k2")
	_ = fb2.Close()
	if !ok1 || v1 != "v1" || !ok2 || v2 != "v2" {
		t.Fatalf("recovered values = (%q,%v) (%q,%v)", v1, ok1, v2, ok2)
	}

	// Exercise RunCLI self-test, inspect-file, and bench in JSON mode.
	var out, errBuf bytes.Buffer
	if code := cache.RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test exit=%d stderr=%s", code, errBuf.String())
	}
	var stRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &stRes); err != nil || stRes["ok"] != true {
		t.Fatalf("RunCLI self-test json=%s err=%v", out.String(), err)
	}

	out.Reset()
	errBuf.Reset()
	if code := cache.RunCLI(ctx, []string{"inspect-file", "--file", dbPath, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI inspect-file exit=%d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cache.RunCLI(ctx, []string{"bench", "--ops", "4000", "--workers", "4", "--keys", "256", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI bench exit=%d stderr=%s", code, errBuf.String())
	}
}

func FuzzParseCacheControlAndSurrogateTags(f *testing.F) {
	f.Add("public, max-age=60, s-maxage=300, stale-while-revalidate=30, stale-if-error=600")
	f.Add("private, no-cache, no-store, must-revalidate")
	f.Add(`max-age="120", stale-if-error="0", unknown=xyz`)
	f.Add(`" "`)
	f.Fuzz(func(t *testing.T, raw string) {
		d := cache.ParseCacheControl(raw)
		if d.MaxAge < 0 || d.SMaxAge < 0 || d.StaleWhileRevalidate < 0 || d.StaleIfError < 0 {
			t.Fatalf("negative duration parsed from %q: %+v", raw, d)
		}
		hdr := make(http.Header)
		hdr.Add("Surrogate-Key", raw)
		tags := cache.ExtractSurrogateTags(hdr)
		seen := make(map[string]struct{}, len(tags))
		for _, tg := range tags {
			if tg == "" {
				t.Fatalf("empty tag extracted from %q", raw)
			}
			if _, dup := seen[tg]; dup {
				t.Fatalf("duplicate tag %q extracted from %q", tg, raw)
			}
			seen[tg] = struct{}{}
		}
	})
}

func BenchmarkParseCacheControl(b *testing.B) {
	hdr := "public, max-age=60, s-maxage=300, stale-while-revalidate=30, stale-if-error=600"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		d := cache.ParseCacheControl(hdr)
		if !d.HasSMaxAge {
			b.Fatal("expected s-maxage")
		}
	}
}

func BenchmarkHTTPMiddlewareHit304(b *testing.B) {
	c := cache.New(1024)
	defer c.Close()
	mw := c.HTTPMiddleware(cache.HTTPCacheOptions{
		TTL:                     5 * time.Minute,
		StaleIfErrorTTL:         10 * time.Minute,
		ExtractSurrogateKeys:    true,
		StripSurrogateKeyHeader: true,
	})
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Surrogate-Key", "item:1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":1,"status":"ok"}`))
	}))

	warmReq := httptest.NewRequest(http.MethodGet, "/v1/items/1", nil)
	warmRec := httptest.NewRecorder()
	h.ServeHTTP(warmRec, warmReq)
	etag := warmRec.Header().Get("ETag")

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/v1/items/1", nil)
		req.Header.Set("If-None-Match", etag)
		for pb.Next() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("expected 304, got %d", rec.Code)
			}
		}
	})
}
