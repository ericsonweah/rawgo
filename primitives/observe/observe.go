// Package observe provides structured logging with automatic secret redaction,
// request correlation IDs, in-process metrics (counters, gauges, histograms),
// and health/readiness probes using only the Go standard library.
package observe

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RedactedMask is emitted in place of sensitive attribute values.
const RedactedMask = "[REDACTED]"

type ctxKey int

const (
	correlationIDKey ctxKey = 1
	traceContextKey  ctxKey = 2
)

// TraceContext holds W3C Trace Context (traceparent) identifiers for distributed tracing.
type TraceContext struct {
	TraceID      string `json:"trace_id"`
	SpanID       string `json:"span_id"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	Flags        string `json:"flags"`
}

// Traceparent formats TraceContext as a standard W3C traceparent header value ("00-<trace_id>-<span_id>-<flags>").
func (tc TraceContext) Traceparent() string {
	flags := tc.Flags
	if len(flags) != 2 {
		flags = "01"
	}
	return "00-" + tc.TraceID + "-" + tc.SpanID + "-" + flags
}

// NewTraceContext generates a new root W3C TraceContext with a 16-byte TraceID and 8-byte SpanID.
func NewTraceContext() TraceContext {
	return TraceContext{
		TraceID: NewCorrelationID(),
		SpanID:  newSpanID(),
		Flags:   "01",
	}
}

func newSpanID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// ParseTraceparent parses an incoming W3C traceparent header ("00-<32hex>-<16hex>-<2hex>")
// and generates a new child SpanID while preserving the upstream TraceID and ParentSpanID.
func ParseTraceparent(header string) (TraceContext, bool) {
	parts := strings.Split(strings.TrimSpace(header), "-")
	if len(parts) != 4 || parts[0] != "00" {
		return TraceContext{}, false
	}
	traceID, parentSpanID, flags := parts[1], parts[2], parts[3]
	if len(traceID) != 32 || !isLowerHexNonZero(traceID) {
		return TraceContext{}, false
	}
	if len(parentSpanID) != 16 || !isLowerHexNonZero(parentSpanID) {
		return TraceContext{}, false
	}
	if len(flags) != 2 || !isLowerHex(flags) {
		return TraceContext{}, false
	}
	return TraceContext{
		TraceID:      traceID,
		SpanID:       newSpanID(),
		ParentSpanID: parentSpanID,
		Flags:        flags,
	}, true
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isLowerHexNonZero(s string) bool {
	if !isLowerHex(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return true
		}
	}
	return false
}

// WithTraceContext attaches a W3C TraceContext to ctx.
func WithTraceContext(ctx context.Context, tc TraceContext) context.Context {
	return context.WithValue(ctx, traceContextKey, tc)
}

// TraceContextFromContext retrieves the W3C TraceContext from ctx if present.
func TraceContextFromContext(ctx context.Context) (TraceContext, bool) {
	if ctx == nil {
		return TraceContext{}, false
	}
	tc, ok := ctx.Value(traceContextKey).(TraceContext)
	return tc, ok && tc.TraceID != ""
}

// WithCorrelationID attaches a correlation ID to ctx.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationIDKey, id)
}

// CorrelationIDFromContext extracts the correlation ID from ctx, or returns "".
func CorrelationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(correlationIDKey).(string); ok {
		return v
	}
	return ""
}

// NewCorrelationID generates a 16-byte (32 hex char) random correlation ID.
func NewCorrelationID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// LogEntry represents a captured structured log record in the diagnostic ring buffer.
type LogEntry struct {
	Time          time.Time         `json:"time"`
	Level         string            `json:"level"`
	Message       string            `json:"message"`
	CorrelationID string            `json:"correlation_id,omitempty"`
	Attrs         map[string]string `json:"attrs,omitempty"`
}

// Logger wraps slog.Logger with a bounded in-memory diagnostic ring buffer and
// automatic redaction of sensitive attribute keys.
type Logger struct {
	slogLogger *slog.Logger
	ring       *logRing
}

type logRing struct {
	mu       sync.RWMutex
	entries  []LogEntry
	capacity int
}

func newLogRing(capacity int) *logRing {
	if capacity <= 0 {
		capacity = 256
	}
	return &logRing{
		entries:  make([]LogEntry, 0, capacity),
		capacity: capacity,
	}
}

func (r *logRing) append(e LogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) >= r.capacity {
		copy(r.entries, r.entries[1:])
		r.entries[len(r.entries)-1] = e
	} else {
		r.entries = append(r.entries, e)
	}
}

func (r *logRing) recent(limit int) []LogEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := len(r.entries)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]LogEntry, limit)
	copy(out, r.entries[n-limit:])
	return out
}

// LoggerOptions configures a new redacting Logger.
type LoggerOptions struct {
	Writer          io.Writer
	Level           slog.Leveler
	JSONFormat      bool
	RingCapacity    int
	ExtraRedactKeys []string
}

// NewLogger creates a structured Logger that redacts sensitive attributes and
// retains recent entries in a bounded ring buffer.
func NewLogger(opts LoggerOptions) *Logger {
	w := opts.Writer
	if w == nil {
		w = io.Discard
	}
	lvl := opts.Level
	if lvl == nil {
		lvl = slog.LevelInfo
	}
	ring := newLogRing(opts.RingCapacity)
	extra := make([]string, len(opts.ExtraRedactKeys))
	for i, k := range opts.ExtraRedactKeys {
		extra[i] = strings.ToLower(strings.TrimSpace(k))
	}

	replace := func(groups []string, a slog.Attr) slog.Attr {
		return redactAttr(a, extra)
	}
	var base slog.Handler
	hOpts := &slog.HandlerOptions{
		Level:       lvl,
		ReplaceAttr: replace,
	}
	if opts.JSONFormat {
		base = slog.NewJSONHandler(w, hOpts)
	} else {
		base = slog.NewTextHandler(w, hOpts)
	}
	handler := &redactingHandler{
		next:  base,
		ring:  ring,
		extra: extra,
	}
	return &Logger{
		slogLogger: slog.New(handler),
		ring:       ring,
	}
}

// Slog returns the underlying *slog.Logger.
func (l *Logger) Slog() *slog.Logger {
	return l.slogLogger
}

// InfoContext logs an informational message and attaches the context correlation ID if present.
func (l *Logger) InfoContext(ctx context.Context, msg string, args ...any) {
	l.slogLogger.InfoContext(ctx, msg, args...)
}

// WarnContext logs a warning message and attaches the context correlation ID if present.
func (l *Logger) WarnContext(ctx context.Context, msg string, args ...any) {
	l.slogLogger.WarnContext(ctx, msg, args...)
}

// ErrorContext logs an error message and attaches the context correlation ID if present.
func (l *Logger) ErrorContext(ctx context.Context, msg string, args ...any) {
	l.slogLogger.ErrorContext(ctx, msg, args...)
}

// RecentEntries returns up to limit recent redacted log records in chronological order.
func (l *Logger) RecentEntries(limit int) []LogEntry {
	return l.ring.recent(limit)
}

var defaultSensitiveFragments = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"authorization",
	"cookie",
	"set-cookie",
	"api_key",
	"apikey",
	"private_key",
	"credential",
	"dsn",
	"session_id",
	"sessionid",
	"csrf",
	"signing_key",
}

// IsSensitiveAttrKey reports whether key indicates sensitive material that must be redacted.
func IsSensitiveAttrKey(key string, extra []string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, frag := range defaultSensitiveFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	for _, frag := range extra {
		if frag != "" && strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func redactAttr(a slog.Attr, extra []string) slog.Attr {
	val := a.Value.Resolve()
	if val.Kind() == slog.KindGroup {
		orig := val.Group()
		redacted := make([]slog.Attr, len(orig))
		for i, ga := range orig {
			redacted[i] = redactAttr(ga, extra)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(redacted...)}
	}
	if IsSensitiveAttrKey(a.Key, extra) {
		return slog.String(a.Key, RedactedMask)
	}
	return slog.Attr{Key: a.Key, Value: val}
}

type prefixedAttr struct {
	prefix string
	attr   slog.Attr
}

type redactingHandler struct {
	next        slog.Handler
	ring        *logRing
	extra       []string
	preAttrs    []prefixedAttr
	groupPrefix string
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	corrID := CorrelationIDFromContext(ctx)
	cloned := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)

	attrsMap := make(map[string]string)
	for _, pa := range h.preAttrs {
		collectFlatAttr(pa.prefix, pa.attr, attrsMap)
	}
	r.Attrs(func(a slog.Attr) bool {
		ra := redactAttr(a, h.extra)
		collectFlatAttr(h.groupPrefix, ra, attrsMap)
		cloned.AddAttrs(ra)
		return true
	})
	if corrID != "" {
		if _, exists := attrsMap["correlation_id"]; !exists {
			attrsMap["correlation_id"] = corrID
			cloned.AddAttrs(slog.String("correlation_id", corrID))
		}
	}
	if tc, ok := TraceContextFromContext(ctx); ok {
		if _, exists := attrsMap["trace_id"]; !exists {
			attrsMap["trace_id"] = tc.TraceID
			cloned.AddAttrs(slog.String("trace_id", tc.TraceID))
		}
		if _, exists := attrsMap["span_id"]; !exists {
			attrsMap["span_id"] = tc.SpanID
			cloned.AddAttrs(slog.String("span_id", tc.SpanID))
		}
	}

	if h.ring != nil {
		h.ring.append(LogEntry{
			Time:          r.Time,
			Level:         r.Level.String(),
			Message:       r.Message,
			CorrelationID: corrID,
			Attrs:         attrsMap,
		})
	}
	return h.next.Handle(ctx, cloned)
}

func collectFlatAttr(prefix string, a slog.Attr, dst map[string]string) {
	key := a.Key
	if prefix != "" && key != "" {
		key = prefix + "." + key
	}
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		for _, sub := range v.Group() {
			collectFlatAttr(key, sub, dst)
		}
		return
	}
	if key != "" {
		dst[key] = v.String()
	}
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, len(attrs))
	combined := make([]prefixedAttr, 0, len(h.preAttrs)+len(attrs))
	combined = append(combined, h.preAttrs...)
	for i, a := range attrs {
		ra := redactAttr(a, h.extra)
		redacted[i] = ra
		combined = append(combined, prefixedAttr{prefix: h.groupPrefix, attr: ra})
	}
	return &redactingHandler{
		next:        h.next.WithAttrs(redacted),
		ring:        h.ring,
		extra:       h.extra,
		preAttrs:    combined,
		groupPrefix: h.groupPrefix,
	}
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	gp := name
	if h.groupPrefix != "" {
		gp = h.groupPrefix + "." + name
	}
	return &redactingHandler{
		next:        h.next.WithGroup(name),
		ring:        h.ring,
		extra:       h.extra,
		preAttrs:    h.preAttrs,
		groupPrefix: gp,
	}
}

// Counter is an atomic monotonically increasing counter metric.
type Counter struct {
	val atomic.Int64
}

// Inc increments the counter by 1.
func (c *Counter) Inc() { c.val.Add(1) }

// Add adds delta to the counter (ignored if delta < 0).
func (c *Counter) Add(delta int64) {
	if delta > 0 {
		c.val.Add(delta)
	}
}

// Value returns the current counter value.
func (c *Counter) Value() int64 { return c.val.Load() }

// Gauge is an atomic signed integer gauge metric.
type Gauge struct {
	val atomic.Int64
}

// Set sets the gauge value.
func (g *Gauge) Set(v int64) { g.val.Store(v) }

// Inc increments the gauge by 1.
func (g *Gauge) Inc() { g.val.Add(1) }

// Dec decrements the gauge by 1.
func (g *Gauge) Dec() { g.val.Add(-1) }

// Value returns the current gauge value.
func (g *Gauge) Value() int64 { return g.val.Load() }

// Histogram records value distributions across fixed upper-bound buckets (in milliseconds).
type Histogram struct {
	mu      sync.Mutex
	bounds  []float64
	buckets []int64
	count   int64
	sum     float64
	min     float64
	max     float64
}

// HistogramSnapshot is a point-in-time read of a Histogram.
type HistogramSnapshot struct {
	Count   int64            `json:"count"`
	Sum     float64          `json:"sum"`
	Min     float64          `json:"min"`
	Max     float64          `json:"max"`
	Buckets map[string]int64 `json:"buckets"`
}

func newHistogram(bounds []float64) *Histogram {
	if len(bounds) == 0 {
		bounds = []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 5000}
	}
	sorted := make([]float64, len(bounds))
	copy(sorted, bounds)
	sort.Float64s(sorted)
	return &Histogram{
		bounds:  sorted,
		buckets: make([]int64, len(sorted)+1),
	}
}

// Observe records a sample value in the histogram.
func (h *Histogram) Observe(v float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count == 0 || v < h.min {
		h.min = v
	}
	if h.count == 0 || v > h.max {
		h.max = v
	}
	h.count++
	h.sum += v
	placed := false
	for i, b := range h.bounds {
		if v <= b {
			h.buckets[i]++
			placed = true
			break
		}
	}
	if !placed {
		h.buckets[len(h.bounds)]++
	}
}

// Snapshot returns a thread-safe snapshot of the histogram.
func (h *Histogram) Snapshot() HistogramSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	bmap := make(map[string]int64, len(h.bounds)+1)
	for i, b := range h.bounds {
		bmap["le_"+strconv.FormatFloat(b, 'f', -1, 64)] = h.buckets[i]
	}
	bmap["le_inf"] = h.buckets[len(h.bounds)]
	return HistogramSnapshot{
		Count:   h.count,
		Sum:     h.sum,
		Min:     h.min,
		Max:     h.max,
		Buckets: bmap,
	}
}

// MetricsRegistry manages named counters, gauges, and histograms in-process.
type MetricsRegistry struct {
	mu         sync.RWMutex
	counters   map[string]*Counter
	gauges     map[string]*Gauge
	histograms map[string]*Histogram
}

// NewMetricsRegistry creates an empty MetricsRegistry.
func NewMetricsRegistry() *MetricsRegistry {
	return &MetricsRegistry{
		counters:   make(map[string]*Counter),
		gauges:     make(map[string]*Gauge),
		histograms: make(map[string]*Histogram),
	}
}

// Counter gets or creates a named Counter.
func (m *MetricsRegistry) Counter(name string) *Counter {
	m.mu.RLock()
	c, ok := m.counters[name]
	m.mu.RUnlock()
	if ok {
		return c
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok = m.counters[name]; ok {
		return c
	}
	c = &Counter{}
	m.counters[name] = c
	return c
}

// Gauge gets or creates a named Gauge.
func (m *MetricsRegistry) Gauge(name string) *Gauge {
	m.mu.RLock()
	g, ok := m.gauges[name]
	m.mu.RUnlock()
	if ok {
		return g
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if g, ok = m.gauges[name]; ok {
		return g
	}
	g = &Gauge{}
	m.gauges[name] = g
	return g
}

// Histogram gets or creates a named Histogram.
func (m *MetricsRegistry) Histogram(name string, bounds ...float64) *Histogram {
	m.mu.RLock()
	h, ok := m.histograms[name]
	m.mu.RUnlock()
	if ok {
		return h
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h, ok = m.histograms[name]; ok {
		return h
	}
	h = newHistogram(bounds)
	m.histograms[name] = h
	return h
}

// MetricsSnapshot represents a point-in-time snapshot of all registered metrics.
type MetricsSnapshot struct {
	Counters   map[string]int64             `json:"counters"`
	Gauges     map[string]int64             `json:"gauges"`
	Histograms map[string]HistogramSnapshot `json:"histograms"`
}

// Snapshot captures all current metric values.
func (m *MetricsRegistry) Snapshot() MetricsSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap := MetricsSnapshot{
		Counters:   make(map[string]int64, len(m.counters)),
		Gauges:     make(map[string]int64, len(m.gauges)),
		Histograms: make(map[string]HistogramSnapshot, len(m.histograms)),
	}
	for k, c := range m.counters {
		snap.Counters[k] = c.Value()
	}
	for k, g := range m.gauges {
		snap.Gauges[k] = g.Value()
	}
	for k, h := range m.histograms {
		snap.Histograms[k] = h.Snapshot()
	}
	return snap
}

// CollectRuntimeMetrics samples Go runtime goroutine and memory statistics into the registry's gauges.
func (m *MetricsRegistry) CollectRuntimeMetrics() {
	m.Gauge("go_goroutines").Set(int64(runtime.NumGoroutine()))
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m.Gauge("go_memory_heap_alloc_bytes").Set(int64(ms.HeapAlloc))
	m.Gauge("go_memory_sys_bytes").Set(int64(ms.Sys))
	m.Gauge("go_gc_cycles_total").Set(int64(ms.NumGC))
}

// PrometheusText renders all registered counters, gauges, histograms, and Go runtime metrics
// in standard Prometheus / OpenMetrics text exposition format.
func (m *MetricsRegistry) PrometheusText() string {
	m.CollectRuntimeMetrics()

	m.mu.RLock()
	defer m.mu.RUnlock()

	var sb strings.Builder

	counterNames := make([]string, 0, len(m.counters))
	for k := range m.counters {
		counterNames = append(counterNames, k)
	}
	sort.Strings(counterNames)
	for _, name := range counterNames {
		val := m.counters[name].Value()
		fmt.Fprintf(&sb, "# TYPE %s counter\n%s %d\n", name, name, val)
	}

	gaugeNames := make([]string, 0, len(m.gauges))
	for k := range m.gauges {
		gaugeNames = append(gaugeNames, k)
	}
	sort.Strings(gaugeNames)
	for _, name := range gaugeNames {
		val := m.gauges[name].Value()
		fmt.Fprintf(&sb, "# TYPE %s gauge\n%s %d\n", name, name, val)
	}

	histNames := make([]string, 0, len(m.histograms))
	for k := range m.histograms {
		histNames = append(histNames, k)
	}
	sort.Strings(histNames)
	for _, name := range histNames {
		h := m.histograms[name]
		h.mu.Lock()
		fmt.Fprintf(&sb, "# TYPE %s histogram\n", name)
		var cumulative int64
		for i, b := range h.bounds {
			cumulative += h.buckets[i]
			fmt.Fprintf(&sb, "%s_bucket{le=%q} %d\n", name, strconv.FormatFloat(b, 'f', -1, 64), cumulative)
		}
		cumulative += h.buckets[len(h.bounds)]
		fmt.Fprintf(&sb, "%s_bucket{le=\"+Inf\"} %d\n", name, cumulative)
		fmt.Fprintf(&sb, "%s_sum %s\n", name, strconv.FormatFloat(h.sum, 'f', -1, 64))
		fmt.Fprintf(&sb, "%s_count %d\n", name, h.count)
		h.mu.Unlock()
	}

	return sb.String()
}

// Handler returns an http.Handler that serves Prometheus text format when requested via
// `?format=prometheus` or `Accept: text/plain`, and JSON MetricsSnapshot otherwise.
func (m *MetricsRegistry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.CollectRuntimeMetrics()
		w.Header().Set("Cache-Control", "no-store")
		accept := r.Header.Get("Accept")
		if r.URL.Query().Get("format") == "prometheus" || strings.Contains(accept, "text/plain") || strings.Contains(accept, "application/openmetrics-text") {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			_, _ = io.WriteString(w, m.PrometheusText())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(m.Snapshot())
	})
}

// CheckFunc is a health or readiness probe function.
type CheckFunc func(ctx context.Context) error

// HealthReport represents the aggregated outcome of all registered health checks.
type HealthReport struct {
	Status     string            `json:"status"`
	Components map[string]string `json:"components"`
	Timestamp  time.Time         `json:"timestamp"`
}

// HealthChecker coordinates named health checks with bounded timeouts.
type HealthChecker struct {
	mu      sync.RWMutex
	checks  map[string]CheckFunc
	timeout time.Duration
}

// NewHealthChecker creates a HealthChecker with a per-check timeout (defaults to 2s).
func NewHealthChecker(timeout time.Duration) *HealthChecker {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &HealthChecker{
		checks:  make(map[string]CheckFunc),
		timeout: timeout,
	}
}

// Register adds or replaces a named health check.
func (hc *HealthChecker) Register(name string, fn CheckFunc) {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	hc.checks[name] = fn
}

// Run executes all registered checks and returns a HealthReport and overall healthy boolean.
func (hc *HealthChecker) Run(ctx context.Context) (HealthReport, bool) {
	hc.mu.RLock()
	checks := make(map[string]CheckFunc, len(hc.checks))
	for k, v := range hc.checks {
		checks[k] = v
	}
	timeout := hc.timeout
	hc.mu.RUnlock()

	report := HealthReport{
		Status:     "ok",
		Components: make(map[string]string, len(checks)),
		Timestamp:  time.Now().UTC(),
	}
	healthy := true
	for name, fn := range checks {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		err := fn(cctx)
		cancel()
		if err != nil {
			healthy = false
			report.Status = "degraded"
			report.Components[name] = "unhealthy"
		} else {
			report.Components[name] = "ok"
		}
	}
	return report, healthy
}

// Handler returns an http.Handler that responds with 200 OK if all checks pass,
// or 503 Service Unavailable if any check fails. Detailed error strings are not
// echoed in the public response body to prevent leaking connection strings.
func (hc *HealthChecker) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report, ok := hc.Run(r.Context())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		_ = json.NewEncoder(w).Encode(report)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	n, err := sr.ResponseWriter.Write(b)
	sr.bytes += n
	return n, err
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

// HTTPMiddleware attaches a correlation ID to each request, sets X-Request-ID on
// the response, records request metrics in registry (if non-nil), and logs request
// completion to logger (if non-nil) without logging sensitive headers or query values.
func HTTPMiddleware(logger *Logger, registry *MetricsRegistry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			corrID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
			if corrID == "" || len(corrID) > 64 || strings.ContainsAny(corrID, "\r\n\t ") {
				corrID = NewCorrelationID()
			}
			tc, hasParent := ParseTraceparent(r.Header.Get("traceparent"))
			if !hasParent {
				tc = NewTraceContext()
				if len(corrID) == 32 && isLowerHexNonZero(corrID) {
					tc.TraceID = corrID
				}
			}
			ctx := WithCorrelationID(r.Context(), corrID)
			ctx = WithTraceContext(ctx, tc)
			w.Header().Set("X-Request-ID", corrID)
			w.Header().Set("traceparent", tc.Traceparent())

			if registry != nil {
				registry.Gauge("http_in_flight_requests").Inc()
				defer registry.Gauge("http_in_flight_requests").Dec()
			}

			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r.WithContext(ctx))

			durMs := float64(time.Since(start).Microseconds()) / 1000.0
			if registry != nil {
				registry.Counter("http_requests_total").Inc()
				if rec.status >= 500 {
					registry.Counter("http_requests_5xx_total").Inc()
				} else if rec.status >= 400 {
					registry.Counter("http_requests_4xx_total").Inc()
				} else {
					registry.Counter("http_requests_2xx_3xx_total").Inc()
				}
				registry.Histogram("http_request_duration_ms").Observe(durMs)
			}

			if logger != nil {
				attrs := []any{
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Int("status", rec.status),
					slog.Int("bytes", rec.bytes),
					slog.Float64("duration_ms", durMs),
				}
				if rec.status >= 500 {
					logger.ErrorContext(ctx, "http request failed", attrs...)
				} else if rec.status >= 400 {
					logger.WarnContext(ctx, "http client error", attrs...)
				} else {
					logger.InfoContext(ctx, "http request completed", attrs...)
				}
			}
		})
	}
}
