package cacheshowcase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	cacheshowcase "github.com/ericsonweah/rawgo/examples/cache-showcase"
	"github.com/ericsonweah/rawgo/primitives/cache"
)

func TestStandaloneCacheShowcaseEndToEnd(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "catalog.rcdb")
	encKey := []byte("standalone-showcase-32byte-key!!")
	defer cache.ZeroizeBytes(encKey)

	svc, err := cacheshowcase.NewService(dbPath, encKey)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	h := svc.Handler()

	// 1. Catalog HTTP ETag caching + 304 Not Modified + Auth BYPASS
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/catalog", nil))
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("rec1 status=%d cache=%q", rec1.Code, rec1.Header().Get("X-RawGo-Cache"))
	}
	etag := rec1.Header().Get("ETag")

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/catalog", nil))
	if rec2.Header().Get("X-RawGo-Cache") != "HIT" || svc.OriginHits() != 1 {
		t.Fatalf("expected HIT with 1 origin hit, got %q hits=%d", rec2.Header().Get("X-RawGo-Cache"), svc.OriginHits())
	}

	req304 := httptest.NewRequest(http.MethodGet, "/api/catalog", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}

	reqAuth := httptest.NewRequest(http.MethodGet, "/api/catalog", nil)
	reqAuth.Header.Set("Authorization", "Bearer tok")
	recAuth := httptest.NewRecorder()
	h.ServeHTTP(recAuth, reqAuth)
	if recAuth.Header().Get("X-RawGo-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS on Authorization header, got %q", recAuth.Header().Get("X-RawGo-Cache"))
	}

	// 2. Typed RememberSWR + Negative caching on missing product
	recProd := httptest.NewRecorder()
	h.ServeHTTP(recProd, httptest.NewRequest(http.MethodGet, "/api/products/p-100", nil))
	var prod cacheshowcase.Product
	_ = json.NewDecoder(recProd.Body).Decode(&prod)
	if prod.PriceCents != 29900 {
		t.Fatalf("product price = %d, want 29900", prod.PriceCents)
	}

	// Missing product triggers negative caching: 2 requests -> only 1 origin hit
	beforeMiss := svc.OriginHits()
	for i := 0; i < 2; i++ {
		rec404 := httptest.NewRecorder()
		h.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/api/products/does-not-exist", nil))
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", rec404.Code)
		}
	}
	if delta := svc.OriginHits() - beforeMiss; delta != 1 {
		t.Fatalf("negative caching expected 1 origin hit across 2 misses, got %d", delta)
	}

	// 3. Tag invalidation on price update evicts both /api/products/p-100 and /api/catalog
	updReq := httptest.NewRequest(http.MethodPost, "/api/products/p-100/price", bytes.NewBufferString(`{"price_cents":24900}`))
	recUpd := httptest.NewRecorder()
	h.ServeHTTP(recUpd, updReq)
	if recUpd.Code != http.StatusNoContent {
		t.Fatalf("price update status = %d", recUpd.Code)
	}
	recAfter := httptest.NewRecorder()
	h.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, "/api/products/p-100", nil))
	_ = json.NewDecoder(recAfter.Body).Decode(&prod)
	if prod.PriceCents != 24900 {
		t.Fatalf("updated product price = %d, want 24900", prod.PriceCents)
	}

	// 4. Tenant namespace isolation
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/tenants/acme/quota/consume", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/tenants/acme/quota/consume", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/tenants/globex/quota/consume", nil))
	_, _ = svc.Cache.Namespace("tenant:acme").Flush(context.Background())

	recGlobex := httptest.NewRecorder()
	h.ServeHTTP(recGlobex, httptest.NewRequest(http.MethodPost, "/api/tenants/globex/quota/consume", nil))
	if !bytes.Contains(recGlobex.Body.Bytes(), []byte(`"used":2`)) {
		t.Fatalf("expected globex quota to remain intact (used=2), got %s", recGlobex.Body.String())
	}

	// 5. Encrypted FileBackend persistence across restart
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rawDisk, _ := os.ReadFile(dbPath)
	if bytes.Contains(rawDisk, []byte("RawGo Edge Gateway")) {
		t.Fatal("disk store leaked plaintext product name despite AES-256-GCM encryption!")
	}

	svc2, err := cacheshowcase.NewService(dbPath, encKey)
	if err != nil {
		t.Fatalf("reopen NewService: %v", err)
	}
	defer svc2.Close()

	// Fresh L1 cache promotes encrypted p-100 directly from FileBackend with 0 origin hits!
	recPromoted := httptest.NewRecorder()
	svc2.Handler().ServeHTTP(recPromoted, httptest.NewRequest(http.MethodGet, "/api/products/p-100", nil))
	if svc2.OriginHits() != 0 || svc2.Cache.Stats().L2Promotions < 1 {
		t.Fatalf("expected L2 disk promotion with 0 origin hits, got origin=%d stats=%+v", svc2.OriginHits(), svc2.Cache.Stats())
	}
}
