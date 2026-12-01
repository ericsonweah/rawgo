package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAPICLI(t *testing.T) {
	var outBuf, errBuf bytes.Buffer
	if code := Run([]string{"openapi", "--self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo openapi --self-test --json failed (code %d): %s", code, errBuf.String())
	}
	var report map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON from rawgo openapi --self-test: %v\n%s", err, outBuf.String())
	}
	if report["ok"] != true || report["openapi_version"] != "3.1.0" {
		t.Fatalf("unexpected self-test report: %+v", report)
	}

	tmp := t.TempDir()
	v1Path := filepath.Join(tmp, "v1.json")
	v2Path := filepath.Join(tmp, "v2.json")
	sdkPath := filepath.Join(tmp, "client.mjs")

	v1Spec := `{
  "openapi": "3.1.0",
  "info": {"title": "Test", "version": "1.0.0"},
  "paths": {
    "/v1/widgets": {
      "get": {
        "operationId": "listWidgets",
        "responses": {"200": {"description": "OK"}}
      }
    }
  }
}`
	v2Spec := `{
  "openapi": "3.1.0",
  "info": {"title": "Test", "version": "2.0.0"},
  "paths": {}
}`
	if err := os.WriteFile(v1Path, []byte(v1Spec), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Path, []byte(v2Spec), 0o644); err != nil {
		t.Fatal(err)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"openapi", "diff", "--old", v1Path, "--new", v2Path, "--fail-on-breaking", "--json"}, &outBuf, &errBuf); code != 1 {
		t.Fatalf("expected exit code 1 on breaking diff, got %d (%s)", code, errBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"openapi", "gen-client", "--spec", v1Path, "--out", sdkPath, "--class", "WidgetClient"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo openapi gen-client failed (code %d): %s", code, errBuf.String())
	}
	sdkBytes, err := os.ReadFile(sdkPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sdkBytes), "export class WidgetClient") || !strings.Contains(string(sdkBytes), "async listWidgets(") {
		t.Fatalf("unexpected generated client:\n%s", string(sdkBytes))
	}
}
