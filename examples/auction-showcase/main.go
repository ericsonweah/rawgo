package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/auction"
)

func runSummary() (auction.Outcome, error) {
	return auction.SolveCombinatorialVCG(auction.Config{
		NumItems: 2,
		Bids: []auction.PackageBid{
			{BidderID: "Bidder-A", Items: []int{0}, Value: 60},
			{BidderID: "Bidder-B", Items: []int{1}, Value: 70},
			{BidderID: "Bidder-C", Items: []int{0, 1}, Value: 110},
		},
		UniformMaxBound: 120,
	})
}

func main() {
	out, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Auction VCG: welfare=%.1f revenue=%.1f winners=%d IR=%v\n",
		out.OptimalSocialWelfare, out.TotalVCGRevenue, len(out.Winners), out.IndividuallyRational)
}
