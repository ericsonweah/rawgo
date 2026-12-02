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
	Name         string         `json:"name"`
	Timestamp    time.Time      `json:"timestamp"`
	TimeUnixNano int64          `json:"time_unix_nano"`
	Attributes   map[string]any `json:"attributes,omitempty"`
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
	AttrCap     int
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
	mu       sync.Mutex
	tracer   *Tracer
	data     SpanData
	cachedTP string
	ended    bool
	carrier  spanCarrierContext
}

// SpanContext returns the W3C SpanContext for this Span.
func (s *Span) SpanContext() SpanContext {
	if s == nil {
		return SpanContext{}
	}
	return SpanContext{
		TraceID:      s.data.TraceID,
		SpanID:       s.data.SpanID,
		ParentSpanID: s.data.ParentSpanID,
		TraceFlags:   s.data.TraceFlags,
		TraceState:   s.data.TraceState,
		NodeID:       s.data.NodeID,
		ServiceName:  s.data.ServiceName,
		cachedTP:     s.cachedTP,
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

var (
	boxedEmptyStr any = ""
	boxedGET      any = "GET"
	boxedPOST     any = "POST"
	boxedPUT      any = "PUT"
	boxedDELETE   any = "DELETE"
	boxedPATCH    any = "PATCH"
	boxedHEAD     any = "HEAD"
	boxedOPTIONS  any = "OPTIONS"
	boxedSmallInt [1024]any
)

func init() {
	for i := range boxedSmallInt {
		boxedSmallInt[i] = i
	}
}

func boxStringValue(v string) any {
	switch v {
	case "":
		return boxedEmptyStr
	case "GET":
		return boxedGET
	case "POST":
		return boxedPOST
	case "PUT":
		return boxedPUT
	case "DELETE":
		return boxedDELETE
	case "PATCH":
		return boxedPATCH
	case "HEAD":
		return boxedHEAD
	case "OPTIONS":
		return boxedOPTIONS
	default:
		return v
	}
}

func boxIntValue(v int) any {
	if v >= 0 && v < len(boxedSmallInt) {
		return boxedSmallInt[v]
	}
	return v
}

// SetAttribute sets a single key-value attribute on the Span (subject to automatic secret redaction).
func (s *Span) SetAttribute(key string, value any) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	if !s.ended {
		if s.data.Attributes == nil {
			s.data.Attributes = make(map[string]any, 4)
		}
		s.data.Attributes[key] = s.redactValue(key, value)
	}
	s.mu.Unlock()
}

// SetAttributeString sets a string attribute on the Span without interface-boxing common string values at the call site.
func (s *Span) SetAttributeString(key, value string) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	if !s.ended {
		if s.data.Attributes == nil {
			s.data.Attributes = make(map[string]any, 4)
		}
		if (s.tracer != nil && s.tracer.shouldRedact(key)) || isDefaultSensitiveKey(key) {
			s.data.Attributes[key] = "[REDACTED]"
		} else {
			s.data.Attributes[key] = boxStringValue(value)
		}
	}
	s.mu.Unlock()
}

// SetAttributeInt sets an int attribute on the Span using pre-boxed static integers for 0..1023 (e.g. HTTP status codes).
func (s *Span) SetAttributeInt(key string, value int) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	if !s.ended {
		if s.data.Attributes == nil {
			s.data.Attributes = make(map[string]any, 4)
		}
		if (s.tracer != nil && s.tracer.shouldRedact(key)) || isDefaultSensitiveKey(key) {
			s.data.Attributes[key] = "[REDACTED]"
		} else {
			s.data.Attributes[key] = boxIntValue(value)
		}
	}
	s.mu.Unlock()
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
	snapshot := s.data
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

var defaultSensitiveTelemetryKeys = []string{
	"password", "passwd", "secret", "token", "api_key", "apikey", "authorization", "cookie", "set-cookie", "private_key",
}

