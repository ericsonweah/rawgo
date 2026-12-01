package pm

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// HealthProbeReport captures the structured payload returned by /livez and /readyz endpoints.
type HealthProbeReport struct {
	OK               bool      `json:"ok"`
	Check            string    `json:"check"` // "livez" or "readyz"
	Draining         bool      `json:"draining,omitempty"`
	DrainReason      string    `json:"drain_reason,omitempty"`
	InFlightRequests int64     `json:"in_flight_requests,omitempty"`
	SupervisorClosed bool      `json:"supervisor_closed,omitempty"`
	ManagedInstances int       `json:"managed_instances"`
	ReadyServices    int       `json:"ready_services"`
	UnhealthyUnits   []string  `json:"unhealthy_units,omitempty"`
	CheckedAt        time.Time `json:"checked_at"`
}

// IsClosed reports whether Shutdown has been invoked on the Supervisor.
func (s *Supervisor) IsClosed() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	return closed
}

// DrainController coordinates Kubernetes/load-balancer `/livez` vs `/readyz` semantics and graceful
// in-flight HTTP request draining ahead of process supervisor shutdown.
type DrainController struct {
	inFlight atomic.Int64
	draining atomic.Bool
	reason   atomic.Pointer[string]

	// RejectNewDuringDrain causes TrackRequests to reject newly arriving requests with 503 once draining starts.
	// Leave false when an upstream load balancer drains traffic via /readyz while still completing residual requests.
	RejectNewDuringDrain bool

	sup    *Supervisor
	mu     sync.Mutex
	zeroCh chan struct{}
}

// NewDrainController creates a DrainController attached to an optional Supervisor.
func NewDrainController(sup *Supervisor) *DrainController {
	dc := &DrainController{
		sup:    sup,
		zeroCh: make(chan struct{}),
	}
	close(dc.zeroCh) // starts at 0 in-flight requests
	empty := ""
	dc.reason.Store(&empty)
	return dc
}

// BeginDrain marks the node as draining so /readyz immediately returns 503 Service Unavailable
// while /livez remains 200 OK during graceful request completion.
func (d *DrainController) BeginDrain(reason string) {
	if d == nil {
		return
	}
	if reason == "" {
		reason = "graceful_shutdown"
	}
	d.reason.Store(&reason)
	d.draining.Store(true)
}

// Resume clears the draining state so /readyz can return 200 OK once supervised services are healthy.
func (d *DrainController) Resume() {
	if d == nil {
		return
	}
	empty := ""
	d.reason.Store(&empty)
	d.draining.Store(false)
}

// IsDraining reports whether BeginDrain is currently active.
func (d *DrainController) IsDraining() bool {
	if d == nil {
		return false
	}
	return d.draining.Load()
}

// DrainReason returns the reason supplied to BeginDrain, if any.
func (d *DrainController) DrainReason() string {
	if d == nil {
		return ""
	}
	if p := d.reason.Load(); p != nil {
		return *p
	}
	return ""
}

// InFlight returns the current number of active requests inside TrackRequests.
func (d *DrainController) InFlight() int64 {
	if d == nil {
		return 0
	}
	return d.inFlight.Load()
}

// TrackRequests wraps next to track active in-flight HTTP requests for WaitForDrain.
func (d *DrainController) TrackRequests(next http.Handler) http.Handler {
	if d == nil || next == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.RejectNewDuringDrain && d.draining.Load() {
			w.Header().Set("Connection", "close")
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service draining", http.StatusServiceUnavailable)
			return
		}
		d.mu.Lock()
		cur := d.inFlight.Add(1)
		if cur == 1 {
			d.zeroCh = make(chan struct{})
		}
		d.mu.Unlock()

		defer func() {
			d.mu.Lock()
			rem := d.inFlight.Add(-1)
			if rem <= 0 && d.zeroCh != nil {
				select {
				case <-d.zeroCh:
				default:
					close(d.zeroCh)
				}
			}
			d.mu.Unlock()
		}()

		next.ServeHTTP(w, r)
	})
}

