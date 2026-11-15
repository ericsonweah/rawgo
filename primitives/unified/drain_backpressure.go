package unified

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// DrainPhase represents the lifecycle state of a DrainController.
type DrainPhase string

const (
	// DrainPhaseNormal admits all requests with lock-free zero-allocation steady-state tracking.
	DrainPhaseNormal DrainPhase = "NORMAL"

	// DrainPhaseDraining sheds excess/new requests according to DrainBackpressurePolicy while
	// allowing admitted in-flight requests to complete cleanly and signaling keep-alive clients
	// to cycle connections to the successor generation.
	DrainPhaseDraining DrainPhase = "DRAINING"

	// DrainPhaseClosed rejects all incoming requests with 503 Service Unavailable.
	DrainPhaseClosed DrainPhase = "CLOSED"

	// DrainStateHeader is the response header emitted during DRAINING / CLOSED phases so upstream
	// load balancers and HTTP/1.1 keep-alive pools detect predecessor drain immediately.
	DrainStateHeader = "X-RawGo-Drain-State"
)

const (
	drainPhaseNormalCode   int32 = 0
	drainPhaseDrainingCode int32 = 1
	drainPhaseClosedCode   int32 = 2

	defaultDrainRetryAfterSeconds = 1
	defaultDrainGracePeriod       = 10 * time.Second
)

// DrainBackpressurePolicy configures drain-aware HTTP load shedding and keep-alive cycling.
type DrainBackpressurePolicy struct {
	// MaxInFlightDuringDrain bounds concurrent admitted HTTP requests while in DRAINING phase.
	// When > 0, up to MaxInFlightDuringDrain concurrent requests may execute while draining;
	// when 0, all newly arriving requests once draining starts are immediately shed with
	// 503 Service Unavailable while already-admitted in-flight requests complete cleanly.
	MaxInFlightDuringDrain int `json:"max_in_flight_during_drain"`

	// RetryAfterSeconds is emitted as "Retry-After: <sec>" on 503 Service Unavailable shed
	// responses (default: 1 when <= 0).
	RetryAfterSeconds int `json:"retry_after_seconds"`

	// GracePeriod bounds the total drain wait window when no explicit context deadline is set
	// (default: 10s when <= 0).
	GracePeriod time.Duration `json:"grace_period"`

	// EmitDrainHeaders, when true (default in DefaultDrainBackpressurePolicy), sets
	// "X-RawGo-Drain-State: draining" and "Connection: close" on every HTTP response served
	// while in DRAINING phase so upstream load balancers and HTTP/1.1 keep-alive clients
	// immediately stop reusing the predecessor connection and reconnect to the successor.
	EmitDrainHeaders bool `json:"emit_drain_headers"`
}

// DefaultDrainBackpressurePolicy returns production defaults for hitless drain load-shedding
// and predecessor HTTP/1.1 keep-alive connection cycling.
func DefaultDrainBackpressurePolicy() DrainBackpressurePolicy {
	return DrainBackpressurePolicy{
		MaxInFlightDuringDrain: 0,
		RetryAfterSeconds:      defaultDrainRetryAfterSeconds,
		GracePeriod:            defaultDrainGracePeriod,
		EmitDrainHeaders:       true,
	}
}

func normalizeDrainBackpressurePolicy(p DrainBackpressurePolicy) DrainBackpressurePolicy {
	if p == (DrainBackpressurePolicy{}) {
		return DefaultDrainBackpressurePolicy()
	}
	if p.MaxInFlightDuringDrain < 0 {
		p.MaxInFlightDuringDrain = 0
	}
	if p.RetryAfterSeconds <= 0 {
		p.RetryAfterSeconds = defaultDrainRetryAfterSeconds
	}
	if p.GracePeriod <= 0 {
		p.GracePeriod = defaultDrainGracePeriod
	}
	return p
}

// DrainSnapshot reports a lock-free point-in-time view of a DrainController's state and counters.
type DrainSnapshot struct {
	Phase               DrainPhase `json:"phase"`
	InFlight            int64      `json:"in_flight"`
	AdmittedTotal       int64      `json:"admitted_total"`
	ShedTotal           int64      `json:"shed_total"`
	DrainHeadersEmitted int64      `json:"drain_headers_emitted"`
	DrainStartedAt      time.Time  `json:"drain_started_at,omitempty"`
	RetryAfterSeconds   int        `json:"retry_after_seconds"`
}

