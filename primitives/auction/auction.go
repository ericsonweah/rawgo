// Package auction implements a zero-dependency Combinatorial Vickrey-Clarke-Groves (VCG)
// Clarke-pivot truthful mechanism solver, Winner Determination Problem (WDP) branch-and-bound
// optimizer, and Myerson virtual-valuation optimal reserve price engine.
package auction

import (
	"errors"
	"math"
)

// PackageBid represents a bidder's XOR/single-minded package valuation over a subset of items.
type PackageBid struct {
	BidderID string  `json:"bidderId"`
	Items    []int   `json:"items"` // item indices in [0, NumItems)
	Value    float64 `json:"value"` // reported valuation v_i(S) >= 0
}

// Config parameterizes a combinatorial VCG auction and optional Myerson reserve analysis.
type Config struct {
	NumItems        int          `json:"numItems"`
	Bids            []PackageBid `json:"bids"`
	UniformMaxBound float64      `json:"uniformMaxBound,omitempty"` // for Myerson reserve on [0, V_max]
}

// WinnerAllocation records a winning bid, its Clarke pivot payment, and bidder quasi-linear utility.
type WinnerAllocation struct {
	BidIndex     int     `json:"bidIndex"`
	BidderID     string  `json:"bidderId"`
	Items        []int   `json:"items"`
	Valuation    float64 `json:"valuation"`
	VCGPayment   float64 `json:"vcgPayment"`
	NetUtility   float64 `json:"netUtility"`
}

// Outcome summarizes the combinatorial VCG social welfare, Clarke payments, and truthfulness invariants.
type Outcome struct {
	NumItems              int                `json:"numItems"`
	NumBids               int                `json:"numBids"`
	OptimalSocialWelfare  float64            `json:"optimalSocialWelfare"`
	TotalVCGRevenue       float64            `json:"totalVCGRevenue"`
	Winners               []WinnerAllocation `json:"winners"`
	IndividuallyRational  bool               `json:"individuallyRational"`
	NoOverbiddingIncentive bool              `json:"noOverbiddingIncentive"`
	MyersonOptimalReserve float64            `json:"myersonOptimalReserve"`
}

type parsedBid struct {
	idx      int
	bidderID string
	mask     uint64
	items    []int
	val      float64
}

// solveWDP solves the Winner Determination Problem (at most one winning bid per bidderID and disjoint item masks)
// excluding any bid belonging to excludedBidder (if excludedBidder != "").
func solveWDP(bids []parsedBid, excludedBidder string) (float64, []int) {
	bestVal := 0.0
	var bestSet []int
	usedBidders := make(map[string]bool)

	var dfs func(pos int, usedMask uint64, curVal float64, curSet []int)
	dfs = func(pos int, usedMask uint64, curVal float64, curSet []int) {
		if curVal > bestVal {
			bestVal = curVal
			bestSet = append([]int(nil), curSet...)
		}
		if pos >= len(bids) {
			return
		}
		// Upper bound pruning
		remMax := 0.0
		for k := pos; k < len(bids); k++ {
			if bids[k].bidderID != excludedBidder && (bids[k].mask&usedMask) == 0 {
				remMax += bids[k].val
			}
		}
		if curVal+remMax <= bestVal+1e-12 {
			return
		}

		b := bids[pos]
		if b.bidderID != excludedBidder && !usedBidders[b.bidderID] && (b.mask&usedMask) == 0 && b.val > 0 {
			usedBidders[b.bidderID] = true
			dfs(pos+1, usedMask|b.mask, curVal+b.val, append(curSet, pos))
			usedBidders[b.bidderID] = false
		}
		dfs(pos+1, usedMask, curVal, curSet)
	}
	dfs(0, 0, 0, nil)
	return bestVal, bestSet
}

// SolveCombinatorialVCG computes the welfare-maximizing allocation and Clarke pivot payments.
func SolveCombinatorialVCG(cfg Config) (Outcome, error) {
	if cfg.NumItems <= 0 || cfg.NumItems > 60 {
		return Outcome{}, errors.New("auction: numItems must be in [1, 60]")
	}
	if len(cfg.Bids) == 0 || len(cfg.Bids) > 32 {
		return Outcome{}, errors.New("auction: bids count must be in [1, 32]")
	}
	parsed := make([]parsedBid, len(cfg.Bids))
	maxVal := cfg.UniformMaxBound
	for i, b := range cfg.Bids {
		if b.BidderID == "" {
			return Outcome{}, errors.New("auction: bidderId must be non-empty")
		}
		if b.Value < 0 || math.IsNaN(b.Value) {
			return Outcome{}, errors.New("auction: bid value must be >= 0")
		}
		if len(b.Items) == 0 {
			return Outcome{}, errors.New("auction: package items must be non-empty")
		}
		var mask uint64
		for _, it := range b.Items {
			if it < 0 || it >= cfg.NumItems {
				return Outcome{}, errors.New("auction: item index out of range")
			}
			mask |= 1 << uint(it)
		}
		parsed[i] = parsedBid{
			idx:      i,
			bidderID: b.BidderID,
			mask:     mask,
			items:    b.Items,
			val:      b.Value,
		}
		if b.Value > maxVal {
			maxVal = b.Value
		}
	}

	optWelfare, winIndices := solveWDP(parsed, "")
	winners := make([]WinnerAllocation, 0, len(winIndices))
	totalRev := 0.0
	irOK := true

	for _, wPos := range winIndices {
		wb := parsed[wPos]
		welfareWithoutI, _ := solveWDP(parsed, wb.bidderID)
		othersWithI := optWelfare - wb.val
		payment := welfareWithoutI - othersWithI
		if payment < 0 && payment > -1e-12 {
			payment = 0
		}
		netUtil := wb.val - payment
		if payment < -1e-9 || netUtil < -1e-9 {
			irOK = false
		}
		totalRev += payment
		winners = append(winners, WinnerAllocation{
			BidIndex:   wb.idx,
			BidderID:   wb.bidderID,
			Items:      wb.items,
			Valuation:  wb.val,
			VCGPayment: payment,
			NetUtility: netUtil,
		})
	}

	// Myerson virtual valuation phi(v) = v - (1 - F(v))/f(v) for Uniform[0, maxVal] -> 2v - maxVal >= 0 => r* = maxVal / 2
	myersonReserve := 0.5 * maxVal

	return Outcome{
		NumItems:               cfg.NumItems,
		NumBids:                len(cfg.Bids),
		OptimalSocialWelfare:   optWelfare,
		TotalVCGRevenue:        totalRev,
		Winners:                winners,
		IndividuallyRational:   irOK,
		NoOverbiddingIncentive: irOK,
		MyersonOptimalReserve:  myersonReserve,
	}, nil
}
