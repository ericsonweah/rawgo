package deploy

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrCanaryReadinessFailed indicates a candidate generation failed one or more readiness probes.
	ErrCanaryReadinessFailed = errors.New("deploy: candidate generation failed readiness probe")
	// ErrCanarySLOBreach indicates a candidate generation violated the configured CanarySLOPolicy.
	ErrCanarySLOBreach = errors.New("deploy: candidate generation breached canary SLO policy")
)

// CanaryState represents the explicit lifecycle state of a RollingCanarySupervisor.
type CanaryState string

const (
	CanaryStateIdle              CanaryState = "IDLE"
	CanaryStateVerifyingBundle   CanaryState = "VERIFYING_BUNDLE"
	CanaryStateStartingCandidate CanaryState = "STARTING_CANDIDATE"
	CanaryStateProbingReadiness  CanaryState = "PROBING_READINESS"
	CanaryStateObservingSLO      CanaryState = "OBSERVING_SLO"
	CanaryStateCuttingOver       CanaryState = "CUTTING_OVER"
	CanaryStateDrainingPrevious  CanaryState = "DRAINING_PREVIOUS"
	CanaryStatePromoted          CanaryState = "PROMOTED"
	CanaryStateRolledBack        CanaryState = "ROLLED_BACK"
)

// CanarySLOPolicy defines readiness probe requirements and statistical error/latency SLO bounds
// that a candidate generation must satisfy before cutover promotion.
type CanarySLOPolicy struct {
	// RequiredHealthyProbes is the number of consecutive readiness probes that must succeed (default: 1 if probe configured).
	RequiredHealthyProbes int `json:"required_healthy_probes"`

	// ProbeInterval is an optional pause between consecutive readiness probes.
	ProbeInterval time.Duration `json:"probe_interval,omitempty"`

	// ProbeTimeout bounds each individual readiness probe execution.
	ProbeTimeout time.Duration `json:"probe_timeout"`

	// MinObservationSamples is the minimum number of CanaryRequestSample entries required in the SLO window.
	MinObservationSamples int `json:"min_observation_samples"`

	// MaxErrorRateBps is the maximum allowed error rate in basis points (100 bps = 1.00%, 10000 bps = 100.00%).
	// Set to 0 to require zero errors; set < 0 to disable error-rate gating.
	MaxErrorRateBps int64 `json:"max_error_rate_bps"`

	// MaxP95Latency bounds the 95th-percentile canary request latency when > 0.
	MaxP95Latency time.Duration `json:"max_p95_latency"`

	// MaxP99Latency bounds the 99th-percentile canary request latency when > 0.
	MaxP99Latency time.Duration `json:"max_p99_latency"`
}

// DefaultCanarySLOPolicy returns conservative production defaults for rolling canary evaluation.
func DefaultCanarySLOPolicy() CanarySLOPolicy {
	return CanarySLOPolicy{
		RequiredHealthyProbes: 3,
		ProbeTimeout:          2 * time.Second,
		MinObservationSamples: 20,
		MaxErrorRateBps:       100, // 1.00%
		MaxP95Latency:         150 * time.Millisecond,
		MaxP99Latency:         250 * time.Millisecond,
	}
}

// CanaryRequestSample records a single observed canary request outcome and latency.
type CanaryRequestSample struct {
	Latency    time.Duration `json:"latency"`
	StatusCode int           `json:"status_code,omitempty"`
	IsError    bool          `json:"is_error"`
	Timestamp  time.Time     `json:"timestamp,omitempty"`
}

// CanarySLOVerdict contains exact statistical metrics and pass/fail breach diagnostics
// computed by EvaluateCanaryWindow.
type CanarySLOVerdict struct {
	Passed        bool          `json:"passed"`
	SampleCount   int           `json:"sample_count"`
	ErrorCount    int           `json:"error_count"`
	ErrorRateBps  int64         `json:"error_rate_bps"`
	P50Latency    time.Duration `json:"p50_latency"`
	P95Latency    time.Duration `json:"p95_latency"`
	P99Latency    time.Duration `json:"p99_latency"`
	BreachReasons []string      `json:"breach_reasons,omitempty"`
}

