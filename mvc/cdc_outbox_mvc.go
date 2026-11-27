package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// StoreWebhookDeliveryStore bridges a durable *store.DB with resilience.WebhookDeliveryStore.
type StoreWebhookDeliveryStore struct {
	db *store.DB
}

// NewStoreWebhookDeliveryStore creates a StoreWebhookDeliveryStore backed by db.
func NewStoreWebhookDeliveryStore(db *store.DB) *StoreWebhookDeliveryStore {
	return &StoreWebhookDeliveryStore{db: db}
}

func toWebhookDeliveryRecord(res resilience.WebhookDeliveryResult) store.WebhookDeliveryRecord {
	return store.WebhookDeliveryRecord{
		DeliveryID:      res.DeliveryID,
		OutboxID:        res.OutboxID,
		EndpointID:      res.EndpointID,
		EndpointURL:     res.EndpointURL,
		Topic:           res.Topic,
		EventName:       res.EventName,
		Table:           res.Table,
		ModelID:         res.ModelID,
		TenantID:        res.TenantID,
		IdempotencyKey:  res.IdempotencyKey,
		Payload:         res.Payload,
		SignatureHeader: res.SignatureHeader,
		TimestampHeader: res.TimestampHeader,
		Status:          res.Status,
		Attempts:        res.Attempts,
		MaxAttempts:     res.MaxAttempts,
		LastStatusCode:  res.LastStatusCode,
		LastError:       res.LastError,
		ResponseBody:    res.ResponseBody,
		BreakerState:    string(res.BreakerState),
		DurationMS:      float64(res.Duration.Microseconds()) / 1000.0,
		DeliveredAt:     res.DeliveredAt,
		DeadLetteredAt:  res.DeadLetteredAt,
		CreatedAt:       res.CreatedAt,
		UpdatedAt:       res.UpdatedAt,
	}
}

func fromWebhookDeliveryRecord(rec store.WebhookDeliveryRecord) resilience.WebhookDeliveryResult {
	return resilience.WebhookDeliveryResult{
		DeliveryID:      rec.DeliveryID,
		OutboxID:        rec.OutboxID,
		EndpointID:      rec.EndpointID,
		EndpointURL:     rec.EndpointURL,
		Topic:           rec.Topic,
		EventName:       rec.EventName,
		Table:           rec.Table,
		ModelID:         rec.ModelID,
		TenantID:        rec.TenantID,
		IdempotencyKey:  rec.IdempotencyKey,
		Payload:         rec.Payload,
		SignatureHeader: rec.SignatureHeader,
		TimestampHeader: rec.TimestampHeader,
		Status:          rec.Status,
		Attempts:        rec.Attempts,
		MaxAttempts:     rec.MaxAttempts,
		LastStatusCode:  rec.LastStatusCode,
		LastError:       rec.LastError,
		ResponseBody:    rec.ResponseBody,
		BreakerState:    resilience.BreakerState(rec.BreakerState),
		Duration:        time.Duration(rec.DurationMS * float64(time.Millisecond)),
		DeliveredAt:     rec.DeliveredAt,
		DeadLetteredAt:  rec.DeadLetteredAt,
		CreatedAt:       rec.CreatedAt,
		UpdatedAt:       rec.UpdatedAt,
	}
}

func (s *StoreWebhookDeliveryStore) SaveDelivery(ctx context.Context, res resilience.WebhookDeliveryResult) error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.SaveWebhookDelivery(store.WithRLSBypass(ctx), toWebhookDeliveryRecord(res))
}

func (s *StoreWebhookDeliveryStore) GetDelivery(ctx context.Context, deliveryID string) (resilience.WebhookDeliveryResult, bool, error) {
	if s == nil || s.db == nil {
		return resilience.WebhookDeliveryResult{}, false, nil
	}
	rec, ok, err := s.db.GetWebhookDelivery(ctx, deliveryID)
	if err != nil || !ok {
		return resilience.WebhookDeliveryResult{}, ok, err
	}
	return fromWebhookDeliveryRecord(rec), true, nil
}

