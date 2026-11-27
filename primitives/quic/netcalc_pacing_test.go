package quic

import "testing"

func TestComputeQUICPacingAndDelayBoundInQUIC(t *testing.T) {
	bound, err := ComputeQUICPacingAndDelayBound(QUICNetworkCalculusSpec{
		BurstBytes:        65536,
		PacingBytesPerSec: 1_000_000,
		HopRatesBytesSec:  []float64{10_000_000, 5_000_000, 10_000_000},
		HopLatenciesSec:   []float64{0.002, 0.003, 0.002},
	})
	if err != nil {
		t.Fatalf("ComputeQUICPacingAndDelayBound failed: %v", err)
	}
	if bound.BottleneckRateBytesSec != 5_000_000 || bound.PBOOMaxDelaySec >= bound.HopByHopDelaySec {
		t.Fatalf("expected PBOO delay < HopByHop delay, got %+v", bound)
	}
}
