package nexosjs

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Version identifies the standalone release version of primitives/nexosjs.
const Version = "v0.2.0"

// ============================================================================
// 1. Cryptographically Sealed Resumable Closure Snapshots (ResumableSnapshotCodec)
// ============================================================================

const (
	// MimeNexosResumableSnapshot is the script-tag MIME type for O(1) resumable island closure snapshots.
	MimeNexosResumableSnapshot = "application/vnd.nexos.resumable+json"

	resumableCompactPrefix  = "nxrs1"
	resumableHMACDomain     = "nexos-resumable-snapshot-v1"
	defaultResumableTTL     = 30 * time.Minute
	defaultMaxSnapshotBytes = 64 * 1024
)

var defaultResumableSensitivePatterns = []string{
	"password",
	"passwd",
	"secret",
	"private_key",
	"privatekey",
	"api_key",
	"apikey",
	"access_token",
	"accesstoken",
	"refresh_token",
	"refreshtoken",
	"client_secret",
	"totp",
	"pepper",
	"ssn",
	"credit_card",
	"authorization",
	"cookie",
}

// HydrationStrategy defines when and how a client island wakes on the browser.
type HydrationStrategy string

const (
	// HydrationStrategyEager wakes the island immediately during initial document load.
	HydrationStrategyEager HydrationStrategy = "eager"
	// HydrationStrategyVisible wakes the island via IntersectionObserver when scrolled into view.
	HydrationStrategyVisible HydrationStrategy = "visible"
	// HydrationStrategyIdle wakes the island during browser idle periods via requestIdleCallback.
	HydrationStrategyIdle HydrationStrategy = "idle"
	// HydrationStrategyInteraction wakes the island in O(1) on first delegated user event without eager JS execution.
	HydrationStrategyInteraction HydrationStrategy = "interaction"
	// HydrationStrategyMedia wakes the island when a CSS matchMedia query matches.
	HydrationStrategyMedia HydrationStrategy = "media"
)

// NormalizeHydrationStrategy normalizes s (mapping legacy "immediate" to "eager" and defaulting empty to "interaction").
func NormalizeHydrationStrategy(s HydrationStrategy) (HydrationStrategy, error) {
	norm := strings.ToLower(strings.TrimSpace(string(s)))
	switch norm {
	case "", string(HydrationStrategyInteraction):
		return HydrationStrategyInteraction, nil
	case "immediate", string(HydrationStrategyEager):
		return HydrationStrategyEager, nil
	case string(HydrationStrategyVisible):
		return HydrationStrategyVisible, nil
	case string(HydrationStrategyIdle):
		return HydrationStrategyIdle, nil
	case string(HydrationStrategyMedia):
		return HydrationStrategyMedia, nil
	default:
		return "", NewError(
			"NEXOS_HYDRATION_STRATEGY_INVALID",
			fmt.Sprintf("Unsupported hydration strategy %q.", s),
			http.StatusBadRequest,
			map[string]any{"strategy": string(s)},
		)
	}
}

// ResumableSnapshotCodecOptions configures ResumableSnapshotCodec.
type ResumableSnapshotCodecOptions struct {
	ActiveKID              string
	Keys                   map[string][]byte
	DefaultTTL             time.Duration
	MaxPayloadBytes        int
	SensitiveFieldPatterns []string
	RejectSensitiveFields  bool
	Now                    func() time.Time
}

// ResumableSnapshotCodec serializes, redacts, HMAC-SHA256-seals, and verifies per-island lexical
// closure state with key-ID rotation, TTL expiration, and route-path binding.
type ResumableSnapshotCodec struct {
	mu                    sync.RWMutex
	activeKID             string
	keys                  map[string][]byte
	defaultTTL            time.Duration
	maxPayloadBytes       int
	sensitivePatterns     []string
	rejectSensitiveFields bool
	nowFn                 func() time.Time
}

// NewResumableSnapshotCodec constructs a validated ResumableSnapshotCodec.
func NewResumableSnapshotCodec(opts ResumableSnapshotCodecOptions) (*ResumableSnapshotCodec, error) {
	activeKID := strings.TrimSpace(opts.ActiveKID)
	if activeKID == "" || strings.ContainsAny(activeKID, ".| \t\r\n") {
		return nil, NewError("NEXOS_RESUMABLE_KEY_INVALID", "ActiveKID must be non-empty and free of delimiter characters.", http.StatusBadRequest, nil)
	}
	if len(opts.Keys) == 0 {
		return nil, NewError("NEXOS_RESUMABLE_KEY_INVALID", "At least one HMAC signing key is required.", http.StatusBadRequest, nil)
	}
	clonedKeys := make(map[string][]byte, len(opts.Keys))
	for rawKID, secret := range opts.Keys {
		kid := strings.TrimSpace(rawKID)
		if kid == "" || strings.ContainsAny(kid, ".| \t\r\n") {
			return nil, NewError("NEXOS_RESUMABLE_KEY_INVALID", fmt.Sprintf("Invalid key ID %q.", rawKID), http.StatusBadRequest, nil)
		}
		if len(secret) < 16 {
			return nil, NewError("NEXOS_RESUMABLE_KEY_INVALID", fmt.Sprintf("HMAC key %q must be at least 16 bytes.", kid), http.StatusBadRequest, nil)
		}
		clonedKeys[kid] = bytes.Clone(secret)
	}
	if _, ok := clonedKeys[activeKID]; !ok {
		return nil, NewError("NEXOS_RESUMABLE_KEY_INVALID", fmt.Sprintf("ActiveKID %q is not present in Keys.", activeKID), http.StatusBadRequest, nil)
	}

	ttl := opts.DefaultTTL
	if ttl <= 0 {
		ttl = defaultResumableTTL
	}
	maxBytes := opts.MaxPayloadBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxSnapshotBytes
	}

	patterns := make([]string, 0, len(defaultResumableSensitivePatterns)+len(opts.SensitiveFieldPatterns))
	seen := make(map[string]struct{})
	for _, p := range append(slices.Clone(defaultResumableSensitivePatterns), opts.SensitiveFieldPatterns...) {
		clean := strings.ToLower(strings.TrimSpace(p))
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; !dup {
			seen[clean] = struct{}{}
			patterns = append(patterns, clean)
		}
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return &ResumableSnapshotCodec{
		activeKID:             activeKID,
		keys:                  clonedKeys,
		defaultTTL:            ttl,
		maxPayloadBytes:       maxBytes,
		sensitivePatterns:     patterns,
		rejectSensitiveFields: opts.RejectSensitiveFields,
		nowFn:                 nowFn,
	}, nil
}

