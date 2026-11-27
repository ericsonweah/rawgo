package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bem"
)

func runDemo() (bem.BEMResult, error) {
	return bem.SolveLaplaceBEM2D(bem.BEMRequest{
		CirclePanels:       40,
		Radius:             1.0,
		VerifyManufactured: true,
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bem-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
