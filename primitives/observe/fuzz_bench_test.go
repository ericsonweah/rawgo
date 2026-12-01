package observe

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"
)

func TestLockFreeHistogramCPUProfileAndCLI(t *testing.T) {
	reg := NewBoundedMetricsRegistry(MetricsOptions{MaxSeries: 32})
	h := reg.Histogram("rpc_ms")

	allocs := testing.AllocsPerRun(200, func() {
		h.Observe(4.2)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op in lock-free Histogram.Observe, got %v", allocs)
	}

	// Burn CPU briefly during CPU profile window so pprof records real CPU samples!
	done := make(chan struct{})
	go func() {
		x := 1.0001
		for {
			select {
			case <-done:
				return
			default:
				for i := 0; i < 10000; i++ {
					x = math.Sin(x) + 1.0001
				}
			}
		}
	}()
	snap := CaptureLiveRuntimeProfile("cpu", 35*time.Millisecond, 6)
	close(done)
	if snap.TotalSamples <= 0 || len(snap.Frames) == 0 {
		t.Fatalf("expected folded CPU profile frames, got %+v", snap)
	}

	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("observe RunCLI failed code=%d stderr=%s", code, stderr.String())
	}
}

func FuzzParseTraceparentObserve(f *testing.F) {
	f.Add("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	f.Add("00-00000000000000000000000000000000-00f067aa0ba902b7-01")
	f.Add("malformed")
	f.Fuzz(func(_ *testing.T, raw string) {
		_, _ = ParseTraceparent(raw)
	})
}

func BenchmarkObserveHistogramLockFreeParallel(b *testing.B) {
	reg := NewBoundedMetricsRegistry(MetricsOptions{MaxSeries: 16})
	h := reg.Histogram("req_latency_ms")
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		v := 1.5
		for pb.Next() {
			h.Observe(v)
			v += 0.01
			if v > 100 {
				v = 1.5
			}
		}
	})
}