// EvaluateCanaryWindow computes exact sample count, error count, ceiling basis-point error rate,
// sorted nearest-rank P50/P95/P99 latencies, and policy breach reasons without mutating samples.
func EvaluateCanaryWindow(samples []CanaryRequestSample, policy CanarySLOPolicy) CanarySLOVerdict {
	n := len(samples)
	verdict := CanarySLOVerdict{
		SampleCount: n,
	}

	if n > 0 {
		latencies := make([]time.Duration, n)
		errCount := 0
		for i := range samples {
			s := samples[i]
			latencies[i] = s.Latency
			if s.IsError || s.StatusCode >= 500 {
				errCount++
			}
		}
		verdict.ErrorCount = errCount
		if errCount > 0 {
			// Ceiling basis points (10,000 bps = 100.00%) so non-zero errors never truncate to 0 bps.
			verdict.ErrorRateBps = (int64(errCount)*10000 + int64(n) - 1) / int64(n)
		}

		slices.Sort(latencies)
		verdict.P50Latency = nearestRankDuration(latencies, 50)
		verdict.P95Latency = nearestRankDuration(latencies, 95)
		verdict.P99Latency = nearestRankDuration(latencies, 99)
	}

	var breaches []string
	if policy.MinObservationSamples > 0 && n < policy.MinObservationSamples {
		breaches = append(breaches, fmt.Sprintf("insufficient_samples: got %d, require >= %d", n, policy.MinObservationSamples))
	} else if n == 0 {
		breaches = append(breaches, "insufficient_samples: got 0 samples")
	}

	if n > 0 {
		if policy.MaxErrorRateBps >= 0 && verdict.ErrorRateBps > policy.MaxErrorRateBps {
			breaches = append(breaches, fmt.Sprintf("error_rate_bps %d exceeded max %d", verdict.ErrorRateBps, policy.MaxErrorRateBps))
		}
		if policy.MaxP95Latency > 0 && verdict.P95Latency > policy.MaxP95Latency {
			breaches = append(breaches, fmt.Sprintf("p95_latency %s exceeded max %s", verdict.P95Latency, policy.MaxP95Latency))
		}
		if policy.MaxP99Latency > 0 && verdict.P99Latency > policy.MaxP99Latency {
			breaches = append(breaches, fmt.Sprintf("p99_latency %s exceeded max %s", verdict.P99Latency, policy.MaxP99Latency))
		}
	}

	verdict.BreachReasons = breaches
	verdict.Passed = len(breaches) == 0
	return verdict
}

func nearestRankDuration(sorted []time.Duration, percentile int) time.Duration {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	idx := (n*percentile + 99) / 100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// ReadinessProbeFunc executes a single deadline-bounded readiness check against a candidate generation.
type ReadinessProbeFunc func(ctx context.Context) error

// NewHTTPReadinessProbe constructs an HTTP GET readiness probe expecting expectedStatus (default 200 OK).
func NewHTTPReadinessProbe(targetURL string, expectedStatus int) ReadinessProbeFunc {
	cleanURL := strings.TrimSpace(targetURL)
	if expectedStatus <= 0 {
		expectedStatus = http.StatusOK
	}
	transport := &http.Transport{
		DisableKeepAlives: true,
	}
	client := &http.Client{
		Transport: transport,
	}
	return func(ctx context.Context) error {
		if cleanURL == "" {
			return fmt.Errorf("%w: empty HTTP readiness URL", ErrCanaryReadinessFailed)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanURL, nil)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrCanaryReadinessFailed, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrCanaryReadinessFailed, err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode != expectedStatus {
			return fmt.Errorf("%w: HTTP status %d != expected %d", ErrCanaryReadinessFailed, resp.StatusCode, expectedStatus)
		}
		return nil
	}
}

// NewTCPReadinessProbe constructs a TCP connect (and optional payload/prefix exchange) readiness probe.
func NewTCPReadinessProbe(addr string, sendPayload, expectPrefix []byte) ReadinessProbeFunc {
	cleanAddr := strings.TrimSpace(addr)
	payloadCopy := append([]byte(nil), sendPayload...)
	expectCopy := append([]byte(nil), expectPrefix...)
	return func(ctx context.Context) error {
		if cleanAddr == "" {
			return fmt.Errorf("%w: empty TCP readiness address", ErrCanaryReadinessFailed)
		}
		var d net.Dialer
		conn, err := d.DialContext(ctx, "tcp", cleanAddr)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrCanaryReadinessFailed, err)
		}
		defer func() { _ = conn.Close() }()

		if dl, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(dl)
		}
		if len(payloadCopy) > 0 {
			if _, err := conn.Write(payloadCopy); err != nil {
				return fmt.Errorf("%w: write failed: %v", ErrCanaryReadinessFailed, err)
			}
		}
		if len(expectCopy) > 0 {
			buf := make([]byte, len(expectCopy))
			if _, err := io.ReadFull(conn, buf); err != nil {
				return fmt.Errorf("%w: read failed: %v", ErrCanaryReadinessFailed, err)
			}
			if !bytes.Equal(buf, expectCopy) {
				return fmt.Errorf("%w: unexpected TCP readiness prefix %q", ErrCanaryReadinessFailed, string(buf))
			}
		}
		return nil
	}
}