func asciiLowerTrimIfNeeded(s string) string {
	start := 0
	for start < len(s) && s[start] <= ' ' {
		start++
	}
	end := len(s)
	for end > start && s[end-1] <= ' ' {
		end--
	}
	sub := s[start:end]
	hasUpper := false
	for i := 0; i < len(sub); i++ {
		c := sub[i]
		if c >= 0x80 {
			return strings.ToLower(strings.TrimSpace(s))
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return sub
	}
	return strings.ToLower(sub)
}

func isDefaultSensitiveKey(key string) bool {
	switch key {
	case "http.method", "http.path", "http.remote_addr", "http.user_agent",
		"http.route", "http.route_name", "http.status_code", "http.response_bytes",
		"rpc.transport", "rpc.route", "rpc.status_code", "peer.address",
		"db.system", "db.operation", "db.table", "db.time_travel",
		"messaging.system", "messaging.destination", "job.id", "job.type", "job.attempt", "job.origin_node_id":
		return false
	}
	lower := asciiLowerTrimIfNeeded(key)
	if len(lower) < 5 {
		return false
	}
	for _, secret := range defaultSensitiveTelemetryKeys {
		if strings.Contains(lower, secret) {
			return true
		}
	}
	return false
}

// =============================================================================
// Tracer Configuration, Ring Buffer Storage, Subscriptions & OTLP Export
// =============================================================================

// TailSamplingConfig configures bounded tail-aware span retention on a Tracer.
type TailSamplingConfig struct {
	Enabled            bool
	BaseSampleRate     float64       // 0.0..1.0 deterministic FNV-1a trace sample fraction
	AlwaysSampleErrors bool          // Always retain StatusError traces
	SlowThreshold      time.Duration // Always retain spans/traces >= SlowThreshold
}

// TracerConfig configures a Tracer instance.
type TracerConfig struct {
	ServiceName         string
	NodeID              string
	MaxSpans            int
	RedactKeys          []string
	BaggageSpanPrefixes []string // Optional allowlist prefixes (e.g. "tenant.", "release.") copied from W3C Baggage onto Span attributes
	TailSampling        TailSamplingConfig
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
	TraceID       string     `json:"trace_id"`
	RootSpanID    string     `json:"root_span_id"`
	RootName      string     `json:"root_name"`
	RootService   string     `json:"root_service"`
	RootNodeID    string     `json:"root_node_id"`
	RootTransport string     `json:"root_transport"`
	StartTime     time.Time  `json:"start_time"`
	EndTime       time.Time  `json:"end_time"`
	DurationMs    float64    `json:"duration_ms"`
	SpanCount     int        `json:"span_count"`
	ErrorCount    int        `json:"error_count"`
	Nodes         []string   `json:"nodes"`
	Transports    []string   `json:"transports"`
	CrossNodeHops int        `json:"cross_node_hops"`
	Status        StatusCode `json:"status"`
}

// TracerStats reports live telemetry collector statistics.
type TracerStats struct {
	ServiceName         string   `json:"service_name"`
	NodeID              string   `json:"node_id"`
	StoredSpans         int      `json:"stored_spans"`
	StoredTraces        int      `json:"stored_traces"`
	TotalSpansStarted   uint64   `json:"total_spans_started"`
	TotalSpansEnded     uint64   `json:"total_spans_ended"`
	RemoteSpansIngested uint64   `json:"remote_spans_ingested"`
	TailDroppedSpans    uint64   `json:"tail_dropped_spans"`
	ActiveSubscribers   int      `json:"active_subscribers"`
	KnownNodes          []string `json:"known_nodes"`
	KnownTransports     []string `json:"known_transports"`
}

type spanIDKey struct {
	traceID string
	spanID  string
}

type spanSubscriber struct {
	fn    func(SpanData)
	clone bool
}

// Tracer is a concurrency-safe, OpenTelemetry-compatible distributed tracer, span store,
// waterfall builder, and cluster flamegraph aggregator.
type Tracer struct {
	cfg       TracerConfig
	redactMap map[string]bool

	mu            sync.RWMutex
	defaultNodeTS string
	spans         []SpanData
	baseOffset    int
	byKey          map[spanIDKey]int      // {traceID, spanID} -> baseOffset + index in spans
	byTrace        map[string][]spanIDKey // traceID -> ordered list of {traceID, spanID}
	retainedTraces map[string]bool        // traceID -> promoted by error or SlowThreshold
	traceOrder     []string               // chronological traceIDs
	freeTraceKeys  [][]spanIDKey          // recycled []spanIDKey backing slices

	subMu       sync.RWMutex
	nextSubID   int
	subscribers map[int]spanSubscriber
	localHooks  map[int]spanSubscriber

	spansStarted   atomic.Uint64
	spansEnded     atomic.Uint64
	remoteIngested atomic.Uint64
	tailDropped    atomic.Uint64
	flightRecorder atomic.Pointer[FlightRecorder]
	exemplarHist   atomic.Pointer[ExemplarHistogram]
}

// SetFlightRecorder attaches (or detaches when nil) a retroactive black-box FlightRecorder
// that captures 100% of completed spans prior to tail-sampling eviction.
func (t *Tracer) SetFlightRecorder(fr *FlightRecorder) {
	if t != nil {
		t.flightRecorder.Store(fr)
	}
}

// FlightRecorder returns the attached *FlightRecorder (if any).
func (t *Tracer) FlightRecorder() *FlightRecorder {
	if t == nil {
		return nil
	}
	return t.flightRecorder.Load()
}

// SetExemplarHistogram attaches (or detaches when nil) an OpenMetrics 1.0 ExemplarHistogram.
func (t *Tracer) SetExemplarHistogram(eh *ExemplarHistogram) {
	if t != nil {
		t.exemplarHist.Store(eh)
	}
}

// ExemplarHistogram returns the attached *ExemplarHistogram (if any).
func (t *Tracer) ExemplarHistogram() *ExemplarHistogram {
	if t == nil {
		return nil
	}
	return t.exemplarHist.Load()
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
		cfg:            cfg,
		redactMap:      rm,
		defaultNodeTS:  "rawgo_node=" + strings.TrimSpace(cfg.NodeID),
		spans:          make([]SpanData, 0, 256),
		byKey:          make(map[spanIDKey]int, 256),
		byTrace:        make(map[string][]spanIDKey, 128),
		retainedTraces: make(map[string]bool, 64),
		subscribers:    make(map[int]spanSubscriber),
		localHooks:     make(map[int]spanSubscriber),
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
	clean := strings.TrimSpace(nodeID)
	t.mu.Lock()
	t.cfg.NodeID = clean
	t.defaultNodeTS = "rawgo_node=" + clean
	t.mu.Unlock()
}

func (t *Tracer) shouldRedact(key string) bool {
	if len(t.redactMap) == 0 {
		return false
	}
	return t.redactMap[asciiLowerTrimIfNeeded(key)]
}

// Start creates a new Span as a child of the active SpanContext in ctx (unless WithNewRoot() is passed)
// and returns a new context.Context containing the active Span.
func (t *Tracer) Start(ctx context.Context, name string, opts ...StartOption) (context.Context, *Span) {
	var scfg StartConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&scfg)
		}
	}
	return t.StartWithConfig(ctx, name, scfg)
}

