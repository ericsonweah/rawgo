package disruptor

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

type diamondEvent struct {
	SeqID       int64
	Payload     int64
	JournalCRC  uint64
	ReplicaNode uint64
}

func TestVersionConstantV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version = %q, got %q", "v0.2.0", Version)
	}
}

func TestDiamondPipelineParallelStagesAndCompositeBarrier(t *testing.T) {
	const totalEvents = 4096
	const batchSize = 16

	var journalBatches atomic.Int64
	var replicaBatches atomic.Int64
	var businessCount atomic.Int64
	var checksumAcc atomic.Uint64
	var orderViolation atomic.Int64
	expectedNextBiz := int64(0)

	dp, err := NewDiamondPipeline[diamondEvent](
		256, // Intentionally smaller than totalEvents (4096) to stress gating wrap-around!
		ProducerSingle,
		YieldingWaitStrategy{SpinTries: 50},
		// Stage 1A: JournalConsumer
		func(ev *diamondEvent, seq int64, endOfBatch bool) {
			ev.JournalCRC = uint64(ev.Payload*31 + seq + 7)
			if endOfBatch {
				journalBatches.Add(1)
			}
		},
		// Stage 1B: ReplicationConsumer (runs in parallel with Stage 1A on disjoint struct field)
		func(ev *diamondEvent, seq int64, endOfBatch bool) {
			ev.ReplicaNode = uint64(ev.Payload*17 + seq + 13)
			if endOfBatch {
				replicaBatches.Add(1)
			}
		},
		// Stage 2: BusinessLogicConsumer (gated by composite SequenceBarrier over BOTH 1A & 1B)
		func(ev *diamondEvent, seq int64, _ bool) {
			if seq != expectedNextBiz {
				orderViolation.Add(1)
			}
			expectedNextBiz = seq + 1

			wantCRC := uint64(ev.Payload*31 + seq + 7)
			wantRep := uint64(ev.Payload*17 + seq + 13)
			if ev.JournalCRC != wantCRC || ev.ReplicaNode != wantRep {
				orderViolation.Add(1)
			}
			checksumAcc.Add(ev.JournalCRC ^ ev.ReplicaNode)
			businessCount.Add(1)
		},
	)
	if err != nil {
		t.Fatalf("NewDiamondPipeline failed: %v", err)
	}

	dp.Start()

	batch := make([]diamondEvent, batchSize)
	var expectedXorSum uint64
	for base := int64(0); base < totalEvents; base += batchSize {
		for i := int64(0); i < batchSize; i++ {
			seq := base + i
			payload := (seq + 1) * 100
			batch[i] = diamondEvent{
				SeqID:   seq,
				Payload: payload,
			}
			wantCRC := uint64(payload*31 + seq + 7)
			wantRep := uint64(payload*17 + seq + 13)
			expectedXorSum += wantCRC ^ wantRep
		}
		lo, hi := dp.PublishBatch(batch)
		if lo != base || hi != base+batchSize-1 {
			t.Fatalf("unexpected PublishBatch range [%d..%d], want [%d..%d]", lo, hi, base, base+batchSize-1)
		}
	}

	dp.Shutdown()

	if v := orderViolation.Load(); v != 0 {
		t.Fatalf("detected %d diamond stage dependency or ordering violations", v)
	}
	if got := businessCount.Load(); got != totalEvents {
		t.Fatalf("expected Stage 2 BusinessLogicConsumer to process %d events, got %d", totalEvents, got)
	}
	if got := checksumAcc.Load(); got != expectedXorSum {
		t.Fatalf("Stage 2 checksum mismatch: got %d, want %d", got, expectedXorSum)
	}
	if dp.JournalCursor() != totalEvents-1 || dp.ReplicationCursor() != totalEvents-1 || dp.BusinessCursor() != totalEvents-1 {
		t.Fatalf("unexpected final cursors: journal=%d repl=%d biz=%d",
			dp.JournalCursor(), dp.ReplicationCursor(), dp.BusinessCursor())
	}
	if journalBatches.Load() == 0 || replicaBatches.Load() == 0 {
		t.Fatalf("expected non-zero endOfBatch signals: journal=%d repl=%d", journalBatches.Load(), replicaBatches.Load())
	}
}

