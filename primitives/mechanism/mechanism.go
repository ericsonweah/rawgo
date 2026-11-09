// Package mechanism provides a zero-dependency algorithmic game theory and mechanism design
// engine implementing Vickrey-Clarke-Groves (VCG) combinatorial auctions with Clarke pivot
// payments, Gale-Shapley deferred-acceptance stable matching, and Myerson virtual-valuation
// revenue-maximizing auctions using only the Go standard library.
package mechanism

import (
	"errors"
	"math"
)

var (
	ErrInvalidAuctionInput  = errors.New("mechanism: invalid combinatorial auction items or bids")
	ErrInvalidMatchingPrefs = errors.New("mechanism: invalid or incomplete preference lists")
	ErrInvalidMyersonInput  = errors.New("mechanism: invalid Myerson bidder priors or bids")
)

// BundleBid represents a bidder's valuation for a subset of items encoded as an item bitmask.
type BundleBid struct {
	BidderID   string  `json:"bidder_id"`
	BundleMask uint32  `json:"bundle_mask"`
	Valuation  float64 `json:"valuation"`
}

// VCGWinnerAllocation records the bundle won, valuation, Clarke pivot payment, and net utility for a bidder.
type VCGWinnerAllocation struct {
	BidderID      string  `json:"bidder_id"`
	WonBundleMask uint32  `json:"won_bundle_mask"`
	Valuation     float64 `json:"valuation"`
	VCGPayment    float64 `json:"vcg_payment"`
	Utility       float64 `json:"utility"`
}

// VCGResult summarizes the social-welfare-maximizing allocation and truthful Clarke pivot payments.
type VCGResult struct {
	SocialWelfare float64               `json:"social_welfare"`
	TotalRevenue  float64               `json:"total_revenue"`
	Allocations   []VCGWinnerAllocation `json:"allocations"`
}

// SolveVCGCombinatorialAuction computes the exact social-welfare-maximizing allocation across
// numItems (1..20) and calculates each winning bidder's truthful Clarke pivot payment.
func SolveVCGCombinatorialAuction(numItems int, bids []BundleBid) (*VCGResult, error) {
	if numItems <= 0 || numItems > 20 || len(bids) == 0 {
		return nil, ErrInvalidAuctionInput
	}
	fullMask := uint32((1 << numItems) - 1)

	// Group bids by distinct bidder in deterministic order
	var bidderOrder []string
	bidderBids := make(map[string][]BundleBid)
	for _, b := range bids {
		if b.BidderID == "" || b.BundleMask == 0 || (b.BundleMask&^fullMask) != 0 || b.Valuation < 0 {
			return nil, ErrInvalidAuctionInput
		}
		if _, seen := bidderBids[b.BidderID]; !seen {
			bidderOrder = append(bidderOrder, b.BidderID)
		}
		bidderBids[b.BidderID] = append(bidderBids[b.BidderID], b)
	}

	numBidders := len(bidderOrder)
	// Solve maximum social welfare when excluding a specific bidderIdx (-1 means include all)
	solveWelfare := func(excludeIdx int) (float64, []uint32, []float64) {
		bestWelfare := 0.0
		bestMasks := make([]uint32, numBidders)
		bestVals := make([]float64, numBidders)

		curMasks := make([]uint32, numBidders)
		curVals := make([]float64, numBidders)

		var dfs func(idx int, usedMask uint32, accWelfare float64)
		dfs = func(idx int, usedMask uint32, accWelfare float64) {
			if idx == numBidders {
				if accWelfare > bestWelfare {
					bestWelfare = accWelfare
					copy(bestMasks, curMasks)
					copy(bestVals, curVals)
				}
				return
			}
			// Option 0: bidder idx gets empty bundle
			curMasks[idx] = 0
			curVals[idx] = 0
			dfs(idx+1, usedMask, accWelfare)

			if idx == excludeIdx {
				return
			}
			// Option 1..k: bidder idx gets one of their non-overlapping bundle bids
			for _, bid := range bidderBids[bidderOrder[idx]] {
				if (usedMask & bid.BundleMask) == 0 {
					curMasks[idx] = bid.BundleMask
					curVals[idx] = bid.Valuation
					dfs(idx+1, usedMask|bid.BundleMask, accWelfare+bid.Valuation)
				}
			}
		}
		dfs(0, 0, 0)
		return bestWelfare, bestMasks, bestVals
	}

	totalWelfare, wonMasks, wonVals := solveWelfare(-1)
	allocations := make([]VCGWinnerAllocation, numBidders)
	totalRev := 0.0

	for i, bidderID := range bidderOrder {
		payment := 0.0
		if wonMasks[i] != 0 {
			welfareWithoutI, _, _ := solveWelfare(i)
			othersWelfareWithI := totalWelfare - wonVals[i]
			payment = math.Max(0, welfareWithoutI-othersWelfareWithI)
		}
		utility := wonVals[i] - payment
		totalRev += payment
		allocations[i] = VCGWinnerAllocation{
			BidderID:      bidderID,
			WonBundleMask: wonMasks[i],
			Valuation:     wonVals[i],
			VCGPayment:    payment,
			Utility:       utility,
		}
	}

	return &VCGResult{
		SocialWelfare: totalWelfare,
		TotalRevenue:  totalRev,
		Allocations:   allocations,
	}, nil
}

