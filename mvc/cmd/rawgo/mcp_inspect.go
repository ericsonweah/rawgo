package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/mcp"
)

func cmdMCPInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Model Context Protocol Streamable HTTP+SSE, capability attenuation & revocation self-test")
	asJSON := fs.Bool("json", false, "Emit report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "mcp-inspect: pass --self-test to run MCP verification")
		return 2
	}

	type calcIn struct {
		A int `json:"a" mcp:"required"`
		B int `json:"b" mcp:"required"`
	}
	type calcOut struct {
		Sum int `json:"sum" mcp:"required"`
	}

	secret := []byte("mcp-inspect-selftest-hmac-secret-2026")
	srv := mcp.NewServer(mcp.ServerConfig{
		Name:                   "rawgo-mcp-selftest",
		Version:                "0.2.0",
		MaxConcurrentToolCalls: 8,
		DefaultToolTimeout:     3 * time.Second,
	})
	guard := mcp.WithCapabilityGuard(srv, secret)

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "add",
		Description: "Adds two integers",
	}, func(_ context.Context, _ *mcp.CallContext, in calcIn) (calcOut, error) {
		return calcOut{Sum: in.A + in.B}, nil
	}); err != nil {
		fmt.Fprintf(stderr, "mcp-inspect FAILED RegisterTypedTool: %v\n", err)
		return 1
	}

	now := time.Now()
	rootTok, err := mcp.NewCapabilityToken(secret, mcp.CapabilityToken{
		Principal:     "cli-orchestrator",
		IssuedAtUnix:  now.Unix(),
		ExpiresAtUnix: now.Add(5 * time.Minute).Unix(),
		AllowedTools:  []string{"add"},
		MaxCalls:      4,
	})
	if err != nil {
		fmt.Fprintf(stderr, "mcp-inspect FAILED NewCapabilityToken: %v\n", err)
		return 1
	}
	childTok, err := mcp.AttenuateCapabilityToken(secret, rootTok, mcp.CapabilityToken{
		Principal:     "cli-worker",
		IssuedAtUnix:  now.Unix(),
		ExpiresAtUnix: now.Add(2 * time.Minute).Unix(),
		AllowedTools:  []string{"add"},
		MaxCalls:      2,
	})
	if err != nil {
		fmt.Fprintf(stderr, "mcp-inspect FAILED AttenuateCapabilityToken: %v\n", err)
		return 1
	}
	bearer, _ := childTok.Encode()

	handler := mcp.NewHTTPHandler(srv, mcp.HTTPConfig{
		AllowedOrigins: []string{"https://app.rawgo.local"},
		Authenticator:  guard.Authenticator(),
	})
	defer handler.Close()
	httpSrv := httptest.NewServer(handler)
	defer httpSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cli, err := mcp.DialHTTP(ctx, httpSrv.URL, mcp.HTTPClientConfig{
		BearerToken: bearer,
		Origin:      "https://app.rawgo.local",
	})
	if err != nil {
		fmt.Fprintf(stderr, "mcp-inspect FAILED DialHTTP: %v\n", err)
		return 1
	}
	defer cli.Close()

	out, err := mcp.CallTypedTool[calcOut](ctx, cli, "add", calcIn{A: 19, B: 23})
	if err != nil || out.Sum != 42 {
		fmt.Fprintf(stderr, "mcp-inspect FAILED CallTypedTool: sum=%d err=%v\n", out.Sum, err)
		return 1
	}

	// Verify lineage revocation cascades from rootTok to childTok immediately.
	guard.RevokeToken(rootTok.TokenID)
	_, revErr := mcp.CallTypedTool[calcOut](ctx, cli, "add", calcIn{A: 1, B: 1})
	if revErr == nil {
		fmt.Fprintln(stderr, "mcp-inspect FAILED: expected lineage revocation to reject attenuated child token")
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":                "ok",
			"protocol_version":      cli.NegotiatedProtocolVersion(),
			"session_id_present":    cli.SessionID() != "",
			"typed_tool_sum":        out.Sum,
			"lineage_revocation_ok": true,
		})
		return 0
	}
	fmt.Fprintf(stdout, "mcp-inspect self-test OK: protocol=%s session_active=%v sum=%d lineage_revocation=true\n",
		cli.NegotiatedProtocolVersion(), cli.SessionID() != "", out.Sum)
	return 0
}
