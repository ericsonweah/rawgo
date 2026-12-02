package jwt

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-jwt CLI.
// Exit codes: 0 = success, 1 = runtime/verification failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printJWTCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printJWTCLIUsage(stdout)
		return 0
	case "self-test":
		return runJWTCLISelfTest(ctx, args[1:], stdout, stderr)
	case "inspect":
		return runJWTCLIInspect(ctx, args[1:], stdout, stderr)
	case "thumbprint":
		return runJWTCLIThumbprint(ctx, args[1:], stdout, stderr)
	case "bench":
		return runJWTCLIBench(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt: unknown subcommand %q\n", sub)
		printJWTCLIUsage(stderr)
		return 2
	}
}

func printJWTCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-jwt <self-test|inspect|thumbprint|bench> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test   [--json]                           Verify RotatingKeySet, RFC 9449 DPoP PoP, and RFC 8693 Token Exchange")
	_, _ = fmt.Fprintln(w, "  inspect     --token <jwt> [--json]             Decode JWT header & claims with strict RFC 7519 parse limits")
	_, _ = fmt.Fprintln(w, "  thumbprint  --jwk <json-or-file> [--json]      Compute canonical RFC 7638 SHA-256 JWK thumbprint")
	_, _ = fmt.Fprintln(w, "  bench       [--ops 10000] [--alg EdDSA] [--json] Measure JWT Sign + Verify throughput")
}

func runJWTCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	k1, err := GenerateKey("bootstrap-ed", EdDSA)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: GenerateKey: %v\n", err)
		return 1
	}
	tp, err := k1.Thumbprint()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: Thumbprint: %v\n", err)
		return 1
	}
	k1.KID = tp

	ring, err := NewKeyRing(k1)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: NewKeyRing: %v\n", err)
		return 1
	}
	mgr, err := NewManager(ManagerConfig{
		KeyRing:           ring,
		Issuer:            "https://auth.rawgo.internal",
		Audience:          "api://gateway",
		AccessTTL:         15 * time.Minute,
		AllowedAlgorithms: []Algorithm{EdDSA},
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: NewManager: %v\n", err)
		return 1
	}

	subjTok, _, err := mgr.IssueAccessToken("user:alice", func(c *Claims) {
		c.Scopes = []string{"orders:read", "orders:write", "profile:read"}
		c.MayAct = &MayActClaim{Subject: "svc:checkout-agent"}
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: IssueAccessToken: %v\n", err)
		return 1
	}

	actorTok, _, err := mgr.IssueAccessToken("svc:checkout-agent", nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: actor IssueAccessToken: %v\n", err)
		return 1
	}

	holderKey, err := GenerateKey("holder-1", ES256)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: holder key: %v\n", err)
	}
	holderPubJWK, err := holderKey.PublicJWK()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: holder PublicJWK: %v\n", err)
		return 1
	}

	// Verify scope escalation is rejected.
	if _, escErr := mgr.ExchangeToken(ctx, TokenExchangeRequest{
		SubjectToken:    subjTok,
		ActorToken:      actorTok,
		RequestedScopes: []string{"admin:root"},
	}); escErr != ErrScopeEscalation {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: expected ErrScopeEscalation, got %v\n", escErr)
		return 1
	}

	// Perform valid RFC 8693 Token Exchange with DPoP holder key binding.
	exResp, err := mgr.ExchangeToken(ctx, TokenExchangeRequest{
		SubjectToken:    subjTok,
		ActorToken:      actorTok,
		TargetAudience:  []string{"api://ledger"},
		RequestedScopes: []string{"orders:read"},
		RequestedTTL:    2 * time.Minute,
		HolderPublicJWK: &holderPubJWK,
	})
	if err != nil || exResp.TokenType != "DPoP" || exResp.Claims.Actor == nil || exResp.Claims.Actor.Depth() != 1 {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: ExchangeToken failed resp=%+v err=%v\n", exResp, err)
		return 1
	}

	// Verify DPoP Proof-of-Possession on the exchanged token.
	now := time.Now().UTC()
	proof, err := CreatePoPProof(holderKey, "POST", "https://ledger.internal/charge", exResp.AccessToken, now)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: CreatePoPProof: %v\n", err)
		return 1
	}
	popPol := mgr.AccessPolicy()
	popPol.Audience = "api://ledger"
	popPol.Now = func() time.Time { return now }
	replayGuard := NewPoPReplayGuard(64)
	if _, err := VerifyPoPBoundToken(ctx, ring, popPol, PoPVerificationRequest{
		AccessToken: exResp.AccessToken,
		ProofJWT:    proof,
		HTTPMethod:  "POST",
		HTTPURI:     "https://ledger.internal/charge",
		ReplayGuard: replayGuard,
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt self-test: VerifyPoPBoundToken: %v\n", err)
		return 1
	}

	out := map[string]any{
		"ok":                  true,
		"kid":                 tp,
		"token_exchange_ok":   true,
		"dpop_pop_verified":   true,
		"attenuated_scope":    exResp.Scope,
		"delegation_depth":    exResp.Claims.Actor.Depth(),
		"duration_ms":         time.Since(start).Milliseconds(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(out)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-jwt self-test OK (%dms): EdDSA + RFC7638 thumbprint + RFC8693 token exchange + RFC9449 DPoP verified\n",
		out["duration_ms"])
	return 0
}

func runJWTCLIInspect(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	token := fs.String("token", "", "Compact JWS token string")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	tok := strings.TrimSpace(*token)
	if tok == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-jwt inspect: --token is required")
		return 2
	}

	unv, err := InspectUnverified[Claims](tok)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt inspect: %v\n", err)
		return 1
	}
	hdr := unv.UnverifiedHeader()
	claims := unv.UnverifiedClaims()
	actDepth := 0
	if claims.Actor != nil {
		actDepth = claims.Actor.Depth()
	}
	res := map[string]any{
		"ok":         true,
		"header":     hdr,
		"claims":     unv.UnverifiedRawClaims(),
		"act_depth":  actDepth,
		"has_pop":    claims.Confirmation != nil,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(res)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "alg=%s kid=%s sub=%s iss=%s act_depth=%d has_pop=%v\n",
		hdr.Alg, hdr.KID, claims.Subject, claims.Issuer, actDepth, claims.Confirmation != nil)
	return 0
}

