package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestW3CTraceparentAndTracestatePropagation(t *testing.T) {
	traceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	spanID := "00f067aa0ba902b7"
	rawTP := "00-" + traceID + "-" + spanID + "-01"

	sc, err := ParseTraceparent(rawTP)
	if err != nil {
		t.Fatalf("ParseTraceparent failed: %v", err)
	}
	if !sc.IsValid() || !sc.IsSampled() || !sc.Remote {
		t.Fatalf("unexpected SpanContext flags: %+v", sc)
	}
	if sc.TraceID != traceID || sc.SpanID != spanID {
		t.Fatalf("trace/span mismatch: %+v", sc)
	}
	if got := FormatTraceparent(sc); got != rawTP {
		t.Fatalf("FormatTraceparent = %q, want %q", got, rawTP)
	}

	// Reject malformed headers
	for _, invalid := range []string{
		"",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-UPPERCASE3577b34da6a3ce929d0e0e4-00f067aa0ba902b7-01",
	} {
		if _, err := ParseTraceparent(invalid); err == nil {
			t.Fatalf("expected ParseTraceparent(%q) to fail", invalid)
		}
	}

	// Test HTTP & MapCarrier injection and extraction
	ctx := ContextWithSpanContext(context.Background(), SpanContext{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: FlagSampled,
		TraceState: "rawgo_node=node-a,vendor=ok",
		NodeID:     "node-a",
	})

	hdr := make(http.Header)
	if !Inject(ctx, HTTPCarrier(hdr)) {
		t.Fatalf("Inject into HTTPCarrier returned false")
	}
	if hdr.Get("traceparent") != rawTP {
		t.Fatalf("hdr traceparent = %q, want %q", hdr.Get("traceparent"), rawTP)
	}

	meta := make(map[string]string)
	if !Inject(ctx, MapCarrier(meta)) {
		t.Fatalf("Inject into MapCarrier returned false")
	}
	_, extracted := Extract(context.Background(), MapCarrier(meta))
	if extracted.TraceID != traceID || extracted.SpanID != spanID || extracted.NodeID != "node-a" {
		t.Fatalf("Extract from MapCarrier mismatch: %+v", extracted)
	}
}