// CanaryDriver provides zero-dependency lifecycle hooks allowing standalone applications and MVC
// runtimes to drive in-process or out-of-process SCM_RIGHTS upgrades through RollingCanarySupervisor.
type CanaryDriver struct {
	// StartCandidate starts or attaches the candidate generation (e.g. exec + InheritHitlessListeners + StartServer).
	StartCandidate func(ctx context.Context, candidateGen uint64) error

	// ProbeReadiness checks whether candidateGen is ready to accept traffic.
	ProbeReadiness func(ctx context.Context, candidateGen uint64) error

	// CollectSamples collects canary request samples for SLO evaluation during CanaryStateObservingSLO.
	CollectSamples func(ctx context.Context, candidateGen uint64) ([]CanaryRequestSample, error)

	// CommitCutover commits traffic cutover to candidateGen (e.g. sess.SignalReady() on SCM_RIGHTS handoff).
	CommitCutover func(ctx context.Context, candidateGen uint64) error

	// DrainPrevious gracefully drains the previous active generation after CommitCutover succeeds.
	DrainPrevious func(ctx context.Context, previousGen uint64) error

	// AbortCandidate aborts and cleans up candidateGen on any verification, readiness, SLO, or cutover failure.
	AbortCandidate func(ctx context.Context, candidateGen uint64, reason string) error
}

// CanaryRolloutSpec specifies a single candidate generation rollout executed by RollingCanarySupervisor.
type CanaryRolloutSpec struct {
	CandidateGeneration uint64                                                                        `json:"candidate_generation"`
	BundleDir           string                                                                        `json:"bundle_dir,omitempty"`
	TrustedPublicKey    ed25519.PublicKey                                                             `json:"-"`
	SLOPolicy           CanarySLOPolicy                                                               `json:"slo_policy"`
	ReadinessProbe      ReadinessProbeFunc                                                            `json:"-"`
	HTTPReadinessURL    string                                                                        `json:"http_readiness_url,omitempty"`
	TCPReadinessAddr    string                                                                        `json:"tcp_readiness_addr,omitempty"`
	CollectSamples      func(ctx context.Context, candidateGen uint64) ([]CanaryRequestSample, error) `json:"-"`
	Samples             []CanaryRequestSample                                                         `json:"samples,omitempty"`
}

// CanaryTransitionEvent records an auditable state transition within RollingCanarySupervisor.
type CanaryTransitionEvent struct {
	From                CanaryState `json:"from"`
	To                  CanaryState `json:"to"`
	ActiveGeneration    uint64      `json:"active_generation"`
	CandidateGeneration uint64      `json:"candidate_generation"`
	Reason              string      `json:"reason,omitempty"`
	At                  time.Time   `json:"at"`
}

// CanarySupervisorSnapshot provides an immutable, thread-safe view of RollingCanarySupervisor state and history.
type CanarySupervisorSnapshot struct {
	ActiveGeneration    uint64                  `json:"active_generation"`
	CandidateGeneration uint64                  `json:"candidate_generation"`
	State               CanaryState             `json:"state"`
	Transitions         []CanaryTransitionEvent `json:"transitions"`
	PromotedCount       uint64                  `json:"promoted_count"`
	RollbackCount       uint64                  `json:"rollback_count"`
	LastSLOVerdict      CanarySLOVerdict        `json:"last_slo_verdict"`
	LastRollbackReason  string                  `json:"last_rollback_reason,omitempty"`
	UpdatedAt           time.Time               `json:"updated_at"`
}

// RollingCanarySupervisor orchestrates Ed25519 bundle pre-flight verification, candidate startup,
// deadline-bounded readiness probing, statistical latency/error-rate SLO gating, hitless cutover,
// previous-generation draining, and automatic fail-closed rollback.
type RollingCanarySupervisor struct {
	execMu sync.Mutex
	driver CanaryDriver

	stateMu             sync.RWMutex
	activeGeneration    uint64
	candidateGeneration uint64
	state               CanaryState
	transitions         []CanaryTransitionEvent
	promotedCount       uint64
	rollbackCount       uint64
	lastSLOVerdict      CanarySLOVerdict
	lastRollbackReason  string
	updatedAt           time.Time
}

