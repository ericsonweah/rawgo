package pwa

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Canonical HTTP headers for RawGo PWA offline outbox & synchronization.
const (
	HeaderOutboxID        = "X-RawGo-Outbox-ID"
	HeaderIdempotencyKey  = "X-RawGo-Idempotency-Key"
	HeaderBaseVersion     = "X-RawGo-Base-Version"
	HeaderOutboxOperation = "X-RawGo-Outbox-Operation"
	HeaderOutboxTimestamp = "X-RawGo-Outbox-Timestamp"
	HeaderOutboxReplayed  = "X-RawGo-Outbox-Replayed"
	HeaderOutboxForce     = "X-RawGo-Outbox-Force"
	HeaderPWAVersion      = "X-RawGo-PWA-Version"
	HeaderPWAEpoch        = "X-RawGo-PWA-Epoch"
	HeaderPWAOffline      = "X-RawGo-PWA-Offline"
)

// OutboxStatus represents the visible lifecycle state of an offline operation.
type OutboxStatus string

const (
	OutboxPending    OutboxStatus = "pending"
	OutboxSending    OutboxStatus = "sending"
	OutboxConfirmed  OutboxStatus = "confirmed"
	OutboxFailed     OutboxStatus = "failed"
	OutboxExpired    OutboxStatus = "expired"
	OutboxCanceled   OutboxStatus = "canceled"
	OutboxConflicted OutboxStatus = "conflicted"
	OutboxUncertain  OutboxStatus = "uncertain"
)

// ConflictPolicy defines how version conflicts (409/412) are handled.
type ConflictPolicy string

const (
	ConflictManual     ConflictPolicy = "manual"
	ConflictClientWins ConflictPolicy = "client-wins"
	ConflictServerWins ConflictPolicy = "server-wins"
)

// DefaultForbiddenCredentialFields lists sensitive field names that must never be persisted
// in the browser's IndexedDB outbox or accepted via offline replay.
func DefaultForbiddenCredentialFields() []string {
	return []string{
		"password",
		"current_password",
		"new_password",
		"password_confirmation",
		"passcode",
		"totp",
		"otp",
		"recovery_code",
		"cvv",
		"cvc",
		"card_number",
		"pan",
		"secret",
		"client_secret",
		"private_key",
		"api_key",
		"access_token",
		"refresh_token",
	}
}

// DefaultForbiddenOutboxPaths lists path segments that must never be admitted to an offline outbox.
func DefaultForbiddenOutboxPaths() []string {
	return []string{
		"/login",
		"/logout",
		"/signin",
		"/signout",
		"/auth/",
		"/password",
		"/mfa",
		"/totp",
		"/payment",
		"/checkout",
		"/charge",
		"/transfer",
		"/billing",
		"/admin/security",
	}
}

// OutboxOperationSpec declares an application-approved offline operation type.
// Only operations matching an approved spec (or explicitly marked by the application)
// are admitted into the browser outbox.
type OutboxOperationSpec struct {
	Name                string         `json:"name"`
	Method              string         `json:"method"`
	PathPrefix          string         `json:"path_prefix"`
	AllowedContentTypes []string       `json:"allowed_content_types,omitempty"`
	MaxPayloadBytes     int            `json:"max_payload_bytes,omitempty"`
	TTLSeconds          int            `json:"ttl_seconds,omitempty"`
	MaxAttempts         int            `json:"max_attempts,omitempty"`
	BaseBackoffMS       int            `json:"base_backoff_ms,omitempty"`
	RequireAuth         bool           `json:"require_auth"`
	ConflictPolicy      ConflictPolicy `json:"conflict_policy,omitempty"`
	ForbiddenFields     []string       `json:"forbidden_fields,omitempty"`
}

