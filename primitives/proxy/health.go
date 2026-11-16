package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Passive Failure Observation & Active Health Probing
// ============================================================================

// recordPassiveOutcome updates passive health state for backend b based on a live proxied request outcome.
// Client cancellations, policy rejections, and local overload never penalize backend health.
func (bp *backendPool) recordPassiveOutcome(b *backend, outcome Outcome, statusCode int, reason string) {
	if b == nil {
		return
	}
	// Never penalize a backend for client disconnect, policy rejection, or local overload
	switch outcome {
	case OutcomeClientDisconnect, OutcomePolicyRejected, OutcomeLocalOverload, OutcomeRouteNotFound, OutcomeNoEligibleBackend:
		return
	}

	if bp.outlierDetector != nil {
		odCode := statusCode
		if outcome == OutcomeUpstreamFailure || outcome == OutcomeTimeout {
			odCode = http.StatusServiceUnavailable
		}
		bp.outlierDetector.RecordOutcome(b.id, odCode)
	}

	if !bp.passiveEnabled {
		return
	}

	isFailure := false
	switch outcome {
	case OutcomeUpstreamFailure, OutcomeTimeout:
		isFailure = true
	case OutcomeUpstreamHTTPStatus:
		if len(bp.passiveStatusMap) > 0 {
			_, isFailure = bp.passiveStatusMap[statusCode]
		}
	}

	now := time.Now().UTC()
	var transition *HealthTransitionEvent

	b.healthMu.Lock()
	curState := b.state.Load()
	if curState == stateDraining || curState == stateRemoved {
		b.healthMu.Unlock()
		return
	}

	if isFailure {
		b.passiveFailures++
		b.consecutiveSuccesses = 0
		if curState == stateHealthy && b.passiveFailures >= bp.passiveThreshold {
			b.workMu.Lock()
			if b.state.CompareAndSwap(stateHealthy, stateUnhealthy) {
				b.unhealthySince = now
				b.lastTransitionReason = "passive_failure_threshold: " + reason
				transition = &HealthTransitionEvent{
					Pool:        bp.name,
					BackendID:   b.id,
					Previous:    BackendHealthy,
					Current:     BackendUnhealthy,
					Source:      "passive",
					Reason:      b.lastTransitionReason,
					Generation:  b.generation,
					Timestamp:   now,
				}
			}
			b.workMu.Unlock()
		}
	} else if outcome == OutcomeSuccess || (outcome == OutcomeUpstreamHTTPStatus && !isFailure) {
		b.passiveFailures = 0
	}
	b.healthMu.Unlock()

	if transition != nil {
		bp.proxy.healthTransitionsTotal.Add(1)
		bp.proxy.emitHealthEvent(*transition)
	}
}

func (b *backend) maybeRecoverFromPassiveCooldown(now time.Time, cooldown time.Duration) {
	if b.state.Load() != stateUnhealthy {
		return
	}
	var transition *HealthTransitionEvent
	b.healthMu.Lock()
	if b.state.Load() == stateUnhealthy && !b.unhealthySince.IsZero() && now.Sub(b.unhealthySince) >= cooldown {
		// Only auto-recover on cooldown if it was marked unhealthy by passive observation (not initially_unhealthy)
		if strings.HasPrefix(b.lastTransitionReason, "passive_") {
			b.workMu.Lock()
			if b.state.CompareAndSwap(stateUnhealthy, stateHealthy) {
				b.passiveFailures = 0
				b.unhealthySince = time.Time{}
				b.lastTransitionReason = "passive_cooldown_elapsed"
				transition = &HealthTransitionEvent{
					Pool:       b.poolName,
					BackendID:  b.id,
					Previous:   BackendUnhealthy,
					Current:    BackendHealthy,
					Source:     "passive_cooldown",
					Reason:     "passive_cooldown_elapsed",
					Generation: b.generation,
					Timestamp:  now,
				}
			}
			b.workMu.Unlock()
		}
	}
	b.healthMu.Unlock()

	if transition != nil {
		b.proxy.healthTransitionsTotal.Add(1)
		b.proxy.emitHealthEvent(*transition)
	}
}

