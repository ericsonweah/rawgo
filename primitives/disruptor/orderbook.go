package disruptor

import (
	"errors"
	"sort"
	"strings"
)

var (
	// ErrInvalidOrder indicates an order has missing ID, invalid price, or non-positive quantity.
	ErrInvalidOrder = errors.New("disruptor: invalid order parameters")
	// ErrDuplicateOrderID indicates an active order with the same ID already exists in the book.
	ErrDuplicateOrderID = errors.New("disruptor: duplicate active order ID")
	// ErrPostOnlyWouldCross indicates a POST_ONLY maker order was rejected because it would cross the spread.
	ErrPostOnlyWouldCross = errors.New("disruptor: POST_ONLY order would immediately cross spread and take liquidity")
	// ErrFOKInsufficientLiquidity indicates a Fill-Or-Kill order could not be 100% filled immediately.
	ErrFOKInsufficientLiquidity = errors.New("disruptor: FOK order rejected due to insufficient immediate liquidity")
	// ErrOrderNotFound indicates a cancel targeted an unknown or already filled order.
	ErrOrderNotFound = errors.New("disruptor: resting order not found")
)

// Side represents BUY (Bid) or SELL (Ask).
type Side string

const (
	SideBuy  Side = "BUY"
	SideSell Side = "SELL"
)

// OrderType specifies order execution and resting semantics.
type OrderType string

const (
	OrderLimit    OrderType = "LIMIT"
	OrderMarket   OrderType = "MARKET"
	OrderIOC      OrderType = "IOC"       // Immediate-Or-Cancel
	OrderFOK      OrderType = "FOK"       // Fill-Or-Kill
	OrderPostOnly OrderType = "POST_ONLY" // Maker-Only (reject if crosses spread)
)

// OrderStatus describes the lifecycle outcome of an order after matching.
type OrderStatus string

const (
	StatusOpen     OrderStatus = "OPEN"
	StatusPartial  OrderStatus = "PARTIAL"
	StatusFilled   OrderStatus = "FILLED"
	StatusCanceled OrderStatus = "CANCELED"
	StatusRejected OrderStatus = "REJECTED"
)

// CommandType identifies an instruction published to the Disruptor matching ring buffer.
type CommandType uint8

const (
	CmdPlaceOrder CommandType = iota + 1
	CmdCancelOrder
)

// OrderCommand is a flat value type stored in the Disruptor RingBuffer.
type OrderCommand struct {
	Command      CommandType `json:"command"`
	OrderID      string      `json:"order_id"`
	AccountID    string      `json:"account_id"`
	Symbol       string      `json:"symbol"`
	Side         Side        `json:"side"`
	Type         OrderType   `json:"type"`
	PriceTicks   int64       `json:"price_ticks"`
	QuantityLots int64       `json:"quantity_lots"`
	TimestampNs  int64       `json:"timestamp_ns"`
}

// TradeFill represents a deterministic price-time priority match between a resting maker and incoming taker.
type TradeFill struct {
	MatchSequence  uint64 `json:"match_sequence"`
	Symbol         string `json:"symbol"`
	MakerOrderID   string `json:"maker_order_id"`
	MakerAccountID string `json:"maker_account_id"`
	TakerOrderID   string `json:"taker_order_id"`
	TakerAccountID string `json:"taker_account_id"`
	TakerSide      Side   `json:"taker_side"`
	PriceTicks     int64  `json:"price_ticks"`
	QuantityLots   int64  `json:"quantity_lots"`
	NotionalCents  int64  `json:"notional_cents"`
	TimestampNs    int64  `json:"timestamp_ns"`
}

// RestingOrder represents an active limit order resting at a price level.
type RestingOrder struct {
	OrderID       string `json:"order_id"`
	AccountID     string `json:"account_id"`
	Symbol        string `json:"symbol"`
	Side          Side   `json:"side"`
	PriceTicks    int64  `json:"price_ticks"`
	OriginalLots  int64  `json:"original_lots"`
	RemainingLots int64  `json:"remaining_lots"`
	Sequence      uint64 `json:"sequence"`
	TimestampNs   int64  `json:"timestamp_ns"`
}

type priceLevel struct {
	priceTicks int64
	orders     []*RestingOrder
	totalLots  int64
}

// MatchResult reports the outcome of submitting or canceling an order on the OrderBook.
type MatchResult struct {
	OrderID       string      `json:"order_id"`
	Status        OrderStatus `json:"status"`
	FilledLots    int64       `json:"filled_lots"`
	RemainingLots int64       `json:"remaining_lots"`
	Fills         []TradeFill `json:"fills,omitempty"`
	RejectReason  string      `json:"reject_reason,omitempty"`
}