// OutboxConfig configures browser and server boundaries for the offline outbox.
type OutboxConfig struct {
	Enabled              bool                  `json:"enabled"`
	MaxPendingOperations int                   `json:"max_pending_operations"`
	MaxPayloadBytes      int                   `json:"max_payload_bytes"`
	DefaultTTLSeconds    int                   `json:"default_ttl_seconds"`
	DefaultMaxAttempts   int                   `json:"default_max_attempts"`
	BaseBackoffMS        int                   `json:"base_backoff_ms"`
	MaxBackoffMS         int                   `json:"max_backoff_ms"`
	MaxConcurrentSync    int                   `json:"max_concurrent_sync"`
	ClearOnLogout        bool                  `json:"clear_on_logout"`
	StoragePath          string                `json:"-"` // Optional server-side receipt store file path
	MaxReceiptsRetained  int                   `json:"-"` // Server-side bounded receipt history (default 1024)
	ReceiptRetentionTTL  time.Duration         `json:"-"` // Server-side receipt TTL (default 24h)
	Operations           []OutboxOperationSpec `json:"operations,omitempty"`
}

// ConflictDetail carries structured conflict information returned on HTTP 409 Conflict
// so the client outbox can preserve local work and present a conflict resolution flow.
type ConflictDetail struct {
	OperationID       string         `json:"operation_id,omitempty"`
	EntityID          string         `json:"entity_id,omitempty"`
	ClientBaseVersion string         `json:"client_base_version"`
	ServerVersion     string         `json:"server_version"`
	ConflictFields    []string       `json:"conflict_fields,omitempty"`
	ServerRecord      map[string]any `json:"server_record,omitempty"`
	Message           string         `json:"message"`
}

// OutboxServerReceipt records a committed server-side operation outcome for idempotency
// deduplication and uncertain-outcome reconciliation.
type OutboxServerReceipt struct {
	OperationID   string          `json:"operation_id"`
	PrincipalID   string          `json:"principal_id"`
	OperationName string          `json:"operation_name,omitempty"`
	Method        string          `json:"method"`
	Path          string          `json:"path"`
	PayloadHash   string          `json:"payload_hash"`
	Status        OutboxStatus    `json:"status"` // "confirmed" or "conflicted"
	StatusCode    int             `json:"status_code"`
	ContentType   string          `json:"content_type"`
	ResponseBody  json.RawMessage `json:"response_body,omitempty"`
	EntityVersion string          `json:"entity_version,omitempty"`
	CommittedAt   time.Time       `json:"committed_at"`
}

