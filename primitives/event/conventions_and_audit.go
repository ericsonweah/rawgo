package event

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// RedactedPlaceholder is substituted for sensitive map values during secret redaction.
const RedactedPlaceholder = "[REDACTED]"

// OverflowTopicBucket aggregates operational event counts once distinct tracked topic
// names reach TopicMetricsLimiter capacity, preventing unbounded memory growth from
// dynamic or adversarial topic strings.
const OverflowTopicBucket = "__overflow__"

// DefaultMaxTrackedTopics is the default cardinality cap for operational topic metrics.
const DefaultMaxTrackedTopics = 1024

var (
	// ErrAuditSinkFailed indicates a mandatory audit event could not be persisted or
	// processed by a registered AuditSink or synchronous audit listener.
	ErrAuditSinkFailed = errors.New("event: mandatory audit sink failed")

	// ErrSubscriptionUnauthorized indicates a realtime or gated subscriber failed authorization.
	ErrSubscriptionUnauthorized = errors.New("event: subscriber is not authorized for event")
)

// EventKind classifies an event's architectural role and expected handling policy
// without requiring a shared external contracts package.
type EventKind string

const (
	// KindDomain identifies business/domain state transitions (e.g., "order.placed").
	KindDomain EventKind = "domain"
	// KindOperational identifies best-effort runtime telemetry, health, and diagnostic signals.
	KindOperational EventKind = "operational"
	// KindAudit identifies mandatory security/compliance audit records that must never drop silently.
	KindAudit EventKind = "audit"
	// KindRealtime identifies client-facing live/UI/WebSocket broadcast events subject to redaction and auth gates.
	KindRealtime EventKind = "realtime"
	// KindLifecycle identifies process, component, or worker startup/drain/shutdown transitions.
	KindLifecycle EventKind = "lifecycle"
)

// DeliveryGuarantee documents the explicit delivery semantics associated with a publication path.
type DeliveryGuarantee string

const (
	// GuaranteeBestEffort indicates non-blocking, loss-tolerant delivery (e.g., operational metrics).
	GuaranteeBestEffort DeliveryGuarantee = "best_effort"
	// GuaranteeAsyncBounded indicates in-memory bounded worker delivery governed by AdmissionPolicy.
	GuaranteeAsyncBounded DeliveryGuarantee = "async_bounded"
	// GuaranteeDurableOutbox indicates the event is intended for transactional outbox persistence.
	GuaranteeDurableOutbox DeliveryGuarantee = "durable_outbox"
	// GuaranteeMandatoryAudit indicates synchronous fail-closed audit delivery where sink errors surface to caller.
	GuaranteeMandatoryAudit DeliveryGuarantee = "mandatory_audit"
)

// Canonical metadata keys used by EventEnvelopeMeta helpers on Event.Metadata.
const (
	MetaKeyKind              = "event.kind"
	MetaKeySchemaVersion     = "event.schema_version"
	MetaKeyCorrelationID     = "event.correlation_id"
	MetaKeyCausationID       = "event.causation_id"
	MetaKeyActorID           = "event.actor_id"
	MetaKeyTenantID          = "event.tenant_id"
	MetaKeyResourceType      = "event.resource_type"
	MetaKeyResourceID        = "event.resource_id"
	MetaKeyResourceVersion   = "event.resource_version"
	MetaKeyOrderingKey       = "event.ordering_key"
	MetaKeyOccurredAt        = "event.occurred_at"
	MetaKeyPublishedAt       = "event.published_at"
	MetaKeyDeliveryGuarantee = "event.delivery_guarantee"
)

// EventEnvelopeMeta provides optional, structured system-wide event conventions stored
// inside Event.Metadata (and synchronized with Event.CoalesceKey / Event.CreatedAt where
// applicable) without imposing a mandatory shared contracts primitive.
type EventEnvelopeMeta struct {
	Kind              EventKind         `json:"kind,omitempty"`
	SchemaVersion     int               `json:"schema_version,omitempty"`
	CorrelationID     string            `json:"correlation_id,omitempty"`
	CausationID       string            `json:"causation_id,omitempty"`
	ActorID           string            `json:"actor_id,omitempty"`
	TenantID          string            `json:"tenant_id,omitempty"`
	ResourceType      string            `json:"resource_type,omitempty"`
	ResourceID        string            `json:"resource_id,omitempty"`
	ResourceVersion   int64             `json:"resource_version,omitempty"`
	OrderingKey       string            `json:"ordering_key,omitempty"`
	OccurredAt        time.Time         `json:"occurred_at,omitempty"`
	PublishedAt       time.Time         `json:"published_at,omitempty"`
	DeliveryGuarantee DeliveryGuarantee `json:"delivery_guarantee,omitempty"`
}

