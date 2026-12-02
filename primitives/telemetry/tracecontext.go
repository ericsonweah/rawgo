// Package telemetry provides a zero-dependency, OpenTelemetry-compatible distributed
// tracing engine, W3C Trace Context (traceparent/tracestate) & Envelope v1 propagator,
// OTLP/JSON exporter, multi-node trace waterfall analyzer, and cluster flamegraph generator.
package telemetry

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	mathrandv2 "math/rand/v2"
	"net/http"
	"net/textproto"
	"strings"
)

const (
	// TraceContextVersion is the supported W3C traceparent version ("00").
	TraceContextVersion = "00"

	// HeaderTraceparent is the canonical W3C Trace Context header key.
	HeaderTraceparent = "traceparent"
	// HeaderTracestate is the canonical W3C Trace Context state header key.
	HeaderTracestate = "tracestate"
	// HeaderTraceID is a convenience correlation header mirroring the active 32-hex TraceID.
	HeaderTraceID = "x-trace-id"
	// HeaderSpanID is a convenience header mirroring the active 16-hex SpanID.
	HeaderSpanID = "x-span-id"
	// HeaderNodeID identifies the originating or responding cluster node.
	HeaderNodeID = "x-node-id"

	// FlagSampled indicates the trace is sampled (0x01).
	FlagSampled = "01"
	// FlagNotSampled indicates the trace is not sampled (0x00).
	FlagNotSampled = "00"

	zeroTraceID = "00000000000000000000000000000000"
	zeroSpanID  = "0000000000000000"
)

var (
	// ErrInvalidTraceparent is returned when a W3C traceparent header is malformed.
	ErrInvalidTraceparent = errors.New("telemetry: invalid W3C traceparent header")
	// ErrInvalidTracestate is returned when a W3C tracestate header violates key/value syntax rules.
	ErrInvalidTracestate = errors.New("telemetry: invalid W3C tracestate header")
)

