package event

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	// UniversalEventProtocol is the canonical wire protocol identifier shared with
	// frontend/events/universal/envelope/UniversalEventEnvelope.js.
	UniversalEventProtocol = "rawnode.events"

	// UniversalEventProtocolAlias is the RawGo alias accepted on inbound normalization.
	UniversalEventProtocolAlias = "rawgo.events"

	// UniversalEventProtocolVersion is the canonical envelope version (v3).
	UniversalEventProtocolVersion = 3
)

var (
	// ErrInvalidUniversalEnvelope indicates a malformed or unsupported universal event envelope.
	ErrInvalidUniversalEnvelope = errors.New("event: invalid universal event envelope")
	// ErrUniversalEnvelopeExpired indicates an envelope's expiresAt timestamp has passed.
	ErrUniversalEnvelopeExpired = errors.New("event: universal event envelope has expired")
	// ErrUniversalEnvelopeHopLimit indicates an envelope exceeded the maximum routing hop count.
	ErrUniversalEnvelopeHopLimit = errors.New("event: universal event envelope exceeded hop limit")
	// ErrUniversalEnvelopeSignatureRequired indicates a signature was required by policy but missing.
	ErrUniversalEnvelopeSignatureRequired = errors.New("event: universal event envelope signature is required")
	// ErrUniversalEnvelopeSignatureInvalid indicates HMAC-SHA256 verification failed.
	ErrUniversalEnvelopeSignatureInvalid = errors.New("event: universal event envelope signature is invalid")
	// ErrUniversalEnvelopeDuplicate indicates the envelope ID was already admitted within the deduplication window.
	ErrUniversalEnvelopeDuplicate = errors.New("event: duplicate universal event envelope")
)

// UniversalEventSource identifies the originating application, runtime, node, or browser tab.
type UniversalEventSource struct {
	Application  *string `json:"application"`
	Runtime      string  `json:"runtime"`
	RuntimeID    *string `json:"runtimeId"`
	NodeID       *string `json:"nodeId"`
	ProcessID    *int    `json:"processId"`
	TabID        *string `json:"tabId"`
	ConnectionID *string `json:"connectionId"`
}

// UniversalEventContext carries distributed tracing, causality, and actor/tenant metadata.
type UniversalEventContext struct {
	ContextID     *string        `json:"contextId"`
	CorrelationID string         `json:"correlationId"`
	CausationID   *string        `json:"causationId"`
	TraceID       *string        `json:"traceId"`
	SpanID        *string        `json:"spanId"`
	RequestID     *string        `json:"requestId"`
	TenantID      *string        `json:"tenantId"`
	ActorID       *string        `json:"actorId"`
	Baggage       map[string]any `json:"baggage"`
}

// UniversalEventDelivery describes delivery guarantees, partitioning, and request-reply correlation.
type UniversalEventDelivery struct {
	Mode           string  `json:"mode"`
	Attempt        int     `json:"attempt"`
	PartitionKey   *string `json:"partitionKey"`
	Sequence       *int64  `json:"sequence"`
	IdempotencyKey *string `json:"idempotencyKey"`
	ReplyTo        *string `json:"replyTo"`
	RequestID      *string `json:"requestId"`
}

// UniversalEventRouting describes channel targeting, audience scope, and transport hops.
type UniversalEventRouting struct {
	Channel    *string  `json:"channel"`
	Audience   string   `json:"audience"`
	Transports []string `json:"transports"`
	Fallback   []string `json:"fallback"`
	Hops       []string `json:"hops"`
}

// UniversalEventContent wraps the typed schema identifier and event payload.
type UniversalEventContent struct {
	Codec       string `json:"codec"`
	ContentType string `json:"contentType"`
	Schema      string `json:"schema"`
	Payload     any    `json:"payload"`
}

// UniversalEventSecurity carries authentication, classification, and HMAC-SHA256 envelope signature fields.
type UniversalEventSecurity struct {
	Classification string  `json:"classification"`
	Authenticated  bool    `json:"authenticated"`
	Principal      any     `json:"principal"`
	KeyID          *string `json:"keyId"`
	Algorithm      *string `json:"algorithm"`
	Signature      *string `json:"signature"`
	Nonce          *string `json:"nonce"`
}