// StartWithConfig creates a new Span from a stack-allocated StartConfig without functional option closure allocations.
func (t *Tracer) StartWithConfig(ctx context.Context, name string, scfg StartConfig) (context.Context, *Span) {
	if ctx == nil {
		ctx = context.Background()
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
	var defaultNodeTS string
	if t != nil {
		if serviceName == "" {
			serviceName = t.cfg.ServiceName
		}
		if nodeID == "" {
			t.mu.RLock()
			nodeID = t.cfg.NodeID
			defaultNodeTS = t.defaultNodeTS
			t.mu.RUnlock()
		} else {
			t.mu.RLock()
			if nodeID == t.cfg.NodeID {
				defaultNodeTS = t.defaultNodeTS
			}
			t.mu.RUnlock()
		}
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
	if len(traceFlags) != 2 {
		traceFlags = FlagSampled
	}
	var spanID, cachedTP string
	if !isValidTraceID(traceID) {
		cachedTP, traceID, spanID = newRootTraceparentAndIDs(traceFlags)
	} else {
		cachedTP, spanID = newChildTraceparentAndSpanID(traceID, traceFlags)
	}
	if defaultNodeTS != "" && (traceState == "" || traceState == defaultNodeTS) {
		traceState = defaultNodeTS
	} else {
		traceState = UpsertTracestate(traceState, "rawgo_node", nodeID)
	}

	var attrs map[string]any
	if scfg.AttrCap > 0 && len(scfg.Attributes) == 0 {
		attrs = make(map[string]any, scfg.AttrCap)
	}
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
		Attributes:    attrs,
	}
	if len(scfg.Links) > 0 {
		data.Links = append([]SpanLink(nil), scfg.Links...)
	}

	sp := &Span{
		tracer:   t,
		data:     data,
		cachedTP: cachedTP,
	}
	if len(scfg.Attributes) > 0 {
		sp.SetAttributes(scfg.Attributes)
	}
	if t != nil && len(t.cfg.BaggageSpanPrefixes) > 0 {
		if bag, ok := BaggageFromContext(ctx); ok {
			for _, m := range bag.members {
				for _, pfx := range t.cfg.BaggageSpanPrefixes {
					if strings.HasPrefix(m.Key, pfx) {
						sp.SetAttribute("baggage."+m.Key, m.Value)
						break
					}
				}
			}
		}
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

func tracePassesTailSampleRate(traceID string, rate float64) bool {
	if rate >= 1.0 {
		return true
	}
	if rate <= 0 {
		return false
	}
	h := uint64(14695981039346656037)
	for i := 0; i < len(traceID); i++ {
		h ^= uint64(traceID[i])
		h *= 1099511628211
	}
	return float64(h%1_000_000)/1_000_000.0 < rate
}

func (t *Tracer) isPrioritySpanLocked(sp SpanData) bool {
	if sp.Status == StatusError {
		return true
	}
	if t.cfg.TailSampling.SlowThreshold > 0 && sp.DurationNano >= int64(t.cfg.TailSampling.SlowThreshold) {
		return true
	}
	return t.retainedTraces[sp.TraceID]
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

	if isLocal {
		if fr := t.flightRecorder.Load(); fr != nil {
			fr.RecordSpan(data)
		}
		if eh := t.exemplarHist.Load(); eh != nil {
			eh.ObserveSpan(data)
		}
	}

	sk := spanIDKey{traceID: data.TraceID, spanID: data.SpanID}
	tsCfg := t.cfg.TailSampling
	isHighValue := (tsCfg.AlwaysSampleErrors && data.Status == StatusError) ||
		(tsCfg.SlowThreshold > 0 && data.DurationNano >= int64(tsCfg.SlowThreshold)) ||
		(!tsCfg.Enabled && data.Status == StatusError)

	t.mu.Lock()
	if isHighValue {
		t.retainedTraces[data.TraceID] = true
	}
	if tsCfg.Enabled && !isHighValue && !t.retainedTraces[data.TraceID] {
		if !tracePassesTailSampleRate(data.TraceID, tsCfg.BaseSampleRate) {
			t.mu.Unlock()
			if isLocal {
				t.spansEnded.Add(1)
			}
			t.tailDropped.Add(1)
			return false
		}
	}

	if logIdx, exists := t.byKey[sk]; exists {
		idx := logIdx - t.baseOffset
		// Already stored; update if newer EndUnixNano
		if idx >= 0 && idx < len(t.spans) && data.EndUnixNano > t.spans[idx].EndUnixNano {
			t.spans[idx] = data
		}
		t.mu.Unlock()
		return false
	}

	if len(t.spans) >= t.cfg.MaxSpans {
		t.evictOldestLocked(t.cfg.MaxSpans / 8)
	}

	logIdx := t.baseOffset + len(t.spans)
	t.spans = append(t.spans, data)
	t.byKey[sk] = logIdx
	if existingKeys, traceExists := t.byTrace[data.TraceID]; traceExists {
		t.byTrace[data.TraceID] = append(existingKeys, sk)
	} else {
		t.traceOrder = append(t.traceOrder, data.TraceID)
		var traceKeys []spanIDKey
		if nFree := len(t.freeTraceKeys); nFree > 0 {
			traceKeys = t.freeTraceKeys[nFree-1]
			t.freeTraceKeys[nFree-1] = nil
			t.freeTraceKeys = t.freeTraceKeys[:nFree-1]
			traceKeys = append(traceKeys[:0], sk)
		} else {
			traceKeys = make([]spanIDKey, 1, 4)
			traceKeys[0] = sk
		}
		t.byTrace[data.TraceID] = traceKeys
	}
	t.mu.Unlock()

	if isLocal {
		t.spansEnded.Add(1)
	}

	var stackSubs [4]spanSubscriber
	var stackLocals [4]spanSubscriber
	subs := stackSubs[:0]
	localFns := stackLocals[:0]

	t.subMu.RLock()
	for _, sub := range t.subscribers {
		subs = append(subs, sub)
	}
	if isLocal && len(t.localHooks) > 0 {
		for _, lh := range t.localHooks {
			localFns = append(localFns, lh)
		}
	}
	t.subMu.RUnlock()

	for _, lh := range localFns {
		if lh.clone {
			lh.fn(data.Clone())
		} else {
			lh.fn(data)
		}
	}
	for _, sub := range subs {
		if sub.clone {
			sub.fn(data.Clone())
		} else {
			sub.fn(data)
		}
	}
	return true
}

func (t *Tracer) evictOldestLocked(count int) {
	if count <= 0 || len(t.spans) == 0 {
		return
	}
	if count >= len(t.spans) {
		clear(t.spans)
		t.spans = t.spans[:0]
		t.baseOffset = 0
		clear(t.byKey)
		clear(t.byTrace)
		clear(t.retainedTraces)
		t.traceOrder = t.traceOrder[:0]
		return
	}

	// Check whether any candidate in the oldest window is a priority (error/slow) span.
	hasPriority := false
	for i := 0; i < count; i++ {
		if t.isPrioritySpanLocked(t.spans[i]) {
			hasPriority = true
			break
		}
	}

	if !hasPriority {
		for i := 0; i < count; i++ {
			ev := t.spans[i]
			delete(t.byKey, spanIDKey{traceID: ev.TraceID, spanID: ev.SpanID})
			if keys := t.byTrace[ev.TraceID]; len(keys) <= 1 {
				delete(t.byTrace, ev.TraceID)
				delete(t.retainedTraces, ev.TraceID)
				if cap(keys) >= 1 && cap(keys) <= 8 && len(t.freeTraceKeys) < 512 {
					clear(keys)
					t.freeTraceKeys = append(t.freeTraceKeys, keys[:0])
				}
			} else {
				keys[0] = spanIDKey{}
				t.byTrace[ev.TraceID] = keys[1:]
			}
		}
		rem := len(t.spans) - count
		copy(t.spans, t.spans[count:])
		clear(t.spans[rem:])
		t.spans = t.spans[:rem]
		t.baseOffset += count
	} else {
		// Evict up to `count` oldest non-priority spans first; only evict priority spans if forced.
		evictIdx := make([]bool, len(t.spans))
		removed := 0
		for i := 0; i < len(t.spans) && removed < count; i++ {
			if !t.isPrioritySpanLocked(t.spans[i]) {
				evictIdx[i] = true
				removed++
			}
		}
		for i := 0; i < len(t.spans) && removed < count; i++ {
			if !evictIdx[i] {
				evictIdx[i] = true
				removed++
			}
		}
		clear(t.byKey)
		clear(t.byTrace)
		writePos := 0
		for i, sp := range t.spans {
			if evictIdx[i] {
				continue
			}
			t.spans[writePos] = sp
			sk := spanIDKey{traceID: sp.TraceID, spanID: sp.SpanID}
			t.byKey[sk] = writePos
			t.byTrace[sp.TraceID] = append(t.byTrace[sp.TraceID], sk)
			writePos++
		}
		clear(t.spans[writePos:])
		t.spans = t.spans[:writePos]
		t.baseOffset = 0
		for tid := range t.retainedTraces {
			if _, ok := t.byTrace[tid]; !ok {
				delete(t.retainedTraces, tid)
			}
		}
	}

	dst := t.traceOrder[:0]
	for _, tid := range t.traceOrder {
		if _, ok := t.byTrace[tid]; ok {
			dst = append(dst, tid)
		}
	}
	clear(t.traceOrder[len(dst):])
	t.traceOrder = dst
}

// Subscribe registers a callback invoked whenever any span (local or remote) is recorded.
// It returns a subscription ID and an unsubscribe function.
func (t *Tracer) Subscribe(fn func(SpanData)) (int, func()) {
	return t.subscribeInternal(fn, true)
}

func (t *Tracer) subscribeInternal(fn func(SpanData), clone bool) (int, func()) {
	if t == nil || fn == nil {
		return 0, func() {}
	}
	t.subMu.Lock()
	t.nextSubID++
	id := t.nextSubID
	t.subscribers[id] = spanSubscriber{fn: fn, clone: clone}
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
	return t.SubscribeLocalReadOnly(fn, true)
}

// SubscribeLocalReadOnly registers a local span completion callback and skips cloning SpanData when clone is false.
func (t *Tracer) SubscribeLocalReadOnly(fn func(SpanData), clone bool) (int, func()) {
	if t == nil || fn == nil {
		return 0, func() {}
	}
	t.subMu.Lock()
	t.nextSubID++
	id := t.nextSubID
	t.localHooks[id] = spanSubscriber{fn: fn, clone: clone}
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
		if logIdx, ok := t.byKey[k]; ok {
			if idx := logIdx - t.baseOffset; idx >= 0 && idx < len(t.spans) {
				out = append(out, t.spans[idx].Clone())
			}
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
		TailDroppedSpans:    t.tailDropped.Load(),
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
			"service.name":           gk.Service,
			"service.instance.id":    gk.Node,
			"telemetry.sdk.name":     "rawgo-telemetry",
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
