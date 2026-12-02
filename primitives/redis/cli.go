package redis

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// SelfTestReport summarizes the structured output of `rawgo-redis self-test`.
type SelfTestReport struct {
	OK             bool   `json:"ok"`
	Addr           string `json:"addr"`
	Protocol       int    `json:"protocol"`
	PipelineReplies int   `json:"pipeline_replies"`
	SnapshotBytes  int    `json:"snapshot_bytes"`
	SnapshotSHA256 string `json:"snapshot_sha256"`
	CommandsTotal  uint64 `json:"commands_total"`
}

// RunCLI executes the standalone zero-dependency rawgo-redis CLI.
// Exit codes: 0 = ok, 1 = runtime/verification failure, 2 = invalid usage.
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
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printRedisCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printRedisCLIUsage(stdout)
		return 0
	case "self-test":
		return runRedisSelfTestCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-redis: unknown subcommand %q\n", args[0])
		printRedisCLIUsage(stderr)
		return 2
	}
}

func printRedisCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-redis <self-test> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test [--json]  Verify MiniServer, RESP3 Client Set/Get, 10-cmd Pipeline, ExportSnapshot & MetricsSnapshot")
}

func runRedisSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printRedisCLIUsage(stderr)
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis self-test: %v\n", err)
		return 1
	}

	srv, err := NewMiniServer(MiniServerOptions{Addr: "127.0.0.1:0"})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis self-test NewMiniServer: %v\n", err)
		return 1
	}
	defer func() { _ = srv.Close() }()

	cl := NewClient(Options{
		Addr:     srv.Addr(),
		Protocol: 3,
	})
	defer func() { _ = cl.Close() }()

	cmd := NewCommands(cl)
	if err := cmd.Set(ctx, "selftest:greeting", "hello-resp3", time.Minute); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis self-test Set: %v\n", err)
		return 1
	}
	got, err := cmd.Get(ctx, "selftest:greeting")
	if err != nil || got != "hello-resp3" {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis self-test Get: got=%q err=%v\n", got, err)
		return 1
	}

	pipe := cl.Pipeline()
	for i := 0; i < 10; i++ {
		pipe.Set(fmt.Sprintf("pipe:k:%d", i), fmt.Sprintf("v-%d", i), 0)
	}
	replies, err := pipe.Exec(ctx)
	if err != nil || len(replies) != 10 {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis self-test Pipeline: len=%d err=%v\n", len(replies), err)
		return 1
	}

	snapBytes, snapHash, err := srv.ExportSnapshot()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-redis self-test ExportSnapshot: %v\n", err)
		return 1
	}
	metrics := cl.MetricsSnapshot()

	ok := got == "hello-resp3" &&
		len(replies) == 10 &&
		len(snapBytes) > 0 &&
		len(snapHash) == 64 &&
		metrics.CommandsTotal >= 12 &&
		metrics.CommandErrors == 0

	rep := SelfTestReport{
		OK:              ok,
		Addr:            srv.Addr(),
		Protocol:        3,
		PipelineReplies: len(replies),
		SnapshotBytes:   len(snapBytes),
		SnapshotSHA256:  snapHash,
		CommandsTotal:   metrics.CommandsTotal,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-redis self-test: ok=%v pipeline=%d snapshot_bytes=%d commands=%d\n",
			rep.OK, rep.PipelineReplies, rep.SnapshotBytes, rep.CommandsTotal)
	}
	if !ok {
		return 1
	}
	return 0
}