func (s *StoreWebhookDeliveryStore) ListDeliveries(ctx context.Context, endpointID string, status string) ([]resilience.WebhookDeliveryResult, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	recs, err := s.db.ListWebhookDeliveries(ctx, endpointID, status, 0)
	if err != nil {
		return nil, err
	}
	out := make([]resilience.WebhookDeliveryResult, 0, len(recs))
	for _, r := range recs {
		out = append(out, fromWebhookDeliveryRecord(r))
	}
	return out, nil
}

// CDCOutboxEngine coordinates transactional Eloquent AfterCommit outbox capture,
// HMAC-SHA256 signed webhook fan-out with per-endpoint circuit-breaking retries,
// W3C traceparent injection, and dead-letter replay.
type CDCOutboxEngine struct {
	app           *App
	Mesh          *resilience.WebhookFanOutMesh
	deliveryStore *StoreWebhookDeliveryStore
	unsub         func()

	mu               sync.RWMutex
	outboxCaptured   atomic.Uint64
	webhooksSent     atomic.Uint64
	webhooksFailed   atomic.Uint64
	deadLettersTotal atomic.Uint64
	replayedTotal    atomic.Uint64
}

func (app *App) configureCDCOutboxIntegration() error {
	if app.DB == nil {
		return nil
	}
	if err := app.DB.EnsureCDCOutboxTables(context.Background()); err != nil {
		return err
	}
	dlvStore := NewStoreWebhookDeliveryStore(app.DB)
	eng := &CDCOutboxEngine{
		app:           app,
		deliveryStore: dlvStore,
	}

	mesh, err := resilience.NewWebhookFanOutMesh(resilience.WebhookMeshConfig{
		DeliveryStore:               dlvStore,
		DefaultMaxAttempts:          3,
		BaseRetryDelay:              10 * time.Millisecond,
		MaxRetryDelay:               100 * time.Millisecond,
		DefaultAttemptTimeout:       5 * time.Second,
		ConsecutiveFailureThreshold: 2,
		BreakerOpenTimeout:          15 * time.Second,
		HalfOpenSuccessThreshold:    1,
		MaxConcurrentPerEndpoint:    16,
		EnforceTenantIsolation:      true,
		PrepareRequest: func(ctx context.Context, req *http.Request, ev resilience.WebhookEvent, ep resilience.WebhookEndpoint) {
			if app.Telemetry != nil {
				telemetry.Inject(ctx, telemetry.HTTPCarrier(req.Header))
			}
		},
		OnDelivery: func(res resilience.WebhookDeliveryResult) {
			if res.Status == "delivered" {
				eng.webhooksSent.Add(1)
				if app.Metrics != nil {
					app.Metrics.Counter("rawgo_cdc_webhook_delivered_total").Inc()
				}
			} else {
				eng.webhooksFailed.Add(1)
				eng.deadLettersTotal.Add(1)
				if app.Metrics != nil {
					app.Metrics.Counter("rawgo_cdc_webhook_dead_letter_total").Inc()
				}
			}
			app.recordInspectorWebhookDelivery(res)
		},
	})
	if err != nil {
		return err
	}
	eng.Mesh = mesh

	// Reload any previously persisted webhook endpoints from `_rawgo_webhook_endpoints`.
	if persisted, err := app.DB.ListWebhookEndpoints(store.WithRLSBypass(context.Background()), ""); err == nil {
		for _, rec := range persisted {
			mesh.RegisterEndpoint(resilience.WebhookEndpoint{
				ID:              rec.ID,
				Name:            rec.Name,
				URL:             rec.URL,
				Secret:          rec.Secret,
				SecondarySecret: rec.SecondarySecret,
				Patterns:        rec.Patterns,
				TenantID:        rec.TenantID,
				Headers:         rec.Headers,
				Active:          rec.Active,
				MaxAttempts:     rec.MaxAttempts,
				Timeout:         time.Duration(rec.TimeoutMS) * time.Millisecond,
			})
		}
	}

	_, unsub := app.DB.Outbox().SubscribeCommitted(func(ctx context.Context, ev store.CDCOutboxEvent) {
		eng.dispatchCommittedOutboxEvent(ctx, ev)
	})
	eng.unsub = unsub
	app.Outbox = eng
	app.registerCDCOutboxHTTPRoutes()
	return nil
}

