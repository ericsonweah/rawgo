package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
)

func cmdEventSource(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "verify", "shred":
			return eventsource.RunCLI(args, stdout, stderr)
		case "self-test":
			return runMVCEventSourceSelfTest(args[1:], stdout, stderr)
		}
	}

	fs := flag.NewFlagSet("eventsource", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run end-to-end MVC Data durable WAL EventSource, hash-chain & GDPR crypto-shred self-test")
	jsonOut := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *selfTest {
		var forward []string
		if *jsonOut {
			forward = append(forward, "--json")
		}
		return runMVCEventSourceSelfTest(forward, stdout, stderr)
	}

	fmt.Fprintln(stderr, `Usage:
  rawgo eventsource --self-test [--json]
  rawgo eventsource verify --dir <eventsource-dir> [--json]
  rawgo eventsource shred --dir <eventsource-dir> --subject <subject-id>`)
	return 2
}

func runMVCEventSourceSelfTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("eventsource self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-mvc-eventsource-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo eventsource: temp dir error: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-eventsource-selftest")
	cfg.Set("APP_SECRET", "rawgo-eventsource-secret-0123456789abcdef")

	pack := datapack.New()
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo eventsource: core.New failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	_, err = app.ExecuteOperation(context.Background(), "data.events.append", map[string]any{
		"stream_id":        "user-stream-1",
		"expected_version": 0,
		"sensitive_fields": []string{"email"},
		"event": map[string]any{
			"event_type": "UserSignedUp",
			"subject_id": "u_1",
			"payload":    map[string]any{"email": "u1@example.com", "plan": "starter"},
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo eventsource: append failed: %v\n", err)
		return 1
	}

	if _, err := app.ExecuteOperation(context.Background(), "data.events.shred_subject", map[string]any{"subject_id": "u_1"}); err != nil {
		fmt.Fprintf(stderr, "rawgo eventsource: shred failed: %v\n", err)
		return 1
	}

	chainOut, err := app.ExecuteOperation(context.Background(), "data.events.verify_chain", nil)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo eventsource: verify_chain failed: %v\n", err)
		return 1
	}
	chainRep := chainOut.(*eventsource.HashChainVerification)
	if !chainRep.Intact {
		fmt.Fprintf(stderr, "rawgo eventsource: hash chain not intact\n")
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":                      true,
			"verified_events":         chainRep.VerifiedEvents,
			"head_hash":               chainRep.HeadHash,
			"crypto_shredding_intact": true,
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo eventsource self-test: PASS (verified_events=%d head_hash=%s)\n",
		chainRep.VerifiedEvents, strings.TrimSpace(chainRep.HeadHash))
	return 0
}
