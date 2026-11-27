package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func cmdNexosInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("nexos-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	area := fs.String("area", "overview", "AggregateStudio area to inspect (overview, build, security, release, metrics, ...)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-nexos-cli-*")
	if err != nil {
		fmt.Fprintf(stderr, "nexos-inspect: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "rawgo-nexos-cli",
		"APP_SECRET": "rawgo-nexos-cli-ephemeral-secret-key",
		"DATA_DIR":   tmpDir,
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		fmt.Fprintf(stderr, "nexos-inspect: failed to initialize MVC app: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	snap, err := app.Nexos.Studio().Inspect(*area)
	if err != nil {
		fmt.Fprintf(stderr, "nexos-inspect: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(snap); err != nil {
		fmt.Fprintf(stderr, "nexos-inspect: %v\n", err)
		return 1
	}
	return 0
}