func TestMultiNodeTraceWaterfallFlamegraphAndOTLPExport(t *testing.T) {
	tracerA := NewTracer(DefaultTracerConfig("api-gateway", "node-a"))
	tracerB := NewTracer(DefaultTracerConfig("worker-service", "node-b"))

	// Wire real-time span replication from node-b -> node-a
	_, unsub := tracerB.SubscribeLocal(func(sp SpanData) {
		tracerA.IngestRemoteSpan(sp)
	})
	defer unsub()

	t0 := time.Now().UTC().Add(-50 * time.Millisecond)

	// 1. Root HTTP span on node-a
	ctx, rootSpan := tracerA.Start(context.Background(), "HTTP POST /api/orders",
		WithSpanKind(SpanKindServer),
		WithTransport("http"),
		WithStartTime(t0),
		WithAttributes(map[string]any{
			"http.method":       "POST",
			"http.path":         "/api/orders",
			"auth.bearer_token": "super-secret-jwt",
		}),
	)

	// 2. Eloquent DB query child span on node-a
	_, dbSpan := tracerA.Start(ctx, "Eloquent.Create orders",
		WithSpanKind(SpanKindClient),
		WithTransport("db"),
		WithStartTime(t0.Add(2*time.Millisecond)),
		WithAttributes(map[string]any{"db.table": "orders"}),
	)
	dbSpan.EndWithTime(t0.Add(10 * time.Millisecond))

	// 3. Outbound TCP Envelope v1 RPC from node-a -> node-b
	rpcCtx, tcpClientSpan := tracerA.Start(ctx, "TCP.Call CLUSTER.RAG.SEARCH",
		WithSpanKind(SpanKindClient),
		WithTransport("tcp"),
		WithStartTime(t0.Add(12*time.Millisecond)),
	)
	envelopeMeta := make(map[string]string)
	Inject(rpcCtx, MapCarrier(envelopeMeta))

	// 4. Server-side TCP handler on node-b extracts Envelope v1 metadata
	remoteCtx, _ := Extract(context.Background(), MapCarrier(envelopeMeta))
	remoteCtx, tcpServerSpan := tracerB.Start(remoteCtx, "TCP CLUSTER.RAG.SEARCH",
		WithSpanKind(SpanKindServer),
		WithTransport("tcp"),
		WithStartTime(t0.Add(14*time.Millisecond)),
	)
	_, ragDBSpan := tracerB.Start(remoteCtx, "Eloquent.Get knowledge_chunks",
		WithSpanKind(SpanKindClient),
		WithTransport("db"),
		WithStartTime(t0.Add(16*time.Millisecond)),
	)
	ragDBSpan.EndWithTime(t0.Add(28 * time.Millisecond))
	tcpServerSpan.EndWithTime(t0.Add(32 * time.Millisecond))
	tcpClientSpan.EndWithTime(t0.Add(34 * time.Millisecond))

	// 5. Queue job Enqueue on node-a + stolen execution on node-b
	enqCtx, enqSpan := tracerA.Start(ctx, "Queue.Enqueue order.fulfill",
		WithSpanKind(SpanKindProducer),
		WithTransport("queue"),
		WithStartTime(t0.Add(35*time.Millisecond)),
	)
	jobMeta := make(map[string]string)
	Inject(enqCtx, MapCarrier(jobMeta))
	enqSpan.EndWithTime(t0.Add(37 * time.Millisecond))

	workerCtx, _ := Extract(context.Background(), MapCarrier(jobMeta))
	_, procSpan := tracerB.Start(workerCtx, "Queue.Process order.fulfill",
		WithSpanKind(SpanKindConsumer),
		WithTransport("queue"),
		WithStartTime(t0.Add(38*time.Millisecond)),
	)
	procSpan.RecordError(errors.New("warehouse gateway timeout"))
	procSpan.EndWithTime(t0.Add(48 * time.Millisecond))

	rootSpan.EndWithTime(t0.Add(50 * time.Millisecond))

	traceID := rootSpan.SpanContext().TraceID

	// Verify secret redaction
	rootSnap := rootSpan.Snapshot()
	if got := rootSnap.Attributes["auth.bearer_token"]; got != "[REDACTED]" {
		t.Fatalf("expected secret attribute to be [REDACTED], got %v", got)
	}

	// Build multi-node waterfall
	wf, ok := tracerA.BuildWaterfall(traceID)
	if !ok || wf == nil {
		t.Fatalf("expected BuildWaterfall to succeed")
	}
	if wf.SpanCount != 7 {
		t.Fatalf("expected 7 spans in waterfall, got %d", wf.SpanCount)
	}
	if len(wf.Nodes) != 2 || wf.Nodes[0] != "node-a" || wf.Nodes[1] != "node-b" {
		t.Fatalf("expected nodes [node-a, node-b], got %v", wf.Nodes)
	}
	if wf.CrossNodeHops < 2 {
		t.Fatalf("expected at least 2 cross-node hops (TCP RPC + Queue Job), got %d", wf.CrossNodeHops)
	}
	if wf.ErrorCount != 1 {
		t.Fatalf("expected 1 error span in waterfall, got %d", wf.ErrorCount)
	}
	if len(wf.CriticalPathSpanIDs) == 0 {
		t.Fatalf("expected non-empty critical path")
	}

	// Build cluster flamegraph
	fg := tracerA.BuildFlamegraph(FlamegraphOptions{
		TraceID:           traceID,
		IncludeNodePrefix: true,
	})
	if fg.SpanCount != 7 || fg.TraceCount != 1 {
		t.Fatalf("unexpected flamegraph counts: spans=%d traces=%d", fg.SpanCount, fg.TraceCount)
	}
	if len(fg.FoldedStacks) == 0 {
		t.Fatalf("expected non-empty folded stacks")
	}
	svg := RenderFlamegraphSVG(fg, 1100)
	if !strings.Contains(svg, "<svg") || !strings.Contains(svg, "CLUSTER.RAG.SEARCH") || !strings.Contains(svg, "order.fulfill") {
		t.Fatalf("expected SVG flamegraph to contain span frames, got len=%d", len(svg))
	}

	// Verify OTLP/JSON export
	otlpBytes, err := tracerA.ExportOTLPJSON(traceID)
	if err != nil {
		t.Fatalf("ExportOTLPJSON failed: %v", err)
	}
	var otlpDoc map[string]any
	if err := json.Unmarshal(otlpBytes, &otlpDoc); err != nil {
		t.Fatalf("invalid OTLP JSON: %v", err)
	}
	resSpans, _ := otlpDoc["resourceSpans"].([]any)
	if len(resSpans) != 2 {
		t.Fatalf("expected 2 resourceSpans groups (node-a and node-b), got %d", len(resSpans))
	}

	// Verify HTTP Inspector handler (HTML + JSON)
	reqHTML := httptest.NewRequest(http.MethodGet, "/_telemetry?trace_id="+traceID, nil)
	recHTML := httptest.NewRecorder()
	tracerA.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Distributed Trace Waterfall") {
		t.Fatalf("unexpected HTML inspector response: status=%d", recHTML.Code)
	}

	reqJSON := httptest.NewRequest(http.MethodGet, "/_telemetry?format=json&trace_id="+traceID, nil)
	recJSON := httptest.NewRecorder()
	tracerA.ServeHTTP(recJSON, reqJSON)
	if recJSON.Code != http.StatusOK || !strings.Contains(recJSON.Body.String(), traceID) {
		t.Fatalf("unexpected JSON inspector response: status=%d", recJSON.Code)
	}

	// Verify SpanMetrics RED aggregation
	redSnap := tracerA.SpanMetrics()
	if redSnap.TotalSpans != 7 || redSnap.TotalErrors != 1 {
		t.Fatalf("unexpected SpanMetrics RED snapshot: %+v", redSnap)
	}
	if len(redSnap.ByTransport) == 0 || len(redSnap.ByOperation) == 0 {
		t.Fatalf("expected non-empty RED transport and operation breakdowns: %+v", redSnap)
	}
}

