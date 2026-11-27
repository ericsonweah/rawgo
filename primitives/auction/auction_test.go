package auction

import (
	"math"
	"testing"
)

func TestSolveCombinatorialVCGClarkePivotAndTruthfulness(t *testing.T) {
	// 2 items {0, 1}:
	// Bidder A bids 60 for {0}
	// Bidder B bids 70 for {1}
	// Bidder C bids 110 for bundle {0, 1}
	// Optimal allocation: A gets {0} and B gets {1} with social welfare 60 + 70 = 130 > 110.
	// Clarke payment for A: welfare without A is max(70, 110) = 110; others with A is 70 -> p_A = 110 - 70 = 40.
	// Clarke payment for B: welfare without B is max(60, 110) = 110; others with B is 60 -> p_B = 110 - 60 = 50.
	out, err := SolveCombinatorialVCG(Config{
		NumItems: 2,
		Bids: []PackageBid{
			{BidderID: "Bidder-A", Items: []int{0}, Value: 60},
			{BidderID: "Bidder-B", Items: []int{1}, Value: 70},
			{BidderID: "Bidder-C", Items: []int{0, 1}, Value: 110},
		},
		UniformMaxBound: 120,
	})
	if err != nil {
		t.Fatalf("SolveCombinatorialVCG failed: %v", err)
	}
	if math.Abs(out.OptimalSocialWelfare-130) > 1e-9 {
		t.Fatalf("expected optimal social welfare 130, got %.4f", out.OptimalSocialWelfare)
	}
	if math.Abs(out.TotalVCGRevenue-90) > 1e-9 {
		t.Fatalf("expected total Clarke VCG revenue 40+50=90, got %.4f", out.TotalVCGRevenue)
	}
	if !out.IndividuallyRational || math.Abs(out.MyersonOptimalReserve-60) > 1e-9 {
		t.Fatalf("unexpected VCG invariants: %+v", out)
	}
}