// ActiveKID returns the currently active HMAC signing key identifier.
func (c *ResumableSnapshotCodec) ActiveKID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.activeKID
}

// RotateKey installs or updates `newKID` and promotes it to the active signing key while retaining
// previously registered keys for graceful verification during key rotation.
func (c *ResumableSnapshotCodec) RotateKey(newKID string, secret []byte) error {
	kid := strings.TrimSpace(newKID)
	if kid == "" || strings.ContainsAny(kid, ".| \t\r\n") || len(secret) < 16 {
		return NewError("NEXOS_RESUMABLE_KEY_INVALID", "RotateKey requires a clean key ID and >= 16-byte secret.", http.StatusBadRequest, nil)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys[kid] = bytes.Clone(secret)
	c.activeKID = kid
	return nil
}

// RevokeKey removes a retired key ID so snapshots sealed with it are immediately rejected.
// The currently active signing key cannot be revoked before rotating to a replacement key.
func (c *ResumableSnapshotCodec) RevokeKey(oldKID string) error {
	kid := strings.TrimSpace(oldKID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if kid == c.activeKID {
		return NewError("NEXOS_RESUMABLE_KEY_INVALID", "Cannot revoke the currently active signing key.", http.StatusConflict, nil)
	}
	delete(c.keys, kid)
	return nil
}

// ResumableSnapshotInput describes an island's lexical closure state to be sealed.
type ResumableSnapshotInput struct {
	IslandID   string            `json:"islandId"`
	ModuleURL  string            `json:"moduleUrl"`
	ExportName string            `json:"exportName,omitempty"`
	RoutePath  string            `json:"routePath"`
	Strategy   HydrationStrategy `json:"strategy,omitempty"`
	Events     []string          `json:"events,omitempty"`
	MediaQuery string            `json:"mediaQuery,omitempty"`
	Scope      map[string]any    `json:"scope"`
	TTL        time.Duration     `json:"-"`
	IssuedAt   time.Time         `json:"-"`
}

// ResumableSnapshotPayload is the canonical unmarshaled closure snapshot returned after HMAC & TTL verification.
type ResumableSnapshotPayload struct {
	Version        int               `json:"v"`
	KID            string            `json:"kid"`
	IslandID       string            `json:"islandId"`
	ModuleURL      string            `json:"moduleUrl"`
	ExportName     string            `json:"exportName"`
	RoutePath      string            `json:"routePath"`
	Strategy       HydrationStrategy `json:"strategy"`
	Events         []string          `json:"events,omitempty"`
	MediaQuery     string            `json:"mediaQuery,omitempty"`
	IssuedAtUnix   int64             `json:"iat"`
	ExpiresAtUnix  int64             `json:"exp"`
	RedactedFields []string          `json:"redactedFields,omitempty"`
	Scope          map[string]any    `json:"scope"`
}

// MarshalResumableSnapshot sanitizes/redacts sensitive lexical fields, binds `RoutePath` and TTL,
// and returns a compact HMAC-SHA256-sealed token (`nxrs1.<kid>.<b64url(payload)>.<b64url(mac)>`).
func (c *ResumableSnapshotCodec) MarshalResumableSnapshot(in ResumableSnapshotInput) (string, *ResumableSnapshotPayload, error) {
	if c == nil {
		return "", nil, NewError("NEXOS_RESUMABLE_CODEC_NIL", "ResumableSnapshotCodec is nil.", http.StatusInternalServerError, nil)
	}
	islandID := strings.TrimSpace(in.IslandID)
	moduleURL := strings.TrimSpace(in.ModuleURL)
	if islandID == "" || moduleURL == "" {
		return "", nil, NewError("NEXOS_RESUMABLE_INVALID_INPUT", "IslandID and ModuleURL are required.", http.StatusBadRequest, nil)
	}
	if strings.ContainsAny(islandID, "| \t\r\n") {
		return "", nil, NewError("NEXOS_RESUMABLE_INVALID_INPUT", "IslandID contains forbidden whitespace or delimiter characters.", http.StatusBadRequest, nil)
	}
	strategy, err := NormalizeHydrationStrategy(in.Strategy)
	if err != nil {
		return "", nil, err
	}
	if strategy == HydrationStrategyMedia && strings.TrimSpace(in.MediaQuery) == "" {
		return "", nil, NewError("NEXOS_RESUMABLE_INVALID_INPUT", "MediaQuery is required when Strategy is 'media'.", http.StatusBadRequest, nil)
	}

	routePath := normalizeCleanPath(in.RoutePath)
	exportName := strings.TrimSpace(in.ExportName)
	if exportName == "" {
		exportName = "resume"
	}

	events := normalizeEventNames(in.Events)
	if strategy == HydrationStrategyInteraction && len(events) == 0 {
		events = []string{"click"}
	}

	var redactedPaths []string
	sanitizedScope := c.sanitizeScopeMap(in.Scope, "", &redactedPaths)
	sort.Strings(redactedPaths)
	if c.rejectSensitiveFields && len(redactedPaths) > 0 {
		return "", nil, NewError(
			"NEXOS_RESUMABLE_SENSITIVE_FIELD",
			"Sensitive lexical state fields cannot be serialized into a client resumable snapshot.",
			http.StatusUnprocessableEntity,
			map[string]any{"fields": redactedPaths},
		)
	}

	c.mu.RLock()
	kid := c.activeKID
	secret := bytes.Clone(c.keys[kid])
	ttl := in.TTL
	if ttl <= 0 {
		ttl = c.defaultTTL
	}
	nowFn := c.nowFn
	maxBytes := c.maxPayloadBytes
	c.mu.RUnlock()
	defer clear(secret)

	iat := in.IssuedAt
	if iat.IsZero() {
		iat = nowFn().UTC()
	} else {
		iat = iat.UTC()
	}
	exp := iat.Add(ttl)

	payload := &ResumableSnapshotPayload{
		Version:        1,
		KID:            kid,
		IslandID:       islandID,
		ModuleURL:      moduleURL,
		ExportName:     exportName,
		RoutePath:      routePath,
		Strategy:       strategy,
		Events:         events,
		MediaQuery:     strings.TrimSpace(in.MediaQuery),
		IssuedAtUnix:   iat.Unix(),
		ExpiresAtUnix:  exp.Unix(),
		RedactedFields: redactedPaths,
		Scope:          sanitizedScope,
	}

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", nil, NewError("NEXOS_RESUMABLE_ENCODE_FAILED", "Failed to serialize closure snapshot.", http.StatusBadRequest, nil)
	}
	if len(rawJSON) > maxBytes {
		return "", nil, NewError(
			"NEXOS_RESUMABLE_BUDGET_EXCEEDED",
			fmt.Sprintf("Resumable snapshot (%d bytes) exceeds MaxPayloadBytes (%d).", len(rawJSON), maxBytes),
			http.StatusRequestEntityTooLarge,
			nil,
		)
	}

	b64Payload := base64.RawURLEncoding.EncodeToString(rawJSON)
	macBytes := computeResumableHMAC(secret, kid, routePath, islandID, b64Payload)
	b64MAC := base64.RawURLEncoding.EncodeToString(macBytes)
	sealed := resumableCompactPrefix + "." + kid + "." + b64Payload + "." + b64MAC
	return sealed, payload, nil
}

// VerifyAndUnmarshalResumableSnapshot verifies the HMAC-SHA256 seal (supporting key rotation),
// validates TTL freshness, enforces route-path binding (`expectedRoutePath`), and returns the decoded payload.
func (c *ResumableSnapshotCodec) VerifyAndUnmarshalResumableSnapshot(sealed string, expectedRoutePath string) (*ResumableSnapshotPayload, error) {
	if c == nil {
		return nil, NewError("NEXOS_RESUMABLE_CODEC_NIL", "ResumableSnapshotCodec is nil.", http.StatusInternalServerError, nil)
	}
	trimmed := strings.TrimSpace(sealed)
	parts := strings.Split(trimmed, ".")
	if len(parts) != 4 || parts[0] != resumableCompactPrefix || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return nil, NewError("NEXOS_RESUMABLE_FORMAT_INVALID", "Malformed sealed resumable snapshot envelope.", http.StatusBadRequest, nil)
	}

	kid := parts[1]
	b64Payload := parts[2]
	suppliedMAC, err := decodeResumableB64URL(parts[3])
	if err != nil || len(suppliedMAC) != sha256.Size {
		return nil, NewError("NEXOS_RESUMABLE_SIGNATURE_INVALID", "Malformed resumable snapshot HMAC tag.", http.StatusForbidden, nil)
	}

	c.mu.RLock()
	secret, exists := c.keys[kid]
	secretCopy := bytes.Clone(secret)
	now := c.nowFn().UTC()
	maxBytes := c.maxPayloadBytes
	c.mu.RUnlock()
	defer clear(secretCopy)

	if !exists || len(secretCopy) == 0 {
		return nil, NewError("NEXOS_RESUMABLE_UNKNOWN_KID", fmt.Sprintf("Unknown or revoked resumable key ID %q.", kid), http.StatusForbidden, map[string]any{"kid": kid})
	}

	rawJSON, err := decodeResumableB64URL(b64Payload)
	if err != nil || len(rawJSON) == 0 || len(rawJSON) > maxBytes {
		return nil, NewError("NEXOS_RESUMABLE_FORMAT_INVALID", "Invalid or oversized resumable payload encoding.", http.StatusBadRequest, nil)
	}

	var payload ResumableSnapshotPayload
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return nil, NewError("NEXOS_RESUMABLE_FORMAT_INVALID", "Malformed resumable snapshot JSON.", http.StatusBadRequest, nil)
	}
	if payload.Version != 1 || payload.KID != kid || payload.IslandID == "" || payload.RoutePath == "" {
		return nil, NewError("NEXOS_RESUMABLE_FORMAT_INVALID", "Resumable snapshot metadata mismatch.", http.StatusBadRequest, nil)
	}

	expectedMAC := computeResumableHMAC(secretCopy, kid, payload.RoutePath, payload.IslandID, b64Payload)
	if subtle.ConstantTimeCompare(suppliedMAC, expectedMAC) != 1 {
		return nil, NewError("NEXOS_RESUMABLE_SIGNATURE_INVALID", "Resumable snapshot HMAC verification failed.", http.StatusForbidden, nil)
	}

	cleanExpectedRoute := normalizeCleanPath(expectedRoutePath)
	if subtle.ConstantTimeCompare([]byte(payload.RoutePath), []byte(cleanExpectedRoute)) != 1 {
		return nil, NewError(
			"NEXOS_RESUMABLE_ROUTE_MISMATCH",
			fmt.Sprintf("Snapshot bound to route %q cannot be resumed on %q.", payload.RoutePath, cleanExpectedRoute),
			http.StatusForbidden,
			map[string]any{"snapshotRoute": payload.RoutePath, "expectedRoute": cleanExpectedRoute},
		)
	}

	if payload.ExpiresAtUnix <= 0 || now.Unix() > payload.ExpiresAtUnix {
		return nil, NewError("NEXOS_RESUMABLE_SNAPSHOT_EXPIRED", "Resumable closure snapshot has expired.", http.StatusGone, nil)
	}
	if payload.Scope == nil {
		payload.Scope = map[string]any{}
	}
	return &payload, nil
}

