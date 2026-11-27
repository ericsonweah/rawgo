package assets

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func FuzzValidateHTTPRequestPath(f *testing.F) {
	seeds := []struct {
		rawPath     string
		escapedPath string
		prefix      string
	}{
		{"/assets/js/app.js", "/assets/js/app.js", "/assets"},
		{"/assets/../secret.txt", "/assets/../secret.txt", "/assets"},
		{"/assets/%2e%2e/secret.txt", "/assets/%2e%2e/secret.txt", "/assets"},
		{"/assets/js%2fapp.js", "/assets/js%2fapp.js", "/assets"},
		{"/assets/js\\app.js", "/assets/js\\app.js", "/assets"},
		{"/assets/app.js\x00.png", "/assets/app.js%00.png", "/assets"},
		{"/sub/assets/css/main.css", "/sub/assets/css/main.css", "/sub/assets"},
	}
	for _, s := range seeds {
		f.Add(s.rawPath, s.escapedPath, s.prefix)
	}

	f.Fuzz(func(t *testing.T, rawPath, escapedPath, prefix string) {
		rel, err := ValidateHTTPRequestPath(rawPath, escapedPath, prefix, false)
		if err == nil && rel != "." {
			if strings.Contains(rel, "..") || strings.Contains(rel, "\\") || strings.IndexByte(rel, 0) >= 0 {
				t.Fatalf("unsafe path passed validation: %q (from raw=%q esc=%q)", rel, rawPath, escapedPath)
			}
			if strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
				t.Fatalf("non-canonical path passed validation: %q", rel)
			}
		}
	})
}

func FuzzHTTPHeadersAndRangeNegotiation(f *testing.F) {
	f.Add("gzip, deflate;q=0.8, br;q=1.0, *;q=0", "bytes=0-49, 60-99", `"sha256-abcdef"`, `W/"sha256-abcdef"`)
	f.Add("identity;q=0", "bytes=-500", `*`, `"mismatch"`)
	f.Add("*;q=0.5", "bytes=999999-", `W/"weak"`, `W/"weak"`)

	avail := map[string]bool{"identity": true, "gzip": true, "deflate": true}
	modTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	f.Fuzz(func(t *testing.T, acceptEnc, rangeHdr, ifMatch, ifNoneMatch string) {
		coding, ok := NegotiateEncoding(acceptEnc, avail)
		if ok && !avail[coding] {
			t.Fatalf("NegotiateEncoding returned unavailable coding %q", coding)
		}

		const totalSize int64 = 1024
		ranges, outcome := parseByteRanges(rangeHdr, totalSize, 8)
		if outcome == rangeSatisfiable {
			if len(ranges) == 0 || len(ranges) > 8 {
				t.Fatalf("invalid range slice count %d", len(ranges))
			}
			var sum int64
			for _, r := range ranges {
				if r.start < 0 || r.length <= 0 || r.start+r.length > totalSize {
					t.Fatalf("out-of-bounds range %+v for size %d", r, totalSize)
				}
				sum += r.length
			}
			if sum > totalSize {
				t.Fatalf("range amplification sum %d > %d", sum, totalSize)
			}
		}

		req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		_, _ = EvaluateConditional(rec, req, `"sha256-abcdef"`, modTime)
	})
}

func FuzzJSAndCSSReferenceScanners(f *testing.F) {
	f.Add([]byte(`import { x } from "./mod.js?v=1#top"; export * from './other.js'; const s = "import './fake.js'";`))
	f.Add([]byte(`@import "./base.css"; .icon { background: url(../img/icon.svg?x=1#id); /* url(./ignored.png) */ }`))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64*1024 {
			return
		}
		jsScanned, _ := scanJSReferences("js/fuzz.js", data, DynamicImportLeaveIntact)
		_ = applySpanReplacements(data, jsScanned.replacements, func(rep spanReplacement) (string, bool) {
			return "./rewritten.1234567890abcdef.js", true
		})

		cssScanned, _ := scanCSSReferences("css/fuzz.css", data)
		_ = applySpanReplacements(data, cssScanned.replacements, func(rep spanReplacement) (string, bool) {
			return "./rewritten.1234567890abcdef.css", true
		})
	})
}

