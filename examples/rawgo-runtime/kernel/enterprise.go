package kernel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// CanaryPolicy governs weighted canary traffic splitting and automatic SLO-based rollback.
type CanaryPolicy struct {
	// InitialWeightBps sets initial canary traffic share in basis points (0..10000; 1000 = 10%).
	InitialWeightBps int `json:"initial_weight_bps"`
	// MaxErrorRate triggers automatic rollback when canary error ratio >= MaxErrorRate
	// once at least MinSampleCalls have completed (0.0..1.0; defaults to 0.25).
	MaxErrorRate float64 `json:"max_error_rate"`
	// MinSampleCalls is the minimum canary requests before MaxErrorRate is evaluated (defaults to 4).
	MinSampleCalls int `json:"min_sample_calls"`
	// AutoRollbackOnUncertain immediately rolls back the canary if any request returns StageDispatchedUncertain.
	AutoRollbackOnUncertain bool `json:"auto_rollback_on_uncertain"`
}

// DefaultCanaryPolicy returns production-safe canary defaults (10% initial weight, 25% error cap, immediate uncertain rollback).
func DefaultCanaryPolicy() CanaryPolicy {
	return CanaryPolicy{
		InitialWeightBps:        1000,
		MaxErrorRate:            0.25,
		MinSampleCalls:          4,
		AutoRollbackOnUncertain: true,
	}
}

type canarySlot struct {
	serviceName    string
	gen            *serviceGeneration
	policy         CanaryPolicy
	weightBps      atomic.Int64
	callsTotal     atomic.Uint64
	callsFailed    atomic.Uint64
	uncertainCount atomic.Uint64
	breaker        *resilience.CircuitBreaker
	rolledBack     atomic.Bool
	lastReason     atomic.Value // string
}

// PersistedServiceRecord stores desired service specifications in rawgo-store so the Kernel
// can recover routes and adopt surviving child worker PIDs across Kernel restarts.
type PersistedServiceRecord struct {
	ID          string `json:"id" db:"primary"`
	ServiceName string `json:"service_name" db:"unique,index"`
	Generation  uint64 `json:"generation"`
	ProcName    string `json:"proc_name"`
	UnixSocket  string `json:"unix_socket"`
	TargetNet   string `json:"target_net"`
	TargetAddr  string `json:"target_addr"`
	SpecJSON    string `json:"spec_json"`
	UpdatedAt   int64  `json:"updated_at"`
}

// PersistedHostKVRecord backs the built-in durable host.kv.* bidirectional callback service.
type PersistedHostKVRecord struct {
	ID        string `json:"id" db:"primary"`
	Value     string `json:"value"`
	UpdatedAt int64  `json:"updated_at"`
}

type workerReplica struct {
	index      int
	procName   string
	unixSocket string
	target     bridge.TargetEndpoint
	pool       atomic.Pointer[bridge.ClientPool]
	httpRelay  *bridge.HTTPRelay
	reqCount   atomic.Uint64
	recycling  atomic.Bool
	stopped    atomic.Bool
}

type enterpriseRuntime struct {
	db          *store.DB
	wafShield   *waf.Shield
	tracer      *telemetry.Tracer
	quicMux     *quic.Multiplexer
	quicPackets atomic.Uint64
	vaultStore  *vault.Vault
	accessEng   *access.Engine

	hostMu       sync.RWMutex
	hostHandlers map[string]bridge.UnaryHandler

	kvMu  sync.RWMutex
	memKV map[string]string

	canaryMu      sync.RWMutex
	canaries      map[string]*canarySlot
	autoRollbacks map[string]*atomic.Uint64
	trafficSeq    atomic.Uint64
}

