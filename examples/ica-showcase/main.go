package main

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/ica"
)

func runShowcase() (ica.ICAResult, error) {
	T := 300
	s0 := make([]float64, T)
	s1 := make([]float64, T)
	A := [][]float64{{0.8, 0.5}, {-0.4, 0.9}}
	mix0 := make([]float64, T)
	mix1 := make([]float64, T)
	for i := 0; i < T; i++ {
		tm := float64(i) / float64(T)
		s0[i] = math.Sin(2.0 * math.Pi * 5.0 * tm)
		ph := 11.0 * tm
		s1[i] = 2.0 * (ph - math.Floor(ph+0.5))
		mix0[i] = A[0][0]*s0[i] + A[0][1]*s1[i]
		mix1[i] = A[1][0]*s0[i] + A[1][1]*s1[i]
	}
	return ica.RunFastICA(ica.ICARequest{
		MixedSignals: [][]float64{mix0, mix1},
		TrueSources:  [][]float64{s0, s1},
		MixingMatrix: A,
		Contrast:     "cube",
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
