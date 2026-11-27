package orderbook

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
)

// Version identifies the standalone semantic version of primitives/orderbook.
const Version = "v0.2.0"

// TimeInForce specifies order lifetime and maker/taker execution constraints on L3OrderBook.
type TimeInForce string

const (
	// GTC (Good-Til-Cancel) matches any marketable portion immediately and rests the remainder on the book.
	GTC TimeInForce = "GTC"
	// IOC (Immediate-Or-Cancel) matches any marketable portion immediately and cancels any unfilled remainder.
	IOC TimeInForce = "IOC"
	// FOK (Fill-Or-Kill) executes the entire order quantity immediately or rejects atomically with zero book mutation.
	FOK TimeInForce = "FOK"
	// PostOnly guarantees maker-only execution: if the order would lock or cross the opposite best quote, it is rejected without matching.
	PostOnly TimeInForce = "POST_ONLY"
)

// STPMode enumerates institutional Self-Trade Prevention policies keyed by ParticipantID.
type STPMode string

const (
	// STPNone disables self-trade prevention.
	STPNone STPMode = "NONE"
	// STPCancelNewest cancels the incoming (aggressing/newest) order's remaining quantity and leaves the resting order untouched.
	STPCancelNewest STPMode = "CANCEL_NEWEST"
	// STPCancelOldest cancels the resting (maker/oldest) order in full and continues matching the incoming order.
	STPCancelOldest STPMode = "CANCEL_OLDEST"
	// STPCancelBoth cancels both the resting maker order and the incoming taker order's remaining quantity.
	STPCancelBoth STPMode = "CANCEL_BOTH"
	// STPDecrementAndCancel decrements both orders by min(incomingRem, restingTotalRem) without printing a wash trade, canceling the smaller order.
	STPDecrementAndCancel STPMode = "DECREMENT_AND_CANCEL"
)

// L3OrderStatus describes the terminal or resting state of an order operation on L3OrderBook.
type L3OrderStatus string

const (
	L3StatusResting          L3OrderStatus = "RESTING"
	L3StatusPartiallyFilled  L3OrderStatus = "PARTIALLY_FILLED"
	L3StatusFilled           L3OrderStatus = "FILLED"
	L3StatusCanceledIOC      L3OrderStatus = "CANCELED_IOC"
	L3StatusRejectedFOK      L3OrderStatus = "REJECTED_FOK"
	L3StatusRejectedPostOnly L3OrderStatus = "REJECTED_POST_ONLY"
	L3StatusCanceledSTP      L3OrderStatus = "CANCELED_STP"
	L3StatusModified         L3OrderStatus = "MODIFIED"
)

var (
	// ErrInvalidL3Order indicates invalid order side, price, quantities, TimeInForce, or STPMode.
	ErrInvalidL3Order = errors.New("orderbook: invalid L3 order parameters")
	// ErrDuplicateOrderID indicates an active resting order already uses the given ID.
	ErrDuplicateOrderID = errors.New("orderbook: duplicate resting order ID")
	// ErrOrderNotFound indicates the target order ID does not rest on L3OrderBook.
	ErrOrderNotFound = errors.New("orderbook: resting order not found")
)

const maxTrackedOFILevels = 32

// L3Order represents an institutional L3 order supporting visible/hidden Iceberg reserves, TimeInForce, and STP.
type L3Order struct {
	ID               string      `json:"id"`
	ParticipantID    string      `json:"participant_id,omitempty"`
	Side             string      `json:"side"` // "BUY" or "SELL"
	Price            int64       `json:"price"`
	IsMarket         bool        `json:"is_market,omitempty"`
	TimeInForce      TimeInForce `json:"time_in_force"`
	STPMode          STPMode     `json:"stp_mode,omitempty"`
	Quantity         int64       `json:"quantity,omitempty"`
	PeakDisplayQty   int64       `json:"peak_display_qty"`
	DisplayQty       int64       `json:"display_qty"`
	HiddenReserveQty int64       `json:"hidden_reserve_qty"`
	FilledQty        int64       `json:"filled_qty"`
	CanceledQty      int64       `json:"canceled_qty"`
	ReplenishCount   int64       `json:"replenish_count"`
	Sequence         uint64      `json:"sequence"`
}

// RemainingTotalQty returns total unfilled quantity (DisplayQty + HiddenReserveQty).
func (o *L3Order) RemainingTotalQty() int64 {
	if o == nil {
		return 0
	}
	return o.DisplayQty + o.HiddenReserveQty
}

func cloneL3Order(o *L3Order) *L3Order {
	if o == nil {
		return nil
	}
	cp := *o
	return &cp
}

// L3TradeFill records an individual L3 Price-Time match between a taker and a resting maker.
type L3TradeFill struct {
	BuyOrderID       string `json:"buy_order_id"`
	SellOrderID      string `json:"sell_order_id"`
	TakerOrderID     string `json:"taker_order_id"`
	MakerOrderID     string `json:"maker_order_id"`
	AggressorSide    string `json:"aggressor_side"`
	Price            int64  `json:"price"`
	Quantity         int64  `json:"quantity"`
	MakerReplenished bool   `json:"maker_replenished"`
	Sequence         uint64 `json:"sequence"`
}

// L3STPEvent records a Self-Trade Prevention intervention between orders sharing a ParticipantID.
type L3STPEvent struct {
	Mode             STPMode `json:"mode"`
	ParticipantID    string  `json:"participant_id"`
	TakerOrderID     string  `json:"taker_order_id"`
	MakerOrderID     string  `json:"maker_order_id"`
	Price            int64   `json:"price"`
	TakerCanceledQty int64   `json:"taker_canceled_qty"`
	MakerCanceledQty int64   `json:"maker_canceled_qty"`
}

// L3ExecutionReport summarizes the outcome of SubmitOrder or ModifyOrder on L3OrderBook.
type L3ExecutionReport struct {
	OrderID             string        `json:"order_id"`
	Status              L3OrderStatus `json:"status"`
	Rejected            bool          `json:"rejected"`
	RejectReason        string        `json:"reject_reason,omitempty"`
	PriorityPreserved   bool          `json:"priority_preserved,omitempty"`
	PriorityReset       bool          `json:"priority_reset,omitempty"`
	FilledQty           int64         `json:"filled_qty"`
	RemainingDisplayQty int64         `json:"remaining_display_qty"`
	RemainingHiddenQty  int64         `json:"remaining_hidden_qty"`
	CanceledQty         int64         `json:"canceled_qty"`
	Fills               []L3TradeFill `json:"fills,omitempty"`
	STPEvents           []L3STPEvent  `json:"stp_events,omitempty"`
}

