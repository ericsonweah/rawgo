package unified

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type cliSelfTestReport struct {
	OK          bool   `json:"ok"`
	Primitive   string `json:"primitive"`
	Command     string `json:"command"`
	Addr        string `json:"addr,omitempty"`
	HTTPOK      bool   `json:"http_ok"`
	TCPOK       bool   `json:"tcp_ok"`
	ShutdownOK  bool   `json:"shutdown_ok"`
	DurationMs  int64  `json:"duration_ms"`
	Error       string `json:"error,omitempty"`
}

// RunCLI executes the standalone static CLI for primitives/unified without booting MVC.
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
		writeUnifiedUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		writeUnifiedUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, "rawgo-unified v1.0.0")
		return 0
	case "self-test":
		jsonOut := false
		for _, a := range args[1:] {
			switch a {
			case "--json":
				jsonOut = true
			case "-h", "--help":
				writeUnifiedUsage(stdout)
				return 0
			default:
				_, _ = fmt.Fprintf(stderr, "rawgo-unified self-test: unknown flag %q\n", a)
				writeUnifiedUsage(stderr)
				return 2
			}
		}
		return runUnifiedSelfTest(ctx, jsonOut, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-unified: unknown subcommand %q\n", args[0])
		writeUnifiedUsage(stderr)
		return 2
	}
}

func writeUnifiedUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-unified <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify shared-port HTTP + multiplexed TCP routing and graceful Shutdown")
	_, _ = fmt.Fprintln(w, "  version              Print CLI version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help text")
}

func runUnifiedSelfTest(ctx context.Context, jsonOut bool, stdout, stderr io.Writer) int {
	start := time.Now()
	report := cliSelfTestReport{
		Primitive: "unified",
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
			_, _ = fmt.Fprintf(stderr, "FAIL unified self-test: %v\n", err)
		}
		return 1
	}

	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cfg := DefaultServerConfig()
	cfg.Addr = "127.0.0.1:0"
	cfg.EnableUDP = false
	cfg.EnableWS = false

	srv, err := NewServer(cfg)
	if err != nil {
		return fail(fmt.Errorf("NewServer: %w", err))
	}

	srv.HTTP().Get("/selftest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"protocol":"http","status":"ready"}`))
	})

	srv.TCP().Route("SELFTEST.ECHO", func(c *TCPContext) error {
		return c.Reply(200, append([]byte("echo:"), c.Envelope.Payload...))
	})

	if err := srv.Start(runCtx); err != nil {
		return fail(fmt.Errorf("Server.Start: %w", err))
	}
	addr := srv.Addr()
	report.Addr = addr

	// 1. Verify loopback HTTP over the shared port.
	hc := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(runCtx, http.MethodGet, "http://"+addr+"/selftest", nil)
	if err != nil {
		_ = srv.Shutdown(context.Background())
		return fail(err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("HTTP GET failed: %w", err))
	}
	bodyBytes, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	hc.CloseIdleConnections()
	if readErr != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), `"status":"ready"`) {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("unexpected HTTP response status=%d body=%q err=%v", resp.StatusCode, string(bodyBytes), readErr))
	}
	report.HTTPOK = true

	// 2. Verify multiplexed framed TCP over the exact same shared port.
	tcpCli, err := NewTCPClient(DefaultTCPClientConfig(addr))
	if err != nil {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("NewTCPClient: %w", err))
	}
	tcpResp, err := tcpCli.Call(runCtx, TCPRequest{
		Route:   "SELFTEST.ECHO",
		Payload: []byte("shared-port"),
	})
	_ = tcpCli.Close()
	if err != nil {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("TCP Call failed: %w", err))
	}
	if tcpResp.Status != 200 || !bytes.Equal(tcpResp.Payload, []byte("echo:shared-port")) {
		_ = srv.Shutdown(context.Background())
		return fail(fmt.Errorf("unexpected TCP response status=%d payload=%q", tcpResp.Status, string(tcpResp.Payload)))
	}
	report.TCPOK = true

	// 3. Verify clean graceful Shutdown.
	shutCtx, shutCancel := context.WithTimeout(runCtx, 5*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		return fail(fmt.Errorf("Server.Shutdown: %w", err))
	}
	report.ShutdownOK = true
	report.OK = true
	report.DurationMs = time.Since(start).Milliseconds()

	if jsonOut {
		raw, _ := json.Marshal(report)
		_, _ = fmt.Fprintln(stdout, string(raw))
	} else {
		_, _ = fmt.Fprintf(stdout, "OK unified self-test (addr=%s, http=ok, tcp=ok, shutdown=ok, %dms)\n", addr, report.DurationMs)
	}
	return 0
}
