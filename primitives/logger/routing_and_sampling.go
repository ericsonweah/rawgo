package logger

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// LifecycleHandler is implemented by handlers that support explicit Flush and Close barriers.
type LifecycleHandler interface {
	slog.Handler
	Flush(ctx context.Context) error
	Close(ctx context.Context) error
}

// PredicateFunc decides whether a log record should be forwarded to a destination handler.
type PredicateFunc func(ctx context.Context, r slog.Record) bool

// LevelRangeFilter returns a PredicateFunc that matches records with min <= r.Level <= max.
func LevelRangeFilter(minLevel, maxLevel slog.Level) PredicateFunc {
	return func(_ context.Context, r slog.Record) bool {
		return r.Level >= minLevel && r.Level <= maxLevel
	}
}

// FilterHandler wraps an slog.Handler with a level range and/or custom PredicateFunc.
type FilterHandler struct {
	next      slog.Handler
	minLevel  slog.Leveler
	maxLevel  slog.Leveler
	predicate PredicateFunc
	filtered  *atomic.Uint64
}

// FilterConfig configures a FilterHandler.
type FilterConfig struct {
	// Next is the downstream slog.Handler receiving matching records.
	Next slog.Handler
	// MinLevel is the inclusive minimum severity level (nil means no lower bound beyond Next.Enabled).
	MinLevel slog.Leveler
	// MaxLevel is the inclusive maximum severity level (nil means no upper bound).
	MaxLevel slog.Leveler
	// Predicate is an optional record filter function.
	Predicate PredicateFunc
}

// NewFilterHandler creates a composable FilterHandler.
func NewFilterHandler(cfg FilterConfig) *FilterHandler {
	next := cfg.Next
	if next == nil {
		next = slog.NewTextHandler(discardWriter{}, nil)
	}
	return &FilterHandler{
		next:      next,
		minLevel:  cfg.MinLevel,
		maxLevel:  cfg.MaxLevel,
		predicate: cfg.Predicate,
		filtered:  &atomic.Uint64{},
	}
}

// FilteredCount returns the total number of records suppressed by this filter.
func (f *FilterHandler) FilteredCount() uint64 {
	return f.filtered.Load()
}

// Enabled reports whether level is within [MinLevel, MaxLevel] and enabled on the downstream handler.
func (f *FilterHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if f.minLevel != nil && level < f.minLevel.Level() {
		return false
	}
	if f.maxLevel != nil && level > f.maxLevel.Level() {
		return false
	}
	return f.next.Enabled(ctx, level)
}

// Handle evaluates the filter and forwards matching records to the downstream handler.
func (f *FilterHandler) Handle(ctx context.Context, r slog.Record) error {
	if !f.Enabled(ctx, r.Level) {
		f.filtered.Add(1)
		return nil
	}
	if f.predicate != nil && !f.predicate(ctx, r) {
		f.filtered.Add(1)
		return nil
	}
	return f.next.Handle(ctx, r)
}

// WithAttrs returns a derived FilterHandler preserving the filter policy.
func (f *FilterHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &FilterHandler{
		next:      f.next.WithAttrs(attrs),
		minLevel:  f.minLevel,
		maxLevel:  f.maxLevel,
		predicate: f.predicate,
		filtered:  f.filtered,
	}
}

// WithGroup returns a derived FilterHandler preserving the filter policy.
func (f *FilterHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return f
	}
	return &FilterHandler{
		next:      f.next.WithGroup(name),
		minLevel:  f.minLevel,
		maxLevel:  f.maxLevel,
		predicate: f.predicate,
		filtered:  f.filtered,
	}
}

// Flush flushes the downstream handler if it implements LifecycleHandler.
func (f *FilterHandler) Flush(ctx context.Context) error {
	if lh, ok := f.next.(LifecycleHandler); ok {
		return lh.Flush(ctx)
	}
	return nil
}

// Close closes the downstream handler if it implements LifecycleHandler.
func (f *FilterHandler) Close(ctx context.Context) error {
	if lh, ok := f.next.(LifecycleHandler); ok {
		return lh.Close(ctx)
	}
	return nil
}

// MultiHandler fans out log records across multiple slog.Handler destinations
// in deterministic order, isolating failures per destination so a failing sink
// never prevents delivery to healthy sibling sinks.
type MultiHandler struct {
	handlers        []slog.Handler
	dispatched      *atomic.Uint64
	partialFailures *atomic.Uint64
	destErrors      *atomic.Uint64
}

// NewMultiHandler constructs a fan-out handler over the provided non-nil handlers.
func NewMultiHandler(handlers ...slog.Handler) *MultiHandler {
	clean := make([]slog.Handler, 0, len(handlers))
	for _, h := range handlers {
		if h != nil {
			clean = append(clean, h)
		}
	}
	return &MultiHandler{
		handlers:        clean,
		dispatched:      &atomic.Uint64{},
		partialFailures: &atomic.Uint64{},
		destErrors:      &atomic.Uint64{},
	}
}

