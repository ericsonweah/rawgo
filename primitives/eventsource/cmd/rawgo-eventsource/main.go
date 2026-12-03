package main

import (
	"os"

	"github.com/ericsonweah/rawgo/primitives/eventsource"
)

func main() {
	os.Exit(eventsource.RunCLI(os.Args[1:], os.Stdout, os.Stderr))
}
