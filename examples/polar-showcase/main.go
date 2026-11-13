package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/polar"
)

func BuildSummary() (polar.DecodeResult, error) {
	return polar.Run(polar.Build5GControlChannelCASCLBenchmark())
}

func main() {
	res, err := BuildSummary()
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(raw))
}
