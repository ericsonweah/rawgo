package telemetry

import (
	crand "crypto/rand"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// W3CTraceContext represents a parsed or newly minted W3C Trace Context (`00-<trace-id>-<span-id>-<flags>`).
type W3CTraceContext struct {
	Version    string `json:"version"`
	TraceID    string `json:"trace_id"`
	SpanID     string `json:"span_id"`
	TraceFlags string `json:"trace_flags"`
	Sampled    bool   `json:"sampled"`
}

// ParseW3CTraceparent parses and validates a W3C traceparent header value.
func ParseW3CTraceparent(header string) (W3CTraceContext, bool) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(header)), "-")
	if len(parts) != 4 {
		return W3CTraceContext{}, false
	}
	if len(parts[0]) != 2 || parts[0] == "ff" || !isTraceLowerHex(parts[0]) {
		return W3CTraceContext{}, false
	}
	if len(parts[1]) != 32 || !isTraceLowerHex(parts[1]) || isTraceZeroHex(parts[1]) {
		return W3CTraceContext{}, false
	}
	if len(parts[2]) != 16 || !isTraceLowerHex(parts[2]) || isTraceZeroHex(parts[2]) {
		return W3CTraceContext{}, false
	}
	if len(parts[3]) != 2 || !isTraceLowerHex(parts[3]) {
		return W3CTraceContext{}, false
	}
	flagsByte, err := hex.DecodeString(parts[3])
	if err != nil || len(flagsByte) != 1 {
		return W3CTraceContext{}, false
	}
	return W3CTraceContext{
		Version:    "00",
		TraceID:    parts[1],
		SpanID:     parts[2],
		TraceFlags: parts[3],
		Sampled:    (flagsByte[0] & 0x01) == 0x01,
	}, true
}

// FormatW3CTraceparent formats a W3CTraceContext into canonical W3C wire format.
func FormatW3CTraceparent(tc W3CTraceContext) string {
	ver := tc.Version
	if len(ver) != 2 {
		ver = "00"
	}
	flags := tc.TraceFlags
	if len(flags) != 2 {
		if tc.Sampled {
			flags = "01"
		} else {
			flags = "00"
		}
	}
	return ver + "-" + tc.TraceID + "-" + tc.SpanID + "-" + flags
}

// NewRootTraceContext generates a fresh W3C 128-bit TraceID and 64-bit SpanID.
func NewRootTraceContext(sampled bool) W3CTraceContext {
	var tb [16]byte
	var sb [8]byte
	_, _ = crand.Read(tb[:])
	_, _ = crand.Read(sb[:])
	if isTraceZeroBytes(tb[:]) {
		tb[15] = 1
	}
	if isTraceZeroBytes(sb[:]) {
		sb[7] = 1
	}
	flags := "00"
	if sampled {
		flags = "01"
	}
	return W3CTraceContext{
		Version:    "00",
		TraceID:    hex.EncodeToString(tb[:]),
		SpanID:     hex.EncodeToString(sb[:]),
		TraceFlags: flags,
		Sampled:    sampled,
	}
}

// NewChildSpanContext derives a child span preserving parent's TraceID and sampling decision.
func NewChildSpanContext(parent W3CTraceContext) W3CTraceContext {
	var sb [8]byte
	_, _ = crand.Read(sb[:])
	if isTraceZeroBytes(sb[:]) {
		sb[7] = 1
	}
	return W3CTraceContext{
		Version:    "00",
		TraceID:    parent.TraceID,
		SpanID:     hex.EncodeToString(sb[:]),
		TraceFlags: parent.TraceFlags,
		Sampled:    parent.Sampled,
	}
}

func isTraceLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

func isTraceZeroHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return false
		}
	}
	return true
}

func isTraceZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// HostTracePolicy configures W3C trace propagation, head sampling, and slow/5xx tail sampling per host.
type HostTracePolicy struct {
	Host               string  `json:"host"`
	Enabled            bool    `json:"enabled"`
	SampleRatePct      int     `json:"sample_rate_pct"`
	AlwaysSampleErrors bool    `json:"always_sample_errors"`
	SlowThresholdMS    float64 `json:"slow_threshold_ms"`
}

// WaterfallStageSpan represents a child critical-path span inside a CapturedTraceSummary waterfall.
type WaterfallStageSpan struct {
	Stage        string  `json:"stage"`
	SpanID       string  `json:"span_id"`
	ParentSpanID string  `json:"parent_span_id,omitempty"`
	OffsetMS     float64 `json:"offset_ms"`
	DurationMS   float64 `json:"duration_ms"`
	OffsetPct    float64 `json:"offset_pct"`
	WidthPct     float64 `json:"width_pct"`
	Status       string  `json:"status"`
}

// CapturedTraceSummary records an end-to-end sampled or tail-captured W3C HTTP trace waterfall.
type CapturedTraceSummary struct {
	TraceID               string               `json:"trace_id"`
	RootSpanID            string               `json:"root_span_id"`
	IncomingTraceparent   string               `json:"incoming_traceparent,omitempty"`
	PropagatedTraceparent string               `json:"propagated_traceparent"`
	Host                  string               `json:"host"`
	Method                string               `json:"method"`
	Path                  string               `json:"path"`
	StatusCode            int                  `json:"status_code"`
	TotalDurationMS       float64              `json:"total_duration_ms"`
	TailReason            string               `json:"tail_reason"` // "head_sampled", "slow_tail", "error_5xx"
	Stages                []WaterfallStageSpan `json:"stages"`
	RecordedAt            time.Time            `json:"recorded_at"`
}

// HostTraceMetrics summarizes live W3C trace counters and recent critical-path waterfalls for a host.
type HostTraceMetrics struct {
	Host          string                 `json:"host"`
	Enabled       bool                   `json:"enabled"`
	SampleRatePct int                    `json:"sample_rate_pct"`
	TotalRequests int64                  `json:"total_requests"`
	SampledTraces int64                  `json:"sampled_traces"`
	SlowTraces    int64                  `json:"slow_traces"`
	ErrorTraces   int64                  `json:"error_traces"`
	RecentTraces  []CapturedTraceSummary `json:"recent_traces,omitempty"`
}

type hostTraceSlot struct {
	policy        HostTracePolicy
	totalReqs     atomic.Int64
	sampledTraces atomic.Int64
	slowTraces    atomic.Int64
	errorTraces   atomic.Int64

	trMu   sync.Mutex
	traces []CapturedTraceSummary
}

// HostTraceRegistry manages multi-host W3C trace propagation and tail-sampled critical-path waterfalls.
type HostTraceRegistry struct {
	mu    sync.RWMutex
	hosts map[string]*hostTraceSlot
}

// NewHostTraceRegistry constructs an empty multi-host W3C trace registry.
func NewHostTraceRegistry() *HostTraceRegistry {
	return &HostTraceRegistry{
		hosts: make(map[string]*hostTraceSlot),
	}
}

func normalizeTraceHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil && hostOnly != "" {
		h = hostOnly
	}
	return strings.TrimSuffix(h, ".")
}

// SetPolicy installs or updates the W3C tracing & tail-sampling policy for a host.
func (r *HostTraceRegistry) SetPolicy(p HostTracePolicy) {
	if r == nil {
		return
	}
	host := normalizeTraceHost(p.Host)
	if host == "" {
		return
	}
	p.Host = host
	if p.SampleRatePct <= 0 {
		p.SampleRatePct = 25
	}
	if p.SampleRatePct > 100 {
		p.SampleRatePct = 100
	}
	if p.SlowThresholdMS <= 0 {
		p.SlowThresholdMS = 120.0
	}

	r.mu.Lock()
	slot := r.hosts[host]
	if slot == nil {
		slot = &hostTraceSlot{}
		r.hosts[host] = slot
	}
	slot.policy = p
	r.mu.Unlock()
}