// LevelSummary summarizes aggregate resting volume at a single L2 price level.
type LevelSummary struct {
	PriceTicks int64 `json:"price_ticks"`
	TotalLots  int64 `json:"total_lots"`
	OrderCount int   `json:"order_count"`
}

// BookSnapshot represents a deterministic L2 market depth snapshot.
type BookSnapshot struct {
	Symbol        string         `json:"symbol"`
	BestBidTicks  int64          `json:"best_bid_ticks"`
	BestAskTicks  int64          `json:"best_ask_ticks"`
	SpreadTicks   int64          `json:"spread_ticks"`
	MidPriceTicks int64          `json:"mid_price_ticks"`
	Bids          []LevelSummary `json:"bids"`
	Asks          []LevelSummary `json:"asks"`
	MatchSequence uint64         `json:"match_sequence"`
}

// OrderBook is a single-threaded, deterministic price-time priority Limit-Order Book.
type OrderBook struct {
	symbol    string
	bids      []*priceLevel // sorted descending by priceTicks (highest bid at index 0)
	asks      []*priceLevel // sorted ascending by priceTicks (lowest ask at index 0)
	byOrderID map[string]*RestingOrder
	orderSeq  uint64
	matchSeq  uint64
	fillScratch []TradeFill
}

// NewOrderBook creates a deterministic price-time priority OrderBook for symbol.
func NewOrderBook(symbol string) *OrderBook {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		symbol = "BTC-USD"
	}
	return &OrderBook{
		symbol:      symbol,
		bids:        make([]*priceLevel, 0, 64),
		asks:        make([]*priceLevel, 0, 64),
		byOrderID:   make(map[string]*RestingOrder, 1024),
		fillScratch: make([]TradeFill, 0, 16),
	}
}

// Symbol returns the market symbol of the OrderBook.
func (ob *OrderBook) Symbol() string {
	return ob.symbol
}