// L3ModifyRequest specifies an order amendment on L3OrderBook.
//
// Exchange Queue-Priority Rules:
//   - If NewPrice == existing Price (or NewPrice == 0) AND NewTotalQty <= oldTotalQty AND NewDisplayQty <= oldDisplayQty,
//     the order is amended in-place and preserves its exact FIFO queue priority (PriorityPreserved = true).
//   - If NewPrice changes OR total/displayed quantity increases, the order loses its prior queue position,
//     receives a new sequence timestamp, executes any marketable crossing fills, and rests at the back of the target price queue (PriorityReset = true).
type L3ModifyRequest struct {
	OrderID             string `json:"order_id"`
	NewPrice            int64  `json:"new_price,omitempty"` // 0 preserves current price
	NewDisplayQty       int64  `json:"new_display_qty"`
	NewHiddenReserveQty int64  `json:"new_hidden_reserve_qty,omitempty"`
}

// L3DepthLevel summarizes displayed and hidden liquidity at a single L3 price level.
type L3DepthLevel struct {
	Price         int64 `json:"price"`
	DisplayVolume int64 `json:"display_volume"`
	HiddenVolume  int64 `json:"hidden_volume"`
	OrderCount    int   `json:"order_count"`
}

// L3MicrostructureAnalytics reports L1/multi-level Stoikov microprice, displayed depth imbalance,
// and Cont–Kukanov–Stoikov multi-level Order Flow Imbalance (OFI).
type L3MicrostructureAnalytics struct {
	Symbol               string         `json:"symbol"`
	DepthLevels          int            `json:"depth_levels"`
	BestBidTicks         int64          `json:"best_bid_ticks"`
	BestAskTicks         int64          `json:"best_ask_ticks"`
	BestBidQty           int64          `json:"best_bid_qty"`
	BestAskQty           int64          `json:"best_ask_qty"`
	SpreadTicks          int64          `json:"spread_ticks"`
	MidPriceTicks        float64        `json:"mid_price_ticks"`
	MicropriceTicks      float64        `json:"microprice_ticks"`
	BookImbalanceBps     int64          `json:"book_imbalance_bps"`
	L1ImbalanceBps       int64          `json:"l1_imbalance_bps"`
	BidDepthVolume       int64          `json:"bid_depth_volume"`
	AskDepthVolume       int64          `json:"ask_depth_volume"`
	HiddenBidVolume      int64          `json:"hidden_bid_volume"`
	HiddenAskVolume      int64          `json:"hidden_ask_volume"`
	OrderFlowImbalance   int64          `json:"order_flow_imbalance"`
	L1OrderFlowImbalance int64          `json:"l1_order_flow_imbalance"`
	LevelOFI             []int64        `json:"level_ofi"`
	BidLevels            []L3DepthLevel `json:"bid_levels,omitempty"`
	AskLevels            []L3DepthLevel `json:"ask_levels,omitempty"`
}

// L3VWAPSweepResult reports the non-mutating pre-trade VWAP execution sweep cost across L3 book depth.
type L3VWAPSweepResult struct {
	Side                     string  `json:"side"`
	TargetQty                int64   `json:"target_qty"`
	FilledQty                int64   `json:"filled_qty"`
	UnfilledQty              int64   `json:"unfilled_qty"`
	FullyFillable            bool    `json:"fully_fillable"`
	TotalNotionalTicks       int64   `json:"total_notional_ticks"`
	VWAPTicks                float64 `json:"vwap_ticks"`
	ReferenceTouchTicks      int64   `json:"reference_touch_ticks"`
	WorstFillPriceTicks      int64   `json:"worst_fill_price_ticks"`
	LevelsConsumed           int     `json:"levels_consumed"`
	SlippageFromTouchBps     float64 `json:"slippage_from_touch_bps"`
	SlippageFromMidBps       float64 `json:"slippage_from_mid_bps"`
	HiddenInclusiveFilledQty int64   `json:"hidden_inclusive_filled_qty"`
	HiddenInclusiveVWAPTicks float64 `json:"hidden_inclusive_vwap_ticks"`
}

type l3PriceLevel struct {
	price      int64
	orders     []*L3Order // strict FIFO queue: index 0 = oldest
	visibleVol int64
	hiddenVol  int64
}

type ofiQuoteSnapshot struct {
	exists bool
	price  int64
	qty    int64
}

// L3OrderBook implements a thread-safe institutional L3 Price-Time Priority matching engine
// with GTC/IOC/FOK/PostOnly TimeInForce, FIFO-replenished Iceberg orders, priority-aware ModifyOrder,
// ParticipantID Self-Trade Prevention (STP), and Cont–Kukanov–Stoikov multi-level OFI tracking.
type L3OrderBook struct {
	mu             sync.RWMutex
	Symbol         string
	DefaultSTPMode STPMode

	bidLevels      []*l3PriceLevel // sorted by price DESC
	askLevels      []*l3PriceLevel // sorted by price ASC
	ordersByID     map[string]*L3Order
	seq            uint64
	tradedNotional *big.Int
	tradedVolume   int64

	hasOFIBaseline bool
	prevBidTop     [maxTrackedOFILevels]ofiQuoteSnapshot
	prevAskTop     [maxTrackedOFILevels]ofiQuoteSnapshot
	ofiAccum       [maxTrackedOFILevels]int64
}

// NewL3OrderBook constructs an empty institutional L3 Price-Time Priority order book for symbol.
func NewL3OrderBook(symbol string) *L3OrderBook {
	return &L3OrderBook{
		Symbol:         symbol,
		DefaultSTPMode: STPNone,
		ordersByID:     make(map[string]*L3Order),
		tradedNotional: new(big.Int),
	}
}

func (b *L3OrderBook) nextSeqLocked() uint64 {
	b.seq++
	return b.seq
}

func normalizeSide(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "BUY", "BID":
		return "BUY", nil
	case "SELL", "ASK":
		return "SELL", nil
	default:
		return "", fmt.Errorf("%w: side must be BUY or SELL (got %q)", ErrInvalidL3Order, raw)
	}
}

func normalizeTIF(raw TimeInForce, isMarket bool) (TimeInForce, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	switch s {
	case "", "GTC", "LIMIT":
		if isMarket {
			return IOC, nil
		}
		return GTC, nil
	case "IOC":
		return IOC, nil
	case "FOK":
		return FOK, nil
	case "POST_ONLY", "POSTONLY", "ALO":
		if isMarket {
			return "", fmt.Errorf("%w: POST_ONLY is incompatible with market orders", ErrInvalidL3Order)
		}
		return PostOnly, nil
	default:
		return "", fmt.Errorf("%w: unsupported TimeInForce %q", ErrInvalidL3Order, raw)
	}
}