func FuzzParseManifest(f *testing.F) {
	f.Add([]byte(`{"schema_version":"rawgo-assets.v1","release_id":"rel-123","url_prefix":"/assets","assets":{}}`))
	f.Add([]byte(`{"schema_version":"invalid"}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseManifest(data)
	})
}

func setupBenchmarkServer(b *testing.B) (*Server, *Manifest, string) {
	b.Helper()
	srcDir := b.TempDir()
	outDir := filepath.Join(b.TempDir(), "dist")

	if err := os.MkdirAll(filepath.Join(srcDir, "js"), 0o755); err != nil {
		b.Fatal(err)
	}
	smallJS := bytes.Repeat([]byte("export const x = '0123456789abcdef';\n"), 60) // ~2.2 KiB
	largeBin := bytes.Repeat([]byte("LARGE_ASSET_STREAM_CHUNK_01234567"), 8192)   // 256 KiB
	if err := os.WriteFile(filepath.Join(srcDir, "js", "small.js"), smallJS, 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "js", "large.bin"), largeBin, 0o644); err != nil {
		b.Fatal(err)
	}

	prep, err := Prepare(context.Background(), PrepareConfig{
		SourceDir:  srcDir,
		OutputDir:  outDir,
		URLPrefix:  "/assets",
		EnableGzip: true,
	})
	if err != nil {
		b.Fatal(err)
	}

	distSrc, err := NewDirSource(outDir)
	if err != nil {
		b.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{
		URLPrefix:           "/assets",
		Mode:                ModeProduction,
		Sources:             []*Source{distSrc},
		Manifest:            prep.Manifest,
		RequireManifest:     true,
		EnablePrecompressed: true,
	})
	if err != nil {
		b.Fatal(err)
	}
	return srv, prep.Manifest, outDir
}

func BenchmarkServeDiskSmallWarm(b *testing.B) {
	srv, m, _ := setupBenchmarkServer(b)
	defer srv.Close()
	smallAsset, _ := m.LookupLogical("js/small.js")
	targetURL := "/assets/" + smallAsset.FingerprintedPath

	b.ReportAllocs()
	b.SetBytes(smallAsset.Size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkServeDiskLargeStreaming(b *testing.B) {
	srv, m, _ := setupBenchmarkServer(b)
	defer srv.Close()
	largeAsset, _ := m.LookupLogical("js/large.bin")
	targetURL := "/assets/" + largeAsset.FingerprintedPath

	b.ReportAllocs()
	b.SetBytes(largeAsset.Size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkServeEmbeddedWarm(b *testing.B) {
	payload := bytes.Repeat([]byte("export const embedded = true;\n"), 64)
	memFS := fstest.MapFS{
		"js/embed.js": &fstest.MapFile{Data: payload},
	}
	src, _ := NewFSSource(memFS)
	prep, err := Prepare(context.Background(), PrepareConfig{
		Source:    src,
		URLPrefix: "/assets",
	})
	if err != nil {
		b.Fatal(err)
	}
	asset, _ := prep.Manifest.LookupLogical("js/embed.js")
	memFS[asset.FingerprintedPath] = &fstest.MapFile{Data: prep.Files[asset.FingerprintedPath].Content}

	srv, err := NewServer(ServerConfig{
		URLPrefix:       "/assets",
		Mode:            ModeProduction,
		Sources:         []*Source{src},
		Manifest:        prep.Manifest,
		RequireManifest: true,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()
	targetURL := "/assets/" + asset.FingerprintedPath

	b.ReportAllocs()
	b.SetBytes(asset.Size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkServeConditional304(b *testing.B) {
	srv, m, _ := setupBenchmarkServer(b)
	defer srv.Close()
	smallAsset, _ := m.LookupLogical("js/small.js")
	targetURL := "/assets/" + smallAsset.FingerprintedPath

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		req.Header.Set("If-None-Match", smallAsset.ETag)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkServeRange206(b *testing.B) {
	srv, m, _ := setupBenchmarkServer(b)
	defer srv.Close()
	largeAsset, _ := m.LookupLogical("js/large.bin")
	targetURL := "/assets/" + largeAsset.FingerprintedPath

	b.ReportAllocs()
	b.SetBytes(1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		req.Header.Set("Range", "bytes=0-1023")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusPartialContent {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkServePrecompressedGzip(b *testing.B) {
	srv, m, _ := setupBenchmarkServer(b)
	defer srv.Close()
	smallAsset, _ := m.LookupLogical("js/small.js")
	gzMeta := smallAsset.Encodings["gzip"]
	targetURL := "/assets/" + smallAsset.FingerprintedPath

	b.ReportAllocs()
	b.SetBytes(gzMeta.Size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkStdlibHTTPFileServerBaseline(b *testing.B) {
	_, m, outDir := setupBenchmarkServer(b)
	smallAsset, _ := m.LookupLogical("js/small.js")
	stdHandler := http.StripPrefix("/assets/", http.FileServer(http.Dir(outDir)))
	targetURL := "/assets/" + smallAsset.FingerprintedPath

	b.ReportAllocs()
	b.SetBytes(smallAsset.Size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, targetURL, nil)
		rec := httptest.NewRecorder()
		stdHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status %d", rec.Code)
		}
	}
}

func BenchmarkPreparePipeline(b *testing.B) {
	fsys := fstest.MapFS{
		"css/tokens.css": &fstest.MapFile{Data: []byte(`:root { --accent: #0f62fe; }`)},
		"css/app.css":    &fstest.MapFile{Data: []byte(`@import "./tokens.css"; body { color: var(--accent); }`)},
		"js/math.js":     &fstest.MapFile{Data: []byte(`export const add = (a, b) => a + b;`)},
		"js/app.js":      &fstest.MapFile{Data: bytes.Repeat([]byte(`import { add } from "./math.js"; console.log(add(1, 2));`+"\n"), 20)},
	}
	src, _ := NewFSSource(fsys)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := Prepare(context.Background(), PrepareConfig{
			Source:     src,
			URLPrefix:  "/assets",
			EnableGzip: true,
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