// ProbeOnce executes one immediate, bounded active health-check pass across all pools
// configured with HealthCheck != nil. It is safe to call concurrently or directly from tests.
func (p *Proxy) ProbeOnce(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}

	snap := p.activeState.Load()
	if snap == nil {
		return
	}

	var wg sync.WaitGroup
	for _, pool := range snap.poolList {
		if pool.cfg.HealthCheck == nil {
			continue
		}
		wg.Add(1)
		bp := pool
		go func() {
			defer wg.Done()
			bp.probePoolOnce(ctx, snap.destPolicy)
		}()
	}
	wg.Wait()
}

func (bp *backendPool) probePoolOnce(ctx context.Context, dest *compiledDestinationPolicy) {
	hc := bp.cfg.HealthCheck
	if hc == nil || ctx.Err() != nil {
		return
	}

	bp.mu.RLock()
	targets := make([]*backend, 0, len(bp.backends))
	for _, b := range bp.backends {
		st := b.state.Load()
		if st == stateDraining || st == stateRemoved {
			continue
		}
		targets = append(targets, b)
	}
	bp.mu.RUnlock()

	if len(targets) == 0 {
		return
	}

	maxConc := hc.MaxConcurrency
	if maxConc <= 0 {
		maxConc = 16
	}
	sem := make(chan struct{}, maxConc)
	var wg sync.WaitGroup

	for idx, b := range targets {
		if ctx.Err() != nil {
			break
		}
		// Apply bounded deterministic stagger if InitialJitter > 0
		if hc.InitialJitter > 0 && idx > 0 {
			jitter := time.Duration(int64(hc.InitialJitter) * int64(idx) / int64(len(targets)))
			if jitter > 0 {
				timer := time.NewTimer(jitter)
				select {
				case <-ctx.Done():
					timer.Stop()
					break
				case <-timer.C:
				}
			}
		}

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break
		}

		wg.Add(1)
		target := b
		capturedGen := b.generation
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			bp.probeSingleBackend(ctx, target, capturedGen, hc, dest)
		}()
	}
	wg.Wait()
}

