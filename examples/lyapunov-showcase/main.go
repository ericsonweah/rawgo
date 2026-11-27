package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/lyapunov"
)

func runShowcase() (lyapunov.LyapunovResult, error) {
	return lyapunov.SolveLyapunovAndGramians(lyapunov.LyapunovRequest{
		Mode: "continuous",
		A: [][]float64{
			{0, 1},
			{-2, -3},
		},
		B: [][]float64{
			{0},
			{1},
		},
		C: [][]float64{
			{1, 0},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		panic(err)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
}