// UniversalEventEnvelope is the v3 isomorphic wire envelope shared between Go's rawgo-events
// and JavaScript's UniversalEventFabric (frontend/events/universal/envelope/UniversalEventEnvelope.js).
type UniversalEventEnvelope struct {
	Protocol        string                 `json:"protocol"`
	ProtocolVersion int                    `json:"protocolVersion"`
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	Version         int                    `json:"version"`
	OccurredAt      int64                  `json:"occurredAt"`
	EmittedAt       int64                  `json:"emittedAt"`
	ExpiresAt       *int64                 `json:"expiresAt"`
	Source          UniversalEventSource   `json:"source"`
	Context         UniversalEventContext  `json:"context"`
	Delivery        UniversalEventDelivery `json:"delivery"`
	Routing         UniversalEventRouting  `json:"routing"`
	Content         UniversalEventContent  `json:"content"`
	Security        UniversalEventSecurity `json:"security"`
	Metadata        map[string]any         `json:"metadata"`
}

// UniversalEnvelopeOptions configures how a Go Event is wrapped into a UniversalEventEnvelope.
type UniversalEnvelopeOptions struct {
	Application    string
	Runtime        string
	NodeID         string
	TenantID       string
	ActorID        string
	Channel        string
	Audience       string
	Transports     []string
	Classification string
	KeyID            string
	Secret           []byte
	TTL              time.Duration
	DisableRedaction bool
}

// UniversalEnvelopeOption mutates UniversalEnvelopeOptions.
type UniversalEnvelopeOption func(*UniversalEnvelopeOptions)

// WithoutEnvelopeRedaction disables automatic recursive secret redaction during ToUniversalEnvelope export.
// By default, sensitive payload and metadata keys are redacted before client export.
func WithoutEnvelopeRedaction() UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) { o.DisableRedaction = true }
}

// WithEnvelopeApplication sets the source application name on the envelope.
func WithEnvelopeApplication(app string) UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) { o.Application = app }
}

// WithEnvelopeNodeID sets the source nodeId on the envelope.
func WithEnvelopeNodeID(nodeID string) UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) { o.NodeID = nodeID }
}

// WithEnvelopeTenantAndActor sets context.tenantId and context.actorId on the envelope.
func WithEnvelopeTenantAndActor(tenantID, actorID string) UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) {
		o.TenantID = tenantID
		o.ActorID = actorID
	}
}

// WithEnvelopeChannel sets routing.channel and routing.audience on the envelope.
func WithEnvelopeChannel(channel, audience string, transports ...string) UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) {
		o.Channel = channel
		if audience != "" {
			o.Audience = audience
		}
		if len(transports) > 0 {
			o.Transports = append([]string(nil), transports...)
		}
	}
}

// WithEnvelopeSigning signs the envelope using HMAC-SHA256 compatible with WebEventCrypto.js.
func WithEnvelopeSigning(keyID string, secret []byte) UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) {
		o.KeyID = keyID
		o.Secret = append([]byte(nil), secret...)
	}
}

// WithEnvelopeTTL sets an expiration timestamp relative to OccurredAt.
func WithEnvelopeTTL(ttl time.Duration) UniversalEnvelopeOption {
	return func(o *UniversalEnvelopeOptions) { o.TTL = ttl }
}

