package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SpanKind represents the OpenTelemetry role of a span within a distributed trace.
type SpanKind string

const (
	SpanKindUnspecified SpanKind = "UNSPECIFIED"
	SpanKindInternal    SpanKind = "INTERNAL"
	SpanKindServer      SpanKind = "SERVER"
	SpanKindClient      SpanKind = "CLIENT"
	SpanKindProducer    SpanKind = "PRODUCER"
	SpanKindConsumer    SpanKind = "CONSUMER"
)

func (k SpanKind) otlpEnum() int {
	switch k {
	case SpanKindInternal:
		return 1
	case SpanKindServer:
		return 2
	case SpanKindClient:
		return 3
	case SpanKindProducer:
		return 4
	case SpanKindConsumer:
		return 5
	default:
		return 1
	}
}

// StatusCode represents the OpenTelemetry execution status of a span.
type StatusCode string

const (
	StatusUnset StatusCode = "UNSET"
	StatusOK    StatusCode = "OK"
	StatusError StatusCode = "ERROR"
)

func (s StatusCode) otlpEnum() int {
	switch s {
	case StatusOK:
		return 1
	case StatusError:
		return 2
	default:
		return 0
	}
}

// SpanEvent represents a timestamped structured annotation within a Span.
type SpanEvent struct {
	Name          string         `json:"name"`
	Timestamp     time.Time      `json:"timestamp"`
	TimeUnixNano  int64          `json:"time_unix_nano"`
	Attributes    map[string]any `json:"attributes,omitempty"`
}