func runJWTCLIThumbprint(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("thumbprint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jwkInput := fs.String("jwk", "", "JWK JSON literal or path to JWK file")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	raw := strings.TrimSpace(*jwkInput)
	if raw == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-jwt thumbprint: --jwk is required")
		return 2
	}
	var data []byte
	if strings.HasPrefix(raw, "{") {
		data = []byte(raw)
	} else {
		b, err := os.ReadFile(raw)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-jwt thumbprint: %v\n", err)
			return 1
		}
		data = b
	}
	var jwk JWK
	if err := json.Unmarshal(data, &jwk); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt thumbprint: decode JWK: %v\n", err)
		return 1
	}
	tp, err := jwk.Thumbprint()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt thumbprint: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": true, "kty": jwk.Kty, "thumbprint": tp})
		return 0
	}
	_, _ = fmt.Fprintln(stdout, tp)
	return 0
}

func runJWTCLIBench(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ops := fs.Int("ops", 5000, "Sign + Verify roundtrips")
	algStr := fs.String("alg", "EdDSA", "Signing algorithm (EdDSA | ES256 | HS256)")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *ops <= 0 {
		*ops = 5000
	}

	var alg Algorithm
	switch strings.ToUpper(strings.TrimSpace(*algStr)) {
	case "EDDSA":
		alg = EdDSA
	case "ES256":
		alg = ES256
	case "HS256":
		alg = HS256
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt bench: unsupported --alg %q\n", *algStr)
		return 2
	}

	var key *Key
	var err error
	if alg == HS256 {
		key, err = NewHMACKey("bench-hs256", HS256, []byte("0123456789abcdef0123456789abcdef"))
	} else {
		key, err = GenerateKey("bench-key", alg)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-jwt bench: key init: %v\n", err)
		return 1
	}

	now := time.Now().UTC().Truncate(time.Second)
	sample := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    "https://auth.rawgo.dev",
			Subject:   "user:bench",
			Audience:  ClaimStrings{"api://bench"},
			IssuedAt:  NewNumericDate(now),
			ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
			Purpose:   PurposeAccess,
		},
		Scopes: []string{"read", "write"},
	}
	pol := NewAccessTokenPolicy("https://auth.rawgo.dev", "api://bench", alg)
	pol.Now = func() time.Time { return now }

	start := time.Now()
	for i := 0; i < *ops; i++ {
		if ctx.Err() != nil {
			return 1
		}
		tok, sErr := Sign(sample, key)
		if sErr != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-jwt bench sign: %v\n", sErr)
			return 1
		}
		if _, vErr := VerifyWithKey[Claims](tok, key, pol); vErr != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-jwt bench verify: %v\n", vErr)
			return 1
		}
	}
	elapsed := time.Since(start)
	if elapsed <= 0 {
		elapsed = time.Nanosecond
	}
	opsPerSec := float64(*ops) / elapsed.Seconds()
	out := map[string]any{
		"ok":          true,
		"alg":         string(alg),
		"ops":         *ops,
		"elapsed_ms":  elapsed.Milliseconds(),
		"ops_per_sec": opsPerSec,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(out)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-jwt bench (%s): %.0f sign+verify/sec (%d ops in %dms)\n",
		alg, opsPerSec, *ops, elapsed.Milliseconds())
	return 0
}