// ObserveOutbox enables declarative transactional CDC outbox capture for Eloquent model T on app.DB.
func ObserveOutbox[T any](app *App, opts ...store.OutboxOption) error {
	if app == nil || app.DB == nil {
		return store.ErrClosed
	}
	return store.EnableOutbox[T](app.DB, opts...)
}

// EnableTable enables transactional CDC outbox capture for table.
func (e *CDCOutboxEngine) EnableTable(table string, opts ...store.OutboxOption) error {
	if e == nil || e.app == nil || e.app.DB == nil {
		return store.ErrClosed
	}
	return e.app.DB.EnableOutboxTable(table, opts...)
}

// PublishEvent durably appends ev to `_rawgo_cdc_outbox` and immediately dispatches it through the WebhookFanOutMesh.
func (e *CDCOutboxEngine) PublishEvent(ctx context.Context, ev store.CDCOutboxEvent) (store.CDCOutboxEvent, error) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return store.CDCOutboxEvent{}, store.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	saved, err := e.app.DB.AppendOutboxEvent(store.WithRLSBypass(ctx), ev)
	if err != nil {
		return store.CDCOutboxEvent{}, err
	}
	e.dispatchCommittedOutboxEvent(ctx, saved)
	return saved, nil
}

func (e *CDCOutboxEngine) dispatchCommittedOutboxEvent(ctx context.Context, ev store.CDCOutboxEvent) {
	if e == nil || e.app == nil || e.Mesh == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.outboxCaptured.Add(1)
	if e.app.Metrics != nil {
		e.app.Metrics.Counter("rawgo_cdc_outbox_captured_total").Inc()
	}

	var span *telemetry.Span
	if e.app.Telemetry != nil {
		ctx, span = e.app.Telemetry.Start(ctx, "cdc.outbox.fanout:"+ev.Topic, telemetry.WithSpanKind(telemetry.SpanKindProducer))
		span.SetAttribute("cdc.outbox_id", ev.ID)
		span.SetAttribute("cdc.topic", ev.Topic)
		span.SetAttribute("cdc.table", ev.Table)
		span.SetAttribute("cdc.stage", ev.Stage)
		span.SetAttribute("cdc.model_id", ev.ModelID)
		if ev.TenantID != "" {
			span.SetAttribute("cdc.tenant_id", ev.TenantID)
		}
		defer span.End()
	}

	rawPayload, _ := json.Marshal(ev.Payload)
	whEv := resilience.WebhookEvent{
		OutboxID:       ev.ID,
		Topic:          ev.Topic,
		EventName:      ev.EventName,
		Table:          ev.Table,
		Stage:          ev.Stage,
		ModelID:        ev.ModelID,
		TenantID:       ev.TenantID,
		IdempotencyKey: ev.IdempotencyKey,
		Payload:        rawPayload,
		Timestamp:      ev.CreatedAt,
	}

	results, fanErr := e.Mesh.FanOut(ctx, whEv)
	maxAttempts := 1
	hasDeadLetter := false
	var lastErrMsg string
	for _, r := range results {
		if r.Attempts > maxAttempts {
			maxAttempts = r.Attempts
		}
		if r.Status != "delivered" {
			hasDeadLetter = true
			if lastErrMsg == "" {
				lastErrMsg = r.LastError
			}
		}
	}
	if fanErr != nil && lastErrMsg == "" {
		lastErrMsg = fanErr.Error()
	}

	bypassCtx := store.WithRLSBypass(ctx)
	if hasDeadLetter {
		_ = e.app.DB.MarkOutboxDeadLetter(bypassCtx, ev.ID, maxAttempts, lastErrMsg)
		if span != nil {
			span.SetStatus(telemetry.StatusError, lastErrMsg)
		}
	} else {
		_ = e.app.DB.MarkOutboxDelivered(bypassCtx, ev.ID, maxAttempts)
		if span != nil {
			span.SetStatus(telemetry.StatusOK, "delivered")
		}
	}

	if e.app.Events != nil {
		_ = e.app.Events.Publish(ctx, event.Event{
			Name:   "cdc.outbox.dispatched",
			Source: "cdc_outbox",
			Payload: map[string]any{
				"outbox_id":  ev.ID,
				"topic":      ev.Topic,
				"event_name": ev.EventName,
				"table":      ev.Table,
				"stage":      ev.Stage,
				"model_id":   ev.ModelID,
				"tenant_id":  ev.TenantID,
				"deliveries": len(results),
				"status":      map[bool]string{true: "dead_letter", false: "delivered"}[hasDeadLetter],
			},
		})
	}
	if e.app.Live != nil {
		_, _ = e.app.PublishLiveEnvelope(ctx, "cdc:outbox", "cdc.outbox.dispatched", ev.ID, map[string]any{
			"outbox_id":  ev.ID,
			"topic":      ev.Topic,
			"table":      ev.Table,
			"stage":      ev.Stage,
			"model_id":   ev.ModelID,
			"tenant_id":  ev.TenantID,
			"deliveries": results,
		})
	}
}

