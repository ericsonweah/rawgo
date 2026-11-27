package netcalc

import (
	"math"
	"testing"
)

func TestMinPlusConvolutionPayBurstsOnlyOnceLeftoverAndWFQ(t *testing.T) {
	// 1. Pay-Bursts-Only-Once (PBOO) vs. Hop-by-Hop delay bound across 4 tandem 10 MB/s switches
	arrival := ArrivalCurve{
		BurstSigma: 100_000,   // 100 KB burst
		RateRho:    2_000_000, // 2 MB/s sustainable rate
	}
	hops := []ServiceCurve{
		{RateR: 10_000_000, LatencyT: 0.002},
		{RateR: 10_000_000, LatencyT: 0.002},
		{RateR: 10_000_000, LatencyT: 0.002},
		{RateR: 10_000_000, LatencyT: 0.002},
	}
	cmp, err := ComparePayBurstsOnlyOnce(arrival, hops)
	if err != nil {
		t.Fatalf("ComparePayBurstsOnlyOnce failed: %v", err)
	}
	// PBOO end-to-end service curve has R = 10 MB/s, T = 0.008s => D_pboo = 0.008 + 100000/10000000 = 0.018s (18 ms).
	// Hop-by-hop pays the burst at every hop (> 48 ms).
	if math.Abs(cmp.PBOOEndToEndDelay-0.018) > 1e-6 {
		t.Fatalf("expected PBOO delay 0.018s, got %.6fs", cmp.PBOOEndToEndDelay)
	}
	if cmp.HopByHopDelaySec <= cmp.PBOOEndToEndDelay*2.0 || cmp.DelayReductionPct < 55.0 {
		t.Fatalf("expected PBOO delay strictly < 0.5 * hop-by-hop, got PBOO=%.4fs HopByHop=%.4fs (%.1f%% reduction)",
			cmp.PBOOEndToEndDelay, cmp.HopByHopDelaySec, cmp.DelayReductionPct)
	}

	// 2. Blind-multiplexing leftover service curve
	agg := ServiceCurve{RateR: 1000.0, LatencyT: 0.005}
	cross := ArrivalCurve{BurstSigma: 200.0, RateRho: 400.0}
	leftover, err := LeftoverServiceCurve(agg, cross)
	if err != nil {
		t.Fatalf("LeftoverServiceCurve failed: %v", err)
	}
	if math.Abs(leftover.RateR-600.0) > 1e-9 || math.Abs(leftover.LatencyT-(0.005+200.0/600.0)) > 1e-9 {
		t.Fatalf("unexpected leftover service curve: %+v", leftover)
	}

	// 3. Weighted Fair Queueing (WFQ) flow isolation:
	// Bulk flow ("bulk", weight 1) floods 4 packets of 1000B at t=0;
	// High-priority interactive flow ("voip", weight 4) sends 1 packet of 400B at t=0.
	// VoIP virtual finish = 400/4 = 100 < Bulk pkt 1 virtual finish = 1000/1 = 1000.
	sched := NewWFQScheduler()
	sched.RegisterFlow("bulk", 1.0)
	sched.RegisterFlow("voip", 4.0)
	sched.Enqueue("bulk-1", "bulk", 1000, 0.0)
	sched.Enqueue("bulk-2", "bulk", 1000, 0.0)
	sched.Enqueue("bulk-3", "bulk", 1000, 0.0)
	sched.Enqueue("voip-1", "voip", 400, 0.0)
	sched.Enqueue("voip-2", "voip", 400, 0.0)

	first, ok := sched.Dequeue()
	if !ok || first.PacketID != "voip-1" {
		t.Fatalf("expected WFQ to schedule voip-1 (F=100) ahead of bulk-1 (F=1000), got %+v", first)
	}
	second, ok := sched.Dequeue()
	if !ok || second.PacketID != "voip-2" {
		t.Fatalf("expected WFQ to schedule voip-2 (F=200) second, got %+v", second)
	}
}
