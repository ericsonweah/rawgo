package router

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

// RunCLI executes the standalone rawgo-router command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printRouterUsage(stderr)
		return 2
	}
	switch args[0] {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-router self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runRouterSelfTest(ctx, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printRouterUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-router: unknown subcommand %q\n", args[0])
		printRouterUsage(stderr)
		return 2
	}
}

func printRouterUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-router <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify HTTP radix routing, 405 Allow headers, and transport-agnostic Dispatcher[M]")
}

func runRouterSelfTest(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	rt := New()
	rt.Get("/v1/orgs/{org}/users/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, Param(r, "org")+":"+Param(r, "id"))
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/orgs/acme/users/42", nil).WithContext(ctx)
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "acme:42" {
		return emitRouterError(asJSON, stdout, stderr, fmt.Errorf("unexpected route match: code=%d body=%q", rec.Code, rec.Body.String()))
	}

	rec405 := httptest.NewRecorder()
	req405 := httptest.NewRequest(http.MethodDelete, "/v1/orgs/acme/users/42", nil).WithContext(ctx)
	rt.ServeHTTP(rec405, req405)
	if rec405.Code != http.StatusMethodNotAllowed || rec405.Header().Get("Allow") != "GET, HEAD, OPTIONS" {
		return emitRouterError(asJSON, stdout, stderr, fmt.Errorf("unexpected 405 Allow: code=%d allow=%q", rec405.Code, rec405.Header().Get("Allow")))
	}

	disp := NewDispatcher[string](DispatchOptions[string]{
		KeyMode:                KeyModeCommand,
		RecordMatchedRouteInfo: true,
	})
	var dispatched string
	disp.Handle("KV SET :key *val", func(dCtx context.Context, msg string) error {
		dispatched = DispatchParam(dCtx, "key") + "=" + DispatchParam(dCtx, "val") + ":" + msg
		return nil
	})
	if err := disp.Dispatch(ctx, "KV SET session:9 active ttl 60", "ok"); err != nil || dispatched != "session:9=active ttl 60:ok" {
		if err == nil {
			err = fmt.Errorf("unexpected dispatch result %q", dispatched)
		}
		return emitRouterError(asJSON, stdout, stderr, err)
	}

	report := map[string]any{
		"ok":          true,
		"primitive":   "router",
		"http_match":  rec.Body.String(),
		"allow_405":   rec405.Header().Get("Allow"),
		"dispatched":  dispatched,
		"duration_ms": time.Since(start).Milliseconds(),
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-router self-test PASS (%dms)\n", report["duration_ms"])
	}
	return 0
}

func emitRouterError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "router", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-router error: %v\n", err)
	}
	return 1
}