type drainResponseWriter struct {
	http.ResponseWriter
	dc          *DrainController
	wroteHeader bool
}

var drainWriterPool = sync.Pool{
	New: func() any {
		return &drainResponseWriter{}
	},
}

func acquireDrainResponseWriter(w http.ResponseWriter, dc *DrainController) *drainResponseWriter {
	rw := drainWriterPool.Get().(*drainResponseWriter)
	rw.ResponseWriter = w
	rw.dc = dc
	rw.wroteHeader = false
	return rw
}

func releaseDrainResponseWriter(rw *drainResponseWriter) {
	if rw == nil {
		return
	}
	rw.ResponseWriter = nil
	rw.dc = nil
	rw.wroteHeader = false
	drainWriterPool.Put(rw)
}

func (w *drainResponseWriter) injectDrainHeadersIfNeeded() {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if w.dc != nil && w.dc.emitDrainHeaders && w.dc.phase.Load() != drainPhaseNormalCode {
		h := w.ResponseWriter.Header()
		h.Set("Connection", "close")
		h.Set(DrainStateHeader, "draining")
		w.dc.drainHeadersTotal.Add(1)
	}
}

func (w *drainResponseWriter) WriteHeader(code int) {
	w.injectDrainHeadersIfNeeded()
	w.ResponseWriter.WriteHeader(code)
}

func (w *drainResponseWriter) Write(p []byte) (int, error) {
	w.injectDrainHeadersIfNeeded()
	return w.ResponseWriter.Write(p)
}

func (w *drainResponseWriter) Flush() {
	w.injectDrainHeadersIfNeeded()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *drainResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		w.wroteHeader = true
		return h.Hijack()
	}
	return nil, nil, errors.New("unified: underlying http.ResponseWriter does not support Hijack")
}

func (w *drainResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// DrainController coordinates lock-free steady-state admission, drain-aware load shedding,
// keep-alive connection cycling headers, and event-driven zero-in-flight completion waiting.
type DrainController struct {
	// 64-bit atomics placed first for 32-bit architecture alignment.
	inFlight             atomic.Int64
	admittedTotal        atomic.Int64
	shedTotal            atomic.Int64
	drainHeadersTotal    atomic.Int64
	drainStartedUnixNano atomic.Int64

	phase        atomic.Int32
	waitersCount atomic.Int32

	policy           DrainBackpressurePolicy
	emitDrainHeaders bool
	retryAfterStr    string
	shedBodyDraining []byte
	shedBodyClosed   []byte

	zeroMu sync.Mutex
	zeroCh chan struct{}
}

// NewDrainController constructs a DrainController in DrainPhaseNormal with zero background goroutines.
func NewDrainController(policy DrainBackpressurePolicy) *DrainController {
	norm := normalizeDrainBackpressurePolicy(policy)
	retryStr := strconv.Itoa(norm.RetryAfterSeconds)
	return &DrainController{
		policy:           norm,
		emitDrainHeaders: norm.EmitDrainHeaders,
		retryAfterStr:    retryStr,
		shedBodyDraining: []byte(fmt.Sprintf(`{"error":"server_draining","retry_after_seconds":%d}`, norm.RetryAfterSeconds)),
		shedBodyClosed:   []byte(fmt.Sprintf(`{"error":"server_closed","retry_after_seconds":%d}`, norm.RetryAfterSeconds)),
	}
}

// Policy returns the normalized DrainBackpressurePolicy of dc.
func (dc *DrainController) Policy() DrainBackpressurePolicy {
	if dc == nil {
		return DefaultDrainBackpressurePolicy()
	}
	return dc.policy
}

// Phase returns the current DrainPhase of dc.
func (dc *DrainController) Phase() DrainPhase {
	if dc == nil {
		return DrainPhaseNormal
	}
	return phaseFromCode(dc.phase.Load())
}

func phaseFromCode(code int32) DrainPhase {
	switch code {
	case drainPhaseDrainingCode:
		return DrainPhaseDraining
	case drainPhaseClosedCode:
		return DrainPhaseClosed
	default:
		return DrainPhaseNormal
	}
}

// BeginDrain idempotently transitions dc from NORMAL to DRAINING and records DrainStartedAt.
// If dc is already in DRAINING or CLOSED phase, BeginDrain is a no-op.
func (dc *DrainController) BeginDrain() {
	if dc == nil {
		return
	}
	nowNano := time.Now().UTC().UnixNano()
	if dc.phase.CompareAndSwap(drainPhaseNormalCode, drainPhaseDrainingCode) {
		dc.drainStartedUnixNano.CompareAndSwap(0, nowNano)
		if dc.inFlight.Load() == 0 && dc.waitersCount.Load() > 0 {
			dc.notifyZeroWaiters()
		}
	}
}

// MarkClosed transitions dc into DrainPhaseClosed so all subsequent requests are shed with 503.
func (dc *DrainController) MarkClosed() {
	if dc == nil {
		return
	}
	dc.phase.Store(drainPhaseClosedCode)
	if dc.inFlight.Load() == 0 && dc.waitersCount.Load() > 0 {
		dc.notifyZeroWaiters()
	}
}

func releaseDrainSlot(dc *DrainController) {
	if dc.inFlight.Add(-1) == 0 && dc.waitersCount.Load() > 0 {
		dc.notifyZeroWaiters()
	}
}

func (dc *DrainController) notifyZeroWaiters() {
	dc.zeroMu.Lock()
	if dc.inFlight.Load() == 0 && dc.zeroCh != nil {
		close(dc.zeroCh)
		dc.zeroCh = nil
	}
	dc.zeroMu.Unlock()
}

// WaitZeroInFlight blocks using event-driven channel wakeup (zero polling loops) until
// InFlight reaches 0 or ctx expires (bounded by GracePeriod when ctx carries no deadline).
func (dc *DrainController) WaitZeroInFlight(ctx context.Context) error {
	if dc == nil {
		return nil
	}
	if dc.inFlight.Load() == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && dc.policy.GracePeriod > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, dc.policy.GracePeriod)
		defer cancel()
	}

	for {
		if dc.inFlight.Load() == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		dc.zeroMu.Lock()
		if dc.zeroCh == nil {
			dc.zeroCh = make(chan struct{})
		}
		ch := dc.zeroCh
		dc.waitersCount.Add(1)
		// Re-check inFlight after incrementing waitersCount so sequential consistency
		// guarantees no completion transition to 0 can ever miss waking this waiter.
		if dc.inFlight.Load() == 0 {
			dc.waitersCount.Add(-1)
			dc.zeroMu.Unlock()
			return nil
		}
		dc.zeroMu.Unlock()

		select {
		case <-ch:
			dc.waitersCount.Add(-1)
			if dc.inFlight.Load() == 0 {
				return nil
			}
		case <-ctx.Done():
			dc.waitersCount.Add(-1)
			return ctx.Err()
		}
	}
}

