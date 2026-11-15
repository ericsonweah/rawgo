package auction

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
)

// Version identifies the standalone semantic version of primitives/auction.
const Version = "v0.2.0"

var (
	// ErrInvalidBatchAuction indicates malformed orders, sides, prices, or quantities in ClearFrequentBatchAuction.
	ErrInvalidBatchAuction = errors.New("auction: invalid frequent batch auction configuration")
	// ErrInvalidTreasuryAuction indicates malformed offering amount, mechanism, rate, or bids in ClearMultiUnitTreasuryAuction.
	ErrInvalidTreasuryAuction = errors.New("auction: invalid sovereign treasury auction configuration")
)

// ============================================================================
// 1. Budish–Cramton–Shim Frequent Batch Auctions (ClearFrequentBatchAuction)
// ============================================================================

// BatchOrder represents a discrete-time buy or sell limit/market order in a Frequent Batch Auction.
type BatchOrder struct {
	OrderID         string `json:"orderId"`
	ParticipantID   string `json:"participantId,omitempty"`
	Side            string `json:"side"`                      // "BUY" or "SELL"
	OrderType       string `json:"orderType,omitempty"`       // "LIMIT" (default) or "MARKET"
	IsMarket        bool   `json:"isMarket,omitempty"`        // true for market orders
	LimitPriceTicks int64  `json:"limitPriceTicks,omitempty"` // > 0 for limit orders
	Quantity        int64  `json:"quantity"`                  // > 0 integer units/lots
}

// FrequentBatchConfig parameterizes a Budish–Cramton–Shim discrete-time uniform-price double auction.
type FrequentBatchConfig struct {
	BatchID             string       `json:"batchId,omitempty"`
	Symbol              string       `json:"symbol,omitempty"`
	TickSize            int64        `json:"tickSize,omitempty"`            // defaults to 1 tick
	ReferencePriceTicks int64        `json:"referencePriceTicks,omitempty"` // fallback clearing price if pure market-vs-market batch
	Orders              []BatchOrder `json:"orders"`
}

// StepCurvePoint records aggregate demand D(p), supply S(p), and matched volume min(D(p), S(p)) at candidate price tick p.
type StepCurvePoint struct {
	PriceTicks    int64 `json:"priceTicks"`
	DemandQty     int64 `json:"demandQty"`
	SupplyQty     int64 `json:"supplyQty"`
	MatchedVolume int64 `json:"matchedVolume"`
	NetImbalance  int64 `json:"netImbalance"` // DemandQty - SupplyQty
}

// BatchFillAllocation records an order's uniform-price execution in ClearFrequentBatchAuction.
type BatchFillAllocation struct {
	OrderID            string `json:"orderId"`
	ParticipantID      string `json:"participantId,omitempty"`
	Side               string `json:"side"`
	IsMarket           bool   `json:"isMarket"`
	LimitPriceTicks    int64  `json:"limitPriceTicks,omitempty"`
	RequestedQty       int64  `json:"requestedQty"`
	FilledQty          int64  `json:"filledQty"`
	UnfilledQty        int64  `json:"unfilledQty"`
	ClearingPriceTicks int64  `json:"clearingPriceTicks"`
	NotionalTicks      int64  `json:"notionalTicks"`
	ProRataRationed    bool   `json:"proRataRationed"`
}

// FrequentBatchOutcome summarizes the equilibrium clearing price p*, step curves, and conserved fills of a Frequent Batch Auction.
type FrequentBatchOutcome struct {
	BatchID                string                `json:"batchId,omitempty"`
	Symbol                 string                `json:"symbol,omitempty"`
	Cleared                bool                  `json:"cleared"`
	ClearingPriceTicks     int64                 `json:"clearingPriceTicks"`
	PriceIntervalLowTicks  int64                 `json:"priceIntervalLowTicks"`
	PriceIntervalHighTicks int64                 `json:"priceIntervalHighTicks"`
	MatchedVolume          int64                 `json:"matchedVolume"`
	TotalBuyFilled         int64                 `json:"totalBuyFilled"`
	TotalSellFilled        int64                 `json:"totalSellFilled"`
	DemandAtClearing       int64                 `json:"demandAtClearing"`
	SupplyAtClearing       int64                 `json:"supplyAtClearing"`
	ExactConservationOK    bool                  `json:"exactConservationOk"`
	StepCurve              []StepCurvePoint      `json:"stepCurve"`
	Allocations            []BatchFillAllocation `json:"allocations"`
}

type indexedBatchOrder struct {
	origIdx int
	ord     BatchOrder
}