// ValidateAndNormalizeOutboxConfig applies safe defaults and validates all OutboxOperationSpecs.
func ValidateAndNormalizeOutboxConfig(cfg OutboxConfig) (OutboxConfig, error) {
	if cfg.MaxPendingOperations <= 0 {
		cfg.MaxPendingOperations = 50
	}
	if cfg.MaxPayloadBytes <= 0 {
		cfg.MaxPayloadBytes = 64 * 1024 // 64 KiB
	}
	if cfg.DefaultTTLSeconds <= 0 {
		cfg.DefaultTTLSeconds = 86400 // 24 hours
	}
	if cfg.DefaultMaxAttempts <= 0 {
		cfg.DefaultMaxAttempts = 5
	}
	if cfg.BaseBackoffMS <= 0 {
		cfg.BaseBackoffMS = 400
	}
	if cfg.MaxBackoffMS <= 0 {
		cfg.MaxBackoffMS = 15000
	}
	if cfg.MaxConcurrentSync <= 0 {
		cfg.MaxConcurrentSync = 1 // FIFO sequential ordering by default
	}
	if cfg.MaxReceiptsRetained <= 0 {
		cfg.MaxReceiptsRetained = 1024
	}
	if cfg.ReceiptRetentionTTL <= 0 {
		cfg.ReceiptRetentionTTL = 24 * time.Hour
	}

	seen := make(map[string]bool, len(cfg.Operations))
	normOps := make([]OutboxOperationSpec, 0, len(cfg.Operations))
	for i, op := range cfg.Operations {
		op.Name = strings.TrimSpace(op.Name)
		if op.Name == "" || containsControlChars(op.Name) {
			return cfg, fmt.Errorf("%w: operation[%d] has invalid name %q", ErrOutboxRejected, i, op.Name)
		}
		if seen[op.Name] {
			return cfg, fmt.Errorf("%w: duplicate outbox operation name %q", ErrOutboxRejected, op.Name)
		}
		seen[op.Name] = true

		op.Method = strings.ToUpper(strings.TrimSpace(op.Method))
		if op.Method == "" {
			op.Method = http.MethodPost
		}
		switch op.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return cfg, fmt.Errorf("%w: operation %q method %q must be POST, PUT, PATCH, or DELETE", ErrOutboxRejected, op.Name, op.Method)
		}

		cleanPath, err := validateSameOriginPath(op.PathPrefix)
		if err != nil {
			return cfg, fmt.Errorf("%w: operation %q invalid path_prefix %q: %v", ErrOutboxRejected, op.Name, op.PathPrefix, err)
		}
		for _, forbidden := range DefaultForbiddenOutboxPaths() {
			if strings.HasPrefix(strings.ToLower(cleanPath), forbidden) {
				return cfg, fmt.Errorf("%w: operation %q path %q is in forbidden security/financial path %q", ErrOutboxRejected, op.Name, cleanPath, forbidden)
			}
		}
		op.PathPrefix = cleanPath

		if len(op.AllowedContentTypes) == 0 {
			op.AllowedContentTypes = []string{"application/json", "application/x-www-form-urlencoded"}
		}
		if op.MaxPayloadBytes <= 0 || op.MaxPayloadBytes > cfg.MaxPayloadBytes {
			op.MaxPayloadBytes = cfg.MaxPayloadBytes
		}
		if op.TTLSeconds <= 0 {
			op.TTLSeconds = cfg.DefaultTTLSeconds
		}
		if op.MaxAttempts <= 0 {
			op.MaxAttempts = cfg.DefaultMaxAttempts
		}
		if op.BaseBackoffMS <= 0 {
			op.BaseBackoffMS = cfg.BaseBackoffMS
		}
		if op.ConflictPolicy == "" {
			op.ConflictPolicy = ConflictManual
		}
		switch op.ConflictPolicy {
		case ConflictManual, ConflictClientWins, ConflictServerWins:
		default:
			return cfg, fmt.Errorf("%w: operation %q invalid conflict_policy %q", ErrOutboxRejected, op.Name, op.ConflictPolicy)
		}
		if len(op.ForbiddenFields) == 0 {
			op.ForbiddenFields = DefaultForbiddenCredentialFields()
		}
		normOps = append(normOps, op)
	}
	cfg.Operations = normOps
	return cfg, nil
}

// OutboxCoordinator manages server-side idempotency deduplication, in-flight fencing,
// optimistic concurrency conflict helpers, and uncertain-outcome status reconciliation.
type OutboxCoordinator struct {
	mu             sync.RWMutex
	cfg            OutboxConfig
	specsByName    map[string]OutboxOperationSpec
	receipts       map[string]OutboxServerReceipt // key: principalScopeKey(principalID, opID)
	order          []string
	inflight       map[string]time.Time
	principalFn    func(r *http.Request) string
	onEvent        func(event DiagnosticEvent)
	dedupHits      int64
	confirmedTotal int64
	conflictsTotal int64
}

// Stats returns operational counters for deduplicated replays, confirmed operations, and conflicts.
func (c *OutboxCoordinator) Stats() (dedupHits, confirmed, conflicts int64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.dedupHits, c.confirmedTotal, c.conflictsTotal
}

