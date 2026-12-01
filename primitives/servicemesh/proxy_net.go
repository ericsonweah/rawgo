package servicemesh

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultMaxShadowConcurrency is the default worker semaphore capacity for async shadow requests.
	DefaultMaxShadowConcurrency = 32
	// DefaultMaxShadowBodyBytes is the default 64 KiB body buffer cap for retries and shadow mirroring.
	DefaultMaxShadowBodyBytes = 64 << 10
	// DefaultUpstreamTimeout is the default per-attempt upstream timeout when RouteSpec.Timeout is unset.
	DefaultUpstreamTimeout = 30 * time.Second
	// DefaultShadowTimeout is the default timeout applied to background shadow requests.
	DefaultShadowTimeout = 5 * time.Second
)

var proxyCopyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32<<10)
		return &buf
	},
}

// ProxyOptions configures the SidecarProxy L7 HTTP reverse proxy data plane.
type ProxyOptions struct {
	// Transport overrides the pooled HTTP RoundTripper used to contact upstream endpoints.
	Transport http.RoundTripper
	// TLSConfig configures upstream TLS when UpstreamScheme is "https" or TLSConfig != nil.
	TLSConfig *tls.Config
	// UpstreamScheme sets the default upstream URL scheme ("http" or "https").
	UpstreamScheme string
	// DefaultTimeout bounds each upstream attempt when RouteSpec.Timeout == 0 (defaults to 30s).
	DefaultTimeout time.Duration
	// FlushInterval controls downstream response flushing for streaming bodies:
	//   == 0: auto-flushes each read chunk immediately on SSE, NDJSON, or unknown-length chunked streams
	//   >  0: flushes after every read chunk (and at most FlushInterval intervals)
	//   <  0: disables explicit chunk-level ResponseController flushing
	FlushInterval time.Duration
	// OverloadStatusCode overrides the HTTP status returned on ClusterSpec.MaxInFlight rejection (default 503).
	OverloadStatusCode int
	// ExecuteShadowRequests enables live async HTTP forwarding to RouteSpec.MirrorCluster.
	ExecuteShadowRequests bool
	// MaxShadowConcurrency bounds concurrent background shadow requests (default 32).
	MaxShadowConcurrency int
	// MaxShadowBodyBytes bounds request body buffering for shadow mirroring and retries (default 64 KiB).
	MaxShadowBodyBytes int64
	// ShadowTimeout bounds each background shadow request (default 5s).
	ShadowTimeout time.Duration
}

func (sp *SidecarProxy) sharedTransport() *http.Transport {
	sp.defaultTransportOnce.Do(func() {
		sp.defaultTransport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   5 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          256,
			MaxIdleConnsPerHost:   64,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	})
	return sp.defaultTransport
}

// ServeHTTP forwards L7 HTTP traffic using the SidecarProxy's default pooled ProxyHandler.
func (sp *SidecarProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sp.defaultHandlerOnce.Do(func() {
		sp.defaultHandler = sp.ProxyHandler(ProxyOptions{
			ExecuteShadowRequests: true,
		})
	})
	sp.defaultHandler.ServeHTTP(w, r)
}