// largestRemainderProRata allocates targetQty across positive capacities caps[0..k-1] (where sum(caps) > targetQty)
// using Hamilton's Largest-Remainder method in exact math/big.Int arithmetic, breaking exact remainder ties by earlier FIFO arrival index.
func largestRemainderProRata(caps []int64, origIndices []int, targetQty int64) []int64 {
	n := len(caps)
	awards := make([]int64, n)
	if n == 0 || targetQty <= 0 {
		return awards
	}

	totalCapBig := new(big.Int)
	for _, c := range caps {
		totalCapBig.Add(totalCapBig, big.NewInt(c))
	}
	targetBig := big.NewInt(targetQty)
	if totalCapBig.Cmp(targetBig) <= 0 {
		copy(awards, caps)
		return awards
	}

	type remRank struct {
		pos     int
		origIdx int
		rem     *big.Int
	}
	ranks := make([]remRank, n)
	var sumBase int64
	for i, c := range caps {
		num := new(big.Int).Mul(big.NewInt(c), targetBig)
		q, r := new(big.Int).QuoRem(num, totalCapBig, new(big.Int))
		base := q.Int64()
		awards[i] = base
		sumBase += base
		ranks[i] = remRank{pos: i, origIdx: origIndices[i], rem: r}
	}

	leftover := int(targetQty - sumBase)
	sort.Slice(ranks, func(i, j int) bool {
		cmp := ranks[i].rem.Cmp(ranks[j].rem)
		if cmp != 0 {
			return cmp > 0
		}
		return ranks[i].origIdx < ranks[j].origIdx
	})
	for k := 0; k < leftover && k < n; k++ {
		awards[ranks[k].pos]++
	}
	return awards
}