func (k *Kernel) initEnterprise(cfg KernelConfig) error {
	ent := &enterpriseRuntime{
		tracer: telemetry.NewTracer(telemetry.DefaultTracerConfig(
			"rawgo-runtime-kernel",
			"node-"+shortRandHex(3),
		)),
		hostHandlers:  make(map[string]bridge.UnaryHandler),
		memKV:         make(map[string]string),
		canaries:      make(map[string]*canarySlot),
		autoRollbacks: make(map[string]*atomic.Uint64),
	}

	// 1. Optional durable store.DB control-plane persistence when StateDir is configured.
	if strings.TrimSpace(cfg.StateDir) != "" {
		dbDir := filepath.Join(cfg.StateDir, "kernel-store")
		if err := os.MkdirAll(dbDir, 0o700); err != nil {
			return fmt.Errorf("kernel: create store dir: %w", err)
		}
		db, err := store.Open(dbDir)
		if err != nil {
			return fmt.Errorf("kernel: open durable store: %w", err)
		}
		if err := store.AutoMigrate[PersistedServiceRecord](context.Background(), db); err != nil {
			_ = db.Close()
			return fmt.Errorf("kernel: migrate PersistedServiceRecord: %w", err)
		}
		if err := store.AutoMigrate[PersistedHostKVRecord](context.Background(), db); err != nil {
			_ = db.Close()
			return fmt.Errorf("kernel: migrate PersistedHostKVRecord: %w", err)
		}
		// Hydrate persisted KV entries into memory cache for sub-50us reads.
		if rows, gErr := store.Model[PersistedHostKVRecord](db).Get(context.Background()); gErr == nil {
			for _, r := range rows {
				ent.memKV[r.ID] = r.Value
			}
		}
		ent.db = db
	}

	// 2. Optional Edge L7 WAF Shield.
	if cfg.EnableWAF || cfg.WAFOptions != nil {
		var wOpts waf.ShieldOptions
		if cfg.WAFOptions != nil {
			wOpts = *cfg.WAFOptions
		} else {
			wOpts = waf.ShieldOptions{
				BlockScoreThreshold:  50,
				RateBucketCapacity:   500,
				RateRefillPerSecond:  250,
			}
		}
		ent.wafShield = waf.NewShield(wOpts)
	}

	// 3. Optional ACME HTTP-01 + TLS-ALPN-01 challenge wiring on the unified server.
	if cfg.ACMEManager != nil {
		acmeHandler := cfg.ACMEManager.HTTP01Handler(http.NotFoundHandler())
		k.unifiedSrv.HTTP().Get("/.well-known/acme-challenge/{token}", func(w http.ResponseWriter, r *http.Request) {
			acmeHandler.ServeHTTP(w, r)
		})
		_ = k.unifiedSrv.RegisterTCPService(unified.TCPService{
			Name:        "kernel-acme-tls-alpn-01",
			ALPNProtos:  []string{acme.ALPNProtocol},
			ConnHandler: cfg.ACMEManager.HandleTLSALPNConn,
		})
	}

	// 4. Optional Shared-UDP-Port QUIC Multiplexer on the unified UDP endpoint.
	if cfg.EnableQUIC || len(cfg.QUICSecretKey) > 0 {
		secret := cfg.QUICSecretKey
		if len(secret) < 16 {
			secret = []byte("rawgo-unified-default-quic-key32")
		}
		ent.quicMux = quic.NewMultiplexer(secret, 1350)
		if err := k.unifiedSrv.RegisterQUICService(func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, raw []byte) error {
			pkt, streams, qErr := ent.quicMux.IngestPacket(raw, time.Now())
			if qErr != nil {
				return qErr
			}
			ent.quicPackets.Add(1)
			if cfg.QUICStreamHandler != nil {
				return cfg.QUICStreamHandler(ctx, pc, remoteAddr, pkt, streams)
			}
			// Default echo responder on QUIC stream 0 when no custom QUICStreamHandler is supplied:
			if payload, ok := streams[0]; ok && len(payload) > 0 {
				replyPkt := quic.Packet{
					Header: quic.PacketHeader{
						Type:         quic.PacketTypeOneRTT,
						DestConnID:   pkt.Header.SrcConnID,
						SrcConnID:    pkt.Header.DestConnID,
						PacketNumber: pkt.Header.PacketNumber + 1,
					},
					Frames: []quic.Frame{
						{
							Type: quic.FrameTypeStream,
							Stream: &quic.StreamFrame{
								StreamID: 0,
								Offset:   0,
								Fin:      true,
								Data:     append([]byte("QUIC_ACK:"), payload...),
							},
						},
					},
				}
				sealed := quic.SealPacket(replyPkt, secret)
				_, _ = pc.WriteTo(sealed, remoteAddr)
			}
			return nil
		}, 256); err != nil {
			if ent.db != nil {
				_ = ent.db.Close()
			}
			return fmt.Errorf("kernel: register QUIC service: %w", err)
		}
	}

	// 5. Scoped-Token Control Plane Vault & RBAC Engine for Admin API.
	if cfg.EnableAdminAPI {
		v := vault.New()
		shares, vErr := v.Initialize(2, 3)
		if vErr != nil {
			if ent.db != nil {
				_ = ent.db.Close()
			}
			return fmt.Errorf("kernel: initialize admin vault: %w", errOrNil(vErr))
		}
		_, _, _ = v.SubmitUnsealShare(shares[0])
		_, _, _ = v.SubmitUnsealShare(shares[1])
		ent.vaultStore = v
		ent.accessEng = access.DefaultEngine()
		k.enterprise = ent
		k.mountAdminRoutes()
	} else {
		k.enterprise = ent
	}

	// 6. Register built-in bidirectional Go host callback services (callable by PHP/Python/Go workers!).
	k.registerBuiltinHostServices()
	return nil
}

func errOrNil(err error) error { return err }

func prepareUnifiedConfigWithACMEAndProxy(uCfg *unified.ServerConfig, cfg KernelConfig) {
	if cfg.ProxyProtocol != nil {
		uCfg.ProxyProtocol = *cfg.ProxyProtocol
	}
	if cfg.ACMEManager != nil {
		if uCfg.TLS == nil {
			uCfg.TLS = &unified.TLSConfig{MinVersion: tls.VersionTLS12}
		}
		uCfg.TLS.GetCertificate = cfg.ACMEManager.GetCertificate
		if uCfg.TLSMode == unified.TLSModeDisabled {
			if uCfg.AllowMixedPlaintext {
				uCfg.TLSMode = unified.TLSModeMixedOptional
			} else {
				uCfg.TLSMode = unified.TLSModeRequired
			}
		}
	}
}

// =============================================================================
// Bidirectional Go Host Callback Registry (PHP / Python / Go -> Go Kernel)
// =============================================================================

// RegisterHostService registers a Go host operation invocable over an active rawgo.bridge/v1
// connection by PHP (RawGoBridge.php), Python (rawgo_bridge.py), or Go workers.
func (k *Kernel) RegisterHostService(operation string, handler bridge.UnaryHandler) {
	if k.enterprise == nil || handler == nil {
		return
	}
	k.enterprise.hostMu.Lock()
	k.enterprise.hostHandlers[strings.TrimSpace(operation)] = handler
	k.enterprise.hostMu.Unlock()
}

