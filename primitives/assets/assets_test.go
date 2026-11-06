package assets

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

//go:embed doc.go LICENSE
var testEmbeddedFS embed.FS

type nonSeekableFS struct {
	files        map[string][]byte
	allowReadDir bool
}

type nonSeekableFile struct {
	name string
	r    *bytes.Reader
	size int64
}

func (f *nonSeekableFile) Stat() (fs.FileInfo, error) {
	return nonSeekableInfo{name: f.name, size: f.size}, nil
}

func (f *nonSeekableFile) Read(p []byte) (int, error) {
	return f.r.Read(p)
}

func (f *nonSeekableFile) Close() error {
	return nil
}

type nonSeekableInfo struct {
	name string
	size int64
}

func (i nonSeekableInfo) Name() string       { return filepath.Base(i.name) }
func (i nonSeekableInfo) Size() int64        { return i.size }
func (i nonSeekableInfo) Mode() fs.FileMode  { return 0o444 }
func (i nonSeekableInfo) ModTime() time.Time { return time.Time{} }
func (i nonSeekableInfo) IsDir() bool        { return false }
func (i nonSeekableInfo) Sys() any           { return nil }

func (ns *nonSeekableFS) Open(name string) (fs.File, error) {
	data, ok := ns.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &nonSeekableFile{
		name: name,
		r:    bytes.NewReader(data),
		size: int64(len(data)),
	}, nil
}