// ProxyHandler constructs an http.Handler executing L7 route matching, cluster bulkhead admission,
// safe idempotent retries, passive outlier detection, streaming response flushing, and bounded async shadow mirroring.
func (sp *SidecarProxy) ProxyHandler(opts ProxyOptions) http.Handler {
	rt := opts.Transport
	if rt == nil {
		if opts.TLSConfig != nil {
			base := sp.sharedTransport().Clone()
			base.TLSClientConfig = opts.TLSConfig.Clone()
			rt = base
		} else {
			rt = sp.sharedTransport()
		}
	}

	scheme := strings.ToLower(strings.TrimSpace(opts.UpstreamScheme))
	if scheme == "" {
		if opts.TLSConfig != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}

	defaultTimeout := opts.DefaultTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = DefaultUpstreamTimeout
	}

	overloadCode := opts.OverloadStatusCode
	if overloadCode != http.StatusTooManyRequests && overloadCode != http.StatusServiceUnavailable {
		overloadCode = http.StatusServiceUnavailable
	}

	maxBodyBytes := opts.MaxShadowBodyBytes
	if maxBodyBytes <= 0 {
		maxBodyBytes = DefaultMaxShadowBodyBytes
	}

	shadowTimeout := opts.ShadowTimeout
	if shadowTimeout <= 0 {
		shadowTimeout = DefaultShadowTimeout
	}

	shadowSem := sp.defaultShadowSem
	if opts.MaxShadowConcurrency > 0 && opts.MaxShadowConcurrency != DefaultMaxShadowConcurrency {
		shadowSem = make(chan struct{}, opts.MaxShadowConcurrency)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sp.requestsTotal.Add(1)
		now := time.Now()
		nowNano := now.UnixNano()
		st := sp.state.Load()

		matched, clusterName, err := sp.matchRouteAndCluster(st, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}

		cl := lookupCluster(st, clusterName)
		if cl == nil {
			http.Error(w, ErrNoHealthyEndpoints.Error(), http.StatusServiceUnavailable)
			return
		}

		// Enforce ClusterSpec.MaxInFlight bulkhead admission limit
		if cl.maxInFlight > 0 {
			if !acquireClusterBulkhead(cl.inFlight, int64(cl.maxInFlight)) {
				sp.overloadRejectsTotal.Add(1)
				http.Error(w, ErrClusterOverloaded.Error(), overloadCode)
				return
			}
			defer cl.inFlight.Add(-1)
		}

		// Evaluate retry eligibility: ONLY idempotent methods or requests carrying Idempotency-Key!
		retryAllowed := isRetrySafeRequest(r)
		maxAttempts := 1
		if retryAllowed && matched.spec.MaxRetries > 0 {
			maxAttempts = 1 + matched.spec.MaxRetries
		}

		needShadow := matched.spec.MirrorCluster != ""
		var (
			bufferedBody    []byte
			hasBufferedBody bool
			streamingBody   io.Reader
			bodyTooLarge    bool
		)

		if r.Body != nil && r.Body != http.NoBody {
			if maxAttempts > 1 || (needShadow && opts.ExecuteShadowRequests) {
				buf, readErr := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
				if readErr != nil {
					http.Error(w, "servicemesh: failed to read request body", http.StatusBadRequest)
					return
				}
				if int64(len(buf)) <= maxBodyBytes {
					bufferedBody = buf
					hasBufferedBody = true
					_ = r.Body.Close()
				} else {
					// Large streaming body exceeds buffer cap: forward single-pass without retry or shadow body copy.
					bodyTooLarge = true
					maxAttempts = 1
					streamingBody = io.MultiReader(bytes.NewReader(buf), r.Body)
				}
			} else {
				streamingBody = r.Body
			}
		}

		// Trigger shadow mirror bookkeeping & optional live async shadow request
		if needShadow {
			mirrorCl := lookupCluster(st, matched.spec.MirrorCluster)
			if _, mirrorEP, mErr := selectEndpointFromCluster(mirrorCl, matched.spec.MirrorCluster, nowNano); mErr == nil {
				reqPath := ""
				if r.URL != nil {
					reqPath = r.URL.Path
				}
				sp.recordMirrorEvent(ShadowMirrorEvent{
					RouteName:      matched.spec.Name,
					MirrorCluster:  matched.spec.MirrorCluster,
					MirrorEndpoint: mirrorEP.Address,
					Path:           reqPath,
					Timestamp:      now,
				})
				if opts.ExecuteShadowRequests {
					sp.dispatchShadowRequest(
						r,
						scheme,
						mirrorEP,
						bufferedBody,
						hasBufferedBody,
						bodyTooLarge,
						rt,
						shadowSem,
						shadowTimeout,
					)
				}
			}
		}

		attemptTimeout := matched.spec.Timeout
		if attemptTimeout <= 0 {
			attemptTimeout = defaultTimeout
		}

		var (
			lastErr    error
			chosenSpec EndpointSpec
		)

		for attempt := 0; attempt < maxAttempts; attempt++ {
			if attempt > 0 {
				sp.retriesTotal.Add(1)
			}

			attemptStart := time.Now()
			epRuntime, epSpec, selErr := selectEndpointFromCluster(cl, clusterName, attemptStart.UnixNano())
			if selErr != nil {
				lastErr = selErr
				break
			}
			chosenSpec = epSpec

			attemptCtx, cancel := context.WithTimeout(r.Context(), attemptTimeout)
			outReq, buildErr := buildUpstreamRequest(attemptCtx, r, scheme, epSpec.Address, bufferedBody, hasBufferedBody, streamingBody)
			if buildErr != nil {
				cancel()
				lastErr = buildErr
				break
			}

			epRuntime.inFlight.Add(1)
			resp, roundTripErr := rt.RoundTrip(outReq)
			latency := time.Since(attemptStart)

			if roundTripErr != nil {
				epRuntime.inFlight.Add(-1)
				cancel()
				lastErr = roundTripErr
				// If downstream client itself canceled, do not penalize upstream endpoint or retry.
				if r.Context().Err() != nil {
					break
				}
				sp.RecordOutcome(clusterName, epSpec.ID, 0, latency, time.Now())
				if attempt+1 < maxAttempts {
					continue
				}
				break
			}

			sp.RecordOutcome(clusterName, epSpec.ID, resp.StatusCode, latency, time.Now())

			if isRetryableUpstreamStatus(resp.StatusCode) && attempt+1 < maxAttempts && r.Context().Err() == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				epRuntime.inFlight.Add(-1)
				cancel()
				continue
			}

			// Final response selected: sanitize hop-by-hop headers, write status, and stream body with pooled buffer.
			CopyProxyHeaders(w.Header(), resp.Header)
			w.Header().Set("X-RawGo-Mesh-Cluster", clusterName)
			epHeader := chosenSpec.ID
			if epHeader == "" {
				epHeader = chosenSpec.Address
			}
			w.Header().Set("X-RawGo-Mesh-Endpoint", epHeader)
			w.WriteHeader(resp.StatusCode)

			streamResponseBody(w, resp, opts.FlushInterval)
			_ = resp.Body.Close()
			epRuntime.inFlight.Add(-1)
			cancel()
			return
		}

		if errors.Is(lastErr, ErrNoHealthyEndpoints) {
			http.Error(w, lastErr.Error(), http.StatusServiceUnavailable)
			return
		}
		if errors.Is(lastErr, context.DeadlineExceeded) {
			http.Error(w, "servicemesh: upstream gateway timeout", http.StatusGatewayTimeout)
			return
		}
		http.Error(w, "servicemesh: upstream bad gateway", http.StatusBadGateway)
	})
}

