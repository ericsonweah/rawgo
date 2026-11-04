package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"strings"
	"sync"
	"time"
)

// RuntimeSample captures a point-in-time snapshot of Go runtime and resource statistics.
// All metrics come from portable Go standard library sources (`runtime` and `runtime/metrics`).
type RuntimeSample struct {
	Timestamp        time.Time `json:"timestamp"`
	UptimeSeconds    float64   `json:"uptime_seconds"`
	OS               string    `json:"os"`
	Arch             string    `json:"arch"`
	GoVersion        string    `json:"go_version"`
	NumCPU           int       `json:"num_cpu"`
	GOMAXPROCS       int       `json:"gomaxprocs"`
	Goroutines       int       `json:"goroutines"`
	HeapAllocBytes   uint64    `json:"heap_alloc_bytes"`
	HeapInuseBytes   uint64    `json:"heap_inuse_bytes"`
	HeapObjects      uint64    `json:"heap_objects"`
	StackInuseBytes  uint64    `json:"stack_inuse_bytes"`
	SysBytes         uint64    `json:"sys_bytes"`
	TotalAllocBytes  uint64    `json:"total_alloc_bytes"`
	AllocBytesPerSec float64   `json:"alloc_bytes_per_sec"`
	GCCyclesTotal    uint32    `json:"gc_cycles_total"`
	LastGCPauseNs    uint64    `json:"last_gc_pause_ns"`
	MaxGCPauseNs     uint64    `json:"max_gc_pause_ns"`
	TotalCPUSeconds  float64   `json:"total_cpu_seconds"`
	UserCPUSeconds   float64   `json:"user_cpu_seconds"`
	GCCPUSeconds     float64   `json:"gc_cpu_seconds"`
	RuntimeSource    string    `json:"runtime_source"`
}

// RuntimeThresholds defines optional warning thresholds evaluated on each RuntimeSample.
type RuntimeThresholds struct {
	MaxGoroutines     int
	MaxHeapAllocBytes uint64
	MaxGCPauseNs      uint64
}

// RuntimeMonitor collects Go runtime statistics and retains a bounded history for trend analysis.
type RuntimeMonitor struct {
	mu          sync.RWMutex
	startTime   time.Time
	registry    *MetricsRegistry
	maxHistory  int
	history     []RuntimeSample
	lastSample  RuntimeSample
	hasLast     bool
	thresholds  RuntimeThresholds
	onThreshold func(metric string, value float64, limit float64)
}

// NewRuntimeMonitor constructs a RuntimeMonitor linked to registry.
func NewRuntimeMonitor(registry *MetricsRegistry, maxHistory int, thresholds ...RuntimeThresholds) *RuntimeMonitor {
	if maxHistory <= 0 {
		maxHistory = 120
	}
	var th RuntimeThresholds
	if len(thresholds) > 0 {
		th = thresholds[0]
	}
	return &RuntimeMonitor{
		startTime:  time.Now().UTC(),
		registry:   registry,
		maxHistory: maxHistory,
		history:    make([]RuntimeSample, 0, maxHistory),
		thresholds: th,
	}
}

