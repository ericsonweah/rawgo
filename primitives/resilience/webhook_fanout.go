package resilience

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidWebhookSignature is returned when an HMAC-SHA256 webhook signature does not match.
	ErrInvalidWebhookSignature = errors.New("resilience: invalid webhook HMAC-SHA256 signature")
	// ErrWebhookTimestampExpired is returned when a webhook signature timestamp is outside the allowed replay tolerance window.
	ErrWebhookTimestampExpired = errors.New("resilience: webhook signature timestamp outside tolerance window")
	// ErrWebhookEndpointNotFound is returned when a referenced webhook endpoint ID is not registered.
	ErrWebhookEndpointNotFound = errors.New("resilience: webhook endpoint not found")
	// ErrWebhookDeadLetterNotFound is returned when a dead-letter delivery ID is not found.
	ErrWebhookDeadLetterNotFound = errors.New("resilience: webhook dead-letter delivery not found")
)

const (
	HeaderWebhookSignature      = "X-RawGo-Webhook-Signature"
	HeaderWebhookTimestamp      = "X-RawGo-Webhook-Timestamp"
	HeaderWebhookID             = "X-RawGo-Webhook-Id"
	HeaderWebhookEvent          = "X-RawGo-Webhook-Event"
	HeaderWebhookTopic          = "X-RawGo-Webhook-Topic"
	HeaderWebhookIdempotencyKey = "X-RawGo-Idempotency-Key"
	HeaderWebhookTenantID       = "X-RawGo-Tenant-Id"
)

// SignWebhookPayload computes the canonical RawGo HMAC-SHA256 signature header value
// (`t=<unix>,v1=<hex_hmac>[,v1=<secondary_hex_hmac>]`) over `<unix>.<payload>`.
func SignWebhookPayload(payload []byte, timestampUnix int64, secrets ...string) string {
	msg := make([]byte, 0, 24+len(payload))
	msg = strconv.AppendInt(msg, timestampUnix, 10)
	msg = append(msg, '.')
	msg = append(msg, payload...)

	var b strings.Builder
	b.WriteString("t=")
	b.WriteString(strconv.FormatInt(timestampUnix, 10))

	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(sec))
		_, _ = mac.Write(msg)
		b.WriteString(",v1=")
		b.WriteString(hex.EncodeToString(mac.Sum(nil)))
	}
	return b.String()
}

// VerifyWebhookSignature verifies a `t=<unix>,v1=<hex>` HMAC-SHA256 webhook signature header
// in constant time and checks that the timestamp is within tolerance of now (default 5m if tolerance <= 0).
func VerifyWebhookSignature(payload []byte, sigHeader string, secret string, tolerance time.Duration, now ...time.Time) error {
	if strings.TrimSpace(secret) == "" || strings.TrimSpace(sigHeader) == "" {
		return ErrInvalidWebhookSignature
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	refNow := time.Now().UTC()
	if len(now) > 0 && !now[0].IsZero() {
		refNow = now[0].UTC()
	}

	var tsUnix int64
	var hasTS bool
	var v1Sigs [][]byte

	for _, part := range strings.Split(sigHeader, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "t=") {
			parsed, err := strconv.ParseInt(strings.TrimPrefix(part, "t="), 10, 64)
			if err != nil {
				return ErrInvalidWebhookSignature
			}
			tsUnix = parsed
			hasTS = true
		} else if strings.HasPrefix(part, "v1=") {
			rawHex := strings.TrimPrefix(part, "v1=")
			decoded, err := hex.DecodeString(rawHex)
			if err == nil && len(decoded) == sha256.Size {
				v1Sigs = append(v1Sigs, decoded)
			}
		}
	}
	if !hasTS || len(v1Sigs) == 0 {
		return ErrInvalidWebhookSignature
	}

	sigTime := time.Unix(tsUnix, 0).UTC()
	diff := refNow.Sub(sigTime)
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		return ErrWebhookTimestampExpired
	}

	msg := make([]byte, 0, 24+len(payload))
	msg = strconv.AppendInt(msg, tsUnix, 10)
	msg = append(msg, '.')
	msg = append(msg, payload...)

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(msg)
	expected := mac.Sum(nil)

	matched := false
	for _, cand := range v1Sigs {
		if hmac.Equal(cand, expected) {
			matched = true
		}
	}
	if !matched {
		return ErrInvalidWebhookSignature
	}
	return nil
}