// RegisterEndpoint registers and durably persists a WebhookEndpoint in the CDC WebhookFanOutMesh.
func (e *CDCOutboxEngine) RegisterEndpoint(ctx context.Context, ep resilience.WebhookEndpoint) (resilience.WebhookEndpoint, error) {
	if e == nil || e.Mesh == nil {
		return resilience.WebhookEndpoint{}, store.ErrClosed
	}
	if !ep.Active && ep.ID == "" && ep.MaxAttempts == 0 {
		ep.Active = true
	}
	if ep.TenantID == "" {
		ep.TenantID = store.CurrentTenantID(ctx)
	}
	registered := e.Mesh.RegisterEndpoint(ep)
	if e.app != nil && e.app.DB != nil {
		_, err := e.app.DB.SaveWebhookEndpoint(store.WithRLSBypass(ctx), store.WebhookEndpointRecord{
			ID:              registered.ID,
			Name:            registered.Name,
			URL:             registered.URL,
			Secret:          registered.Secret,
			SecondarySecret: registered.SecondarySecret,
			Patterns:        registered.Patterns,
			TenantID:        registered.TenantID,
			Headers:         registered.Headers,
			Active:          registered.Active,
			MaxAttempts:     registered.MaxAttempts,
			TimeoutMS:       registered.Timeout.Milliseconds(),
		})
		if err != nil {
			return registered, err
		}
	}
	return registered, nil
}

// RemoveEndpoint removes a webhook endpoint from both memory and durable storage.
func (e *CDCOutboxEngine) RemoveEndpoint(ctx context.Context, id string) error {
	if e == nil || e.Mesh == nil {
		return store.ErrClosed
	}
	e.Mesh.RemoveEndpoint(id)
	if e.app != nil && e.app.DB != nil {
		return e.app.DB.DeleteWebhookEndpoint(store.WithRLSBypass(ctx), id)
	}
	return nil
}

// Endpoints returns all registered webhook endpoints visible to ctx along with their live CircuitBreaker states.
func (e *CDCOutboxEngine) Endpoints(ctx context.Context) []map[string]any {
	if e == nil || e.Mesh == nil {
		return nil
	}
	tenantID := store.CurrentTenantID(ctx)
	bypassRLS := store.IsRLSBypassed(ctx)
	eps := e.Mesh.Endpoints()
	out := make([]map[string]any, 0, len(eps))
	for _, ep := range eps {
		if !bypassRLS && tenantID != "" && ep.TenantID != "" && ep.TenantID != tenantID {
			continue
		}
		snap, _ := e.Mesh.BreakerSnapshot(ep.ID)
		out = append(out, map[string]any{
			"id":                   ep.ID,
			"name":                 ep.Name,
			"url":                  ep.URL,
			"patterns":             ep.Patterns,
			"tenant_id":            ep.TenantID,
			"active":               ep.Active,
			"max_attempts":         ep.MaxAttempts,
			"breaker_state":        snap.State,
			"consecutive_failures": snap.ConsecutiveFailures,
			"calls_rejected_total": snap.CallsRejectedTotal,
		})
	}
	return out
}

