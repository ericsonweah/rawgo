package main

import (
	"context"
	"os"
	"syscall"

	"github.com/ericsonweah/rawgo/examples/rawx-ops/cli"
	"github.com/ericsonweah/rawgo/primitives/console"
)

func main() {
	ctx, cancel := console.WithSignalContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
