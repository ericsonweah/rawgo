package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/solver"
)

func runDemo() (float64, map[string]string, error) {
	milpSol, err := solver.SolveMILP(solver.LPModel{
		NumVars:     2,
		Objective:   []float64{5, 8},
		Maximize:    true,
		IntegerVars: []int{0, 1},
		Constraints: []solver.LinearConstraint{
			{Coeffs: []float64{1, 1}, Op: solver.OpLE, RHS: 6},
			{Coeffs: []float64{5, 9}, Op: solver.OpLE, RHS: 45},
		},
	})
	if err != nil {
		return 0, nil, err
	}

	csp := solver.CSPProblem{
		Domains: map[string][]string{
			"primary":   {"node-a", "node-b"},
			"secondary": {"node-a", "node-b"},
		},
	}
	csp.AddAllDifferent("primary", "secondary")
	assign, err := solver.SolveCSP(csp)
	if err != nil {
		return 0, nil, err
	}
	return milpSol.ObjectiveValue, assign, nil
}

func main() {
	obj, assign, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("MILP Optimal=%v CSP=%v\n", obj, assign)
}
