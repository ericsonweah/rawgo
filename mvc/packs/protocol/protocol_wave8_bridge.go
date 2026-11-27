package protocol

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/disruptor"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/stm"
)

// RaptorDisruptorSTMReport summarizes end-to-end verification of Protocol Pack Wave 8:
//   - fountain v0.2.0 (Systematic Pre-Coded Inactivation Raptor GF(256) Fountain Codec under packet loss)
//   - disruptor v0.2.0 (Mechanical-Sympathy DiamondPipeline + PublishBatch + Competing-Consumer WorkPool)
//   - stm v0.2.0 (TL2 Opacity STM with TChan, TMap, OrElse, Retry, and AlwaysInvariant rollback)
type RaptorDisruptorSTMReport struct {
	FountainVersion                  string                     `json:"fountain_version"`
	DisruptorVersion                 string                     `json:"disruptor_version"`
	STMVersion                       string                     `json:"stm_version"`
	RaptorSourceSymbolsK             int                        `json:"raptor_source_symbols_k"`
	RaptorPacketsDropped             int                        `json:"raptor_packets_dropped"`
	RaptorDecodeStats                fountain.RaptorDecodeStats `json:"raptor_decode_stats"`
	RaptorRecoveredExact             bool                       `json:"raptor_recovered_exact"`
	DiamondBatchEventsPublished      int                        `json:"diamond_batch_events_published"`
	DiamondStageOrderingVerified     bool                       `json:"diamond_stage_ordering_verified"`
	WorkPoolEventsProcessed          int64                      `json:"work_pool_events_processed"`
	STMAlwaysInvariantEnforced       bool                       `json:"stm_always_invariant_enforced"`
	STMTChanSelectAndTMapConsistent  bool                       `json:"stm_tchan_select_and_tmap_consistent"`
	AllCertified                     bool                       `json:"all_certified"`
}

type diamondPacketEvent struct {
	SeqID       int64
	AmountMinor int64
	Journaled   atomic.Bool
	Replicated  atomic.Bool
}

