package orderbook

import (
	"errors"
	"math"
	"sort"
)

// Order represents a resting or incoming order in the Price-Time Priority Limit Order Book.
type Order struct {
	ID        string `json:"id"`
	Side      string `json:"side"` // "BUY" or "SELL"
	Type      string `json:"type"` // "LIMIT", "IOC", "FOK", "MARKET"
	Price     int64  `json:"price"`
	Quantity  int64  `json:"quantity"`
	Remaining int64  `json:"remaining"`
	Sequence  uint64 `json:"sequence"`
}

// TradeFill represents a matched execution between an aggressive taker and a resting maker order.
type TradeFill struct {
	BuyOrderID  string `json:"buy_order_id"`
	SellOrderID string `json:"sell_order_id"`
	Price       int64  `json:"price"`
	Quantity    int64  `json:"quantity"`
	Sequence    uint64 `json:"sequence"`
}

// OrderBookMetrics summarizes top-of-book, depth imbalance, and cumulative execution VWAP.
type OrderBookMetrics struct {
	Symbol            string  `json:"symbol"`
	BestBid           int64   `json:"best_bid"`
	BestAsk           int64   `json:"best_ask"`
	Spread            int64   `json:"spread"`
	MidPrice          float64 `json:"mid_price"`
	BidVolume         int64   `json:"bid_volume"`
	AskVolume         int64   `json:"ask_volume"`
	Imbalance         float64 `json:"imbalance"`
	VWAP              float64 `json:"vwap"`
	TotalTradedVolume int64   `json:"total_traded_volume"`
}

// LimitOrderBook implements a deterministic Price-Time Priority (FIFO) continuous double auction.
type LimitOrderBook struct {
	Symbol        string
	bids          []*Order // sorted by Price DESC, then Sequence ASC
	asks          []*Order // sorted by Price ASC, then Sequence ASC
	seq           uint64
	tradedNotional int64
	tradedVolume   int64
}

// NewLimitOrderBook constructs an empty Price-Time Priority limit order book for symbol.
func NewLimitOrderBook(symbol string) *LimitOrderBook {
	return &LimitOrderBook{Symbol: symbol}
}

func (b *LimitOrderBook) sortBooks() {
	sort.SliceStable(b.bids, func(i, j int) bool {
		if b.bids[i].Price != b.bids[j].Price {
			return b.bids[i].Price > b.bids[j].Price
		}
		return b.bids[i].Sequence < b.bids[j].Sequence
	})
	sort.SliceStable(b.asks, func(i, j int) bool {
		if b.asks[i].Price != b.asks[j].Price {
			return b.asks[i].Price < b.asks[j].Price
		}
		return b.asks[i].Sequence < b.asks[j].Sequence
	})
}

func (b *LimitOrderBook) availableFillQty(side, orderType string, limitPrice int64) int64 {
	var avail int64
	if side == "BUY" {
		for _, ask := range b.asks {
			if orderType != "MARKET" && ask.Price > limitPrice {
				break
			}
			avail += ask.Remaining
		}
	} else {
		for _, bid := range b.bids {
			if orderType != "MARKET" && bid.Price < limitPrice {
				break
			}
			avail += bid.Remaining
		}
	}
	return avail
}