// Collect reads Go's `runtime.MemStats` and `runtime/metrics` counters, computes allocation rate,
// updates registry gauges, and appends the sample to the bounded trend history.
func (rm *RuntimeMonitor) Collect() RuntimeSample {
	now := time.Now().UTC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	var lastPause, maxPause uint64
	if ms.NumGC > 0 {
		lastIdx := (ms.NumGC + 255) % 256
		lastPause = ms.PauseNs[lastIdx]
		limit := int(ms.NumGC)
		if limit > 256 {
			limit = 256
		}
		for i := 0; i < limit; i++ {
			if ms.PauseNs[i] > maxPause {
				maxPause = ms.PauseNs[i]
			}
		}
	}

	totalCPU, userCPU, gcCPU := readRuntimeCPUMetrics()

	rm.mu.Lock()
	var allocRate float64
	if rm.hasLast {
		dt := now.Sub(rm.lastSample.Timestamp).Seconds()
		if dt > 0 && ms.TotalAlloc >= rm.lastSample.TotalAllocBytes {
			allocRate = float64(ms.TotalAlloc-rm.lastSample.TotalAllocBytes) / dt
		}
	}

	sample := RuntimeSample{
		Timestamp:        now,
		UptimeSeconds:    now.Sub(rm.startTime).Seconds(),
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		GoVersion:        runtime.Version(),
		NumCPU:           runtime.NumCPU(),
		GOMAXPROCS:       runtime.GOMAXPROCS(0),
		Goroutines:       runtime.NumGoroutine(),
		HeapAllocBytes:   ms.HeapAlloc,
		HeapInuseBytes:   ms.HeapInuse,
		HeapObjects:      ms.HeapObjects,
		StackInuseBytes:  ms.StackInuse,
		SysBytes:         ms.Sys,
		TotalAllocBytes:  ms.TotalAlloc,
		AllocBytesPerSec: allocRate,
		GCCyclesTotal:    ms.NumGC,
		LastGCPauseNs:    lastPause,
		MaxGCPauseNs:     maxPause,
		TotalCPUSeconds:  totalCPU,
		UserCPUSeconds:   userCPU,
		GCCPUSeconds:     gcCPU,
		RuntimeSource:    "go_runtime_and_runtime_metrics",
	}

	rm.lastSample = sample
	rm.hasLast = true
	if len(rm.history) >= rm.maxHistory {
		copy(rm.history, rm.history[1:])
		rm.history[len(rm.history)-1] = sample
	} else {
		rm.history = append(rm.history, sample)
	}
	th := rm.thresholds
	cb := rm.onThreshold
	rm.mu.Unlock()

	if rm.registry != nil {
		rm.registry.Gauge("go_goroutines").Set(int64(sample.Goroutines))
		rm.registry.Gauge("go_memory_heap_alloc_bytes").Set(int64(sample.HeapAllocBytes))
		rm.registry.Gauge("go_memory_heap_inuse_bytes").Set(int64(sample.HeapInuseBytes))
		rm.registry.Gauge("go_memory_heap_objects").Set(int64(sample.HeapObjects))
		rm.registry.Gauge("go_memory_sys_bytes").Set(int64(sample.SysBytes))
		rm.registry.Gauge("go_memory_alloc_bytes_per_sec").SetFloat64(sample.AllocBytesPerSec)
		rm.registry.Gauge("go_gc_cycles_total").Set(int64(sample.GCCyclesTotal))
		rm.registry.Gauge("go_gc_last_pause_ns").Set(int64(sample.LastGCPauseNs))
		rm.registry.Gauge("go_cpu_total_seconds").SetFloat64(sample.TotalCPUSeconds)
		rm.registry.Gauge("process_uptime_seconds").SetFloat64(sample.UptimeSeconds)
	}

	if cb != nil {
		if th.MaxGoroutines > 0 && sample.Goroutines > th.MaxGoroutines {
			cb("go_goroutines", float64(sample.Goroutines), float64(th.MaxGoroutines))
		}
		if th.MaxHeapAllocBytes > 0 && sample.HeapAllocBytes > th.MaxHeapAllocBytes {
			cb("go_memory_heap_alloc_bytes", float64(sample.HeapAllocBytes), float64(th.MaxHeapAllocBytes))
		}
		if th.MaxGCPauseNs > 0 && sample.LastGCPauseNs > th.MaxGCPauseNs {
			cb("go_gc_last_pause_ns", float64(sample.LastGCPauseNs), float64(th.MaxGCPauseNs))
		}
	}

	return sample
}

// Latest returns the most recently collected RuntimeSample, collecting one on demand if none exists yet.
func (rm *RuntimeMonitor) Latest() RuntimeSample {
	rm.mu.RLock()
	if rm.hasLast {
		s := rm.lastSample
		rm.mu.RUnlock()
		return s
	}
	rm.mu.RUnlock()
	return rm.Collect()
}

// History returns up to limit recent RuntimeSamples in chronological order.
func (rm *RuntimeMonitor) History(limit int) []RuntimeSample {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	n := len(rm.history)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]RuntimeSample, limit)
	copy(out, rm.history[n-limit:])
	return out
}

