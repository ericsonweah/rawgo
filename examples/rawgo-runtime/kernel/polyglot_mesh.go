package kernel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

// =============================================================================
// Runtime v3: Polyglot Event Mesh, Durable Job Queue & Compensating Sagas
// =============================================================================

// PolyglotEvent describes a cross-language pub/sub event flowing across Go, RawPress (php-fpm),
// RawPHP (RawGoBridge.php), and RawPy (rawgo_bridge.py) with linked W3C distributed trace context.
type PolyglotEvent struct {
	EventID     string            `json:"event_id,omitempty"`
	Topic       string            `json:"topic"`
	Source      string            `json:"source,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Payload     json.RawMessage   `json:"payload,omitempty"`
	PayloadRaw  string            `json:"payload_raw,omitempty"` // Optional base64 binary payload
	TimestampMs int64             `json:"timestamp_ms,omitempty"`
}

// PolyglotPublishReport summarizes cross-language fan-out for a published PolyglotEvent.
type PolyglotPublishReport struct {
	EventID             string   `json:"event_id"`
	Topic               string   `json:"topic"`
	TraceID             string   `json:"trace_id,omitempty"`
	GoDispatched        bool     `json:"go_dispatched"`
	DeliveredServices   []string `json:"delivered_services,omitempty"`
	GatewayPeersPushed  int      `json:"gateway_peers_pushed,omitempty"`
	FailedServiceErrors []string `json:"failed_service_errors,omitempty"`
}

// PolyglotJobRoute binds a durable queue job Type to a Go handler or a hosted polyglot service
// (ServiceModeBridgeV1, ServiceModeFastCGI, or ServiceModeHTTPWS).
type PolyglotJobRoute struct {
	JobType       string
	TargetService string
	Operation     string
	Idempotent    bool
	GoHandler     func(ctx context.Context, job queue.Job) error
}

// PolyglotJobRequest submits a durable cross-language background job into the runtime's *queue.Queue.
type PolyglotJobRequest struct {
	ID             string            `json:"id,omitempty"`
	Type           string            `json:"type"`
	Queue          string            `json:"queue,omitempty"`
	TenantID       string            `json:"tenant_id,omitempty"`
	ResourceKey    string            `json:"resource_key,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	DedupKey       string            `json:"dedup_key,omitempty"`
	Priority       int               `json:"priority,omitempty"`
	MaxAttempts    int               `json:"max_attempts,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Payload        json.RawMessage   `json:"payload,omitempty"`
}

// PolyglotSagaStepSpec defines one forward + optional reverse-compensating step in a cross-language saga.
type PolyglotSagaStepSpec struct {
	Name          string                 `json:"name"`
	Description   string                 `json:"description,omitempty"`
	TargetService string                 `json:"target_service,omitempty"`
	ForwardOp     string                 `json:"forward_op,omitempty"`
	CompensateOp  string                 `json:"compensate_op,omitempty"`
	Pivot         bool                   `json:"pivot,omitempty"`
	MaxRetries    int                    `json:"max_retries,omitempty"`
	ForwardGo     reconcile.SagaStepFunc `json:"-"`
	CompensateGo  reconcile.SagaStepFunc `json:"-"`
}

// PolyglotSagaSpec declares a multi-runtime compensating saga orchestrated by *reconcile.SagaOrchestrator.
type PolyglotSagaSpec struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Steps       []PolyglotSagaStepSpec `json:"steps"`
}

type polyglotMesh struct {
	bus      *event.Bus
	jobQueue *queue.Queue
	sagas    *reconcile.SagaOrchestrator

	subMu       sync.RWMutex
	serviceSubs map[string][]string // serviceName -> subscribed topic patterns

	routeMu   sync.RWMutex
	jobRoutes map[string]PolyglotJobRoute

	workerCtx    context.Context
	workerCancel context.CancelFunc
	started      atomic.Bool
	closed       atomic.Bool
}

func (k *Kernel) initPolyglotMesh(cfg KernelConfig) error {
	bus := event.NewBus(false)

	var walPath string
	if strings.TrimSpace(cfg.StateDir) != "" {
		walPath = filepath.Join(cfg.StateDir, "polyglot-queue", "jobs.wal")
	}
	jq, err := queue.New(queue.Options{
		StoragePath:       walPath,
		MaxPending:        2048,
		DefaultMaxRetries: 3,
		RetryBackoff:      25 * time.Millisecond,
		PollInterval:      15 * time.Millisecond,
		JobTimeout:        15 * time.Second,
	})
	if err != nil {
		_ = bus.Close(context.Background())
		return fmt.Errorf("kernel: polyglot queue init failed: %w", err)
	}

	sagaOrch := reconcile.NewSagaOrchestrator(reconcile.NewMemorySagaStore())
	wCtx, wCancel := context.WithCancel(context.Background())

	k.mesh = &polyglotMesh{
		bus:          bus,
		jobQueue:     jq,
		sagas:        sagaOrch,
		serviceSubs:  make(map[string][]string),
		jobRoutes:    make(map[string]PolyglotJobRoute),
		workerCtx:    wCtx,
		workerCancel: wCancel,
	}

	k.registerMeshHostServices()
	k.mountMeshHTTPRoutes()
	return nil
}

func (k *Kernel) startPolyglotMesh() {
	if k.mesh == nil || !k.mesh.started.CompareAndSwap(false, true) {
		return
	}
	k.mesh.jobQueue.StartWorkers(k.mesh.workerCtx, 4)
}

func (k *Kernel) shutdownPolyglotMesh(ctx context.Context) {
	if k.mesh == nil || !k.mesh.closed.CompareAndSwap(false, true) {
		return
	}
	if k.mesh.workerCancel != nil {
		k.mesh.workerCancel()
	}
	_ = k.mesh.jobQueue.Shutdown(ctx)
	_ = k.mesh.bus.Close(ctx)
}

// EventBus returns the underlying *event.Bus for native Go subscribers and typed topics.
func (k *Kernel) EventBus() *event.Bus {
	if k.mesh == nil {
		return nil
	}
	return k.mesh.bus
}

// JobQueue returns the underlying durable *queue.Queue.
func (k *Kernel) JobQueue() *queue.Queue {
	if k.mesh == nil {
		return nil
	}
	return k.mesh.jobQueue
}

// SagaOrchestrator returns the underlying *reconcile.SagaOrchestrator.
func (k *Kernel) SagaOrchestrator() *reconcile.SagaOrchestrator {
	if k.mesh == nil {
		return nil
	}
	return k.mesh.sagas
}

// HostKVGet reads a value from the shared polyglot host KV store (written by Go, PHP, or Python).
func (k *Kernel) HostKVGet(key string) (string, bool) {
	if k.enterprise == nil {
		return "", false
	}
	k.enterprise.kvMu.RLock()
	val, ok := k.enterprise.memKV[key]
	k.enterprise.kvMu.RUnlock()
	return val, ok
}

// SubscribeServiceEvents registers wildcard or exact topic patterns for a hosted service.
func (k *Kernel) SubscribeServiceEvents(serviceName string, topics []string) {
	if k.mesh == nil {
		return
	}
	cleanSvc := strings.ToLower(strings.TrimSpace(serviceName))
	if cleanSvc == "" {
		return
	}
	k.mesh.subMu.Lock()
	defer k.mesh.subMu.Unlock()
	cur := k.mesh.serviceSubs[cleanSvc]
	for _, raw := range topics {
		t := strings.TrimSpace(raw)
		if t != "" && !slices.Contains(cur, t) {
			cur = append(cur, t)
		}
	}
	k.mesh.serviceSubs[cleanSvc] = cur
}

func (k *Kernel) syncServiceMeshSubscriptions(ctx context.Context, gen *serviceGeneration) {
	if k.mesh == nil || gen == nil {
		return
	}
	if len(gen.spec.EventSubscriptions) > 0 {
		k.SubscribeServiceEvents(gen.spec.Name, gen.spec.EventSubscriptions)
	}
	// Pre-establish at least 1 persistent RBG1 connection per BridgeV1 worker/replica so workers
	// using $worker->onEvent(...) / @worker.on_event(...) immediately complete HELLO_ACK +
	// host.event.subscribe and are ready to receive asynchronous FrameEvent pushes!
	if gen.spec.Mode == ServiceModeBridgeV1 {
		dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if len(gen.replicas) > 0 {
			for _, rep := range gen.replicas {
				if p := rep.pool.Load(); p != nil {
					_ = p.EnsureConnected(dialCtx, 1)
				}
			}
		} else if gen.bridgePool != nil {
			_ = gen.bridgePool.EnsureConnected(dialCtx, 1)
		}
	}
}

func (k *Kernel) makeBridgeWorkerEventHandler(defaultServiceName string) bridge.EventHandler {
	return func(ctx context.Context, ev *bridge.EventMessage) {
		if ev == nil || k.mesh == nil || k.mesh.closed.Load() {
			return
		}
		src := strings.TrimSpace(ev.Source)
		if src == "" {
			src = defaultServiceName
		}
		headers := make(map[string]string, len(ev.Headers)+2)
		for hk, hv := range ev.Headers {
			headers[hk] = hv
		}
		if defaultServiceName != "" && headers["x-rawgo-origin-service"] == "" {
			headers["x-rawgo-origin-service"] = defaultServiceName
		}
		if ev.TraceID != "" && headers["traceparent"] == "" && headers["Traceparent"] == "" && len(ev.TraceID) == 32 {
			headers["traceparent"] = fmt.Sprintf("00-%s-%s-01", strings.ToLower(ev.TraceID), shortRandHex(8))
		}
		var rawJSON json.RawMessage
		if len(ev.Payload) > 0 {
			if json.Valid(ev.Payload) {
				rawJSON = append(json.RawMessage(nil), ev.Payload...)
			} else {
				marshaled, _ := json.Marshal(string(ev.Payload))
				rawJSON = marshaled
			}
		}
		_, _ = k.PublishPolyglotEvent(ctx, PolyglotEvent{
			EventID:     ev.EventID,
			Topic:       ev.Topic,
			Source:      src,
			TraceID:     ev.TraceID,
			ContentType: ev.ContentType,
			Headers:     headers,
			Payload:     rawJSON,
			TimestampMs: ev.TimestampMs,
		})
	}
}

func (k *Kernel) ingestHTTPResponseEventHeader(rawHeaderJSON []byte) {
	if len(rawHeaderJSON) == 0 || k.mesh == nil || k.mesh.closed.Load() {
		return
	}
	var ev PolyglotEvent
	if err := json.Unmarshal(rawHeaderJSON, &ev); err != nil || strings.TrimSpace(ev.Topic) == "" {
		return
	}
	go func(pe PolyglotEvent) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = k.PublishPolyglotEvent(ctx, pe)
	}(ev)
}

func resolvePolyglotPayloadBytes(ev PolyglotEvent) ([]byte, string) {
	ctype := strings.TrimSpace(ev.ContentType)
	if ctype == "" {
		ctype = "application/json"
	}
	if ev.PayloadRaw != "" {
		if dec, err := base64.StdEncoding.DecodeString(ev.PayloadRaw); err == nil {
			return dec, ctype
		}
	}
	if len(ev.Payload) > 0 {
		return ev.Payload, ctype
	}
	return []byte(`{}`), ctype
}

// PublishPolyglotEvent fans an event out across Go (*event.Bus), subscribed RBG1 worker pools
// (PHP RawGoBridge.php & Python rawgo_bridge.py via binary FrameEvent = 0x0C), FastCGI/HTTP
// webhook subscribers (RawPress php-fpm), and connected RBG1 gateway peers under one W3C trace!
func (k *Kernel) PublishPolyglotEvent(ctx context.Context, ev PolyglotEvent) (PolyglotPublishReport, error) {
	if k.mesh == nil || k.mesh.closed.Load() {
		return PolyglotPublishReport{}, ErrKernelClosed
	}
	topic := strings.TrimSpace(ev.Topic)
	if topic == "" {
		return PolyglotPublishReport{}, event.ErrInvalidEventName
	}
	if ev.EventID == "" {
		ev.EventID = "evt-" + shortRandHex(8)
	}
	if ev.TimestampMs == 0 {
		ev.TimestampMs = time.Now().UnixMilli()
	}
	if ev.Headers == nil {
		ev.Headers = make(map[string]string, 2)
	}

	var traceID string
	var spanID string
	if k.enterprise != nil && k.enterprise.tracer != nil {
		ctx, _ = telemetry.Extract(ctx, telemetry.MapCarrier(ev.Headers))
		var span *telemetry.Span
		ctx, span = k.enterprise.tracer.Start(
			ctx,
			"mesh.event.fanout."+topic,
			telemetry.WithServiceName("rawgo-polyglot-mesh"),
			telemetry.WithSpanKind("PRODUCER"),
			telemetry.WithTransport("polyglot-event"),
			telemetry.WithOperation(topic),
			telemetry.WithAttributes(map[string]any{
				"event.id":     ev.EventID,
				"event.topic":  topic,
				"event.source": ev.Source,
			}),
		)
		defer span.End()
		telemetry.Inject(ctx, telemetry.MapCarrier(ev.Headers))
		traceID = span.SpanContext().TraceID
		spanID = span.SpanContext().SpanID
	}
	if traceID == "" {
		traceID = ev.TraceID
	}

	payloadBytes, contentType := resolvePolyglotPayloadBytes(ev)
	report := PolyglotPublishReport{
		EventID: ev.EventID,
		Topic:   topic,
		TraceID: traceID,
	}

	// 1. Dispatch synchronously onto the in-process Go *event.Bus.
	meta := map[string]any{
		"source":       ev.Source,
		"content_type": contentType,
		"timestamp_ms": ev.TimestampMs,
		"headers":      ev.Headers,
	}
	if err := k.mesh.bus.Publish(ctx, event.Event{
		ID:       ev.EventID,
		Name:     topic,
		Source:   ev.Source,
		TraceID:  traceID,
		SpanID:   spanID,
		Payload:  payloadBytes,
		Metadata: meta,
	}); err == nil {
		report.GoDispatched = true
	}

	// 2. Snapshot matching hosted service subscribers (deduplicated per service, skipping self-echo unless requested).
	echoSelf := strings.EqualFold(ev.Headers["x-rawgo-echo-self"], "true")
	srcLower := strings.ToLower(strings.TrimSpace(ev.Source))
	originSvc := strings.ToLower(strings.TrimSpace(ev.Headers["x-rawgo-origin-service"]))

	k.mesh.subMu.RLock()
	var matchedServices []string
	for svcName, patterns := range k.mesh.serviceSubs {
		if !echoSelf && ((srcLower != "" && svcName == srcLower) || (originSvc != "" && svcName == originSvc)) {
			continue
		}
		for _, pat := range patterns {
			if event.MatchesTopic(pat, topic) {
				matchedServices = append(matchedServices, svcName)
				break
			}
		}
	}
	k.mesh.subMu.RUnlock()
	slices.Sort(matchedServices)

	wireMsg := bridge.EventMessage{
		EventID:     ev.EventID,
		Topic:       topic,
		Source:      ev.Source,
		TraceID:     traceID,
		TimestampMs: ev.TimestampMs,
		ContentType: contentType,
		Headers:     ev.Headers,
		Payload:     payloadBytes,
	}

	// 3. Deliver to each matched polyglot service via its native transport (FrameEvent or HTTP/FastCGI webhook).
	for _, svcName := range matchedServices {
		if err := k.deliverEventToHostedService(ctx, svcName, wireMsg); err != nil {
			report.FailedServiceErrors = append(report.FailedServiceErrors, fmt.Sprintf("%s: %v", svcName, err))
		} else {
			report.DeliveredServices = append(report.DeliveredServices, svcName)
		}
	}

	// 4. Broadcast to any external RBG1 gateway peers that negotiated CapEventPush.
	if k.rbg1Gateway != nil && srcLower != "rbg1-gateway-peer" {
		if n, _ := k.rbg1Gateway.BroadcastEvent(ctx, wireMsg); n > 0 {
			report.GatewayPeersPushed = n
		}
	}

	return report, nil
}

func (k *Kernel) deliverEventToHostedService(ctx context.Context, svcName string, msg bridge.EventMessage) error {
	k.mu.RLock()
	gen := k.services[svcName]
	k.mu.RUnlock()
	if gen == nil || gen.stopped.Load() || !gen.ready.Load() {
		return fmt.Errorf("%w: %q", ErrServiceUnavailable, svcName)
	}

	switch gen.spec.Mode {
	case ServiceModeBridgeV1:
		broadcastAll := strings.EqualFold(msg.Headers["x-rawgo-fanout"], "broadcast")
		if len(gen.replicas) > 0 {
			if broadcastAll {
				delivered := 0
				var firstErr error
				for _, rep := range gen.replicas {
					if rep == nil || rep.stopped.Load() {
						continue
					}
					if p := rep.pool.Load(); p != nil {
						if err := p.PublishEvent(ctx, msg); err != nil {
							if firstErr == nil {
								firstErr = err
							}
						} else {
							delivered++
						}
					}
				}
				if delivered == 0 && firstErr != nil {
					return firstErr
				}
				return nil
			}
			idx := int((gen.rrSeq.Add(1) - 1) % uint64(len(gen.replicas)))
			var lastErr error
			for off := 0; off < len(gen.replicas); off++ {
				rep := gen.replicas[(idx+off)%len(gen.replicas)]
				if rep != nil && !rep.stopped.Load() {
					if p := rep.pool.Load(); p != nil {
						pErr := p.PublishEvent(ctx, msg)
						if pErr == nil {
							return nil
						}
						lastErr = pErr
						if isBeforeWriteUnavailable(pErr) {
							continue
						}
						return pErr
					}
				}
			}
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("%w: %q", ErrServiceUnavailable, svcName)
		}
		if gen.bridgePool == nil {
			return fmt.Errorf("%w: %q", ErrServiceUnavailable, svcName)
		}
		return gen.bridgePool.PublishEvent(ctx, msg)

	case ServiceModeFastCGI, ServiceModeHTTPWS, ServiceModeNativeGo:
		webhookPath := strings.TrimSpace(gen.spec.EventWebhookPath)
		if webhookPath == "" {
			webhookPath = strings.TrimRight(gen.spec.HTTPRoutePrefix, "/") + "/_events"
		}
		envelope, _ := json.Marshal(map[string]any{
			"event_id":     msg.EventID,
			"topic":        msg.Topic,
			"source":       msg.Source,
			"trace_id":     msg.TraceID,
			"timestamp_ms": msg.TimestampMs,
			"headers":      msg.Headers,
			"payload":      json.RawMessage(validJSONOrString(msg.Payload)),
		})
		hdrs := map[string]string{
			"Content-Type":         "application/json",
			"X-RawGo-Event-ID":     msg.EventID,
			"X-RawGo-Event-Topic":  msg.Topic,
			"X-RawGo-Event-Source": msg.Source,
		}
		for hk, hv := range msg.Headers {
			hdrs[hk] = hv
		}
		status, _, uncertain, err := k.invokeInternalServiceHTTP(ctx, http.MethodPost, webhookPath, envelope, hdrs)
		if err != nil {
			return err
		}
		if uncertain || status >= 400 {
			return fmt.Errorf("webhook %s returned HTTP %d (uncertain=%v)", webhookPath, status, uncertain)
		}
		return nil

	default:
		return fmt.Errorf("service %q mode %q does not support event delivery", svcName, gen.spec.Mode)
	}
}

func validJSONOrString(b []byte) []byte {
	if len(b) == 0 {
		return []byte(`{}`)
	}
	if json.Valid(b) {
		return b
	}
	enc, _ := json.Marshal(string(b))
	return enc
}

// =============================================================================
// Durable Cross-Language Job Queue (WAL + Uncertain-Outcome Non-Replay Safety)
// =============================================================================

// RegisterPolyglotJobRoute binds a durable job Type to either an in-process Go handler or a
// cross-language service operation (RawPHP RBG1, RawPy RBG1, or RawPress php-fpm FastCGI/HTTP).
// For non-idempotent routes (Idempotent == false), an upstream disconnect after bytes enter the
// socket (StageDispatchedUncertain) leaves EffectInFlight recorded in the WAL and transitions the
// job deterministically to queue.StatusUncertain with ZERO silent replay.
func (k *Kernel) RegisterPolyglotJobRoute(route PolyglotJobRoute) error {
	if k.mesh == nil {
		return ErrKernelClosed
	}
	jType := strings.TrimSpace(route.JobType)
	if jType == "" {
		return errors.New("kernel: PolyglotJobRoute.JobType is required")
	}
	if route.GoHandler == nil && (strings.TrimSpace(route.TargetService) == "" || strings.TrimSpace(route.Operation) == "") {
		return errors.New("kernel: PolyglotJobRoute requires GoHandler or both TargetService and Operation")
	}

	k.mesh.routeMu.Lock()
	k.mesh.jobRoutes[jType] = route
	k.mesh.routeMu.Unlock()

	k.mesh.jobQueue.Register(jType, func(ctx context.Context, job queue.Job) error {
		return k.executePolyglotJob(ctx, route, job)
	})
	return nil
}

// RegisterPolyglotJobReconciler registers an external-state ReconcileFunc to resolve StatusUncertain jobs.
func (k *Kernel) RegisterPolyglotJobReconciler(jobType string, fn queue.ReconcileFunc) {
	if k.mesh == nil || fn == nil {
		return
	}
	k.mesh.jobQueue.RegisterReconciler(jobType, fn)
}

func (k *Kernel) executePolyglotJob(ctx context.Context, route PolyglotJobRoute, job queue.Job) error {
	hdrs := make(map[string]string, 4)
	if tp := job.Metadata["traceparent"]; tp != "" {
		hdrs["traceparent"] = tp
	}
	if k.enterprise != nil && k.enterprise.tracer != nil {
		ctx, _ = telemetry.Extract(ctx, telemetry.MapCarrier(hdrs))
		var span *telemetry.Span
		ctx, span = k.enterprise.tracer.Start(
			ctx,
			"queue.job."+job.Type,
			telemetry.WithServiceName("rawgo-polyglot-queue"),
			telemetry.WithSpanKind("CONSUMER"),
			telemetry.WithTransport("queue"),
			telemetry.WithOperation(job.Type),
			telemetry.WithAttributes(map[string]any{
				"job.id":             job.ID,
				"job.attempt":        job.Attempts,
				"job.target_service": route.TargetService,
				"job.idempotent":     route.Idempotent,
			}),
		)
		defer span.End()
		telemetry.Inject(ctx, telemetry.MapCarrier(hdrs))
	}

	if route.GoHandler != nil {
		return route.GoHandler(ctx, job)
	}

	svcName := strings.ToLower(strings.TrimSpace(route.TargetService))
	k.mu.RLock()
	gen := k.services[svcName]
	k.mu.RUnlock()
	if gen == nil {
		return fmt.Errorf("%w: %q", ErrServiceNotFound, svcName)
	}

	idemKey := job.IdempotencyKey
	if idemKey == "" {
		idemKey = "job-idem-" + job.ID
	}
	hdrs["x-rawgo-job-id"] = job.ID
	hdrs["x-rawgo-idempotency-key"] = idemKey

	effectKey := fmt.Sprintf("polyglot:%s:%s", svcName, job.ID)
	if !route.Idempotent {
		if err := queue.BeginExternalEffect(ctx, effectKey, "dispatch "+route.Operation+" to "+svcName, map[string]string{
			"service":   svcName,
			"operation": route.Operation,
		}); err != nil {
			return err
		}
	}

	envelope, _ := json.Marshal(map[string]any{
		"job_id":          job.ID,
		"job_type":        job.Type,
		"attempt":         job.Attempts,
		"idempotency_key": idemKey,
		"metadata":        job.Metadata,
		"payload":         json.RawMessage(validJSONOrString(job.Data)),
	})

	switch gen.spec.Mode {
	case ServiceModeBridgeV1:
		resp, callErr := k.CallBridge(ctx, svcName, bridge.CallRequest{
			Operation:   route.Operation,
			ContentType: "application/json",
			Payload:     envelope,
			Headers:     hdrs,
			Idempotent:  route.Idempotent,
		})
		if callErr != nil {
			if bridge.IsUncertainOutcome(callErr) && !route.Idempotent {
				// Leave EffectInFlight durably persisted on disk and surface ErrUncertainOutcome so
				// rawgo-queue transitions this job to StatusUncertain with ZERO silent replay!
				return fmt.Errorf("%w: %v", queue.ErrUncertainOutcome, callErr)
			}
			if !route.Idempotent {
				_ = queue.AbortExternalEffect(ctx, effectKey, callErr.Error())
			}
			return callErr
		}
		if !route.Idempotent {
			if cErr := queue.CompleteExternalEffect(ctx, effectKey, fmt.Sprintf("rbg1:%d", resp.CorrelationID), nil); cErr != nil {
				return cErr
			}
		}
		return nil

	case ServiceModeFastCGI, ServiceModeHTTPWS, ServiceModeNativeGo:
		hdrs["Content-Type"] = "application/json"
		status, body, uncertain, httpErr := k.invokeInternalServiceHTTP(ctx, http.MethodPost, route.Operation, envelope, hdrs)
		if uncertain && !route.Idempotent {
			return fmt.Errorf("%w: upstream %s disconnected mid-flight (HTTP %d)", queue.ErrUncertainOutcome, svcName, status)
		}
		if httpErr != nil || status >= 500 {
			reason := fmt.Sprintf("HTTP %d: %s", status, strings.TrimSpace(string(body)))
			if httpErr != nil {
				reason = httpErr.Error()
			}
			if !route.Idempotent {
				_ = queue.AbortExternalEffect(ctx, effectKey, reason)
			}
			return errors.New(reason)
		}
		if status >= 400 {
			reason := fmt.Sprintf("permanent HTTP %d: %s", status, strings.TrimSpace(string(body)))
			if !route.Idempotent {
				_ = queue.AbortExternalEffect(ctx, effectKey, reason)
			}
			return queue.PermanentError(errors.New(reason))
		}
		if !route.Idempotent {
			if cErr := queue.CompleteExternalEffect(ctx, effectKey, fmt.Sprintf("http:%d", status), nil); cErr != nil {
				return cErr
			}
		}
		return nil

	default:
		if !route.Idempotent {
			_ = queue.AbortExternalEffect(ctx, effectKey, "unsupported_service_mode")
		}
		return queue.PermanentError(fmt.Errorf("unsupported job target service mode %q", gen.spec.Mode))
	}
}

// EnqueuePolyglotJob submits a durable cross-language job into *queue.Queue, propagating active W3C trace context.
func (k *Kernel) EnqueuePolyglotJob(ctx context.Context, req PolyglotJobRequest) (queue.Job, error) {
	if k.mesh == nil || k.mesh.closed.Load() {
		return queue.Job{}, ErrKernelClosed
	}
	meta := make(map[string]string, len(req.Metadata)+1)
	for mk, mv := range req.Metadata {
		meta[mk] = mv
	}
	if k.enterprise != nil && k.enterprise.tracer != nil && meta["traceparent"] == "" {
		telemetry.Inject(ctx, telemetry.MapCarrier(meta))
	}
	dataBytes := req.Payload
	if len(dataBytes) == 0 {
		dataBytes = json.RawMessage(`{}`)
	}
	return k.mesh.jobQueue.Enqueue(ctx, queue.Job{
		ID:             req.ID,
		Type:           strings.TrimSpace(req.Type),
		Queue:          req.Queue,
		TenantID:       req.TenantID,
		ResourceKey:    req.ResourceKey,
		IdempotencyKey: req.IdempotencyKey,
		DedupKey:       req.DedupKey,
		Priority:       req.Priority,
		MaxAttempts:    req.MaxAttempts,
		Metadata:       meta,
		Data:           dataBytes,
	})
}

// GetPolyglotJob returns a point-in-time snapshot of a durable polyglot job by ID.
func (k *Kernel) GetPolyglotJob(jobID string) (queue.Job, bool) {
	if k.mesh == nil {
		return queue.Job{}, false
	}
	return k.mesh.jobQueue.Get(strings.TrimSpace(jobID))
}

// CancelPolyglotJob requests cooperative cancellation of a pending or running polyglot job.
func (k *Kernel) CancelPolyglotJob(ctx context.Context, jobID, reason string) error {
	if k.mesh == nil {
		return ErrKernelClosed
	}
	return k.mesh.jobQueue.CancelJobWithReason(ctx, strings.TrimSpace(jobID), reason)
}

// =============================================================================
// Cross-Language Compensating Saga Orchestrator (*reconcile.SagaOrchestrator)
// =============================================================================

// RegisterPolyglotSaga compiles and registers a declarative multi-runtime compensating saga
// spanning Go, RawPress (php-fpm), RawPHP (RawGoBridge.php), and RawPy (rawgo_bridge.py).
func (k *Kernel) RegisterPolyglotSaga(spec PolyglotSagaSpec) error {
	if k.mesh == nil {
		return ErrKernelClosed
	}
	def := reconcile.NewSaga(spec.Name).WithDescription(spec.Description)
	for _, st := range spec.Steps {
		stepCopy := st
		fwd := stepCopy.ForwardGo
		if fwd == nil {
			fwd = k.makePolyglotSagaStepFunc(spec.Name, stepCopy.TargetService, stepCopy.ForwardOp)
		}
		var comp reconcile.SagaStepFunc
		if stepCopy.CompensateGo != nil {
			comp = stepCopy.CompensateGo
		} else if strings.TrimSpace(stepCopy.CompensateOp) != "" {
			comp = k.makePolyglotSagaStepFunc(spec.Name, stepCopy.TargetService, stepCopy.CompensateOp)
		}
		def.AddStep(reconcile.SagaStep{
			Name:       stepCopy.Name,
			Description: stepCopy.Description,
			Pivot:      stepCopy.Pivot,
			MaxRetries: stepCopy.MaxRetries,
			Forward:    fwd,
			Compensate: comp,
		})
	}
	return k.mesh.sagas.RegisterSaga(def)
}

func (k *Kernel) makePolyglotSagaStepFunc(sagaName, targetService, op string) reconcile.SagaStepFunc {
	cleanSvc := strings.ToLower(strings.TrimSpace(targetService))
	cleanOp := strings.TrimSpace(op)
	return func(ctx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
		if cleanSvc == "" || cleanOp == "" {
			return nil, fmt.Errorf("saga %q step %q missing target service or operation", sagaName, sc.StepName)
		}
		hdrs := map[string]string{
			"x-rawgo-saga-id":         sc.SagaID,
			"x-rawgo-saga-step":       sc.StepName,
			"x-rawgo-saga-phase":      sc.Phase,
			"x-rawgo-idempotency-key": sc.IdempotencyKey,
		}
		if k.enterprise != nil && k.enterprise.tracer != nil {
			var span *telemetry.Span
			ctx, span = k.enterprise.tracer.Start(
				ctx,
				fmt.Sprintf("saga.%s.%s.%s", sagaName, sc.Phase, sc.StepName),
				telemetry.WithServiceName("rawgo-saga-orchestrator"),
				telemetry.WithSpanKind("CLIENT"),
				telemetry.WithTransport("saga"),
				telemetry.WithOperation(cleanOp),
				telemetry.WithAttributes(map[string]any{
					"saga.id":      sc.SagaID,
					"saga.name":    sagaName,
					"saga.step":    sc.StepName,
					"saga.phase":   sc.Phase,
					"saga.service": cleanSvc,
				}),
			)
			defer span.End()
			telemetry.Inject(ctx, telemetry.MapCarrier(hdrs))
		}

		payloadBytes, _ := json.Marshal(map[string]any{
			"saga_id":         sc.SagaID,
			"saga_name":       sc.SagaName,
			"step_name":       sc.StepName,
			"step_index":      sc.StepIndex,
			"phase":           sc.Phase,
			"attempt":         sc.Attempt,
			"idempotency_key": sc.IdempotencyKey,
			"input":           sc.Input,
			"state":           sc.State,
			"step_outputs":    sc.StepOutputs,
		})

		k.mu.RLock()
		gen := k.services[cleanSvc]
		k.mu.RUnlock()
		if gen == nil {
			return nil, fmt.Errorf("%w: %q", ErrServiceNotFound, cleanSvc)
		}

		var rawOut []byte
		switch gen.spec.Mode {
		case ServiceModeBridgeV1:
			resp, err := k.CallBridge(ctx, cleanSvc, bridge.CallRequest{
				Operation:   cleanOp,
				ContentType: "application/json",
				Payload:     payloadBytes,
				Headers:     hdrs,
				Idempotent:  true,
			})
			if err != nil {
				return nil, err
			}
			if resp.Status >= 400 {
				return nil, fmt.Errorf("saga step %q (%s:%s) failed with status %d: %s", sc.StepName, cleanSvc, cleanOp, resp.Status, strings.TrimSpace(string(resp.Payload)))
			}
			rawOut = resp.Payload

		case ServiceModeFastCGI, ServiceModeHTTPWS, ServiceModeNativeGo:
			hdrs["Content-Type"] = "application/json"
			status, body, _, err := k.invokeInternalServiceHTTP(ctx, http.MethodPost, cleanOp, payloadBytes, hdrs)
			if err != nil {
				return nil, err
			}
			if status >= 400 {
				return nil, fmt.Errorf("saga step %q (%s %s) failed with HTTP %d: %s", sc.StepName, cleanSvc, cleanOp, status, strings.TrimSpace(string(body)))
			}
			rawOut = body

		default:
			return nil, fmt.Errorf("unsupported saga target service mode %q", gen.spec.Mode)
		}

		outMap := make(map[string]any)
		if len(rawOut) > 0 {
			_ = json.Unmarshal(rawOut, &outMap)
		}
		for mk, mv := range outMap {
			sc.Set(mk, mv)
		}
		return outMap, nil
	}
}

// ExecutePolyglotSaga runs a registered multi-language saga with full W3C trace linking and
// automatic reverse-order cross-language compensation on pre-pivot step failure.
func (k *Kernel) ExecutePolyglotSaga(
	ctx context.Context,
	sagaName string,
	input map[string]any,
	opts ...reconcile.SagaExecuteOption,
) (reconcile.SagaExecution, error) {
	if k.mesh == nil || k.mesh.closed.Load() {
		return reconcile.SagaExecution{}, ErrKernelClosed
	}
	if k.enterprise != nil && k.enterprise.tracer != nil {
		var span *telemetry.Span
		ctx, span = k.enterprise.tracer.Start(
			ctx,
			"saga.execute."+strings.TrimSpace(sagaName),
			telemetry.WithServiceName("rawgo-saga-orchestrator"),
			telemetry.WithSpanKind("INTERNAL"),
			telemetry.WithOperation(sagaName),
		)
		defer span.End()
		opts = append(opts, reconcile.WithSagaCorrelationID(span.SpanContext().TraceID))
		exec, err := k.mesh.sagas.Execute(ctx, sagaName, input, opts...)
		span.SetAttribute("saga.id", exec.SagaID)
		span.SetAttribute("saga.status", string(exec.Status))
		if err != nil {
			span.RecordError(err)
			span.SetStatus("ERROR", err.Error())
		} else {
			span.SetStatus("OK", "")
		}
		return exec, err
	}
	return k.mesh.sagas.Execute(ctx, sagaName, input, opts...)
}

// GetPolyglotSaga loads a saga execution record by ID.
func (k *Kernel) GetPolyglotSaga(ctx context.Context, sagaID string) (reconcile.SagaExecution, bool, error) {
	if k.mesh == nil {
		return reconcile.SagaExecution{}, false, ErrKernelClosed
	}
	return k.mesh.sagas.GetExecution(ctx, sagaID)
}

// =============================================================================
// Internal In-Process HTTP Dispatcher & Mesh Host / HTTP Control Endpoints
// =============================================================================

type bufferedHTTPResponse struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func newBufferedHTTPResponse() *bufferedHTTPResponse {
	return &bufferedHTTPResponse{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (w *bufferedHTTPResponse) Header() http.Header { return w.header }

func (w *bufferedHTTPResponse) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
}

func (w *bufferedHTTPResponse) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(p)
}

func (w *bufferedHTTPResponse) Flush() {}

func (k *Kernel) invokeInternalServiceHTTP(
	ctx context.Context,
	method string,
	rawPath string,
	body []byte,
	headers map[string]string,
) (status int, respBody []byte, uncertain bool, err error) {
	parsedURL, uErr := url.Parse(rawPath)
	if uErr != nil {
		return 0, nil, false, uErr
	}
	req, rErr := http.NewRequestWithContext(ctx, method, "http://127.0.0.1"+parsedURL.RequestURI(), bytes.NewReader(body))
	if rErr != nil {
		return 0, nil, false, rErr
	}
	req.RemoteAddr = "127.0.0.1:0"
	for hk, hv := range headers {
		req.Header.Set(hk, hv)
	}
	rec := newBufferedHTTPResponse()
	k.dispatchDynamicHTTPAfterWAF(rec, req)
	uncertain = rec.header.Get("X-RawGo-Bridge-Uncertain") == "true"
	return rec.status, rec.body.Bytes(), uncertain, nil
}

func (k *Kernel) registerMeshHostServices() {
	// 1. host.event.subscribe — dynamic topic registration for PHP/Python SDK workers.
	k.RegisterHostService("host.event.subscribe", func(_ context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			Service string   `json:"service"`
			Topics  []string `json:"topics"`
		}
		if err := json.Unmarshal(call.Payload, &req); err != nil {
			return nil, err
		}
		targetSvc := strings.ToLower(strings.TrimSpace(req.Service))
		if callerSvc := strings.ToLower(strings.TrimSpace(call.Headers["x-rawgo-caller-service"])); callerSvc != "" {
			targetSvc = callerSvc
		}
		k.SubscribeServiceEvents(targetSvc, req.Topics)
		out, _ := json.Marshal(map[string]any{"ok": true, "service": targetSvc, "topics": req.Topics})
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: out}, nil
	})

	// 2. host.event.publish — cross-language event publication RPC fallback.
	k.RegisterHostService("host.event.publish", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var ev PolyglotEvent
		if err := json.Unmarshal(call.Payload, &ev); err != nil {
			return nil, err
		}
		if ev.Headers == nil {
			ev.Headers = make(map[string]string)
		}
		for hk, hv := range call.Headers {
			if _, exists := ev.Headers[hk]; !exists {
				ev.Headers[hk] = hv
			}
		}
		if callerSvc := strings.TrimSpace(call.Headers["x-rawgo-caller-service"]); callerSvc != "" && ev.Headers["x-rawgo-origin-service"] == "" {
			ev.Headers["x-rawgo-origin-service"] = callerSvc
		}
		rep, err := k.PublishPolyglotEvent(ctx, ev)
		if err != nil {
			return nil, err
		}
		out, _ := json.Marshal(rep)
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: out}, nil
	})

	// 3. host.queue.enqueue — durable cross-language job submission from PHP/Python workers.
	k.RegisterHostService("host.queue.enqueue", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req PolyglotJobRequest
		if err := json.Unmarshal(call.Payload, &req); err != nil {
			return nil, err
		}
		if req.Metadata == nil {
			req.Metadata = make(map[string]string)
		}
		if tp := call.Headers["traceparent"]; tp != "" && req.Metadata["traceparent"] == "" {
			req.Metadata["traceparent"] = tp
		}
		job, err := k.EnqueuePolyglotJob(ctx, req)
		if err != nil {
			return nil, err
		}
		out, _ := json.Marshal(job)
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: out}, nil
	})

	// 4. host.queue.status — durable job status lookup from PHP/Python workers.
	k.RegisterHostService("host.queue.status", func(_ context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		job, ok := k.GetPolyglotJob(req.ID)
		if !ok {
			return &bridge.CallResponse{Status: 404, ContentType: "application/json", Payload: []byte(`{"found":false}`)}, nil
		}
		out, _ := json.Marshal(map[string]any{"found": true, "job": job})
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: out}, nil
	})

	// 5. host.queue.cancel — cooperative cross-language job cancellation.
	k.RegisterHostService("host.queue.cancel", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		if err := k.CancelPolyglotJob(ctx, req.ID, req.Reason); err != nil {
			return nil, err
		}
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: []byte(`{"ok":true}`)}, nil
	})

	// 6. host.saga.execute — execute compensating cross-language saga from PHP/Python workers.
	k.RegisterHostService("host.saga.execute", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			SagaID string         `json:"saga_id"`
			Saga   string         `json:"saga"`
			Input  map[string]any `json:"input"`
		}
		if err := json.Unmarshal(call.Payload, &req); err != nil {
			return nil, err
		}
		var opts []reconcile.SagaExecuteOption
		if req.SagaID != "" {
			opts = append(opts, reconcile.WithSagaID(req.SagaID))
		}
		exec, execErr := k.ExecutePolyglotSaga(ctx, req.Saga, req.Input, opts...)
		// Even when a saga fails and compensates (exec.Status == "compensated"), return the
		// complete SagaExecution payload so callers can inspect step compensation status!
		status := 200
		if execErr != nil && exec.SagaID == "" {
			return nil, execErr
		}
		if execErr != nil {
			status = 409
		}
		out, _ := json.Marshal(exec)
		return &bridge.CallResponse{Status: status, ContentType: "application/json", Payload: out}, nil
	})

	// 7. host.saga.status — query saga execution state.
	k.RegisterHostService("host.saga.status", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			SagaID string `json:"saga_id"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		exec, ok, err := k.GetPolyglotSaga(ctx, req.SagaID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &bridge.CallResponse{Status: 404, ContentType: "application/json", Payload: []byte(`{"found":false}`)}, nil
		}
		out, _ := json.Marshal(exec)
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: out}, nil
	})
}

