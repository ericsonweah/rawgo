package monitor

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type monitorCtxKey int

const (
	ctxKeyCorrelationID monitorCtxKey = iota + 1
	ctxKeyTraceContext
	ctxKeyActiveSpan
)

// SpanKind identifies the role of a span in a distributed trace.
type SpanKind string

const (
	SpanKindServer   SpanKind = "SERVER"
	SpanKindClient   SpanKind = "CLIENT"
	SpanKindInternal SpanKind = "INTERNAL"
	SpanKindProducer SpanKind = "PRODUCER"
	SpanKindConsumer SpanKind = "CONSUMER"
)

// SpanStatus represents the completion outcome of a Span.
type SpanStatus string

const (
	SpanStatusUnset SpanStatus = "UNSET"
	SpanStatusOK    SpanStatus = "OK"
	SpanStatusError SpanStatus = "ERROR"
)

// TraceContext holds W3C Trace Context (traceparent + tracestate) identifiers.
type TraceContext struct {
	TraceID      string `json:"trace_id"`
	SpanID       string `json:"span_id"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	Flags        string `json:"flags"`
	TraceState   string `json:"tracestate,omitempty"`
	Sampled      bool   `json:"sampled"`
}

// Traceparent renders the W3C traceparent header ("00-<32hex>-<16hex>-<2hex>").
func (tc TraceContext) Traceparent() string {
	flags := tc.Flags
	if len(flags) != 2 {
		if tc.Sampled {
			flags = "01"
		} else {
			flags = "00"
		}
	}
	return "00-" + tc.TraceID + "-" + tc.SpanID + "-" + flags
}

// NewTraceContext creates a root W3C TraceContext.
func NewTraceContext(sampled bool) TraceContext {
	flags := "00"
	if sampled {
		flags = "01"
	}
	return TraceContext{
		TraceID: NewTraceID(),
		SpanID:  NewSpanID(),
		Flags:   flags,
		Sampled: sampled,
	}
}

// NewTraceID generates a 16-byte (32-char lowercase hex) identifier.
func NewTraceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.LittleEndian.PutUint64(b[:8], uint64(time.Now().UnixNano()))
		binary.LittleEndian.PutUint64(b[8:], uint64(time.Now().UnixNano()^0x5a5a5a5a5a5a5a5a))
	}
	return hex.EncodeToString(b[:])
}

// NewSpanID generates an 8-byte (16-char lowercase hex) identifier.
func NewSpanID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.LittleEndian.PutUint64(b[:], uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

// ParseTraceparent validates an incoming W3C traceparent header and creates a child SpanID.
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
	flagByte, err := strconv.ParseUint(flags, 16, 8)
	if err != nil {
		return TraceContext{}, false
	}
	sampled := (flagByte & 0x01) == 1
	return TraceContext{
		TraceID:      traceID,
		SpanID:       NewSpanID(),
		ParentSpanID: parentSpanID,
		Flags:        flags,
		Sampled:      sampled,
	}, true
}

// InjectTraceContext writes W3C traceparent and tracestate headers onto an outgoing HTTP header map.
func InjectTraceContext(tc TraceContext, h http.Header) {
	if h == nil || tc.TraceID == "" || tc.SpanID == "" {
		return
	}
	h.Set("traceparent", tc.Traceparent())
	if tc.TraceState != "" {
		h.Set("tracestate", tc.TraceState)
	}
}

// WithTraceContext attaches a TraceContext to ctx.
func WithTraceContext(ctx context.Context, tc TraceContext) context.Context {
	return context.WithValue(ctx, ctxKeyTraceContext, tc)
}

// TraceContextFromContext extracts the active TraceContext from ctx if present.
func TraceContextFromContext(ctx context.Context) (TraceContext, bool) {
	if ctx == nil {
		return TraceContext{}, false
	}
	tc, ok := ctx.Value(ctxKeyTraceContext).(TraceContext)
	return tc, ok && tc.TraceID != ""
}

// WithCorrelationID attaches a request correlation ID to ctx.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyCorrelationID, id)
}

// CorrelationIDFromContext extracts the correlation ID from ctx, or returns "".
func CorrelationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(ctxKeyCorrelationID).(string); ok {
		return id
	}
	return ""
}

// Sampler decides whether a new trace or span should be recorded.
type Sampler interface {
	ShouldSample(traceID string, operation string, hasParent bool, parentSampled bool) bool
}

type samplerFunc func(traceID string, operation string, hasParent bool, parentSampled bool) bool

func (f samplerFunc) ShouldSample(traceID string, operation string, hasParent bool, parentSampled bool) bool {
	return f(traceID, operation, hasParent, parentSampled)
}

// AlwaysSample returns a Sampler that records 100% of traces.
func AlwaysSample() Sampler {
	return samplerFunc(func(_ string, _ string, _ bool, _ bool) bool {
		return true
	})
}

// NeverSample returns a Sampler that records 0% of traces.
func NeverSample() Sampler {
	return samplerFunc(func(_ string, _ string, _ bool, _ bool) bool {
		return false
	})
}

// ProbabilitySampler returns a deterministic trace-ID hash sampler with the given ratio in [0.0, 1.0].
// If a parent trace context is present, it respects the parent's sampling decision.
func ProbabilitySampler(ratio float64) Sampler {
	if ratio <= 0 {
		return NeverSample()
	}
	if ratio >= 1.0 {
		return AlwaysSample()
	}
	threshold := uint64(ratio * float64(^uint64(0)))
	return samplerFunc(func(traceID string, _ string, hasParent bool, parentSampled bool) bool {
		if hasParent {
			return parentSampled
		}
		if len(traceID) >= 16 {
			if v, err := strconv.ParseUint(traceID[:16], 16, 64); err == nil {
				return v <= threshold
			}
		}
		return true
	})
}

// RateLimitingSampler caps sampled root traces to at most maxTracesPerSecond.
func RateLimitingSampler(maxTracesPerSecond int) Sampler {
	if maxTracesPerSecond <= 0 {
		return NeverSample()
	}
	var mu sync.Mutex
	windowStart := time.Now()
	count := 0
	return samplerFunc(func(_ string, _ string, hasParent bool, parentSampled bool) bool {
		if hasParent {
			return parentSampled
		}
		now := time.Now()
		mu.Lock()
		defer mu.Unlock()
		if now.Sub(windowStart) >= time.Second {
			windowStart = now
			count = 0
		}
		if count >= maxTracesPerSecond {
			return false
		}
		count++
		return true
	})
}

// SpanEvent records a timestamped annotation within a Span.
type SpanEvent struct {
	Name       string            `json:"name"`
	Timestamp  time.Time         `json:"timestamp"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// SpanSnapshot is an immutable, redacted record of a completed Span.
type SpanSnapshot struct {
	TraceID      string            `json:"trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	Operation    string            `json:"operation"`
	Kind         SpanKind          `json:"kind"`
	StartTime    time.Time         `json:"start_time"`
	EndTime      time.Time         `json:"end_time"`
	DurationMs   float64           `json:"duration_ms"`
	Status       SpanStatus        `json:"status"`
	ErrorClass   string            `json:"error_class,omitempty"`
	ErrorMessage string            `json:"error_message,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	Events       []SpanEvent       `json:"events,omitempty"`
	Slow         bool              `json:"slow"`
}

// Span represents an active execution span in a trace.
type Span struct {
	mu           sync.Mutex
	tracer       *Tracer
	tc           TraceContext
	operation    string
	kind         SpanKind
	startTime    time.Time
	endTime      time.Time
	status       SpanStatus
	errorClass   string
	errorMessage string
	attrs        map[string]string
	events       []SpanEvent
	ended        bool
}

// TraceContext returns the span's W3C TraceContext.
func (s *Span) TraceContext() TraceContext {
	return s.tc
}

// SetAttribute sets a key-value attribute on the span, automatically redacting sensitive keys.
func (s *Span) SetAttribute(key, value string) {
	if s == nil || !s.tc.Sampled {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if s.attrs == nil {
		s.attrs = make(map[string]string, 4)
	}
	if IsSensitiveKey(key) || looksLikeSecretValue(value) {
		s.attrs[key] = RedactedMask
	} else {
		if len(value) > 256 {
			value = value[:256]
		}
		s.attrs[key] = value
	}
}

// AddEvent appends a bounded SpanEvent annotation to the span.
func (s *Span) AddEvent(name string, attrs map[string]string) {
	if s == nil || !s.tc.Sampled {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || len(s.events) >= 32 {
		return
	}
	s.events = append(s.events, SpanEvent{
		Name:       name,
		Timestamp:  time.Now().UTC(),
		Attributes: RedactMap(attrs),
	})
}

// RecordError marks the span as SpanStatusError and records a sanitized error classification.
func (s *Span) RecordError(err error, errorClass string) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.status = SpanStatusError
	if errorClass == "" {
		errorClass = classifyError(err)
	}
	s.errorClass = errorClass
	msg := err.Error()
	if looksLikeSecretValue(msg) {
		msg = RedactedMask
	} else if len(msg) > 256 {
		msg = msg[:256]
	}
	s.errorMessage = msg
}

// End completes the span, computes its duration, and records it in the Tracer's bounded buffers.
func (s *Span) End() SpanSnapshot {
	if s == nil {
		return SpanSnapshot{}
	}
	s.mu.Lock()
	if s.ended {
		snap := s.snapshotLocked()
		s.mu.Unlock()
		return snap
	}
	s.ended = true
	s.endTime = time.Now().UTC()
	if s.status == SpanStatusUnset {
		s.status = SpanStatusOK
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()

	if s.tracer != nil {
		s.tracer.recordCompletedSpan(snap, s.tc.Sampled)
	}
	return snap
}

func (s *Span) snapshotLocked() SpanSnapshot {
	durMs := float64(s.endTime.Sub(s.startTime).Microseconds()) / 1000.0
	var slowThreshold float64 = 250.0
	if s.tracer != nil && s.tracer.slowThreshold > 0 {
		slowThreshold = float64(s.tracer.slowThreshold.Microseconds()) / 1000.0
	}
	eventsCopy := make([]SpanEvent, len(s.events))
	copy(eventsCopy, s.events)
	return SpanSnapshot{
		TraceID:      s.tc.TraceID,
		SpanID:       s.tc.SpanID,
		ParentSpanID: s.tc.ParentSpanID,
		Operation:    s.operation,
		Kind:         s.kind,
		StartTime:    s.startTime,
		EndTime:      s.endTime,
		DurationMs:   durMs,
		Status:       s.status,
		ErrorClass:   s.errorClass,
		ErrorMessage: s.errorMessage,
		Attributes:   cloneStringMap(s.attrs),
		Events:       eventsCopy,
		Slow:         durMs >= slowThreshold,
	}
}

// TracerConfig configures distributed tracing, sampling, and ring buffer capacities.
type TracerConfig struct {
	Sampler                Sampler
	MaxRecentSpans         int
	MaxSlowSpans           int
	SlowOperationThreshold time.Duration
	OnSpanCompleted        func(SpanSnapshot)
}

// Tracer manages span creation, W3C context propagation, sampling, and bounded span retention.
type Tracer struct {
	mu            sync.RWMutex
	sampler       Sampler
	maxRecent     int
	maxSlow       int
	slowThreshold time.Duration
	recentSpans   []SpanSnapshot
	slowSpans     []SpanSnapshot
	totalStarted  atomic.Int64
	totalSampled  atomic.Int64
	totalSlow     atomic.Int64
	totalErrors   atomic.Int64
	onCompleted   func(SpanSnapshot)
}

// NewTracer constructs a Tracer with safe defaults.
func NewTracer(cfg ...TracerConfig) *Tracer {
	var c TracerConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.Sampler == nil {
		c.Sampler = AlwaysSample()
	}
	if c.MaxRecentSpans <= 0 {
		c.MaxRecentSpans = 256
	}
	if c.MaxSlowSpans <= 0 {
		c.MaxSlowSpans = 128
	}
	if c.SlowOperationThreshold <= 0 {
		c.SlowOperationThreshold = 250 * time.Millisecond
	}
	return &Tracer{
		sampler:       c.Sampler,
		maxRecent:     c.MaxRecentSpans,
		maxSlow:       c.MaxSlowSpans,
		slowThreshold: c.SlowOperationThreshold,
		recentSpans:   make([]SpanSnapshot, 0, c.MaxRecentSpans),
		slowSpans:     make([]SpanSnapshot, 0, c.MaxSlowSpans),
		onCompleted:   c.OnSpanCompleted,
	}
}

// StartSpan starts a new root or child Span linked to any existing TraceContext in ctx.
func (t *Tracer) StartSpan(ctx context.Context, operation string, kind SpanKind, initialAttrs ...map[string]string) (context.Context, *Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	if kind == "" {
		kind = SpanKindInternal
	}
	t.totalStarted.Add(1)

	parentTC, hasParent := TraceContextFromContext(ctx)
	var tc TraceContext
	if hasParent {
		sampled := t.sampler.ShouldSample(parentTC.TraceID, operation, true, parentTC.Sampled)
		flags := "00"
		if sampled {
			flags = "01"
		}
		tc = TraceContext{
			TraceID:      parentTC.TraceID,
			SpanID:       NewSpanID(),
			ParentSpanID: parentTC.SpanID,
			Flags:        flags,
			TraceState:   parentTC.TraceState,
			Sampled:      sampled,
		}
	} else {
		traceID := NewTraceID()
		if corrID := CorrelationIDFromContext(ctx); len(corrID) == 32 && isLowerHexNonZero(corrID) {
			traceID = corrID
		}
		sampled := t.sampler.ShouldSample(traceID, operation, false, false)
		flags := "00"
		if sampled {
			flags = "01"
		}
		tc = TraceContext{
			TraceID: traceID,
			SpanID:  NewSpanID(),
			Flags:   flags,
			Sampled: sampled,
		}
	}

	if tc.Sampled {
		t.totalSampled.Add(1)
	}

	var redactedAttrs map[string]string
	if len(initialAttrs) > 0 && len(initialAttrs[0]) > 0 && tc.Sampled {
		redactedAttrs = RedactMap(initialAttrs[0])
	}

	span := &Span{
		tracer:    t,
		tc:        tc,
		operation: operation,
		kind:      kind,
		startTime: time.Now().UTC(),
		status:    SpanStatusUnset,
		attrs:     redactedAttrs,
	}

	ctx = WithTraceContext(ctx, tc)
	if CorrelationIDFromContext(ctx) == "" {
		ctx = WithCorrelationID(ctx, tc.TraceID)
	}
	ctx = context.WithValue(ctx, ctxKeyActiveSpan, span)
	return ctx, span
}

// ActiveSpanFromContext returns the active *Span stored in ctx if present.
func ActiveSpanFromContext(ctx context.Context) (*Span, bool) {
	if ctx == nil {
		return nil, false
	}
	s, ok := ctx.Value(ctxKeyActiveSpan).(*Span)
	return s, ok && s != nil
}

func (t *Tracer) recordCompletedSpan(snap SpanSnapshot, sampled bool) {
	if snap.Status == SpanStatusError {
		t.totalErrors.Add(1)
	}
	if snap.Slow {
		t.totalSlow.Add(1)
	}
	if sampled || snap.Slow || snap.Status == SpanStatusError {
		t.mu.Lock()
		if sampled {
			if len(t.recentSpans) >= t.maxRecent {
				copy(t.recentSpans, t.recentSpans[1:])
				t.recentSpans[len(t.recentSpans)-1] = snap
			} else {
				t.recentSpans = append(t.recentSpans, snap)
			}
		}
		if snap.Slow {
			if len(t.slowSpans) >= t.maxSlow {
				copy(t.slowSpans, t.slowSpans[1:])
				t.slowSpans[len(t.slowSpans)-1] = snap
			} else {
				t.slowSpans = append(t.slowSpans, snap)
			}
		}
		t.mu.Unlock()
	}
	if t.onCompleted != nil {
		t.onCompleted(snap)
	}
}

// RecentSpans returns up to limit recently completed sampled spans.
func (t *Tracer) RecentSpans(limit int) []SpanSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	n := len(t.recentSpans)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]SpanSnapshot, limit)
	copy(out, t.recentSpans[n-limit:])
	return out
}