// ApplyEnvelopeMeta returns a shallow copy of ev with non-zero fields from meta written
// into a cloned Event.Metadata map. If meta.OrderingKey is non-empty and ev.CoalesceKey is
// unset, ev.CoalesceKey is also populated so partition/coalesce policies share the scope.
// If meta.OccurredAt is non-zero and ev.CreatedAt is zero, ev.CreatedAt is set to OccurredAt.
func ApplyEnvelopeMeta(ev Event, meta EventEnvelopeMeta) Event {
	md := make(map[string]any, len(ev.Metadata)+8)
	for k, v := range ev.Metadata {
		md[k] = v
	}
	if meta.Kind != "" {
		md[MetaKeyKind] = string(meta.Kind)
	}
	if meta.SchemaVersion > 0 {
		md[MetaKeySchemaVersion] = meta.SchemaVersion
	}
	if meta.CorrelationID != "" {
		md[MetaKeyCorrelationID] = meta.CorrelationID
	}
	if meta.CausationID != "" {
		md[MetaKeyCausationID] = meta.CausationID
	}
	if meta.ActorID != "" {
		md[MetaKeyActorID] = meta.ActorID
	}
	if meta.TenantID != "" {
		md[MetaKeyTenantID] = meta.TenantID
	}
	if meta.ResourceType != "" {
		md[MetaKeyResourceType] = meta.ResourceType
	}
	if meta.ResourceID != "" {
		md[MetaKeyResourceID] = meta.ResourceID
	}
	if meta.ResourceVersion != 0 {
		md[MetaKeyResourceVersion] = meta.ResourceVersion
	}
	if meta.OrderingKey != "" {
		md[MetaKeyOrderingKey] = meta.OrderingKey
		if ev.CoalesceKey == "" {
			ev.CoalesceKey = meta.OrderingKey
		}
	}
	if !meta.OccurredAt.IsZero() {
		occ := meta.OccurredAt.UTC()
		md[MetaKeyOccurredAt] = occ.Format(time.RFC3339Nano)
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = occ
		}
	}
	if !meta.PublishedAt.IsZero() {
		md[MetaKeyPublishedAt] = meta.PublishedAt.UTC().Format(time.RFC3339Nano)
	}
	if meta.DeliveryGuarantee != "" {
		md[MetaKeyDeliveryGuarantee] = string(meta.DeliveryGuarantee)
	}
	ev.Metadata = md
	return ev
}

// WithEnvelopeMeta returns a copy of ev with meta applied to Event.Metadata.
func (ev Event) WithEnvelopeMeta(meta EventEnvelopeMeta) Event {
	return ApplyEnvelopeMeta(ev, meta)
}

// ExtractEnvelopeMeta reads structured EventEnvelopeMeta conventions from ev.Metadata,
// falling back to ev.CoalesceKey for OrderingKey and ev.CreatedAt for OccurredAt when unset.
func ExtractEnvelopeMeta(ev Event) EventEnvelopeMeta {
	var out EventEnvelopeMeta
	if ev.Metadata != nil {
		if v := metaString(ev.Metadata, MetaKeyKind); v != "" {
			out.Kind = EventKind(v)
		}
		out.SchemaVersion = metaInt(ev.Metadata, MetaKeySchemaVersion)
		out.CorrelationID = metaString(ev.Metadata, MetaKeyCorrelationID)
		out.CausationID = metaString(ev.Metadata, MetaKeyCausationID)
		out.ActorID = metaString(ev.Metadata, MetaKeyActorID)
		out.TenantID = metaString(ev.Metadata, MetaKeyTenantID)
		out.ResourceType = metaString(ev.Metadata, MetaKeyResourceType)
		out.ResourceID = metaString(ev.Metadata, MetaKeyResourceID)
		out.ResourceVersion = metaInt64(ev.Metadata, MetaKeyResourceVersion)
		out.OrderingKey = metaString(ev.Metadata, MetaKeyOrderingKey)
		out.OccurredAt = metaTime(ev.Metadata, MetaKeyOccurredAt)
		out.PublishedAt = metaTime(ev.Metadata, MetaKeyPublishedAt)
		if v := metaString(ev.Metadata, MetaKeyDeliveryGuarantee); v != "" {
			out.DeliveryGuarantee = DeliveryGuarantee(v)
		}
	}
	if out.OrderingKey == "" && ev.CoalesceKey != "" {
		out.OrderingKey = ev.CoalesceKey
	}
	if out.OccurredAt.IsZero() && !ev.CreatedAt.IsZero() {
		out.OccurredAt = ev.CreatedAt
	}
	return out
}

