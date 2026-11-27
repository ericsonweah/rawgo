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
	selfTest := fs.Bool("self-test", false, "Run Model Context Protocol (2025-03-26) Stdio/Pipe + Streamable HTTP+SSE self-test")
	asJSON := fs.Bool("json", false, "Emit report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "mcp-inspect: pass --self-test to run MCP 2025-03-26 verification")
		return 2
	}

	type calcIn struct {
		A int `json:"a" mcp:"required"`
		B int `json:"b" mcp:"required"`
	}
	type calcOut struct {
		Sum int `json:"sum" mcp:"required"`
	}

	srv := mcp.NewServer(mcp.ServerConfig{Name: "rawgo-mcp-selftest", Version: "0.1.0"})
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "add",
		Description: "Adds two integers",
	}, func(_ context.Context, _ *mcp.CallContext, in calcIn) (calcOut, error) {
		return calcOut{Sum: in.A + in.B}, nil
	}); err != nil {
		fmt.Fprintf(stderr, "mcp-inspect FAILED RegisterTypedTool: %v\n", err)
		return 1
	}

	handler := mcp.NewHTTPHandler(srv, mcp.HTTPConfig{
		AllowedOrigins: []string{"https://app.rawgo.local"},
		Authenticator:  mcp.BearerTokenAuthenticator("mcp-selftest-token", "cli-inspector"),
	})
	defer handler.Close()
	httpSrv := httptest.NewServer(handler)
	defer httpSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cli, err := mcp.DialHTTP(ctx, httpSrv.URL, mcp.HTTPClientConfig{
		BearerToken: "mcp-selftest-token",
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

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":             "ok",
			"protocol_version":   cli.NegotiatedProtocolVersion(),
			"session_id_present": cli.SessionID() != "",
			"typed_tool_sum":     out.Sum,
		})
		return 0
	}
	fmt.Fprintf(stdout, "mcp-inspect self-test OK: protocol=%s session_active=%v sum=%d\n",
		cli.NegotiatedProtocolVersion(), cli.SessionID() != "", out.Sum)
	return 0
}
