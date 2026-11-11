package main

import (
	"context"
	"os"
	"syscall"

	"rawgo.local/examples/rawx-ops/cli"
	"rawgo.local/primitives/console"
)

func main() {
	ctx, cancel := console.WithSignalContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