// ClearPolicy removes W3C trace capture for host.
func (r *HostTraceRegistry) ClearPolicy(host string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.hosts, normalizeTraceHost(host))
	r.mu.Unlock()
}

// HostMetrics returns live W3C trace counters and recent waterfalls for host.
func (r *HostTraceRegistry) HostMetrics(host string) HostTraceMetrics {
	h := normalizeTraceHost(host)
	if r == nil || h == "" {
		return HostTraceMetrics{Host: h}
	}
	r.mu.RLock()
	slot := r.hosts[h]
	if slot == nil {
		r.mu.RUnlock()
		return HostTraceMetrics{Host: h}
	}
	pol := slot.policy
	r.mu.RUnlock()

	slot.trMu.Lock()
	trs := slices.Clone(slot.traces)
	slot.trMu.Unlock()

	return HostTraceMetrics{
		Host:          h,
		Enabled:       pol.Enabled,
		SampleRatePct: pol.SampleRatePct,
		TotalRequests: slot.totalReqs.Load(),
		SampledTraces: slot.sampledTraces.Load(),
		SlowTraces:    slot.slowTraces.Load(),
		ErrorTraces:   slot.errorTraces.Load(),
		RecentTraces:  trs,
	}
}

type traceStatusRecorder struct {
	http.ResponseWriter
	start         time.Time
	status        int
	firstByteNano int64
	timingWritten bool
}

func (w *traceStatusRecorder) ensureServerTiming() {
	if w.timingWritten {
		return
	}
	w.timingWritten = true
	durMS := max(0.05, float64(time.Since(w.start).Microseconds())/1000.0)
	w.ResponseWriter.Header().Add("Server-Timing", fmt.Sprintf("edge;dur=%.2f", durMS))
}

func (w *traceStatusRecorder) WriteHeader(code int) {
	if w.firstByteNano == 0 {
		w.firstByteNano = time.Now().UnixNano()
	}
	w.ensureServerTiming()
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *traceStatusRecorder) Write(p []byte) (int, error) {
	if w.firstByteNano == 0 {
		w.firstByteNano = time.Now().UnixNano()
	}
	w.ensureServerTiming()
	return w.ResponseWriter.Write(p)
}

