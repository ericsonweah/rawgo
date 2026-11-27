// Package telemetry provides a zero-dependency, OpenTelemetry-compatible distributed
// tracing engine, W3C Trace Context (traceparent/tracestate) & Envelope v1 propagator,
// OTLP/JSON exporter, multi-node trace waterfall analyzer, and cluster flamegraph generator.
package telemetry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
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
	b, err := hex.DecodeString(sc.TraceFlags)
	if err != nil || len(b) != 1 {
		return false
	}
	return (b[0] & 0x01) == 0x01
}

// Traceparent formats the SpanContext as a canonical W3C traceparent string ("00-<trace_id>-<span_id>-<flags>").
func (sc SpanContext) Traceparent() string {
	return FormatTraceparent(sc)
}

// NewTraceID generates a cryptographically random 16-byte (32-hex) W3C TraceID.
func NewTraceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0102030405060708090a0b0c0d0e0f10"
	}
	id := hex.EncodeToString(b[:])
	if id == zeroTraceID {
		b[15] = 1
		id = hex.EncodeToString(b[:])
	}
	return id
}

// NewSpanID generates a cryptographically random 8-byte (16-hex) W3C SpanID.
func NewSpanID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0102030405060708"
	}
	id := hex.EncodeToString(b[:])
	if id == zeroSpanID {
		b[7] = 1
		id = hex.EncodeToString(b[:])
	}
	return id
}

// ParseTraceparent parses and validates a W3C Trace Context traceparent header:
// "00-<32-lowercase-hex-trace-id>-<16-lowercase-hex-span-id>-<2-lowercase-hex-flags>".
func ParseTraceparent(raw string) (SpanContext, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SpanContext{}, ErrInvalidTraceparent
	}
	parts := strings.Split(s, "-")
	if len(parts) < 4 {
		return SpanContext{}, ErrInvalidTraceparent
	}
	ver := parts[0]
	if len(ver) != 2 || !isLowerHex(ver) || ver == "ff" {
		return SpanContext{}, fmt.Errorf("%w: unsupported version %q", ErrInvalidTraceparent, ver)
	}
	if ver == TraceContextVersion && len(parts) != 4 {
		return SpanContext{}, fmt.Errorf("%w: version 00 requires exactly 4 fields", ErrInvalidTraceparent)
	}
	traceID := parts[1]
	spanID := parts[2]
	flags := parts[3]
	if !isValidTraceID(traceID) {
		return SpanContext{}, fmt.Errorf("%w: invalid trace-id %q", ErrInvalidTraceparent, traceID)
	}
	if !isValidSpanID(spanID) {
		return SpanContext{}, fmt.Errorf("%w: invalid parent-id %q", ErrInvalidTraceparent, spanID)
	}
	if len(flags) != 2 || !isLowerHex(flags) {
		return SpanContext{}, fmt.Errorf("%w: invalid trace-flags %q", ErrInvalidTraceparent, flags)
	}
	return SpanContext{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: flags,
		Remote:     true,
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
	return fmt.Sprintf("%s-%s-%s-%s", TraceContextVersion, sc.TraceID, sc.SpanID, flags)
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

// Get retrieves a header value case-insensitively.
func (c HTTPCarrier) Get(key string) string {
	if c == nil {
		return ""
	}
	return http.Header(c).Get(key)
}

// Set sets a header value.
func (c HTTPCarrier) Set(key, value string) {
	if c == nil {
		return
	}
	if strings.EqualFold(key, HeaderTraceparent) || strings.EqualFold(key, HeaderTracestate) {
		// Preserve lowercase W3C header keys as well as canonical HTTP access.
		http.Header(c).Set(key, value)
		c[ strings.ToLower(key) ] = []string{value}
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

// Inject writes the active SpanContext from ctx into carrier using W3C traceparent & tracestate keys.
func Inject(ctx context.Context, carrier Carrier) bool {
	if ctx == nil || carrier == nil {
		return false
	}
	sc, ok := SpanContextFromContext(ctx)
	if !ok || !sc.IsValid() {
		return false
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

// Extract reads W3C traceparent and tracestate from carrier and returns an updated context.Context
// and SpanContext. If no valid traceparent is present, it checks x-trace-id as a fallback correlation ID.
func Extract(ctx context.Context, carrier Carrier) (context.Context, SpanContext) {
	if ctx == nil {
		ctx = context.Background()
	}
	if carrier == nil {
		return ctx, SpanContext{}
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

// ContextWithSpan attaches an active *Span (and its SpanContext and Tracer) to ctx.
func ContextWithSpan(ctx context.Context, span *Span) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if span == nil {
		return ctx
	}
	if span.tracer != nil {
		ctx = ContextWithTracer(ctx, span.tracer)
	}
	ctx = context.WithValue(ctx, activeSpanKey{}, span)
	return context.WithValue(ctx, spanContextKey{}, span.SpanContext())
}

// SpanFromContext returns the active *Span stored in ctx, or nil if none is active.
func SpanFromContext(ctx context.Context) *Span {
	if ctx == nil {
		return nil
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
