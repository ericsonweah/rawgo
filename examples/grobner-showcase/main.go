package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/grobner"
)

func runSummary() (grobner.Analysis, error) {
	f1 := grobner.Polynomial{Terms: []grobner.Term{
		{Coeff: 1, Exps: []int{2, 0}},
		{Coeff: 1, Exps: []int{0, 1}},
		{Coeff: -1, Exps: []int{0, 0}},
	}}
	f2 := grobner.Polynomial{Terms: []grobner.Term{
		{Coeff: 1, Exps: []int{1, 0}},
		{Coeff: -1, Exps: []int{0, 2}},
	}}
	testP := grobner.Polynomial{Terms: []grobner.Term{
		{Coeff: 1, Exps: []int{2, 0}},
		{Coeff: -1, Exps: []int{0, 4}},
	}}
	return grobner.ComputeReducedGrobnerBasis(grobner.Config{
		NumVars:        2,
		Order:          "lex",
		Generators:     []grobner.Polynomial{f1, f2},
		TestPolynomial: &testP,
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Grobner Buchberger: basisSize=%d sPolys=%d inIdeal=%v\n",
		len(res.ReducedBasis), res.SPolynomialsEvaluated, res.InIdeal)
}