// Submit processes a place or cancel OrderCommand deterministically.
func (ob *OrderBook) Submit(cmd OrderCommand) (MatchResult, error) {
	if cmd.Command == CmdCancelOrder {
		canceled, err := ob.Cancel(cmd.OrderID)
		if err != nil {
			return MatchResult{
				OrderID:      cmd.OrderID,
				Status:       StatusRejected,
				RejectReason: err.Error(),
			}, err
		}
		return MatchResult{
			OrderID:       canceled.OrderID,
			Status:        StatusCanceled,
			FilledLots:    canceled.OriginalLots - canceled.RemainingLots,
			RemainingLots: 0,
		}, nil
	}

	if cmd.OrderID == "" || cmd.QuantityLots <= 0 || (cmd.Side != SideBuy && cmd.Side != SideSell) {
		return MatchResult{OrderID: cmd.OrderID, Status: StatusRejected, RejectReason: ErrInvalidOrder.Error()}, ErrInvalidOrder
	}
	if cmd.Type == "" {
		cmd.Type = OrderLimit
	}
	if cmd.Type != OrderMarket && cmd.PriceTicks <= 0 {
		return MatchResult{OrderID: cmd.OrderID, Status: StatusRejected, RejectReason: ErrInvalidOrder.Error()}, ErrInvalidOrder
	}
	if _, exists := ob.byOrderID[cmd.OrderID]; exists {
		return MatchResult{OrderID: cmd.OrderID, Status: StatusRejected, RejectReason: ErrDuplicateOrderID.Error()}, ErrDuplicateOrderID
	}

	// 1. Check POST_ONLY constraint (must not cross resting opposite book)
	if cmd.Type == OrderPostOnly {
		if ob.wouldCross(cmd.Side, cmd.PriceTicks) {
			return MatchResult{
				OrderID:       cmd.OrderID,
				Status:        StatusRejected,
				RemainingLots: cmd.QuantityLots,
				RejectReason:  ErrPostOnlyWouldCross.Error(),
			}, ErrPostOnlyWouldCross
		}
	}

	// 2. Check FOK (Fill-Or-Kill) constraint before mutating any state
	if cmd.Type == OrderFOK {
		avail := ob.availableCrossableLots(cmd.Side, cmd.Type, cmd.PriceTicks, cmd.AccountID)
		if avail < cmd.QuantityLots {
			return MatchResult{
				OrderID:       cmd.OrderID,
				Status:        StatusRejected,
				RemainingLots: cmd.QuantityLots,
				RejectReason:  ErrFOKInsufficientLiquidity.Error(),
			}, ErrFOKInsufficientLiquidity
		}
	}

	ob.orderSeq++
	remaining := cmd.QuantityLots
	fills := ob.fillScratch[:0]

	// 3. Match against opposite book in strict Price-Time Priority
	if cmd.Side == SideBuy {
		for len(ob.asks) > 0 && remaining > 0 {
			bestAsk := ob.asks[0]
			if cmd.Type != OrderMarket && cmd.PriceTicks < bestAsk.priceTicks {
				break
			}
			remaining, fills = ob.matchAtLevel(bestAsk, cmd, remaining, fills)
			if bestAsk.totalLots == 0 || len(bestAsk.orders) == 0 {
				ob.asks = ob.asks[1:]
			}
		}
	} else {
		for len(ob.bids) > 0 && remaining > 0 {
			bestBid := ob.bids[0]
			if cmd.Type != OrderMarket && cmd.PriceTicks > bestBid.priceTicks {
				break
			}
			remaining, fills = ob.matchAtLevel(bestBid, cmd, remaining, fills)
			if bestBid.totalLots == 0 || len(bestBid.orders) == 0 {
				ob.bids = ob.bids[1:]
			}
		}
	}

	filled := cmd.QuantityLots - remaining
	var fillsOut []TradeFill
	if len(fills) > 0 {
		fillsOut = make([]TradeFill, len(fills))
		copy(fillsOut, fills)
	}

	// 4. Handle any unfilled remainder according to OrderType
	if remaining == 0 {
		return MatchResult{
			OrderID:       cmd.OrderID,
			Status:        StatusFilled,
			FilledLots:    filled,
			RemainingLots: 0,
			Fills:         fillsOut,
		}, nil
	}

	if cmd.Type == OrderIOC || cmd.Type == OrderMarket {
		return MatchResult{
			OrderID:       cmd.OrderID,
			Status:        StatusCanceled,
			FilledLots:    filled,
			RemainingLots: 0,
			Fills:         fillsOut,
		}, nil
	}

	// Rest remaining lots on the book (LIMIT or POST_ONLY)
	resting := &RestingOrder{
		OrderID:       cmd.OrderID,
		AccountID:     cmd.AccountID,
		Symbol:        ob.symbol,
		Side:          cmd.Side,
		PriceTicks:    cmd.PriceTicks,
		OriginalLots:  cmd.QuantityLots,
		RemainingLots: remaining,
		Sequence:      ob.orderSeq,
		TimestampNs:   cmd.TimestampNs,
	}
	ob.insertResting(resting)

	status := StatusOpen
	if filled > 0 {
		status = StatusPartial
	}
	return MatchResult{
		OrderID:       cmd.OrderID,
		Status:        status,
		FilledLots:    filled,
		RemainingLots: remaining,
		Fills:         fillsOut,
	}, nil
}

func (ob *OrderBook) wouldCross(side Side, priceTicks int64) bool {
	if side == SideBuy {
		return len(ob.asks) > 0 && priceTicks >= ob.asks[0].priceTicks
	}
	return len(ob.bids) > 0 && priceTicks <= ob.bids[0].priceTicks
}

func (ob *OrderBook) availableCrossableLots(side Side, otype OrderType, priceTicks int64, _ string) int64 {
	var total int64
	if side == SideBuy {
		for _, lvl := range ob.asks {
			if otype != OrderMarket && priceTicks < lvl.priceTicks {
				break
			}
			total += lvl.totalLots
		}
	} else {
		for _, lvl := range ob.bids {
			if otype != OrderMarket && priceTicks > lvl.priceTicks {
				break
			}
			total += lvl.totalLots
		}
	}
	return total
}

func (ob *OrderBook) matchAtLevel(lvl *priceLevel, taker OrderCommand, remaining int64, fills []TradeFill) (int64, []TradeFill) {
	for len(lvl.orders) > 0 && remaining > 0 {
		maker := lvl.orders[0]
		execLots := remaining
		if maker.RemainingLots < execLots {
			execLots = maker.RemainingLots
		}
		maker.RemainingLots -= execLots
		lvl.totalLots -= execLots
		remaining -= execLots

		ob.matchSeq++
		fill := TradeFill{
			MatchSequence:  ob.matchSeq,
			Symbol:         ob.symbol,
			MakerOrderID:   maker.OrderID,
			MakerAccountID: maker.AccountID,
			TakerOrderID:   taker.OrderID,
			TakerAccountID: taker.AccountID,
			TakerSide:      taker.Side,
			PriceTicks:     maker.PriceTicks, // Executes at resting Maker price (price improvement for Taker)
			QuantityLots:   execLots,
			NotionalCents:  maker.PriceTicks * execLots,
			TimestampNs:    taker.TimestampNs,
		}
		fills = append(fills, fill)

		if maker.RemainingLots == 0 {
			delete(ob.byOrderID, maker.OrderID)
			lvl.orders = lvl.orders[1:]
		}
	}
	return remaining, fills
}