func shouldStreamFlushImmediately(resp *http.Response, flushInterval time.Duration) bool {
	if flushInterval < 0 {
		return false
	}
	if flushInterval > 0 {
		return true
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") ||
		strings.Contains(ct, "application/x-ndjson") ||
		strings.Contains(ct, "application/jsonl") {
		return true
	}
	return resp.ContentLength < 0
}

func streamResponseBody(w http.ResponseWriter, resp *http.Response, flushInterval time.Duration) {
	if resp == nil || resp.Body == nil || resp.Body == http.NoBody {
		return
	}
	bufPtr := proxyCopyBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer proxyCopyBufPool.Put(bufPtr)

	if !shouldStreamFlushImmediately(resp, flushInterval) {
		_, _ = io.CopyBuffer(w, resp.Body, buf)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.Flush()
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			_ = rc.Flush()
		}
		if rErr != nil {
			return
		}
	}
}

func acquireClusterBulkhead(counter *atomic.Int64, limit int64) bool {
	for {
		cur := counter.Load()
		if cur >= limit {
			return false
		}
		if counter.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func isRetrySafeRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	default:
		return strings.TrimSpace(r.Header.Get("Idempotency-Key")) != ""
	}
}

func isRetryableUpstreamStatus(code int) bool {
	return code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func resolveUpstreamBaseURL(defaultScheme, endpointAddr string) (scheme, host, basePath string, err error) {
	addr := strings.TrimSpace(endpointAddr)
	if strings.Contains(addr, "://") {
		u, uerr := url.Parse(addr)
		if uerr != nil {
			return "", "", "", uerr
		}
		return u.Scheme, u.Host, strings.TrimRight(u.Path, "/"), nil
	}
	return defaultScheme, addr, "", nil
}

func buildUpstreamRequest(
	ctx context.Context,
	in *http.Request,
	defaultScheme string,
	endpointAddr string,
	bufferedBody []byte,
	hasBufferedBody bool,
	streamingBody io.Reader,
) (*http.Request, error) {
	scheme, host, basePath, err := resolveUpstreamBaseURL(defaultScheme, endpointAddr)
	if err != nil {
		return nil, err
	}

	var bodyReader io.Reader
	var contentLen int64
	if hasBufferedBody {
		bodyReader = bytes.NewReader(bufferedBody)
		contentLen = int64(len(bufferedBody))
	} else if streamingBody != nil {
		bodyReader = streamingBody
		contentLen = in.ContentLength
	}

	reqPath := "/"
	rawQuery := ""
	if in.URL != nil {
		if in.URL.Path != "" {
			reqPath = in.URL.Path
		}
		rawQuery = in.URL.RawQuery
	}
	if basePath != "" {
		if strings.HasPrefix(reqPath, "/") {
			reqPath = basePath + reqPath
		} else {
			reqPath = basePath + "/" + reqPath
		}
	}

	targetURL := &url.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     reqPath,
		RawQuery: rawQuery,
	}

	outReq, err := http.NewRequestWithContext(ctx, in.Method, targetURL.String(), bodyReader)
	if err != nil {
		return nil, err
	}
	outReq.ContentLength = contentLen
	CopyProxyHeaders(outReq.Header, in.Header)
	if clientIP, _, splitErr := net.SplitHostPort(in.RemoteAddr); splitErr == nil && clientIP != "" {
		if prior := outReq.Header.Get("X-Forwarded-For"); prior != "" {
			outReq.Header.Set("X-Forwarded-For", prior+", "+clientIP)
		} else {
			outReq.Header.Set("X-Forwarded-For", clientIP)
		}
	}
	return outReq, nil
}

