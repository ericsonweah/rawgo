package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bdd"
)

func runShowcase() (bool, uint64, error) {
	m := bdd.NewManager()
	vars := map[string]int{"x": 0, "y": 1, "z": 2}

	// Full adder carry-out: (x & y) | (z & (x ^ y)) vs majority (x & y) | (y & z) | (x & z)
	carry1, _, err := m.CompileFormula("(x & y) | (z & (x ^ y))", vars)
	if err != nil {
		return false, 0, err
	}
	carry2, _, err := m.CompileFormula("(x & y) | (y & z) | (x & z)", vars)
	if err != nil {
		return false, 0, err
	}
	equiv := m.AreEquivalent(carry1, carry2)
	models := m.SatCount(carry1, 3)
	return equiv, models, nil
}

func main() {
	equiv, models, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("BDD Full-Adder Carry Equivalence=%v #SAT=%d\n", equiv, models)
}