// EnvelopeMeta extracts structured EventEnvelopeMeta conventions from ev.
func (ev Event) EnvelopeMeta() EventEnvelopeMeta {
	return ExtractEnvelopeMeta(ev)
}

func metaString(md map[string]any, key string) string {
	v, ok := md[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func metaInt(md map[string]any, key string) int {
	v, ok := md[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case int32:
		return int(n)
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	default:
		return 0
	}
}

func metaInt64(md map[string]any, key string) int64 {
	v, ok := md[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case uint64:
		return int64(n)
	case float64:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	default:
		return 0
	}
}

func metaTime(md map[string]any, key string) time.Time {
	v, ok := md[key]
	if !ok || v == nil {
		return time.Time{}
	}
	switch t := v.(type) {
	case time.Time:
		return t
	case string:
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return parsed
		}
		if parsed, err := time.Parse(time.RFC3339, t); err == nil {
			return parsed
		}
	case int64:
		return time.UnixMilli(t).UTC()
	}
	return time.Time{}
}

// PayloadCloner may be implemented by custom mutable payload types to participate in
// IsolateSubscriberPayloads and ClonePayloadSafe deep value cloning.
type PayloadCloner interface {
	ClonePayload() any
}

// ClonePayloadSafe deep-clones common mutable Go payload representations (map[string]any,
// map[string]string, map[string][]string, []any, []byte, []string, []int, []float64, and
// types implementing PayloadCloner) so subscriber mutations cannot corrupt sibling
// listeners, retained flight-recorder history, or exported envelopes.
// Immutable value types (scalars, strings, value structs) are returned without allocation.
func ClonePayloadSafe(v any) any {
	if v == nil {
		return nil
	}
	switch p := v.(type) {
	case string, bool, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, float32, float64, time.Time, time.Duration:
		return v
	case PayloadCloner:
		return p.ClonePayload()
	case []byte:
		if p == nil {
			return []byte(nil)
		}
		cp := make([]byte, len(p))
		copy(cp, p)
		return cp
	case []string:
		if p == nil {
			return []string(nil)
		}
		cp := make([]string, len(p))
		copy(cp, p)
		return cp
	case []int:
		if p == nil {
			return []int(nil)
		}
		cp := make([]int, len(p))
		copy(cp, p)
		return cp
	case []float64:
		if p == nil {
			return []float64(nil)
		}
		cp := make([]float64, len(p))
		copy(cp, p)
		return cp
	case []any:
		if p == nil {
			return []any(nil)
		}
		cp := make([]any, len(p))
		for i, elem := range p {
			cp[i] = ClonePayloadSafe(elem)
		}
		return cp
	case map[string]string:
		if p == nil {
			return map[string]string(nil)
		}
		cp := make(map[string]string, len(p))
		for k, val := range p {
			cp[k] = val
		}
		return cp
	case map[string][]string:
		if p == nil {
			return map[string][]string(nil)
		}
		cp := make(map[string][]string, len(p))
		for k, slice := range p {
			if slice == nil {
				cp[k] = nil
				continue
			}
			scp := make([]string, len(slice))
			copy(scp, slice)
			cp[k] = scp
		}
		return cp
	case map[string]any:
		if p == nil {
			return map[string]any(nil)
		}
		cp := make(map[string]any, len(p))
		for k, val := range p {
			cp[k] = ClonePayloadSafe(val)
		}
		return cp
	case []map[string]any:
		if p == nil {
			return []map[string]any(nil)
		}
		cp := make([]map[string]any, len(p))
		for i, elem := range p {
			if elem != nil {
				cp[i] = ClonePayloadSafe(elem).(map[string]any)
			}
		}
		return cp
	default:
		return v
	}
}

// CloneEventSafe returns an isolated copy of ev with both Event.Payload and Event.Metadata
// recursively cloned via ClonePayloadSafe.
func CloneEventSafe(ev Event) Event {
	ev.Payload = ClonePayloadSafe(ev.Payload)
	if ev.Metadata != nil {
		if md, ok := ClonePayloadSafe(ev.Metadata).(map[string]any); ok {
			ev.Metadata = md
		}
	}
	return ev
}

func eqFoldASCIIEvent(a, lowerB string) bool {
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

func isSingleSensitiveTokenFold(w string) bool {
	switch len(w) {
	case 3:
		return eqFoldASCIIEvent(w, "ssn")
	case 5:
		return eqFoldASCIIEvent(w, "token")
	case 6:
		return eqFoldASCIIEvent(w, "passwd") || eqFoldASCIIEvent(w, "secret") ||
			eqFoldASCIIEvent(w, "tokens") || eqFoldASCIIEvent(w, "apikey") || eqFoldASCIIEvent(w, "cookie")
	case 7:
		return eqFoldASCIIEvent(w, "secrets") || eqFoldASCIIEvent(w, "cookies")
	case 8:
		return eqFoldASCIIEvent(w, "password")
	case 10:
		return eqFoldASCIIEvent(w, "privatekey") || eqFoldASCIIEvent(w, "credential") || eqFoldASCIIEvent(w, "cardnumber")
	case 11:
		return eqFoldASCIIEvent(w, "credentials")
	case 13:
		return eqFoldASCIIEvent(w, "authorization")
	default:
		return false
	}
}

func splitKeyTokensRawASCII(s string, dst []string) ([]string, bool) {
	start := -1
	var prev byte
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 0x80 {
			return nil, false
		}
		isSep := b == '_' || b == '-' || b == '.' || b == ':' || b == '/' || b == ' ' || b == '\t' || b == '\n' || b == '\r'
		if isSep {
			if start >= 0 {
				dst = append(dst, s[start:i])
				start = -1
			}
			prev = 0
			continue
		}
		if start < 0 {
			start = i
		} else if b >= 'A' && b <= 'Z' && prev >= 'a' && prev <= 'z' {
			dst = append(dst, s[start:i])
			start = i
		}
		prev = b
	}
	if start >= 0 {
		dst = append(dst, s[start:])
	}
	return dst, true
}

// IsSensitiveKey reports whether key matches built-in secret/PII field conventions:
// password, secret, token, api_key, private_key, cookie, authorization, credential,
// ssn, or card_number (across snake_case, kebab-case, dot.case, and camelCase).
func IsSensitiveKey(key string) bool {
	if len(key) < 3 {
		return false
	}
	var wordsBuf [12]string
	if words, ok := splitKeyTokensRawASCII(key, wordsBuf[:0]); ok {
		for i, w := range words {
			if isSingleSensitiveTokenFold(w) {
				return true
			}
			if eqFoldASCIIEvent(w, "api") || eqFoldASCIIEvent(w, "private") {
				if i+1 < len(words) && (eqFoldASCIIEvent(words[i+1], "key") || eqFoldASCIIEvent(words[i+1], "keys")) {
					return true
				}
			} else if eqFoldASCIIEvent(w, "card") {
				if i+1 < len(words) && (eqFoldASCIIEvent(words[i+1], "number") || eqFoldASCIIEvent(words[i+1], "numbers")) {
					return true
				}
			}
		}
		return false
	}

	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	words := splitKeyTokens(trimmed, wordsBuf[:0])
	for i, w := range words {
		switch w {
		case "password", "passwd", "secret", "secrets", "token", "tokens",
			"apikey", "privatekey", "cookie", "cookies", "authorization",
			"credential", "credentials", "ssn", "cardnumber":
			return true
		case "api", "private":
			if i+1 < len(words) && (words[i+1] == "key" || words[i+1] == "keys") {
				return true
			}
		case "card":
			if i+1 < len(words) && (words[i+1] == "number" || words[i+1] == "numbers") {
				return true
			}
		}
	}
	return false
}

func splitKeyTokens(s string, dst []string) []string {
	start := -1
	var prev rune
	for idx, r := range s {
		isSep := r == '_' || r == '-' || r == '.' || r == ':' || r == '/' || unicode.IsSpace(r)
		if isSep {
			if start >= 0 {
				dst = append(dst, strings.ToLower(s[start:idx]))
				start = -1
			}
			prev = 0
			continue
		}
		if start < 0 {
			start = idx
		} else if unicode.IsUpper(r) && prev != 0 && unicode.IsLower(prev) {
			dst = append(dst, strings.ToLower(s[start:idx]))
			start = idx
		}
		prev = r
	}
	if start >= 0 {
		dst = append(dst, strings.ToLower(s[start:]))
	}
	return dst
}

// RedactSensitiveMap returns a deep-cloned copy of in with all keys matching IsSensitiveKey
// replaced by RedactedPlaceholder ("[REDACTED]"), recursing through nested maps and slices.
func RedactSensitiveMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if IsSensitiveKey(k) {
			out[k] = RedactedPlaceholder
			continue
		}
		out[k] = RedactPayload(v)
	}
	return out
}

