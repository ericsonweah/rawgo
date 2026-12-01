package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

type cliEchoInput struct {
	Message string `json:"message" mcp:"required"`
}

type cliEchoOutput struct {
	Echoed string `json:"echoed" mcp:"required"`
}

// CLITokenOutput describes a minted or attenuated capability token returned by rawgo-mcp.
type CLITokenOutput struct {
	TokenID                    string                `json:"tokenId"`
	ParentID                   string                `json:"parentId,omitempty"`
	Principal                  string                `json:"principal,omitempty"`
	IssuedAtUnix               int64                 `json:"issuedAtUnix"`
	ExpiresAtUnix              int64                 `json:"expiresAtUnix"`
	AllowedTools               []string              `json:"allowedTools"`
	AllowedResourceURIPrefixes []string              `json:"allowedResourceURIPrefixes"`
	MaxCalls                   int                   `json:"maxCalls"`
	Lineage                    []CapabilityBudgetHop `json:"lineage,omitempty"`
	Encoded                    string                `json:"encoded"`
	EncodedBearer              string                `json:"encoded_bearer"`
}

// CLIInspectOutput describes decoded and optionally verified capability token metadata.
type CLIInspectOutput struct {
	Token             *CapabilityToken `json:"token"`
	SignatureChecked  bool             `json:"signatureChecked"`
	SignatureValid    bool             `json:"signatureValid"`
	Expired           bool             `json:"expired"`
	VerificationError string           `json:"verificationError,omitempty"`
}

// CLISelfTestReport summarizes an end-to-end capability, revocation, and bulkhead self-test.
type CLISelfTestReport struct {
	Status              string   `json:"status"`
	ProtocolVersion     string   `json:"protocolVersion"`
	AttenuatedTools     []string `json:"attenuatedTools"`
	RootBudgetConsumed  int      `json:"rootBudgetConsumed"`
	LineageRevocationOK bool     `json:"lineageRevocationOk"`
	BulkheadRejectedOK  bool     `json:"bulkheadRejectedOk"`
	ElapsedMillis       int64    `json:"elapsedMillis"`
}

// RunCLI executes the standalone zero-dependency MCP capability and verification CLI.
// Exit codes: 0 = success, 1 = operational/verification failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printMCPCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printMCPCLIUsage(stdout)
		return 0
	case "mint-token", "mint-capability":
		return runMCPCLIMintToken(ctx, args[1:], stdout, stderr)
	case "attenuate-token", "attenuate-capability":
		return runMCPCLIAttenuateToken(ctx, args[1:], stdout, stderr)
	case "inspect-token", "inspect-capability":
		return runMCPCLIInspectToken(ctx, args[1:], stdout, stderr)
	case "self-test":
		return runMCPCLISelfTest(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-mcp: unknown subcommand %q\n\n", sub)
		printMCPCLIUsage(stderr)
		return 2
	}
}

func printMCPCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-mcp <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  mint-token       Mint an HMAC-SHA256 capability token scoping tools, resources, and call budgets")
	fmt.Fprintln(w, "  attenuate-token  Derive a strictly narrower child capability token with lineage budget tracking")
	fmt.Fprintln(w, "  inspect-token    Decode and optionally verify an encoded MCP capability token")
	fmt.Fprintln(w, "  self-test        Run end-to-end capability attenuation, lineage revocation, and bulkhead verification")
}