func TestOTLPBinaryProtobufWireProtocolContinuousProfilerDiffFlamegraphAndRuntimeProbes(t *testing.T) {
	ctx := context.Background()
	tr1 := NewTracer(TracerConfig{ServiceName: "orders-svc", NodeID: "node-1"})
	tr2 := NewTracer(TracerConfig{ServiceName: "orders-svc", NodeID: "node-2"})

	ctxRoot, rootSpan := tr1.Start(ctx, "POST /api/orders", WithSpanKind(SpanKindServer), WithTransport("http"))
	rootSpan.SetAttribute("http.status_code", 500)
	rootSpan.RecordError(http.ErrHandlerTimeout)
	_, dbSpan := tr1.Start(ctxRoot, "SELECT * FROM orders", WithSpanKind(SpanKindClient), WithTransport("db"))
	dbSpan.SetAttribute("db.table", "orders")
	dbSpan.End()
	rootSpan.End()

	traceID := rootSpan.SpanContext().TraceID
	spanID := rootSpan.SpanContext().SpanID
	pbBytes, err := tr1.ExportOTLPProtobuf(traceID)
	if err != nil || len(pbBytes) == 0 {
		t.Fatalf("ExportOTLPProtobuf failed: len=%d err=%v", len(pbBytes), err)
	}

	// Ingest binary Protobuf OTLP spans into tr2
	count, err := tr2.IngestOTLPTraces(pbBytes, "application/x-protobuf")
	if err != nil || count != 2 {
		t.Fatalf("IngestOTLPTraces protobuf failed: count=%d err=%v", count, err)
	}
	ingested := tr2.TraceSpans(traceID)
	if len(ingested) != 2 {
		t.Fatalf("expected 2 spans in tr2 after OTLP protobuf ingestion, got %d", len(ingested))
	}

	// Verify OTLP Metrics & Logs binary Protobuf round-trip
	metricsPB, err := MarshalOTLPMetricsProtobuf([]OTLPMetricPoint{
		{
			Name:        "http.server.duration_ms",
			Unit:        "ms",
			Kind:        "histogram",
			Value:       142.5,
			Count:       12,
			ServiceName: "orders-svc",
			NodeID:      "node-1",
			TraceID:     traceID,
			Attributes:  map[string]any{"route": "/api/orders"},
		},
	})
	if err != nil {
		t.Fatalf("MarshalOTLPMetricsProtobuf: %v", err)
	}
	decodedMetrics, err := UnmarshalOTLPMetricsProtobuf(metricsPB)
	if err != nil || len(decodedMetrics) != 1 || decodedMetrics[0].Value != 142.5 || decodedMetrics[0].TraceID != traceID {
		t.Fatalf("UnmarshalOTLPMetricsProtobuf: got %+v err=%v", decodedMetrics, err)
	}

	logsPB, err := MarshalOTLPLogsProtobuf([]OTLPLogRecord{
		{
			SeverityNumber: 17,
			SeverityText:   "ERROR",
			Body:           "database lock timeout on table orders",
			TraceID:        traceID,
			SpanID:         spanID,
			ServiceName:    "orders-svc",
			NodeID:         "node-1",
			Attributes:     map[string]any{"db.table": "orders"},
		},
	})
	if err != nil {
		t.Fatalf("MarshalOTLPLogsProtobuf: %v", err)
	}
	decodedLogs, err := UnmarshalOTLPLogsProtobuf(logsPB)
	if err != nil || len(decodedLogs) != 1 || decodedLogs[0].TraceID != traceID {
		t.Fatalf("UnmarshalOTLPLogsProtobuf: got %+v err=%v", decodedLogs, err)
	}

	// Verify ContinuousProfiler & Differential Flamegraph SVG
	prof := NewContinuousProfiler(32)
	baseSnap := prof.CaptureSnapshot(ProfileCPU, map[string]int64{
		"main;OrderController.Create;store.Select": 100,
		"main;OrderController.Create;json.Marshal": 30,
	})
	currSnap := prof.CaptureSnapshot(ProfileCPU, map[string]int64{
		"main;OrderController.Create;store.Select": 480, // +380 regression
		"main;OrderController.Create;json.Marshal": 15,  // -15 improvement
	})
	diff, err := prof.DiffSnapshots(baseSnap.ID, currSnap.ID)
	if err != nil {
		t.Fatalf("DiffSnapshots: %v", err)
	}
	if len(diff.RegressedStacks) == 0 || diff.RegressedStacks[0].Delta < 380 {
		t.Fatalf("expected top regressed stack delta >= 380, got %+v", diff.RegressedStacks)
	}
	diffSVG := RenderDiffFlamegraphSVG(diff, 1000)
	if !strings.Contains(diffSVG, "Differential Flamegraph") || !strings.Contains(diffSVG, "#dc2626") {
		t.Fatalf("expected Differential Flamegraph SVG with regression color #dc2626, got len=%d", len(diffSVG))
	}

	// Verify eBPF-style RuntimeProbeTracer
	probes := NewRuntimeProbeTracer(128)
	ev, ok := probes.Emit(ProbeEvent{
		Point:     ProbeLockContention,
		Symbol:    "store.(*DB).WithTx",
		TraceID:   traceID,
		SpanID:    spanID,
		LatencyMs: 85.4,
		Error:     "lock contention threshold exceeded",
	})
	if !ok || ev.ID == "" {
		t.Fatalf("expected ProbeEvent to be captured")
	}
	byTrace := probes.EventsByTraceID(traceID)
	if len(byTrace) != 1 || byTrace[0].Symbol != "store.(*DB).WithTx" {
		t.Fatalf("EventsByTraceID: got %+v", byTrace)
	}
}