func strPtrOrNil(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func randomPrefixedID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return prefix + "_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

// ToUniversalEnvelope converts a Go Event into a v3 UniversalEventEnvelope ready for
// WebSocket, SSE, Live, or cross-process transport to UniversalEventFabric.js.
func (ev Event) ToUniversalEnvelope(opts ...UniversalEnvelopeOption) (UniversalEventEnvelope, error) {
	cfg := UniversalEnvelopeOptions{
		Runtime:        "rawgo-server",
		Audience:       "local",
		Classification: "internal",
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
	name := strings.TrimSpace(ev.Name)
	if name == "" {
		return UniversalEventEnvelope{}, ErrInvalidEventName
	}
	if !cfg.DisableRedaction {
		ev = RedactEvent(CloneEventSafe(ev))
	} else {
		ev = CloneEventSafe(ev)
	}
	meta := ExtractEnvelopeMeta(ev)
	now := time.Now()
	occurred := now
	if !meta.OccurredAt.IsZero() {
		occurred = meta.OccurredAt
	} else if !ev.CreatedAt.IsZero() {
		occurred = ev.CreatedAt
	}
	emitted := now
	if !meta.PublishedAt.IsZero() {
		emitted = meta.PublishedAt
	}
	nowMs := occurred.UnixMilli()
	emittedMs := emitted.UnixMilli()
	evID := strings.TrimSpace(ev.ID)
	if evID == "" {
		evID = randomPrefixedID("evt")
	}

	var expiresAt *int64
	if cfg.TTL > 0 {
		exp := nowMs + cfg.TTL.Milliseconds()
		expiresAt = &exp
	}

	channel := cfg.Channel
	if channel == "" && ev.BroadcastTopic != "" {
		channel = ev.BroadcastTopic
	}
	audience := cfg.Audience
	if ev.Broadcast && audience == "local" {
		audience = "broadcast"
	}
	transports := cfg.Transports
	if transports == nil {
		transports = []string{}
	}
	nonce := randomPrefixedID("nonce")
	version := 1
	if meta.SchemaVersion > 0 {
		version = meta.SchemaVersion
	}
	corrID := evID
	if meta.CorrelationID != "" {
		corrID = meta.CorrelationID
	}
	tenantID := cfg.TenantID
	if tenantID == "" {
		tenantID = meta.TenantID
	}
	actorID := cfg.ActorID
	if actorID == "" {
		actorID = meta.ActorID
	}
	partKey := ev.CoalesceKey
	if partKey == "" {
		partKey = meta.OrderingKey
	}

	env := UniversalEventEnvelope{
		Protocol:        UniversalEventProtocol,
		ProtocolVersion: UniversalEventProtocolVersion,
		ID:              evID,
		Name:            name,
		Version:         version,
		OccurredAt:      nowMs,
		EmittedAt:       emittedMs,
		ExpiresAt:       expiresAt,
		Source: UniversalEventSource{
			Application: strPtrOrNil(cfg.Application),
			Runtime:     cfg.Runtime,
			NodeID:      strPtrOrNil(cfg.NodeID),
		},
		Context: UniversalEventContext{
			CorrelationID: corrID,
			CausationID:   strPtrOrNil(meta.CausationID),
			TraceID:       strPtrOrNil(ev.TraceID),
			SpanID:        strPtrOrNil(ev.SpanID),
			TenantID:      strPtrOrNil(tenantID),
			ActorID:       strPtrOrNil(actorID),
		},
		Delivery: UniversalEventDelivery{
			Mode:         "best-effort",
			Attempt:      1,
			PartitionKey: strPtrOrNil(partKey),
		},
		Routing: UniversalEventRouting{
			Channel:    strPtrOrNil(channel),
			Audience:   audience,
			Transports: transports,
			Fallback:   []string{},
			Hops:       []string{},
		},
		Content: UniversalEventContent{
			Codec:       "json",
			ContentType: "application/json",
			Schema:      fmt.Sprintf("%s@%d", name, version),
			Payload:     ev.Payload,
		},
		Security: UniversalEventSecurity{
			Classification: cfg.Classification,
			Authenticated:  false,
			Nonce:          &nonce,
		},
		Metadata: ev.Metadata,
	}

	if len(cfg.Secret) > 0 {
		if err := env.SignHMACSHA256(cfg.KeyID, cfg.Secret); err != nil {
			return UniversalEventEnvelope{}, err
		}
	}
	return env, nil
}

// ToEvent converts a UniversalEventEnvelope into a standard Go Event for Bus dispatch.
func (env UniversalEventEnvelope) ToEvent() Event {
	ev := Event{
		ID:        env.ID,
		Name:      env.Name,
		Payload:   env.Content.Payload,
		Metadata:  env.Metadata,
		CreatedAt: time.UnixMilli(env.OccurredAt).UTC(),
	}
	if env.Source.Application != nil && *env.Source.Application != "" {
		ev.Source = *env.Source.Application
	} else if env.Source.Runtime != "" {
		ev.Source = env.Source.Runtime
	}
	if env.Context.TraceID != nil {
		ev.TraceID = *env.Context.TraceID
	}
	if env.Context.SpanID != nil {
		ev.SpanID = *env.Context.SpanID
	}
	if env.Routing.Channel != nil && *env.Routing.Channel != "" {
		ev.BroadcastTopic = *env.Routing.Channel
		ev.Broadcast = true
	} else if env.Routing.Audience == "broadcast" {
		ev.Broadcast = true
	}
	if env.Delivery.PartitionKey != nil {
		ev.CoalesceKey = *env.Delivery.PartitionKey
	}
	return ev
}

// CanonicalBytes returns the deterministic sorted-key JSON representation of the envelope
// with `security.signature` removed, matching `UniversalEventEnvelope.canonical(value)` in JS.
func (env UniversalEventEnvelope) CanonicalBytes() ([]byte, error) {
	if env.Routing.Transports == nil {
		env.Routing.Transports = []string{}
	}
	if env.Routing.Fallback == nil {
		env.Routing.Fallback = []string{}
	}
	if env.Routing.Hops == nil {
		env.Routing.Hops = []string{}
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	var generic map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	if sec, ok := generic["security"].(map[string]any); ok {
		delete(sec, "signature")
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	out := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return out, nil
}

// SignHMACSHA256 signs the envelope in-place with HMAC-SHA256, producing a base64 signature
// identical to WebEventCrypto.sign in frontend/events/browser/crypto/WebEventCrypto.js.
func (env *UniversalEventEnvelope) SignHMACSHA256(keyID string, secret []byte) error {
	if env == nil {
		return ErrInvalidUniversalEnvelope
	}
	if len(secret) == 0 {
		return errors.New("event: signing secret must not be empty")
	}
	if strings.TrimSpace(keyID) == "" {
		keyID = "events-primary"
	}
	alg := "hmac-sha256"
	env.Security.KeyID = &keyID
	env.Security.Algorithm = &alg
	env.Security.Signature = nil

	canon, err := env.CanonicalBytes()
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(canon)
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	env.Security.Signature = &sig
	return nil
}

// VerifyHMACSHA256 verifies the envelope's HMAC-SHA256 signature against secret.
func (env UniversalEventEnvelope) VerifyHMACSHA256(secret []byte) error {
	if env.Security.Signature == nil || strings.TrimSpace(*env.Security.Signature) == "" {
		return ErrUniversalEnvelopeSignatureRequired
	}
	sigBytes, err := base64.StdEncoding.DecodeString(*env.Security.Signature)
	if err != nil {
		return ErrUniversalEnvelopeSignatureInvalid
	}
	canon, err := env.CanonicalBytes()
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(canon)
	if !hmac.Equal(sigBytes, mac.Sum(nil)) {
		return ErrUniversalEnvelopeSignatureInvalid
	}
	return nil
}

// ParseUniversalEnvelope parses and normalizes a v1/v2/v3 JSON envelope (including
// WebSocket transport frames `{"__rawnodeEventFabric":true,"envelope":{...}}`).
func ParseUniversalEnvelope(rawJSON []byte) (UniversalEventEnvelope, error) {
	trimmed := bytes.TrimSpace(rawJSON)
	if len(trimmed) == 0 {
		return UniversalEventEnvelope{}, ErrInvalidUniversalEnvelope
	}
	var wrapper struct {
		RawNodeFabric bool            `json:"__rawnodeEventFabric"`
		RawGoFabric   bool            `json:"__rawgoEventFabric"`
		Event         string          `json:"event"`
		Envelope      json.RawMessage `json:"envelope"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err == nil && len(wrapper.Envelope) > 0 &&
		(wrapper.RawNodeFabric || wrapper.RawGoFabric || wrapper.Event == "rawnode:event" || wrapper.Event == "rawgo:event") {
		trimmed = wrapper.Envelope
	}

	var env UniversalEventEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return UniversalEventEnvelope{}, fmt.Errorf("%w: %v", ErrInvalidUniversalEnvelope, err)
	}
	if env.Protocol == "" {
		env.Protocol = UniversalEventProtocol
	}
	if env.Protocol != UniversalEventProtocol && env.Protocol != UniversalEventProtocolAlias {
		return UniversalEventEnvelope{}, fmt.Errorf("%w: unsupported protocol %q", ErrInvalidUniversalEnvelope, env.Protocol)
	}
	if env.ProtocolVersion == 0 {
		env.ProtocolVersion = UniversalEventProtocolVersion
	}
	if env.ProtocolVersion < 1 || env.ProtocolVersion > UniversalEventProtocolVersion {
		return UniversalEventEnvelope{}, fmt.Errorf("%w: unsupported protocolVersion %d", ErrInvalidUniversalEnvelope, env.ProtocolVersion)
	}
	env.Name = strings.TrimSpace(env.Name)
	if env.Name == "" {
		return UniversalEventEnvelope{}, ErrInvalidEventName
	}
	for _, r := range env.Name {
		if r < 0x20 || r == 0x7f {
			return UniversalEventEnvelope{}, ErrInvalidEventName
		}
	}
	if env.ID == "" {
		env.ID = randomPrefixedID("evt")
	}
	if env.Version <= 0 {
		env.Version = 1
	}
	if env.OccurredAt <= 0 {
		env.OccurredAt = time.Now().UnixMilli()
	}
	if env.EmittedAt <= 0 {
		env.EmittedAt = env.OccurredAt
	}
	if env.Routing.Transports == nil {
		env.Routing.Transports = []string{}
	}
	if env.Routing.Fallback == nil {
		env.Routing.Fallback = []string{}
	}
	if env.Routing.Hops == nil {
		env.Routing.Hops = []string{}
	}
	return env, nil
}

// SeenEventWindow is a bounded, TTL-aware deduplication window for envelope IDs,
// matching frontend/events/universal/security/SeenEventWindow.js.
type SeenEventWindow struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	entries    map[string]int64
	order      []string
}

// NewSeenEventWindow creates a bounded deduplication window.
func NewSeenEventWindow(maxEntries int, ttl time.Duration) *SeenEventWindow {
	if maxEntries <= 0 {
		maxEntries = 10000
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &SeenEventWindow{
		maxEntries: maxEntries,
		ttl:        ttl,
		entries:    make(map[string]int64),
	}
}

// CheckAndAdd returns true if eventID has not been seen within the TTL window and records it.
// Returns false if eventID is a duplicate.
func (w *SeenEventWindow) CheckAndAdd(eventID string) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return false
	}
	nowMs := time.Now().UnixMilli()
	w.mu.Lock()
	defer w.mu.Unlock()

	if exp, ok := w.entries[eventID]; ok {
		if exp > nowMs {
			return false
		}
		delete(w.entries, eventID)
	}
	for len(w.entries) >= w.maxEntries && len(w.order) > 0 {
		oldest := w.order[0]
		w.order = w.order[1:]
		delete(w.entries, oldest)
	}
	w.entries[eventID] = nowMs + w.ttl.Milliseconds()
	w.order = append(w.order, eventID)
	return true
}

// UniversalIngestOptions configures verification and deduplication when admitting
// a UniversalEventEnvelope into a Go Event Bus.
type UniversalIngestOptions struct {
	Secret           []byte
	RequireSignature bool
	MaxHops          int
	MaxClockSkew     time.Duration
	SeenWindow       *SeenEventWindow
	ChannelAllowlist []string
}

// IngestUniversalEnvelope parses, verifies, deduplicates, and dispatches a UniversalEventEnvelope
// onto the Bus.
func (b *Bus) IngestUniversalEnvelope(ctx context.Context, rawJSON []byte, opts UniversalIngestOptions) (PublishReport, UniversalEventEnvelope, error) {
	if b == nil {
		return PublishReport{}, UniversalEventEnvelope{}, ErrNilBus
	}
	env, err := ParseUniversalEnvelope(rawJSON)
	if err != nil {
		return PublishReport{}, UniversalEventEnvelope{}, err
	}
	maxHops := opts.MaxHops
	if maxHops <= 0 {
		maxHops = 8
	}
	if len(env.Routing.Hops) > maxHops {
		return PublishReport{}, env, ErrUniversalEnvelopeHopLimit
	}
	if env.ExpiresAt != nil {
		skewMs := opts.MaxClockSkew.Milliseconds()
		if skewMs < 0 {
			skewMs = 0
		}
		if *env.ExpiresAt <= time.Now().UnixMilli()-skewMs {
			return PublishReport{}, env, ErrUniversalEnvelopeExpired
		}
	}
	if opts.RequireSignature || (env.Security.Signature != nil && *env.Security.Signature != "" && len(opts.Secret) > 0) {
		if err := env.VerifyHMACSHA256(opts.Secret); err != nil {
			return PublishReport{}, env, err
		}
	}
	if len(opts.ChannelAllowlist) > 0 && env.Routing.Channel != nil && *env.Routing.Channel != "" {
		allowed := false
		for _, pattern := range opts.ChannelAllowlist {
			if MatchesTopic(pattern, *env.Routing.Channel) {
				allowed = true
				break
			}
		}
		if !allowed {
			return PublishReport{}, env, fmt.Errorf("event: channel %q is not authorized", *env.Routing.Channel)
		}
	}
	if opts.SeenWindow != nil {
		if !opts.SeenWindow.CheckAndAdd(env.ID) {
			return PublishReport{}, env, ErrUniversalEnvelopeDuplicate
		}
	}
	rep, err := b.PublishWithReport(ctx, env.ToEvent())
	return rep, env, err
}