func readRuntimeCPUMetrics() (totalSec, userSec, gcSec float64) {
	samples := []metrics.Sample{
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/cpu/classes/user:cpu-seconds"},
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
	}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindFloat64 {
		totalSec = samples[0].Value.Float64()
	}
	if samples[1].Value.Kind() == metrics.KindFloat64 {
		userSec = samples[1].Value.Float64()
	}
	if samples[2].Value.Kind() == metrics.KindFloat64 {
		gcSec = samples[2].Value.Float64()
	}
	return totalSec, userSec, gcSec
}

// ProbeKind distinguishes liveness, readiness, and startup health checks.
type ProbeKind string

const (
	ProbeKindLiveness  ProbeKind = "liveness"
	ProbeKindReadiness ProbeKind = "readiness"
	ProbeKindStartup   ProbeKind = "startup"
)

// ProbeCriticality determines whether a failing probe makes the service unhealthy (503) or degraded (200).
type ProbeCriticality string

const (
	CriticalityRequired ProbeCriticality = "required"
	CriticalityDegraded ProbeCriticality = "degraded"
)

// HealthStatus represents the aggregated or per-component health state.
type HealthStatus string

const (
	StatusHealthy   HealthStatus = "healthy"
	StatusDegraded  HealthStatus = "degraded"
	StatusUnhealthy HealthStatus = "unhealthy"
)

// ProbeFunc is a context-aware dependency or internal health probe.
type ProbeFunc func(ctx context.Context) error

// ProbeConfig defines a named health check probe.
type ProbeConfig struct {
	Name        string
	Kind        ProbeKind
	Criticality ProbeCriticality
	Timeout     time.Duration
	Check       ProbeFunc
}

// ComponentHealth records the outcome and state transition metadata for a single probe.
type ComponentHealth struct {
	Name                string           `json:"name"`
	Kind                ProbeKind        `json:"kind"`
	Criticality         ProbeCriticality `json:"criticality"`
	Status              HealthStatus     `json:"status"`
	DurationMs          float64          `json:"duration_ms"`
	Message             string           `json:"message,omitempty"`
	LastTransitionAt    time.Time        `json:"last_transition_at"`
	ConsecutiveFailures int              `json:"consecutive_failures"`
}

// HealthReport represents the aggregated health evaluation across probes.
type HealthReport struct {
	Status     HealthStatus               `json:"status"`
	Kind       string                     `json:"kind"`
	Timestamp  time.Time                  `json:"timestamp"`
	DurationMs float64                    `json:"duration_ms"`
	Components map[string]ComponentHealth `json:"components"`
}

type probeState struct {
	cfg                 ProbeConfig
	lastStatus          HealthStatus
	lastTransitionAt    time.Time
	consecutiveFailures int
}

// HealthManager coordinates liveness, readiness, and startup probes with per-probe timeouts,
// degraded-vs-unhealthy criticality aggregation, and transition tracking.
type HealthManager struct {
	mu             sync.RWMutex
	defaultTimeout time.Duration
	probes         map[string]*probeState
	onTransition   func(name string, from, to HealthStatus, reason string)
}

// NewHealthManager creates a HealthManager with a default per-probe timeout (defaults to 2s).
func NewHealthManager(defaultTimeout time.Duration) *HealthManager {
	if defaultTimeout <= 0 {
		defaultTimeout = 2 * time.Second
	}
	return &HealthManager{
		defaultTimeout: defaultTimeout,
		probes:         make(map[string]*probeState),
	}
}

// Register adds or updates a health probe using default readiness + required settings.
func (hm *HealthManager) Register(name string, fn ProbeFunc) {
	hm.RegisterProbe(ProbeConfig{
		Name:        name,
		Kind:        ProbeKindReadiness,
		Criticality: CriticalityRequired,
		Check:       fn,
	})
}

