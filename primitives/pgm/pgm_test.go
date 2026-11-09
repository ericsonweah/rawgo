package pgm

import (
	"math"
	"testing"
)

func TestBayesianNetworkVariableEliminationAndHMMViterbiForwardBackward(t *testing.T) {
	// 1. Classic Rain -> Sprinkler -> WetGrass Bayesian Network
	// Rain in {F, T}: P(R=F)=0.8, P(R=T)=0.2
	// Sprinkler | Rain in {F, T}:
	//   R=F: P(S=F)=0.6, P(S=T)=0.4
	//   R=T: P(S=F)=0.99, P(S=T)=0.01
	// WetGrass | Sprinkler, Rain in {F, T}:
	//   S=F, R=F: P(W=F)=1.0, P(W=T)=0.0
	//   S=F, R=T: P(W=F)=0.2, P(W=T)=0.8
	//   S=T, R=F: P(W=F)=0.1, P(W=T)=0.9
	//   S=T, R=T: P(W=F)=0.01, P(W=T)=0.99
	//
	// Analytical posterior P(Rain=T | WetGrass=T):
	// P(R=T, S=F, W=T) = 0.2 * 0.99 * 0.8 = 0.1584
	// P(R=T, S=T, W=T) = 0.2 * 0.01 * 0.99 = 0.00198
	//   -> P(R=T, W=T) = 0.16038
	// P(R=F, S=F, W=T) = 0.8 * 0.6 * 0.0 = 0.0
	// P(R=F, S=T, W=T) = 0.8 * 0.4 * 0.9 = 0.288
	//   -> P(W=T) = 0.16038 + 0.288 = 0.44838
	//   -> P(Rain=T | WetGrass=T) = 0.16038 / 0.44838 ≈ 0.3576876756
	bn := NewBayesianNetwork()
	bn.AddVariable("Rain", []string{"F", "T"})
	bn.AddVariable("Sprinkler", []string{"F", "T"})
	bn.AddVariable("WetGrass", []string{"F", "T"})

	if err := bn.AddFactor([]string{"Rain"}, []float64{0.8, 0.2}); err != nil {
		t.Fatalf("AddFactor Rain: %v", err)
	}
	if err := bn.AddFactor([]string{"Rain", "Sprinkler"}, []float64{
		0.6, 0.4,
		0.99, 0.01,
	}); err != nil {
		t.Fatalf("AddFactor Sprinkler: %v", err)
	}
	if err := bn.AddFactor([]string{"Sprinkler", "Rain", "WetGrass"}, []float64{
		1.0, 0.0,
		0.2, 0.8,
		0.1, 0.9,
		0.01, 0.99,
	}); err != nil {
		t.Fatalf("AddFactor WetGrass: %v", err)
	}

	post, err := bn.QueryVariableElimination("Rain", map[string]string{"WetGrass": "T"})
	if err != nil {
		t.Fatalf("QueryVariableElimination: %v", err)
	}
	wantRainTrue := 0.16038 / 0.44838
	if math.Abs(post["T"]-wantRainTrue) > 1e-9 {
		t.Fatalf("P(Rain=T | WetGrass=T) = %.10f, want %.10f", post["T"], wantRainTrue)
	}

	// 2. Hidden Markov Model: Dishonest Casino / Weather-Activity HMM
	// States: 0 = Sunny, 1 = Rainy
	// Observations: 0 = Walk, 1 = Shop, 2 = Clean
	hmm := &HMM{
		NumStates: 2,
		NumObs:    3,
		Pi:        []float64{0.6, 0.4},
		A: [][]float64{
			{0.7, 0.3},
			{0.4, 0.6},
		},
		B: [][]float64{
			{0.6, 0.3, 0.1}, // Sunny prefers Walk(0)
			{0.1, 0.4, 0.5}, // Rainy prefers Clean(2)
		},
	}

	obs := []int{0, 0, 2, 2, 2} // Walk, Walk, Clean, Clean, Clean
	path, logProb, err := hmm.ViterbiDecode(obs)
	if err != nil {
		t.Fatalf("ViterbiDecode: %v", err)
	}
	// First two steps should decode to Sunny(0), last three to Rainy(1)
	wantPath := []int{0, 0, 1, 1, 1}
	for i := range wantPath {
		if path[i] != wantPath[i] {
			t.Fatalf("Viterbi path = %v (logProb=%f), want %v", path, logProb, wantPath)
		}
	}

	gamma, likelihood, err := hmm.ForwardBackwardPosterior(obs)
	if err != nil {
		t.Fatalf("ForwardBackwardPosterior: %v", err)
	}
	if likelihood <= 0 || len(gamma) != len(obs) {
		t.Fatalf("unexpected likelihood=%f len(gamma)=%d", likelihood, len(gamma))
	}
	for tStep, g := range gamma {
		if math.Abs((g[0]+g[1])-1.0) > 1e-12 {
			t.Fatalf("posterior at t=%d does not sum to 1: %v", tStep, g)
		}
	}
}