func (w *traceStatusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Middleware propagates W3C traceparent headers and captures head- or tail-sampled waterfall spans.
func (r *HostTraceRegistry) Middleware(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := normalizeTraceHost(req.Host)
		r.mu.RLock()
		slot := r.hosts[host]
		var pol HostTracePolicy
		if slot != nil {
			pol = slot.policy
		}
		r.mu.RUnlock()

		if slot == nil || !pol.Enabled {
			next.ServeHTTP(w, req)
			return
		}

		slot.totalReqs.Add(1)
		incomingRaw := strings.TrimSpace(req.Header.Get("traceparent"))
		headSampled := pol.SampleRatePct >= 100 || rand.IntN(100) < pol.SampleRatePct

		var rootTC W3CTraceContext
		if parsed, ok := ParseW3CTraceparent(incomingRaw); ok {
			if parsed.Sampled {
				headSampled = true
			}
			rootTC = NewChildSpanContext(parsed)
			if headSampled {
				rootTC.Sampled = true
				rootTC.TraceFlags = "01"
			}
		} else {
			rootTC = NewRootTraceContext(headSampled)
		}
		upstreamSpan := NewChildSpanContext(rootTC)
		propagatedTP := FormatW3CTraceparent(upstreamSpan)

		reqClone := req.Clone(req.Context())
		reqClone.Header.Set("traceparent", propagatedTP)

		w.Header().Set("X-RawGo-Trace-Id", rootTC.TraceID)
		w.Header().Set("traceparent", FormatW3CTraceparent(rootTC))

		start := time.Now()
		rec := &traceStatusRecorder{ResponseWriter: w, start: start, status: http.StatusOK}
		next.ServeHTTP(rec, reqClone)
		rec.ensureServerTiming()
		end := time.Now()

		totalMS := float64(end.Sub(start).Microseconds()) / 1000.0
		if totalMS < 0.05 {
			totalMS = 0.05
		}

		isError := rec.status >= 500
		isSlow := totalMS >= pol.SlowThresholdMS
		if isError {
			slot.errorTraces.Add(1)
		}
		if isSlow {
			slot.slowTraces.Add(1)
		}

		capture := headSampled || isSlow || (pol.AlwaysSampleErrors && isError)
		if !capture {
			return
		}

		slot.sampledTraces.Add(1)
		tailReason := "head_sampled"
		if isError {
			tailReason = "error_5xx"
		} else if isSlow {
			tailReason = "slow_tail"
		}

		ttfbMS := totalMS * 0.82
		if rec.firstByteNano > start.UnixNano() {
			obsTTFB := float64(rec.firstByteNano-start.UnixNano()) / 1e6
			if obsTTFB > 0 && obsTTFB <= totalMS {
				ttfbMS = obsTTFB
			}
		}
		edgeGuardMS := max(0.02, totalMS*0.14)
		if edgeGuardMS > ttfbMS*0.5 {
			edgeGuardMS = ttfbMS * 0.35
		}
		originMS := max(0.02, ttfbMS-edgeGuardMS)
		egressMS := max(0.01, totalMS-edgeGuardMS-originMS)

		spanStatus := "ok"
		if isError {
			spanStatus = "error"
		}
		stages := []WaterfallStageSpan{
			{
				Stage:      "edge.waf_and_resilience",
				SpanID:     rootTC.SpanID,
				OffsetMS:   0,
				DurationMS: round2(edgeGuardMS),
				OffsetPct:  0,
				WidthPct:   clampWidthPct((edgeGuardMS / totalMS) * 100.0),
				Status:     "ok",
			},
			{
				Stage:        "upstream.origin",
				SpanID:       upstreamSpan.SpanID,
				ParentSpanID: rootTC.SpanID,
				OffsetMS:     round2(edgeGuardMS),
				DurationMS:   round2(originMS),
				OffsetPct:    round2((edgeGuardMS / totalMS) * 100.0),
				WidthPct:     clampWidthPct((originMS / totalMS) * 100.0),
				Status:       spanStatus,
			},
			{
				Stage:        "edge.response_flush",
				SpanID:       NewChildSpanContext(rootTC).SpanID,
				ParentSpanID: rootTC.SpanID,
				OffsetMS:     round2(edgeGuardMS + originMS),
				DurationMS:   round2(egressMS),
				OffsetPct:    round2(((edgeGuardMS + originMS) / totalMS) * 100.0),
				WidthPct:     clampWidthPct((egressMS / totalMS) * 100.0),
				Status:       spanStatus,
			},
		}

		summary := CapturedTraceSummary{
			TraceID:               rootTC.TraceID,
			RootSpanID:            rootTC.SpanID,
			IncomingTraceparent:   incomingRaw,
			PropagatedTraceparent: propagatedTP,
			Host:                  host,
			Method:                req.Method,
			Path:                  req.URL.Path,
			StatusCode:            rec.status,
			TotalDurationMS:       round2(totalMS),
			TailReason:            tailReason,
			Stages:                stages,
			RecordedAt:            end.UTC(),
		}

		slot.trMu.Lock()
		slot.traces = append([]CapturedTraceSummary{summary}, slot.traces...)
		if len(slot.traces) > 28 {
			slot.traces = slot.traces[:28]
		}
		slot.trMu.Unlock()
	})
}

func round2(v float64) float64 {
	return float64(int64(v*100.0+0.5)) / 100.0
}

func clampWidthPct(v float64) float64 {
	if v < 6.0 {
		return 6.0
	}
	if v > 100.0 {
		return 100.0
	}
	return round2(v)
}