func normalizeSTP(raw, fallback STPMode) (STPMode, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	if s == "" {
		s = strings.ToUpper(strings.TrimSpace(string(fallback)))
	}
	switch s {
	case "", "NONE":
		return STPNone, nil
	case "CANCEL_NEWEST", "CN":
		return STPCancelNewest, nil
	case "CANCEL_OLDEST", "CO":
		return STPCancelOldest, nil
	case "CANCEL_BOTH", "CB":
		return STPCancelBoth, nil
	case "DECREMENT_AND_CANCEL", "DC":
		return STPDecrementAndCancel, nil
	default:
		return "", fmt.Errorf("%w: unsupported STPMode %q", ErrInvalidL3Order, raw)
	}
}

func (b *L3OrderBook) captureOFISnapshotLocked() (bids, asks [maxTrackedOFILevels]ofiQuoteSnapshot) {
	for i := 0; i < maxTrackedOFILevels && i < len(b.bidLevels); i++ {
		lvl := b.bidLevels[i]
		if lvl.visibleVol > 0 {
			bids[i] = ofiQuoteSnapshot{exists: true, price: lvl.price, qty: lvl.visibleVol}
		}
	}
	for i := 0; i < maxTrackedOFILevels && i < len(b.askLevels); i++ {
		lvl := b.askLevels[i]
		if lvl.visibleVol > 0 {
			asks[i] = ofiQuoteSnapshot{exists: true, price: lvl.price, qty: lvl.visibleVol}
		}
	}
	return bids, asks
}

// recordOFITransitionLocked accumulates Cont–Kukanov–Stoikov (2014) multi-level Order Flow Imbalance:
//
//	e^b_m = I(P^b_{m,t} >= P^b_{m,t-1}) * q^b_{m,t} - I(P^b_{m,t} <= P^b_{m,t-1}) * q^b_{m,t-1}
//	e^a_m = I(P^a_{m,t} <= P^a_{m,t-1}) * q^a_{m,t} - I(P^a_{m,t} >= P^a_{m,t-1}) * q^a_{m,t-1}
//	OFI_m += e^b_m - e^a_m
func (b *L3OrderBook) recordOFITransitionLocked() {
	curBids, curAsks := b.captureOFISnapshotLocked()
	if !b.hasOFIBaseline {
		var prevEmpty [maxTrackedOFILevels]ofiQuoteSnapshot
		b.prevBidTop = prevEmpty
		b.prevAskTop = prevEmpty
		b.hasOFIBaseline = true
	}

	for m := 0; m < maxTrackedOFILevels; m++ {
		pb, cb := b.prevBidTop[m], curBids[m]
		var eb int64
		switch {
		case !pb.exists && cb.exists:
			eb = cb.qty
		case pb.exists && !cb.exists:
			eb = -pb.qty
		case pb.exists && cb.exists:
			if cb.price > pb.price {
				eb = cb.qty
			} else if cb.price == pb.price {
				eb = cb.qty - pb.qty
			} else {
				eb = -pb.qty
			}
		}

		pa, ca := b.prevAskTop[m], curAsks[m]
		var ea int64
		switch {
		case !pa.exists && ca.exists:
			ea = ca.qty
		case pa.exists && !ca.exists:
			ea = -pa.qty
		case pa.exists && ca.exists:
			if ca.price < pa.price {
				ea = ca.qty
			} else if ca.price == pa.price {
				ea = ca.qty - pa.qty
			} else {
				ea = -pa.qty
			}
		}

		b.ofiAccum[m] += eb - ea
	}

	b.prevBidTop = curBids
	b.prevAskTop = curAsks
}

// ResetOFIAccumulator resets the cumulative multi-level Order Flow Imbalance counters while retaining the current book baseline.
func (b *L3OrderBook) ResetOFIAccumulator() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prevBidTop, b.prevAskTop = b.captureOFISnapshotLocked()
	b.hasOFIBaseline = true
	b.ofiAccum = [maxTrackedOFILevels]int64{}
}

func (b *L3OrderBook) wouldCrossLocked(side string, isMarket bool, price int64) bool {
	if side == "BUY" {
		if len(b.askLevels) == 0 {
			return false
		}
		return isMarket || price >= b.askLevels[0].price
	}
	if len(b.bidLevels) == 0 {
		return false
	}
	return isMarket || price <= b.bidLevels[0].price
}

// simulateFOKFillableLocked computes whether incoming can be 100% filled via actual TradeFills
// without mutating book state, accounting for both Iceberg hidden reserves and STP rules.
func (b *L3OrderBook) simulateFOKFillableLocked(incoming *L3Order, totalRequired int64, stp STPMode) bool {
	var levels []*l3PriceLevel
	if incoming.Side == "BUY" {
		levels = b.askLevels
	} else {
		levels = b.bidLevels
	}

	type simOrd struct {
		partID string
		disp   int64
		hid    int64
		peak   int64
	}

	var filled int64
	rem := totalRequired
	checkSelf := incoming.ParticipantID != "" && stp != STPNone

	for _, lvl := range levels {
		if rem <= 0 {
			break
		}
		if !incoming.IsMarket {
			if incoming.Side == "BUY" && lvl.price > incoming.Price {
				break
			}
			if incoming.Side == "SELL" && lvl.price < incoming.Price {
				break
			}
		}

		hasSelfAtLevel := false
		if checkSelf {
			for _, mo := range lvl.orders {
				if mo.ParticipantID == incoming.ParticipantID {
					hasSelfAtLevel = true
					break
				}
			}
		}

		if !hasSelfAtLevel {
			avail := lvl.visibleVol + lvl.hiddenVol
			if avail >= rem {
				filled += rem
				rem = 0
				break
			}
			filled += avail
			rem -= avail
			continue
		}

		q := make([]simOrd, len(lvl.orders))
		for i, mo := range lvl.orders {
			q[i] = simOrd{
				partID: mo.ParticipantID,
				disp:   mo.DisplayQty,
				hid:    mo.HiddenReserveQty,
				peak:   mo.PeakDisplayQty,
			}
		}

		for len(q) > 0 && rem > 0 {
			head := &q[0]
			if checkSelf && head.partID == incoming.ParticipantID {
				switch stp {
				case STPCancelNewest, STPCancelBoth:
					return false
				case STPCancelOldest:
					q = q[1:]
					continue
				case STPDecrementAndCancel:
					// Any self-decrement reduces unfilled quantity without generating a fill, so 100% fill is impossible.
					return false
				}
			}

			match := rem
			if head.disp < match {
				match = head.disp
			}
			rem -= match
			filled += match
			head.disp -= match
			if head.disp == 0 {
				if head.hid > 0 {
					rep := head.peak
					if rep <= 0 || rep > head.hid {
						rep = head.hid
					}
					head.disp = rep
					head.hid -= rep
					moved := *head
					if len(q) > 1 {
						copy(q[0:], q[1:])
						q[len(q)-1] = moved
					}
				} else {
					q = q[1:]
				}
			}
		}
	}

	return filled >= totalRequired
}

