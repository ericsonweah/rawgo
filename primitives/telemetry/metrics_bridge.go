package telemetry

import (
	"math"
	"sort"
	"strings"
)

// SpanMetricSample is a structured time-series metric sample emitted when a Span completes.
type SpanMetricSample struct {
	TraceID     string            `json:"trace_id"`
	SpanID      string            `json:"span_id"`
	Name        string            `json:"name"`
	ServiceName string            `json:"service_name"`
	NodeID      string            `json:"node_id"`
	Transport   string            `json:"transport,omitempty"`
	Operation   string            `json:"operation,omitempty"`
	Kind        SpanKind          `json:"kind"`
	Status      StatusCode        `json:"status"`
	TimestampMs int64             `json:"timestamp_ms"`
	DurationMs  float64           `json:"duration_ms"`
	IsError     bool              `json:"is_error"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// SpanREDMetrics summarizes Rate/Count, Error rate, and Duration distribution for a span group.
type SpanREDMetrics struct {
	Key         string  `json:"key"`
	ServiceName string  `json:"service_name"`
	Transport   string  `json:"transport,omitempty"`
	Operation   string  `json:"operation,omitempty"`
	TotalCount  int64   `json:"total_count"`
	ErrorCount  int64   `json:"error_count"`
	ErrorRatio  float64 `json:"error_ratio"`
	MinMs       float64 `json:"min_ms"`
	MaxMs       float64 `json:"max_ms"`
	MeanMs      float64 `json:"mean_ms"`
	P50Ms       float64 `json:"p50_ms"`
	P95Ms       float64 `json:"p95_ms"`
	P99Ms       float64 `json:"p99_ms"`
}

// SpanMetricsSnapshot aggregates RED metrics across all stored spans in the Tracer.
type SpanMetricsSnapshot struct {
	ServiceName string           `json:"service_name"`
	NodeID      string           `json:"node_id"`
	TotalSpans  int              `json:"total_spans"`
	TotalErrors int              `json:"total_errors"`
	ErrorRatio  float64          `json:"error_ratio"`
	ByTransport []SpanREDMetrics `json:"by_transport,omitempty"`
	ByOperation []SpanREDMetrics `json:"by_operation,omitempty"`
}

// ToSpanMetricSample converts a completed SpanData into a SpanMetricSample with dimensional labels.
func ToSpanMetricSample(sp SpanData) SpanMetricSample {
	tsMs := sp.EndUnixNano / 1e6
	if tsMs <= 0 && !sp.EndTime.IsZero() {
		tsMs = sp.EndTime.UTC().UnixMilli()
	}
	transport := strings.TrimSpace(sp.Transport)
	if transport == "" {
		transport = "internal"
	}
	op := strings.TrimSpace(sp.Operation)
	if op == "" {
		op = strings.TrimSpace(sp.Name)
	}
	isErr := sp.Status == StatusError
	statusStr := "ok"
	if isErr {
		statusStr = "error"
	}
	labels := map[string]string{
		"service":   sp.ServiceName,
		"node_id":   sp.NodeID,
		"transport": transport,
		"operation": op,
		"status":    statusStr,
	}
	return SpanMetricSample{
		TraceID:     sp.TraceID,
		SpanID:      sp.SpanID,
		Name:        sp.Name,
		ServiceName: sp.ServiceName,
		NodeID:      sp.NodeID,
		Transport:   transport,
		Operation:   op,
		Kind:        sp.Kind,
		Status:      sp.Status,
		TimestampMs: tsMs,
		DurationMs:  sp.DurationMs,
		IsError:     isErr,
		Labels:      labels,
	}
}

// OnSpanMetric registers a callback invoked with a SpanMetricSample whenever any span completes.
func (t *Tracer) OnSpanMetric(fn func(SpanMetricSample)) (int, func()) {
	if t == nil || fn == nil {
		return 0, func() {}
	}
	return t.subscribeInternal(func(sp SpanData) {
		fn(ToSpanMetricSample(sp))
	}, false)
}

// OnSpanMetricLight registers a zero-map-allocation SpanMetricSample callback (omitting the optional Labels map).
func (t *Tracer) OnSpanMetricLight(fn func(SpanMetricSample)) (int, func()) {
	if t == nil || fn == nil {
		return 0, func() {}
	}
	return t.subscribeInternal(func(sp SpanData) {
		tsMs := sp.EndUnixNano / 1e6
		if tsMs <= 0 && !sp.EndTime.IsZero() {
			tsMs = sp.EndTime.UTC().UnixMilli()
		}
		transport := strings.TrimSpace(sp.Transport)
		if transport == "" {
			transport = "internal"
		}
		op := strings.TrimSpace(sp.Operation)
		if op == "" {
			op = strings.TrimSpace(sp.Name)
		}
		fn(SpanMetricSample{
			TraceID:     sp.TraceID,
			SpanID:      sp.SpanID,
			Name:        sp.Name,
			ServiceName: sp.ServiceName,
			NodeID:      sp.NodeID,
			Transport:   transport,
			Operation:   op,
			Kind:        sp.Kind,
			Status:      sp.Status,
			TimestampMs: tsMs,
			DurationMs:  sp.DurationMs,
			IsError:     sp.Status == StatusError,
		})
	}, false)
}

// SpanMetrics computes a point-in-time SpanMetricsSnapshot (RED metrics by transport and operation)
// over all spans currently retained in the Tracer.
func (t *Tracer) SpanMetrics() SpanMetricsSnapshot {
	if t == nil {
		return SpanMetricsSnapshot{}
	}
	t.mu.RLock()
	spans := make([]SpanData, len(t.spans))
	copy(spans, t.spans)
	svc := t.cfg.ServiceName
	nodeID := t.cfg.NodeID
	t.mu.RUnlock()

	snap := SpanMetricsSnapshot{
		ServiceName: svc,
		NodeID:      nodeID,
		TotalSpans:  len(spans),
	}
	if len(spans) == 0 {
		return snap
	}

	type accum struct {
		svc       string
		transport string
		op        string
		durs      []float64
		errors    int64
	}
	byTrans := make(map[string]*accum)
	byOp := make(map[string]*accum)

	for _, sp := range spans {
		if sp.Status == StatusError {
			snap.TotalErrors++
		}
		tr := strings.TrimSpace(sp.Transport)
		if tr == "" {
			tr = "internal"
		}
		op := strings.TrimSpace(sp.Operation)
		if op == "" {
			op = strings.TrimSpace(sp.Name)
		}

		ta, ok := byTrans[tr]
		if !ok {
			ta = &accum{svc: sp.ServiceName, transport: tr}
			byTrans[tr] = ta
		}
		ta.durs = append(ta.durs, sp.DurationMs)
		if sp.Status == StatusError {
			ta.errors++
		}

		opKey := tr + ":" + op
		oa, ok := byOp[opKey]
		if !ok {
			oa = &accum{svc: sp.ServiceName, transport: tr, op: op}
			byOp[opKey] = oa
		}
		oa.durs = append(oa.durs, sp.DurationMs)
		if sp.Status == StatusError {
			oa.errors++
		}
	}

	snap.ErrorRatio = float64(snap.TotalErrors) / float64(snap.TotalSpans)

	finalizeAccum := func(key string, a *accum) SpanREDMetrics {
		n := len(a.durs)
		if n == 0 {
			return SpanREDMetrics{Key: key, ServiceName: a.svc, Transport: a.transport, Operation: a.op}
		}
		sorted := make([]float64, n)
		copy(sorted, a.durs)
		sort.Float64s(sorted)
		var sum float64
		for _, d := range sorted {
			sum += d
		}
		percentile := func(q float64) float64 {
			idx := int(math.Ceil(q*float64(n))) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= n {
				idx = n - 1
			}
			return sorted[idx]
		}
		return SpanREDMetrics{
			Key:         key,
			ServiceName: a.svc,
			Transport:   a.transport,
			Operation:   a.op,
			TotalCount:  int64(n),
			ErrorCount:  a.errors,
			ErrorRatio:  float64(a.errors) / float64(n),
			MinMs:       sorted[0],
			MaxMs:       sorted[n-1],
			MeanMs:      sum / float64(n),
			P50Ms:       percentile(0.50),
			P95Ms:       percentile(0.95),
			P99Ms:       percentile(0.99),
		}
	}

	transKeys := make([]string, 0, len(byTrans))
	for k := range byTrans {
		transKeys = append(transKeys, k)
	}
	sort.Strings(transKeys)
	for _, k := range transKeys {
		snap.ByTransport = append(snap.ByTransport, finalizeAccum(k, byTrans[k]))
	}

	opKeys := make([]string, 0, len(byOp))
	for k := range byOp {
		opKeys = append(opKeys, k)
	}
	sort.Strings(opKeys)
	for _, k := range opKeys {
		snap.ByOperation = append(snap.ByOperation, finalizeAccum(k, byOp[k]))
	}

	return snap
}