func (bp *backendPool) probeSingleBackend(
	ctx context.Context,
	b *backend,
	capturedGen uint64,
	hc *HealthCheckConfig,
	_ *compiledDestinationPolicy,
) {
	timeout := hc.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	method := strings.ToUpper(strings.TrimSpace(hc.Method))
	if method == "" {
		method = http.MethodGet
	}
	b.healthMu.Lock()
	probePath := b.healthCheckPath
	b.healthMu.Unlock()
	if probePath == "" {
		probePath = strings.TrimSpace(hc.Path)
	}
	if probePath == "" {
		probePath = "/healthz"
	}
	if !strings.HasPrefix(probePath, "/") {
		probePath = "/" + probePath
	}

	baseURL := *b.targetURL
	joinedPath, joinedRaw := joinBaseAndPath(baseURL.Path, baseURL.EscapedPath(), probePath, "")
	baseURL.Path = joinedPath
	baseURL.RawPath = joinedRaw

	start := time.Now()
	bp.proxy.probesTotal.Add(1)

	var probeErr error
	req, err := http.NewRequestWithContext(probeCtx, method, baseURL.String(), nil)
	if err != nil {
		probeErr = err
	} else {
		req.Header.Set("User-Agent", "RawGo-Proxy-HealthProber/1.0")
		for k, v := range hc.Headers {
			req.Header.Set(http.CanonicalHeaderKey(strings.TrimSpace(k)), v)
		}

		client := &http.Client{
			Transport: b.transport,
			Timeout:   timeout,
		}
		if !hc.FollowRedirects {
			client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}

		resp, doErr := client.Do(req)
		if doErr != nil {
			probeErr = doErr
		} else {
			maxBody := hc.MaxBodyBytes
			if maxBody <= 0 {
				maxBody = 4096
			} else if maxBody > 1<<20 {
				maxBody = 1 << 20
			}
			bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()

			if readErr != nil {
				probeErr = fmt.Errorf("reading probe body: %w", readErr)
			} else if !isAcceptedProbeStatus(resp.StatusCode, hc.ExpectedStatuses) {
				probeErr = fmt.Errorf("unexpected probe HTTP status %d", resp.StatusCode)
			} else if hc.ExpectedBodySubstring != "" && !strings.Contains(string(bodyBytes), hc.ExpectedBodySubstring) {
				probeErr = errors.New("probe body missing expected substring")
			}
		}
	}

	latency := time.Since(start)
	now := time.Now().UTC()

	// If the probe context was canceled solely because the proxy itself is shutting down,
	// ignore the aborted result so shutdown does not emit spurious health transitions.
	if ctx.Err() != nil {
		return
	}

	failThresh := hc.FailureThreshold
	if failThresh <= 0 {
		failThresh = 3
	}
	succThresh := hc.SuccessThreshold
	if succThresh <= 0 {
		succThresh = 2
	}

	// Verify backend is still the current generation in the active pool and has not been removed or placed in draining
	bp.mu.RLock()
	currentInPool := bp.byID[b.id]
	bp.mu.RUnlock()
	if currentInPool != b || b.generation != capturedGen {
		// Stale probe result for a replaced or removed backend: discard!
		bp.proxy.staleProbesIgnoredTotal.Add(1)
		return
	}

	var transition *HealthTransitionEvent

	b.healthMu.Lock()
	b.workMu.Lock()
	st := b.state.Load()
	if st == stateDraining || st == stateRemoved || b.generation != capturedGen {
		b.workMu.Unlock()
		b.healthMu.Unlock()
		bp.proxy.staleProbesIgnoredTotal.Add(1)
		return
	}

	b.lastProbeAt = now
	b.lastProbeLatency = latency

	if probeErr == nil {
		b.lastProbeError = ""
		b.consecutiveFailures = 0
		b.consecutiveSuccesses++
		if st == stateUnhealthy && b.consecutiveSuccesses >= succThresh {
			b.state.Store(stateHealthy)
			b.passiveFailures = 0
			b.unhealthySince = time.Time{}
			b.lastTransitionReason = fmt.Sprintf("active_probe_recovered (%d/%d successes)", b.consecutiveSuccesses, succThresh)
			transition = &HealthTransitionEvent{
				Pool:       bp.name,
				BackendID:  b.id,
				Previous:   BackendUnhealthy,
				Current:    BackendHealthy,
				Source:     "active_probe",
				Reason:     b.lastTransitionReason,
				Generation: b.generation,
				Timestamp:  now,
			}
		}
	} else {
		bp.proxy.probeFailuresTotal.Add(1)
		b.lastProbeError = probeErr.Error()
		b.consecutiveSuccesses = 0
		b.consecutiveFailures++
		if st == stateHealthy && b.consecutiveFailures >= failThresh {
			b.state.Store(stateUnhealthy)
			b.unhealthySince = now
			b.lastTransitionReason = fmt.Sprintf("active_probe_failed (%d/%d): %v", b.consecutiveFailures, failThresh, probeErr)
			transition = &HealthTransitionEvent{
				Pool:       bp.name,
				BackendID:  b.id,
				Previous:   BackendHealthy,
				Current:    BackendUnhealthy,
				Source:     "active_probe",
				Reason:     b.lastTransitionReason,
				Generation: b.generation,
				Timestamp:  now,
			}
		}
	}
	b.workMu.Unlock()
	b.healthMu.Unlock()

	if transition != nil {
		bp.proxy.healthTransitionsTotal.Add(1)
		bp.proxy.emitHealthEvent(*transition)
	}
}

func isAcceptedProbeStatus(status int, expected []int) bool {
	if len(expected) == 0 {
		return status >= 200 && status < 300
	}
	return slices.Contains(expected, status)
}