// RenderResumableScriptTag seals `in` and renders an XSS-safe `<script type="application/vnd.nexos.resumable+json">`
// descriptor tag with `data-nexos-resumable`, `data-nexos-module`, `data-nexos-strategy`, and `data-nexos-events` attributes.
func (c *ResumableSnapshotCodec) RenderResumableScriptTag(in ResumableSnapshotInput, nonce string) (string, error) {
	sealed, payload, err := c.MarshalResumableSnapshot(in)
	if err != nil {
		return "", err
	}
	envelope := map[string]any{
		"islandId":   payload.IslandID,
		"moduleUrl":  payload.ModuleURL,
		"exportName": payload.ExportName,
		"routePath":  payload.RoutePath,
		"strategy":   payload.Strategy,
		"events":     payload.Events,
		"mediaQuery": payload.MediaQuery,
		"kid":        payload.KID,
		"exp":        payload.ExpiresAtUnix,
		"sealed":     sealed,
		"scope":      payload.Scope,
	}
	safeJSON, err := SafeJSONScript(envelope, DefaultRenderLimits())
	if err != nil {
		return "", err
	}

	var attrs strings.Builder
	fmt.Fprintf(&attrs, `type="%s"`, MimeNexosResumableSnapshot)
	fmt.Fprintf(&attrs, ` id="nexos-resumable-%s"`, EscapeAttribute(payload.IslandID))
	fmt.Fprintf(&attrs, ` data-nexos-resumable="%s"`, EscapeAttribute(payload.IslandID))
	fmt.Fprintf(&attrs, ` data-nexos-module="%s"`, EscapeAttribute(payload.ModuleURL))
	fmt.Fprintf(&attrs, ` data-nexos-export="%s"`, EscapeAttribute(payload.ExportName))
	fmt.Fprintf(&attrs, ` data-nexos-strategy="%s"`, EscapeAttribute(string(payload.Strategy)))
	if len(payload.Events) > 0 {
		fmt.Fprintf(&attrs, ` data-nexos-events="%s"`, EscapeAttribute(strings.Join(payload.Events, ",")))
	}
	if payload.MediaQuery != "" {
		fmt.Fprintf(&attrs, ` data-nexos-media="%s"`, EscapeAttribute(payload.MediaQuery))
	}
	if strings.TrimSpace(nonce) != "" {
		fmt.Fprintf(&attrs, ` nonce="%s"`, EscapeAttribute(strings.TrimSpace(nonce)))
	}
	return fmt.Sprintf("<script %s>%s</script>", attrs.String(), safeJSON), nil
}