func TestSourcesServingMethodsAndSubpathMounting(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmpDir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "img"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "js", "app.js"), []byte("export const ready = true;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "img", "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}

	dirSrc, err := NewDirSource(tmpDir, DirSourceOptions{Name: "disk"})
	if err != nil {
		t.Fatalf("NewDirSource failed: %v", err)
	}
	if !dirSrc.Capabilities().IsOSDir || !dirSrc.Capabilities().SupportsReadDir {
		t.Fatalf("expected OS dir source to report IsOSDir and SupportsReadDir")
	}

	embedSrc, err := NewFSSource(testEmbeddedFS, FSSourceOptions{Name: "embedded"})
	if err != nil {
		t.Fatalf("NewFSSource failed: %v", err)
	}

	srv, err := NewServer(ServerConfig{
		URLPrefix:       "/subpath/assets",
		Mode:            ModeDevelopment,
		Sources:         []*Source{dirSrc, embedSrc},
		CollisionPolicy: CollisionReject,
		CustomMIMETypes: map[string]string{".custom": "application/x-rawgo-custom"},
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.Close()

	// 1. Valid GET on JS file under subpath
	req := httptest.NewRequest(http.MethodGet, "/subpath/assets/js/app.js", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Fatalf("unexpected Content-Type: %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("missing nosniff header: %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache, max-age=0, must-revalidate" {
		t.Fatalf("unexpected dev Cache-Control: %q", got)
	}
	if rec.Body.String() != "export const ready = true;\n" {
		t.Fatalf("unexpected body: %q", rec.Body.String())
	}

	// 2. Valid HEAD request returns identical headers and zero body bytes
	headReq := httptest.NewRequest(http.MethodHead, "/subpath/assets/js/app.js", nil)
	headRec := httptest.NewRecorder()
	srv.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on HEAD, got %d", headRec.Code)
	}
	if headRec.Header().Get("Content-Length") != rec.Header().Get("Content-Length") {
		t.Fatalf("HEAD Content-Length mismatch: got %q, want %q", headRec.Header().Get("Content-Length"), rec.Header().Get("Content-Length"))
	}
	if headRec.Header().Get("ETag") != rec.Header().Get("ETag") {
		t.Fatalf("HEAD ETag mismatch")
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("expected empty body on HEAD, got %d bytes", headRec.Body.Len())
	}

	// 3. SVG response carries defensive CSP header by default
	svgReq := httptest.NewRequest(http.MethodGet, "/subpath/assets/img/icon.svg", nil)
	svgRec := httptest.NewRecorder()
	srv.ServeHTTP(svgRec, svgReq)
	if svgRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for SVG, got %d", svgRec.Code)
	}
	if !strings.Contains(svgRec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("expected SVG sandbox CSP header, got %q", svgRec.Header().Get("Content-Security-Policy"))
	}

	// 4. Embedded source fallback (doc.go) has no invented Last-Modified timestamp and deterministic strong ETag
	embReq := httptest.NewRequest(http.MethodGet, "/subpath/assets/LICENSE", nil)
	embRec := httptest.NewRecorder()
	srv.ServeHTTP(embRec, embReq)
	if embRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for embedded LICENSE, got %d", embRec.Code)
	}
	if lm := embRec.Header().Get("Last-Modified"); lm != "" {
		t.Fatalf("expected empty Last-Modified for zero-ModTime embed.FS asset, got %q", lm)
	}
	etag1 := embRec.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `"sha256-`) {
		t.Fatalf("expected content-derived strong ETag, got %q", etag1)
	}

	// Second request hits bounded metadata cache
	embReq2 := httptest.NewRequest(http.MethodGet, "/subpath/assets/LICENSE", nil)
	embRec2 := httptest.NewRecorder()
	srv.ServeHTTP(embRec2, embReq2)
	if embRec2.Header().Get("ETag") != etag1 {
		t.Fatalf("expected identical ETag on second request")
	}
	if srv.Stats().MetadataCacheHits < 1 {
		t.Fatalf("expected MetadataCacheHits >= 1, got %d", srv.Stats().MetadataCacheHits)
	}

	// 5. Unsupported HTTP methods return 405 Method Not Allowed with Allow: GET, HEAD and Cache-Control: no-store
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		mReq := httptest.NewRequest(method, "/subpath/assets/js/app.js", nil)
		mRec := httptest.NewRecorder()
		srv.ServeHTTP(mRec, mReq)
		if mRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("method %s: expected 405, got %d", method, mRec.Code)
		}
		if mRec.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("method %s: expected Allow: GET, HEAD, got %q", method, mRec.Header().Get("Allow"))
		}
		if mRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("method %s: expected Cache-Control: no-store, got %q", method, mRec.Header().Get("Cache-Control"))
		}
	}

	// 6. Directory listing is disabled by default (returns 404 Not Found, never HTML index)
	for _, dirURL := range []string{"/subpath/assets", "/subpath/assets/", "/subpath/assets/js", "/subpath/assets/js/"} {
		dReq := httptest.NewRequest(http.MethodGet, dirURL, nil)
		dRec := httptest.NewRecorder()
		srv.ServeHTTP(dRec, dReq)
		if dRec.Code != http.StatusNotFound {
			t.Fatalf("dir %s: expected 404 Not Found, got %d", dirURL, dRec.Code)
		}
	}

	// 7. Missing file returns 404 Not Found with text/plain and no-store (never HTML 200 SPA fallback)
	nfReq := httptest.NewRequest(http.MethodGet, "/subpath/assets/js/does-not-exist.js", nil)
	nfRec := httptest.NewRecorder()
	srv.ServeHTTP(nfRec, nfReq)
	if nfRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing asset, got %d", nfRec.Code)
	}
	if strings.Contains(nfRec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("missing asset must not return text/html Content-Type: %q", nfRec.Header().Get("Content-Type"))
	}
	if nfRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing asset must have Cache-Control: no-store, got %q", nfRec.Header().Get("Cache-Control"))
	}

	// 8. Prefix confusion (/subpath/assets-evil/js/app.js) must return 404 Not Found
	pfReq := httptest.NewRequest(http.MethodGet, "/subpath/assets-evil/js/app.js", nil)
	pfRec := httptest.NewRecorder()
	srv.ServeHTTP(pfRec, pfReq)
	if pfRec.Code != http.StatusNotFound {
		t.Fatalf("prefix confusion: expected 404, got %d", pfRec.Code)
	}
}

