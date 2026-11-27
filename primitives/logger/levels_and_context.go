package logger

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Extended severity levels built on slog.Level.
// None of these levels ever call os.Exit or panic; process termination policy
// belongs exclusively to the consuming application.
const (
	LevelTrace    slog.Level = -8
	LevelDebug    slog.Level = slog.LevelDebug // -4
	LevelInfo     slog.Level = slog.LevelInfo  // 0
	LevelNotice   slog.Level = 2
	LevelWarn     slog.Level = slog.LevelWarn  // 4
	LevelError    slog.Level = slog.LevelError // 8
	LevelCritical slog.Level = 12
)

// ErrInvalidLevel is returned when parsing an unrecognized severity level string.
var ErrInvalidLevel = errors.New("logger: invalid log level")

// ParseLevel parses a case-insensitive severity level name (such as "TRACE",
// "DEBUG", "INFO", "NOTICE", "WARN", "WARNING", "ERROR", "CRITICAL", or slog
// offset notation like "INFO+2") into an slog.Level.
func ParseLevel(s string) (slog.Level, error) {
	clean := strings.ToUpper(strings.TrimSpace(s))
	switch clean {
	case "TRACE":
		return LevelTrace, nil
	case "DEBUG":
		return LevelDebug, nil
	case "INFO":
		return LevelInfo, nil
	case "NOTICE":
		return LevelNotice, nil
	case "WARN", "WARNING":
		return LevelWarn, nil
	case "ERROR", "ERR":
		return LevelError, nil
	case "CRITICAL", "CRIT", "FATAL":
		return LevelCritical, nil
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(clean)); err != nil {
		return LevelInfo, fmt.Errorf("%w: %q", ErrInvalidLevel, s)
	}
	return lvl, nil
}

// FormatLevel returns the canonical name for standard and extended levels.
func FormatLevel(l slog.Level) string {
	switch l {
	case LevelTrace:
		return "TRACE"
	case LevelNotice:
		return "NOTICE"
	case LevelCritical:
		return "CRITICAL"
	default:
		return l.String()
	}
}

// DynamicLevel is a concurrency-safe mutable level threshold implementing slog.Leveler.
type DynamicLevel struct {
	v slog.LevelVar
}

// NewDynamicLevel creates a DynamicLevel initialized to initial.
func NewDynamicLevel(initial slog.Level) *DynamicLevel {
	dl := &DynamicLevel{}
	dl.v.Set(initial)
	return dl
}

// Level returns the current threshold level.
func (d *DynamicLevel) Level() slog.Level {
	if d == nil {
		return LevelInfo
	}
	return d.v.Level()
}

// Set atomically updates the threshold level.
func (d *DynamicLevel) Set(l slog.Level) {
	if d != nil {
		d.v.Set(l)
	}
}

// ContextExtractor extracts approved correlation or request metadata from a
// log call's context.Context synchronously at Handle time so background queues
// never retain request contexts.
type ContextExtractor func(ctx context.Context) []slog.Attr

type ctxKey int

const (
	correlationIDCtxKey ctxKey = iota + 1
	traceContextCtxKey
	requestIDCtxKey
	tenantIDCtxKey
	customAttrsCtxKey
)

