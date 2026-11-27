package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/glushkov"
)

func runShowcase() (glushkov.CompileResult, error) {
	return glushkov.BuildPositionAutomaton(glushkov.CompileRequest{
		Pattern:    "(a|b)*abb",
		TestInputs: []string{"abb", "aabb", "ababb", "ab", "abba"},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "glushkov showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