// MarshalResumableSnapshot is a package-level convenience wrapper around `codec.MarshalResumableSnapshot`.
func MarshalResumableSnapshot(codec *ResumableSnapshotCodec, in ResumableSnapshotInput) (string, *ResumableSnapshotPayload, error) {
	return codec.MarshalResumableSnapshot(in)
}

// VerifyAndUnmarshalResumableSnapshot is a package-level convenience wrapper around `codec.VerifyAndUnmarshalResumableSnapshot`.
func VerifyAndUnmarshalResumableSnapshot(codec *ResumableSnapshotCodec, sealed string, expectedRoutePath string) (*ResumableSnapshotPayload, error) {
	return codec.VerifyAndUnmarshalResumableSnapshot(sealed, expectedRoutePath)
}

// RenderResumableScriptTag is a package-level convenience wrapper around `codec.RenderResumableScriptTag`.
func RenderResumableScriptTag(codec *ResumableSnapshotCodec, in ResumableSnapshotInput, nonce string) (string, error) {
	return codec.RenderResumableScriptTag(in, nonce)
}

func computeResumableHMAC(secret []byte, kid, routePath, islandID, b64Payload string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%s|%d:%s|%d:%s|%d:%s|%s",
		resumableHMACDomain,
		len(kid), kid,
		len(routePath), routePath,
		len(islandID), islandID,
		b64Payload,
	)
	return mac.Sum(nil)
}

