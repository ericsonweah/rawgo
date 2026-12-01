package mvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

var defaultMVCTracer atomic.Pointer[telemetry.Tracer]
var installUnifiedClientHookOnce sync.Once

func isASCIISpaceMVC(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	default:
		return false
	}
}

func trimSpaceFastMVC(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	b0 := s[0]
	bn := s[n-1]
	if b0 > ' ' && b0 < 0x80 && bn > ' ' && bn < 0x80 {
		return s
	}
	start := 0
	for start < n && isASCIISpaceMVC(s[start]) {
		start++
	}
	end := n
	for end > start && isASCIISpaceMVC(s[end-1]) {
		end--
	}
	if start < end && (s[start] >= 0x80 || s[end-1] >= 0x80) {
		return strings.TrimSpace(s[start:end])
	}
	return s[start:end]
}

func isInternalUntracedRoute(route string) bool {
	s := trimSpaceFastMVC(route)
	return hasPrefixFoldASCII(s, "cluster.telemetry") ||
		hasPrefixFoldASCII(s, "telemetry.") ||
		hasPrefixFoldASCII(s, "cluster.gossip.ping") ||
		hasPrefixFoldASCII(s, "cluster.consensus.heartbeat") ||
		hasPrefixFoldASCII(s, "cluster.wal.")
}

func isInternalUntracedHTTPPath(path string) bool {
	s := trimSpaceFastMVC(path)
	if len(s) < 2 || s[0] != '/' {
		return false
	}
	c1 := s[1]
	if c1 != '_' && c1 != 'a' && c1 != 'h' && c1 != 'm' {
		return false
	}
	return s == "/_telemetry" ||
		s == "/api/telemetry" ||
		strings.HasPrefix(s, "/api/telemetry/") ||
		s == "/healthz" ||
		s == "/metrics"
}

func ensureUnifiedClientTraceHookInstalled() {
	installUnifiedClientHookOnce.Do(func() {
		rawunified.SetClientTraceHook(func(ctx context.Context, transport, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error)) {
			if isInternalUntracedRoute(route) {
				return ctx, meta, nil
			}
			if ctx == nil {
				ctx = context.Background()
			}
			if meta == nil {
				meta = make(map[string]string)
			} else {
				cp := make(map[string]string, len(meta)+4)
				for k, v := range meta {
					cp[k] = v
				}
				meta = cp
			}

			// If caller supplied traceparent in meta but not in ctx, extract into ctx first.
			if _, hasSC := telemetry.SpanContextFromContext(ctx); !hasSC {
				if metaTP := strings.TrimSpace(meta[telemetry.HeaderTraceparent]); metaTP != "" {
					ctx, _ = telemetry.Extract(ctx, telemetry.MapCarrier(meta))
				}
			}
			// Propagate active multi-tenant RLS context across outbound WS/TCP/UDP client calls.
			if tid := CurrentTenantID(ctx); tid != "" {
				if strings.TrimSpace(meta["x-tenant-id"]) == "" && strings.TrimSpace(meta["tenant_id"]) == "" {
					meta["x-tenant-id"] = tid
				}
			}

			tracer := telemetry.TracerFromContext(ctx)
			if tracer == nil {
				if _, hasSC := telemetry.SpanContextFromContext(ctx); hasSC {
					tracer = defaultMVCTracer.Load()
				}
			}
			if tracer == nil {
				// Even without a tracer, inject any SpanContext present in ctx into meta.
				telemetry.Inject(ctx, telemetry.MapCarrier(meta))
				return ctx, meta, nil
			}

			spanName := fmt.Sprintf("%s.Call %s", strings.ToUpper(transport), strings.TrimSpace(route))
			clientCtx, span := tracer.Start(ctx, spanName,
				telemetry.WithSpanKind(telemetry.SpanKindClient),
				telemetry.WithTransport(transport),
				telemetry.WithOperation(route),
				telemetry.WithAttributes(map[string]any{
					"rpc.transport": transport,
					"rpc.route":     route,
					"peer.address":  peerAddr,
				}),
			)
			telemetry.Inject(clientCtx, telemetry.MapCarrier(meta))
			if nid := tracer.NodeID(); nid != "" {
				meta["origin_node_id"] = nid
			}

			return clientCtx, meta, func(status int, err error) {
				span.SetAttribute("rpc.status_code", status)
				if err != nil {
					span.RecordError(err)
				} else if status >= 400 {
					span.SetStatus(telemetry.StatusError, fmt.Sprintf("status %d", status))
				} else {
					span.SetStatus(telemetry.StatusOK, "")
				}
				span.End()
			}
		})
	})
}

