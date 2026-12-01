package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRawGoThemeCLIScaffoldInspectPackExportAndSelfTest(t *testing.T) {
	var out, errBuf bytes.Buffer

	// 1. Full end-to-end self-test (--self-test --json)
	if code := Run([]string{"theme", "--self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("rawgo theme --self-test exited %d: %s", code, errBuf.String())
	}
	var selfRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &selfRes); err != nil {
		t.Fatalf("unmarshal theme --self-test JSON: %v\n%s", err, out.String())
	}
	if selfRes["self_test"] != "PASS" || selfRes["sqlite_exported"] != true || selfRes["sidecar_overlay"] != true {
		t.Fatalf("unexpected self-test result: %+v", selfRes)
	}

	// 1b. Verify Tier 1 single-file Blade theme scaffold + inspect + .zip pack
	singleBlade := filepath.Join(t.TempDir(), "resources", "views", "layouts", "themes", "StudioSingle.blade.html")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"theme", "init", "--single-file", singleBlade}, &out, &errBuf); code != 0 {
		t.Fatalf("theme init --single-file exited %d: %s", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"theme", "inspect", "--json", singleBlade}, &out, &errBuf); code != 0 {
		t.Fatalf("theme inspect single-file exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"tier": "single-file"`) || !strings.Contains(out.String(), `"id": "studio-single"`) {
		t.Fatalf("unexpected single-file inspect report:\n%s", out.String())
	}
	singleZip := filepath.Join(t.TempDir(), "studio-single.zip")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"theme", "pack", "--out", singleZip, singleBlade}, &out, &errBuf); code != 0 {
		t.Fatalf("theme pack single-file exited %d: %s", code, errBuf.String())
	}

	// 2. Verify inspect rejects CSS exfiltration / low WCAG contrast
	badDir := filepath.Join(t.TempDir(), "bad-contrast-theme")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"theme", "init", badDir, "--id", "bad-contrast"}, &out, &errBuf); code != 0 {
		t.Fatalf("theme init exited %d: %s", code, errBuf.String())
	}
	// Corrupt contrast in theme.json (#e2e8f0 text on #ffffff background -> fails 4.5:1 AA)
	rawManifest, err := os.ReadFile(filepath.Join(badDir, "theme.json"))
	if err != nil {
		t.Fatal(err)
	}
	lowContrast := strings.ReplaceAll(string(rawManifest), `"#0f172a"`, `"#cbd5e1"`)
	if err := os.WriteFile(filepath.Join(badDir, "theme.json"), []byte(lowContrast), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"theme", "inspect", "--json", badDir}, &out, &errBuf); code == 0 {
		t.Fatalf("expected rawgo theme inspect to return non-zero on WCAG AA contrast failure")
	}
	if !strings.Contains(out.String(), `"wcag_aa_passes": false`) {
		t.Fatalf("expected wcag_aa_passes=false in inspect output: %s", out.String())
	}
}
