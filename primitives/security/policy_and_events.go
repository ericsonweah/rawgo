package security

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Additional sentinel errors for rawgo-security v0.2.0.
var (
	ErrInvalidConfiguration   = errors.New("security: invalid security configuration")
	ErrDisallowedOrigin       = errors.New("security: request origin is not permitted")
	ErrDisallowedHost         = errors.New("security: request Host header is not permitted")
	ErrUnsafeRedirect         = errors.New("security: redirect destination is unsafe or untrusted")
	ErrPayloadTooLarge        = errors.New("security: request body or decompressed payload exceeds limit")
	ErrDecompressionBomb      = ErrPayloadTooLarge
	ErrRateLimited            = errors.New("security: rate limit exceeded")
	ErrConcurrencyLimited     = errors.New("security: concurrent request limit exceeded")
	ErrReplayDetected         = errors.New("security: single-use token or webhook nonce replay detected")
	ErrNonceReplayed          = ErrReplayDetected
	ErrSignatureMismatch      = errors.New("security: cryptographic signature verification failed")
	ErrWebhookSignatureFailed = ErrSignatureMismatch
	ErrSignedRequestInvalid   = ErrSignatureMismatch
	ErrTimestampExpired       = errors.New("security: signed timestamp outside allowed clock-skew window")
	ErrWebhookTimestampSkew   = ErrTimestampExpired
	ErrSSRFBlocked            = errors.New("security: outbound connection blocked by SSRF policy")
	ErrPathTraversal          = errors.New("security: path traversal or unsafe file path rejected")
	ErrUnsafePath             = ErrPathTraversal
	ErrDisallowedUploadType   = errors.New("security: upload content type or extension is not permitted")
	ErrUploadPolicyDenied     = ErrDisallowedUploadType
	ErrPolicyEvalFailed       = errors.New("security: policy evaluation failed (fail-closed)")
)

// SecurityEventCategory classifies security telemetry events.
type SecurityEventCategory string

const (
	EventPolicyDecision   SecurityEventCategory = "policy_decision"
	EventCSRFFailure      SecurityEventCategory = "csrf_failure"
	EventCORSFailure      SecurityEventCategory = "cors_failure"
	EventHostFailure      SecurityEventCategory = "host_failure"
	EventRateLimitDrop    SecurityEventCategory = "rate_limit_drop"
	EventConcurrencyDrop  SecurityEventCategory = "concurrency_drop"
	EventWebhookFailure   SecurityEventCategory = "webhook_failure"
	EventSignedReqFailure SecurityEventCategory = "signed_request_failure"
	EventSSRFBlocked      SecurityEventCategory = "ssrf_blocked"
	EventUploadRejected   SecurityEventCategory = "upload_rejected"
)

const (
	cspNonceCtxKey      ctxKey = 3
	tenantIDCtxKey      ctxKey = 4
	correlationIDCtxKey ctxKey = 5
)

// WithCSPNonce stores a per-request CSP nonce in ctx.
func WithCSPNonce(ctx context.Context, nonce string) context.Context {
	return context.WithValue(ctx, cspNonceCtxKey, nonce)
}

// CSPNonceFromContext retrieves the per-request CSP nonce from ctx, or "".
func CSPNonceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(cspNonceCtxKey).(string)
	return v
}

// WithTenantID binds a trusted tenant identifier to ctx.
func WithTenantID(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantIDCtxKey, strings.TrimSpace(tenantID))
}

// TenantIDFromContext retrieves the trusted tenant identifier from ctx, or "".
func TenantIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(tenantIDCtxKey).(string)
	return v
}

// WithCorrelationID binds a request correlation ID to ctx.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationIDCtxKey, strings.TrimSpace(id))
}

// CorrelationIDFromContext retrieves the request correlation ID from ctx, or "".
func CorrelationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(correlationIDCtxKey).(string)
	return v
}

// EnforcementMode controls whether a security control blocks violations or only reports them.
type EnforcementMode uint8

const (
	// ModeEnforce blocks policy violations (default fail-closed behavior).
	ModeEnforce EnforcementMode = 0
	// ModeReportOnly records telemetry and emits SecurityEvents without blocking the request.
	ModeReportOnly EnforcementMode = 1
)

// String returns the name of the EnforcementMode.
func (m EnforcementMode) String() string {
	if m == ModeReportOnly {
		return "report_only"
	}
	return "enforce"
}

