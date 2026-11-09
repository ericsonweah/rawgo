package ai

import "testing"

func TestDecodeSequenceHMMInAI(t *testing.T) {
	res := DecodeSequenceHMM(
		[]float64{0.6, 0.4},
		[][]float64{{0.7, 0.3}, {0.4, 0.6}},
		[][]float64{{0.6, 0.3, 0.1}, {0.1, 0.4, 0.5}},
		[]int{0, 0, 2, 2},
	)
	if len(res.MAPStates) != 4 || res.MAPStates[0] != 0 || res.MAPStates[3] != 1 || res.Likelihood <= 0 {
		t.Fatalf("unexpected HMMDecodingResult: %+v", res)
	}
}
