package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pgm"
)

func runShowcase() (float64, []int, error) {
	bn := pgm.NewBayesianNetwork()
	bn.AddVariable("Rain", []string{"F", "T"})
	bn.AddVariable("Sprinkler", []string{"F", "T"})
	bn.AddVariable("WetGrass", []string{"F", "T"})
	_ = bn.AddFactor([]string{"Rain"}, []float64{0.8, 0.2})
	_ = bn.AddFactor([]string{"Rain", "Sprinkler"}, []float64{0.6, 0.4, 0.99, 0.01})
	_ = bn.AddFactor([]string{"Sprinkler", "Rain", "WetGrass"}, []float64{1.0, 0.0, 0.2, 0.8, 0.1, 0.9, 0.01, 0.99})

	post, err := bn.QueryVariableElimination("Rain", map[string]string{"WetGrass": "T"})
	if err != nil {
		return 0, nil, err
	}

	hmm := &pgm.HMM{
		NumStates: 2,
		NumObs:    3,
		Pi:        []float64{0.6, 0.4},
		A:         [][]float64{{0.7, 0.3}, {0.4, 0.6}},
		B:         [][]float64{{0.6, 0.3, 0.1}, {0.1, 0.4, 0.5}},
	}
	path, _, err := hmm.ViterbiDecode([]int{0, 0, 2, 2})
	if err != nil {
		return 0, nil, err
	}
	return post["T"], path, nil
}

func main() {
	pRain, path, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("PGM P(Rain=T|WetGrass=T)=%.4f Viterbi=%v\n", pRain, path)
}
