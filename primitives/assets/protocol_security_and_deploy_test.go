package assets

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestHTTPProtocolConditionalsRangesAndNegotiation(t *testing.T) {
	srcDir := t.TempDir()
	outDir := filepath.Join(t.TempDir(), "dist")

	// Create a compressible JS asset (> 256 bytes)
	jsBody := strings.Repeat("export const message = 'RawGo deterministic HTTP protocol verification';\n", 12)
	if err := os.MkdirAll(filepath.Join(srcDir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	jsPath := filepath.Join(srcDir, "js", "bundle.js")
	if err := os.WriteFile(jsPath, []byte(jsBody), 0o644); err != nil {
		t.Fatal(err)
	}

	prep, err := Prepare(context.Background(), PrepareConfig{
		SourceDir:              srcDir,
		OutputDir:              outDir,
		URLPrefix:              "/assets",
		EnableGzip:             true,
		EnableDeflate:          true,
		AlsoWriteLogicalCopies: true,
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}

	distSrc, err := NewDirSource(outDir)
	if err != nil {
		t.Fatal(err)
	}
	fixedModTime := time.Date(2026, 5, 10, 12, 30, 0, 0, time.UTC)
	bundleAsset, _ := prep.Manifest.LookupLogical("js/bundle.js")
	_ = os.Chtimes(filepath.Join(outDir, filepath.FromSlash(bundleAsset.FingerprintedPath)), fixedModTime, fixedModTime)
	_ = os.Chtimes(filepath.Join(outDir, filepath.FromSlash(bundleAsset.LogicalPath)), fixedModTime, fixedModTime)

	srv, err := NewServer(ServerConfig{
		URLPrefix:           "/assets",
		Mode:                ModeProduction,
		Sources:             []*Source{distSrc},
		Manifest:            prep.Manifest,
		RequireManifest:     true,
		AllowLogicalURLs:    true,
		EnablePrecompressed: true,
		CrossOrigin: CrossOriginPolicy{
			AllowedOrigins:      []string{"https://app.example.com"},
			FontsAndModulesOnly: true,
			ResourcePolicy:      "cross-origin",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	fpURL := "/assets/" + bundleAsset.FingerprintedPath
	logicalURL := "/assets/js/bundle.js"

	// 1. Fingerprinted URL gets immutable Cache-Control; Logical URL gets mutable Cache-Control
	reqFP := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqFP.Header.Set("Origin", "https://app.example.com")
	recFP := httptest.NewRecorder()
	srv.ServeHTTP(recFP, reqFP)
	if recFP.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on fingerprinted URL, got %d", recFP.Code)
	}
	if got := recFP.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable Cache-Control on fingerprinted URL, got %q", got)
	}
	// Verify Vary preserves both Origin and Accept-Encoding
	varyHdr := recFP.Header().Get("Vary")
	if !strings.Contains(varyHdr, "Origin") || !strings.Contains(varyHdr, "Accept-Encoding") {
		t.Fatalf("expected Vary to contain both Origin and Accept-Encoding, got %q", varyHdr)
	}

	reqLog := httptest.NewRequest(http.MethodGet, logicalURL, nil)
	recLog := httptest.NewRecorder()
	srv.ServeHTTP(recLog, reqLog)
	if recLog.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on logical URL, got %d", recLog.Code)
	}
	if got := recLog.Header().Get("Cache-Control"); got != "public, max-age=300, must-revalidate" {
		t.Fatalf("expected mutable Cache-Control on logical URL, got %q", got)
	}

	// 2. Request with Authorization header never gets public or immutable Cache-Control
	reqAuth := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqAuth.Header.Set("Authorization", "Bearer secret-token")
	recAuth := httptest.NewRecorder()
	srv.ServeHTTP(recAuth, reqAuth)
	if got := recAuth.Header().Get("Cache-Control"); got != "private, no-cache, must-revalidate" {
		t.Fatalf("Authorization request must not be public/immutable, got %q", got)
	}

	// 3. Content Negotiation (Accept-Encoding quality values) & representation-specific ETags
	// 3a. Prefer gzip over deflate via q-weights
	reqGz := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqGz.Header.Set("Accept-Encoding", "deflate;q=0.5, gzip;q=0.9, identity;q=0.1")
	recGz := httptest.NewRecorder()
	srv.ServeHTTP(recGz, reqGz)
	if recGz.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for gzip, got %d", recGz.Code)
	}
	if recGz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", recGz.Header().Get("Content-Encoding"))
	}
	gzETag := recGz.Header().Get("ETag")
	idETag := recFP.Header().Get("ETag")
	if gzETag == idETag || !strings.HasSuffix(gzETag, `-gzip"`) {
		t.Fatalf("expected distinct gzip ETag ending in -gzip\", got %q (identity ETag %q)", gzETag, idETag)
	}
	// Verify decompressed gzip body matches jsBody
	gr, err := gzip.NewReader(bytes.NewReader(recGz.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	decodedGz, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || string(decodedGz) != jsBody {
		t.Fatalf("decoded gzip payload mismatch")
	}

	// 3b. Prefer deflate via q-weights
	reqDef := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqDef.Header.Set("Accept-Encoding", "gzip;q=0, deflate;q=0.8")
	recDef := httptest.NewRecorder()
	srv.ServeHTTP(recDef, reqDef)
	if recDef.Header().Get("Content-Encoding") != "deflate" {
		t.Fatalf("expected Content-Encoding: deflate, got %q", recDef.Header().Get("Content-Encoding"))
	}
	fr := flate.NewReader(bytes.NewReader(recDef.Body.Bytes()))
	decodedDef, err := io.ReadAll(fr)
	_ = fr.Close()
	if err != nil || string(decodedDef) != jsBody {
		t.Fatalf("decoded deflate payload mismatch")
	}

	// 3c. Reject all available encodings -> 406 Not Acceptable
	req406 := httptest.NewRequest(http.MethodGet, fpURL, nil)
	req406.Header.Set("Accept-Encoding", "br;q=1.0, *;q=0")
	rec406 := httptest.NewRecorder()
	srv.ServeHTTP(rec406, req406)
	if rec406.Code != http.StatusNotAcceptable {
		t.Fatalf("expected 406 Not Acceptable, got %d", rec406.Code)
	}

	// 4. RFC 9110 Section 13.2.2 Conditional Request Precedence
	// 4a. If-Match uses strong comparison: weak W/ tag must fail with 412!
	reqIMWeak := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqIMWeak.Header.Set("If-Match", "W/"+idETag)
	recIMWeak := httptest.NewRecorder()
	srv.ServeHTTP(recIMWeak, reqIMWeak)
	if recIMWeak.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 when If-Match has weak ETag, got %d", recIMWeak.Code)
	}

	// 4b. If-Match matches strong ETag -> ignores older If-Unmodified-Since and proceeds
	reqIMPass := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqIMPass.Header.Set("If-Match", `"other", `+idETag)
	reqIMPass.Header.Set("If-Unmodified-Since", fixedModTime.Add(-1*time.Hour).Format(http.TimeFormat))
	recIMPass := httptest.NewRecorder()
	srv.ServeHTTP(recIMPass, reqIMPass)
	if recIMPass.Code != http.StatusOK {
		t.Fatalf("expected 200 OK when If-Match succeeds (ignoring If-Unmodified-Since), got %d", recIMPass.Code)
	}

	// 4c. If-Unmodified-Since (without If-Match) fails when resource is newer -> 412
	reqIUS := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqIUS.Header.Set("If-Unmodified-Since", fixedModTime.Add(-10*time.Second).Format(http.TimeFormat))
	recIUS := httptest.NewRecorder()
	srv.ServeHTTP(recIUS, reqIUS)
	if recIUS.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 when If-Unmodified-Since is older than Last-Modified, got %d", recIUS.Code)
	}

	// 4d. If-None-Match uses weak comparison: both W/idETag and exact gzETag match their respective representations!
	reqINMWeak := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqINMWeak.Header.Set("If-None-Match", `"nonmatching", W/`+idETag)
	recINMWeak := httptest.NewRecorder()
	srv.ServeHTTP(recINMWeak, reqINMWeak)
	if recINMWeak.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on weak If-None-Match, got %d", recINMWeak.Code)
	}
	if recINMWeak.Body.Len() != 0 {
		t.Fatalf("304 response must have empty body")
	}
	if recINMWeak.Header().Get("ETag") != idETag {
		t.Fatalf("304 response must preserve ETag")
	}

	// Representation-aware If-None-Match: sending identity ETag when requesting gzip does NOT 304!
	reqINMMismatch := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqINMMismatch.Header.Set("Accept-Encoding", "gzip")
	reqINMMismatch.Header.Set("If-None-Match", idETag)
	// Also set If-Modified-Since to fixedModTime: per RFC 9110, because If-None-Match is present and fails, If-Modified-Since MUST be ignored!
	reqINMMismatch.Header.Set("If-Modified-Since", fixedModTime.Format(http.TimeFormat))
	recINMMismatch := httptest.NewRecorder()
	srv.ServeHTTP(recINMMismatch, reqINMMismatch)
	if recINMMismatch.Code != http.StatusOK {
		t.Fatalf("expected 200 OK when If-None-Match has identity ETag for gzip request (and If-Modified-Since ignored), got %d", recINMMismatch.Code)
	}

	// Sending gzETag for gzip request returns 304
	reqINMGz := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqINMGz.Header.Set("Accept-Encoding", "gzip")
	reqINMGz.Header.Set("If-None-Match", gzETag)
	recINMGz := httptest.NewRecorder()
	srv.ServeHTTP(recINMGz, reqINMGz)
	if recINMGz.Code != http.StatusNotModified {
		t.Fatalf("expected 304 when If-None-Match matches gzETag, got %d", recINMGz.Code)
	}

	// 4e. If-Modified-Since (when If-None-Match is absent) -> 304
	reqIMS := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqIMS.Header.Set("If-Modified-Since", fixedModTime.Format(http.TimeFormat))
	recIMS := httptest.NewRecorder()
	srv.ServeHTTP(recIMS, reqIMS)
	if recIMS.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on If-Modified-Since, got %d", recIMS.Code)
	}

	// 5. Byte Range & If-Range
	// 5a. Single byte range (bytes=0-11)
	reqRange := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqRange.Header.Set("Range", "bytes=0-11")
	reqRange.Header.Set("If-Range", idETag)
	recRange := httptest.NewRecorder()
	srv.ServeHTTP(recRange, reqRange)
	if recRange.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", recRange.Code)
	}
	if recRange.Body.String() != "export const" {
		t.Fatalf("unexpected partial body: %q", recRange.Body.String())
	}

	// 5b. HEAD with valid Range returns 206, Content-Range, Content-Length=12, and 0 body bytes
	reqRangeHead := httptest.NewRequest(http.MethodHead, fpURL, nil)
	reqRangeHead.Header.Set("Range", "bytes=0-11")
	recRangeHead := httptest.NewRecorder()
	srv.ServeHTTP(recRangeHead, reqRangeHead)
	if recRangeHead.Code != http.StatusPartialContent || recRangeHead.Header().Get("Content-Length") != "12" || recRangeHead.Body.Len() != 0 {
		t.Fatalf("HEAD Range failed: code=%d len=%q body=%d", recRangeHead.Code, recRangeHead.Header().Get("Content-Length"), recRangeHead.Body.Len())
	}

	// 5c. If-Range with weak ETag or mismatched ETag serves full 200 OK instead of 206
	reqIfRangeWeak := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqIfRangeWeak.Header.Set("Range", "bytes=0-11")
	reqIfRangeWeak.Header.Set("If-Range", "W/"+idETag)
	recIfRangeWeak := httptest.NewRecorder()
	srv.ServeHTTP(recIfRangeWeak, reqIfRangeWeak)
	if recIfRangeWeak.Code != http.StatusOK || recIfRangeWeak.Body.Len() != len(jsBody) {
		t.Fatalf("expected full 200 OK when If-Range has weak ETag, got %d (len %d)", recIfRangeWeak.Code, recIfRangeWeak.Body.Len())
	}

	// 5d. Multi-part byte range (bytes=0-5, 7-11)
	reqMulti := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqMulti.Header.Set("Range", "bytes=0-5, 7-11")
	recMulti := httptest.NewRecorder()
	srv.ServeHTTP(recMulti, reqMulti)
	if recMulti.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 for multi-part range, got %d", recMulti.Code)
	}
	if !strings.HasPrefix(recMulti.Header().Get("Content-Type"), "multipart/byteranges; boundary=") {
		t.Fatalf("expected multipart/byteranges Content-Type, got %q", recMulti.Header().Get("Content-Type"))
	}
	if !strings.Contains(recMulti.Body.String(), "export") || !strings.Contains(recMulti.Body.String(), "const") {
		t.Fatalf("multipart body missing expected range slices")
	}

	// 5e. Unsatisfiable, malformed, and amplification Range headers -> 416 Range Not Satisfiable
	for _, badRange := range []string{
		"bytes=999999-1000000",
		"bytes=50-20",
		"bytes=-0",
		"bytes=abc-def",
		"bytes=0-1,0-1,0-1,0-1,0-1,0-1,0-1,0-1,0-1", // > 8 parts
		"bytes=0-" + string(rune('0'+len(jsBody))) + ", 0-500",
	} {
		rBad := httptest.NewRequest(http.MethodGet, fpURL, nil)
		rBad.Header.Set("Range", badRange)
		recBad := httptest.NewRecorder()
		srv.ServeHTTP(recBad, rBad)
		if recBad.Code != http.StatusRequestedRangeNotSatisfiable {
			t.Fatalf("range %q: expected 416, got %d", badRange, recBad.Code)
		}
		if !strings.HasPrefix(recBad.Header().Get("Content-Range"), "bytes */") {
			t.Fatalf("range %q: missing Content-Range: bytes */size, got %q", badRange, recBad.Header().Get("Content-Range"))
		}
	}
}