// RedactSensitiveStringMap returns a cloned copy of in with sensitive keys replaced by RedactedPlaceholder.
func RedactSensitiveStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if IsSensitiveKey(k) {
			out[k] = RedactedPlaceholder
		} else {
			out[k] = v
		}
	}
	return out
}

// RedactPayload recursively clones mutable containers in v and redacts any sensitive map keys.
func RedactPayload(v any) any {
	if v == nil {
		return nil
	}
	switch p := v.(type) {
	case string, bool, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, float32, float64, time.Time, time.Duration:
		return v
	case map[string]any:
		return RedactSensitiveMap(p)
	case map[string]string:
		return RedactSensitiveStringMap(p)
	case map[string][]string:
		if p == nil {
			return map[string][]string(nil)
		}
		cp := make(map[string][]string, len(p))
		for k, slice := range p {
			if IsSensitiveKey(k) {
				cp[k] = []string{RedactedPlaceholder}
				continue
			}
			if slice == nil {
				cp[k] = nil
				continue
			}
			scp := make([]string, len(slice))
			copy(scp, slice)
			cp[k] = scp
		}
		return cp
	case []any:
		if p == nil {
			return []any(nil)
		}
		cp := make([]any, len(p))
		for i, elem := range p {
			cp[i] = RedactPayload(elem)
		}
		return cp
	case []map[string]any:
		if p == nil {
			return []map[string]any(nil)
		}
		cp := make([]map[string]any, len(p))
		for i, elem := range p {
			cp[i] = RedactSensitiveMap(elem)
		}
		return cp
	default:
		return ClonePayloadSafe(v)
	}
}