// SpanContext represents an immutable W3C Trace Context identifier tuple capable of
// propagating across in-process contexts, HTTP headers, WebSocket envelopes, TCP/UDP
// Envelope v1 metadata, background Queue jobs, and ClusterMesh RPCs.
type SpanContext struct {
	TraceID      string `json:"trace_id"`
	SpanID       string `json:"span_id"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	TraceFlags   string `json:"trace_flags"`
	TraceState   string `json:"trace_state,omitempty"`
	NodeID       string `json:"node_id,omitempty"`
	ServiceName  string `json:"service_name,omitempty"`
	Remote       bool   `json:"remote,omitempty"`
	cachedTP     string
}

// IsValid reports whether both TraceID (32 hex) and SpanID (16 hex) are valid and non-zero.
func (sc SpanContext) IsValid() bool {
	return isValidTraceID(sc.TraceID) && isValidSpanID(sc.SpanID)
}

// IsSampled reports whether the W3C sampled bit (0x01) is set in TraceFlags.
func (sc SpanContext) IsSampled() bool {
	if len(sc.TraceFlags) != 2 {
		return true
	}
	if !isLowerHex(sc.TraceFlags) && !isHexASCII(sc.TraceFlags) {
		return false
	}
	lo := sc.TraceFlags[1]
	var nib byte
	switch {
	case lo >= '0' && lo <= '9':
		nib = lo - '0'
	case lo >= 'a' && lo <= 'f':
		nib = lo - 'a' + 10
	case lo >= 'A' && lo <= 'F':
		nib = lo - 'A' + 10
	default:
		return false
	}
	return (nib & 0x01) == 0x01
}

func isHexASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

// Traceparent formats the SpanContext as a canonical W3C traceparent string ("00-<trace_id>-<span_id>-<flags>").
func (sc SpanContext) Traceparent() string {
	return FormatTraceparent(sc)
}

// NewTraceID generates a random 16-byte (32-hex) W3C TraceID using Go's runtime per-M ChaCha8 generator.
func NewTraceID() string {
	u0 := mathrandv2.Uint64()
	u1 := mathrandv2.Uint64()
	if u0 == 0 && u1 == 0 {
		u1 = 1
	}
	var b [16]byte
	binary.LittleEndian.PutUint64(b[0:8], u0)
	binary.LittleEndian.PutUint64(b[8:16], u1)
	var dst [32]byte
	hex.Encode(dst[:], b[:])
	return string(dst[:])
}

// NewSpanID generates a random 8-byte (16-hex) W3C SpanID using Go's runtime per-M ChaCha8 generator.
func NewSpanID() string {
	u0 := mathrandv2.Uint64()
	if u0 == 0 {
		u0 = 1
	}
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], u0)
	var dst [16]byte
	hex.Encode(dst[:], b[:])
	return string(dst[:])
}

func newRootTraceparentAndIDs(flags string) (tp, traceID, spanID string) {
	if len(flags) != 2 || !isLowerHex(flags) {
		flags = FlagSampled
	}
	u0 := mathrandv2.Uint64()
	u1 := mathrandv2.Uint64()
	if u0 == 0 && u1 == 0 {
		u1 = 1
	}
	s0 := mathrandv2.Uint64()
	if s0 == 0 {
		s0 = 1
	}
	var raw [24]byte
	binary.LittleEndian.PutUint64(raw[0:8], u0)
	binary.LittleEndian.PutUint64(raw[8:16], u1)
	binary.LittleEndian.PutUint64(raw[16:24], s0)

	var buf [55]byte
	buf[0] = '0'
	buf[1] = '0'
	buf[2] = '-'
	hex.Encode(buf[3:35], raw[0:16])
	buf[35] = '-'
	hex.Encode(buf[36:52], raw[16:24])
	buf[52] = '-'
	buf[53] = flags[0]
	buf[54] = flags[1]
	tp = string(buf[:])
	return tp, tp[3:35], tp[36:52]
}

func newChildTraceparentAndSpanID(traceID, flags string) (tp, spanID string) {
	if len(flags) != 2 || !isLowerHex(flags) {
		flags = FlagSampled
	}
	s0 := mathrandv2.Uint64()
	if s0 == 0 {
		s0 = 1
	}
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], s0)
	var buf [55]byte
	buf[0] = '0'
	buf[1] = '0'
	buf[2] = '-'
	copy(buf[3:35], traceID)
	buf[35] = '-'
	hex.Encode(buf[36:52], raw[:])
	buf[52] = '-'
	buf[53] = flags[0]
	buf[54] = flags[1]
	tp = string(buf[:])
	return tp, tp[36:52]
}

// ParseTraceparent parses and validates a W3C Trace Context traceparent header:
// "00-<32-lowercase-hex-trace-id>-<16-lowercase-hex-span-id>-<2-lowercase-hex-flags>".
func ParseTraceparent(raw string) (SpanContext, error) {
	s := strings.TrimSpace(raw)
	if len(s) < 55 {
		return SpanContext{}, ErrInvalidTraceparent
	}
	if s[2] != '-' || s[35] != '-' || s[52] != '-' {
		return SpanContext{}, ErrInvalidTraceparent
	}
	ver := s[0:2]
	if !isLowerHex(ver) || ver == "ff" {
		return SpanContext{}, fmt.Errorf("%w: unsupported version %q", ErrInvalidTraceparent, ver)
	}
	if ver == TraceContextVersion && len(s) != 55 {
		return SpanContext{}, fmt.Errorf("%w: version 00 requires exactly 4 fields", ErrInvalidTraceparent)
	}
	if len(s) > 55 && s[55] != '-' {
		return SpanContext{}, ErrInvalidTraceparent
	}
	traceID := s[3:35]
	spanID := s[36:52]
	flags := s[53:55]
	if !isValidTraceID(traceID) {
		return SpanContext{}, fmt.Errorf("%w: invalid trace-id %q", ErrInvalidTraceparent, traceID)
	}
	if !isValidSpanID(spanID) {
		return SpanContext{}, fmt.Errorf("%w: invalid parent-id %q", ErrInvalidTraceparent, spanID)
	}
	if !isLowerHex(flags) {
		return SpanContext{}, fmt.Errorf("%w: invalid trace-flags %q", ErrInvalidTraceparent, flags)
	}
	var cached string
	if len(s) == 55 && ver == TraceContextVersion {
		cached = s
	}
	return SpanContext{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: flags,
		Remote:     true,
		cachedTP:   cached,
	}, nil
}

// FormatTraceparent formats sc into a canonical W3C traceparent string.
func FormatTraceparent(sc SpanContext) string {
	if !sc.IsValid() {
		return ""
	}
	flags := sc.TraceFlags
	if len(flags) != 2 || !isLowerHex(flags) {
		flags = FlagSampled
	}
	if len(sc.cachedTP) == 55 &&
		sc.cachedTP[3:35] == sc.TraceID &&
		sc.cachedTP[36:52] == sc.SpanID &&
		sc.cachedTP[53:55] == flags {
		return sc.cachedTP
	}
	var buf [55]byte
	buf[0] = '0'
	buf[1] = '0'
	buf[2] = '-'
	copy(buf[3:35], sc.TraceID)
	buf[35] = '-'
	copy(buf[36:52], sc.SpanID)
	buf[52] = '-'
	copy(buf[53:55], flags)
	return string(buf[:])
}

// TraceStateEntry represents a single vendor key=value pair in a W3C tracestate header.
type TraceStateEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ParseTracestate parses a W3C tracestate header ("k1=v1,k2=v2") into ordered entries (up to 32).
func ParseTracestate(raw string) ([]TraceStateEntry, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]TraceStateEntry, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		member := strings.TrimSpace(part)
		if member == "" {
			continue
		}
		eq := strings.IndexByte(member, '=')
		if eq <= 0 || eq == len(member)-1 {
			return nil, fmt.Errorf("%w: malformed member %q", ErrInvalidTracestate, member)
		}
		k := strings.TrimSpace(member[:eq])
		v := strings.TrimSpace(member[eq+1:])
		if k == "" || v == "" || len(k) > 256 || len(v) > 256 {
			return nil, fmt.Errorf("%w: invalid key/value length in %q", ErrInvalidTracestate, member)
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, TraceStateEntry{Key: k, Value: v})
		if len(out) >= 32 {
			break
		}
	}
	return out, nil
}

// FormatTracestate serializes ordered TraceStateEntry pairs into a canonical W3C tracestate string.
func FormatTracestate(entries []TraceStateEntry) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	limit := len(entries)
	if limit > 32 {
		limit = 32
	}
	for i := 0; i < limit; i++ {
		k := strings.TrimSpace(entries[i].Key)
		v := strings.TrimSpace(entries[i].Value)
		if k == "" || v == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(v)
	}
	return b.String()
}

// UpsertTracestate inserts or updates a key=value pair at the front of a W3C tracestate string.
func UpsertTracestate(raw, key, value string) string {
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	if key == "" || value == "" {
		return raw
	}
	if raw == "" {
		return key + "=" + value
	}
	if len(raw) == len(key)+1+len(value) && strings.HasPrefix(raw, key) && raw[len(key)] == '=' && strings.HasSuffix(raw, value) {
		return raw
	}
	existing, _ := ParseTracestate(raw)
	out := make([]TraceStateEntry, 0, len(existing)+1)
	out = append(out, TraceStateEntry{Key: key, Value: value})
	for _, e := range existing {
		if e.Key != key {
			out = append(out, e)
		}
	}
	return FormatTracestate(out)
}

func isValidTraceID(s string) bool {
	return len(s) == 32 && s != zeroTraceID && isLowerHex(s)
}

func isValidSpanID(s string) bool {
	return len(s) == 16 && s != zeroSpanID && isLowerHex(s)
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

// =============================================================================
// Carrier Propagation (HTTP Headers, TCP/UDP/WS Envelopes, Queue Job Metadata)
// =============================================================================

// Carrier is the key-value carrier interface for injecting and extracting W3C Trace Context.
type Carrier interface {
	Get(key string) string
	Set(key, value string)
}

// HTTPCarrier adapts net/http.Header to Carrier.
type HTTPCarrier http.Header

func equalFoldASCII(a, lowerB string) bool {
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

func firstNonEmptyCarrierSlice(vals []string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (c HTTPCarrier) lookupFold(lowerKey string) string {
	for k, vals := range c {
		if len(vals) > 0 && equalFoldASCII(k, lowerKey) {
			if v := firstNonEmptyCarrierSlice(vals); v != "" {
				return v
			}
		}
	}
	return ""
}

// Get retrieves a header value case-insensitively (including non-canonical raw http.Header map keys
// and multi-element slices with leading empty values).
func (c HTTPCarrier) Get(key string) string {
	if len(c) == 0 {
		return ""
	}
	switch key {
	case HeaderTraceparent, "Traceparent":
		if v := firstNonEmptyCarrierSlice(c["Traceparent"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["traceparent"]); v != "" {
			return v
		}
		return c.lookupFold("traceparent")
	case HeaderTracestate, "Tracestate":
		if v := firstNonEmptyCarrierSlice(c["Tracestate"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["tracestate"]); v != "" {
			return v
		}
		return c.lookupFold("tracestate")
	case HeaderTraceID, "X-Trace-Id":
		if v := firstNonEmptyCarrierSlice(c["X-Trace-Id"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["X-Trace-ID"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["x-trace-id"]); v != "" {
			return v
		}
		return c.lookupFold("x-trace-id")
	case HeaderSpanID, "X-Span-Id":
		if v := firstNonEmptyCarrierSlice(c["X-Span-Id"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["X-Span-ID"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["x-span-id"]); v != "" {
			return v
		}
		return c.lookupFold("x-span-id")
	case HeaderNodeID, "X-Node-Id":
		if v := firstNonEmptyCarrierSlice(c["X-Node-Id"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["X-Node-ID"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["x-node-id"]); v != "" {
			return v
		}
		return c.lookupFold("x-node-id")
	case "trace_id":
		if v := firstNonEmptyCarrierSlice(c["Trace_id"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["trace_id"]); v != "" {
			return v
		}
		return c.lookupFold("trace_id")
	case HeaderBaggage, "Baggage":
		if v := firstNonEmptyCarrierSlice(c["Baggage"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["baggage"]); v != "" {
			return v
		}
		return c.lookupFold("baggage")
	case "origin_node_id":
		if v := firstNonEmptyCarrierSlice(c["Origin_node_id"]); v != "" {
			return v
		}
		if v := firstNonEmptyCarrierSlice(c["origin_node_id"]); v != "" {
			return v
		}
		return c.lookupFold("origin_node_id")
	}
	if v := firstNonEmptyCarrierSlice(c[textproto.CanonicalMIMEHeaderKey(key)]); v != "" {
		return v
	}
	return c.lookupFold(strings.ToLower(key))
}

// Set sets a header value.
func (c HTTPCarrier) Set(key, value string) {
	if c == nil {
		return
	}
	switch key {
	case HeaderTraceparent, "Traceparent":
		s := []string{value}
		c["Traceparent"] = s
		c["traceparent"] = s
		return
	case HeaderTracestate, "Tracestate":
		s := []string{value}
		c["Tracestate"] = s
		c["tracestate"] = s
		return
	case HeaderBaggage, "Baggage":
		s := []string{value}
		c["Baggage"] = s
		c["baggage"] = s
		return
	case HeaderTraceID, "X-Trace-Id":
		c["X-Trace-Id"] = []string{value}
		return
	case HeaderSpanID, "X-Span-Id":
		c["X-Span-Id"] = []string{value}
		return
	case HeaderNodeID, "X-Node-Id":
		c["X-Node-Id"] = []string{value}
		return
	}
	if strings.EqualFold(key, HeaderTraceparent) || strings.EqualFold(key, HeaderTracestate) {
		http.Header(c).Set(key, value)
		c[strings.ToLower(key)] = []string{value}
		return
	}
	http.Header(c).Set(key, value)
}

// MapCarrier adapts a map[string]string (such as TCP/UDP/WS Envelope v1 Metadata
// or queue.Job.Metadata) to Carrier.
type MapCarrier map[string]string

// Get looks up key (and its lowercase form) in the map.
func (c MapCarrier) Get(key string) string {
	if c == nil {
		return ""
	}
	if v, ok := c[key]; ok && v != "" {
		return v
	}
	if v, ok := c[strings.ToLower(key)]; ok && v != "" {
		return v
	}
	for k, v := range c {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

// Set writes key=value into the map.
func (c MapCarrier) Set(key, value string) {
	if c == nil {
		return
	}
	c[key] = value
}

// Inject writes the active SpanContext and W3C Baggage from ctx into carrier.
func Inject(ctx context.Context, carrier Carrier) bool {
	if ctx == nil || carrier == nil {
		return false
	}
	injectedBag := false
	if bag, hasBag := BaggageFromContext(ctx); hasBag && bag.Len() > 0 {
		if encoded := bag.String(); encoded != "" {
			carrier.Set(HeaderBaggage, encoded)
			injectedBag = true
		}
	}
	sc, ok := SpanContextFromContext(ctx)
	if !ok || !sc.IsValid() {
		return injectedBag
	}
	carrier.Set(HeaderTraceparent, FormatTraceparent(sc))
	if sc.TraceState != "" {
		carrier.Set(HeaderTracestate, sc.TraceState)
	}
	carrier.Set(HeaderTraceID, sc.TraceID)
	carrier.Set(HeaderSpanID, sc.SpanID)
	if sc.NodeID != "" {
		carrier.Set(HeaderNodeID, sc.NodeID)
	}
	return true
}

// Extract reads W3C traceparent, tracestate, and baggage from carrier and returns an updated
// context.Context and SpanContext. If no valid traceparent is present, it checks x-trace-id as a fallback correlation ID.
func Extract(ctx context.Context, carrier Carrier) (context.Context, SpanContext) {
	if ctx == nil {
		ctx = context.Background()
	}
	if carrier == nil {
		return ctx, SpanContext{}
	}
	if rawBag := strings.TrimSpace(carrier.Get(HeaderBaggage)); rawBag != "" {
		if bag, bagErr := ParseBaggage(rawBag); bagErr == nil && bag.Len() > 0 {
			ctx = ContextWithBaggage(ctx, bag)
		}
	}
	rawTP := strings.TrimSpace(carrier.Get(HeaderTraceparent))
	if rawTP != "" {
		if sc, err := ParseTraceparent(rawTP); err == nil {
			if ts := strings.TrimSpace(carrier.Get(HeaderTracestate)); ts != "" {
				if entries, tsErr := ParseTracestate(ts); tsErr == nil {
					sc.TraceState = FormatTracestate(entries)
				}
			}
			if nodeID := strings.TrimSpace(carrier.Get(HeaderNodeID)); nodeID != "" {
				sc.NodeID = nodeID
			} else if nodeID := strings.TrimSpace(carrier.Get("origin_node_id")); nodeID != "" {
				sc.NodeID = nodeID
			}
			return ContextWithSpanContext(ctx, sc), sc
		}
	}
	// Fallback: if caller passed a raw 32-hex x-trace-id or trace_id without full traceparent
	for _, k := range []string{HeaderTraceID, "trace_id"} {
		candidate := strings.ToLower(strings.TrimSpace(carrier.Get(k)))
		if isValidTraceID(candidate) {
			parentSpan := strings.ToLower(strings.TrimSpace(carrier.Get(HeaderSpanID)))
			if !isValidSpanID(parentSpan) {
				parentSpan = NewSpanID()
			}
			sc := SpanContext{
				TraceID:    candidate,
				SpanID:     parentSpan,
				TraceFlags: FlagSampled,
				NodeID:     strings.TrimSpace(carrier.Get(HeaderNodeID)),
				Remote:     true,
			}
			return ContextWithSpanContext(ctx, sc), sc
		}
	}
	return ctx, SpanContext{}
}

type spanContextKey struct{}
type activeSpanKey struct{}
type activeTracerKey struct{}

// ContextWithTracer attaches tracer to ctx so downstream outbound client hooks record spans on the originating node's Tracer.
func ContextWithTracer(ctx context.Context, tracer *Tracer) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if tracer == nil {
		return ctx
	}
	return context.WithValue(ctx, activeTracerKey{}, tracer)
}

// TracerFromContext returns the *Tracer associated with ctx (either from the active *Span or ContextWithTracer).
func TracerFromContext(ctx context.Context) *Tracer {
	if ctx == nil {
		return nil
	}
	if sp := SpanFromContext(ctx); sp != nil && sp.tracer != nil {
		return sp.tracer
	}
	if tr, ok := ctx.Value(activeTracerKey{}).(*Tracer); ok {
		return tr
	}
	return nil
}

// ContextWithSpanContext attaches sc to ctx.
func ContextWithSpanContext(ctx context.Context, sc SpanContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, spanContextKey{}, sc)
}

type spanCarrierContext struct {
	context.Context
	span *Span
}

func (c *spanCarrierContext) Value(key any) any {
	switch key {
	case activeSpanKey{}:
		return c.span
	case activeTracerKey{}:
		if c.span != nil && c.span.tracer != nil {
			return c.span.tracer
		}
	case spanContextKey{}:
		if c.span != nil {
			return c.span.SpanContext()
		}
	}
	return c.Context.Value(key)
}

// ContextWithSpan attaches an active *Span (and its SpanContext and Tracer) to ctx.
func ContextWithSpan(ctx context.Context, span *Span) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if span == nil {
		return ctx
	}
	if span.carrier.Context == nil {
		span.carrier.Context = ctx
		span.carrier.span = span
		return &span.carrier
	}
	return &spanCarrierContext{Context: ctx, span: span}
}

// SpanFromContext returns the active *Span stored in ctx, or nil if none is active.
func SpanFromContext(ctx context.Context) *Span {
	if ctx == nil {
		return nil
	}
	if sc, ok := ctx.(*spanCarrierContext); ok {
		return sc.span
	}
	if sp, ok := ctx.Value(activeSpanKey{}).(*Span); ok {
		return sp
	}
	return nil
}

// SpanContextFromContext returns the active SpanContext from ctx (either from an active *Span
// or an extracted remote SpanContext).
func SpanContextFromContext(ctx context.Context) (SpanContext, bool) {
	if ctx == nil {
		return SpanContext{}, false
	}
	if sp := SpanFromContext(ctx); sp != nil {
		sc := sp.SpanContext()
		if sc.IsValid() {
			return sc, true
		}
	}
	if sc, ok := ctx.Value(spanContextKey{}).(SpanContext); ok && sc.IsValid() {
		return sc, true
	}
	return SpanContext{}, false
}

// TraceIDFromContext returns the 32-hex TraceID from ctx, or "" if no trace is active.
func TraceIDFromContext(ctx context.Context) string {
	if sc, ok := SpanContextFromContext(ctx); ok {
		return sc.TraceID
	}
	return ""
}
