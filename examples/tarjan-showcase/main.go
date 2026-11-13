package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/tarjan"
)

func runShowcase() (tarjan.AnalyzeResult, error) {
	req := tarjan.BuildTarjanConnectivityBenchmark()
	return tarjan.Analyze(req)
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "tarjan-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