func (b *L3OrderBook) insertRestingOrderLocked(ord *L3Order) {
	b.ordersByID[ord.ID] = ord
	if ord.Side == "BUY" {
		idx := 0
		for idx < len(b.bidLevels) && b.bidLevels[idx].price > ord.Price {
			idx++
		}
		if idx < len(b.bidLevels) && b.bidLevels[idx].price == ord.Price {
			lvl := b.bidLevels[idx]
			lvl.orders = append(lvl.orders, ord)
			lvl.visibleVol += ord.DisplayQty
			lvl.hiddenVol += ord.HiddenReserveQty
			return
		}
		newLvl := &l3PriceLevel{
			price:      ord.Price,
			orders:     []*L3Order{ord},
			visibleVol: ord.DisplayQty,
			hiddenVol:  ord.HiddenReserveQty,
		}
		b.bidLevels = append(b.bidLevels, nil)
		copy(b.bidLevels[idx+1:], b.bidLevels[idx:])
		b.bidLevels[idx] = newLvl
		return
	}

	idx := 0
	for idx < len(b.askLevels) && b.askLevels[idx].price < ord.Price {
		idx++
	}
	if idx < len(b.askLevels) && b.askLevels[idx].price == ord.Price {
		lvl := b.askLevels[idx]
		lvl.orders = append(lvl.orders, ord)
		lvl.visibleVol += ord.DisplayQty
		lvl.hiddenVol += ord.HiddenReserveQty
		return
	}
	newLvl := &l3PriceLevel{
		price:      ord.Price,
		orders:     []*L3Order{ord},
		visibleVol: ord.DisplayQty,
		hiddenVol:  ord.HiddenReserveQty,
	}
	b.askLevels = append(b.askLevels, nil)
	copy(b.askLevels[idx+1:], b.askLevels[idx:])
	b.askLevels[idx] = newLvl
}

func (b *L3OrderBook) removeOrderFromBookLocked(ord *L3Order) bool {
	var levels *[]*l3PriceLevel
	if ord.Side == "BUY" {
		levels = &b.bidLevels
	} else {
		levels = &b.askLevels
	}
	for lIdx, lvl := range *levels {
		if lvl.price != ord.Price {
			continue
		}
		for oIdx, cand := range lvl.orders {
			if cand.ID == ord.ID {
				lvl.visibleVol -= cand.DisplayQty
				lvl.hiddenVol -= cand.HiddenReserveQty
				lvl.orders = append(lvl.orders[:oIdx], lvl.orders[oIdx+1:]...)
				if len(lvl.orders) == 0 {
					*levels = append((*levels)[:lIdx], (*levels)[lIdx+1:]...)
				}
				delete(b.ordersByID, ord.ID)
				return true
			}
		}
	}
	return false
}