// RedactEvent returns a copy of ev with sensitive keys recursively redacted in both
// Event.Payload and Event.Metadata.
func RedactEvent(ev Event) Event {
	ev.Payload = RedactPayload(ev.Payload)
	if ev.Metadata != nil {
		ev.Metadata = RedactSensitiveMap(ev.Metadata)
	}
	return ev
}

func prepareFlightRecorderEvent(ev Event, maxBytes int, redact bool) Event {
	if redact {
		ev = RedactEvent(ev)
	} else {
		ev = CloneEventSafe(ev)
	}
	return sanitizeHistoryEvent(ev, maxBytes)
}

// AuditSink persists or processes mandatory security/compliance audit events synchronously.
// Returning a non-nil error causes Bus.PublishAudit to fail synchronously with ErrAuditSinkFailed.
type AuditSink interface {
	WriteAudit(ctx context.Context, ev Event) error
}

// AuditSinkFunc adapts an ordinary function to AuditSink.
type AuditSinkFunc func(ctx context.Context, ev Event) error

// WriteAudit invokes fn(ctx, ev).
func (fn AuditSinkFunc) WriteAudit(ctx context.Context, ev Event) error {
	if fn == nil {
		return nil
	}
	return fn(ctx, ev)
}

// RegisterAuditSink attaches one or more mandatory synchronous AuditSink targets to the Bus.
func (b *Bus) RegisterAuditSink(sinks ...AuditSink) {
	if b == nil {
		return
	}
	b.auditMu.Lock()
	defer b.auditMu.Unlock()
	for _, s := range sinks {
		if s != nil {
			b.auditSinks = append(b.auditSinks, s)
		}
	}
}