func (k *Kernel) mountMeshHTTPRoutes() {
	router := k.unifiedSrv.HTTP()

	router.Post("/_runtime/mesh/events/publish", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
		if err != nil {
			http.Error(w, `{"error":"read_failed"}`, http.StatusBadRequest)
			return
		}
		var ev PolyglotEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			http.Error(w, `{"error":"invalid_json"}`, http.StatusBadRequest)
			return
		}
		if ev.Headers == nil {
			ev.Headers = make(map[string]string)
		}
		if tp := r.Header.Get("Traceparent"); tp != "" && ev.Headers["traceparent"] == "" {
			ev.Headers["traceparent"] = tp
		}
		ctx := r.Context()
		if k.enterprise != nil && k.enterprise.tracer != nil {
			ctx, _ = telemetry.Extract(ctx, telemetry.HTTPCarrier(r.Header))
		}
		rep, pubErr := k.PublishPolyglotEvent(ctx, ev)
		if pubErr != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, pubErr.Error()), http.StatusBadRequest)
			return
		}
		if rep.TraceID != "" {
			w.Header().Set("X-Trace-ID", rep.TraceID)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	router.Post("/_runtime/mesh/jobs/enqueue", func(w http.ResponseWriter, r *http.Request) {
		var req PolyglotJobRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid_json"}`, http.StatusBadRequest)
			return
		}
		ctx := r.Context()
		if k.enterprise != nil && k.enterprise.tracer != nil {
			ctx, _ = telemetry.Extract(ctx, telemetry.HTTPCarrier(r.Header))
		}
		job, err := k.EnqueuePolyglotJob(ctx, req)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(job)
	})

	router.Get("/_runtime/mesh/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/_runtime/mesh/jobs/")
		job, ok := k.GetPolyglotJob(id)
		if !ok {
			http.Error(w, `{"error":"job_not_found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(job)
	})

	router.Post("/_runtime/mesh/sagas/execute", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SagaID string         `json:"saga_id"`
			Saga   string         `json:"saga"`
			Input  map[string]any `json:"input"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid_json"}`, http.StatusBadRequest)
			return
		}
		ctx := r.Context()
		if k.enterprise != nil && k.enterprise.tracer != nil {
			ctx, _ = telemetry.Extract(ctx, telemetry.HTTPCarrier(r.Header))
		}
		var opts []reconcile.SagaExecuteOption
		if req.SagaID != "" {
			opts = append(opts, reconcile.WithSagaID(req.SagaID))
		}
		exec, execErr := k.ExecutePolyglotSaga(ctx, req.Saga, req.Input, opts...)
		if execErr != nil && exec.SagaID == "" {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, execErr.Error()), http.StatusBadRequest)
			return
		}
		if exec.CorrelationID != "" {
			w.Header().Set("X-Trace-ID", exec.CorrelationID)
		}
		w.Header().Set("Content-Type", "application/json")
		if execErr != nil {
			w.WriteHeader(http.StatusConflict)
		}
		_ = json.NewEncoder(w).Encode(exec)
	})
}