// Enabled reports true if at least one destination handler is enabled for level.
func (m *MultiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range m.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

// Handle fans out a cloned slog.Record to every destination handler enabled for r.Level.
// Destinations are invoked in registration order. If one destination returns an error,
// remaining destinations still execute and all errors are joined.
func (m *MultiHandler) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	succeeded := 0
	failed := 0
	for _, h := range m.handlers {
		if !h.Enabled(ctx, r.Level) {
			continue
		}
		if err := h.Handle(ctx, r.Clone()); err != nil {
			failed++
			m.destErrors.Add(1)
			errs = append(errs, err)
		} else {
			succeeded++
		}
	}
	m.dispatched.Add(1)
	if failed > 0 && succeeded > 0 {
		m.partialFailures.Add(1)
	}
	return errors.Join(errs...)
}

// WithAttrs derives a new MultiHandler with attrs bound on every destination handler.
func (m *MultiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return m
	}
	derived := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		derived[i] = h.WithAttrs(attrs)
	}
	return &MultiHandler{
		handlers:        derived,
		dispatched:      m.dispatched,
		partialFailures: m.partialFailures,
		destErrors:      m.destErrors,
	}
}

// WithGroup derives a new MultiHandler with group opened on every destination handler.
func (m *MultiHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return m
	}
	derived := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		derived[i] = h.WithGroup(name)
	}
	return &MultiHandler{
		handlers:        derived,
		dispatched:      m.dispatched,
		partialFailures: m.partialFailures,
		destErrors:      m.destErrors,
	}
}

