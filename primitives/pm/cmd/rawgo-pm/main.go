package main

import (
	"context"
	"os"

	"github.com/ericsonweah/rawgo/primitives/pm"
)

func main() {
	os.Exit(pm.RunCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