// DecisionOutcome describes the result of a security control evaluation.
type DecisionOutcome string

const (
	OutcomeAllow      DecisionOutcome = "allow"
	OutcomeDeny       DecisionOutcome = "deny"
	OutcomeReportOnly DecisionOutcome = "report_only"
	OutcomeError      DecisionOutcome = "error_fail_closed"
)

// SecurityEvent represents a structured, redacted security telemetry event.
// Keys, passwords, raw tokens, session IDs, and cookies are never stored in SecurityEvent.
type SecurityEvent struct {
	Timestamp     time.Time             `json:"timestamp"`
	Category      SecurityEventCategory `json:"category,omitempty"`
	Control       string                `json:"control"`
	PolicyID      string                `json:"policy_id,omitempty"`
	Outcome       DecisionOutcome       `json:"outcome"`
	Mode          EnforcementMode       `json:"mode,omitempty"`
	Reason        string                `json:"reason"`
	ClientIP      string                `json:"client_ip,omitempty"`
	TenantID      string                `json:"tenant_id,omitempty"`
	PrincipalID   string                `json:"principal_id,omitempty"`
	CorrelationID string                `json:"correlation_id,omitempty"`
	Method        string                `json:"method,omitempty"`
	Path          string                `json:"path,omitempty"`
	Metadata      map[string]string     `json:"metadata,omitempty"`
}

// SecurityMetricsSnapshot captures point-in-time counters for security enforcement.
type SecurityMetricsSnapshot struct {
	DecisionsAllowed    uint64 `json:"decisions_allowed"`
	DecisionsDenied     uint64 `json:"decisions_denied"`
	DecisionsReportOnly uint64 `json:"decisions_report_only"`
	CSRFRejected        uint64 `json:"csrf_rejected"`
	CORSRejected        uint64 `json:"cors_rejected"`
	HostRejected        uint64 `json:"host_rejected"`
	RateLimited         uint64 `json:"rate_limited"`
	ConcurrencyLimited  uint64 `json:"concurrency_limited"`
	BodyLimitExceeded   uint64 `json:"body_limit_exceeded"`
	WebhookVerified     uint64 `json:"webhook_verified"`
	WebhookRejected     uint64 `json:"webhook_rejected"`
	ReplayRejected      uint64 `json:"replay_rejected"`
	SSRFBlocked         uint64 `json:"ssrf_blocked"`
	UploadRejected      uint64 `json:"upload_rejected"`
	EventsEmitted       uint64 `json:"events_emitted"`
	EventsDropped       uint64 `json:"events_dropped"`
}

// SecurityAuditor records atomic security counters, maintains a bounded ring buffer
// of recent SecurityEvents, and invokes an optional observer hook without panicking or blocking.
type SecurityAuditor struct {
	decisionsAllowed    atomic.Uint64
	decisionsDenied     atomic.Uint64
	decisionsReportOnly atomic.Uint64
	csrfRejected        atomic.Uint64
	corsRejected        atomic.Uint64
	hostRejected        atomic.Uint64
	rateLimited         atomic.Uint64
	concurrencyLimited  atomic.Uint64
	bodyLimitExceeded   atomic.Uint64
	webhookVerified     atomic.Uint64
	webhookRejected     atomic.Uint64
	replayRejected      atomic.Uint64
	ssrfBlocked         atomic.Uint64
	uploadRejected      atomic.Uint64
	eventsEmitted       atomic.Uint64
	eventsDropped       atomic.Uint64

	mu       sync.Mutex
	capacity int
	ring     []SecurityEvent
	cursor   int
	hook     func(SecurityEvent)
}

// NewSecurityAuditor creates a bounded SecurityAuditor retaining up to maxRecentEvents in memory.
func NewSecurityAuditor(maxRecentEvents int, hook func(SecurityEvent)) *SecurityAuditor {
	if maxRecentEvents <= 0 {
		maxRecentEvents = 256
	}
	return &SecurityAuditor{
		capacity: maxRecentEvents,
		ring:     make([]SecurityEvent, 0, maxRecentEvents),
		hook:     hook,
	}
}