// SlowSpans returns up to limit recently completed spans whose duration exceeded SlowOperationThreshold.
func (t *Tracer) SlowSpans(limit int) []SpanSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	n := len(t.slowSpans)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]SpanSnapshot, limit)
	copy(out, t.slowSpans[n-limit:])
	return out
}

// NormalizeRoutePath replaces dynamic path segments (numeric IDs, UUIDs, long hex tokens)
// with canonical placeholders (":id", ":uuid", ":token") to prevent metric cardinality explosion.
func NormalizeRoutePath(rawPath string) string {
	if rawPath == "" || rawPath == "/" {
		return "/"
	}
	parts := strings.Split(rawPath, "/")
	changed := false
	for i, seg := range parts {
		if seg == "" {
			continue
		}
		if isDigitsSegment(seg) {
			parts[i] = ":id"
			changed = true
		} else if isUUIDSegment(seg) {
			parts[i] = ":uuid"
			changed = true
		} else if len(seg) >= 16 && isHexSegment(seg) {
			parts[i] = ":token"
			changed = true
		}
	}
	if !changed {
		return rawPath
	}
	return strings.Join(parts, "/")
}

func isDigitsSegment(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func isUUIDSegment(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return false
			}
			continue
		}
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isHexSegment(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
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

func classifyError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	return "application_error"
}