// StableMatchingResult holds the proposer-optimal Gale-Shapley matching and stability check.
type StableMatchingResult struct {
	ProposerToReviewer []int `json:"proposer_to_reviewer"`
	ReviewerToProposer []int `json:"reviewer_to_proposer"`
	ProposalsCount     int   `json:"proposals_count"`
	BlockingPairs      int   `json:"blocking_pairs"`
}

// SolveGaleShapleyStableMatching computes the proposer-optimal stable matching for N proposers
// and N reviewers using the O(N^2) Gale-Shapley deferred acceptance algorithm.
func SolveGaleShapleyStableMatching(proposerPrefs, reviewerPrefs [][]int) (*StableMatchingResult, error) {
	n := len(proposerPrefs)
	if n == 0 || len(reviewerPrefs) != n {
		return nil, ErrInvalidMatchingPrefs
	}

	// Build reviewer rank lookup table: reviewerRank[r][p] = rank of proposer p (smaller is better)
	reviewerRank := make([][]int, n)
	for r := 0; r < n; r++ {
		if len(reviewerPrefs[r]) != n {
			return nil, ErrInvalidMatchingPrefs
		}
		reviewerRank[r] = make([]int, n)
		for idx := range reviewerRank[r] {
			reviewerRank[r][idx] = -1
		}
		for rank, p := range reviewerPrefs[r] {
			if p < 0 || p >= n || reviewerRank[r][p] != -1 {
				return nil, ErrInvalidMatchingPrefs
			}
			reviewerRank[r][p] = rank
		}
	}

	for p := 0; p < n; p++ {
		if len(proposerPrefs[p]) != n {
			return nil, ErrInvalidMatchingPrefs
		}
		seen := make([]bool, n)
		for _, r := range proposerPrefs[p] {
			if r < 0 || r >= n || seen[r] {
				return nil, ErrInvalidMatchingPrefs
			}
			seen[r] = true
		}
	}

	propMatch := make([]int, n)
	revMatch := make([]int, n)
	nextChoice := make([]int, n)
	freeProposers := make([]int, n)
	for i := 0; i < n; i++ {
		propMatch[i] = -1
		revMatch[i] = -1
		freeProposers[i] = i
	}

	proposals := 0
	for len(freeProposers) > 0 {
		p := freeProposers[0]
		freeProposers = freeProposers[1:]

		r := proposerPrefs[p][nextChoice[p]]
		nextChoice[p]++
		proposals++

		curPartner := revMatch[r]
		if curPartner == -1 {
			revMatch[r] = p
			propMatch[p] = r
		} else if reviewerRank[r][p] < reviewerRank[r][curPartner] {
			revMatch[r] = p
			propMatch[p] = r
			propMatch[curPartner] = -1
			freeProposers = append(freeProposers, curPartner)
		} else {
			freeProposers = append(freeProposers, p)
		}
	}

	blocking := CountBlockingPairs(propMatch, proposerPrefs, reviewerPrefs)
	return &StableMatchingResult{
		ProposerToReviewer: propMatch,
		ReviewerToProposer: revMatch,
		ProposalsCount:     proposals,
		BlockingPairs:      blocking,
	}, nil
}

