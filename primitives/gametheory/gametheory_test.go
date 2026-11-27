package gametheory

import (
	"math"
	"testing"
)

func TestRegretMatchingBimatrixNashEquilibriaAndReplicatorDynamics(t *testing.T) {
	// 1. Rock-Paper-Scissors zero-sum Regret Matching -> unique Nash equilibrium (1/3, 1/3, 1/3)
	rps := [][]float64{
		{0, -1, 1},
		{1, 0, -1},
		{-1, 1, 0},
	}
	eq, err := SolveZeroSumRegretMatching(rps, 6000)
	if err != nil {
		t.Fatalf("SolveZeroSumRegretMatching failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		if math.Abs(eq.RowStrategy[i]-1.0/3.0) > 0.02 || math.Abs(eq.ColStrategy[i]-1.0/3.0) > 0.02 {
			t.Fatalf("expected (1/3,1/3,1/3) RPS equilibrium, got row=%v col=%v", eq.RowStrategy, eq.ColStrategy)
		}
	}
	if eq.Exploitability > 0.02 {
		t.Fatalf("expected near-zero RPS exploitability, got %.5f", eq.Exploitability)
	}

	// 2. General-sum Bimatrix Battle of the Sexes: 2 pure Nash equilibria ((1,0),(1,0)) and ((0,1),(0,1))
	// plus 1 mixed Nash equilibrium ((2/3, 1/3), (1/3, 2/3))!
	bosA := [][]float64{
		{2, 0},
		{0, 1},
	}
	bosB := [][]float64{
		{1, 0},
		{0, 2},
	}
	nashList, err := SolveBimatrixNashEquilibria(bosA, bosB)
	if err != nil {
		t.Fatalf("SolveBimatrixNashEquilibria failed: %v", err)
	}
	if len(nashList) != 3 {
		t.Fatalf("expected 3 Nash equilibria (2 pure + 1 mixed) in Battle of the Sexes, got %d: %+v", len(nashList), nashList)
	}
	foundMixed := false
	for _, ne := range nashList {
		if math.Abs(ne.RowStrategy[0]-2.0/3.0) < 1e-6 && math.Abs(ne.ColStrategy[0]-1.0/3.0) < 1e-6 {
			foundMixed = true
		}
	}
	if !foundMixed {
		t.Fatalf("expected to find exact mixed Nash equilibrium ((2/3, 1/3), (1/3, 2/3)), got %+v", nashList)
	}

	// 3. Evolutionary Replicator Dynamics on Hawk-Dove game (V=2, C=4 => ESS at p(Hawk) = V/C = 0.5)
	hawkDove := [][]float64{
		{-1, 2}, // Hawk vs (Hawk=(2-4)/2=-1, Dove=2)
		{0, 1},  // Dove vs (Hawk=0, Dove=2/2=1)
	}
	traj, err := SimulateReplicatorDynamics(hawkDove, []float64{0.8, 0.2}, 0.1, 300)
	if err != nil {
		t.Fatalf("SimulateReplicatorDynamics failed: %v", err)
	}
	final := traj[len(traj)-1]
	if math.Abs(final[0]-0.5) > 1e-3 || math.Abs(final[1]-0.5) > 1e-3 {
		t.Fatalf("expected Hawk-Dove replicator dynamics to converge to ESS (0.5, 0.5), got %v", final)
	}
}
