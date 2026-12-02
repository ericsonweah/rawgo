package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ericsonweah/rawgo/primitives/lsm"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(lsm.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
