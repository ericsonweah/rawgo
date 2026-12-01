package assets_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/assets"
)

func TestDynamicMemorySourceHotSwapETagAndPrepare(t *testing.T) {
	mem, err := assets.NewMemorySource("virtual-theme", map[string][]byte{
		"theme.css":        []byte("@layer tokens { :root { --raw-primary: #1d4ed8; } }\n"),
		"themes/brand.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`),
	})
	if err != nil {
		t.Fatalf("NewMemorySource failed: %v", err)
	}
	caps := mem.Source().Capabilities()
	if !caps.SupportsReadDir || !caps.SupportsFileSeek {
		t.Fatalf("expected SupportsReadDir and SupportsFileSeek, got %+v", caps)
	}

	srv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:   "/assets",
		Mode:        assets.ModeDevelopment,
		Sources:     []*assets.Source{mem.Source()},
		AllowUnlistedAssets: true,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// 1. Initial GET
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("initial GET status=%d", rec1.Code)
	}
	etag1 := rec1.Header().Get("ETag")
	if etag1 == "" || !strings.Contains(rec1.Body.String(), "#1d4ed8") {
		t.Fatalf("unexpected initial response: etag=%q body=%q", etag1, rec1.Body.String())
	}

	// 2. Conditional 304 Not Modified
	req304 := httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil)
	req304.Header.Set("If-None-Match", etag1)
	rec304 := httptest.NewRecorder()
	srv.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}

	// 3. Atomic hot update with SAME byte length (ensuring synthetic mtime invalidates metadata cache)
	if err := mem.Set("theme.css", []byte("@layer tokens { :root { --raw-primary: #0f766e; } }\n")); err != nil {
		t.Fatalf("mem.Set failed: %v", err)
	}
	reqAfter := httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil)
	reqAfter.Header.Set("If-None-Match", etag1)
	recAfter := httptest.NewRecorder()
	srv.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after hot update, got %d", recAfter.Code)
	}
	etag2 := recAfter.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 || !strings.Contains(recAfter.Body.String(), "#0f766e") {
		t.Fatalf("expected updated ETag and CSS body, etag1=%q etag2=%q body=%q", etag1, etag2, recAfter.Body.String())
	}

	// 4. Concurrent reads + updates race safety + in-memory PrepareResult.MemorySource
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if worker == 0 && j%5 == 0 {
					_ = mem.Set("theme.css", []byte("@layer tokens { :root { --raw-primary: #2563eb; } }\n"))
				}
				r := httptest.NewRecorder()
				srv.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
				if r.Code != http.StatusOK {
					t.Errorf("concurrent GET status=%d", r.Code)
				}
			}
		}(i)
	}
	wg.Wait()

	prep, err := assets.Prepare(context.Background(), assets.PrepareConfig{
		Source:    mem.Source(),
		URLPrefix: "/assets",
	})
	if err != nil {
		t.Fatalf("Prepare over MemorySource failed: %v", err)
	}
	prodMem, err := prep.MemorySource("prepared-theme")
	if err != nil {
		t.Fatalf("PrepareResult.MemorySource failed: %v", err)
	}
	prodSrv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:       "/assets",
		Mode:            assets.ModeProduction,
		RequireManifest: true,
		Manifest:        prep.Manifest,
		Sources:         []*assets.Source{prodMem.Source()},
	})
	if err != nil {
		t.Fatalf("NewServer production failed: %v", err)
	}
	entry, ok := prep.Manifest.LookupLogical("theme.css")
	if !ok {
		t.Fatal("theme.css missing from manifest")
	}
	recProd := httptest.NewRecorder()
	prodSrv.ServeHTTP(recProd, httptest.NewRequest(http.MethodGet, "/assets/"+entry.FingerprintedPath, nil))
	if recProd.Code != http.StatusOK || !strings.Contains(recProd.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("prod fingerprinted GET failed: code=%d cc=%q", recProd.Code, recProd.Header().Get("Cache-Control"))
	}

	// 5. PinnedSources + AllowedUnlistedPrefixes survive ActivateSnapshot in strict production mode
	dynThemeMem, err := assets.NewMemorySource("pinned-virtual", map[string][]byte{
		"theme.css":                   []byte("@layer tokens { :root { --raw-primary: #dc2626; } }\n"),
		"_themes/editorial/logo.svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"></svg>`),
		"unlisted-secret/config.json": []byte(`{"secret":true}`),
	})
	if err != nil {
		t.Fatalf("NewMemorySource(pinned) failed: %v", err)
	}
	pinnedSrv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:               "/assets",
		Mode:                    assets.ModeProduction,
		RequireManifest:         true,
		Manifest:                prep.Manifest,
		PinnedSources:           []*assets.Source{dynThemeMem.Source()},
		Sources:                 []*assets.Source{prodMem.Source()},
		AllowedUnlistedPrefixes: []string{"theme.css", "_themes/"},
	})
	if err != nil {
		t.Fatalf("NewServer(pinned) failed: %v", err)
	}
	if err := pinnedSrv.ActivateSnapshot(prep.Manifest, prodMem.Source()); err != nil {
		t.Fatalf("ActivateSnapshot with PinnedSources failed: %v", err)
	}
	recPinnedAsset := httptest.NewRecorder()
	pinnedSrv.ServeHTTP(recPinnedAsset, httptest.NewRequest(http.MethodGet, "/assets/_themes/editorial/logo.svg", nil))
	if recPinnedAsset.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for allowed unlisted prefix _themes/* after ActivateSnapshot, got %d", recPinnedAsset.Code)
	}
	recBlockedUnlisted := httptest.NewRecorder()
	pinnedSrv.ServeHTTP(recBlockedUnlisted, httptest.NewRequest(http.MethodGet, "/assets/unlisted-secret/config.json", nil))
	if recBlockedUnlisted.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for non-allowlisted unlisted path in production, got %d", recBlockedUnlisted.Code)
	}
}

func BenchmarkDynamicSourceGetAndServe(b *testing.B) {
	mem, err := assets.NewMemorySource("bench-theme", map[string][]byte{
		"theme.css": []byte("@layer tokens { :root { --raw-primary: #1d4ed8; --raw-bg: #ffffff; } }\n"),
	})
	if err != nil {
		b.Fatal(err)
	}
	srv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:                 "/assets",
		Mode:                      assets.ModeProduction,
		AllowUnlistedAssets: true,
		Sources:                   []*assets.Source{mem.Source()},
	})
	if err != nil {
		b.Fatal(err)
	}
	// Warm metadata cache
	warm := httptest.NewRecorder()
	srv.ServeHTTP(warm, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	etag := warm.Header().Get("ETag")

	b.ResetTimer()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil)
			req.Header.Set("If-None-Match", etag)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}