// PublishAudit dispatches a mandatory security/compliance audit event synchronously.
//
// Policy guarantees compared to PublishOperational:
//   - Stamps KindAudit, GuaranteeMandatoryAudit, OccurredAt, and PublishedAt.
//   - Never routes through lossy or queue-bounded async admission; backpressure on async
//     workers never drops an audit event.
//   - Isolates subscriber payloads so listeners/sinks cannot corrupt each other.
//   - Fails closed: if no AuditSink and no matching subscriber are registered, or if any
//     AuditSink or matching subscriber returns an error or panics, PublishAudit returns an
//     explicit synchronous error wrapping ErrAuditSinkFailed.
func (b *Bus) PublishAudit(ctx context.Context, ev Event) error {
	if b == nil {
		return ErrNilBus
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		b.auditFailedTotal.Add(1)
		return fmt.Errorf("%w: %w", ErrAuditSinkFailed, err)
	}
	if b.closed.Load() {
		b.auditFailedTotal.Add(1)
		return fmt.Errorf("%w: %w", ErrAuditSinkFailed, ErrDispatcherClosed)
	}
	ev.Name = strings.TrimSpace(ev.Name)
	if ev.Name == "" {
		b.auditFailedTotal.Add(1)
		return fmt.Errorf("%w: %w", ErrAuditSinkFailed, ErrInvalidEventName)
	}

	now := time.Now().UTC()
	if ev.ID == "" {
		ev.ID = b.nextEventID()
	}
	meta := ExtractEnvelopeMeta(ev)
	if meta.OccurredAt.IsZero() {
		if !ev.CreatedAt.IsZero() {
			meta.OccurredAt = ev.CreatedAt.UTC()
		} else {
			meta.OccurredAt = now
		}
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = meta.OccurredAt
	}
	meta.Kind = KindAudit
	meta.DeliveryGuarantee = GuaranteeMandatoryAudit
	meta.PublishedAt = now
	ev = ApplyEnvelopeMeta(ev, meta)

	b.auditMu.RLock()
	sinks := make([]AuditSink, len(b.auditSinks))
	copy(sinks, b.auditSinks)
	b.auditMu.RUnlock()

	var sinkErrs []error
	for i, sink := range sinks {
		sinkEv := CloneEventSafe(ev)
		err := invokeAuditSinkSafe(ctx, sink, sinkEv, i)
		if err != nil {
			sinkErrs = append(sinkErrs, err)
		}
	}

	rep, pubErr := b.PublishWithReport(ctx, ev, PublishOptions{
		IsolateSubscriberPayloads: true,
	})
	if pubErr != nil {
		sinkErrs = append(sinkErrs, pubErr)
	}
	if len(sinks) == 0 && rep.MatchedSubscribers == 0 {
		sinkErrs = append(sinkErrs, fmt.Errorf("no audit sink or matching audit subscriber registered for %q", ev.Name))
	}

	if len(sinkErrs) > 0 {
		b.auditFailedTotal.Add(1)
		joined := errors.Join(sinkErrs...)
		return fmt.Errorf("%w: %w", ErrAuditSinkFailed, joined)
	}

	b.auditPublishedTotal.Add(1)
	return nil
}

func invokeAuditSinkSafe(ctx context.Context, sink AuditSink, ev Event, index int) (retErr error) {
	defer func() {
		if rec := recover(); rec != nil {
			retErr = fmt.Errorf("audit sink[%d] panic: %v (%w)", index, rec, ErrHandlerPanic)
		}
	}()
	if err := sink.WriteAudit(ctx, ev); err != nil {
		return fmt.Errorf("audit sink[%d]: %w", index, err)
	}
	return nil
}

// TopicMetricsSnapshot captures bounded per-topic operational publication counts.
type TopicMetricsSnapshot struct {
	MaxTopics     int               `json:"max_topics"`
	TrackedTopics int               `json:"tracked_topics"`
	OverflowTotal uint64            `json:"overflow_total"`
	Counts        map[string]uint64 `json:"counts"`
	TopTopics     []TopicCountEntry `json:"top_topics,omitempty"`
}

// TopicCountEntry pairs a topic name (or OverflowTopicBucket) with its publication count.
type TopicCountEntry struct {
	Topic string `json:"topic"`
	Count uint64 `json:"count"`
}

// TopicMetricsLimiter tracks per-topic publication counters up to a fixed cardinality cap.
// Once maxTopics distinct topic names are tracked, any unseen dynamic topic increments
// OverflowTopicBucket ("__overflow__") without allocating new map entries.
type TopicMetricsLimiter struct {
	mu       sync.RWMutex
	max      int
	counters map[string]*atomic.Uint64
	overflow atomic.Uint64
}

// NewTopicMetricsLimiter creates a cardinality-bounded TopicMetricsLimiter.
// If maxTopics <= 0, DefaultMaxTrackedTopics (1024) is used.
func NewTopicMetricsLimiter(maxTopics int) *TopicMetricsLimiter {
	if maxTopics <= 0 {
		maxTopics = DefaultMaxTrackedTopics
	}
	return &TopicMetricsLimiter{
		max:      maxTopics,
		counters: make(map[string]*atomic.Uint64, min(maxTopics, 64)),
	}
}

// Record increments the counter for topic, routing unseen topics above MaxTopics to OverflowTopicBucket.
func (l *TopicMetricsLimiter) Record(topic string) (bucket string, overflowed bool) {
	if l == nil {
		return OverflowTopicBucket, true
	}
	topic = strings.TrimSpace(topic)
	if topic == "" || topic == OverflowTopicBucket {
		l.overflow.Add(1)
		return OverflowTopicBucket, true
	}

	l.mu.RLock()
	ctr, ok := l.counters[topic]
	full := len(l.counters) >= l.max
	l.mu.RUnlock()

	if ok {
		ctr.Add(1)
		return topic, false
	}
	if full {
		l.overflow.Add(1)
		return OverflowTopicBucket, true
	}

	l.mu.Lock()
	if ctr, ok = l.counters[topic]; ok {
		l.mu.Unlock()
		ctr.Add(1)
		return topic, false
	}
	if len(l.counters) >= l.max {
		l.mu.Unlock()
		l.overflow.Add(1)
		return OverflowTopicBucket, true
	}
	ctr = &atomic.Uint64{}
	ctr.Store(1)
	l.counters[topic] = ctr
	l.mu.Unlock()
	return topic, false
}