func (dc *DrainController) tryAcquireDrainingSlot() bool {
	maxDrain := int64(dc.policy.MaxInFlightDuringDrain)
	if maxDrain <= 0 {
		return false
	}
	for {
		if dc.phase.Load() != drainPhaseDrainingCode {
			return false
		}
		cur := dc.inFlight.Load()
		if cur >= maxDrain {
			return false
		}
		if dc.inFlight.CompareAndSwap(cur, cur+1) {
			if dc.phase.Load() != drainPhaseDrainingCode {
				releaseDrainSlot(dc)
				return false
			}
			return true
		}
	}
}

func (dc *DrainController) writeShedDraining(w http.ResponseWriter) {
	dc.shedTotal.Add(1)
	dc.drainHeadersTotal.Add(1)
	h := w.Header()
	h.Set("Connection", "close")
	h.Set(DrainStateHeader, "draining")
	h.Set("Retry-After", dc.retryAfterStr)
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(dc.shedBodyDraining)
}

func (dc *DrainController) writeShedClosed(w http.ResponseWriter) {
	dc.shedTotal.Add(1)
	dc.drainHeadersTotal.Add(1)
	h := w.Header()
	h.Set("Connection", "close")
	h.Set(DrainStateHeader, "closed")
	h.Set("Retry-After", dc.retryAfterStr)
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(dc.shedBodyClosed)
}

func (dc *DrainController) serveAdmitted(w http.ResponseWriter, r *http.Request, next http.Handler) {
	defer releaseDrainSlot(dc)
	if !dc.emitDrainHeaders {
		next.ServeHTTP(w, r)
		return
	}
	rw := acquireDrainResponseWriter(w, dc)
	defer releaseDrainResponseWriter(rw)
	next.ServeHTTP(rw, r)
	if !rw.wroteHeader {
		rw.injectDrainHeadersIfNeeded()
	}
}