// ClearFrequentBatchAuction executes a Budish–Cramton–Shim discrete-time uniform-price double auction
// over exact int64 price ticks and quantities, breaking equilibrium price-interval ties via midpoint ticks
// and rationing marginal tied orders via deterministic largest-remainder pro-rata conservation.
func ClearFrequentBatchAuction(cfg FrequentBatchConfig) (FrequentBatchOutcome, error) {
	tickSize := cfg.TickSize
	if tickSize < 0 {
		return FrequentBatchOutcome{}, fmt.Errorf("%w: tickSize (%d) cannot be negative", ErrInvalidBatchAuction, tickSize)
	}
	if tickSize == 0 {
		tickSize = 1
	}
	if len(cfg.Orders) == 0 {
		return FrequentBatchOutcome{}, fmt.Errorf("%w: at least one order required", ErrInvalidBatchAuction)
	}

	seenIDs := make(map[string]struct{}, len(cfg.Orders))
	normOrders := make([]indexedBatchOrder, len(cfg.Orders))
	uniquePriceMap := make(map[int64]struct{})

	var marketBuyQty, marketSellQty int64
	hasBuy, hasSell := false, false

	for i, raw := range cfg.Orders {
		id := strings.TrimSpace(raw.OrderID)
		if id == "" {
			return FrequentBatchOutcome{}, fmt.Errorf("%w: orders[%d] missing orderId", ErrInvalidBatchAuction, i)
		}
		if _, dup := seenIDs[id]; dup {
			return FrequentBatchOutcome{}, fmt.Errorf("%w: duplicate orderId %q", ErrInvalidBatchAuction, id)
		}
		seenIDs[id] = struct{}{}

		side := strings.ToUpper(strings.TrimSpace(raw.Side))
		if side != "BUY" && side != "SELL" {
			return FrequentBatchOutcome{}, fmt.Errorf("%w: orders[%d] side must be BUY or SELL (got %q)", ErrInvalidBatchAuction, i, raw.Side)
		}
		if raw.Quantity <= 0 {
			return FrequentBatchOutcome{}, fmt.Errorf("%w: orders[%d] quantity (%d) must be > 0", ErrInvalidBatchAuction, i, raw.Quantity)
		}

		oType := strings.ToUpper(strings.TrimSpace(raw.OrderType))
		isMkt := raw.IsMarket || oType == "MARKET"
		if oType != "" && oType != "LIMIT" && oType != "MARKET" {
			return FrequentBatchOutcome{}, fmt.Errorf("%w: orders[%d] unsupported orderType %q", ErrInvalidBatchAuction, i, raw.OrderType)
		}
		if !isMkt {
			if raw.LimitPriceTicks <= 0 {
				return FrequentBatchOutcome{}, fmt.Errorf("%w: orders[%d] limitPriceTicks (%d) must be > 0", ErrInvalidBatchAuction, i, raw.LimitPriceTicks)
			}
			if raw.LimitPriceTicks%tickSize != 0 {
				return FrequentBatchOutcome{}, fmt.Errorf("%w: orders[%d] limitPriceTicks (%d) is not a multiple of tickSize (%d)",
					ErrInvalidBatchAuction, i, raw.LimitPriceTicks, tickSize)
			}
			uniquePriceMap[raw.LimitPriceTicks] = struct{}{}
		} else {
			if side == "BUY" {
				marketBuyQty += raw.Quantity
			} else {
				marketSellQty += raw.Quantity
			}
		}

		if side == "BUY" {
			hasBuy = true
		} else {
			hasSell = true
		}

		clean := raw
		clean.OrderID = id
		clean.ParticipantID = strings.TrimSpace(raw.ParticipantID)
		clean.Side = side
		clean.IsMarket = isMkt
		if isMkt {
			clean.OrderType = "MARKET"
			clean.LimitPriceTicks = 0
		} else {
			clean.OrderType = "LIMIT"
		}
		normOrders[i] = indexedBatchOrder{origIdx: i, ord: clean}
	}

	prices := make([]int64, 0, len(uniquePriceMap))
	for p := range uniquePriceMap {
		prices = append(prices, p)
	}
	sort.Slice(prices, func(i, j int) bool { return prices[i] < prices[j] })

	if len(prices) == 0 {
		// Pure market-order batch: require ReferencePriceTicks > 0 if both sides are present.
		if hasBuy && hasSell {
			if cfg.ReferencePriceTicks <= 0 || cfg.ReferencePriceTicks%tickSize != 0 {
				return FrequentBatchOutcome{}, fmt.Errorf("%w: pure market-order cross requires valid ReferencePriceTicks", ErrInvalidBatchAuction)
			}
			prices = []int64{cfg.ReferencePriceTicks}
		} else {
			allocs := make([]BatchFillAllocation, len(normOrders))
			for i, io := range normOrders {
				allocs[i] = BatchFillAllocation{
					OrderID:      io.ord.OrderID,
					ParticipantID: io.ord.ParticipantID,
					Side:         io.ord.Side,
					IsMarket:     io.ord.IsMarket,
					RequestedQty: io.ord.Quantity,
					UnfilledQty:  io.ord.Quantity,
				}
			}
			return FrequentBatchOutcome{
				BatchID:             cfg.BatchID,
				Symbol:              cfg.Symbol,
				Cleared:             false,
				ExactConservationOK: true,
				Allocations:         allocs,
			}, nil
		}
	}

	demandAt := func(p int64) int64 {
		d := marketBuyQty
		for _, io := range normOrders {
			if io.ord.Side == "BUY" && !io.ord.IsMarket && io.ord.LimitPriceTicks >= p {
				d += io.ord.Quantity
			}
		}
		return d
	}
	supplyAt := func(p int64) int64 {
		s := marketSellQty
		for _, io := range normOrders {
			if io.ord.Side == "SELL" && !io.ord.IsMarket && io.ord.LimitPriceTicks <= p {
				s += io.ord.Quantity
			}
		}
		return s
	}

	curve := make([]StepCurvePoint, len(prices))
	var maxMatchedVol int64
	for i, p := range prices {
		d := demandAt(p)
		s := supplyAt(p)
		m := min(d, s)
		if m > maxMatchedVol {
			maxMatchedVol = m
		}
		curve[i] = StepCurvePoint{
			PriceTicks:    p,
			DemandQty:     d,
			SupplyQty:     s,
			MatchedVolume: m,
			NetImbalance:  d - s,
		}
	}

	if maxMatchedVol == 0 {
		allocs := make([]BatchFillAllocation, len(normOrders))
		for i, io := range normOrders {
			allocs[i] = BatchFillAllocation{
				OrderID:         io.ord.OrderID,
				ParticipantID:   io.ord.ParticipantID,
				Side:            io.ord.Side,
				IsMarket:        io.ord.IsMarket,
				LimitPriceTicks: io.ord.LimitPriceTicks,
				RequestedQty:    io.ord.Quantity,
				UnfilledQty:     io.ord.Quantity,
			}
		}
		return FrequentBatchOutcome{
			BatchID:             cfg.BatchID,
			Symbol:              cfg.Symbol,
			Cleared:             false,
			ExactConservationOK: true,
			StepCurve:           curve,
			Allocations:         allocs,
		}, nil
	}

	// Because D(p) is non-increasing and S(p) is non-decreasing, V(p) = min(D(p), S(p)) is quasi-concave,
	// and its volume-maximizing set within [P_1, P_K] is a contiguous interval [pLow, pHigh].
	// Refine among volume-maximizing prices by minimum absolute imbalance |D(p) - S(p)| when imbalance varies,
	// then break remaining interval ties via exact midpoint tick!
	var minAbsImbalance int64 = math.MaxInt64
	for _, pt := range curve {
		if pt.MatchedVolume == maxMatchedVol {
			imb := pt.NetImbalance
			if imb < 0 {
				imb = -imb
			}
			if imb < minAbsImbalance {
				minAbsImbalance = imb
			}
		}
	}

	var pLow, pHigh int64
	var lowImb, highImb int64
	foundLow := false
	for _, pt := range curve {
		imb := pt.NetImbalance
		if imb < 0 {
			imb = -imb
		}
		if pt.MatchedVolume == maxMatchedVol && imb == minAbsImbalance {
			if !foundLow {
				pLow = pt.PriceTicks
				lowImb = pt.NetImbalance
				foundLow = true
			}
			pHigh = pt.PriceTicks
			highImb = pt.NetImbalance
		}
	}

	// Walrasian clearing price selection (Budish–Cramton–Shim 2015):
	//   - When Demand == Supply across [pLow, pHigh] (NetImbalance == 0), every price in [pLow, pHigh] clears
	//     with zero rationing and ties are broken via the exact midpoint tick.
	//   - When Demand > Supply (excess demand), p* = pHigh so strictly infra-marginal buyers (b_i > p*) fill 100%
	//     and only marginal tied buyers at p* are rationed.
	//   - When Supply > Demand (excess supply), p* = pLow so strictly infra-marginal sellers (s_j < p*) fill 100%
	//     and only marginal tied sellers at p* are rationed.
	var pStar int64
	switch {
	case highImb > 0:
		pStar = pHigh
	case lowImb < 0:
		pStar = pLow
	default:
		halfSteps := (pHigh - pLow) / (2 * tickSize)
		pStar = pLow + halfSteps*tickSize
	}

	dStar := demandAt(pStar)
	sStar := supplyAt(pStar)
	vStar := min(dStar, sStar)

	// Water-filling allocation by strict price priority, with Largest-Remainder pro-rata rationing on the marginal price tier.
	fillsByOrig := make([]int64, len(normOrders))
	rationedByOrig := make([]bool, len(normOrders))

	allocateSide := func(side string, totalTarget int64) {
		rem := totalTarget
		if rem <= 0 {
			return
		}

		// 1. Market orders on this side have strictly highest priority.
		var mktPos []int
		var mktCaps []int64
		var mktSum int64
		for _, io := range normOrders {
			if io.ord.Side == side && io.ord.IsMarket {
				mktPos = append(mktPos, io.origIdx)
				mktCaps = append(mktCaps, io.ord.Quantity)
				mktSum += io.ord.Quantity
			}
		}
		if len(mktPos) > 0 {
			if mktSum <= rem {
				for idx, orig := range mktPos {
					fillsByOrig[orig] = mktCaps[idx]
				}
				rem -= mktSum
			} else {
				awards := largestRemainderProRata(mktCaps, mktPos, rem)
				for idx, orig := range mktPos {
					fillsByOrig[orig] = awards[idx]
					rationedByOrig[orig] = true
				}
				return
			}
		}

		// 2. Eligible limit orders sorted by aggressiveness (BUY: price DESC; SELL: price ASC).
		var tierPrices []int64
		if side == "BUY" {
			for k := len(prices) - 1; k >= 0; k-- {
				if prices[k] >= pStar {
					tierPrices = append(tierPrices, prices[k])
				}
			}
		} else {
			for k := 0; k < len(prices); k++ {
				if prices[k] <= pStar {
					tierPrices = append(tierPrices, prices[k])
				}
			}
		}

		for _, tp := range tierPrices {
			if rem <= 0 {
				break
			}
			var tPos []int
			var tCaps []int64
			var tSum int64
			for _, io := range normOrders {
				if io.ord.Side == side && !io.ord.IsMarket && io.ord.LimitPriceTicks == tp {
					tPos = append(tPos, io.origIdx)
					tCaps = append(tCaps, io.ord.Quantity)
					tSum += io.ord.Quantity
				}
			}
			if tSum <= rem {
				for idx, orig := range tPos {
					fillsByOrig[orig] = tCaps[idx]
				}
				rem -= tSum
			} else {
				awards := largestRemainderProRata(tCaps, tPos, rem)
				for idx, orig := range tPos {
					fillsByOrig[orig] = awards[idx]
					rationedByOrig[orig] = true
				}
				rem = 0
				break
			}
		}
	}

	allocateSide("BUY", vStar)
	allocateSide("SELL", vStar)

	allocs := make([]BatchFillAllocation, len(normOrders))
	var sumBuy, sumSell int64
	for i, io := range normOrders {
		f := fillsByOrig[i]
		if io.ord.Side == "BUY" {
			sumBuy += f
		} else {
			sumSell += f
		}
		allocs[i] = BatchFillAllocation{
			OrderID:            io.ord.OrderID,
			ParticipantID:      io.ord.ParticipantID,
			Side:               io.ord.Side,
			IsMarket:           io.ord.IsMarket,
			LimitPriceTicks:    io.ord.LimitPriceTicks,
			RequestedQty:       io.ord.Quantity,
			FilledQty:          f,
			UnfilledQty:        io.ord.Quantity - f,
			ClearingPriceTicks: pStar,
			NotionalTicks:      f * pStar,
			ProRataRationed:    rationedByOrig[i],
		}
	}

	return FrequentBatchOutcome{
		BatchID:                cfg.BatchID,
		Symbol:                 cfg.Symbol,
		Cleared:                true,
		ClearingPriceTicks:     pStar,
		PriceIntervalLowTicks:  pLow,
		PriceIntervalHighTicks: pHigh,
		MatchedVolume:          vStar,
		TotalBuyFilled:         sumBuy,
		TotalSellFilled:        sumSell,
		DemandAtClearing:       dStar,
		SupplyAtClearing:       sStar,
		ExactConservationOK:    sumBuy == vStar && sumSell == vStar,
		StepCurve:              curve,
		Allocations:            allocs,
	}, nil
}

