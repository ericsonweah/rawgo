package main

import (
	"context"
	"os"

	"rawgo.local/primitives/pm"
)

func main() {
	os.Exit(pm.RunCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
