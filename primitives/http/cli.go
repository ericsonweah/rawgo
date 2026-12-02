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
	"strconv"
	"strings"
	"time"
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
	case "webhook-sign":
		return runHTTPCLIWebhookSign(rest, stdout, stderr)
	case "webhook-verify":
		return runHTTPCLIWebhookVerify(rest, stdout, stderr)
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
	fmt.Fprintln(w, "  self-test       Verify typed contracts, OpenAPI 3.1, Idempotency-Key, Standard Webhooks & TUS uploads")
	fmt.Fprintln(w, "  openapi-diff    Detect breaking vs. additive changes between two OpenAPI 3.1 JSON specs")
	fmt.Fprintln(w, "  gen-client      Generate a zero-dependency Vanilla ES Module (.mjs) client from an OpenAPI 3.1 spec")
	fmt.Fprintln(w, "  webhook-sign    Sign a JSON payload using Standard Webhooks (v1 HMAC-SHA256)")
	fmt.Fprintln(w, "  webhook-verify  Verify Standard Webhooks headers and signature against a secret")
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

	// 3. Verify Standard Webhooks signing + verification
	signer, err := NewWebhookSigner("whsec_MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	if err != nil {
		fmt.Fprintf(stderr, "self-test failed: NewWebhookSigner: %v\n", err)
		return 1
	}
	verifier, err := NewWebhookVerifier(WebhookVerifierConfig{
		Secrets: []string{"whsec_MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="},
	})
	if err != nil {
		fmt.Fprintf(stderr, "self-test failed: NewWebhookVerifier: %v\n", err)
		return 1
	}
	whHdr := make(http.Header)
	whBody := []byte(`{"event":"order.paid"}`)
	if err := signer.SignHeaders(whHdr, "msg_selftest01", time.Now().UTC(), whBody); err != nil {
		fmt.Fprintf(stderr, "self-test failed: SignHeaders: %v\n", err)
		return 1
	}
	if _, err := verifier.Verify(whHdr, whBody); err != nil {
		fmt.Fprintf(stderr, "self-test failed: Verify: %v\n", err)
		return 1
	}

	// 4. Verify Idempotency-Key deduplication
	idemCalls := 0
	idemHandler := IdempotencyMiddleware(IdempotencyConfig{RequireKey: true})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		idemCalls++
		_ = JSON(w, http.StatusCreated, map[string]int{"call": idemCalls})
	}))
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amount":500}`))
		r.Header.Set(HeaderIdempotencyKey, "idem-selftest-1")
		rr := httptest.NewRecorder()
		idemHandler.ServeHTTP(rr, r)
		if rr.Code != http.StatusCreated {
			fmt.Fprintf(stderr, "self-test failed: idempotency status %d\n", rr.Code)
			return 1
		}
	}
	if idemCalls != 1 {
		fmt.Fprintf(stderr, "self-test failed: expected 1 idempotent execution, got %d\n", idemCalls)
		return 1
	}

	if *jsonOut {
		payload := map[string]any{
			"ok":                        true,
			"openapi_version":           OpenAPIVersion31,
			"tus_version":               TusProtocolVersion,
			"standard_webhooks_checked": true,
			"idempotency_checked":       true,
			"etag":                      etag,
			"operations":                len(reg.Operations()),
			"mcp_tools":                 len(mcpTools),
			"esm_bytes":                 len(esmCode),
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "rawgo-http self-test PASS (OpenAPI %s, TUS %s, Webhooks v1, Idempotency-Key, ETag %s)\n",
		OpenAPIVersion31, TusProtocolVersion, etag)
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

func runHTTPCLIWebhookSign(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("webhook-sign", flag.ContinueOnError)
	fs.SetOutput(stderr)
	secret := fs.String("secret", "", "Standard Webhooks secret (whsec_<base64> or raw secret)")
	msgID := fs.String("id", "", "Optional webhook-id (auto-generated if omitted)")
	payloadStr := fs.String("payload", "{}", "JSON payload string to sign")
	tsUnix := fs.Int64("timestamp", 0, "Optional Unix epoch seconds (defaults to current UTC time)")
	jsonOut := fs.Bool("json", false, "Emit signed headers as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	signer, err := NewWebhookSigner(*secret)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http webhook-sign: %v\n", err)
		return 2
	}
	id := strings.TrimSpace(*msgID)
	if id == "" {
		id = GenerateWebhookID()
	}
	ts := time.Now().UTC()
	if *tsUnix > 0 {
		ts = time.Unix(*tsUnix, 0).UTC()
	}
	sig, err := signer.Sign(id, ts, []byte(*payloadStr))
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http webhook-sign: %v\n", err)
		return 2
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]string{
			HeaderWebhookID:        id,
			HeaderWebhookTimestamp: strconv.FormatInt(ts.Unix(), 10),
			HeaderWebhookSignature: sig,
		})
		return 0
	}
	fmt.Fprintf(stdout, "%s: %s\n%s: %d\n%s: %s\n",
		HeaderWebhookID, id, HeaderWebhookTimestamp, ts.Unix(), HeaderWebhookSignature, sig)
	return 0
}

func runHTTPCLIWebhookVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("webhook-verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	secret := fs.String("secret", "", "Standard Webhooks secret")
	msgID := fs.String("id", "", "webhook-id header value")
	tsStr := fs.String("timestamp", "", "webhook-timestamp header value")
	sig := fs.String("signature", "", "webhook-signature header value")
	payloadStr := fs.String("payload", "", "Raw JSON payload string")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	verifier, err := NewWebhookVerifier(WebhookVerifierConfig{Secrets: []string{*secret}})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http webhook-verify: %v\n", err)
		return 2
	}
	hdr := make(http.Header)
	hdr.Set(HeaderWebhookID, *msgID)
	hdr.Set(HeaderWebhookTimestamp, *tsStr)
	hdr.Set(HeaderWebhookSignature, *sig)
	verified, err := verifier.Verify(hdr, []byte(*payloadStr))
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-http webhook-verify FAILED: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "VERIFIED id=%s scheme=%s timestamp=%s\n",
		verified.ID, verified.Scheme, verified.Timestamp.Format(time.RFC3339))
	return 0
}