// MatchWebhookTopic reports whether eventName (e.g. "eloquent.orders.created") matches
// pattern (e.g. "*", "eloquent.*", "eloquent.orders.*", "eloquent.*.created").
func MatchWebhookTopic(pattern, eventName string) bool {
	eventName = strings.TrimSpace(eventName)
	if eventName == "" {
		return false
	}
	for _, rawPart := range strings.Split(pattern, ",") {
		p := strings.TrimSpace(rawPart)
		if p == "" {
			continue
		}
		if p == "*" || p == "**" || p == eventName {
			return true
		}
		pTokens := strings.Split(p, ".")
		eTokens := strings.Split(eventName, ".")
		if matchWebhookTokens(pTokens, eTokens) {
			return true
		}
	}
	return false
}

func matchWebhookTokens(pTokens, eTokens []string) bool {
	for i := 0; i < len(pTokens); i++ {
		pt := pTokens[i]
		if pt == "**" {
			return true
		}
		if i >= len(eTokens) {
			return false
		}
		if pt == "*" {
			if i == len(pTokens)-1 {
				return true
			}
			continue
		}
		if pt != eTokens[i] {
			return false
		}
	}
	return len(pTokens) == len(eTokens)
}

// WebhookEndpoint defines a target HTTP endpoint in a WebhookFanOutMesh.
type WebhookEndpoint struct {
	ID              string            `json:"id"`
	Name            string            `json:"name,omitempty"`
	URL             string            `json:"url"`
	Secret          string            `json:"secret,omitempty"`
	SecondarySecret string            `json:"secondary_secret,omitempty"`
	Patterns        []string          `json:"patterns"`
	TenantID        string            `json:"tenant_id,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Active          bool              `json:"active"`
	MaxAttempts     int               `json:"max_attempts,omitempty"`
	Timeout         time.Duration     `json:"timeout,omitempty"`
}

// WebhookEvent represents a committed Change Data Capture (CDC) outbox event to fan out.
type WebhookEvent struct {
	OutboxID       string            `json:"outbox_id"`
	Topic          string            `json:"topic"`
	EventName      string            `json:"event_name"`
	Table          string            `json:"table,omitempty"`
	Stage          string            `json:"stage,omitempty"`
	ModelID        string            `json:"model_id,omitempty"`
	TenantID       string            `json:"tenant_id,omitempty"`
	IdempotencyKey string            `json:"idempotency_key"`
	Payload        json.RawMessage   `json:"payload"`
	Headers        map[string]string `json:"headers,omitempty"`
	Timestamp      time.Time         `json:"timestamp"`
}

// WebhookDeliveryResult records the outcome of delivering a WebhookEvent to one WebhookEndpoint.
type WebhookDeliveryResult struct {
	DeliveryID      string          `json:"delivery_id"`
	OutboxID        string          `json:"outbox_id"`
	EndpointID      string          `json:"endpoint_id"`
	EndpointURL     string          `json:"endpoint_url"`
	Topic           string          `json:"topic"`
	EventName       string          `json:"event_name"`
	Table           string          `json:"table,omitempty"`
	ModelID         string          `json:"model_id,omitempty"`
	TenantID        string          `json:"tenant_id,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key"`
	Payload         json.RawMessage `json:"payload"`
	SignatureHeader string          `json:"signature_header"`
	TimestampHeader string          `json:"timestamp_header"`
	Status          string          `json:"status"` // "delivered" | "dead_letter"
	Attempts        int             `json:"attempts"`
	MaxAttempts     int             `json:"max_attempts"`
	LastStatusCode  int             `json:"last_status_code,omitempty"`
	LastError       string          `json:"last_error,omitempty"`
	ResponseBody    string          `json:"response_body,omitempty"`
	BreakerState    BreakerState    `json:"breaker_state"`
	Duration        time.Duration   `json:"duration"`
	DeliveredAt     *time.Time      `json:"delivered_at,omitempty"`
	DeadLetteredAt  *time.Time      `json:"dead_lettered_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// WebhookDeliveryStore persists webhook delivery outcomes and dead-letter queue (DLQ) entries.
type WebhookDeliveryStore interface {
	SaveDelivery(ctx context.Context, res WebhookDeliveryResult) error
	GetDelivery(ctx context.Context, deliveryID string) (WebhookDeliveryResult, bool, error)
	ListDeliveries(ctx context.Context, endpointID string, status string) ([]WebhookDeliveryResult, error)
}

// MemoryWebhookDeliveryStore is an in-memory concurrency-safe WebhookDeliveryStore.
type MemoryWebhookDeliveryStore struct {
	mu    sync.RWMutex
	items map[string]WebhookDeliveryResult
	order []string
}

// NewMemoryWebhookDeliveryStore creates an initialized MemoryWebhookDeliveryStore.
func NewMemoryWebhookDeliveryStore() *MemoryWebhookDeliveryStore {
	return &MemoryWebhookDeliveryStore{
		items: make(map[string]WebhookDeliveryResult),
	}
}

func (s *MemoryWebhookDeliveryStore) SaveDelivery(_ context.Context, res WebhookDeliveryResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[res.DeliveryID]; !exists {
		s.order = append(s.order, res.DeliveryID)
	}
	cp := res
	if len(res.Payload) > 0 {
		cp.Payload = append(json.RawMessage(nil), res.Payload...)
	}
	s.items[res.DeliveryID] = cp
	return nil
}

func (s *MemoryWebhookDeliveryStore) GetDelivery(_ context.Context, deliveryID string) (WebhookDeliveryResult, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.items[strings.TrimSpace(deliveryID)]
	return item, ok, nil
}

func (s *MemoryWebhookDeliveryStore) ListDeliveries(_ context.Context, endpointID string, status string) ([]WebhookDeliveryResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	epClean := strings.TrimSpace(endpointID)
	stClean := strings.TrimSpace(status)
	out := make([]WebhookDeliveryResult, 0, len(s.order))
	for _, id := range s.order {
		item, ok := s.items[id]
		if !ok {
			continue
		}
		if epClean != "" && item.EndpointID != epClean {
			continue
		}
		if stClean != "" && item.Status != stClean {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

// WebhookMeshConfig configures a WebhookFanOutMesh.
type WebhookMeshConfig struct {
	HTTPClient                  *http.Client
	DeliveryStore               WebhookDeliveryStore
	DefaultMaxAttempts          int
	BaseRetryDelay              time.Duration
	MaxRetryDelay               time.Duration
	DefaultAttemptTimeout       time.Duration
	ConsecutiveFailureThreshold int
	BreakerOpenTimeout          time.Duration
	HalfOpenSuccessThreshold    int
	MaxConcurrentPerEndpoint    int
	EnforceTenantIsolation      bool
	OnDelivery                  func(WebhookDeliveryResult)
	PrepareRequest              func(ctx context.Context, req *http.Request, ev WebhookEvent, ep WebhookEndpoint)
}

// WebhookFanOutMesh coordinates HMAC-SHA256 signed webhook fan-out with per-endpoint
// generation-fenced circuit breakers, exponential backoff retries, bulkhead isolation,
// and dead-letter replay.
type WebhookFanOutMesh struct {
	cfg       WebhookMeshConfig
	client    *http.Client
	store     WebhookDeliveryStore
	breakers  *KeyedCircuitBreakers
	bulkheads *KeyedBulkheads

	mu        sync.RWMutex
	endpoints map[string]WebhookEndpoint
	seq       atomic.Uint64
}

// NewWebhookFanOutMesh constructs a WebhookFanOutMesh from cfg.
func NewWebhookFanOutMesh(cfg WebhookMeshConfig) (*WebhookFanOutMesh, error) {
	if cfg.DefaultMaxAttempts <= 0 {
		cfg.DefaultMaxAttempts = 3
	}
	if cfg.BaseRetryDelay <= 0 {
		cfg.BaseRetryDelay = 15 * time.Millisecond
	}
	if cfg.MaxRetryDelay <= 0 {
		cfg.MaxRetryDelay = 250 * time.Millisecond
	}
	if cfg.DefaultAttemptTimeout <= 0 {
		cfg.DefaultAttemptTimeout = 5 * time.Second
	}
	if cfg.ConsecutiveFailureThreshold <= 0 {
		cfg.ConsecutiveFailureThreshold = 3
	}
	if cfg.BreakerOpenTimeout <= 0 {
		cfg.BreakerOpenTimeout = 30 * time.Second
	}
	if cfg.HalfOpenSuccessThreshold <= 0 {
		cfg.HalfOpenSuccessThreshold = 1
	}
	if cfg.MaxConcurrentPerEndpoint <= 0 {
		cfg.MaxConcurrentPerEndpoint = 16
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.DefaultAttemptTimeout}
	}
	store := cfg.DeliveryStore
	if store == nil {
		store = NewMemoryWebhookDeliveryStore()
	}

	cbTemplate := DefaultCircuitBreakerConfig("webhook-endpoint")
	cbTemplate.ConsecutiveFailureThreshold = cfg.ConsecutiveFailureThreshold
	cbTemplate.OpenTimeout = cfg.BreakerOpenTimeout
	cbTemplate.HalfOpenSuccessThreshold = cfg.HalfOpenSuccessThreshold
	cbTemplate.HalfOpenMaxProbes = 2

	breakers, err := NewKeyedCircuitBreakers(KeyedCircuitBreakersConfig{
		MaxKeys:        1024,
		IdleTTL:        15 * time.Minute,
		OverflowPolicy: OverflowSharedPolicy,
		Template:       cbTemplate,
	})
	if err != nil {
		return nil, err
	}

	bhTemplate := DefaultBulkheadConfig("webhook-endpoint")
	bhTemplate.MaxConcurrent = cfg.MaxConcurrentPerEndpoint
	bhTemplate.MaxWaiters = cfg.MaxConcurrentPerEndpoint * 2
	bhTemplate.MaxWaitDuration = 2 * time.Second

	bulkheads, err := NewKeyedBulkheads(KeyedBulkheadsConfig{
		MaxKeys:        1024,
		IdleTTL:        15 * time.Minute,
		OverflowPolicy: OverflowSharedPolicy,
		Template:       bhTemplate,
	})
	if err != nil {
		return nil, err
	}

	return &WebhookFanOutMesh{
		cfg:       cfg,
		client:    client,
		store:     store,
		breakers:  breakers,
		bulkheads: bulkheads,
		endpoints: make(map[string]WebhookEndpoint),
	}, nil
}

// RegisterEndpoint registers or updates a target WebhookEndpoint.
func (m *WebhookFanOutMesh) RegisterEndpoint(ep WebhookEndpoint) WebhookEndpoint {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep.ID = strings.TrimSpace(ep.ID)
	if ep.ID == "" {
		ep.ID = fmt.Sprintf("wh_ep_%d", m.seq.Add(1))
	}
	if len(ep.Patterns) == 0 {
		ep.Patterns = []string{"*"}
	}
	if ep.MaxAttempts <= 0 {
		ep.MaxAttempts = m.cfg.DefaultMaxAttempts
	}
	if ep.Timeout <= 0 {
		ep.Timeout = m.cfg.DefaultAttemptTimeout
	}
	m.endpoints[ep.ID] = ep
	return ep
}

// RemoveEndpoint unregisters an endpoint by ID.
func (m *WebhookFanOutMesh) RemoveEndpoint(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	clean := strings.TrimSpace(id)
	if _, ok := m.endpoints[clean]; !ok {
		return false
	}
	delete(m.endpoints, clean)
	return true
}

// Endpoint returns a registered WebhookEndpoint by ID.
func (m *WebhookFanOutMesh) Endpoint(id string) (WebhookEndpoint, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ep, ok := m.endpoints[strings.TrimSpace(id)]
	return ep, ok
}

// Endpoints returns all registered WebhookEndpoints sorted by ID.
func (m *WebhookFanOutMesh) Endpoints() []WebhookEndpoint {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WebhookEndpoint, 0, len(m.endpoints))
	for _, ep := range m.endpoints {
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// BreakerState returns the current CircuitBreaker state for endpointID.
func (m *WebhookFanOutMesh) BreakerState(endpointID string) BreakerState {
	cb, err := m.breakers.getOrCreate(strings.TrimSpace(endpointID))
	if err != nil || cb == nil {
		return BreakerClosed
	}
	return cb.Snapshot().State
}

// BreakerSnapshot returns the point-in-time BreakerSnapshot for endpointID.
func (m *WebhookFanOutMesh) BreakerSnapshot(endpointID string) (BreakerSnapshot, error) {
	cb, err := m.breakers.getOrCreate(strings.TrimSpace(endpointID))
	if err != nil {
		return BreakerSnapshot{}, err
	}
	return cb.Snapshot(), nil
}

// ResetBreaker resets the circuit breaker for endpointID back to BreakerClosed with zero failures.
func (m *WebhookFanOutMesh) ResetBreaker(endpointID string) {
	key := strings.TrimSpace(endpointID)
	m.breakers.mu.Lock()
	delete(m.breakers.entries, key)
	m.breakers.mu.Unlock()
}

// DeliveryStore returns the underlying WebhookDeliveryStore.
func (m *WebhookFanOutMesh) DeliveryStore() WebhookDeliveryStore {
	return m.store
}

func (m *WebhookFanOutMesh) matchingEndpoints(ev WebhookEvent) []WebhookEndpoint {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var matched []WebhookEndpoint
	for _, ep := range m.endpoints {
		if !ep.Active {
			continue
		}
		if ep.TenantID != "" && ep.TenantID != ev.TenantID {
			continue
		}
		if m.cfg.EnforceTenantIsolation && ev.TenantID != "" && ep.TenantID != "" && ep.TenantID != ev.TenantID {
			continue
		}
		hit := false
		for _, pat := range ep.Patterns {
			if MatchWebhookTopic(pat, ev.EventName) || (ev.Topic != "" && MatchWebhookTopic(pat, ev.Topic)) {
				hit = true
				break
			}
		}
		if hit {
			matched = append(matched, ep)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
	return matched
}

// FanOut dispatches ev concurrently to all matching active WebhookEndpoints with HMAC-SHA256
// signing, per-endpoint circuit-breaking retries, and automatic dead-lettering on exhaustion.
func (m *WebhookFanOutMesh) FanOut(ctx context.Context, ev WebhookEvent) ([]WebhookDeliveryResult, error) {
	targets := m.matchingEndpoints(ev)
	if len(targets) == 0 {
		return nil, nil
	}
	if len(ev.Payload) == 0 {
		raw, _ := json.Marshal(map[string]any{
			"outbox_id":  ev.OutboxID,
			"topic":      ev.Topic,
			"event_name": ev.EventName,
			"table":      ev.Table,
			"stage":      ev.Stage,
			"model_id":   ev.ModelID,
			"tenant_id":  ev.TenantID,
			"timestamp":  ev.Timestamp,
		})
		ev.Payload = raw
	}
	if ev.IdempotencyKey == "" {
		sum := sha256.Sum256([]byte(ev.OutboxID + "|" + ev.EventName + "|" + ev.ModelID))
		ev.IdempotencyKey = hex.EncodeToString(sum[:16])
	}

	results := make([]WebhookDeliveryResult, len(targets))
	var wg sync.WaitGroup
	for i, ep := range targets {
		wg.Add(1)
		go func(idx int, endpoint WebhookEndpoint) {
			defer wg.Done()
			deliveryID := m.newDeliveryID(ev.OutboxID, endpoint.ID)
			results[idx] = m.deliverToEndpoint(ctx, deliveryID, ev, endpoint)
		}(i, ep)
	}
	wg.Wait()

	var firstErr error
	for _, r := range results {
		if r.Status != "delivered" && firstErr == nil {
			firstErr = errors.New(r.LastError)
		}
	}
	return results, firstErr
}

func (m *WebhookFanOutMesh) newDeliveryID(outboxID, endpointID string) string {
	var randBuf [4]byte
	_, _ = rand.Read(randBuf[:])
	if outboxID != "" {
		return fmt.Sprintf("dlv_%s_%s_%d", outboxID, endpointID, m.seq.Add(1))
	}
	return fmt.Sprintf("dlv_%s_%s_%d", endpointID, hex.EncodeToString(randBuf[:]), m.seq.Add(1))
}

func (m *WebhookFanOutMesh) deliverToEndpoint(ctx context.Context, deliveryID string, ev WebhookEvent, ep WebhookEndpoint) WebhookDeliveryResult {
	start := time.Now().UTC()
	tsUnix := start.Unix()
	tsHeader := strconv.FormatInt(tsUnix, 10)
	sigHeader := SignWebhookPayload(ev.Payload, tsUnix, ep.Secret, ep.SecondarySecret)

	maxAttempts := ep.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = m.cfg.DefaultMaxAttempts
	}

	rCfg := DefaultRetryConfig("webhook:" + ep.ID)
	rCfg.MaxAttempts = maxAttempts
	rCfg.BaseDelay = m.cfg.BaseRetryDelay
	rCfg.MaxDelay = m.cfg.MaxRetryDelay
	rCfg.Jitter = JitterNone
	rCfg.AttemptTimeout = ep.Timeout
	rCfg.TotalBudget = time.Duration(maxAttempts+2) * (ep.Timeout + m.cfg.MaxRetryDelay)
	rCfg.DefaultReplay = ReplayIdempotent
	retryer, _ := NewRetryer(rCfg)

	var attempts int
	var lastStatus int
	var lastRespBody string
	var lastErr error

	execErr := retryer.Execute(ctx, func(attemptCtx context.Context) error {
		return m.breakers.Execute(attemptCtx, ep.ID, func(cbCtx context.Context) error {
			return m.bulkheads.Execute(cbCtx, ep.ID, func(bhCtx context.Context) error {
				attempts++
				req, err := http.NewRequestWithContext(bhCtx, http.MethodPost, ep.URL, bytes.NewReader(ev.Payload))
				if err != nil {
					lastErr = err
					return fmt.Errorf("%w: %v", ErrValidation, err)
				}
				req.Header.Set("Content-Type", "application/json; charset=utf-8")
				req.Header.Set(HeaderWebhookSignature, sigHeader)
				req.Header.Set(HeaderWebhookTimestamp, tsHeader)
				req.Header.Set(HeaderWebhookID, deliveryID)
				req.Header.Set(HeaderWebhookEvent, ev.EventName)
				if ev.Topic != "" {
					req.Header.Set(HeaderWebhookTopic, ev.Topic)
				}
				if ev.IdempotencyKey != "" {
					req.Header.Set(HeaderWebhookIdempotencyKey, ev.IdempotencyKey)
				}
				if ev.TenantID != "" {
					req.Header.Set(HeaderWebhookTenantID, ev.TenantID)
				}
				for k, v := range ep.Headers {
					req.Header.Set(k, v)
				}
				for k, v := range ev.Headers {
					req.Header.Set(k, v)
				}
				if m.cfg.PrepareRequest != nil {
					m.cfg.PrepareRequest(bhCtx, req, ev, ep)
				}

				RecordAttemptDispatched(bhCtx, deliveryID)
				resp, err := m.client.Do(req)
				if err != nil {
					lastErr = err
					return err
				}
				bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				lastStatus = resp.StatusCode
				lastRespBody = strings.TrimSpace(string(bodyBytes))

				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					lastErr = nil
					return nil
				}
				httpErr := &HTTPStatusError{
					StatusCode: resp.StatusCode,
					Status:     resp.Status,
					Method:     http.MethodPost,
				}
				lastErr = fmt.Errorf("webhook status %d: %s", resp.StatusCode, lastRespBody)
				return httpErr
			})
		})
	}, WithDeduplicationContract(DeduplicationContract{
		Key:                    ev.IdempotencyKey,
		Scope:                  "webhook:" + ep.ID,
		VerifiedServerContract: true,
	}))

	now := time.Now().UTC()
	bState := m.BreakerState(ep.ID)
	res := WebhookDeliveryResult{
		DeliveryID:      deliveryID,
		OutboxID:        ev.OutboxID,
		EndpointID:      ep.ID,
		EndpointURL:     ep.URL,
		Topic:           ev.Topic,
		EventName:       ev.EventName,
		Table:           ev.Table,
		ModelID:         ev.ModelID,
		TenantID:        ev.TenantID,
		IdempotencyKey:  ev.IdempotencyKey,
		Payload:         append(json.RawMessage(nil), ev.Payload...),
		SignatureHeader: sigHeader,
		TimestampHeader: tsHeader,
		Attempts:        attempts,
		MaxAttempts:     maxAttempts,
		LastStatusCode:  lastStatus,
		ResponseBody:    lastRespBody,
		BreakerState:    bState,
		Duration:        now.Sub(start),
		CreatedAt:       start,
		UpdatedAt:       now,
	}

	if execErr == nil {
		res.Status = "delivered"
		res.DeliveredAt = &now
	} else {
		res.Status = "dead_letter"
		res.DeadLetteredAt = &now
		if lastErr != nil && errors.Is(execErr, ErrCircuitOpen) {
			res.LastError = fmt.Sprintf("%s (last: %v)", execErr.Error(), lastErr)
		} else if execErr != nil {
			res.LastError = execErr.Error()
		} else if lastErr != nil {
			res.LastError = lastErr.Error()
		}
	}

	_ = m.store.SaveDelivery(ctx, res)
	if m.cfg.OnDelivery != nil {
		m.cfg.OnDelivery(res)
	}
	return res
}

// ReplayDeadLetter replays a dead-lettered webhook delivery by ID, optionally resetting
// the endpoint's circuit breaker before attempting delivery.
func (m *WebhookFanOutMesh) ReplayDeadLetter(ctx context.Context, deliveryID string, resetBreaker bool) (WebhookDeliveryResult, error) {
	rec, ok, err := m.store.GetDelivery(ctx, deliveryID)
	if err != nil {
		return WebhookDeliveryResult{}, err
	}
	if !ok {
		return WebhookDeliveryResult{}, ErrWebhookDeadLetterNotFound
	}
	ep, ok := m.Endpoint(rec.EndpointID)
	if !ok {
		return WebhookDeliveryResult{}, ErrWebhookEndpointNotFound
	}
	if resetBreaker {
		m.ResetBreaker(ep.ID)
	}
	ev := WebhookEvent{
		OutboxID:       rec.OutboxID,
		Topic:          rec.Topic,
		EventName:      rec.EventName,
		Table:          rec.Table,
		ModelID:        rec.ModelID,
		TenantID:       rec.TenantID,
		IdempotencyKey: rec.IdempotencyKey,
		Payload:        rec.Payload,
		Timestamp:      time.Now().UTC(),
	}
	replayed := m.deliverToEndpoint(ctx, rec.DeliveryID, ev, ep)
	if replayed.Status != "delivered" {
		return replayed, errors.New(replayed.LastError)
	}
	return replayed, nil
}

// ReplayAllDeadLetters replays all dead-lettered deliveries (optionally filtered by endpointID).
func (m *WebhookFanOutMesh) ReplayAllDeadLetters(ctx context.Context, endpointID string, resetBreaker bool) ([]WebhookDeliveryResult, error) {
	dls, err := m.store.ListDeliveries(ctx, endpointID, "dead_letter")
	if err != nil {
		return nil, err
	}
	out := make([]WebhookDeliveryResult, 0, len(dls))
	for _, dl := range dls {
		res, _ := m.ReplayDeadLetter(ctx, dl.DeliveryID, resetBreaker)
		out = append(out, res)
	}
	return out, nil
}
