package mvc

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func TestMVCAssetsCompositionPipelineAndRollback(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "AssetsMVCTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	if app.AssetServer == nil || app.AssetResolver == nil {
		t.Fatalf("expected app.AssetServer and app.AssetResolver to be initialized")
	}

	srcDir := t.TempDir()
	outDir := filepath.Join(t.TempDir(), "dist")
	if err := os.MkdirAll(filepath.Join(srcDir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "css", "theme.css"), []byte(`:root { --primary: #111; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "css", "main.css"), []byte(`@import "./theme.css"; body { background: #fff; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "js", "core.js"), []byte(`export const version = "v1";`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "js", "entry.js"), []byte(strings.Repeat("// padding\n", 30)+`import { version } from "./core.js"; export const boot = version;`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Prepare and activate Release V1 via MVC helper
	res1, err := app.PrepareAndActivateAssets(context.Background(), assets.PrepareConfig{
		SourceDir:     srcDir,
		OutputDir:     outDir,
		URLPrefix:     "/assets",
		EnableGzip:    true,
		EnableDeflate: true,
	})
	if err != nil {
		t.Fatalf("PrepareAndActivateAssets V1 failed: %v", err)
	}

	entryURL, err := app.AssetResolver.URL("js/entry.js")
	if err != nil {
		t.Fatal(err)
	}
	entrySRI, err := app.AssetResolver.Integrity("js/entry.js")
	if err != nil || !strings.HasPrefix(entrySRI, "sha256-") {
		t.Fatalf("expected sha256 SRI, got %q (%v)", entrySRI, err)
	}

	// Serve HTTP requests through app.Router (/assets/* automatically routes to app.AssetServer)
	req := httptest.NewRequest(http.MethodGet, entryURL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected 200 gzip from app.Router (/assets/*), got %d (%q)", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable Cache-Control, got %q", rec.Header().Get("Cache-Control"))
	}

	// 2. Render an MVC View template using assetStyleTag and assetScriptTag
	app.Views.RegisterPage("assets_demo", `<head>{{assetStyleTag "css/main.css"}}</head><body>{{assetScriptTag "js/entry.js" "defer"}}</body>`)
	viewRec := httptest.NewRecorder()
	viewReq := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := app.Views.Render(viewRec, viewReq, http.StatusOK, "assets_demo", view.PageData{Title: "Assets Demo"}); err != nil {
		t.Fatalf("Views.Render failed: %v", err)
	}
	rendered := viewRec.Body.String()
	if !strings.Contains(rendered, entryURL) || !strings.Contains(rendered, entrySRI) {
		t.Fatalf("rendered MVC view missing fingerprinted URL or SRI:\n%s", rendered)
	}

	// 3. Test Console CLI commands and reusable operations (assets:verify, assets:prepare V2, assets:rollback, assets:stats)
	var outBuf, errBuf bytes.Buffer
	resVerify := app.ExecuteConsole(context.Background(), console.RunRequest{
		Args:   []string{"assets:verify", "--output_dir=" + outDir},
		Stdout: &outBuf,
		Stderr: &errBuf,
	})
	if resVerify.ExitCode != 0 {
		t.Fatalf("assets:verify failed (%d): %v / %s", resVerify.ExitCode, resVerify.Err, errBuf.String())
	}

	// Modify entry.js for V2 and run assets:prepare via CLI
	if err := os.WriteFile(filepath.Join(srcDir, "js", "entry.js"), []byte(strings.Repeat("// padding\n", 30)+`import { version } from "./core.js"; export const boot = "v2:" + version;`), 0o644); err != nil {
		t.Fatal(err)
	}
	outBuf.Reset()
	errBuf.Reset()
	resPrep := app.ExecuteConsole(context.Background(), console.RunRequest{
		Args:   []string{"assets:prepare", "--source_dir=" + srcDir, "--output_dir=" + outDir},
		Stdout: &outBuf,
		Stderr: &errBuf,
	})
	if resPrep.ExitCode != 0 {
		t.Fatalf("assets:prepare V2 failed (%d): %v / %s", resPrep.ExitCode, resPrep.Err, errBuf.String())
	}
	if app.AssetServer.ActiveSnapshot().ReleaseID == res1.Manifest.ReleaseID {
		t.Fatalf("expected active ReleaseID to advance after assets:prepare V2")
	}

	// Rollback via CLI to V1
	outBuf.Reset()
	errBuf.Reset()
	resRollback := app.ExecuteConsole(context.Background(), console.RunRequest{
		Args:   []string{"assets:rollback", "--output_dir=" + outDir, "--release_id=" + res1.Manifest.ReleaseID},
		Stdout: &outBuf,
		Stderr: &errBuf,
	})
	if resRollback.ExitCode != 0 {
		t.Fatalf("assets:rollback failed (%d): %v / %s", resRollback.ExitCode, resRollback.Err, errBuf.String())
	}
	if app.AssetServer.ActiveSnapshot().ReleaseID != res1.Manifest.ReleaseID {
		t.Fatalf("expected rollback to restore %q, got %q", res1.Manifest.ReleaseID, app.AssetServer.ActiveSnapshot().ReleaseID)
	}
}