// NewOutboxCoordinator constructs a server-side OutboxCoordinator.
func NewOutboxCoordinator(cfg OutboxConfig, principalFn func(r *http.Request) string, onEvent func(DiagnosticEvent)) (*OutboxCoordinator, error) {
	normCfg, err := ValidateAndNormalizeOutboxConfig(cfg)
	if err != nil {
		return nil, err
	}
	specs := make(map[string]OutboxOperationSpec, len(normCfg.Operations))
	for _, op := range normCfg.Operations {
		specs[op.Name] = op
	}
	c := &OutboxCoordinator{
		cfg:         normCfg,
		specsByName: specs,
		receipts:    make(map[string]OutboxServerReceipt),
		inflight:    make(map[string]time.Time),
		principalFn: principalFn,
		onEvent:     onEvent,
	}
	if normCfg.StoragePath != "" {
		if err := os.MkdirAll(filepath.Dir(normCfg.StoragePath), 0o700); err != nil {
			return nil, fmt.Errorf("pwa: create outbox storage dir: %w", err)
		}
		if err := c.loadFromDiskLocked(); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func principalScopeKey(principalID, opID string) string {
	p := strings.TrimSpace(principalID)
	if p == "" {
		p = "anon"
	}
	return p + "|" + strings.TrimSpace(opID)
}

func (c *OutboxCoordinator) extractPrincipal(r *http.Request) string {
	if c.principalFn != nil && r != nil {
		if p := strings.TrimSpace(c.principalFn(r)); p != "" {
			return p
		}
	}
	return "anon"
}

func (c *OutboxCoordinator) loadFromDiskLocked() error {
	raw, err := os.ReadFile(c.cfg.StoragePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var list []OutboxServerReceipt
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	cutoff := time.Now().UTC().Add(-c.cfg.ReceiptRetentionTTL)
	for _, rec := range list {
		if rec.CommittedAt.Before(cutoff) {
			continue
		}
		key := principalScopeKey(rec.PrincipalID, rec.OperationID)
		c.receipts[key] = rec
		c.order = append(c.order, key)
	}
	return nil
}

func (c *OutboxCoordinator) persistLocked() error {
	if c.cfg.StoragePath == "" {
		return nil
	}
	list := make([]OutboxServerReceipt, 0, len(c.order))
	for _, key := range c.order {
		if r, ok := c.receipts[key]; ok {
			list = append(list, r)
		}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := c.cfg.StoragePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.cfg.StoragePath)
}

func (c *OutboxCoordinator) pruneLocked(now time.Time) {
	cutoff := now.Add(-c.cfg.ReceiptRetentionTTL)
	for len(c.order) > 0 {
		oldestKey := c.order[0]
		rec, ok := c.receipts[oldestKey]
		if !ok {
			c.order = c.order[1:]
			continue
		}
		if len(c.receipts) > c.cfg.MaxReceiptsRetained || rec.CommittedAt.Before(cutoff) {
			delete(c.receipts, oldestKey)
			c.order = c.order[1:]
			continue
		}
		break
	}
}

// ComputePayloadHash returns the hex SHA-256 digest of (method, path, body) for idempotency verification.
func ComputePayloadHash(method, path string, body []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.ToUpper(strings.TrimSpace(method)) + " " + strings.TrimSpace(path) + "\n"))
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// ValidatePayloadSafety checks that a request payload does not exceed size limits or contain
// forbidden credential fields (passwords, OTP codes, payment card numbers, secrets).
func ValidatePayloadSafety(contentType string, body []byte, maxBytes int, forbiddenFields []string) error {
	if maxBytes > 0 && len(body) > maxBytes {
		return fmt.Errorf("%w: payload size %d exceeds maximum %d bytes", ErrOutboxRejected, len(body), maxBytes)
	}
	if len(body) == 0 {
		return nil
	}
	if len(forbiddenFields) == 0 {
		forbiddenFields = DefaultForbiddenCredentialFields()
	}
	forbiddenSet := make(map[string]bool, len(forbiddenFields))
	for _, f := range forbiddenFields {
		forbiddenSet[strings.ToLower(strings.TrimSpace(f))] = true
	}

	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch ct {
	case "application/json", "":
		if len(bytes.TrimSpace(body)) > 0 && bytes.TrimSpace(body)[0] == '{' {
			var obj map[string]any
			if err := json.Unmarshal(body, &obj); err != nil {
				return fmt.Errorf("%w: malformed JSON payload", ErrOutboxRejected)
			}
			if found := findForbiddenKeyInMap(obj, forbiddenSet); found != "" {
				return fmt.Errorf("%w: payload contains forbidden sensitive/credential field %q", ErrOutboxRejected, found)
			}
		}
	case "application/x-www-form-urlencoded":
		vals, err := url.ParseQuery(string(body))
		if err != nil {
			return fmt.Errorf("%w: malformed form payload", ErrOutboxRejected)
		}
		for k := range vals {
			if forbiddenSet[strings.ToLower(strings.TrimSpace(k))] {
				return fmt.Errorf("%w: form payload contains forbidden sensitive/credential field %q", ErrOutboxRejected, k)
			}
		}
	default:
		return fmt.Errorf("%w: unsupported offline outbox content-type %q", ErrOutboxRejected, ct)
	}
	return nil
}

func findForbiddenKeyInMap(m map[string]any, forbidden map[string]bool) string {
	for k, v := range m {
		if forbidden[strings.ToLower(strings.TrimSpace(k))] {
			return k
		}
		if sub, ok := v.(map[string]any); ok {
			if found := findForbiddenKeyInMap(sub, forbidden); found != "" {
				return found
			}
		}
	}
	return ""
}

func firstPWAHeader(h http.Header, canonicalKey string) string {
	if vals := h[canonicalKey]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// ExtractOperationID returns the stable operation identifier from X-RawGo-Outbox-ID or X-RawGo-Idempotency-Key.
func ExtractOperationID(r *http.Request) string {
	if r == nil {
		return ""
	}
	id := strings.TrimSpace(firstPWAHeader(r.Header, "X-Rawgo-Outbox-Id"))
	if id == "" {
		id = strings.TrimSpace(firstPWAHeader(r.Header, "X-Rawgo-Idempotency-Key"))
	}
	if len(id) > 128 || containsControlChars(id) {
		return ""
	}
	return id
}

// LookupReceipt retrieves a committed receipt for (principalID, opID).
func (c *OutboxCoordinator) LookupReceipt(principalID, opID string) (OutboxServerReceipt, bool) {
	key := principalScopeKey(principalID, opID)
	c.mu.RLock()
	defer c.mu.RUnlock()
	rec, ok := c.receipts[key]
	if !ok {
		return OutboxServerReceipt{}, false
	}
	if time.Since(rec.CommittedAt) > c.cfg.ReceiptRetentionTTL {
		return OutboxServerReceipt{}, false
	}
	return rec, true
}

// RecordReceipt manually records a committed OutboxServerReceipt.
func (c *OutboxCoordinator) RecordReceipt(rec OutboxServerReceipt) {
	if strings.TrimSpace(rec.OperationID) == "" {
		return
	}
	if rec.CommittedAt.IsZero() {
		rec.CommittedAt = time.Now().UTC()
	}
	if rec.Status == "" {
		rec.Status = OutboxConfirmed
	}
	if rec.StatusCode == 0 {
		rec.StatusCode = http.StatusOK
	}
	key := principalScopeKey(rec.PrincipalID, rec.OperationID)

	c.mu.Lock()
	if _, exists := c.receipts[key]; !exists {
		c.order = append(c.order, key)
	}
	c.receipts[key] = rec
	c.pruneLocked(rec.CommittedAt)
	_ = c.persistLocked()
	c.mu.Unlock()
}

// WriteConflict writes a canonical HTTP 409 Conflict JSON response carrying ConflictDetail
// so the browser outbox transitions the operation to "conflicted" and invokes its conflict hooks.
func WriteConflict(w http.ResponseWriter, detail ConflictDetail) {
	if detail.Message == "" {
		detail.Message = "server state changed since this offline operation was queued"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":   string(OutboxConflicted),
		"conflict": detail,
	})
}

// Middleware wraps an http.Handler to provide automatic server-side outbox safety for requests
// carrying X-RawGo-Outbox-ID or X-RawGo-Idempotency-Key:
//  1. Validates payload size and blocks forbidden credential fields.
//  2. Enforces OutboxOperationSpec admission rules when X-RawGo-Outbox-Operation is specified.
//  3. Checks whether (PrincipalID, OperationID) has already been committed:
//     - If committed with the exact same payload hash, replays the original 2xx response with X-RawGo-Outbox-Replayed: 1.
//     - If committed with a different payload hash, rejects with HTTP 422 Unprocessable Entity.
//  4. Fences concurrent duplicate in-flight deliveries of the same OperationID.
//  5. Captures successful 2xx responses as durable receipts for future deduplication and uncertain-outcome reconciliation.
func (c *OutboxCoordinator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		opID := ExtractOperationID(r)
		if opID == "" {
			next.ServeHTTP(w, r)
			return
		}

		principalID := c.extractPrincipal(r)
		opName := strings.TrimSpace(r.Header.Get(HeaderOutboxOperation))

		// Validate against registered OutboxOperationSpec if present
		maxBytes := c.cfg.MaxPayloadBytes
		forbiddenFields := DefaultForbiddenCredentialFields()
		c.mu.RLock()
		spec, hasSpec := c.specsByName[opName]
		hasAnySpecs := len(c.specsByName) > 0
		c.mu.RUnlock()

		if hasAnySpecs && opName != "" && !hasSpec {
			writeJSONError(w, http.StatusForbidden, "outbox_operation_not_allowed", "unregistered offline outbox operation: "+opName)
			return
		}
		if hasSpec {
			if spec.RequireAuth && (principalID == "" || principalID == "anon") {
				writeJSONError(w, http.StatusUnauthorized, "reauthentication_required", "authentication is required to replay operation "+opName)
				return
			}
			if spec.Method != "" && !strings.EqualFold(r.Method, spec.Method) {
				writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method does not match operation spec")
				return
			}
			if spec.PathPrefix != "" && !strings.HasPrefix(r.URL.Path, spec.PathPrefix) {
				writeJSONError(w, http.StatusForbidden, "path_not_allowed", "request path is outside operation path_prefix")
				return
			}
			if spec.MaxPayloadBytes > 0 {
				maxBytes = spec.MaxPayloadBytes
			}
			if len(spec.ForbiddenFields) > 0 {
				forbiddenFields = spec.ForbiddenFields
			}
		}

		// Read and validate bounded request body
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBytes)+1))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "read_body_failed", "failed to read request body")
			return
		}
		_ = r.Body.Close()
		if err := ValidatePayloadSafety(r.Header.Get("Content-Type"), bodyBytes, maxBytes, forbiddenFields); err != nil {
			if c.onEvent != nil {
				c.onEvent(DiagnosticEvent{
					Category: "outbox",
					Type:     "outbox_payload_rejected",
					Message:  err.Error(),
				})
			}
			writeJSONError(w, http.StatusBadRequest, "unsafe_outbox_payload", err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		payloadHash := ComputePayloadHash(r.Method, r.URL.Path, bodyBytes)
		scopeKey := principalScopeKey(principalID, opID)

		c.mu.Lock()
		if existing, ok := c.receipts[scopeKey]; ok && time.Since(existing.CommittedAt) <= c.cfg.ReceiptRetentionTTL {
			if existing.PayloadHash != payloadHash {
				c.mu.Unlock()
				if c.onEvent != nil {
					c.onEvent(DiagnosticEvent{
						Category: "outbox",
						Type:     "idempotency_mismatch",
						Message:  "operation_id reused with different payload",
					})
				}
				writeJSONError(w, http.StatusUnprocessableEntity, "idempotency_payload_mismatch", ErrIdempotencyMismatch.Error())
				return
			}
			c.dedupHits++
			c.mu.Unlock()
			// Replay stored committed receipt without re-executing the non-idempotent side effect
			if c.onEvent != nil {
				c.onEvent(DiagnosticEvent{
					Category: "outbox",
					Type:     "outbox_duplicate_replayed",
					Message:  opID,
				})
			}
			ct := existing.ContentType
			if ct == "" {
				ct = "application/json; charset=utf-8"
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set(HeaderOutboxReplayed, "1")
			w.Header().Set(HeaderOutboxID, existing.OperationID)
			w.WriteHeader(existing.StatusCode)
			if len(existing.ResponseBody) > 0 {
				_, _ = w.Write(existing.ResponseBody)
			}
			return
		}
		if startedAt, busy := c.inflight[scopeKey]; busy && time.Since(startedAt) < 30*time.Second {
			c.mu.Unlock()
			writeJSONError(w, http.StatusConflict, "operation_in_flight", "operation is currently being processed")
			return
		}
		c.inflight[scopeKey] = time.Now().UTC()
		c.mu.Unlock()

		defer func() {
			c.mu.Lock()
			delete(c.inflight, scopeKey)
			c.mu.Unlock()
		}()

		recW := &outboxResponseCapturer{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
			maxCapture:     128 * 1024,
		}
		next.ServeHTTP(recW, r)

		if recW.statusCode == http.StatusConflict || recW.statusCode == http.StatusPreconditionFailed {
			c.mu.Lock()
			c.conflictsTotal++
			c.mu.Unlock()
		}

		if recW.statusCode >= 200 && recW.statusCode < 300 {
			c.mu.Lock()
			c.confirmedTotal++
			c.mu.Unlock()
			respBody := recW.body.Bytes()
			var rawJSON json.RawMessage
			if json.Valid(respBody) {
				rawJSON = append(json.RawMessage(nil), respBody...)
			} else {
				wrapped, _ := json.Marshal(map[string]string{"body": string(respBody)})
				rawJSON = wrapped
			}
			c.RecordReceipt(OutboxServerReceipt{
				OperationID:   opID,
				PrincipalID:   principalID,
				OperationName: opName,
				Method:        r.Method,
				Path:          r.URL.Path,
				PayloadHash:   payloadHash,
				Status:        OutboxConfirmed,
				StatusCode:    recW.statusCode,
				ContentType:   w.Header().Get("Content-Type"),
				ResponseBody:  rawJSON,
				EntityVersion: w.Header().Get("ETag"),
				CommittedAt:   time.Now().UTC(),
			})
			if c.onEvent != nil {
				c.onEvent(DiagnosticEvent{
					Category: "outbox",
					Type:     "outbox_operation_confirmed",
					Message:  opID,
				})
			}
		}
	})
}