func (sp *SidecarProxy) dispatchShadowRequest(
	orig *http.Request,
	defaultScheme string,
	mirrorEP EndpointSpec,
	bufferedBody []byte,
	hasBufferedBody bool,
	bodyTooLarge bool,
	rt http.RoundTripper,
	sem chan struct{},
	timeout time.Duration,
) {
	if bodyTooLarge {
		sp.shadowDroppedTotal.Add(1)
		return
	}

	sp.closeMu.RLock()
	if sp.closed {
		sp.closeMu.RUnlock()
		sp.shadowDroppedTotal.Add(1)
		return
	}
	baseShutdownCtx := sp.shutdownCtx
	if baseShutdownCtx == nil {
		baseShutdownCtx = context.Background()
	}
	select {
	case sem <- struct{}{}:
		sp.bgWg.Add(1)
		sp.closeMu.RUnlock()
	default:
		sp.closeMu.RUnlock()
		sp.shadowDroppedTotal.Add(1)
		return
	}

	// Clone immutable request metadata before returning on primary request goroutine
	method := orig.Method
	reqPath := "/"
	rawQuery := ""
	if orig.URL != nil {
		if orig.URL.Path != "" {
			reqPath = orig.URL.Path
		}
		rawQuery = orig.URL.RawQuery
	}
	clonedHeaders := make(http.Header, len(orig.Header)+1)
	CopyProxyHeaders(clonedHeaders, orig.Header)
	clonedHeaders.Set("X-RawGo-Mesh-Shadow", "true")

	var bodyCopy []byte
	if hasBufferedBody && len(bufferedBody) > 0 {
		bodyCopy = make([]byte, len(bufferedBody))
		copy(bodyCopy, bufferedBody)
	}

	sp.shadowDispatchedTotal.Add(1)

	go func() {
		defer func() {
			<-sem
			sp.bgWg.Done()
		}()

		scheme, host, basePath, err := resolveUpstreamBaseURL(defaultScheme, mirrorEP.Address)
		if err != nil {
			return
		}
		fullPath := reqPath
		if basePath != "" {
			if strings.HasPrefix(fullPath, "/") {
				fullPath = basePath + fullPath
			} else {
				fullPath = basePath + "/" + fullPath
			}
		}
		u := &url.URL{
			Scheme:   scheme,
			Host:     host,
			Path:     fullPath,
			RawQuery: rawQuery,
		}

		ctx, cancel := context.WithTimeout(baseShutdownCtx, timeout)
		defer cancel()

		var bodyReader io.Reader
		if len(bodyCopy) > 0 {
			bodyReader = bytes.NewReader(bodyCopy)
		}
		sReq, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
		if err != nil {
			return
		}
		sReq.ContentLength = int64(len(bodyCopy))
		sReq.Header = clonedHeaders

		resp, err := rt.RoundTrip(sReq)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
		_ = resp.Body.Close()
	}()
}

func isHopByHopHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection",
		"Proxy-Connection",
		"Keep-Alive",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Te",
		"Trailer",
		"Trailers",
		"Transfer-Encoding",
		"Upgrade":
		return true
	default:
		return false
	}
}

// CopyProxyHeaders copies end-to-end HTTP headers from src to dst while stripping both standard
// RFC 9110 §7.6.1 hop-by-hop headers and any header names dynamically nominated in Connection tokens.
func CopyProxyHeaders(dst, src http.Header) {
	if dst == nil || len(src) == 0 {
		return
	}
	var dynamicHop map[string]struct{}
	if connVals := src.Values("Connection"); len(connVals) > 0 {
		for _, raw := range connVals {
			for _, tok := range strings.Split(raw, ",") {
				tok = strings.TrimSpace(tok)
				if tok == "" {
					continue
				}
				if dynamicHop == nil {
					dynamicHop = make(map[string]struct{}, 4)
				}
				dynamicHop[http.CanonicalHeaderKey(tok)] = struct{}{}
			}
		}
	}

	for k, vv := range src {
		ck := http.CanonicalHeaderKey(k)
		if isHopByHopHeader(ck) {
			continue
		}
		if dynamicHop != nil {
			if _, drop := dynamicHop[ck]; drop {
				continue
			}
		}
		for _, v := range vv {
			dst.Add(ck, v)
		}
	}
}
