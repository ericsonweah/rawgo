# `github.com/ericsonweah/rawgo/primitives/telemetry`

Zero-dependency, OpenTelemetry-compatible distributed tracing, W3C Trace Context (`traceparent` / `tracestate`) & Envelope v1 propagation, OTLP/JSON export, multi-node trace waterfalls, and cluster flamegraphs for Go applications.

## Features

- **W3C Trace Context + Carrier Propagation**:
  - `ParseTraceparent`, `FormatTraceparent`, `ParseTracestate`, `FormatTracestate`, `UpsertTracestate`.
  - `Inject(ctx, carrier)` and `Extract(ctx, carrier)` with `HTTPCarrier` (`http.Header`) and `MapCarrier` (`map[string]string` for TCP/UDP/WebSocket Envelope v1 metadata and background job metadata).
- **OpenTelemetry-Compatible `Tracer` & `Span`**:
  - `SpanKind` (`SERVER`, `CLIENT`, `PRODUCER`, `CONSUMER`, `INTERNAL`), `StatusCode` (`UNSET`, `OK`, `ERROR`), structured attributes with automatic secret redaction, timestamped `SpanEvent` annotations, causal `SpanLink` references, real-time subscriber hooks (`Subscribe`, `SubscribeLocal`), deduplicated remote span ingestion (`IngestRemoteSpan`), and OTLP/JSON `v1/traces` export (`ExportOTLPJSON`).
- **Multi-Node Trace Waterfall & Cluster Flamegraph Engine**:
  - `BuildWaterfall` / `BuildWaterfallFromSpans`: reconstructs hierarchical multi-node traces, highlights the critical path, detects cross-node hops, and calculates per-node and per-transport latency breakdowns.
  - `BuildFlamegraph` / `BuildFlamegraphFromSpans`: folds distributed call stacks across traces and cluster nodes into a flamegraph tree, Brendan Gregg `.folded` stack lines, interactive SVG (`RenderFlamegraphSVG`), and a zero-dependency live HTML5 inspector (`ServeHTTP`).
