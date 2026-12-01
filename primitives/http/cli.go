package rawhttp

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
)

// RunCLI executes the standalone CGO_ENABLED=0 rawgo-http CLI with deterministic exit codes:
//   - 0: success / no breaking API changes
//   - 1: breaking API changes detected when --fail-on-breaking is set, or self-test failure
//   - 2: CLI flag/input usage error
func RunCLI(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printHTTPCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	rest := args[1:]
	switch sub {
	case "-h", "--help", "help":
		printHTTPCLIUsage(stdout)
		return 0
	case "self-test":
		return runHTTPCLISelfTest(rest, stdout, stderr)
	case "openapi-diff", "diff":
		return runHTTPCLIDiff(rest, stdout, stderr)
	case "gen-client":
		return runHTTPCLIGenClient(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-http: unknown subcommand %q\n", sub)
		printHTTPCLIUsage(stderr)
		return 2
	}
}

func printHTTPCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-http <command> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test     Verify typed HTTP contract binding, RFC 9457 validation, OpenAPI 3.1 & diff engine")
	fmt.Fprintln(w, "  openapi-diff  Detect breaking vs. additive changes between two OpenAPI 3.1 JSON specs")
	fmt.Fprintln(w, "  gen-client    Generate a zero-dependency Vanilla ES Module (.mjs) client from an OpenAPI 3.1 spec")
}

func runHTTPCLISelfTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	type selfTestInput struct {
		ID   string `path:"id" format:"uuid"`
		Body struct {
			Name string `json:"name" required:"true" minLength:"2"`
		}
	}
	type selfTestOutput struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}

	reg := NewContractRegistry(ContractConfig{
		Title:   "SelfTest API",
		Version: "1.0.0",
	})
	router := NewRouter()
	RegisterTyped(reg, router, OperationSpec{
		OperationID:   "updateItem",
		Method:        http.MethodPost,
		Pattern:       "/v1/items/{id}",
		Summary:       "Update an item",
		SuccessStatus: http.StatusOK,
	}, func(_ context.Context, in selfTestInput) (selfTestOutput, error) {
		return selfTestOutput{ID: in.ID, Name: in.Body.Name}, nil
	})

	// 1. Valid call
	reqOK := httptest.NewRequest(http.MethodPost, "/v1/items/550e8400-e29b-41d4-a716-446655440000", strings.NewReader(`{"name":"bolt"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	recOK := httptest.NewRecorder()
	router.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		fmt.Fprintf(stderr, "self-test failed: expected 200 OK, got %d\n", recOK.Code)
		return 1
	}

	// 2. RFC 9457 422 validation failure
	reqBad := httptest.NewRequest(http.MethodPost, "/v1/items/not-a-uuid", strings.NewReader(`{"name":"x"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnprocessableEntity {
		fmt.Fprintf(stderr, "self-test failed: expected 422, got %d\n", recBad.Code)
		return 1
	}

	specBytes, etag, err := reg.SpecJSON()
	if err != nil || len(specBytes) == 0 || etag == "" {
		fmt.Fprintf(stderr, "self-test failed: spec build error: %v\n", err)
		return 1
	}

	esmCode, err := GenerateVanillaESMClient(specBytes, ESMClientOptions{ClientClassName: "SelfTestClient"})
	if err != nil || !strings.Contains(esmCode, "export class SelfTestClient") {
		fmt.Fprintf(stderr, "self-test failed: ESM client generation error: %v\n", err)
		return 1
	}
	mcpTools := reg.ExportMCPTools()
	if len(mcpTools) != 1 {
		fmt.Fprintf(stderr, "self-test failed: expected 1 MCP tool, got %d\n", len(mcpTools))
		return 1
	}

	if *jsonOut {
		payload := map[string]any{
			"ok":              true,
			"openapi_version": OpenAPIVersion31,
			"etag":            etag,
			"operations":      len(reg.Operations()),
			"mcp_tools":       len(mcpTools),
			"esm_bytes":       len(esmCode),
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "rawgo-http self-test PASS (OpenAPI %s, ETag %s, %d MCP tool, %d B ESM client)\n",
		OpenAPIVersion31, etag, len(mcpTools), len(esmCode))
	return 0
}

func runHTTPCLIDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("openapi-diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	oldPath := fs.String("old", "", "Path to baseline OpenAPI 3.1 JSON file")
	newPath := fs.String("new", "", "Path to candidate OpenAPI 3.1 JSON file")
	failOnBreaking := fs.Bool("fail-on-breaking", false, "Exit with code 1 if breaking changes are detected")
	jsonOut := fs.Bool("json", false, "Emit JSON diff report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*oldPath) == "" || strings.TrimSpace(*newPath) == "" {
		fmt.Fprintln(stderr, "rawgo-http openapi-diff: both --old and --new file paths are required")
		return 2
	}

	oldBytes, err := os.ReadFile(*oldPath)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http openapi-diff: read --old: %v\n", err)
		return 2
	}
	newBytes, err := os.ReadFile(*newPath)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http openapi-diff: read --new: %v\n", err)
		return 2
	}

	report, err := DiffOpenAPISpecs(oldBytes, newBytes)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http openapi-diff: %v\n", err)
		return 2
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "OpenAPI Diff (%s -> %s): bump=%s breaking=%d non_breaking=%d\n",
			report.OldVersion, report.NewVersion, report.RecommendedBump, report.BreakingCount, report.NonBreakingCount)
		for _, ch := range report.Changes {
			tag := "NON-BREAKING"
			if ch.Breaking {
				tag = "BREAKING"
			}
			fmt.Fprintf(stdout, "  [%s] %s %s %s (%s): %s\n",
				tag, ch.Kind, ch.Method, ch.Path, ch.Location, ch.Detail)
		}
	}

	if *failOnBreaking && report.HasBreakingChanges {
		return 1
	}
	return 0
}

func runHTTPCLIGenClient(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gen-client", flag.ContinueOnError)
	fs.SetOutput(stderr)
	specPath := fs.String("spec", "", "Path to OpenAPI 3.1 JSON specification")
	outPath := fs.String("out", "", "Optional output .mjs file path (writes to stdout if omitted)")
	className := fs.String("class", "RawGoAPIClient", "Exported ES Module client class name")
	baseURL := fs.String("base-url", "", "Default baseUrl for generated client")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*specPath) == "" {
		fmt.Fprintln(stderr, "rawgo-http gen-client: --spec path is required")
		return 2
	}
	specBytes, err := os.ReadFile(*specPath)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http gen-client: read --spec: %v\n", err)
		return 2
	}
	code, err := GenerateVanillaESMClient(specBytes, ESMClientOptions{
		ClientClassName: *className,
		DefaultBaseURL:  *baseURL,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http gen-client: %v\n", err)
		return 2
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(*outPath, []byte(code), 0o644); err != nil {
			fmt.Fprintf(stderr, "rawgo-http gen-client: write --out: %v\n", err)
			return 2
		}
		return 0
	}
	_, _ = io.WriteString(stdout, code)
	return 0
}
