// Origin: github.com/ericsonweah/rawgo/primitives/mechanism (VCG Combinatorial Settlement & Clarke Pivot Clearing)
package payment

import "errors"

// CombinatorialBid represents a tenant's bid in minor currency units (cents) for a bundle bitmask.
type CombinatorialBid struct {
	BidderID   string `json:"bidder_id"`
	BundleMask uint32 `json:"bundle_mask"`
	AmountCents int64 `json:"amount_cents"`
}

// VCGSettlementLine records the winning bundle, bid, Clarke pivot charge, and buyer surplus.
type VCGSettlementLine struct {
	BidderID        string `json:"bidder_id"`
	WonBundleMask   uint32 `json:"won_bundle_mask"`
	BidCents        int64  `json:"bid_cents"`
	VCGChargeCents  int64  `json:"vcg_charge_cents"`
	SurplusCents    int64  `json:"surplus_cents"`
}

// VCGSettlementReport summarizes a VCG combinatorial clearing settlement.
type VCGSettlementReport struct {
	SocialWelfareCents int64               `json:"social_welfare_cents"`
	TotalClearingCents int64               `json:"total_clearing_cents"`
	Settlements        []VCGSettlementLine `json:"settlements"`
}

// SettleVCGCombinatorialBids clears a combinatorial bundle auction using exact VCG Clarke pivot pricing.
func SettleVCGCombinatorialBids(numItems int, bids []CombinatorialBid) (*VCGSettlementReport, error) {
	if numItems <= 0 || numItems > 20 || len(bids) == 0 {
		return nil, errors.New("payment: invalid VCG combinatorial auction parameters")
	}
	fullMask := uint32((1 << numItems) - 1)
	var order []string
	grouped := make(map[string][]CombinatorialBid)
	for _, b := range bids {
		if b.BidderID == "" || b.BundleMask == 0 || (b.BundleMask&^fullMask) != 0 || b.AmountCents < 0 {
			return nil, errors.New("payment: invalid combinatorial bid")
		}
		if _, ok := grouped[b.BidderID]; !ok {
			order = append(order, b.BidderID)
		}
		grouped[b.BidderID] = append(grouped[b.BidderID], b)
	}

	n := len(order)
	solveWelfare := func(exclude int) (int64, []uint32, []int64) {
		bestW := int64(0)
		bestM := make([]uint32, n)
		bestV := make([]int64, n)
		curM := make([]uint32, n)
		curV := make([]int64, n)

		var dfs func(idx int, used uint32, acc int64)
		dfs = func(idx int, used uint32, acc int64) {
			if idx == n {
				if acc > bestW {
					bestW = acc
					copy(bestM, curM)
					copy(bestV, curV)
				}
				return
			}
			curM[idx] = 0
			curV[idx] = 0
			dfs(idx+1, used, acc)
			if idx == exclude {
				return
			}
			for _, b := range grouped[order[idx]] {
				if (used & b.BundleMask) == 0 {
					curM[idx] = b.BundleMask
					curV[idx] = b.AmountCents
					dfs(idx+1, used|b.BundleMask, acc+b.AmountCents)
				}
			}
		}
		dfs(0, 0, 0)
		return bestW, bestM, bestV
	}

	totalW, wonM, wonV := solveWelfare(-1)
	lines := make([]VCGSettlementLine, n)
	var totalClearing int64
	for i, id := range order {
		var charge int64
		if wonM[i] != 0 {
			wWithout, _, _ := solveWelfare(i)
			othersWith := totalW - wonV[i]
			if wWithout > othersWith {
				charge = wWithout - othersWith
			}
		}
		totalClearing += charge
		lines[i] = VCGSettlementLine{
			BidderID:       id,
			WonBundleMask:  wonM[i],
			BidCents:       wonV[i],
			VCGChargeCents: charge,
			SurplusCents:   wonV[i] - charge,
		}
	}

	return &VCGSettlementReport{
		SocialWelfareCents: totalW,
		TotalClearingCents: totalClearing,
		Settlements:        lines,
	}, nil
}
