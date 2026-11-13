package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pushrelabel"
)

func runShowcase() (pushrelabel.MaxFlowResult, error) {
	return pushrelabel.SolvePushRelabelMaxFlow(pushrelabel.MaxFlowRequest{
		NumNodes: 6,
		Source:   0,
		Sink:     5,
		Edges: []pushrelabel.Edge{
			{From: 0, To: 1, Capacity: 16},
			{From: 0, To: 2, Capacity: 13},
			{From: 1, To: 2, Capacity: 10},
			{From: 2, To: 1, Capacity: 4},
			{From: 1, To: 3, Capacity: 12},
			{From: 3, To: 2, Capacity: 9},
			{From: 2, To: 4, Capacity: 14},
			{From: 4, To: 3, Capacity: 7},
			{From: 3, To: 5, Capacity: 20},
			{From: 4, To: 5, Capacity: 4},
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