// Record emits a SecurityEvent, updates counters, and safely invokes any configured observer callback.
func (a *SecurityAuditor) Record(ev SecurityEvent) {
	if a == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if len(ev.Metadata) > 0 {
		ev.Metadata = RedactMetadataMap(ev.Metadata)
	}
	switch ev.Outcome {
	case OutcomeAllow:
		a.decisionsAllowed.Add(1)
	case OutcomeDeny, OutcomeError:
		a.decisionsDenied.Add(1)
	case OutcomeReportOnly:
		a.decisionsReportOnly.Add(1)
	}
	switch ev.Category {
	case EventCSRFFailure:
		a.csrfRejected.Add(1)
	case EventRateLimitDrop:
		a.rateLimited.Add(1)
	case EventConcurrencyDrop:
		a.concurrencyLimited.Add(1)
	case EventWebhookFailure:
		a.webhookRejected.Add(1)
		if strings.Contains(ev.Reason, "replay") {
			a.replayRejected.Add(1)
		}
	case EventSignedReqFailure:
		if strings.Contains(ev.Reason, "replay") {
			a.replayRejected.Add(1)
		}
	case EventSSRFBlocked:
		a.ssrfBlocked.Add(1)
	case EventUploadRejected:
		a.uploadRejected.Add(1)
	case EventPolicyDecision:
		if strings.Contains(ev.Reason, "too_large") || strings.Contains(ev.Reason, "max_body_bytes") {
			a.bodyLimitExceeded.Add(1)
		}
	}

	a.eventsEmitted.Add(1)
	a.mu.Lock()
	if len(a.ring) < a.capacity {
		a.ring = append(a.ring, ev)
	} else {
		a.ring[a.cursor] = ev
		a.cursor = (a.cursor + 1) % a.capacity
	}
	hook := a.hook
	a.mu.Unlock()

	if hook != nil {
		func() {
			defer func() {
				if recover() != nil {
					a.eventsDropped.Add(1)
				}
			}()
			hook(ev)
		}()
	}
}

// RecentEvents returns a chronological copy of the buffered SecurityEvents.
func (a *SecurityAuditor) RecentEvents() []SecurityEvent {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	n := len(a.ring)
	out := make([]SecurityEvent, n)
	if n < a.capacity || a.cursor == 0 {
		copy(out, a.ring)
		return out
	}
	firstPart := a.capacity - a.cursor
	copy(out, a.ring[a.cursor:])
	copy(out[firstPart:], a.ring[:a.cursor])
	return out
}

// Snapshot returns a point-in-time SecurityMetricsSnapshot.
func (a *SecurityAuditor) Snapshot() SecurityMetricsSnapshot {
	if a == nil {
		return SecurityMetricsSnapshot{}
	}
	return SecurityMetricsSnapshot{
		DecisionsAllowed:    a.decisionsAllowed.Load(),
		DecisionsDenied:     a.decisionsDenied.Load(),
		DecisionsReportOnly: a.decisionsReportOnly.Load(),
		CSRFRejected:        a.csrfRejected.Load(),
		CORSRejected:        a.corsRejected.Load(),
		HostRejected:        a.hostRejected.Load(),
		RateLimited:         a.rateLimited.Load(),
		ConcurrencyLimited:  a.concurrencyLimited.Load(),
		BodyLimitExceeded:   a.bodyLimitExceeded.Load(),
		WebhookVerified:     a.webhookVerified.Load(),
		WebhookRejected:     a.webhookRejected.Load(),
		ReplayRejected:      a.replayRejected.Load(),
		SSRFBlocked:         a.ssrfBlocked.Load(),
		UploadRejected:      a.uploadRejected.Load(),
		EventsEmitted:       a.eventsEmitted.Load(),
		EventsDropped:       a.eventsDropped.Load(),
	}
}

// RedactMetadataMap returns a copy of meta with sensitive keys (passwords, secrets, tokens, cookies, keys, authorization) redacted.
func RedactMetadataMap(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		if IsSensitiveKeyName(k) {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// RedactHeaders returns a redacted map of HTTP headers safe for logging or diagnostic output.
func RedactHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if IsSensitiveKeyName(k) {
			out[k] = "[REDACTED]"
		} else {
			out[k] = strings.Join(vals, ", ")
		}
	}
	return out
}