func TestNonSeekableCustomFSAndStreaming(t *testing.T) {
	largePayload := bytes.Repeat([]byte("ABCDEF0123456789"), 64*1024) // 1 MiB
	customFS := &nonSeekableFS{
		files: map[string][]byte{
			"stream/video.mp4": largePayload,
		},
		allowReadDir: false,
	}
	src, err := NewFSSource(customFS, FSSourceOptions{Name: "custom-nonseek"})
	if err != nil {
		t.Fatal(err)
	}
	if src.Capabilities().SupportsReadDir {
		t.Fatalf("expected SupportsReadDir=false for nonSeekableFS")
	}

	// Prepare must fail cleanly with ErrEnumerationUnsupported on a source without ReadDir
	_, prepErr := Prepare(context.Background(), PrepareConfig{
		Source: src,
	})
	if !errors.Is(prepErr, ErrEnumerationUnsupported) {
		t.Fatalf("expected ErrEnumerationUnsupported from Prepare, got %v", prepErr)
	}

	// Serving works with small MaxNonSeekableBufferBytes (64 KiB) for full GET (streams directly),
	// while rejecting Range requests that exceed MaxNonSeekableBufferBytes with 416!
	srv, err := NewServer(ServerConfig{
		URLPrefix:                 "/assets",
		Mode:                      ModeDevelopment,
		Sources:                   []*Source{src},
		MaxNonSeekableBufferBytes: 64 * 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Full GET streams all 1 MiB even though MaxNonSeekableBufferBytes is 64 KiB
	req := httptest.NewRequest(http.MethodGet, "/assets/stream/video.mp4", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for non-seekable full stream, got %d", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), largePayload) {
		t.Fatalf("streamed payload mismatch: got %d bytes, want %d", rec.Body.Len(), len(largePayload))
	}

	// Range request on 1 MiB non-seekable file when buffer limit is 64 KiB fails safely with 416
	rReq := httptest.NewRequest(http.MethodGet, "/assets/stream/video.mp4", nil)
	rReq.Header.Set("Range", "bytes=0-15")
	rRec := httptest.NewRecorder()
	srv.ServeHTTP(rRec, rReq)
	if rRec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416 when non-seekable file exceeds buffer limit for Range, got %d", rRec.Code)
	}
}

func TestReproduciblePrepareAndBrowserReferenceGraph(t *testing.T) {
	srcDir := t.TempDir()
	outDir1 := filepath.Join(t.TempDir(), "dist1")
	outDir2 := filepath.Join(t.TempDir(), "dist2")

	files := map[string]string{
		"img/logo.svg":      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`,
		"fonts/inter.woff2": "WOFF2_BINARY_FONT_DATA_PAYLOAD_0123456789",
		"css/tokens.css":    `:root { --brand: #0f62fe; }`,
		"css/app.css": `/* Comment with fake url('./does-not-exist.png') and @import "./fake.css"; */
@import "./tokens.css";
@font-face {
  font-family: 'Inter';
  src: url('../fonts/inter.woff2?v=4.0#font') format('woff2');
}
.hero {
  content: "url('./ignored-inside-string.png')";
  background-image: url(../img/logo.svg?theme=dark#mark);
  mask-image: url(#local-svg-clip);
  border-image: url("data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=");
}
`,
		"js/utils/math.js": `export function add(a, b) { return a + b; }
`,
		"js/lazy/dialog.js": `import { add } from "../utils/math.js";
export const version = add(1, 2);
`,
		"js/app.js": `// Line comment: import "./missing-comment.js";
/* Block comment:
   export * from "./missing-block.js";
*/
import { add } from "./utils/math.js? mode=fast#fn";
import { boot } from "@rawgo/reactive";
export { add as sum } from './utils/math.js';

const fakeStr = "import './not-a-module.js'";
const rx = /import\s+['"]\.\/not-a-module\.js['"]/g;

export async function openModal() {
  return import("./lazy/dialog.js");
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(srcDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg1 := PrepareConfig{
		SourceDir:        srcDir,
		OutputDir:        outDir1,
		URLPrefix:        "/assets",
		EnableGzip:       true,
		EnableDeflate:    true,
		MinCompressBytes: 32,
		SRIAlgorithm:     SRISHA256And384,
	}
	res1, err := Prepare(context.Background(), cfg1)
	if err != nil {
		t.Fatalf("first Prepare failed: %v", err)
	}

	// Wait briefly and run Prepare into outDir2 to verify 100% deterministic output across runs/timestamps
	time.Sleep(15 * time.Millisecond)
	cfg2 := cfg1
	cfg2.OutputDir = outDir2
	res2, err := Prepare(context.Background(), cfg2)
	if err != nil {
		t.Fatalf("second Prepare failed: %v", err)
	}

	if res1.Manifest.ReleaseID != res2.Manifest.ReleaseID {
		t.Fatalf("ReleaseID not reproducible: %q vs %q", res1.Manifest.ReleaseID, res2.Manifest.ReleaseID)
	}
	if res1.Manifest.ContentHash != res2.Manifest.ContentHash {
		t.Fatalf("ContentHash not reproducible: %q vs %q", res1.Manifest.ContentHash, res2.Manifest.ContentHash)
	}
	if !bytes.Equal(res1.ManifestJSON, res2.ManifestJSON) {
		t.Fatalf("ManifestJSON bytes differ across identical runs")
	}

	// Verify rewritten references in CSS and JS
	mathEntry, ok := res1.Manifest.LookupLogical("js/utils/math.js")
	if !ok {
		t.Fatal("missing js/utils/math.js in manifest")
	}
	dialogEntry, ok := res1.Manifest.LookupLogical("js/lazy/dialog.js")
	if !ok {
		t.Fatal("missing js/lazy/dialog.js in manifest")
	}
	appJSEntry, ok := res1.Manifest.LookupLogical("js/app.js")
	if !ok {
		t.Fatal("missing js/app.js in manifest")
	}
	appJSBytes := string(res1.Files[appJSEntry.FingerprintedPath].Content)

	expectedMathRel := "./" + strings.TrimPrefix(mathEntry.FingerprintedPath, "js/") + "? mode=fast#fn"
	if !strings.Contains(appJSBytes, expectedMathRel) {
		t.Fatalf("expected rewritten math import %q in app.js:\n%s", expectedMathRel, appJSBytes)
	}
	expectedDialogRel := "./" + strings.TrimPrefix(dialogEntry.FingerprintedPath, "js/")
	if !strings.Contains(appJSBytes, `import("`+expectedDialogRel+`")`) {
		t.Fatalf("expected rewritten dynamic import %q in app.js:\n%s", expectedDialogRel, appJSBytes)
	}
	// Verify comments, string literals, regexes, and bare @rawgo/reactive specifier were NOT rewritten
	if !strings.Contains(appJSBytes, `import { boot } from "@rawgo/reactive"`) {
		t.Fatalf("bare specifier @rawgo/reactive was unexpectedly modified:\n%s", appJSBytes)
	}
	if !strings.Contains(appJSBytes, `const fakeStr = "import './not-a-module.js'"`) {
		t.Fatalf("string literal inside JS was unexpectedly modified")
	}

	// Verify CSS rewrites and query/fragment preservation
	logoEntry, _ := res1.Manifest.LookupLogical("img/logo.svg")
	fontEntry, _ := res1.Manifest.LookupLogical("fonts/inter.woff2")
	tokensEntry, _ := res1.Manifest.LookupLogical("css/tokens.css")
	appCSSEntry, _ := res1.Manifest.LookupLogical("css/app.css")
	appCSSBytes := string(res1.Files[appCSSEntry.FingerprintedPath].Content)

	if !strings.Contains(appCSSBytes, `@import "./`+strings.TrimPrefix(tokensEntry.FingerprintedPath, "css/")+`";`) {
		t.Fatalf("CSS @import not rewritten:\n%s", appCSSBytes)
	}
	if !strings.Contains(appCSSBytes, `url('../`+fontEntry.FingerprintedPath+`?v=4.0#font')`) {
		t.Fatalf("CSS font url() with query/fragment not rewritten:\n%s", appCSSBytes)
	}
	if !strings.Contains(appCSSBytes, `url(../`+logoEntry.FingerprintedPath+`?theme=dark#mark)`) {
		t.Fatalf("CSS unquoted url() with query/fragment not rewritten:\n%s", appCSSBytes)
	}
	if !strings.Contains(appCSSBytes, `content: "url('./ignored-inside-string.png')"`) {
		t.Fatalf("CSS string property content was unexpectedly modified")
	}

	// Verify gzip sidecars are byte-for-byte identical between run 1 and run 2
	if gzEnc, hasGz := appCSSEntry.Encodings["gzip"]; hasGz {
		gz1 := res1.Files[gzEnc.SidecarPath].Content
		gz2 := res2.Files[gzEnc.SidecarPath].Content
		if !bytes.Equal(gz1, gz2) {
			t.Fatalf("gzip sidecar bytes are not reproducible across runs")
		}
		if gzEnc.ETag == appCSSEntry.ETag {
			t.Fatalf("gzip ETag %q must be distinct from identity ETag %q", gzEnc.ETag, appCSSEntry.ETag)
		}
	} else {
		t.Fatalf("expected gzip encoding for css/app.css")
	}

	// Verify VerifyRelease passes on outDir1
	outSrc, err := NewDirSource(outDir1)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyRelease(outSrc, res1.Manifest); err != nil {
		t.Fatalf("VerifyRelease failed on valid prepared output: %v", err)
	}
}

func TestCycleAndDynamicImportAndMissingReferencePolicies(t *testing.T) {
	// 1. Cyclic ES modules (a.js <-> b.js)
	cycleFS := fstest.MapFS{
		"js/a.js": &fstest.MapFile{Data: []byte(`import { b } from "./b.js"; export const a = 1;`)},
		"js/b.js": &fstest.MapFile{Data: []byte(`import { a } from "./a.js"; export const b = 2;`)},
	}
	cycleSrc, _ := NewFSSource(cycleFS)

	// Reject policy must fail with ErrReferenceCycle
	_, err := Prepare(context.Background(), PrepareConfig{
		Source:      cycleSrc,
		CyclePolicy: CycleReject,
	})
	if !errors.Is(err, ErrReferenceCycle) {
		t.Fatalf("expected ErrReferenceCycle under CycleReject, got %v", err)
	}

	// Deterministic hash policy must succeed and rewrite both files coherently
	cycleRes, err := Prepare(context.Background(), PrepareConfig{
		Source:      cycleSrc,
		CyclePolicy: CycleDeterministicHash,
	})
	if err != nil {
		t.Fatalf("expected CycleDeterministicHash to succeed, got %v", err)
	}
	aAsset, _ := cycleRes.Manifest.LookupLogical("js/a.js")
	bAsset, _ := cycleRes.Manifest.LookupLogical("js/b.js")
	aContent := string(cycleRes.Files[aAsset.FingerprintedPath].Content)
	bContent := string(cycleRes.Files[bAsset.FingerprintedPath].Content)
	if !strings.Contains(aContent, "./"+strings.TrimPrefix(bAsset.FingerprintedPath, "js/")) {
		t.Fatalf("a.js did not rewrite cyclic import to b's fingerprinted path: %s", aContent)
	}
	if !strings.Contains(bContent, "./"+strings.TrimPrefix(aAsset.FingerprintedPath, "js/")) {
		t.Fatalf("b.js did not rewrite cyclic import to a's fingerprinted path: %s", bContent)
	}

	// 2. Non-literal dynamic import
	dynFS := fstest.MapFS{
		"js/loader.js": &fstest.MapFile{Data: []byte("export const load = (name) => import(`./locales/${name}.js`);")},
	}
	dynSrc, _ := NewFSSource(dynFS)

	_, err = Prepare(context.Background(), PrepareConfig{
		Source:              dynSrc,
		DynamicImportPolicy: DynamicImportReject,
	})
	if !errors.Is(err, ErrUnsupportedDynamicImport) {
		t.Fatalf("expected ErrUnsupportedDynamicImport under DynamicImportReject, got %v", err)
	}

	dynRes, err := Prepare(context.Background(), PrepareConfig{
		Source:              dynSrc,
		DynamicImportPolicy: DynamicImportLeaveIntact,
	})
	if err != nil {
		t.Fatalf("expected DynamicImportLeaveIntact to succeed, got %v", err)
	}
	if len(dynRes.Warnings) != 1 || dynRes.Warnings[0].Kind != "dynamic_import_expression" {
		t.Fatalf("expected 1 dynamic_import_expression warning, got %+v", dynRes.Warnings)
	}

	// 3. Missing target reference
	missingFS := fstest.MapFS{
		"css/broken.css": &fstest.MapFile{Data: []byte(`.box { background: url("./missing-image.png"); }`)},
	}
	missingSrc, _ := NewFSSource(missingFS)
	_, err = Prepare(context.Background(), PrepareConfig{
		Source:                 missingSrc,
		MissingReferencePolicy: MissingReferenceReject,
	})
	if !errors.Is(err, ErrMissingReferencedAsset) {
		t.Fatalf("expected ErrMissingReferencedAsset, got %v", err)
	}
}

func TestResolverAndHTMLTemplateIntegration(t *testing.T) {
	fsys := fstest.MapFS{
		"js/app.js":         &fstest.MapFile{Data: []byte(`console.log("hello rawgo-assets");`)},
		"css/app.css":       &fstest.MapFile{Data: []byte(`body { margin: 0; }`)},
		"fonts/inter.woff2": &fstest.MapFile{Data: []byte(`WOFF2DATA`)},
	}
	src, _ := NewFSSource(fsys)
	prep, err := Prepare(context.Background(), PrepareConfig{
		Source:    src,
		URLPrefix: "/assets",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Production mode without manifest must fail
	if _, err := NewResolver(ResolverConfig{Mode: ModeProduction}); !errors.Is(err, ErrManifestRequired) {
		t.Fatalf("expected ErrManifestRequired in production without manifest, got %v", err)
	}

	//Untrusted origin with path, query, or credentials must fail
	for _, badOrigin := range []string{
		"https://user:pass@cdn.example.com",
		"https://cdn.example.com/subpath",
		"https://cdn.example.com?foo=bar",
		"javascript:alert(1)",
	} {
		if _, err := NewResolver(ResolverConfig{
			Mode:        ModeProduction,
			Manifest:    prep.Manifest,
			AssetOrigin: badOrigin,
		}); !errors.Is(err, ErrInvalidOrigin) {
			t.Fatalf("expected ErrInvalidOrigin for %q, got %v", badOrigin, err)
		}
	}

	resolver, err := NewResolver(ResolverConfig{
		Mode:        ModeProduction,
		URLPrefix:   "/assets",
		BasePath:    "/portal",
		AssetOrigin: "https://cdn.example.com",
		Manifest:    prep.Manifest,
	})
	if err != nil {
		t.Fatalf("NewResolver failed: %v", err)
	}

	appURL, err := resolver.URL("js/app.js")
	if err != nil {
		t.Fatal(err)
	}
	appAsset, _ := prep.Manifest.LookupLogical("js/app.js")
	wantURL := "https://cdn.example.com/portal/assets/" + appAsset.FingerprintedPath
	if appURL != wantURL {
		t.Fatalf("URL mismatch: got %q, want %q", appURL, wantURL)
	}

	// Missing asset in production returns ErrAssetNotInManifest (never silently falls back to mutable path)
	if _, err := resolver.URL("js/unlisted.js"); !errors.Is(err, ErrAssetNotInManifest) {
		t.Fatalf("expected ErrAssetNotInManifest for unlisted asset in production, got %v", err)
	}

	// Unsafe HTML attribute injection on ScriptTag / StyleTag is rejected
	if _, err := resolver.ScriptTag("js/app.js", `onload=alert(1)`); !errors.Is(err, ErrInvalidAttribute) {
		t.Fatalf("expected ErrInvalidAttribute for event handler attribute, got %v", err)
	}
	if _, err := resolver.ScriptTag("js/app.js", `nonce="><script>alert(1)</script>`); !errors.Is(err, ErrInvalidAttribute) {
		t.Fatalf("expected ErrInvalidAttribute for quote injection in attribute, got %v", err)
	}

	// Standard library html/template rendering with FuncMap()
	tmpl, err := template.New("page").Funcs(resolver.FuncMap()).Parse(
		`<head>{{preloadTag "fonts/inter.woff2"}}{{styleTag "css/app.css" "nonce=csp123"}}</head>` +
			`<body><a href="{{asset "js/app.js"}}">link</a>{{scriptTag "js/app.js" "nonce=csp123" "defer"}}</body>`,
	)
	if err != nil {
		t.Fatalf("template parse failed: %v", err)
	}
	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, nil); err != nil {
		t.Fatalf("template execute failed: %v", err)
	}
	outHTML := rendered.String()
	if !strings.Contains(outHTML, `integrity="`+appAsset.Integrity+`"`) {
		t.Fatalf("rendered HTML missing SRI integrity attribute:\n%s", outHTML)
	}
	if !strings.Contains(outHTML, `nonce="csp123"`) {
		t.Fatalf("rendered HTML missing validated nonce attribute:\n%s", outHTML)
	}
	if !strings.Contains(outHTML, `as="font"`) {
		t.Fatalf("rendered HTML missing font preload attribute:\n%s", outHTML)
	}
}