// Snapshot returns a deterministic point-in-time snapshot of tracked topic counts and overflow total.
func (l *TopicMetricsLimiter) Snapshot() TopicMetricsSnapshot {
	if l == nil {
		return TopicMetricsSnapshot{}
	}
	l.mu.RLock()
	maxCap := l.max
	tracked := len(l.counters)
	counts := make(map[string]uint64, tracked+1)
	entries := make([]TopicCountEntry, 0, tracked+1)
	for k, ctr := range l.counters {
		val := ctr.Load()
		counts[k] = val
		entries = append(entries, TopicCountEntry{Topic: k, Count: val})
	}
	l.mu.RUnlock()

	ov := l.overflow.Load()
	if ov > 0 {
		counts[OverflowTopicBucket] = ov
		entries = append(entries, TopicCountEntry{Topic: OverflowTopicBucket, Count: ov})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Count != entries[j].Count {
			return entries[i].Count > entries[j].Count
		}
		return entries[i].Topic < entries[j].Topic
	})

	return TopicMetricsSnapshot{
		MaxTopics:     maxCap,
		TrackedTopics: tracked,
		OverflowTotal: ov,
		Counts:        counts,
		TopTopics:     entries,
	}
}

// SetTopicMetricsLimit replaces the Bus operational topic cardinality limiter with a new maxTopics bound.
func (b *Bus) SetTopicMetricsLimit(maxTopics int) {
	if b == nil {
		return
	}
	b.auditMu.Lock()
	b.topicLimiter = NewTopicMetricsLimiter(maxTopics)
	b.auditMu.Unlock()
}

// TopicMetrics returns the current cardinality-bounded operational topic metrics snapshot.
func (b *Bus) TopicMetrics() TopicMetricsSnapshot {
	if b == nil {
		return TopicMetricsSnapshot{}
	}
	b.auditMu.RLock()
	lim := b.topicLimiter
	b.auditMu.RUnlock()
	return lim.Snapshot()
}