func decodeResumableB64URL(s string) ([]byte, error) {
	if s == "" || strings.ContainsAny(s, "=+/\r\n\t ") {
		return nil, fmt.Errorf("invalid base64url")
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func (c *ResumableSnapshotCodec) isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, pat := range c.sensitivePatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

func isSensitiveStringValue(v string) bool {
	return strings.Contains(v, "-----BEGIN ") && strings.Contains(v, "PRIVATE KEY-----")
}

func (c *ResumableSnapshotCodec) sanitizeScopeMap(in map[string]any, prefix string, redacted *[]string) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		if c.isSensitiveKey(k) {
			*redacted = append(*redacted, path)
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = c.sanitizeScopeValue(v, path, redacted)
	}
	return out
}

func (c *ResumableSnapshotCodec) sanitizeScopeValue(v any, path string, redacted *[]string) any {
	switch typed := v.(type) {
	case map[string]any:
		return c.sanitizeScopeMap(typed, path, redacted)
	case []any:
		cp := make([]any, len(typed))
		for i, elem := range typed {
			cp[i] = c.sanitizeScopeValue(elem, fmt.Sprintf("%s[%d]", path, i), redacted)
		}
		return cp
	case string:
		if isSensitiveStringValue(typed) {
			*redacted = append(*redacted, path)
			return "[REDACTED]"
		}
		return typed
	default:
		return v
	}
}

func normalizeEventNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		ev := strings.ToLower(strings.TrimSpace(raw))
		if ev == "" {
			continue
		}
		for _, ch := range ev {
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == ':' || ch == '_') {
				ev = ""
				break
			}
		}
		if ev == "" {
			continue
		}
		if _, dup := seen[ev]; !dup {
			seen[ev] = struct{}{}
			out = append(out, ev)
		}
	}
	return out
}

// ============================================================================
// 2. Selective Island Hydration Scheduler (PlanSelectiveHydration)
// ============================================================================

// HydrationIslandInput describes a candidate client island for `PlanSelectiveHydration`.
type HydrationIslandInput struct {
	ID         string            `json:"id"`
	ModuleURL  string            `json:"moduleUrl"`
	Strategy   HydrationStrategy `json:"strategy"`
	JSBytes    int               `json:"jsBytes"`
	Priority   int               `json:"priority,omitempty"`
	Critical   bool              `json:"critical,omitempty"`
	Events     []string          `json:"events,omitempty"`
	MediaQuery string            `json:"mediaQuery,omitempty"`
}

// ScheduledIslandWake represents one deterministic wake entry in a SelectiveHydrationPlan.
type ScheduledIslandWake struct {
	Order             int               `json:"order"`
	ID                string            `json:"id"`
	ModuleURL         string            `json:"moduleUrl"`
	RequestedStrategy HydrationStrategy `json:"requestedStrategy"`
	EffectiveStrategy HydrationStrategy `json:"effectiveStrategy"`
	DemotedByBudget   bool              `json:"demotedByBudget"`
	JSBytes           int               `json:"jsBytes"`
	Priority          int               `json:"priority"`
	Critical          bool              `json:"critical"`
	Trigger           string            `json:"trigger"`
	Events            []string          `json:"events,omitempty"`
	MediaQuery        string            `json:"mediaQuery,omitempty"`
}

// SelectiveHydrationPlan contains the priority-ordered island wake schedule and byte-budget accounting.
type SelectiveHydrationPlan struct {
	Schedule            []ScheduledIslandWake `json:"schedule"`
	BudgetJSBytes       int                   `json:"budgetJsBytes"`
	TotalJSBytes        int                   `json:"totalJsBytes"`
	EagerJSBytes        int                   `json:"eagerJsBytes"`
	DeferredJSBytes     int                   `json:"deferredJsBytes"`
	SavingsRatio        float64               `json:"savingsRatio"`
	DemotedCount        int                   `json:"demotedCount"`
	DeduplicatedModules []string              `json:"deduplicatedModules"`
}

func hydrationStrategyTier(s HydrationStrategy) int {
	switch s {
	case HydrationStrategyEager:
		return 0
	case HydrationStrategyVisible:
		return 1
	case HydrationStrategyMedia:
		return 2
	case HydrationStrategyIdle:
		return 3
	case HydrationStrategyInteraction:
		return 4
	default:
		return 4
	}
}

func hydrationTriggerName(s HydrationStrategy) string {
	switch s {
	case HydrationStrategyEager:
		return "immediate"
	case HydrationStrategyVisible:
		return "intersection-observer"
	case HydrationStrategyMedia:
		return "match-media"
	case HydrationStrategyIdle:
		return "request-idle-callback"
	default:
		return "event-delegation"
	}
}

