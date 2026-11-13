package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/assets"
)

// ShowcaseReport summarizes the verified workflow outcomes of the standalone assets showcase.
type ShowcaseReport struct {
	ReleaseV1ID        string
	ReleaseV2ID        string
	RolledBackID       string
	AppJSV1URL         string
	AppJSV2URL         string
	AppJSIntegrity     string
	RenderedHTML       string
	GzipServedBytes    int
	DecodedGzipMatches bool
	Status304Verified  bool
	Status206Verified  bool
	OldHTMLStillWorks  bool
}

// RunShowcase executes a complete standalone asset workflow:
//  1. Prepares Release V1 (ES module graph + CSS @import/url() + SVG + WOFF2) with deterministic gzip/deflate and SRI.
//  2. Renders server-side HTML using standard library html/template and Resolver.FuncMap().
//  3. Serves assets over HTTP (verifying gzip negotiation, 304 Not Modified, and 206 Partial Content).
//  4. Publishes Release V2 into the same managed output directory, verifies cached V1 HTML still fetches V1 assets,
//     activates V2 on the Server, and rolls back to V1.
func RunShowcase(workDir string) (*ShowcaseReport, error) {
	srcDir := filepath.Join(workDir, "src")
	distDir := filepath.Join(workDir, "dist")

	for _, sub := range []string{"js", "css", "img", "fonts"} {
		if err := os.MkdirAll(filepath.Join(srcDir, sub), 0o755); err != nil {
			return nil, err
		}
	}

	if err := os.WriteFile(filepath.Join(srcDir, "img", "badge.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M12 2L2 22h20L12 2z"/></svg>`), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(srcDir, "fonts", "mono.woff2"), []byte("WOFF2_STANDALONE_FONT_BINARY_DATA_0123456789"), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(srcDir, "css", "tokens.css"), []byte(`:root { --accent: #0f62fe; }`), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(srcDir, "css", "site.css"), []byte(`@import "./tokens.css";
@font-face {
  font-family: 'RawMono';
  src: url('../fonts/mono.woff2?v=1#mono') format('woff2');
}
.badge {
  background-image: url(../img/badge.svg?theme=light#icon);
}
`), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(srcDir, "js", "format.js"), []byte(`export function formatBanner(version) {
  return "RawGo Assets Standalone " + version;
}
`), 0o644); err != nil {
		return nil, err
	}
	appV1Source := strings.Repeat("// Standalone showcase module padding for deterministic gzip compression\n", 6) +
		`import { formatBanner } from "./format.js?env=prod#fmt";
export const banner = formatBanner("v1.0");
`
	if err := os.WriteFile(filepath.Join(srcDir, "js", "app.js"), []byte(appV1Source), 0o644); err != nil {
		return nil, err
	}

	// Step 1: Prepare Release V1
	prepV1, err := assets.Prepare(context.Background(), assets.PrepareConfig{
		SourceDir:     srcDir,
		OutputDir:     distDir,
		URLPrefix:     "/assets",
		EnableGzip:    true,
		EnableDeflate: true,
		SRIAlgorithm:  assets.SRISHA256,
	})
	if err != nil {
		return nil, fmt.Errorf("prepare v1: %w", err)
	}

	distSource, err := assets.NewDirSource(distDir)
	if err != nil {
		return nil, err
	}

	srv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:           "/assets",
		Mode:                assets.ModeProduction,
		Sources:             []*assets.Source{distSource},
		Manifest:            prepV1.Manifest,
		RequireManifest:     true,
		AllowUnlistedAssets: true, // Allows retained fingerprinted assets from prior releases during rolling deploys
		EnablePrecompressed: true,
	})
	if err != nil {
		return nil, err
	}
	defer srv.Close()

	resolver, err := assets.NewResolver(assets.ResolverConfig{
		Mode:      assets.ModeProduction,
		URLPrefix: "/assets",
		Manifest:  prepV1.Manifest,
	})
	if err != nil {
		return nil, err
	}

	appV1URL, err := resolver.URL("js/app.js")
	if err != nil {
		return nil, err
	}
	appV1SRI, err := resolver.Integrity("js/app.js")
	if err != nil {
		return nil, err
	}

	// Step 2: Render HTML with standard library html/template
	tmpl, err := template.New("index").Funcs(resolver.FuncMap()).Parse(`<!doctype html>
<html lang="en">
<head>
  {{preloadTag "fonts/mono.woff2"}}
  {{styleTag "css/site.css"}}
</head>
<body>
  <main data-asset="{{asset "img/badge.svg"}}">RawGo Standalone Assets</main>
  {{scriptTag "js/app.js" "defer"}}
</body>
</html>`)
	if err != nil {
		return nil, err
	}
	var htmlBuf bytes.Buffer
	if err := tmpl.Execute(&htmlBuf, nil); err != nil {
		return nil, err
	}

	// Step 3: Verify gzip negotiation, 304 Not Modified, and 206 Partial Content
	reqGz := httptest.NewRequest(http.MethodGet, appV1URL, nil)
	reqGz.Header.Set("Accept-Encoding", "gzip, deflate;q=0.8")
	recGz := httptest.NewRecorder()
	srv.ServeHTTP(recGz, reqGz)
	if recGz.Code != http.StatusOK || recGz.Header().Get("Content-Encoding") != "gzip" {
		return nil, fmt.Errorf("expected 200 gzip response, got %d (%s)", recGz.Code, recGz.Header().Get("Content-Encoding"))
	}
	gzETag := recGz.Header().Get("ETag")
	gr, err := gzip.NewReader(bytes.NewReader(recGz.Body.Bytes()))
	if err != nil {
		return nil, err
	}
	decodedBytes, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil {
		return nil, err
	}
	decodedMatches := strings.Contains(string(decodedBytes), `formatBanner("v1.0")`)

	// Conditional 304 Not Modified against the gzip representation ETag
	req304 := httptest.NewRequest(http.MethodGet, appV1URL, nil)
	req304.Header.Set("Accept-Encoding", "gzip")
	req304.Header.Set("If-None-Match", gzETag)
	rec304 := httptest.NewRecorder()
	srv.ServeHTTP(rec304, req304)
	status304OK := rec304.Code == http.StatusNotModified && rec304.Body.Len() == 0

	// Byte-range 206 Partial Content on identity representation
	req206 := httptest.NewRequest(http.MethodGet, appV1URL, nil)
	req206.Header.Set("Range", "bytes=0-15")
	rec206 := httptest.NewRecorder()
	srv.ServeHTTP(rec206, req206)
	status206OK := rec206.Code == http.StatusPartialContent && rec206.Body.Len() == 16

	// Step 4: Publish Release V2, activate V2, verify V1 URL still works during retention, and rollback to V1
	appV2Source := strings.ReplaceAll(appV1Source, "v1.0", "v2.0")
	if err := os.WriteFile(filepath.Join(srcDir, "js", "app.js"), []byte(appV2Source), 0o644); err != nil {
		return nil, err
	}
	prepV2, err := assets.Prepare(context.Background(), assets.PrepareConfig{
		SourceDir:     srcDir,
		OutputDir:     distDir,
		URLPrefix:     "/assets",
		EnableGzip:    true,
		EnableDeflate: true,
		SRIAlgorithm:  assets.SRISHA256,
	})
	if err != nil {
		return nil, fmt.Errorf("prepare v2: %w", err)
	}
	if err := srv.ActivateSnapshot(prepV2.Manifest); err != nil {
		return nil, err
	}
	if err := resolver.SetManifest(prepV2.Manifest); err != nil {
		return nil, err
	}
	appV2URL, err := resolver.URL("js/app.js")
	if err != nil {
		return nil, err
	}

	// Verify older HTML referencing appV1URL continues to fetch 200 OK while V2 is active
	reqOld := httptest.NewRequest(http.MethodGet, appV1URL, nil)
	recOld := httptest.NewRecorder()
	srv.ServeHTTP(recOld, reqOld)
	oldWorks := recOld.Code == http.StatusOK && strings.Contains(recOld.Body.String(), "v1.0")

	// Rollback Server and Resolver to V1
	rolled, err := srv.Rollback()
	if err != nil {
		return nil, err
	}
	_ = resolver.SetManifest(rolled)

	return &ShowcaseReport{
		ReleaseV1ID:        prepV1.Manifest.ReleaseID,
		ReleaseV2ID:        prepV2.Manifest.ReleaseID,
		RolledBackID:       rolled.ReleaseID,
		AppJSV1URL:         appV1URL,
		AppJSV2URL:         appV2URL,
		AppJSIntegrity:     appV1SRI,
		RenderedHTML:       htmlBuf.String(),
		GzipServedBytes:    recGz.Body.Len(),
		DecodedGzipMatches: decodedMatches,
		Status304Verified:  status304OK,
		Status206Verified:  status206OK,
		OldHTMLStillWorks:  oldWorks,
	}, nil
}

func main() {
	tmpDir, err := os.MkdirTemp("", "rawgo-assets-showcase-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error creating temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	report, err := RunShowcase(tmpDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("RawGo Assets Standalone Showcase Verified!\n")
	fmt.Printf("  Release V1:         %s (%s)\n", report.ReleaseV1ID, report.AppJSV1URL)
	fmt.Printf("  Release V2:         %s (%s)\n", report.ReleaseV2ID, report.AppJSV2URL)
	fmt.Printf("  Rolled Back To:     %s\n", report.RolledBackID)
	fmt.Printf("  SRI Integrity:      %s\n", report.AppJSIntegrity)
	fmt.Printf("  Gzip Wire Bytes:    %d bytes (decoded match=%v)\n", report.GzipServedBytes, report.DecodedGzipMatches)
	fmt.Printf("  304 / 206 / OldURL: 304=%v 206=%v oldHTML=%v\n",
		report.Status304Verified, report.Status206Verified, report.OldHTMLStillWorks)
}