// PublishOperational dispatches non-blocking, panic-isolated, cardinality-bounded operational telemetry.
//
// Policy guarantees compared to PublishAudit:
//   - Stamps KindOperational and GuaranteeBestEffort.
//   - Bounds tracked topic metric cardinality via TopicMetricsLimiter (excess dynamic topics
//     accumulate in "__overflow__").
//   - Never blocks or fails caller operations: if the async worker pool is running, it uses
//     non-blocking AdmissionDropNewest with detached cancellation; otherwise it executes
//     synchronously with forced panic recovery and ignores listener errors.
func (b *Bus) PublishOperational(ctx context.Context, ev Event) (outcome PublishOutcome) {
	if b == nil {
		return OutcomeRejected
	}
	defer func() {
		if recover() != nil {
			outcome = OutcomeFailed
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	if b.closed.Load() {
		b.operationalDroppedTotal.Add(1)
		return OutcomeRejected
	}
	ev.Name = strings.TrimSpace(ev.Name)
	if ev.Name == "" {
		b.operationalDroppedTotal.Add(1)
		return OutcomeRejected
	}

	b.auditMu.RLock()
	lim := b.topicLimiter
	b.auditMu.RUnlock()
	if lim != nil {
		lim.Record(ev.Name)
	}

	now := time.Now().UTC()
	if ev.ID == "" {
		ev.ID = b.nextEventID()
	}
	meta := ExtractEnvelopeMeta(ev)
	if meta.OccurredAt.IsZero() {
		if !ev.CreatedAt.IsZero() {
			meta.OccurredAt = ev.CreatedAt.UTC()
		} else {
			meta.OccurredAt = now
		}
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = meta.OccurredAt
	}
	meta.Kind = KindOperational
	meta.DeliveryGuarantee = GuaranteeBestEffort
	meta.PublishedAt = now
	ev = ApplyEnvelopeMeta(ev, meta)

	b.operationalPublishedTotal.Add(1)

	if b.asyncRunning.Load() {
		dropPol := AdmissionDropNewest
		atomicFalse := false
		_, rep, _ := b.publishAsyncInternal(ctx, ev, false, PublishOptions{
			AdmissionPolicy:           &dropPol,
			AtomicAdmission:           &atomicFalse,
			DetachContext:             true,
			IsolateSubscriberPayloads: b.cfg.IsolateSubscriberPayloads,
		})
		if rep.Outcome == OutcomeDropped || rep.Outcome == OutcomeRejected {
			b.operationalDroppedTotal.Add(1)
		}
		return rep.Outcome
	}

	if publishDepthFromContext(ctx) >= b.cfg.MaxPublishDepth {
		b.operationalDroppedTotal.Add(1)
		return OutcomeDropped
	}
	rep, _ := b.publishWithReportInternal(
		context.WithoutCancel(ctx),
		ev,
		PublishOptions{IsolateSubscriberPayloads: b.cfg.IsolateSubscriberPayloads},
		nil,
		true,
	)
	return rep.Outcome
}

// SubscriptionAuthorizer evaluates whether subscriber subID is authorized to receive ev.
type SubscriptionAuthorizer func(ctx context.Context, subID uint64, ev Event) bool

// AuthorizedSubscriber pairs a Subscription handle with its attached SubscriptionAuthorizer gate.
type AuthorizedSubscriber struct {
	Subscription Subscription
	Authorizer   SubscriptionAuthorizer
}

// SubscribeAuthorized registers a client-facing or access-controlled subscription gated by authorizer.
// If authorizer is nil, a fail-closed deny-all authorizer is installed so unauthorized subscribers
// never accidentally receive events. All events delivered to an AuthorizedSubscriber have sensitive
// fields recursively redacted and mutable payloads isolated per subscriber.
func (b *Bus) SubscribeAuthorized(
	pattern string,
	authorizer SubscriptionAuthorizer,
	fn HandlerFunc,
	opts ...SubscribeOptions,
) AuthorizedSubscriber {
	sub, _ := b.SubscribeAuthorizedWithError(pattern, authorizer, fn, opts...)
	return sub
}

// SubscribeAuthorizedWithError registers an access-controlled subscription and returns any registration error.
func (b *Bus) SubscribeAuthorizedWithError(
	pattern string,
	authorizer SubscriptionAuthorizer,
	fn HandlerFunc,
	opts ...SubscribeOptions,
) (AuthorizedSubscriber, error) {
	if authorizer == nil {
		authorizer = func(context.Context, uint64, Event) bool { return false }
	}
	sub, err := b.SubscribeWithError(pattern, fn, opts...)
	if err != nil {
		return AuthorizedSubscriber{}, err
	}
	if sub.l != nil {
		sub.l.authorizer = authorizer
	}
	return AuthorizedSubscriber{
		Subscription: sub,
		Authorizer:   authorizer,
	}, nil
}

// PublishAuthorizedRealtime dispatches a client-facing realtime event with automatic recursive
// secret redaction, per-subscriber payload isolation, and caller-supplied + per-subscriber
// SubscriptionAuthorizer enforcement.
func (b *Bus) PublishAuthorizedRealtime(
	ctx context.Context,
	ev Event,
	authorizer SubscriptionAuthorizer,
	opts ...PublishOptions,
) (PublishReport, error) {
	if b == nil {
		return PublishReport{}, ErrNilBus
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().UTC()
	meta := ExtractEnvelopeMeta(ev)
	if meta.OccurredAt.IsZero() {
		if !ev.CreatedAt.IsZero() {
			meta.OccurredAt = ev.CreatedAt.UTC()
		} else {
			meta.OccurredAt = now
		}
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = meta.OccurredAt
	}
	meta.Kind = KindRealtime
	meta.PublishedAt = now
	if meta.DeliveryGuarantee == "" {
		meta.DeliveryGuarantee = GuaranteeBestEffort
	}
	ev = ApplyEnvelopeMeta(ev, meta)
	ev = RedactEvent(CloneEventSafe(ev))

	var pubOpt PublishOptions
	if len(opts) > 0 {
		pubOpt = opts[0]
	}
	pubOpt.IsolateSubscriberPayloads = true

	gateFn := authorizer
	if gateFn == nil {
		// Still mark as realtime gate so per-subscriber authorizers run; if caller passed nil,
		// allow subscribers that pass their own attached authorizer (or unrestricted listeners).
		gateFn = func(context.Context, uint64, Event) bool { return true }
	}
	return b.publishWithReportInternal(ctx, ev, pubOpt, gateFn, false)
}

func evalAuthorizers(
	ctx context.Context,
	subID uint64,
	ev Event,
	subAuth SubscriptionAuthorizer,
	pubAuth SubscriptionAuthorizer,
) (allowed bool) {
	defer func() {
		if recover() != nil {
			allowed = false
		}
	}()
	if subAuth != nil && !subAuth(ctx, subID, ev) {
		return false
	}
	if pubAuth != nil && !pubAuth(ctx, subID, ev) {
		return false
	}
	return true
}
