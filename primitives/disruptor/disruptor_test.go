package disruptor

import (
	"errors"
	"sync"
	"testing"
	"unsafe"
)

func TestCacheLinePaddedSequenceAndRingBufferSingleAndMultiProducer(t *testing.T) {
	// 1. Verify PaddedSequence is at least 128 bytes to eliminate L1/L2 cache-line false sharing
	if sz := unsafe.Sizeof(PaddedSequence{}); sz < 128 {
		t.Fatalf("expected PaddedSequence sizeof >= 128 bytes, got %d", sz)
	}

	// 2. Verify power-of-two capacity check
	if _, err := NewRingBuffer[int64](100, ProducerSingle, nil); !errors.Is(err, ErrInvalidCapacity) {
		t.Fatalf("expected ErrInvalidCapacity for non-power-of-two size, got %v", err)
	}

	// 3. Single-producer ring buffer with consumer gating backpressure
	rb, err := NewRingBuffer[int64](8, ProducerSingle, BusySpinWaitStrategy{})
	if err != nil {
		t.Fatalf("NewRingBuffer failed: %v", err)
	}
	consumerSeq := NewPaddedSequence(InitialCursorValue)
	rb.AddGatingSequence(consumerSeq)

	// Fill all 8 slots
	for i := int64(0); i < 8; i++ {
		seq, err := rb.TryClaimNext()
		if err != nil {
			t.Fatalf("TryClaimNext(%d) unexpected error: %v", i, err)
		}
		*rb.Get(seq) = (i + 1) * 10
		rb.Publish(seq)
	}
	// 9th slot claim must fail with ErrInsufficientCapacity because consumerSeq is still -1
	if _, err := rb.TryClaimNext(); !errors.Is(err, ErrInsufficientCapacity) {
		t.Fatalf("expected ErrInsufficientCapacity when gating consumer is at -1, got %v", err)
	}

	// Advance consumer to sequence 3 -> 4 slots freed
	consumerSeq.Set(3)
	if rem := rb.RemainingCapacity(); rem != 4 {
		t.Fatalf("expected RemainingCapacity=4 after advancing consumer to 3, got %d", rem)
	}
	seq8, err := rb.TryClaimNext()
	if err != nil || seq8 != 8 {
		t.Fatalf("expected seq=8 after advancing consumer, got seq=%d err=%v", seq8, err)
	}
	*rb.Get(seq8) = 90
	rb.Publish(seq8)

	// 4. Multi-producer concurrent publishing & barrier consumption
	mpRB, err := NewRingBuffer[int64](1024, ProducerMulti, YieldingWaitStrategy{SpinTries: 50})
	if err != nil {
		t.Fatalf("NewRingBuffer(ProducerMulti) failed: %v", err)
	}
	mpConsumer := NewPaddedSequence(InitialCursorValue)
	mpRB.AddGatingSequence(mpConsumer)
	barrier := mpRB.NewBarrier()

	const producers = 4
	const perProducer = 500
	const totalEvents = producers * perProducer

	var wg sync.WaitGroup
	for p := 0; p < producers; p++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perProducer; i++ {
				seq := mpRB.ClaimNext()
				*mpRB.Get(seq) = 1
				mpRB.Publish(seq)
			}
		}()
	}

	var sum int64
	nextSeq := int64(0)
	for nextSeq < totalEvents {
		avail, err := barrier.WaitFor(nextSeq)
		if err != nil {
			t.Fatalf("barrier.WaitFor(%d) failed: %v", nextSeq, err)
		}
		for s := nextSeq; s <= avail; s++ {
			sum += *mpRB.Get(s)
		}
		mpConsumer.Set(avail)
		nextSeq = avail + 1
	}
	wg.Wait()
	if sum != totalEvents {
		t.Fatalf("expected sum=%d from multi-producer ring buffer, got %d", totalEvents, sum)
	}
}

