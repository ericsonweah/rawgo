package resilience

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HostChaosGameDayPolicy configures a bounded, deterministic fault-injection GameDay experiment on a host.
type HostChaosGameDayPolicy struct {
	Host              string         `json:"host"`
	GameDayID         string         `json:"gameday_id"`
	Name              string         `json:"name"`
	Enabled           bool           `json:"enabled"`
	Seed              uint64         `json:"seed"`
	FaultType         ChaosFaultType `json:"fault_type"` // "latency", "http_status", "packet_loss", "partition", "clock_skew"
	RoutePattern      string         `json:"route_pattern,omitempty"`
	Probability       float64        `json:"probability"` // 0.01..1.0
	LatencyMS         int64          `json:"latency_ms,omitempty"`
	JitterMS          int64          `json:"jitter_ms,omitempty"`
	HTTPStatus        int            `json:"http_status,omitempty"`
	ClockSkewMS       int64          `json:"clock_skew_ms,omitempty"`
	DurationSeconds    int            `json:"duration_seconds"`
	MaxInjectedFaults  int64          `json:"max_injected_faults"`
	BypassPathPrefixes []string       `json:"bypass_path_prefixes,omitempty"`
}

// HostChaosGameDayMetrics summarizes live execution, deterministic seed replay state, and safety-stop counters.
type HostChaosGameDayMetrics struct {
	Host              string         `json:"host"`
	GameDayID         string         `json:"gameday_id"`
	Name              string         `json:"name"`
	Enabled           bool           `json:"enabled"`
	AutoAbortedSafety bool           `json:"auto_aborted_safety"`
	ExpiredTTL        bool           `json:"expired_ttl"`
	Seed              uint64         `json:"seed"`
	FaultType         ChaosFaultType `json:"fault_type"`
	Probability       float64        `json:"probability"`
	TotalRequests     int64          `json:"total_requests"`
	InjectedFaults    int64          `json:"injected_faults"`
	MaxInjectedFaults int64          `json:"max_injected_faults"`
	LatencyFaults     int64          `json:"latency_faults"`
	ErrorFaults       int64          `json:"error_faults"`
	ExpiresAt         time.Time      `json:"expires_at"`
	RecentEvents      []ChaosEvent   `json:"recent_events,omitempty"`
}

type hostChaosSlot struct {
	policy        HostChaosGameDayPolicy
	engine        *ChaosEngine
	expiresAt     time.Time
	totalReqs     atomic.Int64
	injected      atomic.Int64
	latencyFaults atomic.Int64
	errorFaults   atomic.Int64
	autoAborted   atomic.Bool
}

// HostChaosGameDayRegistry manages bounded, auto-expiring deterministic ChaosEngine experiments per host.
type HostChaosGameDayRegistry struct {
	mu    sync.RWMutex
	hosts map[string]*hostChaosSlot
}

// NewHostChaosGameDayRegistry constructs an empty per-host Chaos GameDay registry.
func NewHostChaosGameDayRegistry() *HostChaosGameDayRegistry {
	return &HostChaosGameDayRegistry{
		hosts: make(map[string]*hostChaosSlot),
	}
}

func normalizeChaosHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil && hostOnly != "" {
		h = hostOnly
	}
	return strings.TrimSuffix(h, ".")
}

// StartGameDay installs or updates a bounded Chaos GameDay experiment for p.Host.
func (r *HostChaosGameDayRegistry) StartGameDay(p HostChaosGameDayPolicy) HostChaosGameDayMetrics {
	host := normalizeChaosHost(p.Host)
	if r == nil || host == "" {
		return HostChaosGameDayMetrics{Host: host}
	}
	if !p.Enabled {
		return r.AbortGameDay(host)
	}
	if p.Seed == 0 {
		p.Seed = 0x51A052026CAFE001
	}
	if p.Probability <= 0 || p.Probability > 1.0 {
		p.Probability = 0.5
	}
	if p.DurationSeconds <= 0 {
		p.DurationSeconds = 300
	} else if p.DurationSeconds > 3600 {
		p.DurationSeconds = 3600
	}
	if p.MaxInjectedFaults <= 0 {
		p.MaxInjectedFaults = 50
	}
	ft := p.FaultType
	if ft == "" {
		ft = FaultLatency
	}
	p.FaultType = ft
	p.Host = host
	if strings.TrimSpace(p.GameDayID) == "" {
		p.GameDayID = "gd_" + host
	}
	if strings.TrimSpace(p.Name) == "" {
		p.Name = "Chaos GameDay (" + string(ft) + ")"
	}

	eng := NewChaosEngine(p.Seed)
	status := p.HTTPStatus
	if ft == FaultHTTPStatus && (status < 400 || status > 599) {
		status = http.StatusServiceUnavailable
	}
	lat := p.LatencyMS
	if ft == FaultLatency && lat <= 0 {
		lat = 80
	}
	eng.AddRule(ChaosRule{
		ID:           p.GameDayID,
		Name:         p.Name,
		FaultType:    ft,
		Protocol:     "http",
		RoutePattern: strings.TrimSpace(p.RoutePattern),
		Probability:  p.Probability,
		Latency:      time.Duration(lat) * time.Millisecond,
		Jitter:       time.Duration(max(int64(0), p.JitterMS)) * time.Millisecond,
		ClockSkew:    time.Duration(p.ClockSkewMS) * time.Millisecond,
		HTTPStatus:   status,
		Enabled:      true,
	})

	expires := time.Now().UTC().Add(time.Duration(p.DurationSeconds) * time.Second)
	slot := &hostChaosSlot{
		policy:    p,
		engine:    eng,
		expiresAt: expires,
	}

	r.mu.Lock()
	r.hosts[host] = slot
	r.mu.Unlock()
	return r.HostMetrics(host)
}