func (k *Kernel) registerBuiltinHostServices() {
	// 1. host.kv.put — sub-100us shared state write (backed by memory + optional durable store.DB).
	k.RegisterHostService("host.kv.put", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(call.Payload, &req); err != nil || strings.TrimSpace(req.Key) == "" {
			return nil, &bridge.BridgeError{
				Category: bridge.CategoryPolicyRejected,
				Code:     "INVALID_KV_PUT",
				Message:  "host.kv.put requires JSON {\"key\":..., \"value\":...}",
			}
		}
		k.enterprise.kvMu.Lock()
		k.enterprise.memKV[req.Key] = req.Value
		k.enterprise.kvMu.Unlock()
		if k.enterprise.db != nil {
			rec := PersistedHostKVRecord{ID: req.Key, Value: req.Value, UpdatedAt: time.Now().UnixNano()}
			_ = store.Model[PersistedHostKVRecord](k.enterprise.db).Save(ctx, &rec)
		}
		return &bridge.CallResponse{
			Status:      200,
			ContentType: "application/json",
			Payload:     []byte(`{"ok":true}`),
		}, nil
	})

	// 2. host.kv.get — sub-100us shared state lookup.
	k.RegisterHostService("host.kv.get", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		k.enterprise.kvMu.RLock()
		val, ok := k.enterprise.memKV[req.Key]
		k.enterprise.kvMu.RUnlock()
		out, _ := json.Marshal(map[string]any{"found": ok, "key": req.Key, "value": val})
		return &bridge.CallResponse{
			Status:      200,
			ContentType: "application/json",
			Payload:     out,
		}, nil
	})

	// 3. host.kv.delete — shared state removal.
	k.RegisterHostService("host.kv.delete", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		k.enterprise.kvMu.Lock()
		delete(k.enterprise.memKV, req.Key)
		k.enterprise.kvMu.Unlock()
		if k.enterprise.db != nil && req.Key != "" {
			_ = store.Model[PersistedHostKVRecord](k.enterprise.db).ForceDelete(ctx, req.Key)
		}
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: []byte(`{"ok":true}`)}, nil
	})

	// 4. host.discovery.resolve — cross-language service discovery query.
	k.RegisterHostService("host.discovery.resolve", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		var req struct {
			Service string `json:"service"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		res, err := k.registry.Resolve(ctx, discovery.ResolveQuery{
			Namespace: k.namespace,
			Service:   strings.TrimSpace(req.Service),
		})
		if err != nil {
			return nil, err
		}
		out, _ := json.Marshal(res)
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: out}, nil
	})

	// 5. host.telemetry.span — ingests remote child spans from PHP/Python guest SDKs into Tracer!
	k.RegisterHostService("host.telemetry.span", func(_ context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		if k.enterprise == nil || k.enterprise.tracer == nil {
			return &bridge.CallResponse{Status: 200, Payload: []byte(`{"ingested":false}`)}, nil
		}
		ingested := k.ingestGuestSpanJSON(call.Payload)
		if ingested {
			return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: []byte(`{"ingested":true}`)}, nil
		}
		return &bridge.CallResponse{Status: 200, ContentType: "application/json", Payload: []byte(`{"ingested":false}`)}, nil
	})
}

func (k *Kernel) dispatchHostCallback(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
	if k.enterprise == nil {
		return nil, &bridge.BridgeError{
			Category: bridge.CategorySelectionRejected,
			Code:     "HOST_UNAVAILABLE",
			Message:  "enterprise host runtime not initialized",
		}
	}
	op := strings.TrimSpace(call.Operation)
	k.enterprise.hostMu.RLock()
	fn := k.enterprise.hostHandlers[op]
	k.enterprise.hostMu.RUnlock()
	if fn == nil {
		return nil, &bridge.BridgeError{
			Category: bridge.CategorySelectionRejected,
			Code:     "UNKNOWN_HOST_OPERATION",
			Message:  fmt.Sprintf("unknown Go host operation %q", op),
		}
	}

	// Trace non-telemetry host callbacks under the caller's W3C traceparent!
	if op != "host.telemetry.span" && k.enterprise.tracer != nil {
		var span *telemetry.Span
		if call.Headers != nil {
			ctx, _ = telemetry.Extract(ctx, telemetry.MapCarrier(call.Headers))
		}
		ctx, span = k.enterprise.tracer.Start(
			ctx,
			op,
			telemetry.WithServiceName("rawgo-kernel-host"),
			telemetry.WithSpanKind("SERVER"),
			telemetry.WithTransport("rbg1-callback"),
			telemetry.WithOperation(op),
		)
		defer span.End()
		resp, err := fn(ctx, call)
		if err != nil {
			span.RecordError(err)
			span.SetStatus("ERROR", err.Error())
		} else {
			span.SetStatus("OK", "")
		}
		return resp, err
	}
	return fn(ctx, call)
}

// =============================================================================
// Cross-Language W3C Distributed Tracing & Edge WAF Helpers
// =============================================================================

// Tracer returns the Kernel's cross-language W3C distributed tracer.
func (k *Kernel) Tracer() *telemetry.Tracer {
	if k.enterprise == nil {
		return nil
	}
	return k.enterprise.tracer
}

// WAFEvents returns recent blocked/flagged L7 WAF attack events when EnableWAF is active.
func (k *Kernel) WAFEvents() []waf.AttackTelemetryEvent {
	if k.enterprise == nil || k.enterprise.wafShield == nil {
		return nil
	}
	return k.enterprise.wafShield.RecentAttackEvents()
}

// QUICPacketsHandled returns the count of shared-UDP-port QUIC packets ingested by the Kernel.
func (k *Kernel) QUICPacketsHandled() uint64 {
	if k.enterprise == nil {
		return 0
	}
	return k.enterprise.quicPackets.Load()
}

// BuildTraceWaterfall assembles a unified cross-language (Go + PHP + Python) W3C trace waterfall.
func (k *Kernel) BuildTraceWaterfall(traceID string) (*telemetry.TraceWaterfall, bool) {
	if k.enterprise == nil || k.enterprise.tracer == nil {
		return nil, false
	}
	return k.enterprise.tracer.BuildWaterfall(strings.TrimSpace(strings.ToLower(traceID)))
}

// RenderTraceFlamegraphSVG renders an interactive zero-dependency SVG flamegraph for traceID (or all spans if empty).
func (k *Kernel) RenderTraceFlamegraphSVG(traceID string, width int) string {
	if k.enterprise == nil || k.enterprise.tracer == nil {
		return ""
	}
	if width <= 0 {
		width = 960
	}
	clean := strings.TrimSpace(strings.ToLower(traceID))
	var spans []telemetry.SpanData
	if clean != "" {
		spans = k.enterprise.tracer.TraceSpans(clean)
	} else {
		spans = k.enterprise.tracer.AllSpans()
	}
	fg := telemetry.BuildFlamegraphFromSpans(spans, telemetry.FlamegraphOptions{
		TraceID:           clean,
		IncludeNodePrefix: true,
	})
	return telemetry.RenderFlamegraphSVG(fg, width)
}

// ExportTraceOTLPJSON exports completed Go + PHP + Python spans in standard OTLP/JSON format.
func (k *Kernel) ExportTraceOTLPJSON(traceID string) ([]byte, error) {
	if k.enterprise == nil || k.enterprise.tracer == nil {
		return []byte(`{}`), nil
	}
	return k.enterprise.tracer.ExportOTLPJSON(strings.TrimSpace(strings.ToLower(traceID)))
}

func (k *Kernel) ingestGuestSpanJSON(raw []byte) bool {
	if k.enterprise == nil || k.enterprise.tracer == nil || len(raw) == 0 {
		return false
	}
	var doc struct {
		TraceID       string         `json:"trace_id"`
		SpanID        string         `json:"span_id"`
		ParentSpanID  string         `json:"parent_span_id"`
		Name          string         `json:"name"`
		Service       string         `json:"service"`
		StartUnixNano int64          `json:"start_unix_nano"`
		EndUnixNano   int64          `json:"end_unix_nano"`
		Status        string         `json:"status"`
		Attributes    map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false
	}
	if len(doc.TraceID) != 32 || len(doc.SpanID) != 16 {
		return false
	}
	startNs := doc.StartUnixNano
	endNs := doc.EndUnixNano
	if startNs <= 0 {
		startNs = time.Now().UnixNano()
	}
	if endNs <= startNs {
		endNs = startNs + 1000
	}
	durNs := endNs - startNs
	status := telemetry.StatusCode(strings.ToUpper(doc.Status))
	if status == "" {
		status = "OK"
	}
	svc := doc.Service
	if svc == "" {
		svc = "polyglot-worker"
	}
	sd := telemetry.SpanData{
		TraceID:       strings.ToLower(doc.TraceID),
		SpanID:        strings.ToLower(doc.SpanID),
		ParentSpanID:  strings.ToLower(doc.ParentSpanID),
		TraceFlags:    "01",
		Name:          doc.Name,
		Kind:          "SERVER",
		ServiceName:   svc,
		NodeID:        svc,
		StartTime:     time.Unix(0, startNs),
		EndTime:       time.Unix(0, endNs),
		StartUnixNano: startNs,
		EndUnixNano:   endNs,
		DurationNano:  durNs,
		DurationMs:    float64(durNs) / 1e6,
		Status:        status,
		Attributes:    doc.Attributes,
	}
	return k.enterprise.tracer.IngestRemoteSpan(sd)
}

// =============================================================================
// Weighted Canary Traffic Splitting & Automatic SLO Circuit-Breaker Rollback
// =============================================================================

// StageCanary validates and stages a candidate ServiceSpec alongside an existing healthy stable
// service, routing policy.InitialWeightBps (0..10000) of traffic to the canary and automatically
// rolling back if uncertain outcomes or error-rate breaches occur.
func (k *Kernel) StageCanary(ctx context.Context, spec ServiceSpec, policy CanaryPolicy) (ServiceRuntimeStatus, error) {
	if k.closed.Load() {
		return ServiceRuntimeStatus{}, ErrKernelClosed
	}
	normSpec, err := normalizeAndValidateServiceSpec(spec)
	if err != nil {
		return ServiceRuntimeStatus{}, err
	}
	if policy.InitialWeightBps < 0 || policy.InitialWeightBps > 10000 {
		return ServiceRuntimeStatus{}, fmt.Errorf("%w: CanaryPolicy.InitialWeightBps must be in 0..10000", ErrInvalidServiceSpec)
	}
	if policy.MaxErrorRate <= 0 || policy.MaxErrorRate > 1.0 {
		policy.MaxErrorRate = 0.25
	}
	if policy.MinSampleCalls <= 0 {
		policy.MinSampleCalls = 4
	}

	k.mu.RLock()
	stable := k.services[normSpec.Name]
	trustPol := k.cfg.TrustPolicy
	k.mu.RUnlock()
	if stable == nil {
		return ServiceRuntimeStatus{}, fmt.Errorf("%w: cannot stage canary for non-existent service %q", ErrServiceNotFound, normSpec.Name)
	}

	genNum := k.genSeq.Add(1)
	staged, err := k.stageGeneration(ctx, normSpec, genNum, trustPol)
	if err != nil {
		return ServiceRuntimeStatus{}, err
	}
	staged.ready.Store(true)

	cbCfg := resilience.DefaultCircuitBreakerConfig("canary-" + normSpec.Name)
	cbCfg.FailureRateThreshold = policy.MaxErrorRate
	cbCfg.MinSamples = policy.MinSampleCalls
	cbCfg.ConsecutiveFailureThreshold = max(3, policy.MinSampleCalls)
	cbCfg.ObservationWindow = 30 * time.Second
	cbCfg.OpenTimeout = 30 * time.Second
	cb, _ := resilience.NewCircuitBreaker(cbCfg)

	slot := &canarySlot{
		serviceName: normSpec.Name,
		gen:         staged,
		policy:      policy,
		breaker:     cb,
	}
	slot.weightBps.Store(int64(policy.InitialWeightBps))

	k.enterprise.canaryMu.Lock()
	oldCanary := k.enterprise.canaries[normSpec.Name]
	k.enterprise.canaries[normSpec.Name] = slot
	if k.enterprise.autoRollbacks[normSpec.Name] == nil {
		k.enterprise.autoRollbacks[normSpec.Name] = &atomic.Uint64{}
	}
	k.enterprise.canaryMu.Unlock()

	if oldCanary != nil && oldCanary.gen != nil {
		oldCanary.gen.ready.Store(false)
		oldCanary.gen.stopped.Store(true)
		k.cleanupGeneration(ctx, oldCanary.gen, false)
	}

	return k.snapshotService(stable), nil
}

// SetCanaryWeight updates an active canary's traffic weight in basis points (0..10000).
func (k *Kernel) SetCanaryWeight(serviceName string, weightBps int) error {
	if weightBps < 0 || weightBps > 10000 {
		return fmt.Errorf("%w: weightBps must be in 0..10000", ErrInvalidServiceSpec)
	}
	clean := strings.ToLower(strings.TrimSpace(serviceName))
	k.enterprise.canaryMu.RLock()
	slot := k.enterprise.canaries[clean]
	k.enterprise.canaryMu.RUnlock()
	if slot == nil || slot.rolledBack.Load() {
		return fmt.Errorf("%w: no active canary for %q", ErrServiceNotFound, clean)
	}
	slot.weightBps.Store(int64(weightBps))
	return nil
}

// PromoteCanary atomically promotes an active canary generation to 100% stable traffic and
// drains the previous stable generation.
func (k *Kernel) PromoteCanary(ctx context.Context, serviceName string) (ServiceRuntimeStatus, error) {
	clean := strings.ToLower(strings.TrimSpace(serviceName))
	k.enterprise.canaryMu.Lock()
	slot := k.enterprise.canaries[clean]
	if slot == nil || slot.rolledBack.Load() || slot.gen == nil {
		k.enterprise.canaryMu.Unlock()
		return ServiceRuntimeStatus{}, fmt.Errorf("%w: no active canary for %q", ErrServiceNotFound, clean)
	}
	delete(k.enterprise.canaries, clean)
	k.enterprise.canaryMu.Unlock()

	promoted := slot.gen

	k.mu.Lock()
	oldStable := k.services[clean]
	if err := k.activateUnifiedTransportRoutes(ctx, promoted, oldStable); err != nil {
		k.mu.Unlock()
		return ServiceRuntimeStatus{}, err
	}
	if leaseID, dErr := k.registerInDiscovery(ctx, promoted); dErr == nil {
		promoted.discoveryLeaseID = leaseID
	}
	k.services[clean] = promoted
	k.rebuildHTTPPrefixOrderLocked()
	k.mu.Unlock()

	k.persistDesiredService(ctx, promoted)

	if oldStable != nil && oldStable != promoted {
		oldStable.ready.Store(false)
		oldStable.stopped.Store(true)
		k.cleanupGeneration(ctx, oldStable, false)
	}
	return k.snapshotService(promoted), nil
}

// RollbackCanary immediately shifts 100% traffic back to the stable generation and tears down the canary.
func (k *Kernel) RollbackCanary(ctx context.Context, serviceName string, reason string) error {
	clean := strings.ToLower(strings.TrimSpace(serviceName))
	k.enterprise.canaryMu.Lock()
	slot := k.enterprise.canaries[clean]
	if slot == nil {
		k.enterprise.canaryMu.Unlock()
		return fmt.Errorf("%w: no active canary for %q", ErrServiceNotFound, clean)
	}
	delete(k.enterprise.canaries, clean)
	k.enterprise.canaryMu.Unlock()

	slot.rolledBack.Store(true)
	slot.weightBps.Store(0)
	slot.lastReason.Store(reason)
	if slot.gen != nil {
		slot.gen.ready.Store(false)
		slot.gen.stopped.Store(true)
		k.cleanupGeneration(ctx, slot.gen, false)
	}
	return nil
}

func (k *Kernel) selectGenerationForTraffic(stable *serviceGeneration, canaryOverride string) (*serviceGeneration, *canarySlot) {
	if k.enterprise == nil || stable == nil {
		return stable, nil
	}
	k.enterprise.canaryMu.RLock()
	slot := k.enterprise.canaries[stable.spec.Name]
	k.enterprise.canaryMu.RUnlock()
	if slot == nil || slot.rolledBack.Load() || slot.gen == nil || !slot.gen.ready.Load() || slot.gen.stopped.Load() {
		return stable, nil
	}
	if strings.EqualFold(strings.TrimSpace(canaryOverride), "never") {
		return stable, nil
	}
	if strings.EqualFold(strings.TrimSpace(canaryOverride), "always") {
		return slot.gen, slot
	}
	w := slot.weightBps.Load()
	if w <= 0 {
		return stable, nil
	}
	if w >= 10000 {
		return slot.gen, slot
	}
	seq := k.enterprise.trafficSeq.Add(1) - 1
	// Golden-ratio coprime stride (gcd(6183, 10000) == 1) yields an exact w/10000 bijection
	// while avoiding 5,000-call clumps on short request bursts!
	bucket := int64((seq * 6183) % 10000)
	if bucket < w {
		return slot.gen, slot
	}
	return stable, nil
}

func (k *Kernel) recordCanaryOutcome(slot *canarySlot, failed bool, uncertain bool) {
	if slot == nil || slot.rolledBack.Load() {
		return
	}
	total := slot.callsTotal.Add(1)
	var fails uint64
	if failed || uncertain {
		fails = slot.callsFailed.Add(1)
	} else {
		fails = slot.callsFailed.Load()
	}
	if uncertain {
		slot.uncertainCount.Add(1)
	}

	// Feed outcome into resilience.CircuitBreaker as well.
	var tripped bool
	if slot.breaker != nil {
		_, cbErr := resilience.ExecuteBreakerValue(slot.breaker, context.Background(), func(context.Context) (struct{}, error) {
			if failed || uncertain {
				return struct{}{}, errors.New("canary call failed")
			}
			return struct{}{}, nil
		})
		if cbErr != nil && slot.breaker.Snapshot().State == resilience.BreakerOpen {
			tripped = true
		}
	}

	shouldRollback := false
	reason := ""
	if uncertain && slot.policy.AutoRollbackOnUncertain {
		shouldRollback = true
		reason = "uncertain_outcome_detected"
	} else if int(total) >= slot.policy.MinSampleCalls {
		rate := float64(fails) / float64(total)
		if rate >= slot.policy.MaxErrorRate {
			shouldRollback = true
			reason = fmt.Sprintf("error_rate_breach:%.2f>=%.2f", rate, slot.policy.MaxErrorRate)
		}
	}
	if tripped && !shouldRollback {
		shouldRollback = true
		reason = "circuit_breaker_open"
	}

	if shouldRollback && slot.rolledBack.CompareAndSwap(false, true) {
		slot.weightBps.Store(0)
		slot.lastReason.Store(reason)
		k.enterprise.canaryMu.Lock()
		if k.enterprise.canaries[slot.serviceName] == slot {
			delete(k.enterprise.canaries, slot.serviceName)
		}
		if cnt := k.enterprise.autoRollbacks[slot.serviceName]; cnt != nil {
			cnt.Add(1)
		}
		k.enterprise.canaryMu.Unlock()

		// Drain & clean up failed canary asynchronously outside request hot path.
		go func(badGen *serviceGeneration) {
			badGen.ready.Store(false)
			badGen.stopped.Store(true)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			k.cleanupGeneration(ctx, badGen, false)
		}(slot.gen)
	}
}

// =============================================================================
// Worker Replica Scaling & Automatic Worker Recycling
// =============================================================================

func (k *Kernel) recycleWorkerReplica(gen *serviceGeneration, rep *workerReplica) {
	if gen == nil || rep == nil || gen.stopped.Load() || rep.stopped.Load() {
		return
	}
	if !rep.recycling.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer rep.recycling.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if oldPool := rep.pool.Swap(nil); oldPool != nil {
			_ = oldPool.Close()
		}
		if rep.procName != "" {
			_ = k.supervisor.Stop(ctx, rep.procName)
			if rep.unixSocket != "" {
				_ = os.Remove(rep.unixSocket)
			}
			if err := k.supervisor.Start(ctx, rep.procName); err != nil {
				return
			}
		}
		if gen.spec.Mode == ServiceModeBridgeV1 {
			if newPool, err := k.newBridgePoolForSpec(gen.spec, rep.target); err == nil {
				_ = k.verifyTargetReadiness(ctx, gen.spec, rep.target)
				rep.pool.Store(newPool)
			}
		}
	}()
}

// =============================================================================
// Durable Crash-Surviving Control Plane, Hitless Inheritance & PID Adoption
// =============================================================================

func (k *Kernel) persistDesiredService(ctx context.Context, gen *serviceGeneration) {
	if k.enterprise == nil || k.enterprise.db == nil || gen == nil {
		return
	}
	// NativeHTTP closures cannot be JSON-serialized; persist external/supervised service specs.
	if gen.spec.Mode == ServiceModeNativeGo {
		return
	}
	specCopy := gen.spec
	specCopy.NativeHTTP = nil
	rawSpec, err := json.Marshal(specCopy)
	if err != nil {
		return
	}
	rec := PersistedServiceRecord{
		ID:          gen.spec.Name,
		ServiceName: gen.spec.Name,
		Generation:  gen.gen,
		ProcName:    gen.procName,
		UnixSocket:  gen.unixSocket,
		TargetNet:   gen.target.Network,
		TargetAddr:  gen.target.Address,
		SpecJSON:    string(rawSpec),
		UpdatedAt:   time.Now().UnixNano(),
	}
	_ = store.Model[PersistedServiceRecord](k.enterprise.db).Save(ctx, &rec)
}

func (k *Kernel) deletePersistedService(ctx context.Context, serviceName string) {
	if k.enterprise == nil || k.enterprise.db == nil {
		return
	}
	_ = store.Model[PersistedServiceRecord](k.enterprise.db).ForceDelete(ctx, serviceName)
}

// ExportListeners duplicates the underlying unified TCP and UDP sockets for hitless binary upgrades.
func (k *Kernel) ExportListeners() (*os.File, *os.File, error) {
	return k.unifiedSrv.ExportListenerFiles()
}

// StartInherited starts the Kernel's unified server from inherited TCP and UDP file descriptors
// with zero dropped connections or bind gaps.
func (k *Kernel) StartInherited(ctx context.Context, tcpFile, udpFile *os.File) error {
	if k.closed.Load() {
		return ErrKernelClosed
	}
	if !k.started.CompareAndSwap(false, true) {
		return nil
	}
	if err := k.unifiedSrv.StartInheritedFiles(ctx, tcpFile, udpFile, true); err != nil {
		k.started.Store(false)
		return err
	}
	k.startPolyglotMesh()
	return nil
}

// Detach cleanly drains the Kernel's own listener/client sockets and closes its durable state DB
// WITHOUT killing supervised child worker processes or unlinking IPC sockets, allowing a new
// Kernel process to adopt the running worker PIDs seamlessly via RecoverPersistedServices.
func (k *Kernel) Detach(ctx context.Context) error {
	if !k.closed.CompareAndSwap(false, true) {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), k.cfg.ShutdownTimeout)
		defer cancel()
	}

	close(k.eventLoopStop)
	if k.pmSub != nil {
		k.pmSub.Close()
	}
	k.eventLoopWG.Wait()

	var firstErr error
	if k.started.Load() {
		if err := k.unifiedSrv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	k.mu.Lock()
	gens := make([]*serviceGeneration, 0, len(k.services))
	for _, g := range k.services {
		gens = append(gens, g)
	}
	k.services = make(map[string]*serviceGeneration)
	k.httpPrefixOrder = nil
	k.mu.Unlock()

	for _, g := range gens {
		k.closeRelaysAndPool(ctx, g)
	}

	// Detach pm.Supervisor so child worker PIDs stay alive and state snapshot is flushed!
	if err := k.supervisor.Detach(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	k.shutdownPolyglotMesh(ctx)
	if err := k.registry.Shutdown(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if k.enterprise != nil && k.enterprise.db != nil {
		if err := k.enterprise.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// RecoverPersistedServices reconciles rawgo-pm's persisted process snapshot (adopting surviving
// worker PIDs without restarting healthy processes) and restores all persisted Kernel services
// from rawgo-store.
func (k *Kernel) RecoverPersistedServices(
	ctx context.Context,
	secretEnvByProcess func(processName string) map[string]string,
) (*pm.RecoveryReport, int, error) {
	if k.enterprise == nil || k.enterprise.db == nil {
		return nil, 0, errors.New("kernel: StateDir is required for RecoverPersistedServices")
	}

	report, err := k.supervisor.RecoverAndReconcileWithSecrets(secretEnvByProcess)
	if err != nil {
		return nil, 0, fmt.Errorf("kernel: supervisor recovery failed: %w", err)
	}

	records, err := store.Model[PersistedServiceRecord](k.enterprise.db).Get(ctx)
	if err != nil {
		return report, 0, fmt.Errorf("kernel: load persisted services: %w", err)
	}

	restored := 0
	var maxGen uint64
	for _, rec := range records {
		if rec.Generation > maxGen {
			maxGen = rec.Generation
		}
		var spec ServiceSpec
		if err := json.Unmarshal([]byte(rec.SpecJSON), &spec); err != nil {
			continue
		}

		// Check if the adopted worker process is ALREADY alive and its socket/port is ready!
		aliveAdopted := false
		if rec.ProcName != "" {
			if st, sErr := k.supervisor.Status(rec.ProcName); sErr == nil && st.PID > 0 && isPIDAlive(st.PID) {
				aliveAdopted = true
			}
		}

		if aliveAdopted {
			gen, aErr := k.attachToAdoptedWorker(ctx, spec, rec)
			if aErr == nil {
				k.mu.Lock()
				k.services[spec.Name] = gen
				k.rebuildHTTPPrefixOrderLocked()
				k.mu.Unlock()
				k.syncServiceMeshSubscriptions(ctx, gen)
				restored++
				continue
			}
		}

		// Fallback: if worker died while Kernel was offline, re-stage cleanly from persisted ServiceSpec.
		if _, rErr := k.RegisterOrUpdateService(ctx, spec); rErr == nil {
			restored++
		}
	}
	if maxGen > k.genSeq.Load() {
		k.genSeq.Store(maxGen)
	}
	return report, restored, nil
}

func (k *Kernel) attachToAdoptedWorker(ctx context.Context, spec ServiceSpec, rec PersistedServiceRecord) (*serviceGeneration, error) {
	normSpec, err := normalizeAndValidateServiceSpec(spec)
	if err != nil {
		return nil, err
	}
	gen := &serviceGeneration{
		gen:        rec.Generation,
		spec:       normSpec,
		procName:   rec.ProcName,
		unixSocket: rec.UnixSocket,
		target:     bridge.TargetEndpoint{Network: rec.TargetNet, Address: rec.TargetAddr},
		sem:        make(chan struct{}, normSpec.MaxConcurrent),
	}
	if err := k.wireRelaysForGeneration(ctx, gen); err != nil {
		return nil, err
	}
	if err := k.activateUnifiedTransportRoutes(ctx, gen, nil); err != nil {
		k.closeRelaysAndPool(ctx, gen)
		return nil, err
	}
	if leaseID, dErr := k.registerInDiscovery(ctx, gen); dErr == nil {
		gen.discoveryLeaseID = leaseID
	}
	gen.ready.Store(true)
	return gen, nil
}

// =============================================================================
// Scoped-Token Control Plane Admin API (rawgo-vault + rawgo-access)
// =============================================================================

// IssueAdminToken mints a time-bounded, scope-restricted Bearer token in rawgo-vault and grants
// the corresponding RBAC permissions in rawgo-access ("runtime:read", "runtime:write", "runtime:canary").
func (k *Kernel) IssueAdminToken(ctx context.Context, subjectID string, scopes []string, ttl time.Duration) (string, error) {
	if k.enterprise == nil || k.enterprise.vaultStore == nil || k.enterprise.accessEng == nil {
		return "", errors.New("kernel: EnableAdminAPI must be true to issue admin tokens")
	}
	if ttl <= 0 {
		ttl = 1 * time.Hour
	}
	issued, err := k.enterprise.vaultStore.IssueScopedToken("runtime", subjectID, scopes, ttl)
	if err != nil {
		return "", err
	}
	for _, sc := range scopes {
		_ = k.enterprise.accessEng.GrantPermission(ctx, access.PermissionGrant{
			ID:           fmt.Sprintf("grant-%s-%s-%s", subjectID, sc, shortRandHex(3)),
			TenantID:     "runtime",
			SubjectID:    subjectID,
			Permission:   sc,
			Effect:       access.EffectAllow,
			ResourceType: "runtime",
			ExpiresAt:    time.Now().Add(ttl),
		})
	}
	return issued.RawToken, nil
}

func (k *Kernel) authorizeAdminRequest(w http.ResponseWriter, r *http.Request, requiredScope string) bool {
	if k.enterprise == nil || k.enterprise.vaultStore == nil || k.enterprise.accessEng == nil {
		http.Error(w, `{"error":"admin_api_disabled"}`, http.StatusNotFound)
		return false
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(authHdr, "Bearer ") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"missing_bearer_token"}`)
		return false
	}
	rawTok := strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
	tokRec, err := k.enterprise.vaultStore.AuthenticateScopedToken(rawTok, "runtime", requiredScope)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"error":"invalid_or_insufficient_token","detail":%q}`, err.Error())
		return false
	}
	subj := access.Subject{
		ID:       tokRec.SubjectID,
		TenantID: "runtime",
		Scopes:   tokRec.Scopes,
	}
	if !k.enterprise.accessEng.Can(r.Context(), subj, requiredScope, access.Resource{Type: "runtime", ID: "kernel", TenantID: "runtime"}) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":"rbac_permission_denied"}`)
		return false
	}
	return true
}