// WrapHTTP wraps next with lock-free steady-state in-flight tracking, drain-phase load shedding,
// and predecessor keep-alive cycling headers ("Connection: close", "X-RawGo-Drain-State: draining").
func (dc *DrainController) WrapHTTP(next http.Handler) http.Handler {
	if next == nil {
		next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	if dc == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		phase := dc.phase.Load()
		if phase == drainPhaseNormalCode {
			dc.inFlight.Add(1)
			if postPhase := dc.phase.Load(); postPhase == drainPhaseNormalCode {
				dc.admittedTotal.Add(1)
				dc.serveAdmitted(w, r, next)
				return
			}
			// Concurrent transition to DRAINING or CLOSED occurred right across inFlight.Add(1);
			// release speculative slot and evaluate under the current drain/closed policy.
			releaseDrainSlot(dc)
			phase = dc.phase.Load()
		}

		if phase == drainPhaseDrainingCode {
			if !dc.tryAcquireDrainingSlot() {
				if dc.phase.Load() == drainPhaseClosedCode {
					dc.writeShedClosed(w)
					return
				}
				dc.writeShedDraining(w)
				return
			}
			dc.admittedTotal.Add(1)
			dc.serveAdmitted(w, r, next)
			return
		}

		dc.writeShedClosed(w)
	})
}

// Middleware returns a standard func(http.Handler) http.Handler middleware bound to dc.
func (dc *DrainController) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return dc.WrapHTTP(next)
	}
}

// DrainLoadShedMiddleware constructs an HTTP middleware enforcing dc's DrainBackpressurePolicy.
func DrainLoadShedMiddleware(dc *DrainController) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if dc == nil {
			return next
		}
		return dc.WrapHTTP(next)
	}
}

// Snapshot returns a lock-free point-in-time DrainSnapshot of dc's phase and counters.
func (dc *DrainController) Snapshot() DrainSnapshot {
	if dc == nil {
		return DrainSnapshot{Phase: DrainPhaseNormal}
	}
	var startedAt time.Time
	if ns := dc.drainStartedUnixNano.Load(); ns > 0 {
		startedAt = time.Unix(0, ns).UTC()
	}
	return DrainSnapshot{
		Phase:               phaseFromCode(dc.phase.Load()),
		InFlight:            dc.inFlight.Load(),
		AdmittedTotal:       dc.admittedTotal.Load(),
		ShedTotal:           dc.shedTotal.Load(),
		DrainHeadersEmitted: dc.drainHeadersTotal.Load(),
		DrainStartedAt:      startedAt,
		RetryAfterSeconds:   dc.policy.RetryAfterSeconds,
	}
}

// EnableDrainBackpressure configures and attaches a DrainController to s so HTTP traffic is
// protected by drain-aware backpressure and keep-alive cycling headers, and s.Drain(ctx),
// s.Shutdown(ctx), and HitlessHandoffCoordinator (AutoDrainOnReadyAck) automatically transition
// the controller to DRAINING prior to waiting on active connections.
func (s *Server) EnableDrainBackpressure(policy DrainBackpressurePolicy) *DrainController {
	dc := NewDrainController(policy)
	if s == nil {
		return dc
	}
	if s.closed.Load() {
		dc.MarkClosed()
	} else if s.draining.Load() {
		dc.BeginDrain()
	}

	s.mu.Lock()
	s.drainCtrl.Store(dc)
	if s.httpServer != nil {
		s.httpServer.SetOuterMiddleware(dc.WrapHTTP)
	}
	s.mu.Unlock()
	return dc
}

// DrainController returns the Server's active *DrainController, or nil if EnableDrainBackpressure
// has not been called.
func (s *Server) DrainController() *DrainController {
	if s == nil {
		return nil
	}
	return s.drainCtrl.Load()
}

// DrainSnapshot returns a lock-free point-in-time snapshot of the Server's DrainController
// (or a lifecycle-aligned DrainSnapshot if EnableDrainBackpressure was not invoked).
func (s *Server) DrainSnapshot() DrainSnapshot {
	if s == nil {
		return DrainSnapshot{Phase: DrainPhaseClosed}
	}
	if dc := s.drainCtrl.Load(); dc != nil {
		return dc.Snapshot()
	}
	phase := DrainPhaseNormal
	if s.closed.Load() {
		phase = DrainPhaseClosed
	} else if s.draining.Load() {
		phase = DrainPhaseDraining
	}
	return DrainSnapshot{Phase: phase}
}
