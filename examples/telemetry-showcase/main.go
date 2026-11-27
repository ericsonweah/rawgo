package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

func runDemo() (*telemetry.TraceWaterfall, *telemetry.FlamegraphReport, []byte, error) {
	tracerGateway := telemetry.NewTracer(telemetry.DefaultTracerConfig("gateway-api", "node-a"))
	tracerWorker := telemetry.NewTracer(telemetry.DefaultTracerConfig("search-worker", "node-b"))

	_, unsub := tracerWorker.SubscribeLocal(func(sp telemetry.SpanData) {
		tracerGateway.IngestRemoteSpan(sp)
	})
	defer unsub()

	t0 := time.Now().UTC().Add(-20 * time.Millisecond)

	ctx, root := tracerGateway.Start(context.Background(), "HTTP GET /api/rag/query",
		telemetry.WithSpanKind(telemetry.SpanKindServer),
		telemetry.WithTransport("http"),
		telemetry.WithStartTime(t0),
	)

	rpcCtx, clientSpan := tracerGateway.Start(ctx, "TCP.Call CLUSTER.RAG.SEARCH",
		telemetry.WithSpanKind(telemetry.SpanKindClient),
		telemetry.WithTransport("tcp"),
		telemetry.WithStartTime(t0.Add(2*time.Millisecond)),
	)
	meta := make(map[string]string)
	telemetry.Inject(rpcCtx, telemetry.MapCarrier(meta))

	remoteCtx, _ := telemetry.Extract(context.Background(), telemetry.MapCarrier(meta))
	_, workerSpan := tracerWorker.Start(remoteCtx, "TCP CLUSTER.RAG.SEARCH",
		telemetry.WithSpanKind(telemetry.SpanKindServer),
		telemetry.WithTransport("tcp"),
		telemetry.WithStartTime(t0.Add(4*time.Millisecond)),
	)
	workerSpan.EndWithTime(t0.Add(14 * time.Millisecond))
	clientSpan.EndWithTime(t0.Add(16 * time.Millisecond))
	root.EndWithTime(t0.Add(20 * time.Millisecond))

	traceID := root.SpanContext().TraceID
	wf, ok := tracerGateway.BuildWaterfall(traceID)
	if !ok {
		return nil, nil, nil, fmt.Errorf("waterfall not found for trace %s", traceID)
	}
	fg := tracerGateway.BuildFlamegraph(telemetry.FlamegraphOptions{
		TraceID:           traceID,
		IncludeNodePrefix: true,
	})
	otlp, err := tracerGateway.ExportOTLPJSON(traceID)
	return wf, fg, otlp, err
}

func main() {
	wf, fg, otlp, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Trace %s: %d spans across %v (flamegraph stacks=%d, otlp=%d bytes)\n",
		wf.TraceID, wf.SpanCount, wf.Nodes, len(fg.FoldedStacks), len(otlp))
}