// Flush flushes all destination handlers that implement LifecycleHandler.
func (m *MultiHandler) Flush(ctx context.Context) error {
	var errs []error
	for _, h := range m.handlers {
		if lh, ok := h.(LifecycleHandler); ok {
			if err := lh.Flush(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Close closes all destination handlers that implement LifecycleHandler.
func (m *MultiHandler) Close(ctx context.Context) error {
	var errs []error
	for _, h := range m.handlers {
		if lh, ok := h.(LifecycleHandler); ok {
			if err := lh.Close(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Stats returns operational counters for the MultiHandler.
func (m *MultiHandler) Stats() (dispatched, partialFailures, destErrors uint64) {
	return m.dispatched.Load(), m.partialFailures.Load(), m.destErrors.Load()
}

// SamplingConfig configures window-based rate suppression with explicit loss accounting.
type SamplingConfig struct {
	// Window is the time bucket duration (defaults to 1s).
	Window time.Duration
	// Initial is the number of matching (level, message) records logged in full per window (default 100).
	Initial int
	// Thereafter logs every M-th matching record after Initial within the same window.
	// If <= 0, all records after Initial within the window are suppressed.
	Thereafter int
	// SampleErrors controls whether Error and Critical records are subject to sampling.
	// By default (false), records with Level >= LevelError bypass sampling so errors are not suppressed.
	SampleErrors bool
	// EmitSuppressedAttr attaches a "_suppressed_count" attribute to the next permitted
	// record when prior records for the same key were suppressed.
	EmitSuppressedAttr bool
	// MaxTrackedKeys bounds the number of distinct (level, message) buckets per window (default 1024).
	MaxTrackedKeys int
	// Clock supplies the current time (defaults to time.Now).
	Clock func() time.Time
	// OnDrop is invoked whenever a record is suppressed by sampling.
	OnDrop func(evt DropEvent)
}

type sampleBucket struct {
	seen       uint64
	suppressed uint64
}

type samplerState struct {
	mu             sync.Mutex
	cfg            SamplingConfig
	windowStart    time.Time
	buckets        map[string]*sampleBucket
	sampledIn      atomic.Uint64
	droppedSampled atomic.Uint64
}

// SamplingHandler wraps an slog.Handler with deterministic per-window rate suppression
// and explicit loss accounting.
type SamplingHandler struct {
	next  slog.Handler
	state *samplerState
}

// NewSamplingHandler creates a SamplingHandler wrapping next.
func NewSamplingHandler(next slog.Handler, cfg SamplingConfig) *SamplingHandler {
	if next == nil {
		next = slog.NewTextHandler(discardWriter{}, nil)
	}
	if cfg.Window <= 0 {
		cfg.Window = time.Second
	}
	if cfg.Initial <= 0 {
		cfg.Initial = 100
	}
	if cfg.MaxTrackedKeys <= 0 {
		cfg.MaxTrackedKeys = 1024
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	st := &samplerState{
		cfg:         cfg,
		windowStart: cfg.Clock(),
		buckets:     make(map[string]*sampleBucket, 64),
	}
	return &SamplingHandler{
		next:  next,
		state: st,
	}
}

// Enabled delegates to the downstream handler.
func (s *SamplingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return s.next.Enabled(ctx, level)
}

// Handle evaluates the sampling policy and either forwards the record or accounts for its suppression.
func (s *SamplingHandler) Handle(ctx context.Context, r slog.Record) error {
	if !s.next.Enabled(ctx, r.Level) {
		return nil
	}
	allow, priorSuppressed := s.state.decide(r.Level, r.Message)
	if !allow {
		if s.state.cfg.OnDrop != nil {
			s.state.cfg.OnDrop(DropEvent{Reason: DropReasonSampled})
		}
		return nil
	}
	if priorSuppressed > 0 && s.state.cfg.EmitSuppressedAttr {
		cloned := r.Clone()
		cloned.AddAttrs(slog.Uint64("_suppressed_count", priorSuppressed))
		return s.next.Handle(ctx, cloned)
	}
	return s.next.Handle(ctx, r)
}

func (st *samplerState) decide(level slog.Level, msg string) (allow bool, priorSuppressed uint64) {
	if !st.cfg.SampleErrors && level >= LevelError {
		st.sampledIn.Add(1)
		return true, 0
	}

	now := st.cfg.Clock()
	key := level.String() + ":" + msg
	if len(key) > 256 {
		key = key[:256]
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	if now.Sub(st.windowStart) >= st.cfg.Window {
		st.windowStart = now
		clear(st.buckets)
	}

	b, exists := st.buckets[key]
	if !exists {
		if len(st.buckets) >= st.cfg.MaxTrackedKeys {
			b = st.buckets["__overflow__"]
			if b == nil {
				b = &sampleBucket{}
				st.buckets["__overflow__"] = b
			}
		} else {
			b = &sampleBucket{}
			st.buckets[key] = b
		}
	}

	b.seen++
	if b.seen <= uint64(st.cfg.Initial) {
		sup := b.suppressed
		b.suppressed = 0
		st.sampledIn.Add(1)
		return true, sup
	}

	if st.cfg.Thereafter > 0 && (b.seen-uint64(st.cfg.Initial))%uint64(st.cfg.Thereafter) == 0 {
		sup := b.suppressed
		b.suppressed = 0
		st.sampledIn.Add(1)
		return true, sup
	}

	b.suppressed++
	st.droppedSampled.Add(1)
	return false, 0
}

// WithAttrs derives a SamplingHandler sharing the parent's sampling window state.
func (s *SamplingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &SamplingHandler{
		next:  s.next.WithAttrs(attrs),
		state: s.state,
	}
}

// WithGroup derives a SamplingHandler sharing the parent's sampling window state.
func (s *SamplingHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return s
	}
	return &SamplingHandler{
		next:  s.next.WithGroup(name),
		state: s.state,
	}
}

// Flush flushes the downstream handler if it implements LifecycleHandler.
func (s *SamplingHandler) Flush(ctx context.Context) error {
	if lh, ok := s.next.(LifecycleHandler); ok {
		return lh.Flush(ctx)
	}
	return nil
}

// Close closes the downstream handler if it implements LifecycleHandler.
func (s *SamplingHandler) Close(ctx context.Context) error {
	if lh, ok := s.next.(LifecycleHandler); ok {
		return lh.Close(ctx)
	}
	return nil
}

// Stats returns the total permitted and suppressed record counts.
func (s *SamplingHandler) Stats() (sampledIn, droppedSampled uint64) {
	return s.state.sampledIn.Load(), s.state.droppedSampled.Load()
}

// CapturedEntry is an immutable, already-redacted diagnostic record stored in a RingBuffer.
type CapturedEntry struct {
	Time    time.Time      `json:"time"`
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

// RingBuffer is a bounded concurrency-safe in-memory circular buffer of redacted log entries.
type RingBuffer struct {
	mu       sync.RWMutex
	entries  []CapturedEntry
	capacity int
}

// NewRingBuffer creates a bounded RingBuffer with the given capacity (default 256 if <= 0).
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = 256
	}
	return &RingBuffer{
		entries:  make([]CapturedEntry, 0, capacity),
		capacity: capacity,
	}
}

func (rb *RingBuffer) append(e CapturedEntry) {
	if rb == nil {
		return
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if len(rb.entries) >= rb.capacity {
		copy(rb.entries, rb.entries[1:])
		rb.entries[len(rb.entries)-1] = e
	} else {
		rb.entries = append(rb.entries, e)
	}
}

// Recent returns up to limit recent entries in chronological order.
func (rb *RingBuffer) Recent(limit int) []CapturedEntry {
	if rb == nil {
		return nil
	}
	rb.mu.RLock()
	defer rb.mu.RUnlock()
	n := len(rb.entries)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]CapturedEntry, limit)
	copy(out, rb.entries[n-limit:])
	return out
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