// ============================================================================
// 2. Multi-Unit Sovereign Treasury Auction (ClearMultiUnitTreasuryAuction)
// ============================================================================

// TreasuryAuctionMechanism selects Uniform Single-Price (Dutch) vs Discriminatory Multiple-Price clearing.
type TreasuryAuctionMechanism string

const (
	// TreasurySinglePrice clears all winning competitive and non-competitive bids at the uniform Stop-Out Rate.
	TreasurySinglePrice TreasuryAuctionMechanism = "SINGLE_PRICE"
	// TreasuryMultiplePrice clears each winning competitive bid at its own submitted rate and non-competitive bids at the quantity-weighted average winning rate.
	TreasuryMultiplePrice TreasuryAuctionMechanism = "MULTIPLE_PRICE"

	// DefaultTreasuryBidderCapBps is the U.S. Treasury 31 CFR § 356.22 primary-dealer 35% award concentration cap (3,500 bps).
	DefaultTreasuryBidderCapBps int64 = 3500
)

// TreasuryBid represents a primary-dealer competitive tender or priority non-competitive tender.
type TreasuryBid struct {
	BidID          string `json:"bidId,omitempty"`
	BidderID       string `json:"bidderId"`
	NonCompetitive bool   `json:"nonCompetitive,omitempty"`
	RateBps        int64  `json:"rateBps,omitempty"` // yield/discount rate in bps (lower = higher bond price = higher priority)
	Quantity       int64  `json:"quantity"`          // par amount in integer units / minor units (> 0)
}

