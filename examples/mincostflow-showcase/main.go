package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mincostflow"
)

func runShowcase() (mincostflow.FlowResult, error) {
	return mincostflow.SolveMinCostMaxFlow(mincostflow.FlowRequest{
		NumNodes: 5,
		Source:   0,
		Sink:     4,
		Arcs: []mincostflow.Arc{
			{From: 0, To: 1, Capacity: 5, Cost: 1},
			{From: 0, To: 2, Capacity: 4, Cost: 3},
			{From: 1, To: 2, Capacity: 2, Cost: 1},
			{From: 1, To: 3, Capacity: 4, Cost: 2},
			{From: 2, To: 3, Capacity: 3, Cost: 1},
			{From: 2, To: 4, Capacity: 3, Cost: 2},
			{From: 3, To: 4, Capacity: 6, Cost: 1},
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