func (app *App) configureTelemetryIntegration() {
	ensureUnifiedClientTraceHookInstalled()

	serviceName := app.Config.String("APP_NAME", "rawgo-mvc")
	nodeID := app.Config.String("CLUSTER_NODE_ID", "node-1")
	if app.Cluster != nil && app.Cluster.NodeID() != "" {
		nodeID = app.Cluster.NodeID()
	}
	app.cachedNodeID = nodeID

	app.Telemetry = telemetry.NewTracer(telemetry.DefaultTracerConfig(serviceName, nodeID))
	defaultMVCTracer.Store(app.Telemetry)

	// Replicate completed local spans across the ClusterMesh in real time.
	app.Telemetry.SubscribeLocalReadOnly(func(sp telemetry.SpanData) {
		if app.Cluster != nil {
			app.Cluster.broadcastTelemetrySpanAsync(sp)
		}
	}, false)

	// Hook Queue.Enqueue to inject W3C traceparent into job.Metadata and record a PRODUCER span.
	if app.Queue != nil {
		app.Queue.SetEnqueueHook(func(ctx context.Context, job *queue.Job) {
			if job == nil || app.Telemetry == nil {
				return
			}
			// Only create a Queue.Enqueue span if ctx has an active trace or tracer, or start a trace for the job.
			enqCtx, span := app.Telemetry.Start(ctx, "Queue.Enqueue "+job.Type,
				telemetry.WithSpanKind(telemetry.SpanKindProducer),
				telemetry.WithTransport("queue"),
				telemetry.WithOperation(job.Type),
				telemetry.WithNodeID(app.NodeID()),
				telemetry.WithAttributes(map[string]any{
					"messaging.system":      "rawgo.queue",
					"messaging.destination": job.Queue,
					"job.type":              job.Type,
				}),
			)
			if job.Metadata == nil {
				job.Metadata = make(map[string]string)
			}
			telemetry.Inject(enqCtx, telemetry.MapCarrier(job.Metadata))
			job.Metadata["origin_node_id"] = app.NodeID()
			if job.CorrelationID == "" {
				job.CorrelationID = span.SpanContext().TraceID
			}
			span.End()
		})

		// Hook Queue worker execution middleware to extract job.Metadata["traceparent"]
		// (even when the job was stolen across nodes via CLUSTER.QUEUE.STEAL!) and record a CONSUMER span.
		app.Queue.Use(func(next queue.HandlerFunc) queue.HandlerFunc {
			return func(ctx context.Context, job queue.Job) error {
				if app.Telemetry == nil {
					return next(ctx, job)
				}
				workerCtx, _ := telemetry.Extract(ctx, telemetry.MapCarrier(job.Metadata))
				workerCtx = telemetry.ContextWithTracer(workerCtx, app.Telemetry)
				workerCtx, span := app.Telemetry.Start(workerCtx, "Queue.Process "+job.Type,
					telemetry.WithSpanKind(telemetry.SpanKindConsumer),
					telemetry.WithTransport("queue"),
					telemetry.WithOperation(job.Type),
					telemetry.WithNodeID(app.NodeID()),
					telemetry.WithAttributes(map[string]any{
						"messaging.system":      "rawgo.queue",
						"messaging.destination": job.Queue,
						"job.id":                job.ID,
						"job.type":              job.Type,
						"job.attempt":           job.Attempts,
						"job.origin_node_id":    job.Metadata["origin_node_id"],
					}),
				)
				err := next(workerCtx, job)
				if err != nil {
					span.RecordError(err)
				} else {
					span.SetStatus(telemetry.StatusOK, "")
				}
				span.End()
				return err
			}
		})
	}

	// Register HTTP Telemetry & Flamegraph Inspector endpoints on app.Router.
	if app.Router != nil {
		app.Router.Get("/_telemetry", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			traceID := strings.TrimSpace(q.Get("trace_id"))
			format := strings.ToLower(strings.TrimSpace(q.Get("format")))
			viewMode := strings.ToLower(strings.TrimSpace(q.Get("view")))

			if app.Cluster != nil {
				if traceID != "" {
					_ = app.Cluster.GatherTraceSpans(r.Context(), traceID)
				} else {
					_ = app.Cluster.GatherAllClusterSpans(r.Context())
				}
			}

			if format == "otlp" || viewMode == "otlp" {
				raw, err := app.Telemetry.ExportOTLPJSON(traceID)
				if err != nil {
					_ = rawunified.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return
			}
			if format == "svg" || viewMode == "svg" {
				fg := app.Telemetry.BuildFlamegraph(telemetry.FlamegraphOptions{
					TraceID:           traceID,
					NodeID:            q.Get("node_id"),
					Transport:         q.Get("transport"),
					IncludeNodePrefix: true,
				})
				w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(telemetry.RenderFlamegraphSVG(fg, 1100)))
				return
			}
			if format == "json" {
				var wf *telemetry.TraceWaterfall
				if traceID != "" {
					wf, _ = app.Telemetry.BuildWaterfall(traceID)
				}
				fg := app.Telemetry.BuildFlamegraph(telemetry.FlamegraphOptions{
					TraceID:           traceID,
					NodeID:            q.Get("node_id"),
					Transport:         q.Get("transport"),
					IncludeNodePrefix: true,
				})
				_ = rawunified.JSON(w, http.StatusOK, map[string]any{
					"node_id":    app.NodeID(),
					"stats":      app.Telemetry.Stats(),
					"traces":     app.Telemetry.RecentTraces(25),
					"waterfall":  wf,
					"flamegraph": fg,
				})
				return
			}

			htmlDoc := app.Telemetry.RenderInspectorHTML(traceID)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(htmlDoc))
		})

		app.Router.Get("/api/telemetry/traces", func(w http.ResponseWriter, r *http.Request) {
			if app.Cluster != nil {
				_ = app.Cluster.GatherAllClusterSpans(r.Context())
			}
			_ = rawunified.JSON(w, http.StatusOK, map[string]any{
				"node_id": app.NodeID(),
				"stats":   app.Telemetry.Stats(),
				"traces":  app.Telemetry.RecentTraces(50),
			})
		})

		app.Router.Get("/api/telemetry/traces/:traceID", func(w http.ResponseWriter, r *http.Request) {
			traceID := strings.TrimSpace(router.Param(r, "traceID"))
			var wf *telemetry.TraceWaterfall
			var ok bool
			if app.Cluster != nil {
				wf, ok = app.Cluster.GetDistributedTraceWaterfall(r.Context(), traceID)
			} else {
				wf, ok = app.Telemetry.BuildWaterfall(traceID)
			}
			if !ok || wf == nil {
				_ = rawunified.JSON(w, http.StatusNotFound, map[string]any{
					"error":    "trace not found",
					"trace_id": traceID,
				})
				return
			}
			fg := telemetry.BuildFlamegraphFromSpans(app.Telemetry.TraceSpans(traceID), telemetry.FlamegraphOptions{
				TraceID:           traceID,
				IncludeNodePrefix: true,
			})
			_ = rawunified.JSON(w, http.StatusOK, map[string]any{
				"node_id":    app.NodeID(),
				"trace_id":   traceID,
				"waterfall":  wf,
				"flamegraph": fg,
			})
		})

		app.Router.Get("/api/telemetry/flamegraph", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			opts := telemetry.FlamegraphOptions{
				TraceID:           strings.TrimSpace(q.Get("trace_id")),
				NodeID:            strings.TrimSpace(q.Get("node_id")),
				Transport:         strings.TrimSpace(q.Get("transport")),
				IncludeNodePrefix: true,
			}
			var fg *telemetry.FlamegraphReport
			if app.Cluster != nil {
				fg = app.Cluster.GetClusterFlamegraph(r.Context(), opts)
			} else {
				fg = app.Telemetry.BuildFlamegraph(opts)
			}
			if strings.EqualFold(q.Get("format"), "svg") {
				w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(telemetry.RenderFlamegraphSVG(fg, 1100)))
				return
			}
			_ = rawunified.JSON(w, http.StatusOK, map[string]any{
				"node_id":    app.NodeID(),
				"flamegraph": fg,
			})
		})

		app.Router.Get("/api/telemetry/otlp", func(w http.ResponseWriter, r *http.Request) {
			traceID := strings.TrimSpace(r.URL.Query().Get("trace_id"))
			if app.Cluster != nil {
				if traceID != "" {
					_ = app.Cluster.GatherTraceSpans(r.Context(), traceID)
				} else {
					_ = app.Cluster.GatherAllClusterSpans(r.Context())
				}
			}
			raw, err := app.Telemetry.ExportOTLPJSON(traceID)
			if err != nil {
				_ = rawunified.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
		})
	}
}

