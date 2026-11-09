package mechanism

import (
	"math"
	"testing"
)

func TestVCGCombinatorialAuctionGaleShapleyAndMyersonOptimalAuction(t *testing.T) {
	// 1. VCG Combinatorial Auction over 2 items {0 (mask 1), 1 (mask 2), both (mask 3)}
	// Bidder A values item 0 at 60
	// Bidder B values item 1 at 70
	// Bidder C values bundle {0,1} at 110
	// Optimal social welfare: A gets {0} (60) + B gets {1} (70) = 130 > 110!
	// Clarke pivot payment for A: W(without A) = 110 (C wins {0,1}), others with A = 70 => payment_A = 110 - 70 = 40.
	// Clarke pivot payment for B: W(without B) = 110 (C wins {0,1}), others with B = 60 => payment_B = 110 - 60 = 50.
	vcgRes, err := SolveVCGCombinatorialAuction(2, []BundleBid{
		{BidderID: "bidder-A", BundleMask: 1, Valuation: 60},
		{BidderID: "bidder-B", BundleMask: 2, Valuation: 70},
		{BidderID: "bidder-C", BundleMask: 3, Valuation: 110},
	})
	if err != nil {
		t.Fatalf("SolveVCGCombinatorialAuction failed: %v", err)
	}
	if math.Abs(vcgRes.SocialWelfare-130.0) > 1e-9 || math.Abs(vcgRes.TotalRevenue-90.0) > 1e-9 {
		t.Fatalf("expected SocialWelfare=130 and TotalRevenue=90 (40+50), got %+v", vcgRes)
	}
	if math.Abs(vcgRes.Allocations[0].VCGPayment-40.0) > 1e-9 || math.Abs(vcgRes.Allocations[1].VCGPayment-50.0) > 1e-9 {
		t.Fatalf("unexpected Clarke pivot payments: %+v", vcgRes.Allocations)
	}

	// 2. Gale-Shapley Stable Matching (4 proposers, 4 reviewers)
	proposerPrefs := [][]int{
		{0, 1, 2, 3},
		{1, 0, 3, 2},
		{0, 2, 1, 3},
		{2, 3, 0, 1},
	}
	reviewerPrefs := [][]int{
		{2, 0, 1, 3},
		{0, 1, 2, 3},
		{3, 2, 0, 1},
		{1, 3, 0, 2},
	}
	matchRes, err := SolveGaleShapleyStableMatching(proposerPrefs, reviewerPrefs)
	if err != nil {
		t.Fatalf("SolveGaleShapleyStableMatching failed: %v", err)
	}
	if matchRes.BlockingPairs != 0 {
		t.Fatalf("expected 0 blocking pairs in Gale-Shapley matching, got %d", matchRes.BlockingPairs)
	}

	// 3. Myerson Optimal Auction with Asymmetric Uniform Priors
	// Bidder 1: Uniform[0, 100], Bid = 80 => phi_1(80) = 160 - 100 = 60
	// Bidder 2: Uniform[0, 200], Bid = 120 => phi_2(120) = 240 - 200 = 40
	// Even though Bidder 2 bid higher (120 > 80), Bidder 1 has higher virtual valuation (60 > 40)!
	// Winner is Bidder 1, paying p_1 = (40 + 100)/2 = 70!
	myersonRes, err := SolveMyersonOptimalAuction([]MyersonBidder{
		{BidderID: "enterprise-1", MinVal: 0, MaxVal: 100, Bid: 80},
		{BidderID: "whale-2", MinVal: 0, MaxVal: 200, Bid: 120},
	})
	if err != nil {
		t.Fatalf("SolveMyersonOptimalAuction failed: %v", err)
	}
	if myersonRes.WinnerID != "enterprise-1" || math.Abs(myersonRes.Payment-70.0) > 1e-9 {
		t.Fatalf("expected asymmetric Myerson winner enterprise-1 with payment 70, got %+v", myersonRes)
	}
}