// IsSensitiveKeyName reports whether key matches a credential, token, cookie, secret, or signature field name.
func IsSensitiveKeyName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, pat := range []string{
		"password", "passwd", "secret", "token", "cookie", "set-cookie",
		"authorization", "api_key", "apikey", "x-api-key", "x-csrf-token",
		"private_key", "client_secret", "signature", "session",
	} {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// PolicyRule defines a scoped security rule with optional path-prefix matching,
// explicit path exceptions, tenant scoping, and fail-closed custom evaluation.
type PolicyRule struct {
	ID           string
	PathPrefixes []string
	ExcludePaths []string
	TenantIDs    []string
	Mode         EnforcementMode
	Evaluate     func(r *http.Request) error
}

// PolicyEngine evaluates ordered PolicyRules with deterministic precedence and fail-closed error handling.
type PolicyEngine struct {
	mu      sync.RWMutex
	rules   []PolicyRule
	auditor *SecurityAuditor
}

// NewPolicyEngine creates a PolicyEngine backed by auditor.
func NewPolicyEngine(auditor *SecurityAuditor, rules ...PolicyRule) (*PolicyEngine, error) {
	for _, rl := range rules {
		if strings.TrimSpace(rl.ID) == "" {
			return nil, errors.New("security: PolicyRule.ID cannot be empty")
		}
		if rl.Evaluate == nil {
			return nil, errors.New("security: PolicyRule.Evaluate cannot be nil")
		}
	}
	return &PolicyEngine{
		rules:   append([]PolicyRule(nil), rules...),
		auditor: auditor,
	}, nil
}

// EvaluateRequest evaluates all matching PolicyRules in registration order.
// If a rule's Evaluate function panics or returns an error in ModeEnforce, EvaluateRequest
// fails closed and returns that error immediately.
func (pe *PolicyEngine) EvaluateRequest(r *http.Request) error {
	if pe == nil {
		return nil
	}
	pe.mu.RLock()
	rules := pe.rules
	pe.mu.RUnlock()

	reqPath := r.URL.Path
	tenantID := TenantIDFromContext(r.Context())
	var principalID string
	if p, ok := PrincipalFromContext(r.Context()); ok {
		principalID = p.ID
	}

	for _, rule := range rules {
		if !ruleMatchesRequest(rule, reqPath, tenantID) {
			continue
		}

		var evalErr error
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					evalErr = ErrPolicyEvalFailed
				}
			}()
			evalErr = rule.Evaluate(r)
		}()

		if evalErr != nil {
			if rule.Mode == ModeReportOnly {
				if pe.auditor != nil {
					pe.auditor.Record(SecurityEvent{
						Control:       "policy_engine",
						PolicyID:      rule.ID,
						Outcome:       OutcomeReportOnly,
						Reason:        evalErr.Error(),
						TenantID:      tenantID,
						PrincipalID:   principalID,
						CorrelationID: CorrelationIDFromContext(r.Context()),
						Method:        r.Method,
						Path:          reqPath,
					})
				}
				continue
			}
			if pe.auditor != nil {
				pe.auditor.Record(SecurityEvent{
					Control:       "policy_engine",
					PolicyID:      rule.ID,
					Outcome:       OutcomeDeny,
					Reason:        evalErr.Error(),
					TenantID:      tenantID,
					PrincipalID:   principalID,
					CorrelationID: CorrelationIDFromContext(r.Context()),
					Method:        r.Method,
					Path:          reqPath,
				})
			}
			return evalErr
		}
	}

	if pe.auditor != nil {
		pe.auditor.Record(SecurityEvent{
			Control:       "policy_engine",
			Outcome:       OutcomeAllow,
			Reason:        "all matching rules passed",
			TenantID:      tenantID,
			PrincipalID:   principalID,
			CorrelationID: CorrelationIDFromContext(r.Context()),
			Method:        r.Method,
			Path:          reqPath,
		})
	}
	return nil
}

// Middleware returns an http.Handler middleware enforcing the PolicyEngine.
func (pe *PolicyEngine) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := pe.EvaluateRequest(r); err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func ruleMatchesRequest(rule PolicyRule, reqPath, tenantID string) bool {
	for _, ex := range rule.ExcludePaths {
		if ex == reqPath || (strings.HasSuffix(ex, "/") && strings.HasPrefix(reqPath, ex)) {
			return false
		}
	}
	if len(rule.TenantIDs) > 0 {
		matchedTenant := false
		for _, t := range rule.TenantIDs {
			if t == tenantID {
				matchedTenant = true
				break
			}
		}
		if !matchedTenant {
			return false
		}
	}
	if len(rule.PathPrefixes) == 0 {
		return true
	}
	for _, pref := range rule.PathPrefixes {
		if strings.HasPrefix(reqPath, pref) {
			return true
		}
	}
	return false
}
