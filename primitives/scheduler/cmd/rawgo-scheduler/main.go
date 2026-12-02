package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	exitCode := scheduler.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(exitCode)
}