// NodeID returns this MVC instance's cluster node identifier.
func (app *App) NodeID() string {
	if app == nil {
		return "node-1"
	}
	if app.Cluster != nil {
		if nid := app.Cluster.NodeID(); nid != "" {
			return nid
		}
	}
	if app.cachedNodeID != "" {
		return app.cachedNodeID
	}
	if app.Telemetry != nil && app.Telemetry.NodeID() != "" {
		return app.Telemetry.NodeID()
	}
	return app.Config.String("CLUSTER_NODE_ID", "node-1")
}

// recordStoreTelemetrySpan records a child DB Span whenever an Eloquent query executes
// inside a context carrying an active distributed trace.
func (app *App) recordStoreTelemetrySpan(ctx context.Context, eventName string, meta map[string]any) {
	if app == nil || app.Telemetry == nil || ctx == nil {
		return
	}
	if eventName != "store.eloquent.query" {
		return
	}
	parentSC, ok := telemetry.SpanContextFromContext(ctx)
	if !ok || !parentSC.IsValid() {
		return
	}
	op, _ := meta["op"].(string)
	if op == "" {
		op = "query"
	}
	table, _ := meta["table"].(string)
	if table == "" {
		table = "records"
	}
	startNano, _ := meta["start_unix_nano"].(int64)
	endNano, _ := meta["end_unix_nano"].(int64)
	now := time.Now().UTC()
	startTime := now
	endTime := now
	if startNano > 0 {
		startTime = time.Unix(0, startNano).UTC()
	}
	if endNano > 0 {
		endTime = time.Unix(0, endNano).UTC()
	}
	durNano := endNano - startNano
	if durNano <= 0 {
		durNano = 1000
		endNano = startNano + durNano
	}

	status := telemetry.StatusOK
	errMsg, _ := meta["error"].(string)
	if errMsg != "" {
		status = telemetry.StatusError
	}

	spanName := fmt.Sprintf("Eloquent.%s %s", op, table)
	spData := telemetry.SpanData{
		TraceID:       parentSC.TraceID,
		SpanID:        telemetry.NewSpanID(),
		ParentSpanID:  parentSC.SpanID,
		ParentNodeID:  parentSC.NodeID,
		TraceFlags:    telemetry.FlagSampled,
		TraceState:    telemetry.UpsertTracestate(parentSC.TraceState, "rawgo_node", app.NodeID()),
		Name:          spanName,
		Kind:          telemetry.SpanKindClient,
		ServiceName:   app.Telemetry.ServiceName(),
		NodeID:        app.NodeID(),
		Transport:     "db",
		Operation:     op,
		StartTime:     startTime,
		EndTime:       endTime,
		StartUnixNano: startNano,
		EndUnixNano:   endNano,
		DurationNano:  durNano,
		DurationMs:    float64(durNano) / 1e6,
		Status:        status,
		StatusMessage: errMsg,
		Attributes: map[string]any{
			"db.system":      "rawgo.store",
			"db.operation":   op,
			"db.table":       table,
			"db.time_travel": meta["time_travel"],
		},
	}
	app.Telemetry.RecordCompletedSpan(spData)
}

type telemetryStatusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *telemetryStatusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *telemetryStatusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (w *telemetryStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *telemetryStatusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		if w.status == 0 {
			w.status = http.StatusSwitchingProtocols
		}
		return hj.Hijack()
	}
	return nil, nil, fmt.Errorf("underlying ResponseWriter does not implement http.Hijacker")
}