func writeMCPCLIOutput(w io.Writer, asJSON bool, payload any, human string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	_, err := fmt.Fprintln(w, human)
	return err
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func resolveCLISecret(flagSecret string) []byte {
	s := strings.TrimSpace(flagSecret)
	if s == "" {
		s = strings.TrimSpace(os.Getenv("RAWGO_MCP_SECRET"))
	}
	if s == "" {
		return nil
	}
	return []byte(s)
}

func runMCPCLIMintToken(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp mint-token: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("mint-token", flag.ContinueOnError)
	fs.SetOutput(stderr)
	secretFlag := fs.String("secret", "", "HMAC-SHA256 signing secret (or RAWGO_MCP_SECRET)")
	tokenID := fs.String("token-id", "", "Optional explicit token identifier")
	principal := fs.String("principal", "", "Caller principal identifier")
	toolsCSV := fs.String("tools", "", "Comma-separated allowed tool names (or '*')")
	resourcesCSV := fs.String("resources", "", "Comma-separated allowed resource URI prefixes (or '*')")
	maxCalls := fs.Int("max-calls", 16, "Maximum cumulative tool invocations allowed")
	ttl := fs.Duration("ttl", 15*time.Minute, "Token time-to-live (e.g. 15m, 1h)")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	secret := resolveCLISecret(*secretFlag)
	if len(secret) == 0 {
		fmt.Fprintln(stderr, "rawgo-mcp mint-token: --secret or RAWGO_MCP_SECRET is required")
		return 2
	}
	if *ttl <= 0 {
		fmt.Fprintln(stderr, "rawgo-mcp mint-token: --ttl must be positive")
		return 2
	}

	now := time.Now()
	tok, err := NewCapabilityToken(secret, CapabilityToken{
		TokenID:                    *tokenID,
		Principal:                  *principal,
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              now.Add(*ttl).Unix(),
		AllowedTools:               splitCSV(*toolsCSV),
		AllowedResourceURIPrefixes: splitCSV(*resourcesCSV),
		MaxCalls:                   *maxCalls,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp mint-token: %v\n", err)
		return 1
	}
	encoded, err := tok.Encode()
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp mint-token: %v\n", err)
		return 1
	}

	out := CLITokenOutput{
		TokenID:                    tok.TokenID,
		Principal:                  tok.Principal,
		IssuedAtUnix:               tok.IssuedAtUnix,
		ExpiresAtUnix:              tok.ExpiresAtUnix,
		AllowedTools:               tok.AllowedTools,
		AllowedResourceURIPrefixes: tok.AllowedResourceURIPrefixes,
		MaxCalls:                   tok.MaxCalls,
		Encoded:                    encoded,
		EncodedBearer:              encoded,
	}
	human := fmt.Sprintf("token_id=%s principal=%q max_calls=%d expires_unix=%d token=%s",
		out.TokenID, out.Principal, out.MaxCalls, out.ExpiresAtUnix, out.Encoded)
	if err := writeMCPCLIOutput(stdout, *asJSON, out, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp mint-token: %v\n", err)
		return 1
	}
	return 0
}

func runMCPCLIAttenuateToken(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp attenuate-token: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("attenuate-token", flag.ContinueOnError)
	fs.SetOutput(stderr)
	secretFlag := fs.String("secret", "", "HMAC-SHA256 signing secret (or RAWGO_MCP_SECRET)")
	parentRaw := fs.String("parent", "", "Encoded parent capability token")
	tokenID := fs.String("token-id", "", "Optional explicit child token identifier")
	principal := fs.String("principal", "", "Optional narrowed principal identifier")
	toolsCSV := fs.String("tools", "", "Comma-separated narrowed tool names")
	resourcesCSV := fs.String("resources", "", "Comma-separated narrowed resource URI prefixes")
	maxCalls := fs.Int("max-calls", -1, "Narrowed MaxCalls budget (defaults to parent MaxCalls)")
	ttl := fs.Duration("ttl", 0, "Optional shorter TTL (defaults to parent ExpiresAtUnix)")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	secret := resolveCLISecret(*secretFlag)
	if len(secret) == 0 {
		fmt.Fprintln(stderr, "rawgo-mcp attenuate-token: --secret or RAWGO_MCP_SECRET is required")
		return 2
	}
	if strings.TrimSpace(*parentRaw) == "" {
		fmt.Fprintln(stderr, "rawgo-mcp attenuate-token: --parent is required")
		return 2
	}

	parent, err := DecodeCapabilityToken(*parentRaw)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp attenuate-token: %v\n", err)
		return 1
	}

	now := time.Now()
	exp := parent.ExpiresAtUnix
	if *ttl > 0 {
		cand := now.Add(*ttl).Unix()
		exp = cand
	}
	mc := parent.MaxCalls
	if *maxCalls >= 0 {
		mc = *maxCalls
	}
	tools := parent.AllowedTools
	if strings.TrimSpace(*toolsCSV) != "" {
		tools = splitCSV(*toolsCSV)
	}
	resources := parent.AllowedResourceURIPrefixes
	if strings.TrimSpace(*resourcesCSV) != "" {
		resources = splitCSV(*resourcesCSV)
	}

	child, err := AttenuateCapabilityToken(secret, parent, CapabilityToken{
		TokenID:                    *tokenID,
		Principal:                  *principal,
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              exp,
		AllowedTools:               tools,
		AllowedResourceURIPrefixes: resources,
		MaxCalls:                   mc,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp attenuate-token: %v\n", err)
		return 1
	}
	encoded, err := child.Encode()
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp attenuate-token: %v\n", err)
		return 1
	}

	out := CLITokenOutput{
		TokenID:                    child.TokenID,
		ParentID:                   child.ParentID,
		Principal:                  child.Principal,
		IssuedAtUnix:               child.IssuedAtUnix,
		ExpiresAtUnix:              child.ExpiresAtUnix,
		AllowedTools:               child.AllowedTools,
		AllowedResourceURIPrefixes: child.AllowedResourceURIPrefixes,
		MaxCalls:                   child.MaxCalls,
		Lineage:                    child.Lineage,
		Encoded:                    encoded,
		EncodedBearer:              encoded,
	}
	human := fmt.Sprintf("token_id=%s parent_id=%s max_calls=%d lineage_hops=%d token=%s",
		out.TokenID, out.ParentID, out.MaxCalls, len(out.Lineage), out.Encoded)
	if err := writeMCPCLIOutput(stdout, *asJSON, out, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp attenuate-token: %v\n", err)
		return 1
	}
	return 0
}