// PlanSelectiveHydration computes a deterministic priority-ordered island wake schedule,
// enforcing `budgetJSBytes` (when > 0) by demoting non-critical `eager` islands that exceed
// the initial JavaScript budget and reporting exact deferred byte savings.
func PlanSelectiveHydration(islands []HydrationIslandInput, budgetJSBytes int) SelectiveHydrationPlan {
	if len(islands) == 0 {
		return SelectiveHydrationPlan{
			Schedule:            []ScheduledIslandWake{},
			BudgetJSBytes:       budgetJSBytes,
			DeduplicatedModules: []string{},
		}
	}

	type normalizedEntry struct {
		in       HydrationIslandInput
		strategy HydrationStrategy
		events   []string
		jsBytes  int
	}

	entries := make([]normalizedEntry, 0, len(islands))
	for _, raw := range islands {
		strat, err := NormalizeHydrationStrategy(raw.Strategy)
		if err != nil {
			strat = HydrationStrategyInteraction
		}
		jsBytes := raw.JSBytes
		if jsBytes < 0 {
			jsBytes = 0
		}
		evs := normalizeEventNames(raw.Events)
		if strat == HydrationStrategyInteraction && len(evs) == 0 {
			evs = []string{"click"}
		}
		entries = append(entries, normalizedEntry{
			in:       raw,
			strategy: strat,
			events:   evs,
			jsBytes:  jsBytes,
		})
	}

	// Sort deterministically before applying eager budget so higher-priority eager islands keep budget first.
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := hydrationStrategyTier(entries[i].strategy), hydrationStrategyTier(entries[j].strategy)
		if ti != tj {
			return ti < tj
		}
		if entries[i].in.Critical != entries[j].in.Critical {
			return entries[i].in.Critical
		}
		if entries[i].in.Priority != entries[j].in.Priority {
			return entries[i].in.Priority > entries[j].in.Priority
		}
		if entries[i].jsBytes != entries[j].jsBytes {
			return entries[i].jsBytes < entries[j].jsBytes
		}
		return entries[i].in.ID < entries[j].in.ID
	})

	totalModuleBytes := make(map[string]int, len(entries))
	eagerLoadedModules := make(map[string]bool, len(entries))
	totalJSBytes := 0
	eagerJSBytes := 0
	demotedCount := 0

	wakes := make([]ScheduledIslandWake, 0, len(entries))
	for _, e := range entries {
		modKey := strings.TrimSpace(e.in.ModuleURL)
		if modKey == "" {
			modKey = "inline:" + e.in.ID
		}
		if _, seenMod := totalModuleBytes[modKey]; !seenMod {
			totalModuleBytes[modKey] = e.jsBytes
			totalJSBytes += e.jsBytes
		}

		effective := e.strategy
		demoted := false
		if effective == HydrationStrategyEager {
			incrementalCost := e.jsBytes
			if eagerLoadedModules[modKey] {
				incrementalCost = 0
			}
			if budgetJSBytes > 0 && !e.in.Critical && eagerJSBytes+incrementalCost > budgetJSBytes {
				demoted = true
				demotedCount++
				if len(e.events) > 0 {
					effective = HydrationStrategyInteraction
				} else {
					effective = HydrationStrategyVisible
				}
			} else {
				eagerJSBytes += incrementalCost
				eagerLoadedModules[modKey] = true
			}
		}

		evs := e.events
		if effective == HydrationStrategyInteraction && len(evs) == 0 {
			evs = []string{"click"}
		}

		wakes = append(wakes, ScheduledIslandWake{
			ID:                strings.TrimSpace(e.in.ID),
			ModuleURL:         strings.TrimSpace(e.in.ModuleURL),
			RequestedStrategy: e.strategy,
			EffectiveStrategy: effective,
			DemotedByBudget:   demoted,
			JSBytes:           e.jsBytes,
			Priority:          e.in.Priority,
			Critical:          e.in.Critical,
			Trigger:           hydrationTriggerName(effective),
			Events:            evs,
			MediaQuery:        strings.TrimSpace(e.in.MediaQuery),
		})
	}

	// Final deterministic sort by effective wake strategy so demoted islands move behind active eager islands.
	sort.SliceStable(wakes, func(i, j int) bool {
		ti, tj := hydrationStrategyTier(wakes[i].EffectiveStrategy), hydrationStrategyTier(wakes[j].EffectiveStrategy)
		if ti != tj {
			return ti < tj
		}
		if wakes[i].Critical != wakes[j].Critical {
			return wakes[i].Critical
		}
		if wakes[i].Priority != wakes[j].Priority {
			return wakes[i].Priority > wakes[j].Priority
		}
		if wakes[i].JSBytes != wakes[j].JSBytes {
			return wakes[i].JSBytes < wakes[j].JSBytes
		}
		return wakes[i].ID < wakes[j].ID
	})

	for idx := range wakes {
		wakes[idx].Order = idx
	}

	dedupMods := make([]string, 0, len(totalModuleBytes))
	for mod := range totalModuleBytes {
		if !strings.HasPrefix(mod, "inline:") {
			dedupMods = append(dedupMods, mod)
		}
	}
	sort.Strings(dedupMods)

	deferredBytes := totalJSBytes - eagerJSBytes
	if deferredBytes < 0 {
		deferredBytes = 0
	}
	var ratio float64
	if totalJSBytes > 0 {
		ratio = float64(deferredBytes) / float64(totalJSBytes)
	}

	return SelectiveHydrationPlan{
		Schedule:            wakes,
		BudgetJSBytes:       budgetJSBytes,
		TotalJSBytes:        totalJSBytes,
		EagerJSBytes:        eagerJSBytes,
		DeferredJSBytes:     deferredBytes,
		SavingsRatio:        ratio,
		DemotedCount:        demotedCount,
		DeduplicatedModules: dedupMods,
	}
}

// ============================================================================
// 3. W3C View-Transition Patch Manifests (BuildViewTransitionManifest)
// ============================================================================

var reservedViewTransitionIdents = map[string]struct{}{
	"none":         {},
	"auto":         {},
	"initial":      {},
	"inherit":      {},
	"unset":        {},
	"revert":       {},
	"revert-layer": {},
	"match-element": {},
}

// SharedTransitionElement describes a named element participating in a W3C View Transition.
type SharedTransitionElement struct {
	Name         string   `json:"name"`
	FromSelector string   `json:"fromSelector"`
	ToSelector   string   `json:"toSelector"`
	DurationMs   int      `json:"durationMs,omitempty"`
	Easing       string   `json:"easing,omitempty"`
	Classes      []string `json:"classes,omitempty"`
}