// NewRollingCanarySupervisor initializes a RollingCanarySupervisor in CanaryStateIdle at initialGeneration.
func NewRollingCanarySupervisor(initialGeneration uint64, driver CanaryDriver) *RollingCanarySupervisor {
	return &RollingCanarySupervisor{
		driver:           driver,
		activeGeneration: initialGeneration,
		state:            CanaryStateIdle,
		transitions:      make([]CanaryTransitionEvent, 0, 16),
		updatedAt:        time.Now().UTC(),
	}
}

const maxCanaryTransitionHistory = 256

func (s *RollingCanarySupervisor) appendTransitionLocked(ev CanaryTransitionEvent) {
	if len(s.transitions) >= maxCanaryTransitionHistory {
		copy(s.transitions, s.transitions[1:])
		s.transitions[len(s.transitions)-1] = ev
		return
	}
	s.transitions = append(s.transitions, ev)
}

// ActiveGeneration returns the currently active serving generation without allocating a full snapshot.
func (s *RollingCanarySupervisor) ActiveGeneration() uint64 {
	s.stateMu.RLock()
	gen := s.activeGeneration
	s.stateMu.RUnlock()
	return gen
}

// Snapshot returns a thread-safe deep copy of the supervisor's current state, counters,
// last SLO verdict, and transition audit trail.
func (s *RollingCanarySupervisor) Snapshot() CanarySupervisorSnapshot {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.snapshotLocked()
}

// RollbackToGeneration transitions an already-promoted RollingCanarySupervisor back to
// restoredGeneration in CanaryStateRolledBack, recording an auditable transition event.
func (s *RollingCanarySupervisor) RollbackToGeneration(restoredGeneration uint64, reason string) CanarySupervisorSnapshot {
	s.execMu.Lock()
	defer s.execMu.Unlock()

	now := time.Now().UTC()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	prevState := s.state
	s.activeGeneration = restoredGeneration
	s.state = CanaryStateRolledBack
	s.appendTransitionLocked(CanaryTransitionEvent{
		From:                prevState,
		To:                  CanaryStateRolledBack,
		ActiveGeneration:    restoredGeneration,
		CandidateGeneration: s.candidateGeneration,
		Reason:              reason,
		At:                  now,
	})
	s.rollbackCount++
	s.lastRollbackReason = reason
	s.updatedAt = now
	return s.snapshotLocked()
}

func (s *RollingCanarySupervisor) snapshotLocked() CanarySupervisorSnapshot {
	transCopy := make([]CanaryTransitionEvent, len(s.transitions))
	copy(transCopy, s.transitions)

	verdictCopy := s.lastSLOVerdict
	if len(s.lastSLOVerdict.BreachReasons) > 0 {
		verdictCopy.BreachReasons = make([]string, len(s.lastSLOVerdict.BreachReasons))
		copy(verdictCopy.BreachReasons, s.lastSLOVerdict.BreachReasons)
	}

	return CanarySupervisorSnapshot{
		ActiveGeneration:    s.activeGeneration,
		CandidateGeneration: s.candidateGeneration,
		State:               s.state,
		Transitions:         transCopy,
		PromotedCount:       s.promotedCount,
		RollbackCount:       s.rollbackCount,
		LastSLOVerdict:      verdictCopy,
		LastRollbackReason:  s.lastRollbackReason,
		UpdatedAt:           s.updatedAt,
	}
}

func (s *RollingCanarySupervisor) transition(to CanaryState, reason string) {
	now := time.Now().UTC()
	s.stateMu.Lock()
	ev := CanaryTransitionEvent{
		From:                s.state,
		To:                  to,
		ActiveGeneration:    s.activeGeneration,
		CandidateGeneration: s.candidateGeneration,
		Reason:              reason,
		At:                  now,
	}
	s.state = to
	s.appendTransitionLocked(ev)
	s.updatedAt = now
	s.stateMu.Unlock()
}