func (w *telemetryStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

var telemetryStatusWriterPool = sync.Pool{
	New: func() any {
		return &telemetryStatusWriter{}
	},
}

func equalFoldASCIITelemetry(a, lowerB string) bool {
	if len(a) != len(lowerB) {
		return false
	}
	for i := 0; i < len(a); i++ {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerB[i] {
			return false
		}
	}
	return true
}

func firstNonEmptyTelemetryHeaderSlice(vals []string) string {
	for _, v := range vals {
		if trimSpaceFastMVC(v) != "" {
			return v
		}
	}
	return ""
}

func reqHeaderFold(h http.Header, canonicalKey, lowerKey string) string {
	if len(h) == 0 {
		return ""
	}
	if v := firstNonEmptyTelemetryHeaderSlice(h[canonicalKey]); v != "" {
		return v
	}
	if v := firstNonEmptyTelemetryHeaderSlice(h[lowerKey]); v != "" {
		return v
	}
	for k, vals := range h {
		if len(vals) > 0 && equalFoldASCIITelemetry(k, lowerKey) {
			if v := firstNonEmptyTelemetryHeaderSlice(vals); v != "" {
				return v
			}
		}
	}
	return ""
}

func hasIncomingTelemetryHeaders(h http.Header) bool {
	if len(h) == 0 {
		return false
	}
	if firstNonEmptyTelemetryHeaderSlice(h["Traceparent"]) != "" ||
		firstNonEmptyTelemetryHeaderSlice(h["traceparent"]) != "" ||
		firstNonEmptyTelemetryHeaderSlice(h["X-Trace-Id"]) != "" ||
		firstNonEmptyTelemetryHeaderSlice(h["X-Trace-ID"]) != "" ||
		firstNonEmptyTelemetryHeaderSlice(h["x-trace-id"]) != "" ||
		firstNonEmptyTelemetryHeaderSlice(h["trace_id"]) != "" ||
		firstNonEmptyTelemetryHeaderSlice(h["Trace_id"]) != "" {
		return true
	}
	for k, vals := range h {
		if len(vals) == 0 {
			continue
		}
		if (equalFoldASCIITelemetry(k, "traceparent") ||
			equalFoldASCIITelemetry(k, "x-trace-id") ||
			equalFoldASCIITelemetry(k, "trace_id")) &&
			firstNonEmptyTelemetryHeaderSlice(vals) != "" {
			return true
		}
	}
	return false
}

type httpSpanOpKey struct {
	method string
	target string
}

type httpSpanOpPair struct {
	opStr    string
	spanName string
}

func (app *App) telemetryHTTPMiddleware(next http.Handler) http.Handler {
	var spanOpCache atomic.Pointer[map[httpSpanOpKey]httpSpanOpPair]
	var spanOpMu sync.Mutex

	resolveSpanNames := func(method, target string) (string, string) {
		key := httpSpanOpKey{method: method, target: target}
		if m := spanOpCache.Load(); m != nil {
			if p, ok := (*m)[key]; ok {
				return p.opStr, p.spanName
			}
		}
		opStr := method + " " + target
		spanName := "HTTP " + opStr
		spanOpMu.Lock()
		cur := spanOpCache.Load()
		if cur != nil {
			if p, ok := (*cur)[key]; ok {
				spanOpMu.Unlock()
				return p.opStr, p.spanName
			}
		}
		curLen := 0
		if cur != nil {
			curLen = len(*cur)
		}
		if curLen < 4096 {
			nextMap := make(map[httpSpanOpKey]httpSpanOpPair, curLen+8)
			if cur != nil {
				for k, v := range *cur {
					nextMap[k] = v
				}
			}
			nextMap[key] = httpSpanOpPair{opStr: opStr, spanName: spanName}
			spanOpCache.Store(&nextMap)
		}
		spanOpMu.Unlock()
		return opStr, spanName
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app.Telemetry == nil || (isInternalUntracedHTTPPath(r.URL.Path) && trimSpaceFastMVC(reqHeaderFold(r.Header, "X-Force-Trace", "x-force-trace")) == "") {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		matched, hasMatched := router.MatchedRouteFromContext(ctx)
		routePattern := ""
		routeName := ""
		if hasMatched {
			routePattern = trimSpaceFastMVC(matched.Pattern)
			routeName = trimSpaceFastMVC(matched.Name)
		}

		if hasIncomingTelemetryHeaders(r.Header) {
			ctx, _ = telemetry.Extract(ctx, telemetry.HTTPCarrier(r.Header))
		}

		nodeID := app.NodeID()
		var opStr, spanName string
		if routePattern != "" {
			opStr, spanName = resolveSpanNames(r.Method, routePattern)
		} else {
			opStr, _ = resolveSpanNames(r.Method, "<unmatched>")
			spanName = "HTTP " + r.Method + " " + r.URL.Path
		}
		ctx, span := app.Telemetry.StartWithConfig(ctx, spanName, telemetry.StartConfig{
			Kind:      telemetry.SpanKindServer,
			Transport: "http",
			Operation: opStr,
			NodeID:    nodeID,
			AttrCap:   8,
		})
		span.SetAttributeString("http.method", r.Method)
		span.SetAttributeString("http.path", r.URL.Path)
		span.SetAttributeString("http.remote_addr", r.RemoteAddr)
		span.SetAttributeString("http.user_agent", firstReqHeader(r.Header, "User-Agent"))
		if routePattern != "" {
			span.SetAttributeString("http.route", routePattern)
			if routeName != "" {
				span.SetAttributeString("http.route_name", routeName)
			}
		}

		sc := span.SpanContext()
		var hdrSlots [5]string
		hdrSlots[0] = sc.Traceparent()
		hdrSlots[1] = sc.TraceID
		hdrSlots[2] = sc.SpanID
		hdrSlots[3] = nodeID
		wHdr := w.Header()
		wHdr["Traceparent"] = hdrSlots[0:1:1]
		wHdr["X-Trace-Id"] = hdrSlots[1:2:2]
		wHdr["X-Span-Id"] = hdrSlots[2:3:3]
		wHdr["X-Node-Id"] = hdrSlots[3:4:4]
		if sc.TraceState != "" {
			hdrSlots[4] = sc.TraceState
			wHdr["Tracestate"] = hdrSlots[4:5:5]
		}

		// Bridge with observe.TraceContext so structured logs include the same TraceID & SpanID.
		ctx = observe.WithTraceContext(ctx, observe.TraceContext{
			TraceID:      sc.TraceID,
			SpanID:       sc.SpanID,
			ParentSpanID: sc.ParentSpanID,
			Flags:        "01",
		})

		sw := telemetryStatusWriterPool.Get().(*telemetryStatusWriter)
		sw.ResponseWriter = w
		sw.status = http.StatusOK
		sw.bytes = 0
		reqWithCtx := r.WithContext(ctx)
		next.ServeHTTP(sw, reqWithCtx)
		status := sw.status
		writtenBytes := sw.bytes
		sw.ResponseWriter = nil
		telemetryStatusWriterPool.Put(sw)

		span.SetAttributeInt("http.status_code", status)
		span.SetAttributeInt("http.response_bytes", writtenBytes)
		if status >= 400 {
			span.SetStatus(telemetry.StatusError, fmt.Sprintf("HTTP %d", status))
		} else {
			span.SetStatus(telemetry.StatusOK, "")
		}
		span.End()

		if app.Events != nil {
			if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
				ev := app.EnrichEventEnvelopeFromContext(ctx, event.Event{
					Name:   "http.overload",
					Source: "mvc.http",
					Payload: map[string]any{
						"method": r.Method,
						"route":  routePattern,
						"status": status,
					},
				}, event.KindOperational, event.GuaranteeBestEffort)
				app.Events.PublishOperational(ctx, ev)
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				ev := app.EnrichEventEnvelopeFromContext(ctx, event.Event{
					Name:   "http.cancelled",
					Source: "mvc.http",
					Payload: map[string]any{
						"method": r.Method,
						"route":  routePattern,
						"reason": ctxErr.Error(),
					},
				}, event.KindOperational, event.GuaranteeBestEffort)
				app.Events.PublishOperational(ctx, ev)
			}
		}
	})
}

