package security

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"time"
)

type securitySelfTestReport struct {
	OK        bool            `json:"ok"`
	Primitive string          `json:"primitive"`
	Checks    map[string]bool `json:"checks"`
	Error     string          `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-security CLI with deterministic exit codes
// (0 = success, 1 = check/runtime failure, 2 = invalid usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printSecurityUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printSecurityUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, "rawgo-security v0.4.0")
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit machine-readable JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			_, _ = fmt.Fprintf(stderr, "rawgo-security self-test: unexpected arguments %v\n", fs.Args())
			return 2
		}
		rep := runSecuritySelfTest(ctx)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			_ = enc.Encode(rep)
		} else if rep.OK {
			_, _ = fmt.Fprintf(stdout, "rawgo-security self-test: ok (%d checks passed)\n", len(rep.Checks))
		} else {
			_, _ = fmt.Fprintf(stderr, "rawgo-security self-test failed: %s\n", rep.Error)
		}
		if !rep.OK {
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-security: unknown subcommand %q\n", args[0])
		printSecurityUsage(stderr)
		return 2
	}
}

func printSecurityUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-security <command> [flags]")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify CSRF, RateLimiter, JWT, AhoScanner, and ZeroTrustEgressGuard")
	_, _ = fmt.Fprintln(w, "  version              Print version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help")
}

func runSecuritySelfTest(ctx context.Context) securitySelfTestReport {
	checks := make(map[string]bool, 5)
	fail := func(err error) securitySelfTestReport {
		return securitySelfTestReport{
			OK:        false,
			Primitive: "security",
			Checks:    checks,
			Error:     err.Error(),
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	// 1. CSRFProtector + stack-buffered Mask/Unmask
	csrf, err := NewCSRFProtector(CSRFOptions{
		Secret: []byte("rawgo-security-selftest-csrf-key"),
	})
	if err != nil {
		return fail(fmt.Errorf("csrf init: %w", err))
	}
	var rawTok, maskedTok string
	rec := httptest.NewRecorder()
	csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawTok = CSRFTokenFromContext(r.Context())
		maskedTok = MaskedCSRFTokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rawTok == "" || maskedTok == "" || UnmaskCSRFToken(maskedTok) != rawTok || !csrf.VerifyTokens(rawTok, maskedTok) {
		return fail(fmt.Errorf("csrf token mask/verify mismatch"))
	}
	checks["csrf"] = true

	// 2. Striped RateLimiter
	rl := NewRateLimiter(2, time.Minute, 128)
	ok1, _, _ := rl.Allow("198.51.100.42")
	ok2, _, _ := rl.Allow("198.51.100.42")
	ok3, _, _ := rl.Allow("198.51.100.42")
	if !ok1 || !ok2 || ok3 {
		return fail(fmt.Errorf("striped rate limiter unexpected sequence: %v %v %v", ok1, ok2, ok3))
	}
	checks["rate_limiter"] = true

	// 3. JWT sign/verify
	now := time.Now().UTC()
	jwtKey, err := NewHMACKey("selftest-k1", AlgHS256, []byte("rawgo-security-selftest-jwt-hmac-key"))
	if err != nil {
		return fail(fmt.Errorf("jwt key: %w", err))
	}
	ring := NewKeyRing(jwtKey)
	signedJWT, err := SignJWT(RegisteredClaims{
		Issuer:    "rawgo-security",
		Subject:   "svc-selftest",
		Audience:  ClaimStrings{"api"},
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(5 * time.Minute).Unix(),
	}, jwtKey)
	if err != nil {
		return fail(fmt.Errorf("jwt sign: %w", err))
	}
	verified, _, err := VerifyJWT[RegisteredClaims](signedJWT, ring, VerifyOptions{
		Now:      func() time.Time { return now },
		Issuer:   "rawgo-security",
		Audience: "api",
	})
	if err != nil || verified == nil || verified.Subject != "svc-selftest" {
		return fail(fmt.Errorf("jwt verify failed: %v", err))
	}
	checks["jwt"] = true

	// 4. AhoScanner WAF matching
	scanRep, err := ScanPayloadAhoCorasickSignatures(
		[]string{"<script>", "UNION SELECT", "../"},
		"GET /items?q=1%20UNION SELECT%20password&next=../admin",
	)
	if err != nil || !scanRep.Blocked || scanRep.TotalHits < 2 {
		return fail(fmt.Errorf("aho scanner unexpected report: %+v, err=%v", scanRep, err))
	}
	checks["aho_scanner"] = true

	// 5. ZeroTrustEgressGuard
	egress := NewZeroTrustEgressRegistry()
	if _, err := egress.SetPolicy(HostEgressFirewallPolicy{
		ScopeID:              "prod",
		Enabled:              true,
		Mode:                 "enforce",
		AllowedDomains:       []string{"api.example.com"},
		AllowedPorts:         []int{443},
		BlockPrivateMetadata: true,
	}); err != nil {
		return fail(fmt.Errorf("egress policy: %w", err))
	}
	allowDec := egress.EvaluateDestination(ctx, "prod", "https://api.example.com/v1/ping", false)
	blockDec := egress.EvaluateDestination(ctx, "prod", "http://169.254.169.254/latest/meta-data/", false)
	if !allowDec.Allowed || blockDec.Allowed {
		return fail(fmt.Errorf("egress decisions unexpected: allow=%v block=%v", allowDec.Allowed, blockDec.Allowed))
	}
	checks["zero_trust_egress"] = true

	return securitySelfTestReport{
		OK:        true,
		Primitive: "security",
		Checks:    checks,
	}
}