// OutboxEvents returns persisted transactional outbox events from `_rawgo_cdc_outbox`.
func (e *CDCOutboxEngine) OutboxEvents(ctx context.Context, status, table string, limit int) ([]store.CDCOutboxEvent, error) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return nil, store.ErrClosed
	}
	return e.app.DB.ListOutboxEvents(ctx, status, table, limit)
}

// Deliveries returns persisted webhook delivery records from `_rawgo_webhook_deliveries`.
func (e *CDCOutboxEngine) Deliveries(ctx context.Context, endpointID, status string, limit int) ([]resilience.WebhookDeliveryResult, error) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return nil, store.ErrClosed
	}
	recs, err := e.app.DB.ListWebhookDeliveries(ctx, endpointID, status, limit)
	if err != nil {
		return nil, err
	}
	out := make([]resilience.WebhookDeliveryResult, 0, len(recs))
	for _, r := range recs {
		out = append(out, fromWebhookDeliveryRecord(r))
	}
	return out, nil
}

// DeadLetters returns dead-lettered webhook deliveries.
func (e *CDCOutboxEngine) DeadLetters(ctx context.Context, endpointID string, limit int) ([]resilience.WebhookDeliveryResult, error) {
	return e.Deliveries(ctx, endpointID, "dead_letter", limit)
}

func (e *CDCOutboxEngine) reconcileOutboxAfterReplay(ctx context.Context, outboxID string, attempts int) {
	if strings.TrimSpace(outboxID) == "" || e == nil || e.app == nil || e.app.DB == nil {
		return
	}
	bypassCtx := store.WithRLSBypass(ctx)
	allForOutbox, err := e.app.DB.ListWebhookDeliveries(bypassCtx, "", "", 0)
	if err != nil {
		return
	}
	stillFailed := false
	for _, d := range allForOutbox {
		if d.OutboxID == outboxID && d.Status != "delivered" {
			stillFailed = true
			break
		}
	}
	if !stillFailed {
		_ = e.app.DB.MarkOutboxDelivered(bypassCtx, outboxID, attempts)
	}
}

// ReplayDeadLetter replays a single dead-lettered webhook delivery by deliveryID.
func (e *CDCOutboxEngine) ReplayDeadLetter(ctx context.Context, deliveryID string, resetBreaker bool) (resilience.WebhookDeliveryResult, error) {
	if e == nil || e.Mesh == nil {
		return resilience.WebhookDeliveryResult{}, store.ErrClosed
	}
	res, err := e.Mesh.ReplayDeadLetter(ctx, deliveryID, resetBreaker)
	if err == nil && res.Status == "delivered" {
		e.replayedTotal.Add(1)
		e.reconcileOutboxAfterReplay(ctx, res.OutboxID, res.Attempts)
	}
	return res, err
}

// ReplayAllDeadLetters replays all dead-lettered webhook deliveries (optionally filtered by endpointID).
func (e *CDCOutboxEngine) ReplayAllDeadLetters(ctx context.Context, endpointID string, resetBreaker bool) ([]resilience.WebhookDeliveryResult, error) {
	if e == nil || e.Mesh == nil {
		return nil, store.ErrClosed
	}
	dls, err := e.DeadLetters(ctx, endpointID, 0)
	if err != nil {
		return nil, err
	}
	out := make([]resilience.WebhookDeliveryResult, 0, len(dls))
	for _, dl := range dls {
		res, _ := e.ReplayDeadLetter(ctx, dl.DeliveryID, resetBreaker)
		out = append(out, res)
	}
	return out, nil
}