// TreasuryAuctionConfig parameterizes a sovereign multi-unit Single-Price or Multiple-Price debt auction.
type TreasuryAuctionConfig struct {
	AuctionID         string                   `json:"auctionId,omitempty"`
	SecurityTerm      string                   `json:"securityTerm,omitempty"` // e.g. "10Y-UST", "13W-TBILL"
	Mechanism         TreasuryAuctionMechanism `json:"mechanism"`              // "SINGLE_PRICE" or "MULTIPLE_PRICE"
	OfferingAmount    int64                    `json:"offeringAmount"`         // total par offered (> 0)
	MaxBidderShareBps int64                    `json:"maxBidderShareBps,omitempty"` // defaults to 3500 (35% cap)
	WhenIssuedRateBps *int64                   `json:"whenIssuedRateBps,omitempty"` // optional WI reference rate for tail calculation
	Bids              []TreasuryBid            `json:"bids"`
}

// TreasuryAwardAllocation records the par award, cap shaving, and clearing rate for one submitted TreasuryBid.
type TreasuryAwardAllocation struct {
	BidID             string  `json:"bidId,omitempty"`
	BidderID          string  `json:"bidderId"`
	NonCompetitive    bool    `json:"nonCompetitive"`
	SubmittedRateBps  int64   `json:"submittedRateBps,omitempty"`
	AwardedRateBps    float64 `json:"awardedRateBps"`
	RequestedQuantity int64   `json:"requestedQuantity"`
	CapTrimmedQty     int64   `json:"capTrimmedQty"`
	AwardedQuantity   int64   `json:"awardedQuantity"`
	ProRataRationed   bool    `json:"proRataRationed"`
}

// TreasuryAuctionOutcome summarizes sovereign stop-out rate, bid-to-cover, 35%-capped dealer awards, and auction tail bps.
type TreasuryAuctionOutcome struct {
	AuctionID                  string                    `json:"auctionId,omitempty"`
	SecurityTerm               string                    `json:"securityTerm,omitempty"`
	Mechanism                  TreasuryAuctionMechanism  `json:"mechanism"`
	OfferingAmount             int64                     `json:"offeringAmount"`
	TotalTenderedQuantity      int64                     `json:"totalTenderedQuantity"`
	TotalAwardedQuantity       int64                     `json:"totalAwardedQuantity"`
	NonCompetitiveAwardedQty   int64                     `json:"nonCompetitiveAwardedQty"`
	CompetitiveAwardedQty      int64                     `json:"competitiveAwardedQty"`
	MaxAwardPerBidder          int64                     `json:"maxAwardPerBidder"`
	MaxBidderShareBps          int64                     `json:"maxBidderShareBps"`
	StopOutRateBps             int64                     `json:"stopOutRateBps"`
	LowAcceptedRateBps         int64                     `json:"lowAcceptedRateBps"`
	WeightedAvgAcceptedRateBps float64                   `json:"weightedAvgAcceptedRateBps"`
	StopOutTailBps             float64                   `json:"stopOutTailBps"`
	BidToCoverRatio            float64                   `json:"bidToCoverRatio"`
	BidToCoverBps              int64                     `json:"bidToCoverBps"`
	StopOutAllotmentBps        int64                     `json:"stopOutAllotmentBps"`
	Undersubscribed            bool                      `json:"undersubscribed"`
	BidderAwards               map[string]int64          `json:"bidderAwards"`
	Allocations                []TreasuryAwardAllocation `json:"allocations"`
}

func normalizeTreasuryMechanism(raw TreasuryAuctionMechanism) (TreasuryAuctionMechanism, error) {
	switch strings.ToUpper(strings.TrimSpace(string(raw))) {
	case "", "SINGLE_PRICE", "DUTCH", "UNIFORM":
		return TreasurySinglePrice, nil
	case "MULTIPLE_PRICE", "DISCRIMINATORY", "MULTI_PRICE":
		return TreasuryMultiplePrice, nil
	default:
		return "", fmt.Errorf("%w: unsupported mechanism %q (expected SINGLE_PRICE or MULTIPLE_PRICE)", ErrInvalidTreasuryAuction, raw)
	}
}