// SubmitOrder processes an incoming LIMIT, IOC, FOK, or MARKET order using Price-Time Priority.
func (b *LimitOrderBook) SubmitOrder(id, side, orderType string, price, quantity int64) ([]TradeFill, error) {
	if side != "BUY" && side != "SELL" {
		return nil, errors.New("orderbook: side must be BUY or SELL")
	}
	if orderType == "" {
		orderType = "LIMIT"
	}
	if orderType != "LIMIT" && orderType != "IOC" && orderType != "FOK" && orderType != "MARKET" {
		return nil, errors.New("orderbook: unsupported order type")
	}
	if quantity <= 0 || (orderType != "MARKET" && price <= 0) {
		return nil, errors.New("orderbook: positive price and quantity required")
	}

	b.seq++
	incoming := &Order{
		ID:        id,
		Side:      side,
		Type:      orderType,
		Price:     price,
		Quantity:  quantity,
		Remaining: quantity,
		Sequence:  b.seq,
	}

	// Atomic Fill-Or-Kill pre-check: if full quantity cannot be matched immediately, reject without state mutation
	if orderType == "FOK" && b.availableFillQty(side, orderType, price) < quantity {
		return nil, nil
	}

	var fills []TradeFill
	if side == "BUY" {
		for len(b.asks) > 0 && incoming.Remaining > 0 {
			bestAsk := b.asks[0]
			if orderType != "MARKET" && bestAsk.Price > incoming.Price {
				break
			}
			matchQty := incoming.Remaining
			if bestAsk.Remaining < matchQty {
				matchQty = bestAsk.Remaining
			}
			b.seq++
			fills = append(fills, TradeFill{
				BuyOrderID:  incoming.ID,
				SellOrderID: bestAsk.ID,
				Price:       bestAsk.Price,
				Quantity:    matchQty,
				Sequence:    b.seq,
			})
			incoming.Remaining -= matchQty
			bestAsk.Remaining -= matchQty
			b.tradedNotional += bestAsk.Price * matchQty
			b.tradedVolume += matchQty
			if bestAsk.Remaining == 0 {
				b.asks = b.asks[1:]
			}
		}
		if incoming.Remaining > 0 && orderType == "LIMIT" {
			b.bids = append(b.bids, incoming)
			b.sortBooks()
		}
	} else {
		for len(b.bids) > 0 && incoming.Remaining > 0 {
			bestBid := b.bids[0]
			if orderType != "MARKET" && bestBid.Price < incoming.Price {
				break
			}
			matchQty := incoming.Remaining
			if bestBid.Remaining < matchQty {
				matchQty = bestBid.Remaining
			}
			b.seq++
			fills = append(fills, TradeFill{
				BuyOrderID:  bestBid.ID,
				SellOrderID: incoming.ID,
				Price:       bestBid.Price,
				Quantity:    matchQty,
				Sequence:    b.seq,
			})
			incoming.Remaining -= matchQty
			bestBid.Remaining -= matchQty
			b.tradedNotional += bestBid.Price * matchQty
			b.tradedVolume += matchQty
			if bestBid.Remaining == 0 {
				b.bids = b.bids[1:]
			}
		}
		if incoming.Remaining > 0 && orderType == "LIMIT" {
			b.asks = append(b.asks, incoming)
			b.sortBooks()
		}
	}

	return fills, nil
}

// CancelOrder removes a resting order by ID.
func (b *LimitOrderBook) CancelOrder(id string) bool {
	for i, ord := range b.bids {
		if ord.ID == id {
			b.bids = append(b.bids[:i], b.bids[i+1:]...)
			return true
		}
	}
	for i, ord := range b.asks {
		if ord.ID == id {
			b.asks = append(b.asks[:i], b.asks[i+1:]...)
			return true
		}
	}
	return false
}

// SnapshotMetrics computes L1/L2 book state, order-book imbalance, and execution VWAP.
func (b *LimitOrderBook) SnapshotMetrics() OrderBookMetrics {
	var bestBid, bestAsk, bidVol, askVol int64
	if len(b.bids) > 0 {
		bestBid = b.bids[0].Price
		for _, o := range b.bids {
			bidVol += o.Remaining
		}
	}
	if len(b.asks) > 0 {
		bestAsk = b.asks[0].Price
		for _, o := range b.asks {
			askVol += o.Remaining
		}
	}
	var spread int64
	var mid float64
	if bestBid > 0 && bestAsk > 0 {
		spread = bestAsk - bestBid
		mid = 0.5 * float64(bestBid+bestAsk)
	}
	var imb float64
	if bidVol+askVol > 0 {
		imb = float64(bidVol-askVol) / float64(bidVol+askVol)
	}
	var vwap float64
	if b.tradedVolume > 0 {
		vwap = float64(b.tradedNotional) / float64(b.tradedVolume)
	}
	return OrderBookMetrics{
		Symbol:            b.Symbol,
		BestBid:           bestBid,
		BestAsk:           bestAsk,
		Spread:            spread,
		MidPrice:          mid,
		BidVolume:         bidVol,
		AskVolume:         askVol,
		Imbalance:         imb,
		VWAP:              vwap,
		TotalTradedVolume: b.tradedVolume,
	}
}