func (ob *OrderBook) insertResting(order *RestingOrder) {
	ob.byOrderID[order.OrderID] = order
	if order.Side == SideBuy {
		idx := sort.Search(len(ob.bids), func(i int) bool {
			return ob.bids[i].priceTicks <= order.PriceTicks
		})
		if idx < len(ob.bids) && ob.bids[idx].priceTicks == order.PriceTicks {
			ob.bids[idx].orders = append(ob.bids[idx].orders, order)
			ob.bids[idx].totalLots += order.RemainingLots
			return
		}
		lvl := &priceLevel{
			priceTicks: order.PriceTicks,
			orders:     []*RestingOrder{order},
			totalLots:  order.RemainingLots,
		}
		ob.bids = append(ob.bids, nil)
		copy(ob.bids[idx+1:], ob.bids[idx:])
		ob.bids[idx] = lvl
		return
	}

	idx := sort.Search(len(ob.asks), func(i int) bool {
		return ob.asks[i].priceTicks >= order.PriceTicks
	})
	if idx < len(ob.asks) && ob.asks[idx].priceTicks == order.PriceTicks {
		ob.asks[idx].orders = append(ob.asks[idx].orders, order)
		ob.asks[idx].totalLots += order.RemainingLots
		return
	}
	lvl := &priceLevel{
		priceTicks: order.PriceTicks,
		orders:     []*RestingOrder{order},
		totalLots:  order.RemainingLots,
	}
	ob.asks = append(ob.asks, nil)
	copy(ob.asks[idx+1:], ob.asks[idx:])
	ob.asks[idx] = lvl
}

// Cancel removes a resting order by ID in deterministic time.
func (ob *OrderBook) Cancel(orderID string) (RestingOrder, error) {
	target, ok := ob.byOrderID[orderID]
	if !ok {
		return RestingOrder{}, ErrOrderNotFound
	}
	delete(ob.byOrderID, orderID)

	if target.Side == SideBuy {
		for li, lvl := range ob.bids {
			if lvl.priceTicks == target.PriceTicks {
				for oi, ord := range lvl.orders {
					if ord.OrderID == orderID {
						lvl.totalLots -= ord.RemainingLots
						lvl.orders = append(lvl.orders[:oi], lvl.orders[oi+1:]...)
						break
					}
				}
				if len(lvl.orders) == 0 || lvl.totalLots <= 0 {
					ob.bids = append(ob.bids[:li], ob.bids[li+1:]...)
				}
				break
			}
		}
	} else {
		for li, lvl := range ob.asks {
			if lvl.priceTicks == target.PriceTicks {
				for oi, ord := range lvl.orders {
					if ord.OrderID == orderID {
						lvl.totalLots -= ord.RemainingLots
						lvl.orders = append(lvl.orders[:oi], lvl.orders[oi+1:]...)
						break
					}
				}
				if len(lvl.orders) == 0 || lvl.totalLots <= 0 {
					ob.asks = append(ob.asks[:li], ob.asks[li+1:]...)
				}
				break
			}
		}
	}
	return *target, nil
}