func (s *RollingCanarySupervisor) abortAndRollback(ctx context.Context, candidateGen uint64, reason string, cause error) (CanarySupervisorSnapshot, error) {
	if s.driver.AbortCandidate != nil {
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = s.driver.AbortCandidate(abortCtx, candidateGen, reason)
		cancel()
	}

	now := time.Now().UTC()
	s.stateMu.Lock()
	ev := CanaryTransitionEvent{
		From:                s.state,
		To:                  CanaryStateRolledBack,
		ActiveGeneration:    s.activeGeneration,
		CandidateGeneration: s.candidateGeneration,
		Reason:              reason,
		At:                  now,
	}
	s.state = CanaryStateRolledBack
	s.appendTransitionLocked(ev)
	s.rollbackCount++
	s.lastRollbackReason = reason
	s.updatedAt = now
	snap := s.snapshotLocked()
	s.stateMu.Unlock()

	if cause == nil {
		cause = errors.New(reason)
	}
	return snap, cause
}

// ExecuteRollout drives a candidate generation through optional Ed25519 bundle verification,
// startup, readiness probing, SLO window evaluation, cutover commit, and previous-generation drain.
// Any failure or SLO breach aborts the candidate and transitions to CanaryStateRolledBack with
// ActiveGeneration unchanged.
func (s *RollingCanarySupervisor) ExecuteRollout(ctx context.Context, spec CanaryRolloutSpec) (CanarySupervisorSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.execMu.Lock()
	defer s.execMu.Unlock()

	s.stateMu.Lock()
	prevActive := s.activeGeneration
	if spec.CandidateGeneration <= prevActive {
		snap := s.snapshotLocked()
		s.stateMu.Unlock()
		return snap, fmt.Errorf("%w: candidate generation (%d) must be > active generation (%d)",
			ErrInvalidRollout, spec.CandidateGeneration, prevActive)
	}
	s.candidateGeneration = spec.CandidateGeneration
	s.lastSLOVerdict = CanarySLOVerdict{}
	s.updatedAt = time.Now().UTC()
	s.stateMu.Unlock()

	// 1. Optional Pre-Flight Ed25519 Bundle Verification (fails closed BEFORE candidate spawn).
	if strings.TrimSpace(spec.BundleDir) != "" || len(spec.TrustedPublicKey) > 0 {
		s.transition(CanaryStateVerifyingBundle, "verifying production bundle manifest and Ed25519 signature")
		if err := VerifyProductionBundle(spec.BundleDir, spec.TrustedPublicKey); err != nil {
			reason := fmt.Sprintf("pre-flight bundle verification failed: %v", err)
			return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, fmt.Errorf("deploy: %s: %w", reason, err))
		}
	}

	// 2. Spawn / Attach Candidate Generation.
	s.transition(CanaryStateStartingCandidate, fmt.Sprintf("starting candidate generation %d", spec.CandidateGeneration))
	if err := ctx.Err(); err != nil {
		return s.abortAndRollback(ctx, spec.CandidateGeneration, "rollout context cancelled before candidate start", err)
	}
	if s.driver.StartCandidate != nil {
		if err := s.driver.StartCandidate(ctx, spec.CandidateGeneration); err != nil {
			reason := fmt.Sprintf("candidate start failed: %v", err)
			return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, err)
		}
	}

	// 3. Readiness Probing (HTTP / TCP / Custom Driver Probe).
	s.transition(CanaryStateProbingReadiness, "running candidate readiness probes")
	probeFn := s.resolveReadinessProbe(spec)
	requiredProbes := spec.SLOPolicy.RequiredHealthyProbes
	if requiredProbes <= 0 && probeFn != nil {
		requiredProbes = 1
	}
	if probeFn != nil {
		for attempt := 0; attempt < requiredProbes; attempt++ {
			if err := ctx.Err(); err != nil {
				reason := fmt.Sprintf("readiness probing cancelled on probe %d/%d: %v", attempt+1, requiredProbes, err)
				return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, fmt.Errorf("%w: %v", ErrCanaryReadinessFailed, err))
			}
			if attempt > 0 && spec.SLOPolicy.ProbeInterval > 0 {
				timer := time.NewTimer(spec.SLOPolicy.ProbeInterval)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					reason := fmt.Sprintf("readiness interval cancelled before probe %d/%d: %v", attempt+1, requiredProbes, ctx.Err())
					return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, fmt.Errorf("%w: %v", ErrCanaryReadinessFailed, ctx.Err()))
				}
			}

			probeErr := runBoundedReadinessProbe(ctx, spec.SLOPolicy.ProbeTimeout, probeFn)
			if probeErr != nil {
				reason := fmt.Sprintf("readiness probe %d/%d failed: %v", attempt+1, requiredProbes, probeErr)
				return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, fmt.Errorf("%w: %v", ErrCanaryReadinessFailed, probeErr))
			}
		}
	}

	// 4. Canary Observation & Statistical SLO Gate.
	s.transition(CanaryStateObservingSLO, "evaluating canary traffic SLO window")
	var samples []CanaryRequestSample
	if spec.CollectSamples != nil {
		collected, err := spec.CollectSamples(ctx, spec.CandidateGeneration)
		if err != nil {
			reason := fmt.Sprintf("canary sample collection failed: %v", err)
			return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, err)
		}
		samples = collected
	} else if s.driver.CollectSamples != nil {
		collected, err := s.driver.CollectSamples(ctx, spec.CandidateGeneration)
		if err != nil {
			reason := fmt.Sprintf("canary sample collection failed: %v", err)
			return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, err)
		}
		samples = collected
	} else {
		samples = spec.Samples
	}

	verdict := EvaluateCanaryWindow(samples, spec.SLOPolicy)
	s.stateMu.Lock()
	s.lastSLOVerdict = verdict
	s.updatedAt = time.Now().UTC()
	s.stateMu.Unlock()

	if !verdict.Passed {
		reason := "canary SLO breach: " + strings.Join(verdict.BreachReasons, "; ")
		return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, fmt.Errorf("%w: %s", ErrCanarySLOBreach, strings.Join(verdict.BreachReasons, "; ")))
	}

	// 5. Commit Traffic Cutover.
	s.transition(CanaryStateCuttingOver, fmt.Sprintf("committing traffic cutover to generation %d", spec.CandidateGeneration))
	if s.driver.CommitCutover != nil {
		if err := s.driver.CommitCutover(ctx, spec.CandidateGeneration); err != nil {
			reason := fmt.Sprintf("commit cutover failed: %v", err)
			return s.abortAndRollback(ctx, spec.CandidateGeneration, reason, err)
		}
	}

	// 6. Drain Previous Generation & Finalize Promotion.
	s.transition(CanaryStateDrainingPrevious, fmt.Sprintf("draining previous generation %d", prevActive))
	var drainErr error
	if s.driver.DrainPrevious != nil {
		drainErr = s.driver.DrainPrevious(ctx, prevActive)
	}

	now := time.Now().UTC()
	s.stateMu.Lock()
	s.activeGeneration = spec.CandidateGeneration
	ev := CanaryTransitionEvent{
		From:                s.state,
		To:                  CanaryStatePromoted,
		ActiveGeneration:    s.activeGeneration,
		CandidateGeneration: s.candidateGeneration,
		Reason:              fmt.Sprintf("promoted generation %d", spec.CandidateGeneration),
		At:                  now,
	}
	s.state = CanaryStatePromoted
	s.appendTransitionLocked(ev)
	s.promotedCount++
	s.updatedAt = now
	snap := s.snapshotLocked()
	s.stateMu.Unlock()

	return snap, drainErr
}