// CorrelateSlogHandler wraps an slog.Handler to automatically inject correlation_id, trace_id,
// and span_id from context.Context and redact sensitive attribute keys.
func CorrelateSlogHandler(next slog.Handler, extraSensitiveKeys ...string) slog.Handler {
	if next == nil {
		next = slog.NewJSONHandler(io.Discard, nil)
	}
	return &correlatedSlogHandler{
		next:  next,
		extra: extraSensitiveKeys,
	}
}

type correlatedSlogHandler struct {
	next  slog.Handler
	extra []string
}

func (h *correlatedSlogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *correlatedSlogHandler) Handle(ctx context.Context, r slog.Record) error {
	cloned := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	hasTrace := false
	hasCorr := false
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "trace_id" {
			hasTrace = true
		}
		if a.Key == "correlation_id" {
			hasCorr = true
		}
		cloned.AddAttrs(redactSlogAttr(a, h.extra))
		return true
	})
	if !hasCorr {
		if corrID := CorrelationIDFromContext(ctx); corrID != "" {
			cloned.AddAttrs(slog.String("correlation_id", corrID))
		}
	}
	if !hasTrace {
		if tc, ok := TraceContextFromContext(ctx); ok {
			cloned.AddAttrs(slog.String("trace_id", tc.TraceID), slog.String("span_id", tc.SpanID))
		}
	}
	return h.next.Handle(ctx, cloned)
}

func (h *correlatedSlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		redacted[i] = redactSlogAttr(a, h.extra)
	}
	return &correlatedSlogHandler{
		next:  h.next.WithAttrs(redacted),
		extra: h.extra,
	}
}

func (h *correlatedSlogHandler) WithGroup(name string) slog.Handler {
	return &correlatedSlogHandler{
		next:  h.next.WithGroup(name),
		extra: h.extra,
	}
}

func redactSlogAttr(a slog.Attr, extra []string) slog.Attr {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		g := v.Group()
		out := make([]slog.Attr, len(g))
		for i, sub := range g {
			out[i] = redactSlogAttr(sub, extra)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	}
	if IsSensitiveKey(a.Key, extra...) || looksLikeSecretValue(v.String()) {
		return slog.String(a.Key, RedactedMask)
	}
	return slog.Attr{Key: a.Key, Value: v}
}