func TestSecurityConfinementSymlinksAndBlockedFiles(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()

	outsideSecret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("TOP_SECRET_OUTSIDE_ROOT"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create valid public asset + blocked/sensitive files in rootDir
	if err := os.WriteFile(filepath.Join(rootDir, "public.js"), []byte("export const ok = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{
		".env",
		".hidden.js",
		"manifest.json",
		".rawgo-assets-managed.json",
		"public.js.gz",
		"public.js.map",
		"server.go",
		"go.mod",
		"private.key",
		"config.bak",
	} {
		_ = os.WriteFile(filepath.Join(rootDir, blocked), []byte("SENSITIVE"), 0o644)
	}

	// Create symlinks (in-tree and out-of-tree)
	_ = os.Symlink(outsideSecret, filepath.Join(rootDir, "escape.js"))
	_ = os.Symlink(filepath.Join(rootDir, "public.js"), filepath.Join(rootDir, "intree-link.js"))

	src, err := NewDirSource(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{
		URLPrefix: "/assets",
		Mode:      ModeProduction,
		Sources:   []*Source{src},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. Out-of-tree and in-tree symlinks are rejected by default with 403 Forbidden
	for _, linkPath := range []string{"/assets/escape.js", "/assets/intree-link.js"} {
		req := httptest.NewRequest(http.MethodGet, linkPath, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("symlink %s: expected 403 Forbidden, got %d", linkPath, rec.Code)
		}
		if strings.Contains(rec.Body.String(), rootDir) || strings.Contains(rec.Body.String(), outsideDir) {
			t.Fatalf("error response leaked filesystem path: %q", rec.Body.String())
		}
	}

	// 2. When AllowInTreeSymlinks=true, in-tree symlink works while out-of-tree symlink is still 403 Forbidden!
	srcInTree, err := NewDirSource(rootDir, DirSourceOptions{AllowInTreeSymlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	srvInTree, _ := NewServer(ServerConfig{
		URLPrefix: "/assets",
		Mode:      ModeProduction,
		Sources:   []*Source{srcInTree},
	})
	defer srvInTree.Close()

	reqIn := httptest.NewRequest(http.MethodGet, "/assets/intree-link.js", nil)
	recIn := httptest.NewRecorder()
	srvInTree.ServeHTTP(recIn, reqIn)
	if recIn.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for in-tree symlink when AllowInTreeSymlinks=true, got %d", recIn.Code)
	}
	reqOut := httptest.NewRequest(http.MethodGet, "/assets/escape.js", nil)
	recOut := httptest.NewRecorder()
	srvInTree.ServeHTTP(recOut, reqOut)
	if recOut.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for out-of-tree symlink even with AllowInTreeSymlinks=true, got %d", recOut.Code)
	}

	// 3. Path traversal & encoding bypass variants all fail with 403 Forbidden
	for _, attackURL := range []string{
		"/assets/../secret.txt",
		"/assets/%2e%2e/secret.txt",
		"/assets/%2e%2e%2fsecret.txt",
		"/assets/js%2f..%2f..%2fsecret.txt",
		"/assets/js%5c..%5csecret.txt",
		"/assets/js\\..\\secret.txt",
		"/assets/public.js%00.png",
		"/assets/%252e%252e/secret.txt",
	} {
		req := httptest.NewRequest(http.MethodGet, attackURL, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Fatalf("traversal %q: expected 403/404, got %d", attackURL, rec.Code)
		}
	}

	// 4. Blocked sensitive files, sidecars, manifests, and source maps return 404 Not Found
	for _, blockedURL := range []string{
		"/assets/.env",
		"/assets/.hidden.js",
		"/assets/manifest.json",
		"/assets/.rawgo-assets-managed.json",
		"/assets/public.js.gz",
		"/assets/public.js.map",
		"/assets/server.go",
		"/assets/go.mod",
		"/assets/private.key",
		"/assets/config.bak",
	} {
		req := httptest.NewRequest(http.MethodGet, blockedURL, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("blocked file %q: expected 404 Not Found, got %d", blockedURL, rec.Code)
		}
	}
}

func TestRollingDeploymentTransitionRollbackAndPrune(t *testing.T) {
	srcDir := t.TempDir()
	outDir := filepath.Join(t.TempDir(), "published")

	if err := os.MkdirAll(filepath.Join(srcDir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "js", "vendor.js"), []byte("export const vendor = 'v1';\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "js", "app.js"), []byte(`import { vendor } from "./vendor.js"; export const app = "release-1:" + vendor;`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Publish Release 1
	rel1, err := Prepare(context.Background(), PrepareConfig{
		SourceDir:  srcDir,
		OutputDir:  outDir,
		URLPrefix:  "/assets",
		EnableGzip: true,
	})
	if err != nil {
		t.Fatalf("Prepare Release 1 failed: %v", err)
	}
	appV1Asset, _ := rel1.Manifest.LookupLogical("js/app.js")
	vendorV1Asset, _ := rel1.Manifest.LookupLogical("js/vendor.js")

	distSrc, err := NewDirSource(outDir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{
		URLPrefix:           "/assets",
		Mode:                ModeProduction,
		Sources:             []*Source{distSrc},
		Manifest:            rel1.Manifest,
		RequireManifest:     true,
		EnablePrecompressed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 2. Modify app.js (leaving vendor.js unchanged) and publish Release 2 into the same outDir
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(srcDir, "js", "app.js"), []byte(`import { vendor } from "./vendor.js"; export const app = "release-2:" + vendor;`), 0o644); err != nil {
		t.Fatal(err)
	}
	rel2, err := Prepare(context.Background(), PrepareConfig{
		SourceDir:  srcDir,
		OutputDir:  outDir,
		URLPrefix:  "/assets",
		EnableGzip: true,
	})
	if err != nil {
		t.Fatalf("Prepare Release 2 failed: %v", err)
	}
	appV2Asset, _ := rel2.Manifest.LookupLogical("js/app.js")
	vendorV2Asset, _ := rel2.Manifest.LookupLogical("js/vendor.js")

	// Unchanged vendor.js keeps the exact same fingerprinted path!
	if vendorV1Asset.FingerprintedPath != vendorV2Asset.FingerprintedPath {
		t.Fatalf("unchanged vendor.js changed fingerprint: %q vs %q", vendorV1Asset.FingerprintedPath, vendorV2Asset.FingerprintedPath)
	}
	// Changed app.js gets a new fingerprinted path!
	if appV1Asset.FingerprintedPath == appV2Asset.FingerprintedPath {
		t.Fatalf("modified app.js kept old fingerprint %q", appV1Asset.FingerprintedPath)
	}

	// Before switching Server snapshot to Release 2, cached HTML from Release 1 still fetches appV1Asset,
	// AND because Release 2 assets were already written to outDir, allowUnlisted/retained serving can serve both!
	// Let's test concurrent requests while activating Release 2 and rolling back to Release 1!
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopCh:
					return
				default:
					req := httptest.NewRequest(http.MethodGet, "/assets/"+vendorV1Asset.FingerprintedPath, nil)
					rec := httptest.NewRecorder()
					srv.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Errorf("concurrent request failed with %d", rec.Code)
						return
					}
				}
			}
		}()
	}

	if err := srv.ActivateSnapshot(rel2.Manifest); err != nil {
		t.Fatalf("ActivateSnapshot(rel2) failed: %v", err)
	}
	if srv.ActiveSnapshot().ReleaseID != rel2.Manifest.ReleaseID {
		t.Fatalf("expected active ReleaseID %q, got %q", rel2.Manifest.ReleaseID, srv.ActiveSnapshot().ReleaseID)
	}

	// Verify V2 app.js is served
	reqV2 := httptest.NewRequest(http.MethodGet, "/assets/"+appV2Asset.FingerprintedPath, nil)
	recV2 := httptest.NewRecorder()
	srv.ServeHTTP(recV2, reqV2)
	if recV2.Code != http.StatusOK || !strings.Contains(recV2.Body.String(), "release-2") {
		t.Fatalf("expected V2 app.js, got %d: %q", recV2.Code, recV2.Body.String())
	}

	// 3. Rollback in-memory Server and on-disk manifest to Release 1
	rolledManifest, err := srv.Rollback()
	if err != nil {
		t.Fatalf("Server.Rollback() failed: %v", err)
	}
	if rolledManifest.ReleaseID != rel1.Manifest.ReleaseID {
		t.Fatalf("expected rollback to %q, got %q", rel1.Manifest.ReleaseID, rolledManifest.ReleaseID)
	}

	diskRolled, err := RollbackReleaseOnDisk(outDir, rel1.Manifest.ReleaseID)
	if err != nil {
		t.Fatalf("RollbackReleaseOnDisk failed: %v", err)
	}
	if diskRolled.ReleaseID != rel1.Manifest.ReleaseID {
		t.Fatalf("expected on-disk rollback to %q, got %q", rel1.Manifest.ReleaseID, diskRolled.ReleaseID)
	}

	close(stopCh)
	wg.Wait()

	// Verify V1 app.js is served after rollback
	reqV1 := httptest.NewRequest(http.MethodGet, "/assets/"+appV1Asset.FingerprintedPath, nil)
	recV1 := httptest.NewRecorder()
	srv.ServeHTTP(recV1, reqV1)
	if recV1.Code != http.StatusOK || !strings.Contains(recV1.Body.String(), "release-1") {
		t.Fatalf("expected V1 app.js after rollback, got %d: %q", recV1.Code, recV1.Body.String())
	}

	// 4. PruneReleases with KeepReleases=1 removes unreferenced V2 artifacts while preserving active V1
	pruneRes, err := PruneReleases(context.Background(), PruneOptions{
		OutputDir:       outDir,
		KeepReleases:    1,
		RetentionWindow: 0,
	})
	if err != nil {
		t.Fatalf("PruneReleases failed: %v", err)
	}
	if pruneRes.ActiveReleaseID != rel1.Manifest.ReleaseID {
		t.Fatalf("unexpected ActiveReleaseID after prune: %q", pruneRes.ActiveReleaseID)
	}
	if len(pruneRes.RemovedReleases) != 1 || pruneRes.RemovedReleases[0] != rel2.Manifest.ReleaseID {
		t.Fatalf("expected Release 2 to be pruned, got %+v", pruneRes)
	}
	// Active Release 1 must still pass full verification after prune!
	if err := VerifyRelease(distSrc, rel1.Manifest); err != nil {
		t.Fatalf("VerifyRelease(rel1) failed after prune: %v", err)
	}
}

func TestSafeDestinationBoundariesAndInterruptedPrepare(t *testing.T) {
	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "app.js"), []byte("export const x = 1;"), 0o644)

	// 1. OutputDir == SourceDir or inside SourceDir must be rejected with ErrUnsafeOutputDir
	for _, badOut := range []string{srcDir, filepath.Join(srcDir, "dist"), "/"} {
		_, err := Prepare(context.Background(), PrepareConfig{
			SourceDir: srcDir,
			OutputDir: badOut,
		})
		if !errors.Is(err, ErrUnsafeOutputDir) {
			t.Fatalf("OutputDir %q: expected ErrUnsafeOutputDir, got %v", badOut, err)
		}
	}

	// 2. Non-empty unmanaged OutputDir must be rejected by both Prepare and PruneReleases
	unmanagedDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(unmanagedDir, "important-user-file.txt"), []byte("DO NOT DELETE"), 0o644)
	if _, err := Prepare(context.Background(), PrepareConfig{
		SourceDir: srcDir,
		OutputDir: unmanagedDir,
	}); !errors.Is(err, ErrUnmanagedOutputDir) {
		t.Fatalf("expected ErrUnmanagedOutputDir from Prepare on unmanaged dir, got %v", err)
	}
	if _, err := PruneReleases(context.Background(), PruneOptions{
		OutputDir: unmanagedDir,
	}); !errors.Is(err, ErrUnmanagedOutputDir) {
		t.Fatalf("expected ErrUnmanagedOutputDir from PruneReleases on unmanaged dir, got %v", err)
	}

	// 3. Cancelled context aborts Prepare cleanly without corrupting an existing release
	outDir := filepath.Join(t.TempDir(), "dist")
	rel1, err := Prepare(context.Background(), PrepareConfig{
		SourceDir: srcDir,
		OutputDir: outDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Prepare(cancelCtx, PrepareConfig{
		SourceDir: srcDir,
		OutputDir: outDir,
	}); err == nil {
		t.Fatalf("expected cancelled Prepare to return an error")
	}
	loaded, err := LoadManifest(filepath.Join(outDir, "manifest.json"))
	if err != nil || loaded.ReleaseID != rel1.Manifest.ReleaseID {
		t.Fatalf("existing release corrupted after cancelled Prepare: %v", err)
	}
}

func TestMultiSourceCollisionsManifestValidationRuntimeCompressionAndBoundedCache(t *testing.T) {
	// 1. Multi-source collision detection
	fs1 := fstest.MapFS{"js/shared.js": &fstest.MapFile{Data: []byte("export const v = 1;")}}
	fs2 := fstest.MapFS{"js/shared.js": &fstest.MapFile{Data: []byte("export const v = 2;")}}
	s1, _ := NewFSSource(fs1, FSSourceOptions{Name: "src-1"})
	s2, _ := NewFSSource(fs2, FSSourceOptions{Name: "src-2"})

	if _, err := NewServer(ServerConfig{
		URLPrefix:       "/assets",
		Mode:            ModeDevelopment,
		Sources:         []*Source{s1, s2},
		CollisionPolicy: CollisionReject,
	}); !errors.Is(err, ErrSourceCollision) {
		t.Fatalf("expected ErrSourceCollision from NewServer under CollisionReject, got %v", err)
	}

	if _, err := Prepare(context.Background(), PrepareConfig{
		Source:          s1,
		ExtraSources:    []*Source{s2},
		CollisionPolicy: CollisionReject,
	}); !errors.Is(err, ErrSourceCollision) {
		t.Fatalf("expected ErrSourceCollision from Prepare under CollisionReject, got %v", err)
	}

	prepFirst, err := Prepare(context.Background(), PrepareConfig{
		Source:          s1,
		ExtraSources:    []*Source{s2},
		CollisionPolicy: CollisionFirstWins,
	})
	if err != nil {
		t.Fatalf("CollisionFirstWins failed: %v", err)
	}
	sharedEntry, _ := prepFirst.Manifest.LookupLogical("js/shared.js")
	if string(prepFirst.Files[sharedEntry.FingerprintedPath].Content) != "export const v = 1;" {
		t.Fatalf("CollisionFirstWins did not select first source")
	}

	// 2. Manifest schema and duplicate key validation
	if _, err := ParseManifest([]byte(`{"schema_version":"v99"}`)); !errors.Is(err, ErrUnsupportedManifestSchema) {
		t.Fatalf("expected ErrUnsupportedManifestSchema, got %v", err)
	}
	dupJSON := []byte(`{"schema_version":"rawgo-assets.v1","release_id":"rel-1","url_prefix":"/assets","assets":{"a.js":{},"a.js":{}}}`)
	if _, err := ParseManifest(dupJSON); !errors.Is(err, ErrManifestCollision) {
		t.Fatalf("expected ErrManifestCollision on duplicate JSON key, got %v", err)
	}

	// 3. Bounded runtime compression + bounded LRU metadata cache eviction (without caching 404s)
	runtimeFS := fstest.MapFS{
		"js/one.js":   &fstest.MapFile{Data: bytes.Repeat([]byte("export const one = 1;\n"), 20)},
		"js/two.js":   &fstest.MapFile{Data: bytes.Repeat([]byte("export const two = 2;\n"), 20)},
		"js/three.js": &fstest.MapFile{Data: bytes.Repeat([]byte("export const three = 3;\n"), 20)},
		"img/raw.png": &fstest.MapFile{Data: bytes.Repeat([]byte("PNG_BINARY_DATA_"), 30)},
	}
	rSrc, _ := NewFSSource(runtimeFS)
	var observedEvents []RequestEvent
	srv, err := NewServer(ServerConfig{
		URLPrefix:                "/assets",
		Mode:                     ModeDevelopment,
		Sources:                  []*Source{rSrc},
		EnableRuntimeCompression: true,
		MaxMetadataCacheEntries:  2,
		Observer: func(_ context.Context, ev RequestEvent) {
			observedEvents = append(observedEvents, ev)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Request compressible JS with Accept-Encoding: gzip -> runtime compressed
	reqGz := httptest.NewRequest(http.MethodGet, "/assets/js/one.js", nil)
	reqGz.Header.Set("Accept-Encoding", "gzip")
	recGz := httptest.NewRecorder()
	srv.ServeHTTP(recGz, reqGz)
	if recGz.Header().Get("Content-Encoding") != "gzip" || srv.Stats().RuntimeCompressed != 1 {
		t.Fatalf("expected runtime gzip compression, got encoding=%q count=%d", recGz.Header().Get("Content-Encoding"), srv.Stats().RuntimeCompressed)
	}

	// Request incompressible PNG with Accept-Encoding: gzip -> served as identity without recompression!
	reqPNG := httptest.NewRequest(http.MethodGet, "/assets/img/raw.png", nil)
	reqPNG.Header.Set("Accept-Encoding", "gzip")
	recPNG := httptest.NewRecorder()
	srv.ServeHTTP(recPNG, reqPNG)
	if recPNG.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected incompressible PNG to be served as identity, got %q", recPNG.Header().Get("Content-Encoding"))
	}

	// Trigger LRU metadata cache eviction (capacity=2, access 3 valid files + 50 404 paths)
	for _, p := range []string{"/assets/js/one.js", "/assets/js/two.js", "/assets/js/three.js"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
	}
	for i := 0; i < 50; i++ {
		req := httptest.NewRequest(http.MethodGet, "/assets/js/missing-"+string(rune('a'+(i%26)))+".js", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
	}
	st := srv.Stats()
	if st.MetadataCacheEntries > 2 {
		t.Fatalf("metadata cache exceeded MaxMetadataCacheEntries=2: got %d", st.MetadataCacheEntries)
	}
	if st.MetadataCacheEvictions < 1 {
		t.Fatalf("expected at least 1 LRU eviction, got %d", st.MetadataCacheEvictions)
	}
	if len(observedEvents) == 0 {
		t.Fatalf("expected Observer to receive RequestEvents")
	}
}