func TestPublishBatchZeroAllocations(t *testing.T) {
	rb, err := NewRingBuffer[int64](1024, ProducerSingle, BusySpinWaitStrategy{})
	if err != nil {
		t.Fatalf("NewRingBuffer: %v", err)
	}
	gate := NewPaddedSequence(InitialCursorValue)
	rb.AddGatingSequence(gate)

	batch := []int64{10, 20, 30, 40, 50, 60, 70, 80}
	allocs := testing.AllocsPerRun(1000, func() {
		_, hi := PublishBatch(rb, batch)
		gate.Set(hi)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations in PublishBatch, got %v", allocs)
	}
}

func TestWorkPoolCompetingConsumers8Producers4WorkersExactOnce(t *testing.T) {
	const numProducers = 8
	const numWorkers = 4
	const perProducer = 1000
	const totalEvents = numProducers * perProducer

	// Use capacity 256 (< 8000 total events) to heavily exercise multi-producer + per-worker gating wrap-around.
	rb, err := NewRingBuffer[int64](256, ProducerMulti, YieldingWaitStrategy{SpinTries: 50})
	if err != nil {
		t.Fatalf("NewRingBuffer: %v", err)
	}

	seen := make([]atomic.Int32, totalEvents)
	var sumValues atomic.Int64

	pool, err := NewWorkPool[int64](rb, numWorkers, func(ev *int64, _ int64) {
		val := *ev
		if val >= 0 && val < totalEvents {
			seen[val].Add(1)
		}
		sumValues.Add(val)
	})
	if err != nil {
		t.Fatalf("NewWorkPool: %v", err)
	}
	if pool.WorkerCount() != numWorkers {
		t.Fatalf("WorkerCount() = %d, want %d", pool.WorkerCount(), numWorkers)
	}

	pool.Start()

	var prodWG sync.WaitGroup
	for p := 0; p < numProducers; p++ {
		prodID := p
		prodWG.Add(1)
		go func() {
			defer prodWG.Done()
			base := int64(prodID * perProducer)
			// Mix single Publish and PublishBatch across all 8 concurrent producers!
			var localBatch [4]int64
			for i := int64(0); i < perProducer; i += 4 {
				localBatch[0] = base + i
				localBatch[1] = base + i + 1
				localBatch[2] = base + i + 2
				localBatch[3] = base + i + 3
				PublishBatch(rb, localBatch[:])
			}
		}()
	}

	prodWG.Wait()
	pool.Shutdown()

	if got := pool.ProcessedCount(); got != totalEvents {
		t.Fatalf("ProcessedCount() = %d, want %d", got, totalEvents)
	}

	wantSum := int64(totalEvents) * int64(totalEvents-1) / 2
	if got := sumValues.Load(); got != wantSum {
		t.Fatalf("sumValues = %d, want %d", got, wantSum)
	}

	for i := 0; i < totalEvents; i++ {
		if c := seen[i].Load(); c != 1 {
			t.Fatalf("event id %d processed %d times, want exactly 1", i, c)
		}
	}

	// Validation errors check
	if _, err := NewWorkPool[int64](nil, 2, func(*int64, int64) {}); !errors.Is(err, ErrNilRingBuffer) {
		t.Fatalf("expected ErrNilRingBuffer, got %v", err)
	}
	if _, err := NewWorkPool[int64](rb, 0, func(*int64, int64) {}); !errors.Is(err, ErrInvalidWorkerCount) {
		t.Fatalf("expected ErrInvalidWorkerCount, got %v", err)
	}
	if _, err := NewWorkPool[int64](rb, 2, nil); !errors.Is(err, ErrNilHandler) {
		t.Fatalf("expected ErrNilHandler, got %v", err)
	}
}

func BenchmarkPublishBatchZeroAlloc(b *testing.B) {
	rb, _ := NewRingBuffer[int64](65536, ProducerSingle, BusySpinWaitStrategy{})
	gate := NewPaddedSequence(InitialCursorValue)
	rb.AddGatingSequence(gate)
	batch := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, hi := PublishBatch(rb, batch)
		gate.Set(hi)
	}
}

func BenchmarkDiamondPipelineBatch(b *testing.B) {
	dp, err := NewDiamondPipeline[diamondEvent](
		65536,
		ProducerSingle,
		YieldingWaitStrategy{SpinTries: 200},
		func(ev *diamondEvent, seq int64, _ bool) { ev.JournalCRC = uint64(seq) },
		func(ev *diamondEvent, seq int64, _ bool) { ev.ReplicaNode = uint64(seq) },
		func(_ *diamondEvent, _ int64, _ bool) {},
	)
	if err != nil {
		b.Fatalf("NewDiamondPipeline: %v", err)
	}
	dp.Start()
	defer dp.Shutdown()

	batch := make([]diamondEvent, 16)
	for i := range batch {
		batch[i] = diamondEvent{Payload: int64(i + 1)}
	}

	b.ReportAllocs()
	b.ResetTimer()
	var lastHi int64 = InitialCursorValue
	for i := 0; i < b.N; i++ {
		_, lastHi = dp.PublishBatch(batch)
	}
	if lastHi >= 0 {
		dp.WaitUntilProcessed(lastHi)
	}
}