// RegisterProbe adds or updates a fully configured ProbeConfig.
func (hm *HealthManager) RegisterProbe(cfg ProbeConfig) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" || cfg.Check == nil {
		return
	}
	if cfg.Kind == "" {
		cfg.Kind = ProbeKindReadiness
	}
	if cfg.Criticality == "" {
		cfg.Criticality = CriticalityRequired
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = hm.defaultTimeout
	}
	cfg.Name = name

	hm.mu.Lock()
	hm.probes[name] = &probeState{
		cfg:              cfg,
		lastStatus:       StatusHealthy,
		lastTransitionAt: time.Now().UTC(),
	}
	hm.mu.Unlock()
}

// Evaluate executes all probes matching filterKind (or all probes if filterKind == "")
// and returns the aggregated HealthReport and whether the service is ready to serve traffic.
func (hm *HealthManager) Evaluate(ctx context.Context, filterKind ProbeKind, includeMessages bool) (HealthReport, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()

	hm.mu.RLock()
	names := make([]string, 0, len(hm.probes))
	for name, ps := range hm.probes {
		if filterKind == "" || ps.cfg.Kind == filterKind {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	states := make([]*probeState, len(names))
	for i, n := range names {
		states[i] = hm.probes[n]
	}
	onTrans := hm.onTransition
	hm.mu.RUnlock()

	kindLabel := string(filterKind)
	if kindLabel == "" {
		kindLabel = "all"
	}
	report := HealthReport{
		Status:     StatusHealthy,
		Kind:       kindLabel,
		Timestamp:  time.Now().UTC(),
		Components: make(map[string]ComponentHealth, len(states)),
	}

	overallStatus := StatusHealthy

	for _, ps := range states {
		pStart := time.Now()
		pCtx, cancel := context.WithTimeout(ctx, ps.cfg.Timeout)
		err := ps.cfg.Check(pCtx)
		cancel()
		pDurMs := float64(time.Since(pStart).Microseconds()) / 1000.0

		var compStatus HealthStatus
		var sanitizedMsg string
		if err != nil {
			if ps.cfg.Criticality == CriticalityDegraded {
				compStatus = StatusDegraded
				if overallStatus == StatusHealthy {
					overallStatus = StatusDegraded
				}
			} else {
				compStatus = StatusUnhealthy
				overallStatus = StatusUnhealthy
			}
			sanitizedMsg = sanitizeProbeError(err)
		} else {
			compStatus = StatusHealthy
		}

		hm.mu.Lock()
		prevStatus := ps.lastStatus
		if compStatus != prevStatus {
			ps.lastStatus = compStatus
			ps.lastTransitionAt = time.Now().UTC()
		}
		if err != nil {
			ps.consecutiveFailures++
		} else {
			ps.consecutiveFailures = 0
		}
		transAt := ps.lastTransitionAt
		failures := ps.consecutiveFailures
		hm.mu.Unlock()

		if compStatus != prevStatus && onTrans != nil {
			onTrans(ps.cfg.Name, prevStatus, compStatus, sanitizedMsg)
		}

		msgOut := ""
		if includeMessages && sanitizedMsg != "" {
			msgOut = sanitizedMsg
		}
		report.Components[ps.cfg.Name] = ComponentHealth{
			Name:                ps.cfg.Name,
			Kind:                ps.cfg.Kind,
			Criticality:         ps.cfg.Criticality,
			Status:              compStatus,
			DurationMs:          pDurMs,
			Message:             msgOut,
			LastTransitionAt:    transAt,
			ConsecutiveFailures: failures,
		}
	}

	report.Status = overallStatus
	report.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return report, overallStatus != StatusUnhealthy
}

// Handler returns an http.Handler for health checks. When includeMessages is false,
// detailed error strings are omitted from the JSON response body for public safety.
func (hm *HealthManager) Handler(filterKind ProbeKind, includeMessages bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report, ok := hm.Evaluate(r.Context(), filterKind, includeMessages)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		_ = json.NewEncoder(w).Encode(report)
	})
}

