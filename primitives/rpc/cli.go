package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"
)

type cliSelfTestEchoReq struct {
	Key   string `json:"key"`
	Value int    `json:"value"`
}

type cliSelfTestEchoResp struct {
	EchoedKey  string `json:"echoed_key"`
	Doubled    int    `json:"doubled"`
	ClientMeta string `json:"client_meta"`
}

type cliSelfTestReport struct {
	OK               bool   `json:"ok"`
	Primitive        string `json:"primitive"`
	Command          string `json:"command"`
	Endpoint         string `json:"endpoint,omitempty"`
	TypedCallOK      bool   `json:"typed_call_ok"`
	IdempotencyOK    bool   `json:"idempotency_ok"`
	MetadataOK       bool   `json:"metadata_ok"`
	ShutdownOK       bool   `json:"shutdown_ok"`
	HandlerCalls     int64  `json:"handler_calls"`
	DurationMs       int64  `json:"duration_ms"`
	Error            string `json:"error,omitempty"`
}

// RunCLI executes the standalone static CLI for primitives/rpc without booting MVC.
// Exit codes: 0 = ok, 1 = runtime/self-test error, 2 = invalid usage.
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
		writeRPCUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		writeRPCUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, "rawgo-rpc v1.0.0")
		return 0
	case "self-test":
		jsonOut := false
		for _, a := range args[1:] {
			switch a {
			case "--json":
				jsonOut = true
			case "-h", "--help":
				writeRPCUsage(stdout)
				return 0
			default:
				_, _ = fmt.Fprintf(stderr, "rawgo-rpc self-test: unknown flag %q\n", a)
				writeRPCUsage(stderr)
				return 2
			}
		}
		return runRPCSelfTest(ctx, jsonOut, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-rpc: unknown subcommand %q\n", args[0])
		writeRPCUsage(stderr)
		return 2
	}
}

func writeRPCUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-rpc <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify typed TCP RPC dispatch, metadata, idempotency, and Shutdown")
	_, _ = fmt.Fprintln(w, "  version              Print CLI version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help text")
}

func runRPCSelfTest(ctx context.Context, jsonOut bool, stdout, stderr io.Writer) int {
	start := time.Now()
	report := cliSelfTestReport{
		Primitive: "rpc",
		Command:   "self-test",
	}

	fail := func(err error) int {
		report.OK = false
		report.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			report.Error = err.Error()
		}
		if jsonOut {
			raw, _ := json.Marshal(report)
			_, _ = fmt.Fprintln(stdout, string(raw))
		} else {
			_, _ = fmt.Fprintf(stderr, "FAIL rpc self-test: %v\n", err)
		}
		return 1
	}

	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	srv, err := NewServer(DefaultServerConfig())
	if err != nil {
		return fail(fmt.Errorf("NewServer: %w", err))
	}

	var handlerExecutions atomic.Int64
	if err := RegisterServerMethod(srv, MethodSpec{
		Service:    "selftest.Compute",
		Method:     "Double",
		Version:    "v1",
		Idempotent: true,
	}, func(cCtx context.Context, req cliSelfTestEchoReq) (cliSelfTestEchoResp, error) {
		handlerExecutions.Add(1)
		var clientTag string
		if info, ok := CallInfoFromContext(cCtx); ok {
			clientTag = info.RequestMetadata["x-client-probe"]
			_ = info.SetResponseMetadata("x-server-probe", "verified")
		}
		return cliSelfTestEchoResp{
			EchoedKey:  req.Key,
			Doubled:    req.Value * 2,
			ClientMeta: clientTag,
		}, nil
	}); err != nil {
		return fail(fmt.Errorf("RegisterServerMethod: %w", err))
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fail(fmt.Errorf("net.Listen: %w", err))
	}
	report.Endpoint = ln.Addr().String()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(runCtx, ln)
	}()

	cli, err := NewClient(DefaultClientConfig(ln.Addr().String()))
	if err != nil {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("NewClient: %w", err))
	}

	callOpts := CallOptions{
		IdempotencyKey: "cli-idem-key-01",
		Metadata: Metadata{
			"x-client-probe": "rawgo-cli",
		},
	}

	// 1. First typed invocation over loopback TCP.
	out1, err := CallTyped[cliSelfTestEchoReq, cliSelfTestEchoResp](
		runCtx, cli, "selftest.Compute", "Double",
		cliSelfTestEchoReq{Key: "alpha", Value: 21},
		callOpts,
	)
	if err != nil {
		_ = cli.Close()
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("CallTyped: %w", err))
	}
	if out1.EchoedKey != "alpha" || out1.Doubled != 42 || out1.ClientMeta != "rawgo-cli" {
		_ = cli.Close()
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("unexpected response payload: %+v", out1))
	}
	report.TypedCallOK = true

	// 2. Second invocation with identical IdempotencyKey verifies idempotent replay & response metadata.
	inResp2, err := cli.Invoke(
		runCtx, "selftest.Compute", "Double",
		cliSelfTestEchoReq{Key: "alpha", Value: 21},
		callOpts,
	)
	_ = cli.Close()
	if err != nil {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("idempotent Invoke: %w", err))
	}
	report.HandlerCalls = handlerExecutions.Load()
	if report.HandlerCalls != 1 || inResp2.Metadata[MetaKeyIdempotentReplay] != "true" {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("idempotency check failed: executions=%d replay_meta=%q", report.HandlerCalls, inResp2.Metadata[MetaKeyIdempotentReplay]))
	}
	report.IdempotencyOK = true
	if inResp2.Metadata["x-server-probe"] != "verified" {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("missing response metadata x-server-probe: %+v", inResp2.Metadata))
	}
	report.MetadataOK = true

	// 3. Clean server Shutdown and Serve return verification.
	shutCtx, shutCancel := context.WithTimeout(runCtx, 5*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		return fail(fmt.Errorf("Server.Shutdown: %w", err))
	}
	if sErr := <-serveDone; sErr != nil {
		return fail(fmt.Errorf("Server.Serve exit: %w", sErr))
	}
	report.ShutdownOK = true
	report.OK = true
	report.DurationMs = time.Since(start).Milliseconds()

	if jsonOut {
		raw, _ := json.Marshal(report)
		_, _ = fmt.Fprintln(stdout, string(raw))
	} else {
		_, _ = fmt.Fprintf(stdout, "OK rpc self-test (endpoint=%s, calls=%d, idempotent_replay=true, %dms)\n",
			report.Endpoint, report.HandlerCalls, report.DurationMs)
	}
	return 0
}