// AbortGameDay immediately terminates any active Chaos GameDay on host (instant kill-switch).
func (r *HostChaosGameDayRegistry) AbortGameDay(host string) HostChaosGameDayMetrics {
	h := normalizeChaosHost(host)
	if r == nil || h == "" {
		return HostChaosGameDayMetrics{Host: h}
	}
	r.mu.Lock()
	slot := r.hosts[h]
	if slot != nil {
		slot.policy.Enabled = false
	}
	r.mu.Unlock()
	return r.HostMetrics(h)
}

// HostMetrics returns current telemetry, safety-stop status, and recent fault trail for host.
func (r *HostChaosGameDayRegistry) HostMetrics(host string) HostChaosGameDayMetrics {
	h := normalizeChaosHost(host)
	if r == nil || h == "" {
		return HostChaosGameDayMetrics{Host: h}
	}
	r.mu.RLock()
	slot := r.hosts[h]
	if slot == nil {
		r.mu.RUnlock()
		return HostChaosGameDayMetrics{Host: h}
	}
	pol := slot.policy
	exp := slot.expiresAt
	evs := slot.engine.Events()
	r.mu.RUnlock()

	if len(evs) > 16 {
		evs = evs[len(evs)-16:]
	}
	expired := !exp.IsZero() && time.Now().UTC().After(exp)
	abortedSafety := slot.autoAborted.Load()
	active := pol.Enabled && !expired && !abortedSafety

	return HostChaosGameDayMetrics{
		Host:              h,
		GameDayID:         pol.GameDayID,
		Name:              pol.Name,
		Enabled:           active,
		AutoAbortedSafety: abortedSafety,
		ExpiredTTL:        expired,
		Seed:              pol.Seed,
		FaultType:         pol.FaultType,
		Probability:       pol.Probability,
		TotalRequests:     slot.totalReqs.Load(),
		InjectedFaults:    slot.injected.Load(),
		MaxInjectedFaults: pol.MaxInjectedFaults,
		LatencyFaults:     slot.latencyFaults.Load(),
		ErrorFaults:       slot.errorFaults.Load(),
		ExpiresAt:         exp,
		RecentEvents:      evs,
	}
}

func matchesChaosBypassPrefix(reqPath string, prefixes []string) bool {
	for _, p := range prefixes {
		if trimmed := strings.TrimSpace(p); trimmed != "" && strings.HasPrefix(reqPath, trimmed) {
			return true
		}
	}
	return false
}

// Middleware evaluates active Chaos GameDay policies per request host while enforcing TTL expiry
// and MaxInjectedFaults safety circuit-breaking.
func (r *HostChaosGameDayRegistry) Middleware(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/_rawgo/") {
			next.ServeHTTP(w, req)
			return
		}
		host := normalizeChaosHost(req.Host)
		r.mu.RLock()
		slot := r.hosts[host]
		var pol HostChaosGameDayPolicy
		var exp time.Time
		if slot != nil {
			pol = slot.policy
			exp = slot.expiresAt
		}
		r.mu.RUnlock()

		if slot == nil || !pol.Enabled || matchesChaosBypassPrefix(req.URL.Path, pol.BypassPathPrefixes) {
			next.ServeHTTP(w, req)
			return
		}
		if !exp.IsZero() && time.Now().UTC().After(exp) {
			next.ServeHTTP(w, req)
			return
		}
		slot.totalReqs.Add(1)
		if pol.MaxInjectedFaults > 0 && slot.injected.Load() >= pol.MaxInjectedFaults {
			slot.autoAborted.Store(true)
			w.Header().Set("X-RawGo-Chaos-Safety", "budget_exhausted")
			next.ServeHTTP(w, req)
			return
		}

		dec := slot.engine.Evaluate(req.Context(), ChaosProbe{
			Protocol: "http",
			Route:    req.URL.Path,
		})
		if !dec.Triggered {
			next.ServeHTTP(w, req)
			return
		}

		newCount := slot.injected.Add(1)
		if pol.MaxInjectedFaults > 0 && newCount > pol.MaxInjectedFaults {
			slot.injected.Add(-1)
			slot.autoAborted.Store(true)
			w.Header().Set("X-RawGo-Chaos-Safety", "budget_exhausted")
			next.ServeHTTP(w, req)
			return
		}

		w.Header().Set("X-RawGo-Chaos-GameDay", pol.GameDayID)
		w.Header().Set("X-RawGo-Chaos-Seed", strconv.FormatUint(pol.Seed, 10))
		w.Header().Set("X-RawGo-Chaos-Fault", string(dec.FaultType))
		if dec.Delay > 0 {
			slot.latencyFaults.Add(1)
			w.Header().Set("X-RawGo-Chaos-Delay-Ms", strconv.FormatInt(dec.Delay.Milliseconds(), 10))
		}
		if dec.ClockSkew != 0 {
			w.Header().Set("X-RawGo-Chaos-Clock-Skew", dec.ClockSkew.String())
		}
		if dec.Partitioned || dec.PacketDropped || dec.HTTPStatus >= 400 {
			slot.errorFaults.Add(1)
			status := dec.HTTPStatus
			if status == 0 {
				status = http.StatusServiceUnavailable
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"ok":false,"chaos_fault":%q,"gameday_id":%q,"reason":%q}`, dec.FaultType, pol.GameDayID, dec.Reason)
			return
		}
		next.ServeHTTP(w, req)
	})
}
