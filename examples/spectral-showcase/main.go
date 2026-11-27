package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/spectral"
)

func runShowcase() error {
	g, err := spectral.NewWeightedGraph(6)
	if err != nil {
		return err
	}
	_ = g.AddUndirectedEdge(0, 1, 2.0)
	_ = g.AddUndirectedEdge(1, 2, 2.0)
	_ = g.AddUndirectedEdge(0, 2, 2.0)
	_ = g.AddUndirectedEdge(3, 4, 2.0)
	_ = g.AddUndirectedEdge(4, 5, 2.0)
	_ = g.AddUndirectedEdge(3, 5, 2.0)
	_ = g.AddUndirectedEdge(2, 3, 0.2)

	res, err := spectral.ComputeFiedlerBisection(g)
	if err != nil {
		return err
	}
	if !res.CheegerSatisfied {
		return fmt.Errorf("Cheeger inequality failed")
	}
	fmt.Printf("Spectral lambda2=%.4f conductance=%.4f cheegerSatisfied=%v A=%v B=%v\n",
		res.AlgebraicConnectivity, res.Conductance, res.CheegerSatisfied, res.PartitionA, res.PartitionB)
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
