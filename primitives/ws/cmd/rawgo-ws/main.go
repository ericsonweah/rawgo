package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(rawws.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
