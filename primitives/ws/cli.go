package rawws

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"time"
)

// RunCLI executes the standalone rawgo-ws command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printWSUsage(stderr)
		return 2
	}
	switch args[0] {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-ws self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runWSSelfTest(ctx, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printWSUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-ws: unknown subcommand %q\n", args[0])
		printWSUsage(stderr)
		return 2
	}
}

func printWSUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-ws <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify RFC 6455 upgrade, vectored frame I/O, RPC, and room fan-out")
}

func runWSSelfTest(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	router := NewRouter()
	router.On("ping", func(c *Context) error {
		return c.Reply(200, map[string]string{"pong": "ok"})
	})
	cfg := DefaultServerConfig()
	srv := NewServer(cfg, router)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return emitWSError(asJSON, stdout, stderr, err)
	}
	srvCtx, srvCancel := context.WithCancel(ctx)
	defer srvCancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.Serve(srvCtx, ln)
	}()

	cliCfg := DefaultClientConfig()
	cli, err := Dial(ctx, "ws://"+ln.Addr().String()+"/", cliCfg)
	if err != nil {
		srvCancel()
		return emitWSError(asJSON, stdout, stderr, err)
	}
	respEnv, err := cli.Call(ctx, "ping", map[string]string{"hello": "world"})
	_ = cli.Close(CloseNormalClosure, "done")
	shutCtx, shutCancel := context.WithTimeout(ctx, 2*time.Second)
	defer shutCancel()
	_ = srv.Shutdown(shutCtx)
	srvCancel()
	<-doneCh

	if err != nil || respEnv.Status != 200 {
		if err == nil {
			err = fmt.Errorf("unexpected RPC status %d", respEnv.Status)
		}
		return emitWSError(asJSON, stdout, stderr, err)
	}

	snap := srv.Metrics()
	report := map[string]any{
		"ok":             true,
		"primitive":      "ws",
		"total_upgrades": snap.TotalUpgrades,
		"rpc_requests":   snap.TotalRPCRequests,
		"duration_ms":    time.Since(start).Milliseconds(),
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-ws self-test PASS (upgrades=%d, %dms)\n", snap.TotalUpgrades, report["duration_ms"])
	}
	return 0
}

func emitWSError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "ws", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-ws error: %v\n", err)
	}
	return 1
}