func (app *App) configureUnifiedTelemetry(srv *rawunified.Server) {
	if app == nil || srv == nil || app.Telemetry == nil {
		return
	}

	// 1. WebSocket Envelope v1 Distributed Tracing Middleware
	srv.WS().Use(func(next rawunified.WSHandlerFunc) rawunified.WSHandlerFunc {
		return func(c *rawunified.WSContext) error {
			route := c.Route()
			if isInternalUntracedRoute(route) {
				return next(c)
			}
			env := c.Envelope()
			carrier := make(map[string]string)
			if c.Session() != nil {
				for k, v := range c.Session().Metadata() {
					carrier[k] = v
				}
			}
			for k, v := range env.Meta {
				carrier[k] = v
			}
			if carrier[telemetry.HeaderTraceparent] == "" && len(env.Payload) > 0 && env.Payload[0] == '{' {
				var rawMap map[string]any
				if err := json.Unmarshal(env.Payload, &rawMap); err == nil {
					if tp, ok := rawMap["traceparent"].(string); ok && tp != "" {
						carrier[telemetry.HeaderTraceparent] = tp
					}
					if ts, ok := rawMap["tracestate"].(string); ok && ts != "" {
						carrier[telemetry.HeaderTracestate] = ts
					}
					if tid, ok := rawMap["trace_id"].(string); ok && tid != "" {
						carrier[telemetry.HeaderTraceID] = tid
					}
				}
			}

			ctx, _ := telemetry.Extract(c.Context(), telemetry.MapCarrier(carrier))
			ctx = telemetry.ContextWithTracer(ctx, app.Telemetry)

			ctx, span := app.Telemetry.Start(ctx, "WS "+route,
				telemetry.WithSpanKind(telemetry.SpanKindServer),
				telemetry.WithTransport("ws"),
				telemetry.WithOperation(route),
				telemetry.WithNodeID(app.NodeID()),
				telemetry.WithAttributes(map[string]any{
					"ws.route":      route,
					"ws.request_id": c.RequestID(),
					"ws.kind":       string(c.Kind()),
				}),
			)
			sc := span.SpanContext()
			c.SetContext(ctx)
			c.SetResponseMeta(telemetry.HeaderTraceparent, sc.Traceparent())
			c.SetResponseMeta(telemetry.HeaderTraceID, sc.TraceID)
			c.SetResponseMeta("trace_id", sc.TraceID)
			c.SetResponseMeta(telemetry.HeaderSpanID, sc.SpanID)
			c.SetResponseMeta("span_id", sc.SpanID)
			c.SetResponseMeta(telemetry.HeaderNodeID, app.NodeID())
			c.SetResponseMeta("node_id", app.NodeID())

			err := next(c)
			if err != nil {
				span.RecordError(err)
			} else {
				span.SetStatus(telemetry.StatusOK, "")
			}
			span.End()
			return err
		}
	})

	// 2. TCP Envelope v1 Distributed Tracing Middleware
	_ = srv.TCP().Use(func(next rawunified.TCPHandler) rawunified.TCPHandler {
		return func(c *rawunified.TCPContext) error {
			route := ""
			var meta map[string]string
			if c.Envelope != nil {
				route = c.Envelope.Route
				meta = c.Envelope.Meta
			}
			if isInternalUntracedRoute(route) {
				return next(c)
			}
			ctx, _ := telemetry.Extract(c.Context(), telemetry.MapCarrier(meta))
			ctx = telemetry.ContextWithTracer(ctx, app.Telemetry)

			ctx, span := app.Telemetry.Start(ctx, "TCP "+route,
				telemetry.WithSpanKind(telemetry.SpanKindServer),
				telemetry.WithTransport("tcp"),
				telemetry.WithOperation(route),
				telemetry.WithNodeID(app.NodeID()),
				telemetry.WithAttributes(map[string]any{
					"tcp.route":        route,
					"tcp.matched":      c.MatchedPattern,
					"peer.origin_node": c.Meta("origin_node_id"),
				}),
			)
			sc := span.SpanContext()
			c.SetContext(ctx)
			c.SetResponseMeta(telemetry.HeaderTraceparent, sc.Traceparent())
			c.SetResponseMeta(telemetry.HeaderTraceID, sc.TraceID)
			c.SetResponseMeta("trace_id", sc.TraceID)
			c.SetResponseMeta(telemetry.HeaderSpanID, sc.SpanID)
			c.SetResponseMeta("span_id", sc.SpanID)
			c.SetResponseMeta(telemetry.HeaderNodeID, app.NodeID())
			c.SetResponseMeta("node_id", app.NodeID())

			err := next(c)
			if err != nil {
				span.RecordError(err)
			} else {
				span.SetStatus(telemetry.StatusOK, "")
			}
			span.End()
			return err
		}
	})

	// 3. UDP Envelope v1 Distributed Tracing Middleware
	srv.UDP().Use(func(next rawunified.UDPHandler) rawunified.UDPHandler {
		return func(c *rawunified.UDPContext) error {
			route := c.Route
			if isInternalUntracedRoute(route) {
				return next(c)
			}
			var meta map[string]string
			if c.Envelope != nil {
				meta = c.Envelope.Metadata
			}
			ctx, _ := telemetry.Extract(c.Context(), telemetry.MapCarrier(meta))
			ctx = telemetry.ContextWithTracer(ctx, app.Telemetry)

			ctx, span := app.Telemetry.Start(ctx, "UDP "+route,
				telemetry.WithSpanKind(telemetry.SpanKindServer),
				telemetry.WithTransport("udp"),
				telemetry.WithOperation(route),
				telemetry.WithNodeID(app.NodeID()),
				telemetry.WithAttributes(map[string]any{
					"udp.route":        route,
					"peer.origin_node": c.Metadata("origin_node_id"),
				}),
			)
			sc := span.SpanContext()
			c.SetContext(ctx)
			c.SetResponseMeta(telemetry.HeaderTraceparent, sc.Traceparent())
			c.SetResponseMeta("trace_id", sc.TraceID)

			err := next(c)
			if err != nil {
				span.RecordError(err)
			} else {
				span.SetStatus(telemetry.StatusOK, "")
			}
			span.End()
			return err
		}
	})

	// 4. Register Multiprotocol Telemetry Query & Cluster Span Replication Routes
	// WebSocket routes
	srv.WS().On("telemetry.trace.get", func(c *rawunified.WSContext) error {
		var req struct {
			TraceID string `json:"trace_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		var wf *telemetry.TraceWaterfall
		var ok bool
		if app.Cluster != nil {
			wf, ok = app.Cluster.GetDistributedTraceWaterfall(c.Context(), req.TraceID)
		} else {
			wf, ok = app.Telemetry.BuildWaterfall(req.TraceID)
		}
		if !ok || wf == nil {
			return c.ReplyError(404, "NOT_FOUND", "trace not found")
		}
		fg := telemetry.BuildFlamegraphFromSpans(app.Telemetry.TraceSpans(req.TraceID), telemetry.FlamegraphOptions{
			TraceID:           req.TraceID,
			IncludeNodePrefix: true,
		})
		return c.Reply(200, map[string]any{
			"transport":  "ws",
			"node_id":    app.NodeID(),
			"trace_id":   req.TraceID,
			"waterfall":  wf,
			"flamegraph": fg,
		})
	})

	srv.WS().On("telemetry.flamegraph.get", func(c *rawunified.WSContext) error {
		var req struct {
			TraceID   string `json:"trace_id"`
			NodeID    string `json:"node_id"`
			Transport string `json:"transport"`
		}
		_ = c.Bind(&req)
		opts := telemetry.FlamegraphOptions{
			TraceID:           req.TraceID,
			NodeID:            req.NodeID,
			Transport:         req.Transport,
			IncludeNodePrefix: true,
		}
		var fg *telemetry.FlamegraphReport
		if app.Cluster != nil {
			fg = app.Cluster.GetClusterFlamegraph(c.Context(), opts)
		} else {
			fg = app.Telemetry.BuildFlamegraph(opts)
		}
		return c.Reply(200, map[string]any{
			"transport":  "ws",
			"node_id":    app.NodeID(),
			"flamegraph": fg,
		})
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("TELEMETRY.TRACE.GET", func(c *rawunified.TCPContext) error {
		var req struct {
			TraceID string `json:"trace_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		var wf *telemetry.TraceWaterfall
		var ok bool
		if app.Cluster != nil {
			wf, ok = app.Cluster.GetDistributedTraceWaterfall(c.Context(), req.TraceID)
		} else {
			wf, ok = app.Telemetry.BuildWaterfall(req.TraceID)
		}
		if !ok || wf == nil {
			return c.ReplyString(404, "trace not found")
		}
		fg := telemetry.BuildFlamegraphFromSpans(app.Telemetry.TraceSpans(req.TraceID), telemetry.FlamegraphOptions{
			TraceID:           req.TraceID,
			IncludeNodePrefix: true,
		})
		return c.ReplyJSON(200, map[string]any{
			"transport":  "tcp",
			"node_id":    app.NodeID(),
			"trace_id":   req.TraceID,
			"waterfall":  wf,
			"flamegraph": fg,
		})
	})

	srv.TCP().Route("TELEMETRY.FLAMEGRAPH.GET", func(c *rawunified.TCPContext) error {
		var req struct {
			TraceID   string `json:"trace_id"`
			NodeID    string `json:"node_id"`
			Transport string `json:"transport"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		opts := telemetry.FlamegraphOptions{
			TraceID:           req.TraceID,
			NodeID:            req.NodeID,
			Transport:         req.Transport,
			IncludeNodePrefix: true,
		}
		var fg *telemetry.FlamegraphReport
		if app.Cluster != nil {
			fg = app.Cluster.GetClusterFlamegraph(c.Context(), opts)
		} else {
			fg = app.Telemetry.BuildFlamegraph(opts)
		}
		return c.ReplyJSON(200, map[string]any{
			"transport":  "tcp",
			"node_id":    app.NodeID(),
			"flamegraph": fg,
		})
	})

	srv.TCP().Route("CLUSTER.TELEMETRY.SPAN", func(c *rawunified.TCPContext) error {
		var sp telemetry.SpanData
		if err := c.Bind(&sp); err != nil {
			return c.ReplyString(400, err.Error())
		}
		added := app.Telemetry.IngestRemoteSpan(sp)
		return c.ReplyJSON(200, map[string]any{"status": "ok", "ingested": added, "node_id": app.NodeID()})
	})

	srv.TCP().Route("CLUSTER.TELEMETRY.TRACE", func(c *rawunified.TCPContext) error {
		var req struct {
			TraceID string `json:"trace_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		spans := app.Telemetry.TraceSpans(req.TraceID)
		return c.ReplyJSON(200, map[string]any{
			"node_id":  app.NodeID(),
			"trace_id": req.TraceID,
			"spans":    spans,
		})
	})

	srv.TCP().Route("CLUSTER.TELEMETRY.SPANS", func(c *rawunified.TCPContext) error {
		spans := app.Telemetry.AllSpans()
		return c.ReplyJSON(200, map[string]any{
			"node_id": app.NodeID(),
			"spans":   spans,
		})
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("TELEMETRY.TRACE.GET", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			TraceID string `json:"trace_id"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		var wf *telemetry.TraceWaterfall
		var ok bool
		if app.Cluster != nil {
			wf, ok = app.Cluster.GetDistributedTraceWaterfall(c.Context(), req.TraceID)
		} else {
			wf, ok = app.Telemetry.BuildWaterfall(req.TraceID)
		}
		if !ok || wf == nil {
			return c.ReplyError(rawunified.UDPErrCodeNotFound, "trace not found")
		}
		fg := telemetry.BuildFlamegraphFromSpans(app.Telemetry.TraceSpans(req.TraceID), telemetry.FlamegraphOptions{
			TraceID:           req.TraceID,
			IncludeNodePrefix: true,
		})
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"transport":  "udp",
			"node_id":    app.NodeID(),
			"trace_id":   req.TraceID,
			"waterfall":  wf,
			"flamegraph": fg,
		})
	})

	srv.UDP().Route("TELEMETRY.FLAMEGRAPH.GET", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			TraceID   string `json:"trace_id"`
			NodeID    string `json:"node_id"`
			Transport string `json:"transport"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		opts := telemetry.FlamegraphOptions{
			TraceID:           req.TraceID,
			NodeID:            req.NodeID,
			Transport:         req.Transport,
			IncludeNodePrefix: true,
		}
		var fg *telemetry.FlamegraphReport
		if app.Cluster != nil {
			fg = app.Cluster.GetClusterFlamegraph(c.Context(), opts)
		} else {
			fg = app.Telemetry.BuildFlamegraph(opts)
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"transport":  "udp",
			"node_id":    app.NodeID(),
			"flamegraph": fg,
		})
	})

	srv.UDP().Route("CLUSTER.TELEMETRY.SPAN", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var sp telemetry.SpanData
		if err := c.BindJSON(&sp); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		added := app.Telemetry.IngestRemoteSpan(sp)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"status": "ok", "ingested": added, "node_id": app.NodeID()})
	})

	srv.UDP().Route("CLUSTER.TELEMETRY.TRACE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			TraceID string `json:"trace_id"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		spans := app.Telemetry.TraceSpans(req.TraceID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"node_id":  app.NodeID(),
			"trace_id": req.TraceID,
			"spans":    spans,
		})
	})

	srv.UDP().Route("CLUSTER.TELEMETRY.SPANS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		spans := app.Telemetry.AllSpans()
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"node_id": app.NodeID(),
			"spans":   spans,
		})
	})
}