func (k *Kernel) mountAdminRoutes() {
	router := k.unifiedSrv.HTTP()

	router.Get("/_runtime/admin/status", func(w http.ResponseWriter, r *http.Request) {
		if !k.authorizeAdminRequest(w, r, "runtime:read") {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resources":    k.ResourceSnapshot(),
			"services":     k.ListServices(),
			"quic_packets": k.QUICPacketsHandled(),
			"waf_events":   len(k.WAFEvents()),
		})
	})

	router.Get("/_runtime/admin/waf/events", func(w http.ResponseWriter, r *http.Request) {
		if !k.authorizeAdminRequest(w, r, "runtime:read") {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": k.WAFEvents()})
	})

	router.Get("/_runtime/admin/traces/{traceID}", func(w http.ResponseWriter, r *http.Request) {
		if !k.authorizeAdminRequest(w, r, "runtime:read") {
			return
		}
		tid := strings.TrimPrefix(r.URL.Path, "/_runtime/admin/traces/")
		wf, ok := k.BuildTraceWaterfall(tid)
		if !ok {
			http.Error(w, `{"error":"trace_not_found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wf)
	})

	router.Post("/_runtime/admin/canary/weight", func(w http.ResponseWriter, r *http.Request) {
		if !k.authorizeAdminRequest(w, r, "runtime:canary") {
			return
		}
		var body struct {
			Service   string `json:"service"`
			WeightBps int    `json:"weight_bps"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"error":"bad_json"}`, http.StatusBadRequest)
			return
		}
		if err := k.SetCanaryWeight(body.Service, body.WeightBps); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"service":%q,"weight_bps":%d}`, body.Service, body.WeightBps)
	})

	router.Post("/_runtime/admin/canary/promote", func(w http.ResponseWriter, r *http.Request) {
		if !k.authorizeAdminRequest(w, r, "runtime:canary") {
			return
		}
		var body struct {
			Service string `json:"service"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		st, err := k.PromoteCanary(r.Context(), body.Service)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})

	router.Post("/_runtime/admin/canary/rollback", func(w http.ResponseWriter, r *http.Request) {
		if !k.authorizeAdminRequest(w, r, "runtime:canary") {
			return
		}
		var body struct {
			Service string `json:"service"`
			Reason  string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := k.RollbackCanary(r.Context(), body.Service, body.Reason); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
}

// traceStatusResponseWriter intercepts status code and internal bridge headers (like X-RawGo-Remote-Span
// from php-fpm) while preserving http.Flusher and http.Hijacker for SSE and WebSocket upgrades!
type traceStatusResponseWriter struct {
	http.ResponseWriter
	kernel      *Kernel
	status      int
	wroteHeader bool
	uncertain   bool
}

func (tw *traceStatusResponseWriter) WriteHeader(code int) {
	if tw.wroteHeader {
		return
	}
	tw.wroteHeader = true
	tw.status = code
	if tw.Header().Get("X-RawGo-Bridge-Uncertain") == "true" {
		tw.uncertain = true
	}
	if remoteSpanJSON := tw.Header().Get("X-RawGo-Remote-Span"); remoteSpanJSON != "" {
		tw.Header().Del("X-RawGo-Remote-Span")
		if tw.kernel != nil {
			tw.kernel.ingestGuestSpanJSON([]byte(remoteSpanJSON))
		}
	}
	if pubEvJSON := tw.Header().Get("X-RawGo-Publish-Event"); pubEvJSON != "" {
		tw.Header().Del("X-RawGo-Publish-Event")
		if tw.kernel != nil {
			tw.kernel.ingestHTTPResponseEventHeader([]byte(pubEvJSON))
		}
	}
	tw.ResponseWriter.WriteHeader(code)
}

func (tw *traceStatusResponseWriter) Write(b []byte) (int, error) {
	if !tw.wroteHeader {
		tw.WriteHeader(http.StatusOK)
	}
	return tw.ResponseWriter.Write(b)
}

func (tw *traceStatusResponseWriter) Flush() {
	if !tw.wroteHeader {
		tw.WriteHeader(http.StatusOK)
	}
	if f, ok := tw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (tw *traceStatusResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := tw.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("underlying ResponseWriter does not support http.Hijacker")
}

// FormatTraceparentForSpan formats a W3C traceparent string from SpanContext.
func FormatTraceparentForSpan(sc telemetry.SpanContext) string {
	if len(sc.TraceID) == 32 && len(sc.SpanID) == 16 {
		return telemetry.FormatTraceparent(sc)
	}
	return "00-" + hex.EncodeToString(make([]byte, 16)) + "-" + strconv.FormatInt(time.Now().UnixNano(), 16) + "-01"
}

func cloneSortedPIDs(pids []int) []int {
	out := append([]int(nil), pids...)
	slices.Sort(out)
	return out
}
