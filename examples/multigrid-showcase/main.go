package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/multigrid"
)

func runShowcase() (multigrid.MultigridResult, error) {
	return multigrid.SolveEllipticMultigrid2D(multigrid.MultigridRequest{
		Levels:     5,
		CycleType:  "V",
		MaxCycles:  10,
		PreSmooth:  2,
		PostSmooth: 2,
		ModeX:      1,
		ModeY:      1,
		Tolerance:  1e-10,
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