// CountBlockingPairs returns the number of unstable blocking pairs (p, r) where p prefers r
// over p's assigned partner AND r prefers p over r's assigned partner.
func CountBlockingPairs(propMatch []int, proposerPrefs, reviewerPrefs [][]int) int {
	n := len(propMatch)
	revMatch := make([]int, n)
	revRank := make([][]int, n)
	for r := 0; r < n; r++ {
		revRank[r] = make([]int, n)
		for rank, p := range reviewerPrefs[r] {
			revRank[r][p] = rank
		}
	}
	for p, r := range propMatch {
		if r >= 0 && r < n {
			revMatch[r] = p
		}
	}

	blocking := 0
	for p := 0; p < n; p++ {
		assignedR := propMatch[p]
		for _, r := range proposerPrefs[p] {
			if r == assignedR {
				break // only check reviewers strictly preferred to assignedR
			}
			assignedP := revMatch[r]
			if revRank[r][p] < revRank[r][assignedP] {
				blocking++
			}
		}
	}
	return blocking
}

// MyersonBidder represents a bidder with uniform prior on [MinVal, MaxVal] and realized Bid.
type MyersonBidder struct {
	BidderID string  `json:"bidder_id"`
	MinVal   float64 `json:"min_val"`
	MaxVal   float64 `json:"max_val"`
	Bid      float64 `json:"bid"`
}

// MyersonAuctionResult reports the revenue-optimal Myerson allocation and payment.
type MyersonAuctionResult struct {
	WinnerID         string    `json:"winner_id"`
	WinningBid       float64   `json:"winning_bid"`
	VirtualValuation float64   `json:"virtual_valuation"`
	ReservePrice     float64   `json:"reserve_price"`
	Payment          float64   `json:"payment"`
	VirtualVals      []float64 `json:"virtual_vals"`
}

// SolveMyersonOptimalAuction evaluates virtual valuations phi_i(v_i) = 2*v_i - b_i for bidders
// drawn from Uniform[a_i, b_i] and computes the truthful threshold payment.
func SolveMyersonOptimalAuction(bidders []MyersonBidder) (*MyersonAuctionResult, error) {
	if len(bidders) == 0 {
		return nil, ErrInvalidMyersonInput
	}
	virtuals := make([]float64, len(bidders))
	winnerIdx := -1
	bestVirtual := 0.0 // reserve threshold in virtual valuation space is 0.0
	secondVirtual := 0.0

	for i, b := range bidders {
		if b.BidderID == "" || b.MaxVal <= b.MinVal || b.Bid < b.MinVal || b.Bid > b.MaxVal {
			return nil, ErrInvalidMyersonInput
		}
		// For Uniform[a_i, b_i], F(v) = (v - a_i)/(b_i - a_i), f(v) = 1/(b_i - a_i)
		// Virtual valuation phi_i(v) = v - (1 - F(v))/f(v) = 2*v - b_i
		phi := 2.0*b.Bid - b.MaxVal
		virtuals[i] = phi
		if phi > bestVirtual {
			secondVirtual = bestVirtual
			bestVirtual = phi
			winnerIdx = i
		} else if phi > secondVirtual {
			secondVirtual = phi
		}
	}

	if winnerIdx == -1 {
		return &MyersonAuctionResult{
			WinnerID:    "",
			VirtualVals: virtuals,
		}, nil
	}

	win := bidders[winnerIdx]
	reserve := math.Max(win.MinVal, 0.5*win.MaxVal)
	// Threshold bid where phi_{winner}(p) == secondVirtual => 2*p - b_{winner} = secondVirtual => p = (secondVirtual + b_{winner})/2
	payment := math.Max(reserve, 0.5*(secondVirtual+win.MaxVal))

	return &MyersonAuctionResult{
		WinnerID:         win.BidderID,
		WinningBid:       win.Bid,
		VirtualValuation: bestVirtual,
		ReservePrice:     reserve,
		Payment:          payment,
		VirtualVals:      virtuals,
	}, nil
}