// SnapshotL2 produces an L2 market depth snapshot up to maxDepth price levels per side.
func (ob *OrderBook) SnapshotL2(maxDepth int) BookSnapshot {
	if maxDepth <= 0 {
		maxDepth = 10
	}
	snap := BookSnapshot{
		Symbol:        ob.symbol,
		MatchSequence: ob.matchSeq,
	}
	bidDepth := len(ob.bids)
	if bidDepth > maxDepth {
		bidDepth = maxDepth
	}
	snap.Bids = make([]LevelSummary, bidDepth)
	for i := 0; i < bidDepth; i++ {
		snap.Bids[i] = LevelSummary{
			PriceTicks: ob.bids[i].priceTicks,
			TotalLots:  ob.bids[i].totalLots,
			OrderCount: len(ob.bids[i].orders),
		}
	}
	askDepth := len(ob.asks)
	if askDepth > maxDepth {
		askDepth = maxDepth
	}
	snap.Asks = make([]LevelSummary, askDepth)
	for i := 0; i < askDepth; i++ {
		snap.Asks[i] = LevelSummary{
			PriceTicks: ob.asks[i].priceTicks,
			TotalLots:  ob.asks[i].totalLots,
			OrderCount: len(ob.asks[i].orders),
		}
	}
	if len(ob.bids) > 0 {
		snap.BestBidTicks = ob.bids[0].priceTicks
	}
	if len(ob.asks) > 0 {
		snap.BestAskTicks = ob.asks[0].priceTicks
	}
	if snap.BestBidTicks > 0 && snap.BestAskTicks > 0 {
		snap.SpreadTicks = snap.BestAskTicks - snap.BestBidTicks
		snap.MidPriceTicks = (snap.BestBidTicks + snap.BestAskTicks) / 2
	}
	return snap
}

// ComputeVWAP computes the Volume-Weighted Average Price (in ticks) to sweep targetLots on the given taker side.
func (ob *OrderBook) ComputeVWAP(takerSide Side, targetLots int64) (vwapTicks int64, filledLots int64) {
	if targetLots <= 0 {
		return 0, 0
	}
	var notional int64
	levels := ob.asks
	if takerSide == SideSell {
		levels = ob.bids
	}
	for _, lvl := range levels {
		take := targetLots - filledLots
		if lvl.totalLots < take {
			take = lvl.totalLots
		}
		notional += take * lvl.priceTicks
		filledLots += take
		if filledLots >= targetLots {
			break
		}
	}
	if filledLots == 0 {
		return 0, 0
	}
	return notional / filledLots, filledLots
}

// DisruptorMatchingEngine couples a lock-free RingBuffer[OrderCommand] with a deterministic OrderBook processor.
type DisruptorMatchingEngine struct {
	Ring         *RingBuffer[OrderCommand]
	Barrier      *SequenceBarrier
	ConsumerSeq  *PaddedSequence
	Book         *OrderBook
	ProcessedSeq int64
	Fills        []TradeFill
	OnFill       func(TradeFill)
}

// NewDisruptorMatchingEngine creates a lock-free ring buffer and deterministic LOB processor.
func NewDisruptorMatchingEngine(symbol string, ringCapacity int64, mode ProducerMode) (*DisruptorMatchingEngine, error) {
	rb, err := NewRingBuffer[OrderCommand](ringCapacity, mode, YieldingWaitStrategy{SpinTries: 100})
	if err != nil {
		return nil, err
	}
	consumerSeq := NewPaddedSequence(InitialCursorValue)
	rb.AddGatingSequence(consumerSeq)
	return &DisruptorMatchingEngine{
		Ring:         rb,
		Barrier:      rb.NewBarrier(),
		ConsumerSeq:  consumerSeq,
		Book:         NewOrderBook(symbol),
		ProcessedSeq: InitialCursorValue,
	}, nil
}

// PublishCommand claims the next ring buffer slot, writes cmd in-place, and publishes it.
func (e *DisruptorMatchingEngine) PublishCommand(cmd OrderCommand) int64 {
	seq := e.Ring.ClaimNext()
	slot := e.Ring.Get(seq)
	*slot = cmd
	e.Ring.Publish(seq)
	return seq
}

// DrainAvailable processes all currently published commands in the ring buffer in strict sequence order.
func (e *DisruptorMatchingEngine) DrainAvailable() ([]MatchResult, error) {
	nextSeq := e.ProcessedSeq + 1
	cursor := e.Ring.Cursor()
	if cursor < nextSeq {
		return nil, nil
	}
	avail := e.Ring.HighestPublishedSequence(nextSeq, cursor)
	if avail < nextSeq {
		return nil, nil
	}
	results := make([]MatchResult, 0, avail-nextSeq+1)
	for seq := nextSeq; seq <= avail; seq++ {
		cmd := *e.Ring.Get(seq)
		res, _ := e.Book.Submit(cmd)
		if len(res.Fills) > 0 {
			e.Fills = append(e.Fills, res.Fills...)
			if e.OnFill != nil {
				for _, f := range res.Fills {
					e.OnFill(f)
				}
			}
		}
		results = append(results, res)
		e.ProcessedSeq = seq
	}
	e.ConsumerSeq.Set(e.ProcessedSeq)
	return results, nil
}
