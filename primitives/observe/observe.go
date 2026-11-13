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

// LoggerStats summarizes emitted log volume, ring eviction, truncation, and sink write failures.
type LoggerStats struct {
	EmittedTotal          int64 `json:"emitted_total"`
	WriteErrorsTotal      int64 `json:"write_errors_total"`
	TruncatedRecordsTotal int64 `json:"truncated_records_total"`
	RingEvictedTotal      int64 `json:"ring_evicted_total"`
	RingDepth             int   `json:"ring_depth"`
	RingCapacity          int   `json:"ring_capacity"`
}

// Logger wraps slog.Logger with a bounded O(1) circular diagnostic ring buffer,
// optional record-size guarding, sink error accounting, and automatic redaction
// of sensitive attribute keys.
type Logger struct {
	slogLogger *slog.Logger
	ring       *logRing
	sink       *guardedLogWriter
	emitted    atomic.Int64
}

type logRing struct {
	mu       sync.RWMutex
	entries  []LogEntry
	head     int
	count    int
	capacity int
	evicted  atomic.Int64
}

func newLogRing(capacity int) *logRing {
	if capacity <= 0 {
		capacity = 256
	}
	return &logRing{
		entries:  make([]LogEntry, capacity),
		capacity: capacity,
	}
}

func (r *logRing) append(e LogEntry) {
	r.mu.Lock()
	if r.count < r.capacity {
		idx := (r.head + r.count) % r.capacity
		r.entries[idx] = e
		r.count++
	} else {
		r.entries[r.head] = e
		r.head = (r.head + 1) % r.capacity
		r.evicted.Add(1)
	}
	r.mu.Unlock()
}

func (r *logRing) recent(limit int) []LogEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := r.count
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]LogEntry, limit)
	if limit == 0 {
		return out
	}
	start := (r.head + n - limit) % r.capacity
	if start+limit <= r.capacity {
		copy(out, r.entries[start:start+limit])
	} else {
		first := r.capacity - start
		copy(out, r.entries[start:])
		copy(out[first:], r.entries[:limit-first])
	}
	return out
}

func (r *logRing) depthAndCap() (int, int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.count, r.capacity
}

type guardedLogWriter struct {
	mu               sync.Mutex
	dst              io.Writer
	maxRecordBytes   int
	writeErrors      atomic.Int64
	truncatedRecords atomic.Int64
}

var truncatedSuffix = []byte(" ...[truncated]\n")

func (g *guardedLogWriter) Write(p []byte) (int, error) {
	origLen := len(p)
	toWrite := p
	if g.maxRecordBytes > 0 && len(toWrite) > g.maxRecordBytes {
		g.truncatedRecords.Add(1)
		if g.maxRecordBytes <= len(truncatedSuffix) {
			toWrite = truncatedSuffix[:g.maxRecordBytes]
		} else {
			keep := g.maxRecordBytes - len(truncatedSuffix)
			buf := make([]byte, g.maxRecordBytes)
			copy(buf, p[:keep])
			copy(buf[keep:], truncatedSuffix)
			toWrite = buf
		}
	}
	g.mu.Lock()
	_, err := g.dst.Write(toWrite)
	g.mu.Unlock()
	if err != nil {
		g.writeErrors.Add(1)
		return 0, err
	}
	return origLen, nil
}

// LoggerOptions configures a new redacting Logger.
type LoggerOptions struct {
	Writer          io.Writer
	Level           slog.Leveler
	JSONFormat      bool
	RingCapacity    int
	MaxRecordBytes  int
	ExtraRedactKeys []string
}

// NewLogger creates a structured Logger that redacts sensitive attributes and
// retains recent entries in a bounded O(1) circular ring buffer.
func NewLogger(opts LoggerOptions) *Logger {
	w := opts.Writer
	if w == nil {
		w = io.Discard
	}
	sink := &guardedLogWriter{
		dst:            w,
		maxRecordBytes: opts.MaxRecordBytes,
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
		base = slog.NewJSONHandler(sink, hOpts)
	} else {
		base = slog.NewTextHandler(sink, hOpts)
	}
	logger := &Logger{
		ring: ring,
		sink: sink,
	}
	handler := &redactingHandler{
		next:    base,
		ring:    ring,
		extra:   extra,
		emitted: &logger.emitted,
	}
	logger.slogLogger = slog.New(handler)
	return logger
}

