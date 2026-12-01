package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ShadowDiffPolicy configures asynchronous per-host dark/shadow HTTP traffic mirroring
// and status/body-hash/latency divergence verification.
type ShadowDiffPolicy struct {
	Enabled            bool    `json:"enabled"`
	TargetURL          string  `json:"target_url"`
	SampleRateBps      int     `json:"sample_rate_bps"` // 0..10000 (10000 = 100%)
	SafeMethodsOnly    bool    `json:"safe_methods_only"`
	RedactCredentials  bool    `json:"redact_credentials"`
	MaxBodyBytes       int64   `json:"max_body_bytes,omitempty"`
	LatencyDeltaWarnMS float64 `json:"latency_delta_warn_ms,omitempty"`
	TimeoutMS          int     `json:"timeout_ms,omitempty"`
}

// ShadowDiffDivergence captures a recent mismatch between primary and dark/shadow responses.
type ShadowDiffDivergence struct {
	Timestamp        time.Time `json:"timestamp"`
	Method           string    `json:"method"`
	Path             string    `json:"path"`
	PrimaryStatus    int       `json:"primary_status"`
	ShadowStatus     int       `json:"shadow_status"`
	StatusMatched    bool      `json:"status_matched"`
	BodyMatched      bool      `json:"body_matched"`
	PrimaryLatencyMS float64   `json:"primary_latency_ms"`
	ShadowLatencyMS  float64   `json:"shadow_latency_ms"`
	Detail           string    `json:"detail"`
}

// ShadowDiffMetrics summarizes cumulative shadow traffic parity and divergence telemetry for a host.
type ShadowDiffMetrics struct {
	Enabled               bool                   `json:"enabled"`
	TargetURL             string                 `json:"target_url,omitempty"`
	SampleRateBps         int                    `json:"sample_rate_bps"`
	EvaluatedTotal        uint64                 `json:"evaluated_total"`
	MirroredTotal         uint64                 `json:"mirrored_total"`
	StatusMatchTotal      uint64                 `json:"status_match_total"`
	StatusMismatchTotal   uint64                 `json:"status_mismatch_total"`
	BodyMatchTotal        uint64                 `json:"body_match_total"`
	BodyMismatchTotal     uint64                 `json:"body_mismatch_total"`
	ShadowErrorTotal      uint64                 `json:"shadow_error_total"`
	DroppedQueueFullTotal uint64                 `json:"dropped_queue_full_total"`
	ParityPct             float64                `json:"parity_pct"`
	AvgPrimaryLatencyMS   float64                `json:"avg_primary_latency_ms"`
	AvgShadowLatencyMS    float64                `json:"avg_shadow_latency_ms"`
	RecentDivergences     []ShadowDiffDivergence `json:"recent_divergences,omitempty"`
}

type shadowDiffJob struct {
	hostEntry        *hostShadowDiffState
	method           string
	path             string
	rawQuery         string
	header           http.Header
	reqBody          []byte
	primaryStatus    int
	primaryBodySHA   string
	primaryLatencyMS float64
}

type hostShadowDiffState struct {
	mu                sync.RWMutex
	policy            ShadowDiffPolicy
	parsedTarget      *url.URL
	maxBodyBytes      int64
	latencyWarnMS     float64
	timeout           time.Duration
	sampleSeq         atomic.Uint64
	evaluated         atomic.Uint64
	mirrored          atomic.Uint64
	statusMatch       atomic.Uint64
	statusMismatch    atomic.Uint64
	bodyMatch         atomic.Uint64
	bodyMismatch      atomic.Uint64
	shadowErrors      atomic.Uint64
	droppedQueueFull  atomic.Uint64
	sumPrimaryMicros  atomic.Uint64
	sumShadowMicros   atomic.Uint64
	divMu             sync.Mutex
	recentDivergences []ShadowDiffDivergence
}

// HostShadowDiffRegistry manages hot-reloadable per-host dark-traffic mirroring and response diffing
// using a bounded lazy worker pool so primary responses are never delayed or failed by shadow upstreams.
type HostShadowDiffRegistry struct {
	mu             sync.RWMutex
	byHost         map[string]*hostShadowDiffState
	startOnce      sync.Once
	closed         atomic.Bool
	queue          chan shadowDiffJob
	inFlightJobs   sync.WaitGroup
	workerWG       sync.WaitGroup
	client         *http.Client
	transport      *http.Transport
}

