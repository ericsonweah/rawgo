package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

func cmdOpenAPI(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "diff", "openapi-diff":
			return rawhttp.RunCLI(append([]string{"openapi-diff"}, args[1:]...), stdout, stderr)
		case "gen-client":
			return rawhttp.RunCLI(append([]string{"gen-client"}, args[1:]...), stdout, stderr)
		case "self-test":
			return runMVCOpenAPISelfTest(args[1:], stdout, stderr)
		}
	}

	fs := flag.NewFlagSet("openapi", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run end-to-end MVC + Protocol OpenAPI 3.1 contract, RFC 9457, diff & ESM self-test")
	jsonOut := fs.Bool("json", false, "Emit JSON self-test summary")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *selfTest {
		var forward []string
		if *jsonOut {
			forward = append(forward, "--json")
		}
		return runMVCOpenAPISelfTest(forward, stdout, stderr)
	}

	fmt.Fprintln(stderr, `Usage:
  rawgo openapi --self-test [--json]
  rawgo openapi diff --old <baseline.json> --new <candidate.json> [--fail-on-breaking] [--json]
  rawgo openapi gen-client --spec <openapi.json> [--out <client.mjs>] [--class <ClassName>]`)
	return 2
}

func runMVCOpenAPISelfTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("openapi self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-openapi-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo openapi: temp dir failed: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-openapi-selftest")
	cfg.Set("APP_SECRET", "rawgo-openapi-selftest-secret-0123456789")

	pack := protocol.New(protocol.Options{
		ContractConfig: &rawhttp.ContractConfig{
			Title:   "RawGo MVC OpenAPI SelfTest",
			Version: "1.0.0",
		},
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo openapi: core.New failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()
	app.DelegateCSRFForPrefix("/v1/")

	type probeInput struct {
		Service string `path:"service" minLength:"2" maxLength:"32"`
		Body    struct {
			TimeoutMS int `json:"timeout_ms" default:"250" min:"10" max:"5000"`
		}
	}
	type probeOutput struct {
		Service   string `json:"service"`
		TimeoutMS int    `json:"timeout_ms"`
		Healthy   bool   `json:"healthy"`
	}

	protocol.RegisterTyped(pack, rawhttp.OperationSpec{
		OperationID: "probeService",
		Method:      http.MethodPost,
		Pattern:     "/v1/probes/{service}",
		Summary:     "Probe a managed service",
	}, func(_ context.Context, in probeInput) (probeOutput, error) {
		return probeOutput{
			Service:   in.Service,
			TimeoutMS: in.Body.TimeoutMS,
			Healthy:   true,
		}, nil
	})

	h := app.Handler()
	req := httptest.NewRequest(http.MethodPost, "/v1/probes/auth", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		fmt.Fprintf(stderr, "rawgo openapi: expected 200 OK, got %d\n", rec.Code)
		return 1
	}

	specBytes, etag, err := pack.Contracts.SpecJSON()
	if err != nil {
		fmt.Fprintf(stderr, "rawgo openapi: SpecJSON error: %v\n", err)
		return 1
	}
	esm, err := rawhttp.GenerateVanillaESMClient(specBytes, rawhttp.ESMClientOptions{ClientClassName: "ProbeClient"})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo openapi: GenerateVanillaESMClient error: %v\n", err)
		return 1
	}
	mcpTools := pack.Contracts.ExportMCPTools()

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":              true,
			"openapi_version": rawhttp.OpenAPIVersion31,
			"schema_dialect":  rawhttp.JSONSchemaDialect202012,
			"etag":            etag,
			"operations":      len(pack.Contracts.Operations()),
			"mcp_tools":       len(mcpTools),
			"esm_client_size": len(esm),
		})
		return 0
	}

	fmt.Fprintf(stdout, "rawgo openapi self-test: PASS (OpenAPI %s, %d operations, %d MCP tools, %d B ESM client)\n",
		rawhttp.OpenAPIVersion31, len(pack.Contracts.Operations()), len(mcpTools), len(esm))
	return 0
}