func (s *RollingCanarySupervisor) resolveReadinessProbe(spec CanaryRolloutSpec) ReadinessProbeFunc {
	if spec.ReadinessProbe != nil {
		return spec.ReadinessProbe
	}
	if strings.TrimSpace(spec.HTTPReadinessURL) != "" {
		return NewHTTPReadinessProbe(spec.HTTPReadinessURL, http.StatusOK)
	}
	if strings.TrimSpace(spec.TCPReadinessAddr) != "" {
		return NewTCPReadinessProbe(spec.TCPReadinessAddr, nil, nil)
	}
	if s.driver.ProbeReadiness != nil {
		cand := spec.CandidateGeneration
		return func(ctx context.Context) error {
			return s.driver.ProbeReadiness(ctx, cand)
		}
	}
	return nil
}

func runBoundedReadinessProbe(parentCtx context.Context, timeout time.Duration, fn ReadinessProbeFunc) error {
	probeCtx := parentCtx
	var cancel context.CancelFunc
	if timeout > 0 {
		probeCtx, cancel = context.WithTimeout(parentCtx, timeout)
		defer cancel()
	}

	resCh := make(chan error, 1)
	go func() {
		resCh <- fn(probeCtx)
	}()

	select {
	case err := <-resCh:
		return err
	case <-probeCtx.Done():
		return probeCtx.Err()
	}
}
