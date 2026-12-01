package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(rawudp.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
