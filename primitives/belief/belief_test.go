package belief

import (
	"math"
	"testing"
)

func TestFuseEvidenceDempsterAndPignistic(t *testing.T) {
	// Classic sensor fusion over Frame = {alpha, beta, gamma}
	// Source 1 supports {alpha, beta} = 0.6, {alpha} = 0.3, Omega = 0.1
	// Source 2 supports {alpha} = 0.5, {beta, gamma} = 0.3, Omega = 0.2
	res, err := FuseEvidence(FusionRequest{
		Frame: []string{"alpha", "beta", "gamma"},
		Rule:  "dempster",
		Sources: [][]FocalSet{
			{
				{Elements: []string{"alpha", "beta"}, Mass: 0.6},
				{Elements: []string{"alpha"}, Mass: 0.3},
				{Elements: []string{"alpha", "beta", "gamma"}, Mass: 0.1},
			},
			{
				{Elements: []string{"alpha"}, Mass: 0.5},
				{Elements: []string{"beta", "gamma"}, Mass: 0.3},
				{Elements: []string{"alpha", "beta", "gamma"}, Mass: 0.2},
			},
		},
		Queries: [][]string{
			{"alpha"},
			{"beta"},
			{"alpha", "beta"},
		},
	})
	if err != nil {
		t.Fatalf("FuseEvidence failed: %v", err)
	}
	if !res.ValidMassSum || !res.SubadditiveVerified {
		t.Fatalf("expected valid mass sum and subadditivity: %+v", res)
	}
	if res.MostBetPHypothesis != "alpha" || res.MaxBetP <= 0.6 {
		t.Fatalf("expected alpha as dominant pignistic hypothesis, got %s (%v)", res.MostBetPHypothesis, res.MaxBetP)
	}
	// Conflict should be m1({alpha}) * m2({beta,gamma}) = 0.3 * 0.3 = 0.09
	if math.Abs(res.TotalConflictMass-0.09) > 1e-9 {
		t.Fatalf("expected conflict mass 0.09, got %v", res.TotalConflictMass)
	}
	betSum := 0.0
	for _, p := range res.PignisticProbabilities {
		betSum += p
	}
	if math.Abs(betSum-1.0) > 1e-9 {
		t.Fatalf("expected BetP sum 1.0, got %v", betSum)
	}
}