// ServeStatusCheck handles `GET <Endpoint>/outbox/status?ids=op_1,op_2` so browser clients
// recovering from an `uncertain` outcome (network drop after send, timeout, worker termination)
// can verify whether an operation already committed on the server before re-sending it.
func (c *OutboxCoordinator) ServeStatusCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	principalID := c.extractPrincipal(r)
	rawIDs := strings.TrimSpace(r.URL.Query().Get("ids"))
	results := make(map[string]any)
	if rawIDs != "" {
		parts := strings.Split(rawIDs, ",")
		if len(parts) > 50 {
			parts = parts[:50]
		}
		for _, id := range parts {
			cleanID := strings.TrimSpace(id)
			if cleanID == "" || len(cleanID) > 128 {
				continue
			}
			if rec, ok := c.LookupReceipt(principalID, cleanID); ok {
				results[cleanID] = map[string]any{
					"known":          true,
					"status":         string(rec.Status),
					"status_code":    rec.StatusCode,
					"entity_version": rec.EntityVersion,
					"committed_at":   rec.CommittedAt,
					"response":       rec.ResponseBody,
				}
			} else {
				results[cleanID] = map[string]any{
					"known":  false,
					"status": "not_found",
				}
			}
		}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"principal_scoped": principalID != "anon",
		"operations":       results,
	})
}

type outboxResponseCapturer struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
	body        bytes.Buffer
	maxCapture  int
}

func (c *outboxResponseCapturer) WriteHeader(code int) {
	if !c.wroteHeader {
		c.statusCode = code
		c.wroteHeader = true
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *outboxResponseCapturer) Write(b []byte) (int, error) {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	if c.body.Len()+len(b) <= c.maxCapture {
		_, _ = c.body.Write(b)
	}
	return c.ResponseWriter.Write(b)
}