// NewHostShadowDiffRegistry constructs a concurrency-safe HostShadowDiffRegistry with zero background goroutines.
func NewHostShadowDiffRegistry() *HostShadowDiffRegistry {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   2 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   2 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
	}
	return &HostShadowDiffRegistry{
		byHost:    make(map[string]*hostShadowDiffState),
		queue:     make(chan shadowDiffJob, 256),
		transport: tr,
		client:    &http.Client{Transport: tr},
	}
}

func normalizeShadowHostKey(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	return strings.Trim(h, "[]")
}

// SetHostPolicy configures or updates dark-traffic mirroring for host while preserving cumulative counters.
func (r *HostShadowDiffRegistry) SetHostPolicy(host string, pol ShadowDiffPolicy) error {
	nh := normalizeShadowHostKey(host)
	if nh == "" {
		return fmt.Errorf("proxy: empty host in SetHostPolicy")
	}
	if pol.SampleRateBps < 0 || pol.SampleRateBps > 10000 {
		return fmt.Errorf("proxy: sample_rate_bps %d must be in 0..10000", pol.SampleRateBps)
	}
	var parsed *url.URL
	if strings.TrimSpace(pol.TargetURL) != "" {
		u, err := url.Parse(strings.TrimSpace(pol.TargetURL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("proxy: invalid shadow target_url %q", pol.TargetURL)
		}
		parsed = u
	} else if pol.Enabled {
		return fmt.Errorf("proxy: target_url is required when shadow mirror is enabled")
	}

	maxBody := pol.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 64 << 10
	}
	warnMS := pol.LatencyDeltaWarnMS
	if warnMS <= 0 {
		warnMS = 150.0
	}
	timeout := time.Duration(pol.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}

	r.mu.Lock()
	st := r.byHost[nh]
	if st == nil {
		st = &hostShadowDiffState{}
		r.byHost[nh] = st
	}
	r.mu.Unlock()

	st.mu.Lock()
	st.policy = pol
	st.parsedTarget = parsed
	st.maxBodyBytes = maxBody
	st.latencyWarnMS = warnMS
	st.timeout = timeout
	st.mu.Unlock()
	return nil
}

// HostMetrics returns a snapshot of shadow traffic parity and recent divergences for host.
func (r *HostShadowDiffRegistry) HostMetrics(host string) ShadowDiffMetrics {
	nh := normalizeShadowHostKey(host)
	r.mu.RLock()
	st := r.byHost[nh]
	r.mu.RUnlock()
	if st == nil {
		return ShadowDiffMetrics{ParityPct: 100.0}
	}

	st.mu.RLock()
	pol := st.policy
	st.mu.RUnlock()

	mirrored := st.mirrored.Load()
	sMatch := st.statusMatch.Load()
	sMismatch := st.statusMismatch.Load()
	bMatch := st.bodyMatch.Load()
	bMismatch := st.bodyMismatch.Load()
	sErr := st.shadowErrors.Load()
	completed := sMatch + sMismatch + sErr

	parity := 100.0
	if completed > 0 {
		exactMatches := sMatch
		if bMatch < exactMatches {
			exactMatches = bMatch
		}
		parity = float64(exactMatches) * 100.0 / float64(completed)
	}
	var avgPrim, avgShad float64
	if completed > 0 {
		avgPrim = float64(st.sumPrimaryMicros.Load()) / 1000.0 / float64(completed)
		avgShad = float64(st.sumShadowMicros.Load()) / 1000.0 / float64(completed)
	}

	st.divMu.Lock()
	divs := make([]ShadowDiffDivergence, len(st.recentDivergences))
	copy(divs, st.recentDivergences)
	st.divMu.Unlock()

	return ShadowDiffMetrics{
		Enabled:               pol.Enabled,
		TargetURL:             pol.TargetURL,
		SampleRateBps:         pol.SampleRateBps,
		EvaluatedTotal:        st.evaluated.Load(),
		MirroredTotal:         mirrored,
		StatusMatchTotal:      sMatch,
		StatusMismatchTotal:   sMismatch,
		BodyMatchTotal:        bMatch,
		BodyMismatchTotal:     bMismatch,
		ShadowErrorTotal:      sErr,
		DroppedQueueFullTotal: st.droppedQueueFull.Load(),
		ParityPct:             parity,
		AvgPrimaryLatencyMS:   avgPrim,
		AvgShadowLatencyMS:    avgShad,
		RecentDivergences:     divs,
	}
}