// ClearMultiUnitTreasuryAuction clears a sovereign primary-dealer debt auction under Single-Price (Dutch / Uniform Stop-Out)
// or Multiple-Price (Discriminatory) rules with non-competitive bid priority, per-bidder 35% concentration caps,
// deterministic pro-rata allotment at the stop-out rate, bid-to-cover ratio, and stop-out tail in basis points.
func ClearMultiUnitTreasuryAuction(cfg TreasuryAuctionConfig) (TreasuryAuctionOutcome, error) {
	if cfg.OfferingAmount <= 0 {
		return TreasuryAuctionOutcome{}, fmt.Errorf("%w: offeringAmount (%d) must be > 0", ErrInvalidTreasuryAuction, cfg.OfferingAmount)
	}
	if len(cfg.Bids) == 0 {
		return TreasuryAuctionOutcome{}, fmt.Errorf("%w: at least one bid is required", ErrInvalidTreasuryAuction)
	}
	mech, err := normalizeTreasuryMechanism(cfg.Mechanism)
	if err != nil {
		return TreasuryAuctionOutcome{}, err
	}

	capBps := cfg.MaxBidderShareBps
	if capBps < 0 || capBps > 10_000 {
		return TreasuryAuctionOutcome{}, fmt.Errorf("%w: maxBidderShareBps (%d) must be in [0, 10000]", ErrInvalidTreasuryAuction, capBps)
	}
	if capBps == 0 {
		capBps = DefaultTreasuryBidderCapBps
	}
	maxPerBidder := new(big.Int).Quo(
		new(big.Int).Mul(big.NewInt(cfg.OfferingAmount), big.NewInt(capBps)),
		big.NewInt(10_000),
	).Int64()
	if maxPerBidder <= 0 {
		maxPerBidder = 1
	}

	var totalTendered int64
	var nonCompIndices []int
	var compIndices []int

	for i, b := range cfg.Bids {
		if strings.TrimSpace(b.BidderID) == "" {
			return TreasuryAuctionOutcome{}, fmt.Errorf("%w: bids[%d] missing bidderId", ErrInvalidTreasuryAuction, i)
		}
		if b.Quantity <= 0 {
			return TreasuryAuctionOutcome{}, fmt.Errorf("%w: bids[%d] quantity (%d) must be > 0", ErrInvalidTreasuryAuction, i, b.Quantity)
		}
		if !b.NonCompetitive && b.RateBps < -10_000 {
			return TreasuryAuctionOutcome{}, fmt.Errorf("%w: bids[%d] invalid rateBps (%d)", ErrInvalidTreasuryAuction, i, b.RateBps)
		}
		totalTendered += b.Quantity
		if b.NonCompetitive {
			nonCompIndices = append(nonCompIndices, i)
		} else {
			compIndices = append(compIndices, i)
		}
	}

	awardedByBid := make([]int64, len(cfg.Bids))
	capTrimmedByBid := make([]int64, len(cfg.Bids))
	rationedByBid := make([]bool, len(cfg.Bids))
	bidderAwarded := make(map[string]int64)

	remOffering := cfg.OfferingAmount
	var nonCompAwarded, compAwarded int64

	// Step 1: Non-competitive priority allocation (subject to per-bidder 35% concentration cap).
	if len(nonCompIndices) > 0 && remOffering > 0 {
		eligCaps := make([]int64, len(nonCompIndices))
		stagedBidder := make(map[string]int64)
		var sumElig int64
		for k, bIdx := range nonCompIndices {
			bid := cfg.Bids[bIdx]
			bidder := strings.TrimSpace(bid.BidderID)
			remCap := maxPerBidder - bidderAwarded[bidder] - stagedBidder[bidder]
			if remCap < 0 {
				remCap = 0
			}
			elig := min(bid.Quantity, remCap)
			capTrimmedByBid[bIdx] = bid.Quantity - elig
			eligCaps[k] = elig
			stagedBidder[bidder] += elig
			sumElig += elig
		}
		if sumElig <= remOffering {
			for k, bIdx := range nonCompIndices {
				amt := eligCaps[k]
				awardedByBid[bIdx] = amt
				bidderAwarded[strings.TrimSpace(cfg.Bids[bIdx].BidderID)] += amt
				nonCompAwarded += amt
			}
			remOffering -= sumElig
		} else {
			awards := largestRemainderProRata(eligCaps, nonCompIndices, remOffering)
			for k, bIdx := range nonCompIndices {
				amt := awards[k]
				awardedByBid[bIdx] = amt
				rationedByBid[bIdx] = eligCaps[k] > 0
				bidderAwarded[strings.TrimSpace(cfg.Bids[bIdx].BidderID)] += amt
				nonCompAwarded += amt
			}
			remOffering = 0
		}
	}

	// Step 2: Sort competitive bids by RateBps ASC (lowest yield = highest bond price = highest priority), then FIFO arrival index.
	sort.SliceStable(compIndices, func(i, j int) bool {
		ri := cfg.Bids[compIndices[i]].RateBps
		rj := cfg.Bids[compIndices[j]].RateBps
		if ri != rj {
			return ri < rj
		}
		return compIndices[i] < compIndices[j]
	})

	var stopOutRate, lowRate int64
	hasCompWinner := false
	var stopOutAllotmentBps int64 = 10_000
	weightedRateNumer := new(big.Int)

	pos := 0
	for pos < len(compIndices) && remOffering > 0 {
		tierRate := cfg.Bids[compIndices[pos]].RateBps
		var tierBidIndices []int
		for pos < len(compIndices) && cfg.Bids[compIndices[pos]].RateBps == tierRate {
			tierBidIndices = append(tierBidIndices, compIndices[pos])
			pos++
		}

		eligCaps := make([]int64, len(tierBidIndices))
		stagedBidder := make(map[string]int64)
		var tierEligSum int64
		for k, bIdx := range tierBidIndices {
			bid := cfg.Bids[bIdx]
			bidder := strings.TrimSpace(bid.BidderID)
			remCap := maxPerBidder - bidderAwarded[bidder] - stagedBidder[bidder]
			if remCap < 0 {
				remCap = 0
			}
			elig := min(bid.Quantity, remCap)
			capTrimmedByBid[bIdx] = bid.Quantity - elig
			eligCaps[k] = elig
			stagedBidder[bidder] += elig
			tierEligSum += elig
		}

		if tierEligSum == 0 {
			continue
		}

		if !hasCompWinner {
			lowRate = tierRate
			hasCompWinner = true
		}
		stopOutRate = tierRate

		if tierEligSum <= remOffering {
			for k, bIdx := range tierBidIndices {
				amt := eligCaps[k]
				awardedByBid[bIdx] = amt
				bidderAwarded[strings.TrimSpace(cfg.Bids[bIdx].BidderID)] += amt
				compAwarded += amt
				weightedRateNumer.Add(weightedRateNumer, new(big.Int).Mul(big.NewInt(amt), big.NewInt(tierRate)))
			}
			remOffering -= tierEligSum
			stopOutAllotmentBps = 10_000
		} else {
			awards := largestRemainderProRata(eligCaps, tierBidIndices, remOffering)
			for k, bIdx := range tierBidIndices {
				amt := awards[k]
				awardedByBid[bIdx] = amt
				if eligCaps[k] > 0 {
					rationedByBid[bIdx] = true
				}
				bidderAwarded[strings.TrimSpace(cfg.Bids[bIdx].BidderID)] += amt
				compAwarded += amt
				weightedRateNumer.Add(weightedRateNumer, new(big.Int).Mul(big.NewInt(amt), big.NewInt(tierRate)))
			}
			stopOutAllotmentBps = new(big.Int).Quo(
				new(big.Int).Mul(big.NewInt(remOffering), big.NewInt(10_000)),
				big.NewInt(tierEligSum),
			).Int64()
			remOffering = 0
			break
		}
	}

	// Record cap trimming for unreached competitive bids if their bidder had already hit the 35% cap.
	for ; pos < len(compIndices); pos++ {
		bIdx := compIndices[pos]
		bid := cfg.Bids[bIdx]
		bidder := strings.TrimSpace(bid.BidderID)
		remCap := maxPerBidder - bidderAwarded[bidder]
		if remCap < 0 {
			remCap = 0
		}
		if bid.Quantity > remCap {
			capTrimmedByBid[bIdx] = bid.Quantity - remCap
		}
	}

	var weightedAvgRate float64
	if compAwarded > 0 {
		weightedAvgRate, _ = new(big.Rat).SetFrac(weightedRateNumer, big.NewInt(compAwarded)).Float64()
	} else {
		weightedAvgRate = float64(stopOutRate)
	}

	var tailBps float64
	if cfg.WhenIssuedRateBps != nil {
		tailBps = float64(stopOutRate - *cfg.WhenIssuedRateBps)
	} else if compAwarded > 0 {
		tailBps = float64(stopOutRate) - weightedAvgRate
	}

	totalAwarded := nonCompAwarded + compAwarded
	bidToCover, _ := new(big.Rat).SetFrac(big.NewInt(totalTendered), big.NewInt(cfg.OfferingAmount)).Float64()
	bidToCoverBps := new(big.Int).Quo(
		new(big.Int).Mul(big.NewInt(totalTendered), big.NewInt(10_000)),
		big.NewInt(cfg.OfferingAmount),
	).Int64()

	allocs := make([]TreasuryAwardAllocation, len(cfg.Bids))
	for i, b := range cfg.Bids {
		amt := awardedByBid[i]
		var clearRate float64
		if amt > 0 {
			if mech == TreasurySinglePrice {
				clearRate = float64(stopOutRate)
			} else {
				if b.NonCompetitive {
					clearRate = weightedAvgRate
				} else {
					clearRate = float64(b.RateBps)
				}
			}
		}
		allocs[i] = TreasuryAwardAllocation{
			BidID:             b.BidID,
			BidderID:          strings.TrimSpace(b.BidderID),
			NonCompetitive:    b.NonCompetitive,
			SubmittedRateBps:  b.RateBps,
			AwardedRateBps:    clearRate,
			RequestedQuantity: b.Quantity,
			CapTrimmedQty:     capTrimmedByBid[i],
			AwardedQuantity:   amt,
			ProRataRationed:   rationedByBid[i],
		}
	}

	return TreasuryAuctionOutcome{
		AuctionID:                  cfg.AuctionID,
		SecurityTerm:               cfg.SecurityTerm,
		Mechanism:                  mech,
		OfferingAmount:             cfg.OfferingAmount,
		TotalTenderedQuantity:      totalTendered,
		TotalAwardedQuantity:       totalAwarded,
		NonCompetitiveAwardedQty:   nonCompAwarded,
		CompetitiveAwardedQty:      compAwarded,
		MaxAwardPerBidder:          maxPerBidder,
		MaxBidderShareBps:          capBps,
		StopOutRateBps:             stopOutRate,
		LowAcceptedRateBps:         lowRate,
		WeightedAvgAcceptedRateBps: weightedAvgRate,
		StopOutTailBps:             tailBps,
		BidToCoverRatio:            bidToCover,
		BidToCoverBps:              bidToCoverBps,
		StopOutAllotmentBps:        stopOutAllotmentBps,
		Undersubscribed:            totalAwarded < cfg.OfferingAmount,
		BidderAwards:               bidderAwarded,
		Allocations:                allocs,
	}, nil
}