// EstimateKyleLambda estimates Kyle's linear market impact parameter lambda (DeltaP = alpha + lambda * OFI) and R^2.
func EstimateKyleLambda(orderFlowImbalances, priceChanges []float64) (float64, float64, error) {
	n := len(orderFlowImbalances)
	if n < 2 || len(priceChanges) != n {
		return 0, 0, errors.New("orderbook: at least 2 paired observations required for Kyle's lambda")
	}
	var meanX, meanY float64
	for i := 0; i < n; i++ {
		meanX += orderFlowImbalances[i]
		meanY += priceChanges[i]
	}
	meanX /= float64(n)
	meanY /= float64(n)

	var covXY, varX, varY float64
	for i := 0; i < n; i++ {
		dx := orderFlowImbalances[i] - meanX
		dy := priceChanges[i] - meanY
		covXY += dx * dy
		varX += dx * dx
		varY += dy * dy
	}
	if varX <= 1e-15 {
		return 0, 0, errors.New("orderbook: zero variance in order flow imbalance")
	}
	lambda := covXY / varX
	rSq := 0.0
	if varY > 1e-15 {
		rSq = (covXY * covXY) / (varX * varY)
	}
	return lambda, rSq, nil
}

// AlmgrenChrissSchedule holds the optimal inventory and trade trajectory under Almgren-Chriss mean-variance execution.
type AlmgrenChrissSchedule struct {
	Times             []float64 `json:"times"`
	Inventory         []float64 `json:"inventory"`
	TradeSizes        []float64 `json:"trade_sizes"`
	Kappa             float64   `json:"kappa"`
	ExpectedShortfall float64   `json:"expected_shortfall"`
	VarianceShortfall float64   `json:"variance_shortfall"`
}

// SolveAlmgrenChrissTrajectory computes the exact hyperbolic-sine Almgren-Chriss liquidation schedule
// x_j = X_0 * sinh(kappa * (T - t_j)) / sinh(kappa * T).
func SolveAlmgrenChrissTrajectory(initialShares, horizonT float64, steps int, volatilitySigma, tempImpactEta, permImpactGamma, riskAversionLambda float64) (*AlmgrenChrissSchedule, error) {
	if initialShares <= 0 || horizonT <= 0 || steps < 1 || volatilitySigma <= 0 || tempImpactEta <= 0 || riskAversionLambda <= 0 {
		return nil, errors.New("orderbook: positive Almgren-Chriss parameters required")
	}
	tau := horizonT / float64(steps)
	kappa := math.Sqrt((riskAversionLambda * volatilitySigma * volatilitySigma) / tempImpactEta)

	times := make([]float64, steps+1)
	inv := make([]float64, steps+1)
	trades := make([]float64, steps)

	sinhKT := math.Sinh(kappa * horizonT)
	for j := 0; j <= steps; j++ {
		tj := float64(j) * tau
		times[j] = tj
		if math.Abs(sinhKT) < 1e-12 {
			inv[j] = initialShares * (1.0 - tj/horizonT)
		} else {
			inv[j] = initialShares * math.Sinh(kappa*(horizonT-tj)) / sinhKT
		}
	}
	var tempCost, varSum float64
	for j := 0; j < steps; j++ {
		nj := inv[j] - inv[j+1]
		trades[j] = nj
		tempCost += tempImpactEta * (nj * nj) / tau
		varSum += tau * inv[j+1] * inv[j+1]
	}
	permCost := 0.5 * permImpactGamma * initialShares * initialShares
	expectedShortfall := permCost + tempCost
	varianceShortfall := volatilitySigma * volatilitySigma * varSum

	return &AlmgrenChrissSchedule{
		Times:             times,
		Inventory:         inv,
		TradeSizes:        trades,
		Kappa:             kappa,
		ExpectedShortfall: expectedShortfall,
		VarianceShortfall: varianceShortfall,
	}, nil
}
