package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dinic"
)

func runShowcase() (dinic.MaxFlowResult, error) {
	req := dinic.BuildDinicLayeredNetworkBenchmark()
	return dinic.SolveMaxFlow(req)
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dinic-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
