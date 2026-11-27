package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mtl"
)

func runShowcase() error {
	net := mtl.NewAllenNetwork(3)
	net.AddConstraint(0, 1, mtl.AllenBefore)
	net.AddConstraint(1, 2, mtl.AllenMeets)
	consistent, iters := net.PropagatePathConsistency()
	if !consistent || net.Matrix[0][2] != mtl.AllenBefore {
		return fmt.Errorf("Allen path-consistency failed")
	}

	trace := []mtl.SignalSample{
		{Time: 0.0, Values: map[string]float64{"request_rate": 80, "cpu_headroom": 35}},
		{Time: 1.0, Values: map[string]float64{"request_rate": 140, "cpu_headroom": 15}},
		{Time: 2.0, Values: map[string]float64{"request_rate": 130, "cpu_headroom": 28}},
		{Time: 3.0, Values: map[string]float64{"request_rate": 90, "cpu_headroom": 32}},
	}
	formula := &mtl.MTLFormula{
		Op: "always", Start: 0.0, End: 3.0,
		Left: &mtl.MTLFormula{
			Op:   "or",
			Left: &mtl.MTLFormula{Op: "leq", Signal: "request_rate", Threshold: 100.0},
			Right: &mtl.MTLFormula{
				Op: "eventually", Start: 0.0, End: 1.0,
				Left: &mtl.MTLFormula{Op: "geq", Signal: "cpu_headroom", Threshold: 20.0},
			},
		},
	}
	rho := mtl.EvaluateMTLRobustness(trace, formula, 0)
	if rho <= 0 {
		return fmt.Errorf("expected positive MTL robustness, got %f", rho)
	}
	fmt.Printf("MTL Allen(0->2)=%s iters=%d robustness=%.2f\n", net.Matrix[0][2].String(), iters, rho)
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
