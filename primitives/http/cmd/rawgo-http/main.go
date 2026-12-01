package main

import (
	"os"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

func main() {
	os.Exit(rawhttp.RunCLI(os.Args[1:], os.Stdout, os.Stderr))
}