// WaitPending waits for all currently queued shadow comparison jobs to complete or ctx to expire.
func (r *HostShadowDiffRegistry) WaitPending(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		r.inFlightJobs.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Shutdown drains workers and closes idle shadow connections.
func (r *HostShadowDiffRegistry) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if r.closed.CompareAndSwap(false, true) {
		close(r.queue)
	}
	done := make(chan struct{})
	go func() {
		r.workerWG.Wait()
		if r.transport != nil {
			r.transport.CloseIdleConnections()
		}
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *HostShadowDiffRegistry) ensureWorkers() {
	r.startOnce.Do(func() {
		for i := 0; i < 4; i++ {
			r.workerWG.Add(1)
			go func() {
				defer r.workerWG.Done()
				for job := range r.queue {
					r.executeShadowComparison(job)
					r.inFlightJobs.Done()
				}
			}()
		}
	})
}

func isSafeHTTPMethod(m string) bool {
	switch strings.ToUpper(strings.TrimSpace(m)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

type shadowCaptureWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	hasher      hash.Hash
	remaining   int64
}

func (w *shadowCaptureWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *shadowCaptureWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	if w.remaining > 0 && len(p) > 0 {
		take := int64(len(p))
		if take > w.remaining {
			take = w.remaining
		}
		_, _ = w.hasher.Write(p[:take])
		w.remaining -= take
	}
	return w.ResponseWriter.Write(p)
}

func (w *shadowCaptureWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (w *shadowCaptureWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, fmt.Errorf("proxy: underlying ResponseWriter does not support Hijack")
}

// Wrap returns an http.Handler that streams primary responses with zero added latency while
// asynchronously teeing sampled requests to the configured dark upstream and computing parity metrics.
func (r *HostShadowDiffRegistry) Wrap(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Never mirror recursive shadow requests or WebSocket/protocol upgrades.
		if req.Header.Get("X-RawGo-Shadow-Mirror") == "true" || strings.TrimSpace(req.Header.Get("Upgrade")) != "" {
			next.ServeHTTP(w, req)
			return
		}

		nh := normalizeShadowHostKey(req.Host)
		r.mu.RLock()
		st := r.byHost[nh]
		r.mu.RUnlock()
		if st == nil {
			next.ServeHTTP(w, req)
			return
		}

		st.mu.RLock()
		pol := st.policy
		target := st.parsedTarget
		maxBody := st.maxBodyBytes
		st.mu.RUnlock()

		if !pol.Enabled || target == nil || pol.SampleRateBps <= 0 {
			next.ServeHTTP(w, req)
			return
		}
		if pol.SafeMethodsOnly && !isSafeHTTPMethod(req.Method) {
			next.ServeHTTP(w, req)
			return
		}

		st.evaluated.Add(1)
		if pol.SampleRateBps < 10000 {
			seq := st.sampleSeq.Add(1) - 1
			if int((seq*7919)%10000) >= pol.SampleRateBps {
				next.ServeHTTP(w, req)
				return
			}
		}

		var reqBodyCopy []byte
		if req.Body != nil && req.Body != http.NoBody && maxBody > 0 {
			orig := req.Body
			buf, rerr := io.ReadAll(io.LimitReader(orig, maxBody+1))
			if rerr == nil && int64(len(buf)) <= maxBody {
				reqBodyCopy = buf
				req.Body = &prefixedReadCloser{Reader: bytes.NewReader(buf), Closer: orig}
			} else {
				req.Body = &prefixedReadCloser{Reader: io.MultiReader(bytes.NewReader(buf), orig), Closer: orig}
			}
		}

		hdrClone := cloneShadowHeaders(req.Header, pol.RedactCredentials)
		hdrClone.Set("X-RawGo-Shadow-Mirror", "true")

		cw := &shadowCaptureWriter{
			ResponseWriter: w,
			status:         http.StatusOK,
			hasher:         sha256.New(),
			remaining:      maxBody,
		}
		start := time.Now()
		next.ServeHTTP(cw, req)
		primDur := time.Since(start)

		if r.closed.Load() {
			return
		}
		r.ensureWorkers()
		job := shadowDiffJob{
			hostEntry:        st,
			method:           req.Method,
			path:             req.URL.Path,
			rawQuery:         req.URL.RawQuery,
			header:           hdrClone,
			reqBody:          reqBodyCopy,
			primaryStatus:    cw.status,
			primaryBodySHA:   hex.EncodeToString(cw.hasher.Sum(nil)),
			primaryLatencyMS: float64(primDur.Microseconds()) / 1000.0,
		}

		r.inFlightJobs.Add(1)
		select {
		case r.queue <- job:
			st.mirrored.Add(1)
		default:
			r.inFlightJobs.Done()
			st.droppedQueueFull.Add(1)
		}
	})
}

func (r *HostShadowDiffRegistry) executeShadowComparison(job shadowDiffJob) {
	st := job.hostEntry
	st.mu.RLock()
	target := st.parsedTarget
	timeout := st.timeout
	maxBody := st.maxBodyBytes
	warnMS := st.latencyWarnMS
	st.mu.RUnlock()
	if target == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	outURL := *target
	outURL.Path = strings.TrimRight(outURL.Path, "/") + "/" + strings.TrimLeft(job.path, "/")
	outURL.RawQuery = job.rawQuery

	var bodyR io.Reader
	if len(job.reqBody) > 0 {
		bodyR = bytes.NewReader(job.reqBody)
	}
	sreq, err := http.NewRequestWithContext(ctx, job.method, outURL.String(), bodyR)
	if err != nil {
		st.shadowErrors.Add(1)
		recordDivergence(st, ShadowDiffDivergence{
			Timestamp:        time.Now().UTC(),
			Method:           job.method,
			Path:             job.path,
			PrimaryStatus:    job.primaryStatus,
			PrimaryLatencyMS: job.primaryLatencyMS,
			Detail:           err.Error(),
		})
		return
	}
	sreq.Header = job.header
	sreq.ContentLength = int64(len(job.reqBody))

	start := time.Now()
	resp, err := r.client.Do(sreq)
	shadDur := time.Since(start)
	shadMS := float64(shadDur.Microseconds()) / 1000.0

	st.sumPrimaryMicros.Add(uint64(max(0.0, job.primaryLatencyMS*1000.0)))
	st.sumShadowMicros.Add(uint64(max(0, shadDur.Microseconds())))

	if err != nil {
		st.shadowErrors.Add(1)
		recordDivergence(st, ShadowDiffDivergence{
			Timestamp:        time.Now().UTC(),
			Method:           job.method,
			Path:             job.path,
			PrimaryStatus:    job.primaryStatus,
			PrimaryLatencyMS: job.primaryLatencyMS,
			ShadowLatencyMS:  shadMS,
			Detail:           fmt.Sprintf("shadow upstream error: %v", err),
		})
		return
	}
	h := sha256.New()
	_, _ = io.Copy(h, io.LimitReader(resp.Body, maxBody))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	_ = resp.Body.Close()
	shadowSHA := hex.EncodeToString(h.Sum(nil))

	statusMatch := resp.StatusCode == job.primaryStatus
	bodyMatch := shadowSHA == job.primaryBodySHA
	if statusMatch {
		st.statusMatch.Add(1)
	} else {
		st.statusMismatch.Add(1)
	}
	if bodyMatch {
		st.bodyMatch.Add(1)
	} else {
		st.bodyMismatch.Add(1)
	}

	latDelta := shadMS - job.primaryLatencyMS
	if !statusMatch || !bodyMatch || latDelta > warnMS {
		detail := fmt.Sprintf("status %d vs %d", job.primaryStatus, resp.StatusCode)
		if statusMatch && !bodyMatch {
			detail = "HTTP status matched, response payload SHA-256 diverged"
		} else if statusMatch && bodyMatch {
			detail = fmt.Sprintf("shadow latency delta +%.1fms exceeded %.1fms budget", latDelta, warnMS)
		}
		recordDivergence(st, ShadowDiffDivergence{
			Timestamp:        time.Now().UTC(),
			Method:           job.method,
			Path:             job.path,
			PrimaryStatus:    job.primaryStatus,
			ShadowStatus:     resp.StatusCode,
			StatusMatched:    statusMatch,
			BodyMatched:      bodyMatch,
			PrimaryLatencyMS: job.primaryLatencyMS,
			ShadowLatencyMS:  shadMS,
			Detail:           detail,
		})
	}
}

func recordDivergence(st *hostShadowDiffState, div ShadowDiffDivergence) {
	st.divMu.Lock()
	defer st.divMu.Unlock()
	const maxRecent = 12
	st.recentDivergences = append([]ShadowDiffDivergence{div}, st.recentDivergences...)
	if len(st.recentDivergences) > maxRecent {
		st.recentDivergences = st.recentDivergences[:maxRecent]
	}
}