// =============================================================================
// ClusterMesh Distributed Span Replication & Scatter-Gather Aggregation
// =============================================================================

func (cm *ClusterMesh) broadcastTelemetrySpanAsync(sp telemetry.SpanData) {
	if cm == nil {
		return
	}
	cm.mu.RLock()
	peerCount := len(cm.peers)
	cm.mu.RUnlock()
	if peerCount == 0 {
		return
	}
	payload, err := json.Marshal(sp)
	if err != nil {
		return
	}
	localNodeID := cm.NodeID()
	go func() {
		peers := cm.Peers()
		for _, peer := range peers {
			if peer.NodeID == localNodeID || strings.TrimSpace(peer.Addr) == "" || peer.Status == "dead" || peer.Status == "left" || cm.IsPeerIsolated(peer.NodeID) {
				continue
			}
			cli, _, err := cm.getOrCreateTCPClient(peer.Addr)
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_, _ = cli.Call(ctx, rawunified.TCPRequest{
				Route:      "CLUSTER.TELEMETRY.SPAN",
				Payload:    payload,
				Idempotent: true,
			})
			cancel()
		}
	}()
}

// GatherTraceSpans scatter-gathers all SpanData for traceID from all healthy ClusterMesh peers,
// ingests them into the local Tracer, and returns the merged chronological SpanData slice.
func (cm *ClusterMesh) GatherTraceSpans(ctx context.Context, traceID string) []telemetry.SpanData {
	if cm == nil || cm.app == nil || cm.app.Telemetry == nil {
		return nil
	}
	traceID = strings.ToLower(strings.TrimSpace(traceID))
	if traceID == "" {
		return nil
	}
	peers := cm.Peers()
	localNodeID := cm.NodeID()
	if len(peers) > 0 {
		reqBytes, _ := json.Marshal(map[string]string{"trace_id": traceID})
		var wg sync.WaitGroup
		for _, peer := range peers {
			if peer.NodeID == localNodeID || strings.TrimSpace(peer.Addr) == "" || peer.Status == "dead" || peer.Status == "left" || cm.IsPeerIsolated(peer.NodeID) {
				continue
			}
			wg.Add(1)
			go func(addr string) {
				defer wg.Done()
				cli, _, err := cm.getOrCreateTCPClient(addr)
				if err != nil {
					return
				}
				rCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
				defer cancel()
				resp, err := cli.Call(rCtx, rawunified.TCPRequest{
					Route:      "CLUSTER.TELEMETRY.TRACE",
					Payload:    reqBytes,
					Idempotent: true,
				})
				if err != nil || resp == nil {
					return
				}
				var out struct {
					Spans []telemetry.SpanData `json:"spans"`
				}
				if json.Unmarshal(resp.Payload, &out) == nil {
					for _, sp := range out.Spans {
						cm.app.Telemetry.IngestRemoteSpan(sp)
					}
				}
			}(peer.Addr)
		}
		wg.Wait()
	}
	return cm.app.Telemetry.TraceSpans(traceID)
}