// SanitizedSharedTransition holds the validated CSS `<custom-ident>` descriptor for a shared transition element.
type SanitizedSharedTransition struct {
	RawName       string   `json:"rawName"`
	TransitionName string  `json:"transitionName"`
	FromSelector  string   `json:"fromSelector"`
	ToSelector    string   `json:"toSelector"`
	DurationMs    int      `json:"durationMs"`
	Easing        string   `json:"easing"`
	Classes       []string `json:"classes,omitempty"`
}

// DOMPatchOp describes an atomic DOM update applied inside `document.startViewTransition`.
type DOMPatchOp struct {
	Op             string `json:"op"` // "replace" | "update-text" | "set-attr" | "remove-attr" | "append" | "remove"
	TargetSelector string `json:"targetSelector"`
	HTML           string `json:"html,omitempty"`
	Text           string `json:"text,omitempty"`
	AttrName       string `json:"attrName,omitempty"`
	AttrValue      string `json:"attrValue,omitempty"`
}

// ReducedMotionPolicy carries deterministic accessibility fallback flags for `prefers-reduced-motion`.
type ReducedMotionPolicy struct {
	RespectSystemPreference   bool   `json:"respectSystemPreference"`
	MediaQuery                string `json:"mediaQuery"`
	BypassStartViewTransition bool   `json:"bypassStartViewTransition"`
	ApplyPatchesAtomically    bool   `json:"applyPatchesAtomically"`
	FallbackDurationMs        int    `json:"fallbackDurationMs"`
}

// ViewTransitionManifest is the JSON/CSS W3C `document.startViewTransition` descriptor between two routes.
type ViewTransitionManifest struct {
	Kind                  string                      `json:"kind"`
	Version               string                      `json:"version"`
	FromRoute             string                      `json:"fromRoute"`
	ToRoute               string                      `json:"toRoute"`
	Direction             string                      `json:"direction"`
	SharedElements        []SanitizedSharedTransition `json:"sharedElements"`
	PatchOps              []DOMPatchOp                `json:"patchOps"`
	CSSRules              string                      `json:"cssRules"`
	ReducedMotionFallback ReducedMotionPolicy         `json:"reducedMotionFallback"`
}

// SanitizeViewTransitionName sanitizes an arbitrary string into a safe CSS `<custom-ident>`
// suitable for `view-transition-name`, stripping CSS injection characters and rewriting reserved keywords.
func SanitizeViewTransitionName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	var b strings.Builder
	prevDash := false
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			prevDash = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			prevDash = false
		case r == '-' || r == ':' || r == '/' || r == '.' || r == ' ':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 64 {
			break
		}
	}
	ident := strings.Trim(b.String(), "-")
	if ident == "" {
		return "nx-vt-el"
	}
	// CSS custom-ident cannot start with a digit or `--` (custom property prefix) or `-<digit>`.
	if (ident[0] >= '0' && ident[0] <= '9') || strings.HasPrefix(ident, "--") {
		ident = "nx-" + strings.TrimLeft(ident, "-")
	}
	if _, reserved := reservedViewTransitionIdents[ident]; reserved {
		ident = "nx-vt-" + ident
	}
	return ident
}

func sanitizeCSSEasing(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "cubic-bezier(0.2, 0, 0, 1)"
	}
	switch s {
	case "linear", "ease", "ease-in", "ease-out", "ease-in-out":
		return s
	}
	// Allow only safe `cubic-bezier(...)` characters (digits, spaces, commas, dots, minus).
	if strings.HasPrefix(s, "cubic-bezier(") && strings.HasSuffix(s, ")") && len(s) <= 48 {
		inner := s[len("cubic-bezier(") : len(s)-1]
		safe := true
		for _, ch := range inner {
			if !((ch >= '0' && ch <= '9') || ch == '.' || ch == ',' || ch == ' ' || ch == '-') {
				safe = false
				break
			}
		}
		if safe {
			return s
		}
	}
	return "cubic-bezier(0.2, 0, 0, 1)"
}

func sanitizeCSSSelectorToken(sel string) (string, error) {
	trimmed := strings.TrimSpace(sel)
	if trimmed == "" || len(trimmed) > 256 || strings.ContainsAny(trimmed, "{};\\<>@\r\n") {
		return "", NewError(
			"NEXOS_VIEW_TRANSITION_SELECTOR_INVALID",
			fmt.Sprintf("Invalid or unsafe CSS selector %q.", sel),
			http.StatusBadRequest,
			nil,
		)
	}
	return trimmed, nil
}