// WaitForDrain blocks until InFlight() reaches 0 or ctx is cancelled.
func (d *DrainController) WaitForDrain(ctx context.Context) error {
	if d == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	if d.inFlight.Load() <= 0 {
		d.mu.Unlock()
		return nil
	}
	ch := d.zeroCh
	d.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EvaluateLiveness evaluates node liveness (/livez). Draining does NOT fail liveness (preventing
// premature orchestrator SIGKILL while in-flight requests drain); only a closed supervisor fails liveness.
func (d *DrainController) EvaluateLiveness() HealthProbeReport {
	now := time.Now().UTC()
	var sup *Supervisor
	var draining bool
	var reason string
	var inflight int64
	if d != nil {
		sup = d.sup
		draining = d.draining.Load()
		reason = d.DrainReason()
		inflight = d.inFlight.Load()
	}
	closed := false
	managed := 0
	readyCount := 0
	if sup != nil {
		closed = sup.IsClosed()
		statuses := sup.List()
		managed = len(statuses)
		for _, st := range statuses {
			if st.Ready || st.State == StateRunning || st.State == StateReady {
				readyCount++
			}
		}
	}
	return HealthProbeReport{
		OK:               !closed,
		Check:            "livez",
		Draining:         draining,
		DrainReason:      reason,
		InFlightRequests: inflight,
		SupervisorClosed: closed,
		ManagedInstances: managed,
		ReadyServices:    readyCount,
		CheckedAt:        now,
	}
}

// EvaluateReadiness evaluates traffic-serving readiness (/readyz). Returns OK=false immediately
// when draining, when the supervisor is closed, or when any supervised ModeService instance is
// in StateCrashLoop, StateFailed, or StateDegraded.
func (d *DrainController) EvaluateReadiness() HealthProbeReport {
	now := time.Now().UTC()
	var sup *Supervisor
	var draining bool
	var reason string
	var inflight int64
	if d != nil {
		sup = d.sup
		draining = d.draining.Load()
		reason = d.DrainReason()
		inflight = d.inFlight.Load()
	}
	closed := false
	managed := 0
	readyCount := 0
	var unhealthy []string
	if sup != nil {
		closed = sup.IsClosed()
		statuses := sup.List()
		managed = len(statuses)
		for _, st := range statuses {
			if st.Spec.Mode == ModeOneshot {
				continue
			}
			switch st.State {
			case StateCrashLoop, StateFailed, StateDegraded:
				unhealthy = append(unhealthy, st.InstanceID+":"+string(st.State))
			case StateReady, StateRunning:
				readyCount++
			}
		}
	}
	ok := !draining && !closed && len(unhealthy) == 0
	return HealthProbeReport{
		OK:               ok,
		Check:            "readyz",
		Draining:         draining,
		DrainReason:      reason,
		InFlightRequests: inflight,
		SupervisorClosed: closed,
		ManagedInstances: managed,
		ReadyServices:    readyCount,
		UnhealthyUnits:   unhealthy,
		CheckedAt:        now,
	}
}

func writeProbeReportJSON(w http.ResponseWriter, rep HealthProbeReport) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if rep.OK {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(rep)
}

// LivezHandler returns an http.Handler serving /livez JSON (200 OK when alive, 503 when closed).
func (d *DrainController) LivezHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProbeReportJSON(w, d.EvaluateLiveness())
	})
}

// ReadyzHandler returns an http.Handler serving /readyz JSON (200 OK when ready, 503 when draining or unhealthy).
func (d *DrainController) ReadyzHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProbeReportJSON(w, d.EvaluateReadiness())
	})
}

// LivezHandler returns a standalone /livez http.Handler directly for this Supervisor.
func (s *Supervisor) LivezHandler() http.Handler {
	dc := NewDrainController(s)
	return dc.LivezHandler()
}

// ReadyzHandler returns a /readyz http.Handler backed by drain (or a fresh DrainController if nil).
func (s *Supervisor) ReadyzHandler(drain *DrainController) http.Handler {
	if drain == nil {
		drain = NewDrainController(s)
	}
	return drain.ReadyzHandler()
}