// ============================================================================
// 3. Combinatorial VCG Individual Rationality & DSIC Verifier (VerifyVCGProperties)
// ============================================================================

// VCGVerificationReport certifies Individual Rationality (IR), non-negative Clarke payments,
// and Dominant-Strategy Incentive Compatibility (DSIC) across unilateral misreport deviations.
type VCGVerificationReport struct {
	IndividuallyRational bool               `json:"individuallyRational"`
	IncentiveCompatible  bool               `json:"incentiveCompatible"`
	NoPositiveTransfers  bool               `json:"noPositiveTransfers"`
	TestedBidderCount    int                `json:"testedBidderCount"`
	TestedDeviations     int                `json:"testedDeviations"`
	MinWinnerUtility     float64            `json:"minWinnerUtility"`
	MaxUnilateralRegret  float64            `json:"maxUnilateralRegret"`
	BidderUtilities      map[string]float64 `json:"bidderUtilities"`
	TruthfulOutcome      Outcome            `json:"truthfulOutcome"`
}

// VerifyVCGProperties certifies Individual Rationality (utility_i >= 0 for every winner) and
// Truthful Incentive Compatibility (DSIC: no bidder gains strictly higher true quasi-linear utility
// via unilateral downward or upward valuation misreports) on SolveCombinatorialVCG.
func VerifyVCGProperties(cfg Config) (VCGVerificationReport, error) {
	truthful, err := SolveCombinatorialVCG(cfg)
	if err != nil {
		return VCGVerificationReport{}, err
	}

	const eps = 1e-9
	irOK := true
	noPosTransfers := true
	minWinUtil := 0.0
	if len(truthful.Winners) > 0 {
		minWinUtil = truthful.Winners[0].NetUtility
	}

	// Collect unique bidders and sum of all reported valuations for extreme overbid stress probes.
	var bidderOrder []string
	bidsByBidder := make(map[string][]int)
	var sumAllVals float64
	for idx, b := range cfg.Bids {
		if _, seen := bidsByBidder[b.BidderID]; !seen {
			bidderOrder = append(bidderOrder, b.BidderID)
		}
		bidsByBidder[b.BidderID] = append(bidsByBidder[b.BidderID], idx)
		sumAllVals += b.Value
	}

	truthfulUtility := make(map[string]float64, len(bidderOrder))
	truthfulPayment := make(map[string]float64, len(bidderOrder))
	for _, bID := range bidderOrder {
		truthfulUtility[bID] = 0
	}
	for _, w := range truthful.Winners {
		if w.VCGPayment < -eps {
			noPosTransfers = false
			irOK = false
		}
		if w.NetUtility < -eps {
			irOK = false
		}
		if w.NetUtility < minWinUtil {
			minWinUtil = w.NetUtility
		}
		truthfulUtility[w.BidderID] = w.NetUtility
		truthfulPayment[w.BidderID] = w.VCGPayment
	}

	icOK := true
	maxRegret := 0.0
	testedDeviations := 0

	evalMisreport := func(bidderID string, mutatedBids []PackageBid) error {
		testedDeviations++
		devOut, err := SolveCombinatorialVCG(Config{
			NumItems:        cfg.NumItems,
			Bids:            mutatedBids,
			UniformMaxBound: cfg.UniformMaxBound,
		})
		if err != nil {
			return err
		}
		// True quasi-linear utility under misreported play uses bidderID's TRUE valuation cfg.Bids[w.BidIndex].Value!
		devTrueUtil := 0.0
		for _, w := range devOut.Winners {
			if w.BidderID == bidderID {
				trueVal := cfg.Bids[w.BidIndex].Value
				devTrueUtil = trueVal - w.VCGPayment
				break
			}
		}
		regret := devTrueUtil - truthfulUtility[bidderID]
		if regret > maxRegret {
			maxRegret = regret
		}
		if regret > eps {
			icOK = false
		}
		return nil
	}

	scaleFactors := []float64{0.0, 0.10, 0.25, 0.50, 0.75, 0.90, 0.99, 1.01, 1.10, 1.25, 1.50, 2.0, 5.0}

	for _, bID := range bidderOrder {
		ownedIndices := bidsByBidder[bID]

		// 1. Uniform scaling across all XOR bids submitted by bidder bID (including dropout 0.0 and aggressive overbidding).
		for _, sf := range scaleFactors {
			mut := append([]PackageBid(nil), cfg.Bids...)
			for _, idx := range ownedIndices {
				mut[idx].Value = cfg.Bids[idx].Value * sf
			}
			if err := evalMisreport(bID, mut); err != nil {
				return VCGVerificationReport{}, err
			}
		}

		// 2. Extreme overbidding to force bidder bID into the winning set (even if bID lost truthfully),
		// plus boundary probes around bID's Clarke pivot threshold.
		for _, targetIdx := range ownedIndices {
			probes := []float64{
				sumAllVals + 100.0,
				math.Max(0, truthfulPayment[bID]-1e-3),
				truthfulPayment[bID] + 1e-3,
			}
			for _, pv := range probes {
				mut := append([]PackageBid(nil), cfg.Bids...)
				mut[targetIdx].Value = pv
				if err := evalMisreport(bID, mut); err != nil {
					return VCGVerificationReport{}, err
				}
			}
		}
	}

	if maxRegret < 1e-12 {
		maxRegret = 0
	}

	return VCGVerificationReport{
		IndividuallyRational: irOK,
		IncentiveCompatible:  icOK && irOK,
		NoPositiveTransfers:  noPosTransfers,
		TestedBidderCount:    len(bidderOrder),
		TestedDeviations:     testedDeviations,
		MinWinnerUtility:     minWinUtil,
		MaxUnilateralRegret:  maxRegret,
		BidderUtilities:      truthfulUtility,
		TruthfulOutcome:      truthful,
	}, nil
}