func TestOrderBookPriceTimePriorityOrderTypesAndDisruptorEngine(t *testing.T) {
	eng, err := NewDisruptorMatchingEngine("BTC-USD", 256, ProducerSingle)
	if err != nil {
		t.Fatalf("NewDisruptorMatchingEngine: %v", err)
	}

	// 1. Place two resting ASK orders at 50,000 ($500.00) in FIFO time order (maker-1 then maker-2), plus one at 50,100
	eng.PublishCommand(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "ask-1", AccountID: "maker-alice", Symbol: "BTC-USD",
		Side: SideSell, Type: OrderLimit, PriceTicks: 50000, QuantityLots: 5, TimestampNs: 100,
	})
	eng.PublishCommand(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "ask-2", AccountID: "maker-bob", Symbol: "BTC-USD",
		Side: SideSell, Type: OrderLimit, PriceTicks: 50000, QuantityLots: 5, TimestampNs: 101,
	})
	eng.PublishCommand(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "ask-3", AccountID: "maker-carol", Symbol: "BTC-USD",
		Side: SideSell, Type: OrderLimit, PriceTicks: 50100, QuantityLots: 10, TimestampNs: 102,
	})
	// Place resting BID at 49,900
	eng.PublishCommand(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "bid-1", AccountID: "maker-dave", Symbol: "BTC-USD",
		Side: SideBuy, Type: OrderLimit, PriceTicks: 49900, QuantityLots: 8, TimestampNs: 103,
	})

	results, err := eng.DrainAvailable()
	if err != nil || len(results) != 4 {
		t.Fatalf("DrainAvailable expected 4 open resting orders, got %d (err=%v)", len(results), err)
	}

	snap := eng.Book.SnapshotL2(5)
	if snap.BestBidTicks != 49900 || snap.BestAskTicks != 50000 || snap.SpreadTicks != 100 || snap.MidPriceTicks != 49950 {
		t.Fatalf("unexpected L2 snapshot: %+v", snap)
	}

	// 2. Verify POST_ONLY rejection when crossing the spread (Buy at 50,000 crosses BestAsk 50,000)
	resPostOnly, err := eng.Book.Submit(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "po-cross", AccountID: "taker-1",
		Side: SideBuy, Type: OrderPostOnly, PriceTicks: 50000, QuantityLots: 2,
	})
	if !errors.Is(err, ErrPostOnlyWouldCross) || resPostOnly.Status != StatusRejected {
		t.Fatalf("expected ErrPostOnlyWouldCross and StatusRejected, got err=%v status=%s", err, resPostOnly.Status)
	}

	// 3. Verify FOK (Fill-Or-Kill) rejection when requesting 25 lots (only 20 ask lots available)
	resFOK, err := eng.Book.Submit(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "fok-too-big", AccountID: "taker-1",
		Side: SideBuy, Type: OrderFOK, PriceTicks: 50200, QuantityLots: 25,
	})
	if !errors.Is(err, ErrFOKInsufficientLiquidity) || resFOK.Status != StatusRejected {
		t.Fatalf("expected ErrFOKInsufficientLiquidity, got err=%v status=%s", err, resFOK.Status)
	}

	// 4. Submit Aggressive Limit BUY for 7 lots @ 50,050 -> must fill 5 from ask-1 (FIFO first) and 2 from ask-2 at maker price 50,000!
	eng.PublishCommand(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "buy-sweep", AccountID: "taker-inst", Symbol: "BTC-USD",
		Side: SideBuy, Type: OrderLimit, PriceTicks: 50050, QuantityLots: 7, TimestampNs: 200,
	})
	sweepRes, err := eng.DrainAvailable()
	if err != nil || len(sweepRes) != 1 {
		t.Fatalf("DrainAvailable sweep failed: %v", err)
	}
	sr := sweepRes[0]
	if sr.Status != StatusFilled || sr.FilledLots != 7 || len(sr.Fills) != 2 {
		t.Fatalf("expected StatusFilled with 7 lots across 2 fills, got %+v", sr)
	}
	if sr.Fills[0].MakerOrderID != "ask-1" || sr.Fills[0].QuantityLots != 5 || sr.Fills[0].PriceTicks != 50000 {
		t.Fatalf("expected first FIFO fill against ask-1 for 5 lots @ 50000, got %+v", sr.Fills[0])
	}
	if sr.Fills[1].MakerOrderID != "ask-2" || sr.Fills[1].QuantityLots != 2 || sr.Fills[1].PriceTicks != 50000 {
		t.Fatalf("expected second FIFO fill against ask-2 for 2 lots @ 50000, got %+v", sr.Fills[1])
	}

	// 5. Verify IOC (Immediate-Or-Cancel) partial fill + cancel remainder
	// Remaining at 50,000 is 3 lots (from ask-2). Submit IOC Buy @ 50,000 for 6 lots -> fills 3, cancels remaining 3.
	iocRes, err := eng.Book.Submit(OrderCommand{
		Command: CmdPlaceOrder, OrderID: "ioc-buy", AccountID: "taker-ioc",
		Side: SideBuy, Type: OrderIOC, PriceTicks: 50000, QuantityLots: 6, TimestampNs: 300,
	})
	if err != nil || iocRes.Status != StatusCanceled || iocRes.FilledLots != 3 || iocRes.RemainingLots != 0 {
		t.Fatalf("expected IOC partial fill (3 lots) and StatusCanceled remainder, got %+v (err=%v)", iocRes, err)
	}

	// 6. Verify CancelOrder
	cancelRes, err := eng.Book.Submit(OrderCommand{
		Command: CmdCancelOrder, OrderID: "bid-1",
	})
	if err != nil || cancelRes.Status != StatusCanceled {
		t.Fatalf("expected StatusCanceled for bid-1, got %+v (err=%v)", cancelRes, err)
	}
}

func BenchmarkDisruptorRingBufferSingleProducer(b *testing.B) {
	rb, _ := NewRingBuffer[OrderCommand](65536, ProducerSingle, BusySpinWaitStrategy{})
	consumerSeq := NewPaddedSequence(InitialCursorValue)
	rb.AddGatingSequence(consumerSeq)
	cmd := OrderCommand{
		Command: CmdPlaceOrder, OrderID: "ord-1", AccountID: "acc-1",
		Symbol: "BTC-USD", Side: SideBuy, Type: OrderLimit, PriceTicks: 50000, QuantityLots: 1,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := rb.ClaimNext()
		*rb.Get(seq) = cmd
		rb.Publish(seq)
		consumerSeq.Set(seq)
	}
}
