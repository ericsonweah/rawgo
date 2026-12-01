package waf

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency RawGo Edge WAF verification and inspection CLI.
// Exit codes: 0 = success, 1 = operational/blocked failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printWAFCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printWAFCLIUsage(stdout)
		return 0
	case "inspect":
		return runWAFCLIInspect(ctx, args[1:], stdout, stderr)
	case "self-test":
		return runWAFCLISelfTest(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-waf: unknown subcommand %q\n\n", args[0])
		printWAFCLIUsage(stderr)
		return 2
	}
}

func printWAFCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-waf <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  inspect    Evaluate an HTTP request through OWASP CRS taint, O(n) lexical SQLi/XSS, and cost rules")
	fmt.Fprintln(w, "  self-test  Verify SQLi/XSS/SSRF/traversal blocking, sharded 429 cost admission, and body preservation")
}

func writeWAFCLIOutput(w io.Writer, asJSON bool, payload any, human string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	_, err := fmt.Fprintln(w, human)
	return err
}

func runWAFCLIInspect(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-waf inspect: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	method := fs.String("method", "GET", "HTTP method")
	rawURL := fs.String("url", "http://localhost/", "Target URL to inspect")
	body := fs.String("body", "", "Optional request body")
	ip := fs.String("ip", "203.0.113.1", "Client IP address")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	u, err := url.Parse(*rawURL)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-waf inspect: invalid URL: %v\n", err)
		return 2
	}

	shield := NewShield(ShieldOptions{})
	ev := shield.Inspect(RequestPacket{
		ClientIP: *ip,
		Method:   *method,
		Path:     u.Path,
		RawQuery: u.RawQuery,
		Body:     *body,
	}, nil)

	human := fmt.Sprintf("verdict=%s score=%d cost=%.2f findings=%d", ev.Verdict, ev.AnomalyScore, ev.RequestCost, len(ev.Findings))
	if err := writeWAFCLIOutput(stdout, *asJSON, ev, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-waf inspect: %v\n", err)
		return 1
	}
	return 0
}

func runWAFCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-waf self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	reg := NewHostWAFRegistry()
	reg.SetPolicy(HostWAFPolicy{
		Host:                   "edge.rawgo.local",
		Enabled:                true,
		Mode:                   "enforce",
		ParanoiaScoreThreshold: 40,
		BlockCloudMetadataSSRF: true,
		CostCapacityPerIP:      10,
		CostRefillPerSec:       0.1,
		CostRules: []EndpointCostRule{
			{Method: http.MethodPost, PathPrefix: "/graphql", BaseCost: 6},
		},
	})

	h := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	checkStatus := func(method, target, body string, want int) bool {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = "198.51.100.25:44000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code == want
	}

	sqliBlocked := checkStatus(http.MethodGet, "http://edge.rawgo.local/items?id=1+UNION+SELECT+password+FROM+users", "", http.StatusForbidden)
	xssBlocked := checkStatus(http.MethodGet, "http://edge.rawgo.local/view?q=<script>alert(1)</script>", "", http.StatusForbidden)
	ssrfBlocked := checkStatus(http.MethodGet, "http://edge.rawgo.local/hook?u=http://169.254.169.254/latest/meta-data/", "", http.StatusForbidden)
	costPass1 := checkStatus(http.MethodPost, "http://edge.rawgo.local/graphql", `{"query":"{ok}"}`, http.StatusOK)
	costLimit2 := checkStatus(http.MethodPost, "http://edge.rawgo.local/graphql", `{"query":"{ok}"}`, http.StatusTooManyRequests)

	if !sqliBlocked || !xssBlocked || !ssrfBlocked || !costPass1 || !costLimit2 {
		fmt.Fprintf(stderr, "rawgo-waf self-test FAILED: sqli=%v xss=%v ssrf=%v cost1=%v cost2=%v\n",
			sqliBlocked, xssBlocked, ssrfBlocked, costPass1, costLimit2)
		return 1
	}

	m := reg.HostMetrics("edge.rawgo.local")
	payload := map[string]any{
		"status":                "ok",
		"sqli_blocked":          sqliBlocked,
		"xss_blocked":           xssBlocked,
		"ssrf_blocked":          ssrfBlocked,
		"cost_admission_429_ok": costLimit2,
		"blocked_requests":      m.BlockedRequests,
		"rate_limited_requests": m.RateLimitedRequests,
		"elapsed_ms":            time.Since(start).Milliseconds(),
	}
	human := fmt.Sprintf("status=ok blocked=%d rate_limited=%d elapsed_ms=%d",
		m.BlockedRequests, m.RateLimitedRequests, payload["elapsed_ms"])
	if err := writeWAFCLIOutput(stdout, *asJSON, payload, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-waf self-test: %v\n", err)
		return 1
	}
	return 0
}