// ProbeRaptorDisruptorAndSTMSuite runs the Protocol Pack Wave 8 FEC, lock-free ring, and transactional memory suite.
func ProbeRaptorDisruptorAndSTMSuite(ctx context.Context) (*RaptorDisruptorSTMReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. Fountain v0.2.0: Systematic Raptor GF(256) under 40% source packet erasure.
	payload := bytes.Repeat([]byte("RAWGO-RAPTOR-GF256-QUIC-DATAGRAM-FRAME|"), 36) // 1404 bytes -> K=22 symbols of 64B
	raptorCfg := fountain.RaptorConfig{
		SymbolSize: 64,
		Seed:       20261116,
	}
	codec, err := fountain.NewSystematicRaptorCodec(payload, raptorCfg)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewSystematicRaptorCodec: %w", err)
	}
	if !codec.VerifyPreCodeConstraints() {
		return nil, errors.New("protocol/wave8: Raptor pre-code matrix constraints A*C == [0; D] failed")
	}

	allPkts := codec.EncodeSourceAndRepair(codec.K)
	var surviving []fountain.RaptorPacket
	droppedSource := 0
	for i, pkt := range allPkts {
		// Drop every 2nd systematic source packet (~50% loss) and rely on repair symbols + inactivation!
		if i < codec.K && i%2 == 1 {
			droppedSource++
			continue
		}
		surviving = append(surviving, pkt)
	}
	recovered, decStats, err := fountain.DecodeFromPacketsWithStats(surviving, codec.Config)
	if err != nil || !bytes.Equal(recovered, payload) {
		return nil, fmt.Errorf("protocol/wave8: Raptor decode failed after %d erasures: err=%v", droppedSource, err)
	}

	// 2. Disruptor v0.2.0: DiamondPipeline (Journal || Replication -> BusinessLogic) + PublishBatch + WorkPool.
	var orderingViolations atomic.Int64
	var businessSum atomic.Int64
	dp, err := disruptor.NewDiamondPipeline[*diamondPacketEvent](
		64,
		disruptor.ProducerSingle,
		disruptor.YieldingWaitStrategy{SpinTries: 64},
		func(ev **diamondPacketEvent, _ int64, _ bool) {
			(*ev).Journaled.Store(true)
		},
		func(ev **diamondPacketEvent, _ int64, _ bool) {
			(*ev).Replicated.Store(true)
		},
		func(ev **diamondPacketEvent, _ int64, _ bool) {
			item := *ev
			if !item.Journaled.Load() || !item.Replicated.Load() {
				orderingViolations.Add(1)
			}
			businessSum.Add(item.AmountMinor)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewDiamondPipeline: %w", err)
	}
	dp.Start()

	const batchLen = 32
	batch := make([]*diamondPacketEvent, batchLen)
	var wantSum int64
	for i := 0; i < batchLen; i++ {
		amt := int64((i + 1) * 100)
		wantSum += amt
		batch[i] = &diamondPacketEvent{SeqID: int64(i), AmountMinor: amt}
	}
	_, hi := disruptor.PublishBatch(dp.Ring(), batch)
	dp.WaitUntilProcessed(hi)
	dp.Shutdown()

	diamondOK := orderingViolations.Load() == 0 &&
		businessSum.Load() == wantSum &&
		dp.BusinessCursor() == hi
	if !diamondOK {
		return nil, fmt.Errorf("protocol/wave8: DiamondPipeline invariant failed: violations=%d sum=%d/%d",
			orderingViolations.Load(), businessSum.Load(), wantSum)
	}

	wpRing, err := disruptor.NewRingBuffer[int64](64, disruptor.ProducerMulti, disruptor.YieldingWaitStrategy{SpinTries: 64})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewRingBuffer(WorkPool): %w", err)
	}
	var wpSum atomic.Int64
	wp, err := disruptor.NewWorkPool[int64](wpRing, 3, func(ev *int64, _ int64) {
		wpSum.Add(*ev)
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewWorkPool: %w", err)
	}
	wp.Start()
	vals := make([]int64, 24)
	var wantWPSum int64
	for i := range vals {
		vals[i] = int64(i + 1)
		wantWPSum += vals[i]
	}
	disruptor.PublishBatch(wpRing, vals)
	wp.Shutdown()
	if wp.ProcessedCount() != 24 || wpSum.Load() != wantWPSum {
		return nil, fmt.Errorf("protocol/wave8: WorkPool mismatch: processed=%d sum=%d/%d",
			wp.ProcessedCount(), wpSum.Load(), wantWPSum)
	}

	// 3. STM v0.2.0: TL2 Opacity + AlwaysInvariant + TChan + TMap + OrElse/Retry.
	vaultA := stm.NewTVar[int64](5000)
	vaultB := stm.NewTVar[int64](5000)
	if err := stm.AlwaysInvariant(func(tx *stm.Tx) error {
		a := vaultA.Read(tx)
		b := vaultB.Read(tx)
		if a < 0 || b < 0 || a+b != 10000 {
			return errors.New("conservation or non-negativity violated")
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave8: AlwaysInvariant registration failed: %w", err)
	}

	// Attempting an unbalanced debit must fail with ErrInvariantViolated and roll back cleanly!
	_, badErr := stm.Atomically(func(tx *stm.Tx) error {
		vaultA.Write(tx, 4000)
		return nil
	})
	if !errors.Is(badErr, stm.ErrInvariantViolated) {
		return nil, fmt.Errorf("protocol/wave8: expected ErrInvariantViolated on unbalanced write, got %v", badErr)
	}

	highPrioCh := stm.NewTChan[string](4)
	lowPrioCh := stm.NewTChan[string](4)
	ledgerMap := stm.NewTMap[string, int64]()

	if _, err := stm.Atomically(func(tx *stm.Tx) error {
		vaultA.Write(tx, 3500)
		vaultB.Write(tx, 6500)
		ledgerMap.Put(tx, "ACCT-A", 3500)
		ledgerMap.Put(tx, "ACCT-B", 6500)
		return lowPrioCh.Send(tx, "SETTLED:1500")
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave8: balanced STM commit failed: %w", err)
	}

	var selectedMsg string
	var mapTotal int64
	if _, err := stm.Atomically(func(tx *stm.Tx) error {
		if err := stm.OrElse(
			tx,
			func(inner *stm.Tx) error {
				// highPrioCh is empty -> Recv calls Retry(inner), falling through cleanly to lowPrioCh!
				msg, rErr := highPrioCh.Recv(inner)
				if rErr != nil {
					return rErr
				}
				selectedMsg = msg
				return nil
			},
			func(inner *stm.Tx) error {
				msg, rErr := lowPrioCh.Recv(inner)
				if rErr != nil {
					return rErr
				}
				selectedMsg = msg
				return nil
			},
		); err != nil {
			return err
		}
		va, okA := ledgerMap.Get(tx, "ACCT-A")
		vb, okB := ledgerMap.Get(tx, "ACCT-B")
		if !okA || !okB {
			return stm.Retry(tx)
		}
		mapTotal = va + vb
		return nil
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave8: STM OrElse TChan/TMap read failed: %w", err)
	}
	stmOK := selectedMsg == "SETTLED:1500" && mapTotal == 10000
	if !stmOK {
		return nil, fmt.Errorf("protocol/wave8: unexpected STM result msg=%q total=%d", selectedMsg, mapTotal)
	}

	return &RaptorDisruptorSTMReport{
		FountainVersion:                 fountain.Version,
		DisruptorVersion:                disruptor.Version,
		STMVersion:                      stm.Version,
		RaptorSourceSymbolsK:            codec.K,
		RaptorPacketsDropped:            droppedSource,
		RaptorDecodeStats:               decStats,
		RaptorRecoveredExact:            true,
		DiamondBatchEventsPublished:     batchLen,
		DiamondStageOrderingVerified:    diamondOK,
		WorkPoolEventsProcessed:         wp.ProcessedCount(),
		STMAlwaysInvariantEnforced:      true,
		STMTChanSelectAndTMapConsistent: stmOK,
		AllCertified:                    true,
	}, nil
}