// SpanLink connects a span to another causally related trace/span (e.g. fan-in batch or async trigger).
type SpanLink struct {
	TraceID    string         `json:"trace_id"`
	SpanID     string         `json:"span_id"`
	TraceState string         `json:"trace_state,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// SpanData is the immutable, serializable snapshot of a completed (or in-flight) Span.
// It is used for local storage, OTLP export, ClusterMesh replication, waterfalls, and flamegraphs.
type SpanData struct {
	TraceID       string         `json:"trace_id"`
	SpanID        string         `json:"span_id"`
	ParentSpanID  string         `json:"parent_span_id,omitempty"`
	ParentNodeID  string         `json:"parent_node_id,omitempty"`
	TraceFlags    string         `json:"trace_flags"`
	TraceState    string         `json:"trace_state,omitempty"`
	Name          string         `json:"name"`
	Kind          SpanKind       `json:"kind"`
	ServiceName   string         `json:"service_name"`
	NodeID        string         `json:"node_id"`
	Transport     string         `json:"transport,omitempty"`
	Operation     string         `json:"operation,omitempty"`
	StartTime     time.Time      `json:"start_time"`
	EndTime       time.Time      `json:"end_time"`
	StartUnixNano int64          `json:"start_unix_nano"`
	EndUnixNano   int64          `json:"end_unix_nano"`
	DurationNano  int64          `json:"duration_nano"`
	DurationMs    float64        `json:"duration_ms"`
	Status        StatusCode     `json:"status"`
	StatusMessage string         `json:"status_message,omitempty"`
	Attributes    map[string]any `json:"attributes,omitempty"`
	Events        []SpanEvent    `json:"events,omitempty"`
	Links         []SpanLink     `json:"links,omitempty"`
}

// Clone returns a deep copy of SpanData.
func (d SpanData) Clone() SpanData {
	cp := d
	if len(d.Attributes) > 0 {
		cp.Attributes = make(map[string]any, len(d.Attributes))
		for k, v := range d.Attributes {
			cp.Attributes[k] = v
		}
	}
	if len(d.Events) > 0 {
		cp.Events = make([]SpanEvent, len(d.Events))
		for i, ev := range d.Events {
			evCopy := ev
			if len(ev.Attributes) > 0 {
				evCopy.Attributes = make(map[string]any, len(ev.Attributes))
				for k, v := range ev.Attributes {
					evCopy.Attributes[k] = v
				}
			}
			cp.Events[i] = evCopy
		}
	}
	if len(d.Links) > 0 {
		cp.Links = make([]SpanLink, len(d.Links))
		for i, lk := range d.Links {
			lkCopy := lk
			if len(lk.Attributes) > 0 {
				lkCopy.Attributes = make(map[string]any, len(lk.Attributes))
				for k, v := range lk.Attributes {
					lkCopy.Attributes[k] = v
				}
			}
			cp.Links[i] = lkCopy
		}
	}
	return cp
}

// StartConfig holds options applied when starting a new Span.
type StartConfig struct {
	Kind        SpanKind
	Transport   string
	Operation   string
	NodeID      string
	ServiceName string
	StartTime   time.Time
	Attributes  map[string]any
	Links       []SpanLink
	NewRoot     bool
}

// StartOption configures a Span at creation time.
type StartOption func(*StartConfig)

// WithSpanKind sets the OpenTelemetry SpanKind on the new Span.
func WithSpanKind(kind SpanKind) StartOption {
	return func(c *StartConfig) {
		c.Kind = kind
	}
}

// WithTransport sets the transport protocol tag ("http", "ws", "tcp", "udp", "db", "queue", "cluster").
func WithTransport(transport string) StartOption {
	return func(c *StartConfig) {
		c.Transport = strings.ToLower(strings.TrimSpace(transport))
	}
}

// WithOperation sets the logical business or database operation name.
func WithOperation(op string) StartOption {
	return func(c *StartConfig) {
		c.Operation = strings.TrimSpace(op)
	}
}

// WithNodeID overrides the node identifier for the Span.
func WithNodeID(nodeID string) StartOption {
	return func(c *StartConfig) {
		c.NodeID = strings.TrimSpace(nodeID)
	}
}

// WithServiceName overrides the service name for the Span.
func WithServiceName(service string) StartOption {
	return func(c *StartConfig) {
		c.ServiceName = strings.TrimSpace(service)
	}
}

// WithStartTime sets an explicit start timestamp for the Span.
func WithStartTime(t time.Time) StartOption {
	return func(c *StartConfig) {
		c.StartTime = t.UTC()
	}
}

// WithAttributes attaches initial attributes to the Span.
func WithAttributes(attrs map[string]any) StartOption {
	return func(c *StartConfig) {
		if len(attrs) == 0 {
			return
		}
		if c.Attributes == nil {
			c.Attributes = make(map[string]any, len(attrs))
		}
		for k, v := range attrs {
			c.Attributes[k] = v
		}
	}
}

// WithLinks attaches causal SpanLinks to the Span.
func WithLinks(links ...SpanLink) StartOption {
	return func(c *StartConfig) {
		c.Links = append(c.Links, links...)
	}
}

// WithNewRoot forces the Span to start a brand-new root TraceID even if ctx carries a parent SpanContext.
func WithNewRoot() StartOption {
	return func(c *StartConfig) {
		c.NewRoot = true
	}
}

// Span represents an active, mutable distributed trace span.
type Span struct {
	mu     sync.Mutex
	tracer *Tracer
	data   SpanData
	ended  bool
}

// SpanContext returns the W3C SpanContext for this Span.
func (s *Span) SpanContext() SpanContext {
	if s == nil {
		return SpanContext{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return SpanContext{
		TraceID:      s.data.TraceID,
		SpanID:       s.data.SpanID,
		ParentSpanID: s.data.ParentSpanID,
		TraceFlags:   s.data.TraceFlags,
		TraceState:   s.data.TraceState,
		NodeID:       s.data.NodeID,
		ServiceName:  s.data.ServiceName,
	}
}

// SetName updates the Span's operation name.
func (s *Span) SetName(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.ended && strings.TrimSpace(name) != "" {
		s.data.Name = strings.TrimSpace(name)
	}
	s.mu.Unlock()
}

// SetOperation updates the Span's normalized low-cardinality operation key (e.g., "GET /users/:id").
func (s *Span) SetOperation(operation string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.ended && strings.TrimSpace(operation) != "" {
		s.data.Operation = strings.TrimSpace(operation)
	}
	s.mu.Unlock()
}

// SetTransport sets the transport protocol ("http", "ws", "tcp", "udp", "db", "queue", "cluster").
func (s *Span) SetTransport(transport string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.ended {
		s.data.Transport = strings.ToLower(strings.TrimSpace(transport))
	}
	s.mu.Unlock()
}

// SetAttribute sets a single key-value attribute on the Span (subject to automatic secret redaction).
func (s *Span) SetAttribute(key string, value any) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if s.data.Attributes == nil {
		s.data.Attributes = make(map[string]any)
	}
	s.data.Attributes[key] = s.redactValue(key, value)
}

// SetAttributes sets multiple key-value attributes on the Span.
func (s *Span) SetAttributes(attrs map[string]any) {
	if s == nil || len(attrs) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if s.data.Attributes == nil {
		s.data.Attributes = make(map[string]any, len(attrs))
	}
	for k, v := range attrs {
		if k != "" {
			s.data.Attributes[k] = s.redactValue(k, v)
		}
	}
}

// AddEvent records a timestamped SpanEvent on the Span.
func (s *Span) AddEvent(name string, attrs map[string]any) {
	if s == nil || strings.TrimSpace(name) == "" {
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	var cleanAttrs map[string]any
	if len(attrs) > 0 {
		cleanAttrs = make(map[string]any, len(attrs))
		for k, v := range attrs {
			cleanAttrs[k] = s.redactValue(k, v)
		}
	}
	s.data.Events = append(s.data.Events, SpanEvent{
		Name:         strings.TrimSpace(name),
		Timestamp:    now,
		TimeUnixNano: now.UnixNano(),
		Attributes:   cleanAttrs,
	})
}

// AddLink adds a causal link to another SpanContext.
func (s *Span) AddLink(link SpanLink) {
	if s == nil || link.TraceID == "" || link.SpanID == "" {
		return
	}
	s.mu.Lock()
	if !s.ended {
		s.data.Links = append(s.data.Links, link)
	}
	s.mu.Unlock()
}

// RecordError records err as an "exception" event and marks StatusError if status is not already set.
func (s *Span) RecordError(err error) {
	if s == nil || err == nil {
		return
	}
	s.AddEvent("exception", map[string]any{
		"exception.type":    fmt.Sprintf("%T", err),
		"exception.message": err.Error(),
	})
	s.SetStatus(StatusError, err.Error())
}

// SetStatus sets the OpenTelemetry StatusCode and optional error description.
func (s *Span) SetStatus(code StatusCode, description string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.ended {
		s.data.Status = code
		if description != "" {
			s.data.StatusMessage = description
		}
	}
	s.mu.Unlock()
}

// End completes the Span using time.Now().UTC() and commits it to the Tracer.
func (s *Span) End() {
	s.EndWithTime(time.Now().UTC())
}

// EndWithTime completes the Span using the specified end timestamp and commits it to the Tracer.
func (s *Span) EndWithTime(endTime time.Time) {
	if s == nil {
		return
	}
	if endTime.IsZero() {
		endTime = time.Now().UTC()
	} else {
		endTime = endTime.UTC()
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	if endTime.Before(s.data.StartTime) {
		endTime = s.data.StartTime
	}
	s.data.EndTime = endTime
	s.data.EndUnixNano = endTime.UnixNano()
	s.data.DurationNano = s.data.EndUnixNano - s.data.StartUnixNano
	if s.data.DurationNano < 0 {
		s.data.DurationNano = 0
	}
	s.data.DurationMs = float64(s.data.DurationNano) / 1e6
	if s.data.Status == "" || s.data.Status == StatusUnset {
		s.data.Status = StatusOK
	}
	snapshot := s.data.Clone()
	tracer := s.tracer
	s.mu.Unlock()

	if tracer != nil {
		tracer.recordSpanInternal(snapshot, true)
	}
}

// Snapshot returns a thread-safe copy of the Span's current SpanData.
func (s *Span) Snapshot() SpanData {
	if s == nil {
		return SpanData{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Clone()
}

func (s *Span) redactValue(key string, val any) any {
	if s.tracer != nil && s.tracer.shouldRedact(key) {
		return "[REDACTED]"
	}
	if isDefaultSensitiveKey(key) {
		return "[REDACTED]"
	}
	return val
}

func isDefaultSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, secret := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "authorization", "cookie", "set-cookie", "private_key"} {
		if strings.Contains(lower, secret) {
			return true
		}
	}
	return false
}

// =============================================================================
// Tracer Configuration, Ring Buffer Storage, Subscriptions & OTLP Export
// =============================================================================

// TracerConfig configures a Tracer instance.
type TracerConfig struct {
	ServiceName string
	NodeID      string
	MaxSpans    int
	RedactKeys  []string
}

// DefaultTracerConfig returns sensible defaults for a Tracer.
func DefaultTracerConfig(serviceName, nodeID string) TracerConfig {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = "rawgo-service"
	}
	if strings.TrimSpace(nodeID) == "" {
		nodeID = "node-local"
	}
	return TracerConfig{
		ServiceName: strings.TrimSpace(serviceName),
		NodeID:      strings.TrimSpace(nodeID),
		MaxSpans:    8192,
	}
}

// TraceSummary provides a high-level overview of a distributed trace for trace list endpoints.
type TraceSummary struct {
	TraceID         string    `json:"trace_id"`
	RootSpanID      string    `json:"root_span_id"`
	RootName        string    `json:"root_name"`
	RootService     string    `json:"root_service"`
	RootNodeID      string    `json:"root_node_id"`
	RootTransport   string    `json:"root_transport"`
	StartTime       time.Time `json:"start_time"`
	EndTime         time.Time `json:"end_time"`
	DurationMs      float64   `json:"duration_ms"`
	SpanCount       int       `json:"span_count"`
	ErrorCount      int       `json:"error_count"`
	Nodes           []string  `json:"nodes"`
	Transports      []string  `json:"transports"`
	CrossNodeHops   int       `json:"cross_node_hops"`
	Status          StatusCode `json:"status"`
}

// TracerStats reports live telemetry collector statistics.
type TracerStats struct {
	ServiceName        string   `json:"service_name"`
	NodeID             string   `json:"node_id"`
	StoredSpans        int      `json:"stored_spans"`
	StoredTraces       int      `json:"stored_traces"`
	TotalSpansStarted  uint64   `json:"total_spans_started"`
	TotalSpansEnded    uint64   `json:"total_spans_ended"`
	RemoteSpansIngested uint64  `json:"remote_spans_ingested"`
	ActiveSubscribers  int      `json:"active_subscribers"`
	KnownNodes         []string `json:"known_nodes"`
	KnownTransports    []string `json:"known_transports"`
}

// Tracer is a concurrency-safe, OpenTelemetry-compatible distributed tracer, span store,
// waterfall builder, and cluster flamegraph aggregator.
type Tracer struct {
	cfg        TracerConfig
	redactMap  map[string]bool

	mu         sync.RWMutex
	spans      []SpanData
	byKey      map[string]int      // "traceID:spanID" -> index in spans
	byTrace    map[string][]string // traceID -> ordered list of "traceID:spanID"
	traceOrder []string            // chronological traceIDs

	subMu       sync.RWMutex
	nextSubID   int
	subscribers map[int]func(SpanData)
	localHooks  map[int]func(SpanData)

	spansStarted  atomic.Uint64
	spansEnded    atomic.Uint64
	remoteIngested atomic.Uint64
}

// NewTracer creates a new Tracer with the given configuration.
func NewTracer(cfg TracerConfig) *Tracer {
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = "rawgo-app"
	}
	if strings.TrimSpace(cfg.NodeID) == "" {
		cfg.NodeID = "node-1"
	}
	if cfg.MaxSpans <= 0 {
		cfg.MaxSpans = 8192
	}
	rm := make(map[string]bool, len(cfg.RedactKeys))
	for _, k := range cfg.RedactKeys {
		rm[strings.ToLower(strings.TrimSpace(k))] = true
	}
	return &Tracer{
		cfg:         cfg,
		redactMap:   rm,
		spans:       make([]SpanData, 0, 256),
		byKey:       make(map[string]int),
		byTrace:     make(map[string][]string),
		subscribers: make(map[int]func(SpanData)),
		localHooks:  make(map[int]func(SpanData)),
	}
}

// ServiceName returns the Tracer's configured service name.
func (t *Tracer) ServiceName() string {
	if t == nil {
		return ""
	}
	return t.cfg.ServiceName
}

// NodeID returns the Tracer's configured cluster node identifier.
func (t *Tracer) NodeID() string {
	if t == nil {
		return ""
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cfg.NodeID
}

// SetNodeID updates the Tracer's cluster node identifier.
func (t *Tracer) SetNodeID(nodeID string) {
	if t == nil || strings.TrimSpace(nodeID) == "" {
		return
	}
	t.mu.Lock()
	t.cfg.NodeID = strings.TrimSpace(nodeID)
	t.mu.Unlock()
}

func (t *Tracer) shouldRedact(key string) bool {
	if len(t.redactMap) == 0 {
		return false
	}
	return t.redactMap[strings.ToLower(strings.TrimSpace(key))]
}

// Start creates a new Span as a child of the active SpanContext in ctx (unless WithNewRoot() is passed)
// and returns a new context.Context containing the active Span.
func (t *Tracer) Start(ctx context.Context, name string, opts ...StartOption) (context.Context, *Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	var scfg StartConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&scfg)
		}
	}
	startTime := scfg.StartTime
	if startTime.IsZero() {
		startTime = time.Now().UTC()
	}
	kind := scfg.Kind
	if kind == "" {
		kind = SpanKindInternal
	}
	nodeID := scfg.NodeID
	serviceName := scfg.ServiceName
	if t != nil {
		t.mu.RLock()
		if nodeID == "" {
			nodeID = t.cfg.NodeID
		}
		if serviceName == "" {
			serviceName = t.cfg.ServiceName
		}
		t.mu.RUnlock()
		t.spansStarted.Add(1)
	}
	if nodeID == "" {
		nodeID = "node-1"
	}
	if serviceName == "" {
		serviceName = "rawgo-app"
	}

	var traceID, parentSpanID, parentNodeID, traceFlags, traceState string
	if !scfg.NewRoot {
		if parentSC, ok := SpanContextFromContext(ctx); ok && parentSC.IsValid() {
			traceID = parentSC.TraceID
			parentSpanID = parentSC.SpanID
			parentNodeID = parentSC.NodeID
			traceFlags = parentSC.TraceFlags
			traceState = parentSC.TraceState
		}
	}
	if !isValidTraceID(traceID) {
		traceID = NewTraceID()
	}
	if len(traceFlags) != 2 {
		traceFlags = FlagSampled
	}
	traceState = UpsertTracestate(traceState, "rawgo_node", nodeID)

	spanID := NewSpanID()
	data := SpanData{
		TraceID:       traceID,
		SpanID:        spanID,
		ParentSpanID:  parentSpanID,
		ParentNodeID:  parentNodeID,
		TraceFlags:    traceFlags,
		TraceState:    traceState,
		Name:          strings.TrimSpace(name),
		Kind:          kind,
		ServiceName:   serviceName,
		NodeID:        nodeID,
		Transport:     scfg.Transport,
		Operation:     scfg.Operation,
		StartTime:     startTime,
		StartUnixNano: startTime.UnixNano(),
		Status:        StatusUnset,
	}
	if len(scfg.Links) > 0 {
		data.Links = append([]SpanLink(nil), scfg.Links...)
	}

	sp := &Span{
		tracer: t,
		data:   data,
	}
	if len(scfg.Attributes) > 0 {
		sp.SetAttributes(scfg.Attributes)
	}
	return ContextWithSpan(ctx, sp), sp
}

// RecordCompletedSpan records an already-completed SpanData locally and notifies subscribers.
func (t *Tracer) RecordCompletedSpan(data SpanData) bool {
	if t == nil {
		return false
	}
	return t.recordSpanInternal(data.Clone(), true)
}

// IngestRemoteSpan ingests a SpanData replicated from a peer ClusterMesh node.
// It deduplicates by TraceID+SpanID and notifies general subscribers without re-triggering
// local-only replication hooks (preventing replication loops).
func (t *Tracer) IngestRemoteSpan(data SpanData) bool {
	if t == nil {
		return false
	}
	added := t.recordSpanInternal(data.Clone(), false)
	if added {
		t.remoteIngested.Add(1)
	}
	return added
}

func spanKey(traceID, spanID string) string {
	return traceID + ":" + spanID
}

func (t *Tracer) recordSpanInternal(data SpanData, isLocal bool) bool {
	if !isValidTraceID(data.TraceID) || !isValidSpanID(data.SpanID) {
		return false
	}
	if data.StartUnixNano == 0 && !data.StartTime.IsZero() {
		data.StartUnixNano = data.StartTime.UTC().UnixNano()
	}
	if data.EndUnixNano == 0 && !data.EndTime.IsZero() {
		data.EndUnixNano = data.EndTime.UTC().UnixNano()
	}
	if data.DurationNano == 0 && data.EndUnixNano > data.StartUnixNano {
		data.DurationNano = data.EndUnixNano - data.StartUnixNano
	}
	if data.DurationMs == 0 && data.DurationNano > 0 {
		data.DurationMs = float64(data.DurationNano) / 1e6
	}
	if data.Status == "" {
		data.Status = StatusOK
	}

	key := spanKey(data.TraceID, data.SpanID)

	t.mu.Lock()
	if idx, exists := t.byKey[key]; exists {
		// Already stored; update if newer EndUnixNano
		if data.EndUnixNano > t.spans[idx].EndUnixNano {
			t.spans[idx] = data
		}
		t.mu.Unlock()
		return false
	}

	if len(t.spans) >= t.cfg.MaxSpans {
		t.evictOldestLocked(t.cfg.MaxSpans / 8)
	}

	if _, traceExists := t.byTrace[data.TraceID]; !traceExists {
		t.traceOrder = append(t.traceOrder, data.TraceID)
	}
	idx := len(t.spans)
	t.spans = append(t.spans, data)
	t.byKey[key] = idx
	t.byTrace[data.TraceID] = append(t.byTrace[data.TraceID], key)
	t.mu.Unlock()

	if isLocal {
		t.spansEnded.Add(1)
	}

	t.subMu.RLock()
	subs := make([]func(SpanData), 0, len(t.subscribers))
	for _, fn := range t.subscribers {
		subs = append(subs, fn)
	}
	var localFns []func(SpanData)
	if isLocal && len(t.localHooks) > 0 {
		localFns = make([]func(SpanData), 0, len(t.localHooks))
		for _, fn := range t.localHooks {
			localFns = append(localFns, fn)
		}
	}
	t.subMu.RUnlock()

	for _, fn := range localFns {
		fn(data.Clone())
	}
	for _, fn := range subs {
		fn(data.Clone())
	}
	return true
}

func (t *Tracer) evictOldestLocked(count int) {
	if count <= 0 || len(t.spans) == 0 {
		return
	}
	if count >= len(t.spans) {
		t.spans = t.spans[:0]
		t.byKey = make(map[string]int)
		t.byTrace = make(map[string][]string)
		t.traceOrder = t.traceOrder[:0]
		return
	}
	remaining := append([]SpanData(nil), t.spans[count:]...)
	t.spans = remaining
	t.byKey = make(map[string]int, len(remaining))
	t.byTrace = make(map[string][]string)
	seenTraces := make(map[string]bool)
	newTraceOrder := make([]string, 0, len(t.traceOrder))
	for i, sp := range remaining {
		k := spanKey(sp.TraceID, sp.SpanID)
		t.byKey[k] = i
		t.byTrace[sp.TraceID] = append(t.byTrace[sp.TraceID], k)
		if !seenTraces[sp.TraceID] {
			seenTraces[sp.TraceID] = true
			newTraceOrder = append(newTraceOrder, sp.TraceID)
		}
	}
	t.traceOrder = newTraceOrder
}

// Subscribe registers a callback invoked whenever any span (local or remote) is recorded.
// It returns a subscription ID and an unsubscribe function.
func (t *Tracer) Subscribe(fn func(SpanData)) (int, func()) {
	if t == nil || fn == nil {
		return 0, func() {}
	}
	t.subMu.Lock()
	t.nextSubID++
	id := t.nextSubID
	t.subscribers[id] = fn
	t.subMu.Unlock()
	return id, func() {
		t.subMu.Lock()
		delete(t.subscribers, id)
		t.subMu.Unlock()
	}
}

// SubscribeLocal registers a callback invoked ONLY when a local span ends on this node
// (used by ClusterMesh to replicate local spans to peers without re-broadcasting remote spans).
func (t *Tracer) SubscribeLocal(fn func(SpanData)) (int, func()) {
	if t == nil || fn == nil {
		return 0, func() {}
	}
	t.subMu.Lock()
	t.nextSubID++
	id := t.nextSubID
	t.localHooks[id] = fn
	t.subMu.Unlock()
	return id, func() {
		t.subMu.Lock()
		delete(t.localHooks, id)
		t.subMu.Unlock()
	}
}

// TraceSpans returns all recorded SpanData belonging to traceID, sorted chronologically by StartUnixNano.
func (t *Tracer) TraceSpans(traceID string) []SpanData {
	if t == nil {
		return nil
	}
	traceID = strings.ToLower(strings.TrimSpace(traceID))
	t.mu.RLock()
	keys := t.byTrace[traceID]
	if len(keys) == 0 {
		t.mu.RUnlock()
		return nil
	}
	out := make([]SpanData, 0, len(keys))
	for _, k := range keys {
		if idx, ok := t.byKey[k]; ok && idx >= 0 && idx < len(t.spans) {
			out = append(out, t.spans[idx].Clone())
		}
	}
	t.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].StartUnixNano != out[j].StartUnixNano {
			return out[i].StartUnixNano < out[j].StartUnixNano
		}
		return out[i].SpanID < out[j].SpanID
	})
	return out
}

// AllSpans returns a copy of all spans currently stored in the Tracer.
func (t *Tracer) AllSpans() []SpanData {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	out := make([]SpanData, len(t.spans))
	for i, sp := range t.spans {
		out[i] = sp.Clone()
	}
	t.mu.RUnlock()
	return out
}

// RecentTraces returns up to limit TraceSummary items, ordered newest first.
func (t *Tracer) RecentTraces(limit int) []TraceSummary {
	if t == nil {
		return nil
	}
	if limit <= 0 {
		limit = 50
	}
	t.mu.RLock()
	traceIDs := make([]string, len(t.traceOrder))
	copy(traceIDs, t.traceOrder)
	t.mu.RUnlock()

	out := make([]TraceSummary, 0, min(limit, len(traceIDs)))
	for i := len(traceIDs) - 1; i >= 0 && len(out) < limit; i-- {
		tid := traceIDs[i]
		spans := t.TraceSpans(tid)
		if len(spans) == 0 {
			continue
		}
		out = append(out, summarizeTrace(tid, spans))
	}
	return out
}

func summarizeTrace(traceID string, spans []SpanData) TraceSummary {
	if len(spans) == 0 {
		return TraceSummary{TraceID: traceID}
	}
	spanIDSet := make(map[string]SpanData, len(spans))
	for _, sp := range spans {
		spanIDSet[sp.SpanID] = sp
	}
	root := spans[0]
	minStart := spans[0].StartUnixNano
	maxEnd := spans[0].EndUnixNano
	errCount := 0
	crossNodeHops := 0
	nodeSet := make(map[string]bool)
	transportSet := make(map[string]bool)

	for _, sp := range spans {
		if sp.ParentSpanID == "" {
			root = sp
		} else if _, hasParent := spanIDSet[sp.ParentSpanID]; !hasParent && root.ParentSpanID != "" {
			root = sp
		}
		if sp.StartUnixNano < minStart {
			minStart = sp.StartUnixNano
		}
		if sp.EndUnixNano > maxEnd {
			maxEnd = sp.EndUnixNano
		}
		if sp.Status == StatusError {
			errCount++
		}
		if sp.NodeID != "" {
			nodeSet[sp.NodeID] = true
		}
		if sp.Transport != "" {
			transportSet[sp.Transport] = true
		}
		if sp.ParentSpanID != "" {
			if parent, ok := spanIDSet[sp.ParentSpanID]; ok && parent.NodeID != "" && sp.NodeID != "" && parent.NodeID != sp.NodeID {
				crossNodeHops++
			} else if sp.ParentNodeID != "" && sp.NodeID != "" && sp.ParentNodeID != sp.NodeID {
				crossNodeHops++
			}
		}
	}

	nodes := make([]string, 0, len(nodeSet))
	for n := range nodeSet {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)

	transports := make([]string, 0, len(transportSet))
	for tr := range transportSet {
		transports = append(transports, tr)
	}
	sort.Strings(transports)

	status := StatusOK
	if errCount > 0 {
		status = StatusError
	}
	durNano := maxEnd - minStart
	if durNano < 0 {
		durNano = root.DurationNano
	}
	return TraceSummary{
		TraceID:       traceID,
		RootSpanID:    root.SpanID,
		RootName:      root.Name,
		RootService:   root.ServiceName,
		RootNodeID:    root.NodeID,
		RootTransport: root.Transport,
		StartTime:     time.Unix(0, minStart).UTC(),
		EndTime:       time.Unix(0, maxEnd).UTC(),
		DurationMs:    float64(durNano) / 1e6,
		SpanCount:     len(spans),
		ErrorCount:    errCount,
		Nodes:         nodes,
		Transports:    transports,
		CrossNodeHops: crossNodeHops,
		Status:        status,
	}
}

// Stats returns live statistics for the Tracer.
func (t *Tracer) Stats() TracerStats {
	if t == nil {
		return TracerStats{}
	}
	t.mu.RLock()
	storedSpans := len(t.spans)
	storedTraces := len(t.byTrace)
	nodeSet := make(map[string]bool)
	transportSet := make(map[string]bool)
	for _, sp := range t.spans {
		if sp.NodeID != "" {
			nodeSet[sp.NodeID] = true
		}
		if sp.Transport != "" {
			transportSet[sp.Transport] = true
		}
	}
	svc := t.cfg.ServiceName
	nid := t.cfg.NodeID
	t.mu.RUnlock()

	t.subMu.RLock()
	activeSubs := len(t.subscribers)
	t.subMu.RUnlock()

	nodes := make([]string, 0, len(nodeSet))
	for n := range nodeSet {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)

	transports := make([]string, 0, len(transportSet))
	for tr := range transportSet {
		transports = append(transports, tr)
	}
	sort.Strings(transports)

	return TracerStats{
		ServiceName:         svc,
		NodeID:              nid,
		StoredSpans:         storedSpans,
		StoredTraces:        storedTraces,
		TotalSpansStarted:   t.spansStarted.Load(),
		TotalSpansEnded:     t.spansEnded.Load(),
		RemoteSpansIngested: t.remoteIngested.Load(),
		ActiveSubscribers:   activeSubs,
		KnownNodes:          nodes,
		KnownTransports:     transports,
	}
}

// =============================================================================
// OpenTelemetry OTLP/JSON Export (v1/traces resourceSpans Schema)
// =============================================================================

type otlpKeyValue struct {
	Key   string         `json:"key"`
	Value map[string]any `json:"value"`
}

func toOTLPAttributes(attrs map[string]any) []otlpKeyValue {
	if len(attrs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]otlpKeyValue, 0, len(keys))
	for _, k := range keys {
		v := attrs[k]
		var valMap map[string]any
		switch tv := v.(type) {
		case string:
			valMap = map[string]any{"stringValue": tv}
		case bool:
			valMap = map[string]any{"boolValue": tv}
		case int:
			valMap = map[string]any{"intValue": strconv.Itoa(tv)}
		case int64:
			valMap = map[string]any{"intValue": strconv.FormatInt(tv, 10)}
		case uint64:
			valMap = map[string]any{"intValue": strconv.FormatUint(tv, 10)}
		case float64:
			valMap = map[string]any{"doubleValue": tv}
		default:
			valMap = map[string]any{"stringValue": fmt.Sprint(tv)}
		}
		out = append(out, otlpKeyValue{Key: k, Value: valMap})
	}
	return out
}

// ExportOTLPJSON exports either a single trace (when traceIDFilter != "") or all stored spans
// in the standard OpenTelemetry OTLP/JSON v1/traces `resourceSpans` wire format.
func (t *Tracer) ExportOTLPJSON(traceIDFilter string) ([]byte, error) {
	var spans []SpanData
	if strings.TrimSpace(traceIDFilter) != "" {
		spans = t.TraceSpans(traceIDFilter)
	} else {
		spans = t.AllSpans()
	}
	return ExportSpansOTLPJSON(spans)
}

// ExportSpansOTLPJSON serializes a slice of SpanData into OpenTelemetry OTLP/JSON `resourceSpans` format,
// grouping spans by (ServiceName, NodeID) resource attributes.
func ExportSpansOTLPJSON(spans []SpanData) ([]byte, error) {
	type groupKey struct {
		Service string
		Node    string
	}
	grouped := make(map[groupKey][]SpanData)
	var groupOrder []groupKey
	for _, sp := range spans {
		gk := groupKey{Service: sp.ServiceName, Node: sp.NodeID}
		if _, exists := grouped[gk]; !exists {
			groupOrder = append(groupOrder, gk)
		}
		grouped[gk] = append(grouped[gk], sp)
	}

	resourceSpans := make([]map[string]any, 0, len(groupOrder))
	for _, gk := range groupOrder {
		groupSpans := grouped[gk]
		otlpSpans := make([]map[string]any, 0, len(groupSpans))
		for _, sp := range groupSpans {
			mergedAttrs := make(map[string]any, len(sp.Attributes)+2)
			for k, v := range sp.Attributes {
				mergedAttrs[k] = v
			}
			if sp.Transport != "" {
				mergedAttrs["network.transport"] = sp.Transport
			}
			if sp.NodeID != "" {
				mergedAttrs["rawgo.node.id"] = sp.NodeID
			}
			events := make([]map[string]any, 0, len(sp.Events))
			for _, ev := range sp.Events {
				events = append(events, map[string]any{
					"name":         ev.Name,
					"timeUnixNano": strconv.FormatInt(ev.TimeUnixNano, 10),
					"attributes":   toOTLPAttributes(ev.Attributes),
				})
			}
			links := make([]map[string]any, 0, len(sp.Links))
			for _, lk := range sp.Links {
				links = append(links, map[string]any{
					"traceId":    lk.TraceID,
					"spanId":     lk.SpanID,
					"traceState": lk.TraceState,
					"attributes": toOTLPAttributes(lk.Attributes),
				})
			}
			otlpSpans = append(otlpSpans, map[string]any{
				"traceId":           sp.TraceID,
				"spanId":            sp.SpanID,
				"parentSpanId":      sp.ParentSpanID,
				"traceState":        sp.TraceState,
				"name":              sp.Name,
				"kind":              sp.Kind.otlpEnum(),
				"startTimeUnixNano": strconv.FormatInt(sp.StartUnixNano, 10),
				"endTimeUnixNano":   strconv.FormatInt(sp.EndUnixNano, 10),
				"attributes":        toOTLPAttributes(mergedAttrs),
				"events":            events,
				"links":             links,
				"status": map[string]any{
					"code":    sp.Status.otlpEnum(),
					"message": sp.StatusMessage,
				},
			})
		}

		resAttrs := map[string]any{
			"service.name":        gk.Service,
			"service.instance.id": gk.Node,
			"telemetry.sdk.name":  "rawgo-telemetry",
			"telemetry.sdk.language": "go",
		}
		resourceSpans = append(resourceSpans, map[string]any{
			"resource": map[string]any{
				"attributes": toOTLPAttributes(resAttrs),
			},
			"scopeSpans": []map[string]any{
				{
					"scope": map[string]any{
						"name":    "github.com/ericsonweah/rawgo/primitives/telemetry",
						"version": "v0.1.0",
					},
					"spans": otlpSpans,
				},
			},
		})
	}

	payload := map[string]any{
		"resourceSpans": resourceSpans,
	}
	return json.MarshalIndent(payload, "", "  ")
}
