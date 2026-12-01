package telemetry

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"
)

func TestTailSamplingPriorityEvictionAndCLI(t *testing.T) {
	tr := NewTracer(TracerConfig{
		ServiceName: "svc",
		NodeID:      "n1",
		MaxSpans:    16,
		TailSampling: TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     1.0,
			AlwaysSampleErrors: true,
			SlowThreshold:      50 * time.Millisecond,
		},
	})

	ctx := context.Background()
	_, errSpan := tr.Start(ctx, "critical.failure")
	errSpan.SetStatus(StatusError, "db down")
	errSpan.End()
	errTraceID := errSpan.SpanContext().TraceID

	// Flood 40 healthy spans (> 2x MaxSpans=16) and verify errSpan survives ring eviction!
	for i := 0; i < 40; i++ {
		_, okSpan := tr.Start(ctx, fmt.Sprintf("ok.%d", i))
		okSpan.SetStatus(StatusOK, "")
		okSpan.End()
	}

	retained := tr.TraceSpans(errTraceID)
	if len(retained) != 1 || retained[0].Status != StatusError {
		t.Fatalf("expected StatusError trace to survive healthy span flood, got %+v", retained)
	}

	var stdout, stderr bytes.Buffer
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("telemetry RunCLI failed code=%d stderr=%s", code, stderr.String())
	}
}

func FuzzUnmarshalOTLPTracesProtobuf(f *testing.F) {
	tr := NewTracer(DefaultTracerConfig("fuzz-svc", "n1"))
	_, sp := tr.Start(context.Background(), "op")
	sp.SetAttribute("k", "v")
	sp.End()
	if pb, err := MarshalOTLPTracesProtobuf(tr.AllSpans()); err == nil {
		f.Add(pb)
	}
	f.Add([]byte{0x0a, 0x00})

	f.Fuzz(func(_ *testing.T, raw []byte) {
		_, _ = UnmarshalOTLPTracesProtobuf(raw)
		_, _ = ParseTraceparent(string(raw))
	})
}

func BenchmarkTracerStartEndWithTailSampling(b *testing.B) {
	tr := NewTracer(TracerConfig{
		ServiceName: "bench-svc",
		NodeID:      "n1",
		MaxSpans:    4096,
		TailSampling: TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     0.05,
			AlwaysSampleErrors: true,
			SlowThreshold:      50 * time.Millisecond,
		},
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, sp := tr.Start(ctx, "http.request")
		sp.End()
	}
}