func (b *L3OrderBook) matchAggressiveLocked(incoming *L3Order, totalRemaining int64, stp STPMode) (remAfter int64, fills []L3TradeFill, stpEvents []L3STPEvent, canceledBySTP int64) {
	rem := totalRemaining
	checkSelf := incoming.ParticipantID != "" && stp != STPNone

	var oppLevels *[]*l3PriceLevel
	if incoming.Side == "BUY" {
		oppLevels = &b.askLevels
	} else {
		oppLevels = &b.bidLevels
	}

	for len(*oppLevels) > 0 && rem > 0 {
		lvl := (*oppLevels)[0]
		if !incoming.IsMarket {
			if incoming.Side == "BUY" && lvl.price > incoming.Price {
				break
			}
			if incoming.Side == "SELL" && lvl.price < incoming.Price {
				break
			}
		}

		stoppedIncoming := false
		for len(lvl.orders) > 0 && rem > 0 {
			maker := lvl.orders[0]

			if checkSelf && maker.ParticipantID == incoming.ParticipantID {
				makerTotal := maker.DisplayQty + maker.HiddenReserveQty
				switch stp {
				case STPCancelNewest:
					stpEvents = append(stpEvents, L3STPEvent{
						Mode:             STPCancelNewest,
						ParticipantID:    incoming.ParticipantID,
						TakerOrderID:     incoming.ID,
						MakerOrderID:     maker.ID,
						Price:            lvl.price,
						TakerCanceledQty: rem,
						MakerCanceledQty: 0,
					})
					canceledBySTP += rem
					rem = 0
					stoppedIncoming = true

				case STPCancelOldest:
					stpEvents = append(stpEvents, L3STPEvent{
						Mode:             STPCancelOldest,
						ParticipantID:    incoming.ParticipantID,
						TakerOrderID:     incoming.ID,
						MakerOrderID:     maker.ID,
						Price:            lvl.price,
						TakerCanceledQty: 0,
						MakerCanceledQty: makerTotal,
					})
					lvl.visibleVol -= maker.DisplayQty
					lvl.hiddenVol -= maker.HiddenReserveQty
					maker.CanceledQty += makerTotal
					maker.DisplayQty = 0
					maker.HiddenReserveQty = 0
					lvl.orders = lvl.orders[1:]
					delete(b.ordersByID, maker.ID)
					continue

				case STPCancelBoth:
					stpEvents = append(stpEvents, L3STPEvent{
						Mode:             STPCancelBoth,
						ParticipantID:    incoming.ParticipantID,
						TakerOrderID:     incoming.ID,
						MakerOrderID:     maker.ID,
						Price:            lvl.price,
						TakerCanceledQty: rem,
						MakerCanceledQty: makerTotal,
					})
					lvl.visibleVol -= maker.DisplayQty
					lvl.hiddenVol -= maker.HiddenReserveQty
					maker.CanceledQty += makerTotal
					maker.DisplayQty = 0
					maker.HiddenReserveQty = 0
					lvl.orders = lvl.orders[1:]
					delete(b.ordersByID, maker.ID)
					canceledBySTP += rem
					rem = 0
					stoppedIncoming = true

				case STPDecrementAndCancel:
					dec := rem
					if makerTotal < dec {
						dec = makerTotal
					}
					stpEvents = append(stpEvents, L3STPEvent{
						Mode:             STPDecrementAndCancel,
						ParticipantID:    incoming.ParticipantID,
						TakerOrderID:     incoming.ID,
						MakerOrderID:     maker.ID,
						Price:            lvl.price,
						TakerCanceledQty: dec,
						MakerCanceledQty: dec,
					})
					canceledBySTP += dec
					rem -= dec
					maker.CanceledQty += dec

					if dec < maker.DisplayQty {
						// Partial decrement of visible slice preserves FIFO queue position.
						maker.DisplayQty -= dec
						lvl.visibleVol -= dec
					} else {
						fromHidden := dec - maker.DisplayQty
						lvl.visibleVol -= maker.DisplayQty
						maker.DisplayQty = 0
						maker.HiddenReserveQty -= fromHidden
						lvl.hiddenVol -= fromHidden

						if maker.HiddenReserveQty > 0 {
							rep := maker.PeakDisplayQty
							if rep <= 0 || rep > maker.HiddenReserveQty {
								rep = maker.HiddenReserveQty
							}
							maker.DisplayQty = rep
							maker.HiddenReserveQty -= rep
							maker.ReplenishCount++
							maker.Sequence = b.nextSeqLocked()
							lvl.visibleVol += rep
							lvl.hiddenVol -= rep
							if len(lvl.orders) > 1 {
								copy(lvl.orders[0:], lvl.orders[1:])
								lvl.orders[len(lvl.orders)-1] = maker
							}
						} else {
							lvl.orders = lvl.orders[1:]
							delete(b.ordersByID, maker.ID)
						}
					}
					if rem == 0 {
						stoppedIncoming = true
					}
					continue
				}
			}

			if stoppedIncoming {
				break
			}

			matchQty := rem
			if maker.DisplayQty < matchQty {
				matchQty = maker.DisplayQty
			}

			buyID, sellID := incoming.ID, maker.ID
			if incoming.Side == "SELL" {
				buyID, sellID = maker.ID, incoming.ID
			}

			rem -= matchQty
			incoming.FilledQty += matchQty
			maker.DisplayQty -= matchQty
			maker.FilledQty += matchQty
			lvl.visibleVol -= matchQty

			b.tradedVolume += matchQty
			notionalDelta := new(big.Int).Mul(big.NewInt(lvl.price), big.NewInt(matchQty))
			b.tradedNotional.Add(b.tradedNotional, notionalDelta)

			replenished := false
			if maker.DisplayQty == 0 {
				if maker.HiddenReserveQty > 0 {
					// Exchange FIFO Iceberg replenishment: reveal next PeakDisplayQty slice at BACK of this price level's time queue.
					rep := maker.PeakDisplayQty
					if rep <= 0 || rep > maker.HiddenReserveQty {
						rep = maker.HiddenReserveQty
					}
					maker.DisplayQty = rep
					maker.HiddenReserveQty -= rep
					maker.ReplenishCount++
					maker.Sequence = b.nextSeqLocked()
					lvl.visibleVol += rep
					lvl.hiddenVol -= rep
					replenished = true

					if len(lvl.orders) > 1 {
						copy(lvl.orders[0:], lvl.orders[1:])
						lvl.orders[len(lvl.orders)-1] = maker
					}
				} else {
					lvl.orders = lvl.orders[1:]
					delete(b.ordersByID, maker.ID)
				}
			}

			fills = append(fills, L3TradeFill{
				BuyOrderID:       buyID,
				SellOrderID:      sellID,
				TakerOrderID:     incoming.ID,
				MakerOrderID:     maker.ID,
				AggressorSide:    incoming.Side,
				Price:            lvl.price,
				Quantity:         matchQty,
				MakerReplenished: replenished,
				Sequence:         b.nextSeqLocked(),
			})
		}

		if len(lvl.orders) == 0 {
			*oppLevels = (*oppLevels)[1:]
		}
		if stoppedIncoming {
			break
		}
	}

	return rem, fills, stpEvents, canceledBySTP
}

func resolveOrderQuantities(ord L3Order) (peakDisplay, display, hidden, total int64, err error) {
	if ord.DisplayQty < 0 || ord.HiddenReserveQty < 0 || ord.Quantity < 0 || ord.PeakDisplayQty < 0 {
		return 0, 0, 0, 0, fmt.Errorf("%w: negative order quantities are forbidden", ErrInvalidL3Order)
	}
	display = ord.DisplayQty
	hidden = ord.HiddenReserveQty
	if display == 0 && hidden == 0 && ord.Quantity > 0 {
		display = ord.Quantity
	} else if display > 0 && hidden == 0 && ord.Quantity > display {
		hidden = ord.Quantity - display
	} else if ord.Quantity > 0 && ord.Quantity != display+hidden {
		return 0, 0, 0, 0, fmt.Errorf("%w: quantity (%d) != display_qty (%d) + hidden_reserve_qty (%d)",
			ErrInvalidL3Order, ord.Quantity, display, hidden)
	}

	if display <= 0 {
		return 0, 0, 0, 0, fmt.Errorf("%w: display_qty must be > 0", ErrInvalidL3Order)
	}
	peakDisplay = ord.PeakDisplayQty
	if peakDisplay == 0 {
		peakDisplay = display
	}
	if peakDisplay < display {
		peakDisplay = display
	}
	total = display + hidden
	if total <= 0 {
		return 0, 0, 0, 0, fmt.Errorf("%w: integer overflow in order quantity", ErrInvalidL3Order)
	}
	return peakDisplay, display, hidden, total, nil
}