// GatherAllClusterSpans scatter-gathers all recent spans from all healthy ClusterMesh peers
// and ingests them into the local Tracer.
func (cm *ClusterMesh) GatherAllClusterSpans(ctx context.Context) []telemetry.SpanData {
	if cm == nil || cm.app == nil || cm.app.Telemetry == nil {
		return nil
	}
	peers := cm.Peers()
	localNodeID := cm.NodeID()
	if len(peers) > 0 {
		var wg sync.WaitGroup
		for _, peer := range peers {
			if peer.NodeID == localNodeID || strings.TrimSpace(peer.Addr) == "" || peer.Status == "dead" || peer.Status == "left" || cm.IsPeerIsolated(peer.NodeID) {
				continue
			}
			wg.Add(1)
			go func(addr string) {
				defer wg.Done()
				cli, _, err := cm.getOrCreateTCPClient(addr)
				if err != nil {
					return
				}
				rCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
				defer cancel()
				resp, err := cli.Call(rCtx, rawunified.TCPRequest{
					Route:      "CLUSTER.TELEMETRY.SPANS",
					Idempotent: true,
				})
				if err != nil || resp == nil {
					return
				}
				var out struct {
					Spans []telemetry.SpanData `json:"spans"`
				}
				if json.Unmarshal(resp.Payload, &out) == nil {
					for _, sp := range out.Spans {
						cm.app.Telemetry.IngestRemoteSpan(sp)
					}
				}
			}(peer.Addr)
		}
		wg.Wait()
	}
	return cm.app.Telemetry.AllSpans()
}

// GetDistributedTraceWaterfall gathers all spans for traceID across the cluster and builds
// a unified multi-node TraceWaterfall.
func (cm *ClusterMesh) GetDistributedTraceWaterfall(ctx context.Context, traceID string) (*telemetry.TraceWaterfall, bool) {
	spans := cm.GatherTraceSpans(ctx, traceID)
	if len(spans) == 0 {
		return nil, false
	}
	return telemetry.BuildWaterfallFromSpans(traceID, spans)
}

// GetClusterFlamegraph gathers spans across the cluster and builds a unified FlamegraphReport.
func (cm *ClusterMesh) GetClusterFlamegraph(ctx context.Context, opts telemetry.FlamegraphOptions) *telemetry.FlamegraphReport {
	opts.IncludeNodePrefix = true
	if strings.TrimSpace(opts.TraceID) != "" {
		spans := cm.GatherTraceSpans(ctx, opts.TraceID)
		return telemetry.BuildFlamegraphFromSpans(spans, opts)
	}
	spans := cm.GatherAllClusterSpans(ctx)
	return telemetry.BuildFlamegraphFromSpans(spans, opts)
}
