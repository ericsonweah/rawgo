package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/formula"
)

func runDemo() (float64, float64, int, error) {
	s := formula.NewSheet()
	_, _ = s.SetValue("A1", 100)
	_, _ = s.SetValue("A2", 200)
	_, _ = s.SetValue("A3", 300)
	if _, err := s.SetFormula("B1", "=SUM(A1:A3)"); err != nil {
		return 0, 0, 0, err
	}
	if _, err := s.SetFormula("B2", "=AVG(A1:A3) * 1.5"); err != nil {
		return 0, 0, 0, err
	}
	deltas, err := s.SetValue("A1", 400)
	if err != nil {
		return 0, 0, 0, err
	}
	return s.Get("B1"), s.Get("B2"), len(deltas), nil
}

func main() {
	b1, b2, n, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("formula-showcase B1=%.1f B2=%.1f deltas=%d\n", b1, b2, n)
}