func runMCPCLIInspectToken(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp inspect-token: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("inspect-token", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tokenRaw := fs.String("token", "", "Encoded capability token to inspect")
	secretFlag := fs.String("secret", "", "Optional HMAC-SHA256 secret to verify signature")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*tokenRaw) == "" {
		fmt.Fprintln(stderr, "rawgo-mcp inspect-token: --token is required")
		return 2
	}

	tok, err := DecodeCapabilityToken(*tokenRaw)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp inspect-token: %v\n", err)
		return 1
	}

	now := time.Now()
	expired := tok.ExpiresAtUnix <= 0 || now.Unix() > tok.ExpiresAtUnix
	out := CLIInspectOutput{
		Token:   tok,
		Expired: expired,
	}

	secret := resolveCLISecret(*secretFlag)
	exitCode := 0
	if len(secret) > 0 {
		out.SignatureChecked = true
		if err := VerifyCapabilityToken(secret, tok, now); err != nil {
			out.VerificationError = err.Error()
			if !errors.Is(err, ErrCapabilityExpired) {
				out.SignatureValid = false
			} else {
				out.SignatureValid = verifyCapabilitySignatureOnly(secret, tok) == nil
			}
			exitCode = 1
		} else {
			out.SignatureValid = true
		}
	}

	human := fmt.Sprintf("token_id=%s parent_id=%q principal=%q tools=%v resources=%v max_calls=%d expired=%v sig_checked=%v sig_valid=%v",
		tok.TokenID, tok.ParentID, tok.Principal, tok.AllowedTools, tok.AllowedResourceURIPrefixes,
		tok.MaxCalls, out.Expired, out.SignatureChecked, out.SignatureValid)
	if err := writeMCPCLIOutput(stdout, *asJSON, out, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp inspect-token: %v\n", err)
		return 1
	}
	return exitCode
}

func runMCPCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	secret := []byte("rawgo-mcp-cli-selftest-hmac-key-2026")
	gate := make(chan struct{})

	srv := NewServer(ServerConfig{
		Name:                   "rawgo-mcp-selftest",
		Version:                Version,
		MaxConcurrentToolCalls: 1,
		FailFastOnToolBulkhead: true,
		DefaultToolTimeout:     2 * time.Second,
	})
	guard := WithCapabilityGuard(srv, secret)

	type echoIn struct {
		Query string `json:"query" mcp:"required"`
	}
	type echoOut struct {
		Answer string `json:"answer" mcp:"required"`
	}
	if err := RegisterTypedTool(srv, ToolSpec{Name: "rag_search", Description: "Search knowledge base"}, func(_ context.Context, _ *CallContext, in echoIn) (echoOut, error) {
		return echoOut{Answer: "hit:" + in.Query}, nil
	}); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test: %v\n", err)
		return 1
	}
	if err := RegisterTypedTool(srv, ToolSpec{Name: "slow_op", Description: "Bulkhead test tool"}, func(callCtx context.Context, _ *CallContext, _ struct{}) (echoOut, error) {
		select {
		case <-gate:
			return echoOut{Answer: "done"}, nil
		case <-callCtx.Done():
			return echoOut{}, callCtx.Err()
		}
	}); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test: %v\n", err)
		return 1
	}

	cEnd, sEnd := NewMemoryPipePair()
	srvCtx, srvCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = ServeIO(srvCtx, srv, sEnd, sEnd)
	}()
	defer func() {
		_ = cEnd.Close()
		_ = sEnd.Close()
		srvCancel()
		wg.Wait()
	}()

	client, err := DialIO(ctx, cEnd, cEnd, ClientConfig{})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test dial: %v\n", err)
		return 1
	}
	defer client.Close()

	now := time.Now()
	rootTok, err := NewCapabilityToken(secret, CapabilityToken{
		Principal:                  "orchestrator",
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              now.Add(5 * time.Minute).Unix(),
		AllowedTools:               []string{"rag_search", "slow_op"},
		AllowedResourceURIPrefixes: []string{"rawgo://kb/"},
		MaxCalls:                   5,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test root token: %v\n", err)
		return 1
	}

	childTok, err := AttenuateCapabilityToken(secret, rootTok, CapabilityToken{
		Principal:                  "research-worker",
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              now.Add(2 * time.Minute).Unix(),
		AllowedTools:               []string{"rag_search"},
		AllowedResourceURIPrefixes: []string{"rawgo://kb/public/"},
		MaxCalls:                   2,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test child token: %v\n", err)
		return 1
	}

	childCtx := WithCapabilityToken(ctx, childTok)
	tools, err := client.ListAllTools(childCtx)
	if err != nil || len(tools) != 1 || tools[0].Name != "rag_search" {
		fmt.Fprintf(stderr, "rawgo-mcp self-test tools/list mismatch: %+v err=%v\n", tools, err)
		return 1
	}
	if _, err := client.CallTool(childCtx, "rag_search", map[string]any{"query": "raft"}); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test rag_search failed: %v\n", err)
		return 1
	}

	// Verify bulkhead fail-fast under concurrent slow_op on rootTok.
	rootCtx := WithCapabilityToken(ctx, rootTok)
	slowErrCh := make(chan error, 1)
	go func() {
		_, sErr := client.CallTool(rootCtx, "slow_op", map[string]any{})
		slowErrCh <- sErr
	}()
	deadline := time.Now().Add(time.Second)
	for srv.InFlightToolCalls() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	_, bulkheadErr := client.CallTool(rootCtx, "rag_search", map[string]any{"query": "contended"})
	close(gate)
	<-slowErrCh
	var rpcErr *Error
	bulkheadOK := bulkheadErr != nil && errors.As(bulkheadErr, &rpcErr) && rpcErr.Code == CodeServerBusy
	if !bulkheadOK {
		fmt.Fprintf(stderr, "rawgo-mcp self-test expected CodeServerBusy from bulkhead, got %v\n", bulkheadErr)
		return 1
	}

	// Verify revoking rootTok cascades immediately to attenuated childTok!
	guard.RevokeToken(rootTok.TokenID)
	_, revErr := client.CallTool(childCtx, "rag_search", map[string]any{"query": "after-revoke"})
	lineageRevokedOK := revErr != nil && strings.Contains(revErr.Error(), ErrCapabilityRevoked.Error())
	if !lineageRevokedOK {
		fmt.Fprintf(stderr, "rawgo-mcp self-test expected lineage revocation error, got %v\n", revErr)
		return 1
	}

	report := CLISelfTestReport{
		Status:              "ok",
		ProtocolVersion:     client.NegotiatedProtocolVersion(),
		AttenuatedTools:     []string{tools[0].Name},
		RootBudgetConsumed:  guard.CallCount(rootTok.TokenID),
		LineageRevocationOK: lineageRevokedOK,
		BulkheadRejectedOK:  bulkheadOK,
		ElapsedMillis:       time.Since(start).Milliseconds(),
	}
	human := fmt.Sprintf("status=%s protocol=%s attenuated_tools=%v root_calls=%d lineage_revocation=%v bulkhead=%v elapsed_ms=%d",
		report.Status, report.ProtocolVersion, report.AttenuatedTools, report.RootBudgetConsumed,
		report.LineageRevocationOK, report.BulkheadRejectedOK, report.ElapsedMillis)
	if err := writeMCPCLIOutput(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mcp self-test: %v\n", err)
		return 1
	}
	return 0
}