// TraceContext holds W3C Trace Context (traceparent) identifiers for log correlation.
type TraceContext struct {
	TraceID      string `json:"trace_id"`
	SpanID       string `json:"span_id"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	Flags        string `json:"flags"`
}

// Traceparent formats TraceContext as a standard W3C traceparent header ("00-<trace_id>-<span_id>-<flags>").
func (tc TraceContext) Traceparent() string {
	flags := tc.Flags
	if len(flags) != 2 {
		flags = "01"
	}
	return "00-" + tc.TraceID + "-" + tc.SpanID + "-" + flags
}

// NewCorrelationID generates a 16-byte (32-hex-character) random identifier.
func NewCorrelationID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

func newSpanID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// NewTraceContext creates a root W3C TraceContext.
func NewTraceContext() TraceContext {
	return TraceContext{
		TraceID: NewCorrelationID(),
		SpanID:  newSpanID(),
		Flags:   "01",
	}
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

// WithCorrelationID returns a new context carrying the correlation ID.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, correlationIDCtxKey, strings.TrimSpace(id))
}

// CorrelationIDFromContext extracts the correlation ID from ctx, if present.
func CorrelationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(correlationIDCtxKey).(string)
	return v
}

// WithTraceContext returns a new context carrying the W3C TraceContext.
func WithTraceContext(ctx context.Context, tc TraceContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, traceContextCtxKey, tc)
}

// TraceContextFromContext retrieves the W3C TraceContext from ctx, if present.
func TraceContextFromContext(ctx context.Context) (TraceContext, bool) {
	if ctx == nil {
		return TraceContext{}, false
	}
	tc, ok := ctx.Value(traceContextCtxKey).(TraceContext)
	return tc, ok && tc.TraceID != ""
}

// WithRequestID returns a new context carrying a request ID.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestIDCtxKey, strings.TrimSpace(requestID))
}

// RequestIDFromContext extracts the request ID from ctx, if present.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(requestIDCtxKey).(string)
	return v
}

// WithTenantID returns a new context carrying a tenant ID.
func WithTenantID(ctx context.Context, tenantID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tenantIDCtxKey, strings.TrimSpace(tenantID))
}

// TenantIDFromContext extracts the tenant ID from ctx, if present.
func TenantIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(tenantIDCtxKey).(string)
	return v
}

// WithContextAttrs attaches approved correlation slog.Attr values to ctx for
// opt-in extraction by handlers configured with ExtractContext: true.
func WithContextAttrs(ctx context.Context, attrs ...slog.Attr) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(attrs) == 0 {
		return ctx
	}
	existing, _ := ctx.Value(customAttrsCtxKey).([]slog.Attr)
	merged := make([]slog.Attr, 0, len(existing)+len(attrs))
	merged = append(merged, existing...)
	merged = append(merged, attrs...)
	return context.WithValue(ctx, customAttrsCtxKey, merged)
}

// ContextAttrsFromContext retrieves attributes attached via WithContextAttrs.
func ContextAttrsFromContext(ctx context.Context) []slog.Attr {
	if ctx == nil {
		return nil
	}
	existing, _ := ctx.Value(customAttrsCtxKey).([]slog.Attr)
	if len(existing) == 0 {
		return nil
	}
	cp := make([]slog.Attr, len(existing))
	copy(cp, existing)
	return cp
}

// DefaultContextExtractor extracts standard correlation_id, trace_id, span_id,
// parent_span_id, request_id, tenant_id, and WithContextAttrs attributes from ctx.
// Note that cancellation of ctx does not suppress extraction; correlation IDs on
// a timed-out request context are still extracted for diagnostics.
func DefaultContextExtractor(ctx context.Context) []slog.Attr {
	if ctx == nil {
		return nil
	}
	var out []slog.Attr
	if corrID := CorrelationIDFromContext(ctx); corrID != "" {
		out = append(out, slog.String("correlation_id", corrID))
	}
	if tc, ok := TraceContextFromContext(ctx); ok {
		out = append(out, slog.String("trace_id", tc.TraceID))
		if tc.SpanID != "" {
			out = append(out, slog.String("span_id", tc.SpanID))
		}
		if tc.ParentSpanID != "" {
			out = append(out, slog.String("parent_span_id", tc.ParentSpanID))
		}
	}
	if reqID := RequestIDFromContext(ctx); reqID != "" {
		out = append(out, slog.String("request_id", reqID))
	}
	if tenantID := TenantIDFromContext(ctx); tenantID != "" {
		out = append(out, slog.String("tenant_id", tenantID))
	}
	if extra := ContextAttrsFromContext(ctx); len(extra) > 0 {
		out = append(out, extra...)
	}
	return out
}

// ErrAttr constructs a structured slog.Attr with key "error" representing err.
// If err is nil, it returns an empty slog.Attr{} which slog ignores.
func ErrAttr(err error) slog.Attr {
	return NamedErrAttr("error", err)
}

// NamedErrAttr constructs a structured slog.Attr with the given key representing err.
func NamedErrAttr(key string, err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	return slog.Attr{
		Key:   key,
		Value: structureErrorValue(err, 8),
	}
}

type codedError interface {
	ErrorCode() string
}

func structureErrorValue(err error, maxDepth int) slog.Value {
	if err == nil {
		return slog.StringValue("")
	}
	if maxDepth <= 0 {
		maxDepth = 1
	}
	msg := safeErrorMessage(err)
	errType := reflect.TypeOf(err).String()
	attrs := make([]slog.Attr, 0, 4)
	attrs = append(attrs,
		slog.String("message", msg),
		slog.String("type", errType),
	)
	if ce, ok := err.(codedError); ok {
		if code := safeCallString(ce.ErrorCode); code != "" {
			attrs = append(attrs, slog.String("code", code))
		}
	}
	var chain []string
	curr := err
	for depth := 0; depth < maxDepth && curr != nil; depth++ {
		u, ok := curr.(interface{ Unwrap() error })
		if !ok {
			if multi, okMulti := curr.(interface{ Unwrap() []error }); okMulti {
				for _, sub := range multi.Unwrap() {
					if sub != nil && len(chain) < maxDepth {
						chain = append(chain, safeErrorMessage(sub))
					}
				}
			}
			break
		}
		next := u.Unwrap()
		if next == nil {
			break
		}
		chain = append(chain, safeErrorMessage(next))
		curr = next
	}
	if len(chain) > 0 {
		attrs = append(attrs, slog.Any("causes", chain))
	}
	return slog.GroupValue(attrs...)
}

func safeErrorMessage(err error) (msg string) {
	if err == nil {
		return ""
	}
	defer func() {
		if r := recover(); r != nil {
			msg = "<error.Error() panicked>"
		}
	}()
	return err.Error()
}

func safeCallString(fn func() string) (s string) {
	defer func() {
		if r := recover(); r != nil {
			s = ""
		}
	}()
	return fn()
}

// NewStdLogger returns a standard library *log.Logger that forwards records to
// l at the specified slog.Level without installing any global state.
func NewStdLogger(l *Logger, level slog.Level) *log.Logger {
	if l == nil {
		return log.New(bytes.NewBuffer(nil), "", 0)
	}
	return slog.NewLogLogger(l.Handler(), level)
}

var defaultMu sync.Mutex

// SetDefault explicitly installs l as the process-wide slog.Default() logger
// and returns a restore function that reverts slog.SetDefault to the previous
// default *slog.Logger. Package import never calls SetDefault automatically.
func SetDefault(l *Logger) (restore func()) {
	defaultMu.Lock()
	prev := slog.Default()
	if l != nil {
		slog.SetDefault(l.Slog())
	}
	defaultMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			defaultMu.Lock()
			slog.SetDefault(prev)
			defaultMu.Unlock()
		})
	}
}