// Stats returns operational counters for the logger's sink and ring buffer.
func (l *Logger) Stats() LoggerStats {
	depth, capN := l.ring.depthAndCap()
	var writeErrs, trunc int64
	if l.sink != nil {
		writeErrs = l.sink.writeErrors.Load()
		trunc = l.sink.truncatedRecords.Load()
	}
	return LoggerStats{
		EmittedTotal:          l.emitted.Load(),
		WriteErrorsTotal:      writeErrs,
		TruncatedRecordsTotal: trunc,
		RingEvictedTotal:      l.ring.evicted.Load(),
		RingDepth:             depth,
		RingCapacity:          capN,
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
	emitted     *atomic.Int64
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	if h.emitted != nil {
		h.emitted.Add(1)
	}
	corrID := CorrelationIDFromContext(ctx)
	cloned := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)

	attrsMap := make(map[string]string, len(h.preAttrs)+r.NumAttrs()+3)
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
		emitted:     h.emitted,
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
		emitted:     h.emitted,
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

const histogramSampleWindow = 1024

// Histogram records value distributions across fixed upper-bound buckets (in milliseconds)
// and maintains a fixed-size circular window for p50/p95/p99 tail percentile calculation.
type Histogram struct {
	mu         sync.Mutex
	bounds     []float64
	buckets    []int64
	samples    [histogramSampleWindow]float64
	sampleHead int
	sampleLen  int
	count      int64
	sum        float64
	min        float64
	max        float64
}

// HistogramSnapshot is a point-in-time read of a Histogram including tail percentiles.
type HistogramSnapshot struct {
	Count   int64            `json:"count"`
	Sum     float64          `json:"sum"`
	Min     float64          `json:"min"`
	Max     float64          `json:"max"`
	P50     float64          `json:"p50"`
	P95     float64          `json:"p95"`
	P99     float64          `json:"p99"`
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

// Observe records a sample value in the histogram with zero heap allocations.
func (h *Histogram) Observe(v float64) {
	h.mu.Lock()
	if h.count == 0 || v < h.min {
		h.min = v
	}
	if h.count == 0 || v > h.max {
		h.max = v
	}
	h.count++
	h.sum += v
	if h.sampleLen < histogramSampleWindow {
		h.samples[(h.sampleHead+h.sampleLen)%histogramSampleWindow] = v
		h.sampleLen++
	} else {
		h.samples[h.sampleHead] = v
		h.sampleHead = (h.sampleHead + 1) % histogramSampleWindow
	}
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
	h.mu.Unlock()
}

func quantileSorted(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(pos)
	hi := lo + 1
	if hi >= len(sorted) {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func (h *Histogram) percentilesLocked() (p50, p95, p99 float64) {
	if h.sampleLen == 0 {
		return 0, 0, 0
	}
	window := make([]float64, h.sampleLen)
	copy(window, h.samples[:h.sampleLen])
	sort.Float64s(window)
	return quantileSorted(window, 0.50), quantileSorted(window, 0.95), quantileSorted(window, 0.99)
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
	p50, p95, p99 := h.percentilesLocked()
	return HistogramSnapshot{
		Count:   h.count,
		Sum:     h.sum,
		Min:     h.min,
		Max:     h.max,
		P50:     p50,
		P95:     p95,
		P99:     p99,
		Buckets: bmap,
	}
}

// MetricsOptions configures series cardinality limits on a MetricsRegistry.
type MetricsOptions struct {
	// MaxSeries bounds the maximum distinct Counter + Gauge + Histogram names stored.
	// Zero or negative means unbounded. When exceeded, unseen series route to shared
	// overflow sinks and increment OverflowSeriesTotal() rather than growing heap maps.
	MaxSeries int
}

// MetricsRegistry manages named counters, gauges, and histograms in-process
// with optional cardinality protection.
type MetricsRegistry struct {
	mu                sync.RWMutex
	maxSeries         int
	counters          map[string]*Counter
	gauges            map[string]*Gauge
	histograms        map[string]*Histogram
	overflowSeries    atomic.Int64
	overflowCounter   *Counter
	overflowGauge     *Gauge
	overflowHistogram *Histogram
}

// NewMetricsRegistry creates an empty MetricsRegistry without a series cap.
func NewMetricsRegistry() *MetricsRegistry {
	return NewBoundedMetricsRegistry(MetricsOptions{})
}

// NewBoundedMetricsRegistry creates a MetricsRegistry enforcing opts.MaxSeries when > 0.
func NewBoundedMetricsRegistry(opts MetricsOptions) *MetricsRegistry {
	return &MetricsRegistry{
		maxSeries:         opts.MaxSeries,
		counters:          make(map[string]*Counter),
		gauges:            make(map[string]*Gauge),
		histograms:        make(map[string]*Histogram),
		overflowCounter:   &Counter{},
		overflowGauge:     &Gauge{},
		overflowHistogram: newHistogram(nil),
	}
}

// SetMaxSeries updates the maximum distinct series bound (0 disables the cap).
func (m *MetricsRegistry) SetMaxSeries(maxSeries int) {
	m.mu.Lock()
	m.maxSeries = maxSeries
	m.mu.Unlock()
}

func isSystemRuntimeGauge(name string) bool {
	switch name {
	case "go_goroutines", "go_memory_heap_alloc_bytes", "go_memory_sys_bytes", "go_gc_cycles_total":
		return true
	default:
		return false
	}
}

func (m *MetricsRegistry) userSeriesCountLocked() int {
	sysCount := 0
	for k := range m.gauges {
		if isSystemRuntimeGauge(k) {
			sysCount++
		}
	}
	return len(m.counters) + (len(m.gauges) - sysCount) + len(m.histograms)
}

// SeriesCount returns the number of distinct registered user metric series across counters, gauges, and histograms.
func (m *MetricsRegistry) SeriesCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.userSeriesCountLocked()
}

// OverflowSeriesTotal returns the count of metric lookups rejected due to MaxSeries cardinality limits.
func (m *MetricsRegistry) OverflowSeriesTotal() int64 {
	return m.overflowSeries.Load()
}

func (m *MetricsRegistry) canAllocateSeriesLocked() bool {
	if m.maxSeries <= 0 {
		return true
	}
	return m.userSeriesCountLocked() < m.maxSeries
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
	if !m.canAllocateSeriesLocked() {
		m.overflowSeries.Add(1)
		if m.overflowCounter == nil {
			m.overflowCounter = &Counter{}
		}
		return m.overflowCounter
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
	if !isSystemRuntimeGauge(name) && !m.canAllocateSeriesLocked() {
		m.overflowSeries.Add(1)
		if m.overflowGauge == nil {
			m.overflowGauge = &Gauge{}
		}
		return m.overflowGauge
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
	if !m.canAllocateSeriesLocked() {
		m.overflowSeries.Add(1)
		if m.overflowHistogram == nil {
			m.overflowHistogram = newHistogram(bounds)
		}
		return m.overflowHistogram
	}
	h = newHistogram(bounds)
	m.histograms[name] = h
	return h
}

// MetricsSnapshot represents a point-in-time snapshot of all registered metrics.
type MetricsSnapshot struct {
	Counters            map[string]int64             `json:"counters"`
	Gauges              map[string]int64             `json:"gauges"`
	Histograms          map[string]HistogramSnapshot `json:"histograms"`
	OverflowSeriesTotal int64                        `json:"overflow_series_total,omitempty"`
}

// Snapshot captures all current metric values.
func (m *MetricsRegistry) Snapshot() MetricsSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap := MetricsSnapshot{
		Counters:            make(map[string]int64, len(m.counters)),
		Gauges:              make(map[string]int64, len(m.gauges)),
		Histograms:          make(map[string]HistogramSnapshot, len(m.histograms)),
		OverflowSeriesTotal: m.overflowSeries.Load(),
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
	if overflow := m.overflowSeries.Load(); overflow > 0 || m.maxSeries > 0 {
		fmt.Fprintf(&sb, "# TYPE observe_metrics_overflow_series_total counter\nobserve_metrics_overflow_series_total %d\n", overflow)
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
		p50, p95, p99 := h.percentilesLocked()
		fmt.Fprintf(&sb, "# TYPE %s_quantile gauge\n", name)
		fmt.Fprintf(&sb, "%s_quantile{quantile=\"0.5\"} %s\n", name, strconv.FormatFloat(p50, 'f', -1, 64))
		fmt.Fprintf(&sb, "%s_quantile{quantile=\"0.95\"} %s\n", name, strconv.FormatFloat(p95, 'f', -1, 64))
		fmt.Fprintf(&sb, "%s_quantile{quantile=\"0.99\"} %s\n", name, strconv.FormatFloat(p99, 'f', -1, 64))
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

// HealthReport represents the aggregated outcome of health, liveness, or readiness checks.
type HealthReport struct {
	Status     string            `json:"status"`
	Draining   bool              `json:"draining,omitempty"`
	DurationMs float64           `json:"duration_ms,omitempty"`
	Components map[string]string `json:"components"`
	Timestamp  time.Time         `json:"timestamp"`
}

// HealthChecker coordinates concurrent named liveness, readiness, and general health checks
// with bounded per-check timeouts and zero-downtime cloud drain state.
type HealthChecker struct {
	mu        sync.RWMutex
	checks    map[string]CheckFunc
	liveness  map[string]CheckFunc
	readiness map[string]CheckFunc
	timeout   time.Duration
	draining  atomic.Bool
}

// NewHealthChecker creates a HealthChecker with a per-check timeout (defaults to 2s).
func NewHealthChecker(timeout time.Duration) *HealthChecker {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &HealthChecker{
		checks:    make(map[string]CheckFunc),
		liveness:  make(map[string]CheckFunc),
		readiness: make(map[string]CheckFunc),
		timeout:   timeout,
	}
}

// Register adds or replaces a named check included in general health (/healthz) and readiness (/readyz) runs.
func (hc *HealthChecker) Register(name string, fn CheckFunc) {
	if fn == nil {
		return
	}
	hc.mu.Lock()
	hc.checks[name] = fn
	hc.mu.Unlock()
}

// RegisterLiveness adds or replaces a liveness-only probe evaluated by RunLiveness (/livez) and Run (/healthz).
// Liveness probes should check local process responsiveness rather than upstream dependencies.
func (hc *HealthChecker) RegisterLiveness(name string, fn CheckFunc) {
	if fn == nil {
		return
	}
	hc.mu.Lock()
	hc.liveness[name] = fn
	hc.mu.Unlock()
}

// RegisterReadiness adds or replaces a readiness probe evaluated by RunReadiness (/readyz) and Run (/healthz).
func (hc *HealthChecker) RegisterReadiness(name string, fn CheckFunc) {
	if fn == nil {
		return
	}
	hc.mu.Lock()
	hc.readiness[name] = fn
	hc.mu.Unlock()
}

// SetDraining marks or clears graceful-shutdown draining state.
// While draining, RunReadiness returns false ("draining", HTTP 503) so load balancers stop sending new traffic,
// while RunLiveness remains healthy so orchestrators do not prematurely kill in-flight requests.
func (hc *HealthChecker) SetDraining(draining bool) {
	hc.draining.Store(draining)
}

// IsDraining reports whether the checker is currently in graceful-drain mode.
func (hc *HealthChecker) IsDraining() bool {
	return hc.draining.Load()
}

type namedProbe struct {
	name string
	fn   CheckFunc
}

func runSingleProbeSafe(ctx context.Context, timeout time.Duration, fn CheckFunc) (err error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("probe panic")
		}
	}()
	return fn(cctx)
}

func executeProbesConcurrently(ctx context.Context, timeout time.Duration, probes []namedProbe, draining bool, failOnDrain bool) (HealthReport, bool) {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	report := HealthReport{
		Status:     "ok",
		Draining:   draining,
		Components: make(map[string]string, len(probes)+1),
		Timestamp:  start.UTC(),
	}
	healthy := true
	if draining && failOnDrain {
		healthy = false
		report.Status = "draining"
		report.Components["lifecycle"] = "draining"
	}

	if len(probes) == 1 {
		p := probes[0]
		if err := runSingleProbeSafe(ctx, timeout, p.fn); err != nil {
			healthy = false
			if report.Status == "ok" {
				report.Status = "degraded"
			}
			report.Components[p.name] = "unhealthy"
		} else {
			report.Components[p.name] = "ok"
		}
	} else if len(probes) > 1 {
		errs := make([]error, len(probes))
		var wg sync.WaitGroup
		wg.Add(len(probes))
		for i, p := range probes {
			i, p := i, p
			go func() {
				defer wg.Done()
				errs[i] = runSingleProbeSafe(ctx, timeout, p.fn)
			}()
		}
		wg.Wait()
		for i, p := range probes {
			if errs[i] != nil {
				healthy = false
				if report.Status == "ok" {
					report.Status = "degraded"
				}
				report.Components[p.name] = "unhealthy"
			} else {
				report.Components[p.name] = "ok"
			}
		}
	}

	report.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return report, healthy
}

// Run executes all registered general, liveness, and readiness checks concurrently.
func (hc *HealthChecker) Run(ctx context.Context) (HealthReport, bool) {
	hc.mu.RLock()
	merged := make(map[string]CheckFunc, len(hc.checks)+len(hc.liveness)+len(hc.readiness))
	for k, v := range hc.liveness {
		merged[k] = v
	}
	for k, v := range hc.readiness {
		merged[k] = v
	}
	for k, v := range hc.checks {
		merged[k] = v
	}
	timeout := hc.timeout
	hc.mu.RUnlock()

	probes := make([]namedProbe, 0, len(merged))
	for k, v := range merged {
		probes = append(probes, namedProbe{name: k, fn: v})
	}
	return executeProbesConcurrently(ctx, timeout, probes, hc.draining.Load(), false)
}

// RunLiveness executes only liveness probes concurrently and stays healthy even when draining.
func (hc *HealthChecker) RunLiveness(ctx context.Context) (HealthReport, bool) {
	hc.mu.RLock()
	probes := make([]namedProbe, 0, len(hc.liveness))
	for k, v := range hc.liveness {
		probes = append(probes, namedProbe{name: k, fn: v})
	}
	timeout := hc.timeout
	hc.mu.RUnlock()

	report, ok := executeProbesConcurrently(ctx, timeout, probes, hc.draining.Load(), false)
	if len(probes) == 0 {
		report.Components["process"] = "ok"
	}
	return report, ok
}

// RunReadiness executes readiness and general dependency checks concurrently and fails immediately with "draining" when SetDraining(true) is active.
func (hc *HealthChecker) RunReadiness(ctx context.Context) (HealthReport, bool) {
	hc.mu.RLock()
	merged := make(map[string]CheckFunc, len(hc.checks)+len(hc.readiness))
	for k, v := range hc.checks {
		merged[k] = v
	}
	for k, v := range hc.readiness {
		merged[k] = v
	}
	timeout := hc.timeout
	hc.mu.RUnlock()

	probes := make([]namedProbe, 0, len(merged))
	for k, v := range merged {
		probes = append(probes, namedProbe{name: k, fn: v})
	}
	return executeProbesConcurrently(ctx, timeout, probes, hc.draining.Load(), true)
}

func serveHealthReport(run func(context.Context) (HealthReport, bool)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report, ok := run(r.Context())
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

// Handler returns an http.Handler for /healthz that responds with 200 OK if all checks pass,
// or 503 Service Unavailable if any check fails. Detailed error strings are not echoed.
func (hc *HealthChecker) Handler() http.Handler {
	return serveHealthReport(hc.Run)
}

// LivenessHandler returns an http.Handler for /livez evaluating only liveness probes (unaffected by draining).
func (hc *HealthChecker) LivenessHandler() http.Handler {
	return serveHealthReport(hc.RunLiveness)
}

// ReadinessHandler returns an http.Handler for /readyz evaluating readiness probes and returning 503 while draining.
func (hc *HealthChecker) ReadinessHandler() http.Handler {
	return serveHealthReport(hc.RunReadiness)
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