// Stats returns operational telemetry for the CDC Outbox & Webhook Delivery Mesh.
func (e *CDCOutboxEngine) Stats(ctx context.Context) map[string]any {
	if e == nil {
		return map[string]any{"enabled": false}
	}
	pending, _ := e.OutboxEvents(ctx, "pending", "", 0)
	delivered, _ := e.OutboxEvents(ctx, "delivered", "", 0)
	deadLetterOutbox, _ := e.OutboxEvents(ctx, "dead_letter", "", 0)
	dlqDeliveries, _ := e.DeadLetters(ctx, "", 0)
	return map[string]any{
		"enabled":              true,
		"outbox_captured":      e.outboxCaptured.Load(),
		"outbox_pending":       len(pending),
		"outbox_delivered":     len(delivered),
		"outbox_dead_letter":   len(deadLetterOutbox),
		"webhooks_delivered":   e.webhooksSent.Load(),
		"webhooks_failed":      e.webhooksFailed.Load(),
		"dlq_deliveries_count": len(dlqDeliveries),
		"dlq_replayed_total":   e.replayedTotal.Load(),
		"endpoints":            e.Endpoints(ctx),
	}
}

type registerWebhookEndpointRequest struct {
	ID              string            `json:"id,omitempty"`
	Name            string            `json:"name,omitempty"`
	URL             string            `json:"url"`
	Secret          string            `json:"secret,omitempty"`
	SecondarySecret string            `json:"secondary_secret,omitempty"`
	Patterns        []string          `json:"patterns,omitempty"`
	TenantID        string            `json:"tenant_id,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Active          *bool             `json:"active,omitempty"`
	MaxAttempts     int               `json:"max_attempts,omitempty"`
	TimeoutMS       int64             `json:"timeout_ms,omitempty"`
}

func (req registerWebhookEndpointRequest) toEndpoint() resilience.WebhookEndpoint {
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	return resilience.WebhookEndpoint{
		ID:              req.ID,
		Name:            req.Name,
		URL:             req.URL,
		Secret:          req.Secret,
		SecondarySecret: req.SecondarySecret,
		Patterns:        req.Patterns,
		TenantID:        req.TenantID,
		Headers:         req.Headers,
		Active:          active,
		MaxAttempts:     req.MaxAttempts,
		Timeout:         time.Duration(req.TimeoutMS) * time.Millisecond,
	}
}

type replayWebhookDLQRequest struct {
	DeliveryID   string `json:"delivery_id,omitempty"`
	EndpointID   string `json:"endpoint_id,omitempty"`
	ResetBreaker *bool  `json:"reset_breaker,omitempty"`
}

func (app *App) executeWebhookDLQReplay(ctx context.Context, req replayWebhookDLQRequest) (map[string]any, error) {
	resetBreaker := true
	if req.ResetBreaker != nil {
		resetBreaker = *req.ResetBreaker
	}
	if strings.TrimSpace(req.DeliveryID) != "" && strings.TrimSpace(req.DeliveryID) != "*" {
		res, err := app.Outbox.ReplayDeadLetter(ctx, req.DeliveryID, resetBreaker)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"replayed":   1,
			"deliveries": []resilience.WebhookDeliveryResult{res},
		}, nil
	}
	results, err := app.Outbox.ReplayAllDeadLetters(ctx, req.EndpointID, resetBreaker)
	if err != nil {
		return nil, err
	}
	succeeded := 0
	for _, r := range results {
		if r.Status == "delivered" {
			succeeded++
		}
	}
	return map[string]any{
		"replayed":   succeeded,
		"total":      len(results),
		"deliveries": results,
	}, nil
}

func (app *App) registerCDCOutboxHTTPRoutes() {
	if app == nil || app.Router == nil || app.Outbox == nil {
		return
	}

	handleStatus := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		_ = rawunified.JSON(w, http.StatusOK, app.Outbox.Stats(ctx))
	}
	app.Router.Get("/_rawgo/cdc/status", handleStatus)
	app.Router.Get("/api/cdc/status", handleStatus)

	handleOutboxList := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		table := strings.TrimSpace(r.URL.Query().Get("table"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := app.Outbox.OutboxEvents(ctx, status, table, limit)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"count": len(items),
			"items": items,
		})
	}
	app.Router.Get("/_rawgo/cdc/outbox", handleOutboxList)
	app.Router.Get("/api/cdc/outbox", handleOutboxList)

	handleRegisterEndpoint := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		var req registerWebhookEndpointRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		ep, err := app.Outbox.RegisterEndpoint(ctx, req.toEndpoint())
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusCreated, map[string]any{
			"endpoint": ep,
		})
	}
	app.Router.Post("/_rawgo/cdc/endpoints", handleRegisterEndpoint)
	app.Router.Post("/api/cdc/endpoints", handleRegisterEndpoint)

	handleListEndpoints := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		eps := app.Outbox.Endpoints(ctx)
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"count":     len(eps),
			"endpoints": eps,
		})
	}
	app.Router.Get("/_rawgo/cdc/endpoints", handleListEndpoints)
	app.Router.Get("/api/cdc/endpoints", handleListEndpoints)

	handleDeliveries := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		endpointID := strings.TrimSpace(r.URL.Query().Get("endpoint_id"))
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := app.Outbox.Deliveries(ctx, endpointID, status, limit)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"count":      len(items),
			"deliveries": items,
		})
	}
	app.Router.Get("/_rawgo/cdc/deliveries", handleDeliveries)
	app.Router.Get("/api/cdc/deliveries", handleDeliveries)

	handleDLQList := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		endpointID := strings.TrimSpace(r.URL.Query().Get("endpoint_id"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := app.Outbox.DeadLetters(ctx, endpointID, limit)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"count":        len(items),
			"dead_letters": items,
		})
	}
	app.Router.Get("/_rawgo/cdc/dlq", handleDLQList)
	app.Router.Get("/api/cdc/dlq", handleDLQList)

	handleDLQReplay := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			ctx = store.WithTenant(ctx, tid)
		}
		var req replayWebhookDLQRequest
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		res, err := app.executeWebhookDLQReplay(ctx, req)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, res)
	}
	app.Router.Post("/_rawgo/cdc/dlq/replay", handleDLQReplay)
	app.Router.Post("/api/cdc/dlq/replay", handleDLQReplay)
}

func (app *App) configureCDCOutboxUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil {
		return
	}

	// WebSocket routes
	srv.WS().On("cdc.status", func(c *rawunified.WSContext) error {
		return c.Reply(200, app.Outbox.Stats(c.Context()))
	})

	srv.WS().On("cdc.endpoint.register", func(c *rawunified.WSContext) error {
		var req registerWebhookEndpointRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ep, err := app.Outbox.RegisterEndpoint(c.Context(), req.toEndpoint())
		if err != nil {
			return c.ReplyError(400, "ENDPOINT_REGISTER_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"endpoint": ep})
	})

	srv.WS().On("cdc.outbox.list", func(c *rawunified.WSContext) error {
		var req struct {
			Status   string `json:"status,omitempty"`
			Table    string `json:"table,omitempty"`
			TenantID string `json:"tenant_id,omitempty"`
			Limit    int    `json:"limit,omitempty"`
		}
		_ = c.Bind(&req)
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.OutboxEvents(ctx, req.Status, req.Table, req.Limit)
		if err != nil {
			return c.ReplyError(400, "OUTBOX_LIST_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"count": len(items),
			"items": items,
		})
	})

	srv.WS().On("cdc.deliveries.list", func(c *rawunified.WSContext) error {
		var req struct {
			EndpointID string `json:"endpoint_id,omitempty"`
			Status     string `json:"status,omitempty"`
			TenantID   string `json:"tenant_id,omitempty"`
			Limit      int    `json:"limit,omitempty"`
		}
		_ = c.Bind(&req)
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.Deliveries(ctx, req.EndpointID, req.Status, req.Limit)
		if err != nil {
			return c.ReplyError(400, "DELIVERIES_LIST_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"count":      len(items),
			"deliveries": items,
		})
	})

	srv.WS().On("cdc.dlq.list", func(c *rawunified.WSContext) error {
		var req struct {
			EndpointID string `json:"endpoint_id,omitempty"`
			TenantID   string `json:"tenant_id,omitempty"`
			Limit      int    `json:"limit,omitempty"`
		}
		_ = c.Bind(&req)
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.DeadLetters(ctx, req.EndpointID, req.Limit)
		if err != nil {
			return c.ReplyError(400, "DLQ_LIST_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"count":        len(items),
			"dead_letters": items,
		})
	})

	srv.WS().On("cdc.dlq.replay", func(c *rawunified.WSContext) error {
		var req replayWebhookDLQRequest
		_ = c.Bind(&req)
		res, err := app.executeWebhookDLQReplay(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "DLQ_REPLAY_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("CDC.STATUS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, app.Outbox.Stats(c.Context()))
	})

	srv.TCP().Route("CDC.ENDPOINT.REGISTER", func(c *rawunified.TCPContext) error {
		var req registerWebhookEndpointRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ep, err := app.Outbox.RegisterEndpoint(c.Context(), req.toEndpoint())
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"endpoint": ep})
	})

	srv.TCP().Route("CDC.OUTBOX.LIST", func(c *rawunified.TCPContext) error {
		var req struct {
			Status   string `json:"status,omitempty"`
			Table    string `json:"table,omitempty"`
			TenantID string `json:"tenant_id,omitempty"`
			Limit    int    `json:"limit,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.OutboxEvents(ctx, req.Status, req.Table, req.Limit)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"count": len(items),
			"items": items,
		})
	})

	srv.TCP().Route("CDC.DELIVERIES.LIST", func(c *rawunified.TCPContext) error {
		var req struct {
			EndpointID string `json:"endpoint_id,omitempty"`
			Status     string `json:"status,omitempty"`
			TenantID   string `json:"tenant_id,omitempty"`
			Limit      int    `json:"limit,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.Deliveries(ctx, req.EndpointID, req.Status, req.Limit)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"count":      len(items),
			"deliveries": items,
		})
	})

	srv.TCP().Route("CDC.DLQ.LIST", func(c *rawunified.TCPContext) error {
		var req struct {
			EndpointID string `json:"endpoint_id,omitempty"`
			TenantID   string `json:"tenant_id,omitempty"`
			Limit      int    `json:"limit,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.DeadLetters(ctx, req.EndpointID, req.Limit)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"count":        len(items),
			"dead_letters": items,
		})
	})

	srv.TCP().Route("CDC.DLQ.REPLAY", func(c *rawunified.TCPContext) error {
		var req replayWebhookDLQRequest
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		res, err := app.executeWebhookDLQReplay(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("CDC.STATUS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		return c.ReplyJSON(rawunified.UDPStatusOK, app.Outbox.Stats(c.Context()))
	})

	srv.UDP().Route("CDC.OUTBOX.LIST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			Status   string `json:"status,omitempty"`
			Table    string `json:"table,omitempty"`
			TenantID string `json:"tenant_id,omitempty"`
			Limit    int    `json:"limit,omitempty"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.OutboxEvents(ctx, req.Status, req.Table, req.Limit)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"count": len(items),
			"items": items,
		})
	})

	srv.UDP().Route("CDC.DLQ.LIST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			EndpointID string `json:"endpoint_id,omitempty"`
			TenantID   string `json:"tenant_id,omitempty"`
			Limit      int    `json:"limit,omitempty"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		ctx := c.Context()
		if req.TenantID != "" {
			ctx = store.WithTenant(ctx, req.TenantID)
		}
		items, err := app.Outbox.DeadLetters(ctx, req.EndpointID, req.Limit)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"count":        len(items),
			"dead_letters": items,
		})
	})

	srv.UDP().Route("CDC.DLQ.REPLAY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req replayWebhookDLQRequest
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		res, err := app.executeWebhookDLQReplay(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
}
