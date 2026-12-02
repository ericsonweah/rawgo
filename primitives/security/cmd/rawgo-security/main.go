package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ericsonweah/rawgo/primitives/security"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(security.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