func validateDOMPatchOp(op DOMPatchOp) (DOMPatchOp, error) {
	sel, err := sanitizeCSSSelectorToken(op.TargetSelector)
	if err != nil {
		return DOMPatchOp{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(op.Op))
	switch kind {
	case "replace", "update-text", "set-attr", "remove-attr", "append", "remove":
	default:
		return DOMPatchOp{}, NewError(
			"NEXOS_VIEW_TRANSITION_PATCH_INVALID",
			fmt.Sprintf("Unsupported DOMPatchOp %q.", op.Op),
			http.StatusBadRequest,
			nil,
		)
	}

	clean := DOMPatchOp{
		Op:             kind,
		TargetSelector: sel,
		HTML:           op.HTML,
		Text:           op.Text,
		AttrName:       strings.TrimSpace(op.AttrName),
		AttrValue:      op.AttrValue,
	}

	if kind == "set-attr" || kind == "remove-attr" {
		attrLower := strings.ToLower(clean.AttrName)
		if attrLower == "" || strings.ContainsAny(attrLower, " \t\r\n=\"'>/") {
			return DOMPatchOp{}, NewError("NEXOS_VIEW_TRANSITION_PATCH_INVALID", "Attribute name is empty or malformed.", http.StatusBadRequest, nil)
		}
		if strings.HasPrefix(attrLower, "on") {
			return DOMPatchOp{}, NewError("NEXOS_VIEW_TRANSITION_UNSAFE_ATTR", fmt.Sprintf("Inline event handler attribute %q is forbidden.", clean.AttrName), http.StatusBadRequest, nil)
		}
		if kind == "set-attr" && (attrLower == "href" || attrLower == "src" || attrLower == "action" || attrLower == "formaction" || attrLower == "xlink:href") {
			valNorm := strings.ToLower(strings.TrimSpace(clean.AttrValue))
			if strings.HasPrefix(valNorm, "javascript:") || strings.HasPrefix(valNorm, "vbscript:") || strings.HasPrefix(valNorm, "data:text/html") {
				return DOMPatchOp{}, NewError("NEXOS_VIEW_TRANSITION_UNSAFE_URL", "Dangerous URL scheme in DOMPatchOp attribute value.", http.StatusBadRequest, nil)
			}
		}
	}
	return clean, nil
}

func inferTransitionDirection(cleanFrom, cleanTo string) string {
	if cleanFrom == cleanTo {
		return "same"
	}
	if cleanFrom == "/" && cleanTo != "/" {
		return "forward"
	}
	if cleanTo == "/" && cleanFrom != "/" {
		return "back"
	}
	fromDepth := strings.Count(strings.Trim(cleanFrom, "/"), "/") + 1
	toDepth := strings.Count(strings.Trim(cleanTo, "/"), "/") + 1
	switch {
	case strings.HasPrefix(cleanTo, cleanFrom+"/") || toDepth > fromDepth:
		return "forward"
	case strings.HasPrefix(cleanFrom, cleanTo+"/") || toDepth < fromDepth:
		return "back"
	default:
		return "lateral"
	}
}

// BuildViewTransitionManifest generates a sanitized W3C `document.startViewTransition` CSS/JSON
// manifest with `view-transition-name` custom-ident sanitization, collision deduplication,
// validated DOM patch operations, and `prefers-reduced-motion` accessibility fallback flags.
func BuildViewTransitionManifest(
	fromRoute, toRoute string,
	sharedElements []SharedTransitionElement,
	patchOps []DOMPatchOp,
) (*ViewTransitionManifest, error) {
	cleanFrom := normalizeCleanPath(fromRoute)
	cleanTo := normalizeCleanPath(toRoute)

	usedNames := make(map[string]int, len(sharedElements))
	sanitizedShared := make([]SanitizedSharedTransition, 0, len(sharedElements))
	var css strings.Builder

	for _, el := range sharedElements {
		fromSel, err := sanitizeCSSSelectorToken(el.FromSelector)
		if err != nil {
			return nil, err
		}
		toSel, err := sanitizeCSSSelectorToken(el.ToSelector)
		if err != nil {
			return nil, err
		}

		baseName := SanitizeViewTransitionName(el.Name)
		vtName := baseName
		if count := usedNames[baseName]; count > 0 {
			vtName = fmt.Sprintf("%s-%d", baseName, count+1)
		}
		usedNames[baseName]++

		dur := el.DurationMs
		if dur <= 0 {
			dur = 220
		} else if dur > 5000 {
			dur = 5000
		}
		easing := sanitizeCSSEasing(el.Easing)

		var cleanClasses []string
		for _, cls := range el.Classes {
			cIdent := SanitizeViewTransitionName(cls)
			if cIdent != "" && !slices.Contains(cleanClasses, cIdent) {
				cleanClasses = append(cleanClasses, cIdent)
			}
		}

		sanitizedShared = append(sanitizedShared, SanitizedSharedTransition{
			RawName:        el.Name,
			TransitionName: vtName,
			FromSelector:   fromSel,
			ToSelector:     toSel,
			DurationMs:     dur,
			Easing:         easing,
			Classes:        cleanClasses,
		})

		fmt.Fprintf(&css, "::view-transition-group(%s) { animation-duration: %dms; animation-timing-function: %s; }\n",
			vtName, dur, easing)
	}

	css.WriteString("@media (prefers-reduced-motion: reduce) {\n")
	css.WriteString("  ::view-transition-group(*), ::view-transition-old(*), ::view-transition-new(*) { animation: none !important; }\n")
	css.WriteString("}")

	validatedOps := make([]DOMPatchOp, 0, len(patchOps))
	for _, rawOp := range patchOps {
		cleanOp, err := validateDOMPatchOp(rawOp)
		if err != nil {
			return nil, err
		}
		validatedOps = append(validatedOps, cleanOp)
	}

	return &ViewTransitionManifest{
		Kind:           "nexos.view-transition-manifest",
		Version:        Version,
		FromRoute:      cleanFrom,
		ToRoute:        cleanTo,
		Direction:      inferTransitionDirection(cleanFrom, cleanTo),
		SharedElements: sanitizedShared,
		PatchOps:       validatedOps,
		CSSRules:       css.String(),
		ReducedMotionFallback: ReducedMotionPolicy{
			RespectSystemPreference:   true,
			MediaQuery:                "(prefers-reduced-motion: reduce)",
			BypassStartViewTransition: true,
			ApplyPatchesAtomically:    true,
			FallbackDurationMs:        0,
		},
	}, nil
}