func sanitizeProbeError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// Strip embedded credentials in URLs like postgres://user:pass@host or redis://:secret@host
	if idx := strings.Index(msg, "://"); idx >= 0 {
		if atIdx := strings.Index(msg[idx+3:], "@"); atIdx >= 0 {
			msg = msg[:idx+3] + RedactedMask + "@" + msg[idx+3+atIdx+1:]
		}
	}
	if looksLikeSecretValue(msg) {
		return RedactedMask
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}

// ProfilerConfig configures on-demand Go runtime profiling and diagnostics.
// Profiling is disabled by default and requires explicit enablement.
type ProfilerConfig struct {
	Enabled    bool
	Authorizer func(*http.Request) bool
}

// DiagnosticProfiler provides safe, explicitly enabled access to Go's `runtime/pprof` and `runtime/trace` facilities.
type DiagnosticProfiler struct {
	cfg ProfilerConfig
}

// NewDiagnosticProfiler creates a DiagnosticProfiler (disabled by default unless cfg.Enabled is true).
func NewDiagnosticProfiler(cfg ProfilerConfig) *DiagnosticProfiler {
	return &DiagnosticProfiler{cfg: cfg}
}

// WriteHeapProfile writes a heap allocation profile to w.
func (dp *DiagnosticProfiler) WriteHeapProfile(w io.Writer) error {
	if !dp.cfg.Enabled {
		return fmt.Errorf("monitor: diagnostic profiling is disabled")
	}
	return pprof.WriteHeapProfile(w)
}

// WriteGoroutineDump writes a current goroutine stack dump to w (debugLevel 1 or 2).
func (dp *DiagnosticProfiler) WriteGoroutineDump(w io.Writer, debugLevel int) error {
	if !dp.cfg.Enabled {
		return fmt.Errorf("monitor: diagnostic profiling is disabled")
	}
	if debugLevel < 1 {
		debugLevel = 1
	}
	prof := pprof.Lookup("goroutine")
	if prof == nil {
		return fmt.Errorf("monitor: goroutine profile unavailable")
	}
	return prof.WriteTo(w, debugLevel)
}

// CaptureCPUProfile records a CPU profile for duration d (capped at 30s) into w.
func (dp *DiagnosticProfiler) CaptureCPUProfile(ctx context.Context, w io.Writer, d time.Duration) error {
	if !dp.cfg.Enabled {
		return fmt.Errorf("monitor: diagnostic profiling is disabled")
	}
	if d <= 0 {
		d = 200 * time.Millisecond
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	if err := pprof.StartCPUProfile(w); err != nil {
		return err
	}
	defer pprof.StopCPUProfile()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// CaptureExecutionTrace records a Go `runtime/trace` execution trace for duration d into w.
func (dp *DiagnosticProfiler) CaptureExecutionTrace(ctx context.Context, w io.Writer, d time.Duration) error {
	if !dp.cfg.Enabled {
		return fmt.Errorf("monitor: diagnostic profiling is disabled")
	}
	if d <= 0 {
		d = 100 * time.Millisecond
	}
	if d > 10*time.Second {
		d = 10 * time.Second
	}
	if err := trace.Start(w); err != nil {
		return err
	}
	defer trace.Stop()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Handler returns an HTTP handler that serves on-demand profiles when Enabled is true and
// Authorizer (if configured) returns true.
func (dp *DiagnosticProfiler) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !dp.cfg.Enabled {
			http.Error(w, "403 profiling disabled", http.StatusForbidden)
			return
		}
		if dp.cfg.Authorizer != nil && !dp.cfg.Authorizer(r) {
			http.Error(w, "401 unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		profType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
		if profType == "" {
			profType = "goroutine"
		}
		switch profType {
		case "heap":
			w.Header().Set("Content-Type", "application/octet-stream")
			_ = dp.WriteHeapProfile(w)
		case "goroutine":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_ = dp.WriteGoroutineDump(w, 1)
		case "block", "mutex", "threadcreate", "allocs":
			prof := pprof.Lookup(profType)
			if prof == nil {
				http.Error(w, "unknown profile", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_ = prof.WriteTo(w, 1)
		default:
			http.Error(w, "unsupported profile type", http.StatusBadRequest)
		}
	})
}