// SubmitOrder validates and processes an institutional L3 order with GTC/IOC/FOK/PostOnly,
// Iceberg peak-slice replenishment, and ParticipantID Self-Trade Prevention.
func (b *L3OrderBook) SubmitOrder(ord L3Order) (L3ExecutionReport, error) {
	id := strings.TrimSpace(ord.ID)
	if id == "" {
		return L3ExecutionReport{}, fmt.Errorf("%w: non-empty order ID required", ErrInvalidL3Order)
	}
	side, err := normalizeSide(ord.Side)
	if err != nil {
		return L3ExecutionReport{}, err
	}
	tif, err := normalizeTIF(ord.TimeInForce, ord.IsMarket)
	if err != nil {
		return L3ExecutionReport{}, err
	}
	if !ord.IsMarket && ord.Price <= 0 {
		return L3ExecutionReport{}, fmt.Errorf("%w: positive limit price required", ErrInvalidL3Order)
	}
	peakDisp, disp, hid, totalQty, err := resolveOrderQuantities(ord)
	if err != nil {
		return L3ExecutionReport{}, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, dup := b.ordersByID[id]; dup {
		return L3ExecutionReport{}, fmt.Errorf("%w: %s", ErrDuplicateOrderID, id)
	}
	stp, err := normalizeSTP(ord.STPMode, b.DefaultSTPMode)
	if err != nil {
		return L3ExecutionReport{}, err
	}

	// Ensure initial OFI baseline is captured before mutating book state.
	if !b.hasOFIBaseline {
		b.prevBidTop, b.prevAskTop = b.captureOFISnapshotLocked()
		b.hasOFIBaseline = true
	}

	// 1. Maker-Only PostOnly crossing check: reject immediately without matching or mutating the book.
	if tif == PostOnly && b.wouldCrossLocked(side, false, ord.Price) {
		return L3ExecutionReport{
			OrderID:      id,
			Status:       L3StatusRejectedPostOnly,
			Rejected:     true,
			RejectReason: "POST_ONLY_WOULD_CROSS",
			CanceledQty:  totalQty,
		}, nil
	}

	working := &L3Order{
		ID:               id,
		ParticipantID:    strings.TrimSpace(ord.ParticipantID),
		Side:             side,
		Price:            ord.Price,
		IsMarket:         ord.IsMarket,
		TimeInForce:      tif,
		STPMode:          stp,
		Quantity:         totalQty,
		PeakDisplayQty:   peakDisp,
		DisplayQty:       disp,
		HiddenReserveQty: hid,
		Sequence:         b.nextSeqLocked(),
	}

	// 2. Atomic Fill-Or-Kill check: verify full totalQty can fill without STP shortfall prior to mutating state.
	if tif == FOK && !b.simulateFOKFillableLocked(working, totalQty, stp) {
		return L3ExecutionReport{
			OrderID:      id,
			Status:       L3StatusRejectedFOK,
			Rejected:     true,
			RejectReason: "FOK_INSUFFICIENT_LIQUIDITY",
			CanceledQty:  totalQty,
		}, nil
	}

	// 3. Aggressive Price-Time matching with Iceberg FIFO replenishment and STP.
	rem, fills, stpEvents, stpCanceled := b.matchAggressiveLocked(working, totalQty, stp)
	working.CanceledQty += stpCanceled

	var status L3OrderStatus
	switch {
	case rem == 0 && working.FilledQty == totalQty:
		status = L3StatusFilled
	case rem == 0 && stpCanceled > 0:
		status = L3StatusCanceledSTP
	case tif == IOC || working.IsMarket:
		working.CanceledQty += rem
		working.DisplayQty = 0
		working.HiddenReserveQty = 0
		status = L3StatusCanceledIOC
	default:
		// Rest remaining GTC / PostOnly liquidity on the book, showing at most PeakDisplayQty visibly.
		restDisp := working.PeakDisplayQty
		if restDisp > rem {
			restDisp = rem
		}
		working.DisplayQty = restDisp
		working.HiddenReserveQty = rem - restDisp
		b.insertRestingOrderLocked(working)
		if working.FilledQty > 0 {
			status = L3StatusPartiallyFilled
		} else {
			status = L3StatusResting
		}
	}

	b.recordOFITransitionLocked()

	return L3ExecutionReport{
		OrderID:             working.ID,
		Status:              status,
		FilledQty:           working.FilledQty,
		RemainingDisplayQty: working.DisplayQty,
		RemainingHiddenQty:  working.HiddenReserveQty,
		CanceledQty:         working.CanceledQty,
		Fills:               fills,
		STPEvents:           stpEvents,
	}, nil
}

// ModifyOrder amends a resting order's price and/or visible/hidden quantities.
// In-place size reductions at the same price preserve exact FIFO queue priority;
// price changes or size increases reset FIFO priority to the back of the target price queue.
func (b *L3OrderBook) ModifyOrder(req L3ModifyRequest) (L3ExecutionReport, error) {
	id := strings.TrimSpace(req.OrderID)
	if id == "" {
		return L3ExecutionReport{}, fmt.Errorf("%w: order_id required", ErrInvalidL3Order)
	}
	if req.NewDisplayQty <= 0 || req.NewHiddenReserveQty < 0 || req.NewPrice < 0 {
		return L3ExecutionReport{}, fmt.Errorf("%w: invalid modify quantities or price", ErrInvalidL3Order)
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	ord, exists := b.ordersByID[id]
	if !exists {
		return L3ExecutionReport{}, fmt.Errorf("%w: %s", ErrOrderNotFound, id)
	}

	if !b.hasOFIBaseline {
		b.prevBidTop, b.prevAskTop = b.captureOFISnapshotLocked()
		b.hasOFIBaseline = true
	}

	targetPrice := req.NewPrice
	if targetPrice == 0 {
		targetPrice = ord.Price
	}

	oldTotal := ord.DisplayQty + ord.HiddenReserveQty
	newTotal := req.NewDisplayQty + req.NewHiddenReserveQty

	// Case 1: Same price AND neither total size nor displayed slice increased -> in-place priority-preserving amendment!
	if targetPrice == ord.Price && newTotal <= oldTotal && req.NewDisplayQty <= ord.DisplayQty {
		var levels []*l3PriceLevel
		if ord.Side == "BUY" {
			levels = b.bidLevels
		} else {
			levels = b.askLevels
		}
		for _, lvl := range levels {
			if lvl.price == ord.Price {
				lvl.visibleVol += req.NewDisplayQty - ord.DisplayQty
				lvl.hiddenVol += req.NewHiddenReserveQty - ord.HiddenReserveQty
				break
			}
		}
		ord.DisplayQty = req.NewDisplayQty
		ord.HiddenReserveQty = req.NewHiddenReserveQty
		if req.NewHiddenReserveQty == 0 && ord.PeakDisplayQty > req.NewDisplayQty {
			ord.PeakDisplayQty = req.NewDisplayQty
		}

		b.recordOFITransitionLocked()

		return L3ExecutionReport{
			OrderID:             ord.ID,
			Status:              L3StatusModified,
			PriorityPreserved:   true,
			PriorityReset:       false,
			FilledQty:           ord.FilledQty,
			RemainingDisplayQty: ord.DisplayQty,
			RemainingHiddenQty:  ord.HiddenReserveQty,
		}, nil
	}

	// Case 2: Price change OR size/display increase -> priority reset (remove old slot, assign new sequence, match if crossing, rest at back).
	if ord.TimeInForce == PostOnly {
		// Temporarily check if targetPrice crosses opposite side.
		if b.wouldCrossLocked(ord.Side, false, targetPrice) {
			return L3ExecutionReport{
				OrderID:      ord.ID,
				Status:       L3StatusRejectedPostOnly,
				Rejected:     true,
				RejectReason: "POST_ONLY_MODIFY_WOULD_CROSS",
				RemainingDisplayQty: ord.DisplayQty,
				RemainingHiddenQty:  ord.HiddenReserveQty,
			}, nil
		}
	}

	b.removeOrderFromBookLocked(ord)

	ord.Price = targetPrice
	ord.PeakDisplayQty = req.NewDisplayQty
	ord.DisplayQty = req.NewDisplayQty
	ord.HiddenReserveQty = req.NewHiddenReserveQty
	ord.Sequence = b.nextSeqLocked()

	stp, _ := normalizeSTP(ord.STPMode, b.DefaultSTPMode)
	rem, fills, stpEvents, stpCanceled := b.matchAggressiveLocked(ord, newTotal, stp)
	ord.CanceledQty += stpCanceled

	var status L3OrderStatus
	switch {
	case rem == 0 && stpCanceled == 0:
		ord.DisplayQty = 0
		ord.HiddenReserveQty = 0
		status = L3StatusFilled
	case rem == 0 && stpCanceled > 0:
		ord.DisplayQty = 0
		ord.HiddenReserveQty = 0
		status = L3StatusCanceledSTP
	default:
		restDisp := ord.PeakDisplayQty
		if restDisp > rem {
			restDisp = rem
		}
		ord.DisplayQty = restDisp
		ord.HiddenReserveQty = rem - restDisp
		b.insertRestingOrderLocked(ord)
		if len(fills) > 0 {
			status = L3StatusPartiallyFilled
		} else {
			status = L3StatusModified
		}
	}

	b.recordOFITransitionLocked()

	return L3ExecutionReport{
		OrderID:             ord.ID,
		Status:              status,
		PriorityPreserved:   false,
		PriorityReset:       true,
		FilledQty:           ord.FilledQty,
		RemainingDisplayQty: ord.DisplayQty,
		RemainingHiddenQty:  ord.HiddenReserveQty,
		CanceledQty:         ord.CanceledQty,
		Fills:               fills,
		STPEvents:           stpEvents,
	}, nil
}

// CancelOrder removes a resting order by ID and updates the multi-level OFI accumulator.
func (b *L3OrderBook) CancelOrder(orderID string) bool {
	id := strings.TrimSpace(orderID)
	b.mu.Lock()
	defer b.mu.Unlock()

	ord, ok := b.ordersByID[id]
	if !ok {
		return false
	}
	if !b.hasOFIBaseline {
		b.prevBidTop, b.prevAskTop = b.captureOFISnapshotLocked()
		b.hasOFIBaseline = true
	}
	removed := b.removeOrderFromBookLocked(ord)
	if removed {
		b.recordOFITransitionLocked()
	}
	return removed
}

// GetOrder returns a snapshot copy of a resting order on L3OrderBook.
func (b *L3OrderBook) GetOrder(orderID string) (*L3Order, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	ord, ok := b.ordersByID[strings.TrimSpace(orderID)]
	if !ok {
		return nil, false
	}
	return cloneL3Order(ord), true
}

// QueueOrderIDsAtPrice returns the ordered FIFO slice of resting order IDs at (side, price).
func (b *L3OrderBook) QueueOrderIDsAtPrice(side string, price int64) []string {
	b.mu.RLock()
	defer b.mu.RUnlock()

	var levels []*l3PriceLevel
	if strings.EqualFold(strings.TrimSpace(side), "BUY") {
		levels = b.bidLevels
	} else {
		levels = b.askLevels
	}
	for _, lvl := range levels {
		if lvl.price == price {
			ids := make([]string, len(lvl.orders))
			for i, o := range lvl.orders {
				ids[i] = o.ID
			}
			return ids
		}
	}
	return nil
}

func roundImbalanceBps(bidVol, askVol int64) int64 {
	sum := bidVol + askVol
	if sum <= 0 {
		return 0
	}
	diff := bidVol - askVol
	num := new(big.Int).Mul(big.NewInt(diff), big.NewInt(10_000))
	den := big.NewInt(sum)
	neg := num.Sign() < 0
	absNum := new(big.Int).Abs(num)
	q, r := new(big.Int).QuoRem(absNum, den, new(big.Int))
	if new(big.Int).Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q.Int64()
}

// ComputeL3Microstructure computes Stoikov volume-weighted MicropriceTicks, displayed BookImbalanceBps,
// and Cont–Kukanov–Stoikov multi-level Order Flow Imbalance (OFI) across depthLevels.
func ComputeL3Microstructure(book *L3OrderBook, depthLevels int) L3MicrostructureAnalytics {
	if book == nil {
		return L3MicrostructureAnalytics{}
	}
	if depthLevels <= 0 {
		depthLevels = 5
	}
	if depthLevels > maxTrackedOFILevels {
		depthLevels = maxTrackedOFILevels
	}

	book.mu.RLock()
	defer book.mu.RUnlock()

	var bestBid, bestAsk, bestBidQty, bestAskQty int64
	if len(book.bidLevels) > 0 {
		bestBid = book.bidLevels[0].price
		bestBidQty = book.bidLevels[0].visibleVol
	}
	if len(book.askLevels) > 0 {
		bestAsk = book.askLevels[0].price
		bestAskQty = book.askLevels[0].visibleVol
	}

	var spread int64
	var mid, micro float64
	switch {
	case bestBid > 0 && bestAsk > 0:
		spread = bestAsk - bestBid
		mid = 0.5 * float64(bestBid+bestAsk)
		if bestBidQty+bestAskQty > 0 {
			// Volume-weighted Stoikov microprice: (P_bid * Q_ask + P_ask * Q_bid) / (Q_bid + Q_ask)
			num := new(big.Int).Add(
				new(big.Int).Mul(big.NewInt(bestBid), big.NewInt(bestAskQty)),
				new(big.Int).Mul(big.NewInt(bestAsk), big.NewInt(bestBidQty)),
			)
			micro, _ = new(big.Rat).SetFrac(num, big.NewInt(bestBidQty+bestAskQty)).Float64()
		} else {
			micro = mid
		}
	case bestBid > 0:
		mid = float64(bestBid)
		micro = float64(bestBid)
	case bestAsk > 0:
		mid = float64(bestAsk)
		micro = float64(bestAsk)
	}

	var bidDepthVol, askDepthVol int64
	var totalHiddenBid, totalHiddenAsk int64

	bidSnap := make([]L3DepthLevel, 0, min(depthLevels, len(book.bidLevels)))
	for i, lvl := range book.bidLevels {
		totalHiddenBid += lvl.hiddenVol
		if i < depthLevels {
			bidDepthVol += lvl.visibleVol
			bidSnap = append(bidSnap, L3DepthLevel{
				Price:         lvl.price,
				DisplayVolume: lvl.visibleVol,
				HiddenVolume:  lvl.hiddenVol,
				OrderCount:    len(lvl.orders),
			})
		}
	}

	askSnap := make([]L3DepthLevel, 0, min(depthLevels, len(book.askLevels)))
	for i, lvl := range book.askLevels {
		totalHiddenAsk += lvl.hiddenVol
		if i < depthLevels {
			askDepthVol += lvl.visibleVol
			askSnap = append(askSnap, L3DepthLevel{
				Price:         lvl.price,
				DisplayVolume: lvl.visibleVol,
				HiddenVolume:  lvl.hiddenVol,
				OrderCount:    len(lvl.orders),
			})
		}
	}

	levelOFI := make([]int64, depthLevels)
	var multiOFI int64
	for m := 0; m < depthLevels; m++ {
		levelOFI[m] = book.ofiAccum[m]
		multiOFI += book.ofiAccum[m]
	}

	return L3MicrostructureAnalytics{
		Symbol:               book.Symbol,
		DepthLevels:          depthLevels,
		BestBidTicks:         bestBid,
		BestAskTicks:         bestAsk,
		BestBidQty:           bestBidQty,
		BestAskQty:           bestAskQty,
		SpreadTicks:          spread,
		MidPriceTicks:        mid,
		MicropriceTicks:      micro,
		BookImbalanceBps:     roundImbalanceBps(bidDepthVol, askDepthVol),
		L1ImbalanceBps:       roundImbalanceBps(bestBidQty, bestAskQty),
		BidDepthVolume:       bidDepthVol,
		AskDepthVolume:       askDepthVol,
		HiddenBidVolume:      totalHiddenBid,
		HiddenAskVolume:      totalHiddenAsk,
		OrderFlowImbalance:   multiOFI,
		L1OrderFlowImbalance: book.ofiAccum[0],
		LevelOFI:             levelOFI,
		BidLevels:            bidSnap,
		AskLevels:            askSnap,
	}
}

// VWAPExecutionSweep simulates walking the opposite book depth for targetQty without mutating L3OrderBook,
// returning exact VWAP execution price ticks, notional, depth levels consumed, and slippage in bps.
func (b *L3OrderBook) VWAPExecutionSweep(side string, targetQty int64) (L3VWAPSweepResult, error) {
	normSide, err := normalizeSide(side)
	if err != nil {
		return L3VWAPSweepResult{}, err
	}
	if targetQty <= 0 {
		return L3VWAPSweepResult{}, fmt.Errorf("%w: targetQty must be > 0", ErrInvalidL3Order)
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	var levels []*l3PriceLevel
	var touch int64
	if normSide == "BUY" {
		levels = b.askLevels
		if len(b.askLevels) > 0 {
			touch = b.askLevels[0].price
		}
	} else {
		levels = b.bidLevels
		if len(b.bidLevels) > 0 {
			touch = b.bidLevels[0].price
		}
	}

	var mid float64
	if len(b.bidLevels) > 0 && len(b.askLevels) > 0 {
		mid = 0.5 * float64(b.bidLevels[0].price+b.askLevels[0].price)
	}

	var visFilled, worstPrice int64
	var levelsUsed int
	visNotionalBig := new(big.Int)

	var fullFilled int64
	fullNotionalBig := new(big.Int)

	for _, lvl := range levels {
		if visFilled < targetQty && lvl.visibleVol > 0 {
			take := targetQty - visFilled
			if lvl.visibleVol < take {
				take = lvl.visibleVol
			}
			visFilled += take
			worstPrice = lvl.price
			levelsUsed++
			visNotionalBig.Add(visNotionalBig, new(big.Int).Mul(big.NewInt(lvl.price), big.NewInt(take)))
		}
		if fullFilled < targetQty {
			fullAvail := lvl.visibleVol + lvl.hiddenVol
			if fullAvail > 0 {
				takeFull := targetQty - fullFilled
				if fullAvail < takeFull {
					takeFull = fullAvail
				}
				fullFilled += takeFull
				fullNotionalBig.Add(fullNotionalBig, new(big.Int).Mul(big.NewInt(lvl.price), big.NewInt(takeFull)))
			}
		}
		if visFilled >= targetQty && fullFilled >= targetQty {
			break
		}
	}

	var vwap, fullVWAP, slipTouchBps, slipMidBps float64
	var notionalInt64 int64
	if visNotionalBig.IsInt64() {
		notionalInt64 = visNotionalBig.Int64()
	}
	if visFilled > 0 {
		vwap, _ = new(big.Rat).SetFrac(visNotionalBig, big.NewInt(visFilled)).Float64()
		if touch > 0 {
			if normSide == "BUY" {
				slipTouchBps = 10_000.0 * (vwap - float64(touch)) / float64(touch)
			} else {
				slipTouchBps = 10_000.0 * (float64(touch) - vwap) / float64(touch)
			}
		}
		if mid > 0 {
			if normSide == "BUY" {
				slipMidBps = 10_000.0 * (vwap - mid) / mid
			} else {
				slipMidBps = 10_000.0 * (mid - vwap) / mid
			}
		}
	}
	if fullFilled > 0 {
		fullVWAP, _ = new(big.Rat).SetFrac(fullNotionalBig, big.NewInt(fullFilled)).Float64()
	}

	return L3VWAPSweepResult{
		Side:                     normSide,
		TargetQty:                targetQty,
		FilledQty:                visFilled,
		UnfilledQty:              targetQty - visFilled,
		FullyFillable:            visFilled == targetQty,
		TotalNotionalTicks:       notionalInt64,
		VWAPTicks:                vwap,
		ReferenceTouchTicks:      touch,
		WorstFillPriceTicks:      worstPrice,
		LevelsConsumed:           levelsUsed,
		SlippageFromTouchBps:     slipTouchBps,
		SlippageFromMidBps:       slipMidBps,
		HiddenInclusiveFilledQty: fullFilled,
		HiddenInclusiveVWAPTicks: fullVWAP,
	}, nil
}
