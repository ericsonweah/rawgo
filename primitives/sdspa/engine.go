package sdspa

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// NavigationEvent records telemetry for an SDSPA-handled HTTP request.
type NavigationEvent struct {
	Method         string
	Path           string
	Status         int
	IsSPA          bool
	IsPrefetch     bool
	PartialReduced bool
	FullBytes      int
	WireBytes      int
	Duration       time.Duration
}

// InstrumentationHooks provides optional lock-free observability callbacks for consuming applications.
type InstrumentationHooks struct {
	OnRequest        func(ev NavigationEvent)
	OnSecurityReject func(r *http.Request, reason error)
}

// Config configures a standalone rawgo-sdspa Engine instance.
type Config struct {
	// Endpoint is the mount prefix for built-in client assets & optional SSE stream (default: "/_sdspa").
	Endpoint string
	// Version identifies the current application/asset deployment version.
	// When client X-RawGo-SPA-Version differs from Version, the server signals X-RawGo-SPA-Reload: version
	// so the browser performs a clean full-document navigation instead of executing skewed code.
	Version string
	// DefaultLayout sets the default layout key when Page.Layout is omitted (default: "default").
	DefaultLayout string
	// ExtractFragments enables automatic server-side HTML5 outlet extraction in Engine.Wrap
	// when a handler writes a full HTML document during a same-layout SDSPA request (default: true when !DisableAutoExtract).
	DisableAutoExtract bool
	// MaxBufferedHTMLBytes caps response buffering during automatic fragment extraction (default: 4 MiB).
	// Responses larger than this stream directly without in-memory extraction.
	MaxBufferedHTMLBytes int
	// AllowSameSiteSecFetch permits Sec-Fetch-Site: same-site in addition to same-origin (default: false).
	AllowSameSiteSecFetch bool
	// DisableSecFetchCheck disables Fetch Metadata enforcement (default: false; enforced by default).
	DisableSecFetchCheck bool
	// AllowExternalRedirects permits ForceReload / redirect validation to target external http/https origins.
	AllowExternalRedirects bool
	// IsAuthenticated optionally inspects r to determine if the request carries an authenticated session/principal.
	// Authenticated SDSPA responses automatically default to X-RawGo-SPA-Cache: no-store unless explicitly overridden.
	IsAuthenticated func(r *http.Request) bool
	// SessionEpochProvider optionally returns an opaque token representing the caller's auth/session epoch
	// (e.g. hash of userID or "guest") sent via X-RawGo-SPA-Epoch so the client flushes cached pages on login/logout.
	SessionEpochProvider func(r *http.Request) string

	// Optional lightweight Server-Sent Events (SSE) push channel (`/_sdspa/events`).
	// Ordinary SDSPA navigation never requires SSE or WebSockets.
	EnableSSE                 bool
	TopicAuthorizer           TopicAuthorizer
	SSEReplayCapacity         int
	SSESendBufferSize         int
	SSEMaxClients             int
	SSEHeartbeatInterval      time.Duration
	SSEDisconnectSlowConsumer bool

	// Observability hooks.
	Hooks InstrumentationHooks
}

// EngineStats exposes atomic operational metrics for an Engine instance.
type EngineStats struct {
	TotalRequests         uint64 `json:"total_requests"`
	SPANavigations        uint64 `json:"spa_navigations"`
	FullPageRequests      uint64 `json:"full_page_requests"`
	PrefetchRequests      uint64 `json:"prefetch_requests"`
	FragmentExtractions   uint64 `json:"fragment_extractions"`
	BytesSavedByFragments uint64 `json:"bytes_saved_by_fragments"`
	CrossSiteBlocked      uint64 `json:"cross_site_blocked"`
	VersionMismatches     uint64 `json:"version_mismatches"`
	ActiveSSEClients      int64  `json:"active_sse_clients"`
	SSEEventsPublished    uint64 `json:"sse_events_published"`
	SSEDroppedEvents      uint64 `json:"sse_dropped_events"`
}

type atomicStats struct {
	totalRequests         atomic.Uint64
	spaNavigations        atomic.Uint64
	fullPageRequests      atomic.Uint64
	prefetchRequests      atomic.Uint64
	fragmentExtractions   atomic.Uint64
	bytesSavedByFragments atomic.Uint64
	crossSiteBlocked      atomic.Uint64
	versionMismatches     atomic.Uint64
}

// Engine is a self-contained RawGo SDSPA coordinator with explicit resource ownership and zero global state.
type Engine struct {
	cfg                Config
	version            string
	versionHeaderSlice []string
	jsBytes            []byte
	cssBytes           []byte
	jsETag             string
	cssETag            string
	sse                *sseBroker
	hooks              atomic.Pointer[InstrumentationHooks]
	stats              atomicStats
	closed             atomic.Bool
}

// NewEngine initializes a new standalone SDSPA Engine without starting background goroutines
// or opening network sockets.
func NewEngine(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		cfg.Endpoint = "/_sdspa"
	} else {
		cfg.Endpoint = "/" + strings.Trim(strings.TrimSpace(cfg.Endpoint), "/")
	}
	if strings.TrimSpace(cfg.DefaultLayout) == "" {
		cfg.DefaultLayout = "default"
	}
	if cfg.MaxBufferedHTMLBytes <= 0 {
		cfg.MaxBufferedHTMLBytes = 4 << 20 // 4 MiB bounded buffer
	}

	jsBytes := []byte(ClientJS)
	cssBytes := []byte(ClientCSS)
	jsSum := sha256.Sum256(jsBytes)
	cssSum := sha256.Sum256(cssBytes)
	jsETag := `"` + hex.EncodeToString(jsSum[:16]) + `"`
	cssETag := `"` + hex.EncodeToString(cssSum[:16]) + `"`

	ver := strings.TrimSpace(cfg.Version)
	if ver == "" {
		combined := sha256.Sum256(append(jsSum[:], cssSum[:]...))
		ver = hex.EncodeToString(combined[:8])
	}

	var broker *sseBroker
	if cfg.EnableSSE {
		broker = newSSEBroker(cfg)
	}

	eng := &Engine{
		cfg:                cfg,
		version:            ver,
		versionHeaderSlice: []string{SanitizeHeaderValue(ver)}[:1:1],
		jsBytes:            jsBytes,
		cssBytes:           cssBytes,
		jsETag:             jsETag,
		cssETag:            cssETag,
		sse:                broker,
	}
	initialHooks := cfg.Hooks
	eng.hooks.Store(&initialHooks)
	return eng, nil
}

// SetHooks atomically updates the observability hooks for this Engine instance.
func (e *Engine) SetHooks(hooks InstrumentationHooks) {
	h := hooks
	e.hooks.Store(&h)
}

func (e *Engine) currentHooks() InstrumentationHooks {
	if h := e.hooks.Load(); h != nil {
		return *h
	}
	return InstrumentationHooks{}
}

// Endpoint returns the configured HTTP mount prefix (e.g. "/_sdspa").
func (e *Engine) Endpoint() string {
	return e.cfg.Endpoint
}

// Version returns the active deployment/asset version identifier.
func (e *Engine) Version() string {
	return e.version
}

// HeadHTML returns the <link> and <script defer> HTML tags for this Engine instance.
func (e *Engine) HeadHTML(nonce string) string {
	return string(HeadTags(e.cfg.Endpoint, e.version, nonce))
}

// Stats snapshots all Engine runtime counters atomically.
func (e *Engine) Stats() EngineStats {
	st := EngineStats{
		TotalRequests:         e.stats.totalRequests.Load(),
		SPANavigations:        e.stats.spaNavigations.Load(),
		FullPageRequests:      e.stats.fullPageRequests.Load(),
		PrefetchRequests:      e.stats.prefetchRequests.Load(),
		FragmentExtractions:   e.stats.fragmentExtractions.Load(),
		BytesSavedByFragments: e.stats.bytesSavedByFragments.Load(),
		CrossSiteBlocked:      e.stats.crossSiteBlocked.Load(),
		VersionMismatches:     e.stats.versionMismatches.Load(),
	}
	if e.sse != nil {
		st.ActiveSSEClients = e.sse.activeClients.Load()
		st.SSEEventsPublished = e.sse.published.Load()
		st.SSEDroppedEvents = e.sse.dropped.Load()
	}
	return st
}

// PushOOB broadcasts an out-of-band HTML region swap over SSE to subscribed clients on topics.
func (e *Engine) PushOOB(swap OOBSwap, topics ...string) (int, error) {
	if e.sse == nil {
		return 0, errors.New("sdspa: EnableSSE is false")
	}
	if strings.TrimSpace(swap.Target) == "" {
		return 0, errors.New("sdspa: empty OOB target")
	}
	mode := swap.Mode
	if mode == "" {
		mode = SwapMorph
	}
	return e.sse.publish(SSEMessage{
		Type:   SSEEventOOB,
		Target: swap.Target,
		Swap:   mode,
		HTML:   swap.HTML,
	}, topics...)
}

// Invalidate broadcasts a URL or path-prefix invalidation over SSE so clients evict stale prefetch entries
// and optionally soft-revalidate if currently viewing a matching path.
func (e *Engine) Invalidate(urlOrPrefix string, revalidateActive bool, topics ...string) (int, error) {
	if e.sse == nil {
		return 0, errors.New("sdspa: EnableSSE is false")
	}
	safeURL, err := ValidateSafeNavigationURL(urlOrPrefix, nil, false)
	if err != nil {
		return 0, err
	}
	return e.sse.publish(SSEMessage{
		Type:       SSEEventInvalidate,
		URL:        safeURL,
		Revalidate: revalidateActive,
	}, topics...)
}

// NotifyVersion broadcasts a new application version to connected SSE clients so subsequent navigations
// perform a clean full-page asset reload.
func (e *Engine) NotifyVersion(newVersion string, topics ...string) (int, error) {
	if e.sse == nil {
		return 0, errors.New("sdspa: EnableSSE is false")
	}
	v := SanitizeHeaderValue(strings.TrimSpace(newVersion))
	if v == "" {
		v = e.version
	}
	return e.sse.publish(SSEMessage{
		Type:    SSEEventReload,
		Version: v,
	}, topics...)
}

// PushNavigate broadcasts an authorized server-directed navigation event over SSE.
func (e *Engine) PushNavigate(targetURL string, topics ...string) (int, error) {
	if e.sse == nil {
		return 0, errors.New("sdspa: EnableSSE is false")
	}
	safeURL, err := ValidateSafeNavigationURL(targetURL, nil, e.cfg.AllowExternalRedirects)
	if err != nil {
		return 0, err
	}
	return e.sse.publish(SSEMessage{
		Type: SSEEventNavigate,
		URL:  safeURL,
	}, topics...)
}

// Shutdown gracefully closes any active SSE streams and marks the Engine closed.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.closed.Store(true)
	if e.sse != nil {
		return e.sse.shutdown(ctx)
	}
	return nil
}

// ServeHTTP serves the built-in SDSPA browser assets (`client.js`, `client.css`), health status (`health`),
// and optional SSE stream (`events`) under the configured Endpoint prefix.
func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, e.cfg.Endpoint)
	if rel == "" {
		rel = "/"
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}

	switch rel {
	case "/client.js":
		e.serveStaticAsset(w, r, "application/javascript; charset=utf-8", e.jsBytes, e.jsETag)
	case "/client.css":
		e.serveStaticAsset(w, r, "text/css; charset=utf-8", e.cssBytes, e.cssETag)
	case "/events":
		if e.sse == nil {
			http.NotFound(w, r)
			return
		}
		if !e.cfg.DisableSecFetchCheck {
			if err := ValidateFetchMetadata(r, e.cfg.AllowSameSiteSecFetch); err != nil {
				e.stats.crossSiteBlocked.Add(1)
				if hk := e.currentHooks(); hk.OnSecurityReject != nil {
					hk.OnSecurityReject(r, err)
				}
				http.Error(w, "forbidden cross-site SSE request", http.StatusForbidden)
				return
			}
		}
		e.sse.serveHTTP(w, r)
	case "/health":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": e.version,
			"stats":   e.Stats(),
		})
	default:
		http.NotFound(w, r)
	}
}

func (e *Engine) serveStaticAsset(w http.ResponseWriter, r *http.Request, contentType string, body []byte, etag string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("ETag", etag)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if strings.TrimSpace(r.URL.Query().Get("v")) == e.version {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=300, must-revalidate")
	}
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && strings.Contains(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func (e *Engine) sessionEpoch(r *http.Request) (string, bool) {
	if e == nil || e.cfg.SessionEpochProvider == nil || r == nil {
		return "", false
	}
	return SanitizeHeaderValue(strings.TrimSpace(e.cfg.SessionEpochProvider(r))), true
}

// HeadHTMLForRequest returns the HTML <head> tags to boot the SDSPA browser runtime,
// including <meta name="sdspa-epoch" content="..."> when SessionEpochProvider is configured.
func (e *Engine) HeadHTMLForRequest(r *http.Request, cspNonce string) template.HTML {
	base := string(e.HeadHTML(cspNonce))
	if ep, ok := e.sessionEpoch(r); ok {
		return template.HTML(`<meta name="sdspa-epoch" content="` + html.EscapeString(ep) + `">` + "\n" + base)
	}
	return template.HTML(base)
}

func (e *Engine) applyBaseHeaders(w http.ResponseWriter, r *http.Request, title string, policy CachePolicy) {
	h := w.Header()
	AppendVary(h, HeaderSPA, HeaderLegacySPA, HeaderOutlets, HeaderLayout, HeaderFragment, "Sec-Fetch-Site")
	h.Set(HeaderVersion, SanitizeHeaderValue(e.version))

	if r == nil {
		return
	}
	if ep, ok := e.sessionEpoch(r); ok {
		h.Set(HeaderSessionEpoch, ep)
	}
	if !IsSPARequest(r) {
		return
	}

	reqURI := r.URL.RequestURI()
	if reqURI == "" && r.URL != nil {
		reqURI = r.URL.Path
		if r.URL.RawQuery != "" {
			reqURI += "?" + r.URL.RawQuery
		}
	}
	if reqURI != "" && h.Get(HeaderURL) == "" {
		h.Set(HeaderURL, SanitizeHeaderValue(reqURI))
	}
	if cleanTitle := strings.TrimSpace(title); cleanTitle != "" && h.Get(HeaderTitle) == "" {
		h.Set(HeaderTitle, SanitizeHeaderValue(cleanTitle))
	}

	// Enforce version skew reload when client version differs from server deployment version!
	if cv := ClientVersion(r); cv != "" && cv != e.version {
		e.stats.versionMismatches.Add(1)
		h.Set(HeaderReload, "version")
		h.Set(HeaderCache, string(CacheNoStore))
		return
	}

	if h.Get(HeaderCache) == "" {
		switch policy {
		case CacheNoStore:
			h.Set(HeaderCache, string(CacheNoStore))
		case CacheAllow:
			h.Set(HeaderCache, string(CacheAllow))
		default:
			if r.Method != http.MethodGet ||
				(e.cfg.IsAuthenticated != nil && e.cfg.IsAuthenticated(r)) ||
				strings.Contains(strings.ToLower(h.Get("Cache-Control")), "no-store") {
				h.Set(HeaderCache, string(CacheNoStore))
			}
		}
	}
}

const defaultSDSPAVaryHeader = "X-RawGo-SPA, X-RawNode-SPA, X-RawGo-SPA-Outlets, X-RawGo-SPA-Layout, X-RawGo-Fragment, Sec-Fetch-Site"

var (
	sdspaStatusRecPool = sync.Pool{
		New: func() any {
			return &statusRecorder{}
		},
	}
	sdspaEpochWriterPool = sync.Pool{
		New: func() any {
			return &epochMetaWriter{}
		},
	}
)

func indexCloseHeadFold(s string) int {
	n := len(s) - 7
	for i := 0; i <= n; i++ {
		if s[i] == '<' && s[i+1] == '/' &&
			(s[i+2]|0x20) == 'h' &&
			(s[i+3]|0x20) == 'e' &&
			(s[i+4]|0x20) == 'a' &&
			(s[i+5]|0x20) == 'd' &&
			(s[i+6] == '>') {
			return i
		}
	}
	return -1
}

// Wrap wraps any standard http.Handler (such as http.ServeMux or router.Router) with:
//   - Built-in serving of `/_sdspa/client.js`, `/_sdspa/client.css`, `/_sdspa/health`, and optional `/_sdspa/events`
//   - Fetch Metadata (`Sec-Fetch-Site`) cross-site protection on SDSPA requests
//   - Automatic `Vary`, `X-RawGo-SPA-URL`, `X-RawGo-SPA-Title`, `X-RawGo-SPA-Version`, and `X-RawGo-SPA-Cache` headers
//   - Redirect URL safety validation
//   - Automatic HTML5 outlet fragment extraction on same-layout SDSPA responses under MaxBufferedHTMLBytes
func (e *Engine) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL != nil && (r.URL.Path == e.cfg.Endpoint || strings.HasPrefix(r.URL.Path, e.cfg.Endpoint+"/")) {
			e.ServeHTTP(w, r)
			return
		}

		hk := e.currentHooks()
		var start time.Time
		if hk.OnRequest != nil {
			start = time.Now()
		}
		e.stats.totalRequests.Add(1)
		isSPA := IsSPARequest(r)
		isPrefetch := IsPrefetchRequest(r)

		if isPrefetch {
			e.stats.prefetchRequests.Add(1)
			// Never allow a speculative prefetch request to execute a mutating HTTP method!
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "prefetch allowed only for GET/HEAD", http.StatusMethodNotAllowed)
				return
			}
		}

		if !e.cfg.DisableSecFetchCheck && (isSPA || isPrefetch) {
			if err := ValidateFetchMetadata(r, e.cfg.AllowSameSiteSecFetch); err != nil {
				e.stats.crossSiteBlocked.Add(1)
				if hk.OnSecurityReject != nil {
					hk.OnSecurityReject(r, err)
				}
				http.Error(w, "forbidden cross-site SDSPA subrequest", http.StatusForbidden)
				return
			}
		}

		// Tunnel, protocol-upgrade, and WebTransport Extended-CONNECT handshakes are never HTML
		// documents or SDSPA navigations; pass straight through without buffering or document headers.
		if r.Method == http.MethodConnect || firstSDSPAHeader(r.Header, "Upgrade") != "" {
			e.stats.fullPageRequests.Add(1)
			if hk.OnRequest == nil {
				next.ServeHTTP(w, r)
				return
			}
			sw := sdspaStatusRecPool.Get().(*statusRecorder)
			sw.ResponseWriter = w
			sw.status = http.StatusOK
			sw.written = 0
			next.ServeHTTP(sw, r)
			st, wr := sw.status, sw.written
			sw.ResponseWriter = nil
			sdspaStatusRecPool.Put(sw)
			hk.OnRequest(NavigationEvent{
				Method:     r.Method,
				Path:       r.URL.Path,
				Status:     st,
				IsSPA:      false,
				IsPrefetch: false,
				FullBytes:  wr,
				WireBytes:  wr,
				Duration:   time.Since(start),
			})
			return
		}

		if isSPA {
			e.stats.spaNavigations.Add(1)
		} else {
			e.stats.fullPageRequests.Add(1)
		}

		// Non-SPA requests or streaming endpoints: attach Vary + Version headers without buffering body
		// unless SessionEpochProvider is configured on an HTML-eligible GET/POST document request.
		if !isSPA {
			wHdr := w.Header()
			var slots [3]string
			if len(wHdr["Vary"]) == 0 {
				slots[0] = defaultSDSPAVaryHeader
				wHdr["Vary"] = slots[0:1:1]
			} else {
				AppendVary(wHdr, HeaderSPA, HeaderLegacySPA, HeaderOutlets, HeaderLayout, HeaderFragment, "Sec-Fetch-Site")
			}
			slots[1] = e.versionHeaderSlice[0]
			wHdr["X-Rawgo-Spa-Version"] = slots[1:2:2]
			if ep, ok := e.sessionEpoch(r); ok {
				slots[2] = ep
				wHdr["X-Rawgo-Spa-Epoch"] = slots[2:3:3]
				acc := firstSDSPAHeader(r.Header, "Accept")
				isSSE := acc != "" && containsFoldASCIISDSPA(acc, "text/event-stream")
				if (r.Method == http.MethodGet || r.Method == http.MethodPost) && !isSSE {
					ew := sdspaEpochWriterPool.Get().(*epochMetaWriter)
					ew.ResponseWriter = w
					ew.epoch = ep
					ew.maxBytes = e.cfg.MaxBufferedHTMLBytes
					ew.status = http.StatusOK
					ew.wroteHeader = false
					ew.passthrough = false
					ew.written = 0
					ew.buf.Reset()
					next.ServeHTTP(ew, r)
					written := ew.finalize()
					st := ew.status
					ew.ResponseWriter = nil
					ew.epoch = ""
					ew.buf.Reset()
					sdspaEpochWriterPool.Put(ew)
					if hk.OnRequest != nil {
						hk.OnRequest(NavigationEvent{
							Method:     r.Method,
							Path:       r.URL.Path,
							Status:     st,
							IsSPA:      false,
							IsPrefetch: isPrefetch,
							FullBytes:  written,
							WireBytes:  written,
							Duration:   time.Since(start),
						})
					}
					return
				}
			}
			if hk.OnRequest == nil {
				next.ServeHTTP(w, r)
				return
			}
			sw := sdspaStatusRecPool.Get().(*statusRecorder)
			sw.ResponseWriter = w
			sw.status = http.StatusOK
			sw.written = 0
			next.ServeHTTP(sw, r)
			st, wr := sw.status, sw.written
			sw.ResponseWriter = nil
			sdspaStatusRecPool.Put(sw)
			hk.OnRequest(NavigationEvent{
				Method:     r.Method,
				Path:       r.URL.Path,
				Status:     st,
				IsSPA:      false,
				IsPrefetch: isPrefetch,
				FullBytes:  wr,
				WireBytes:  wr,
				Duration:   time.Since(start),
			})
			return
		}

		// SDSPA request: capture up to MaxBufferedHTMLBytes so we can inspect <title>/outlets & validate redirects
		capW := &spaCaptureWriter{
			ResponseWriter: w,
			engine:         e,
			req:            r,
			maxBytes:       e.cfg.MaxBufferedHTMLBytes,
			status:         http.StatusOK,
		}
		next.ServeHTTP(capW, r)
		fullBytes, wireBytes, reduced := capW.finalize()

		if hk := e.currentHooks(); hk.OnRequest != nil {
			hk.OnRequest(NavigationEvent{
				Method:         r.Method,
				Path:           r.URL.Path,
				Status:         capW.status,
				IsSPA:          true,
				IsPrefetch:     isPrefetch,
				PartialReduced: reduced,
				FullBytes:      fullBytes,
				WireBytes:      wireBytes,
				Duration:       time.Since(start),
			})
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status  int
	written int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	n, err := s.ResponseWriter.Write(p)
	s.written += n
	return n, err
}

func (s *statusRecorder) Flush() {
	if err := http.NewResponseController(s.ResponseWriter).Flush(); err != nil {
		if f, ok := s.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (s *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if conn, rw, err := http.NewResponseController(s.ResponseWriter).Hijack(); err == nil {
		return conn, rw, nil
	}
	if hj, ok := s.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errors.New("sdspa: underlying ResponseWriter does not implement http.Hijacker")
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

type epochMetaWriter struct {
	http.ResponseWriter
	epoch       string
	maxBytes    int
	status      int
	wroteHeader bool
	passthrough bool
	buf         bytes.Buffer
	written     int
}

func (w *epochMetaWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *epochMetaWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.status = code
	w.wroteHeader = true
	hdr := w.Header()
	ct := firstSDSPAHeader(hdr, "Content-Type")
	if code < 200 || code == http.StatusNoContent || code == http.StatusNotModified ||
		(code >= 300 && code <= 399) ||
		firstSDSPAHeader(hdr, "Upgrade") != "" ||
		firstSDSPAHeader(hdr, "Sec-Webtransport-Http3-Draft") != "" ||
		containsFoldASCIISDSPA(ct, "text/event-stream") ||
		(ct != "" && !containsFoldASCIISDSPA(ct, "text/html") && !containsFoldASCIISDSPA(ct, "application/xhtml+xml")) {
		w.passthrough = true
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *epochMetaWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if w.Header().Get("Content-Type") == "" {
			sniff := p
			if len(sniff) > 512 {
				sniff = sniff[:512]
			}
			w.Header().Set("Content-Type", http.DetectContentType(sniff))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.passthrough {
		n, err := w.ResponseWriter.Write(p)
		w.written += n
		return n, err
	}
	if w.buf.Len()+len(p) > w.maxBytes {
		w.passthrough = true
		w.ResponseWriter.WriteHeader(w.status)
		if w.buf.Len() > 0 {
			n0, _ := w.ResponseWriter.Write(w.buf.Bytes())
			w.written += n0
			w.buf.Reset()
		}
		n, err := w.ResponseWriter.Write(p)
		w.written += n
		return n, err
	}
	return w.buf.Write(p)
}

func (w *epochMetaWriter) Flush() {
	if !w.passthrough && (w.wroteHeader || w.buf.Len() > 0) {
		w.passthrough = true
		if !w.wroteHeader {
			w.status = http.StatusOK
			w.wroteHeader = true
		}
		w.ResponseWriter.WriteHeader(w.status)
		if w.buf.Len() > 0 {
			n0, _ := w.ResponseWriter.Write(w.buf.Bytes())
			w.written += n0
			w.buf.Reset()
		}
	}
	if err := http.NewResponseController(w.ResponseWriter).Flush(); err != nil {
		if f, ok := w.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (w *epochMetaWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack(); err == nil {
		return conn, rw, nil
	}
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errors.New("sdspa: underlying ResponseWriter does not implement http.Hijacker")
}

func (w *epochMetaWriter) finalize() int {
	if w.passthrough {
		return w.written
	}
	if w.buf.Len() == 0 {
		if !w.wroteHeader {
			w.status = http.StatusOK
		}
		w.ResponseWriter.WriteHeader(w.status)
		return 0
	}
	raw := w.buf.String()
	if w.epoch != "" && !strings.Contains(raw, `name="sdspa-epoch"`) {
		if idx := indexCloseHeadFold(raw); idx >= 0 {
			meta := `<meta name="sdspa-epoch" content="` + html.EscapeString(w.epoch) + `">`
			raw = raw[:idx] + meta + raw[idx:]
			delete(w.Header(), "Content-Length")
		}
	}
	if !w.wroteHeader {
		w.status = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(w.status)
	n, _ := w.ResponseWriter.Write([]byte(raw))
	w.written += n
	return w.written
}

type spaCaptureWriter struct {
	http.ResponseWriter
	engine      *Engine
	req         *http.Request
	maxBytes    int
	status      int
	wroteHeader bool
	streaming   bool
	buf         bytes.Buffer
	streamedLen int
}

func (c *spaCaptureWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

func (c *spaCaptureWriter) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.status = code
	c.wroteHeader = true

	// Validate redirect Location headers against unsafe schemes or open redirects
	if code >= 300 && code <= 399 {
		loc := c.Header().Get("Location")
		if loc != "" {
			safeLoc, err := ValidateSafeNavigationURL(loc, c.req, c.engine.cfg.AllowExternalRedirects)
			if err != nil {
				c.Header().Del("Location")
				c.status = http.StatusBadRequest
				c.streaming = true
				c.engine.applyBaseHeaders(c.ResponseWriter, c.req, "", CacheNoStore)
				c.ResponseWriter.WriteHeader(http.StatusBadRequest)
				return
			}
			c.Header().Set("Location", safeLoc)
		}
		c.streaming = true
		c.engine.applyBaseHeaders(c.ResponseWriter, c.req, "", CacheNoStore)
		c.ResponseWriter.WriteHeader(code)
		return
	}

	ct := strings.ToLower(c.Header().Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "text/html") && !strings.Contains(ct, "application/xhtml+xml") {
		c.streaming = true
		c.engine.applyBaseHeaders(c.ResponseWriter, c.req, "", CacheNoStore)
		c.ResponseWriter.WriteHeader(code)
	}
}

func (c *spaCaptureWriter) Write(p []byte) (int, error) {
	if !c.wroteHeader {
		if c.Header().Get("Content-Type") == "" {
			sniff := p
			if len(sniff) > 512 {
				sniff = sniff[:512]
			}
			c.Header().Set("Content-Type", http.DetectContentType(sniff))
		}
		c.WriteHeader(http.StatusOK)
	}
	if c.streaming {
		n, err := c.ResponseWriter.Write(p)
		c.streamedLen += n
		return n, err
	}
	if c.buf.Len()+len(p) > c.maxBytes {
		// Exceeds MaxBufferedHTMLBytes -> flush buffered bytes and switch seamlessly to streaming!
		c.streaming = true
		c.engine.applyBaseHeaders(c.ResponseWriter, c.req, "", CacheAuto)
		c.ResponseWriter.WriteHeader(c.status)
		if c.buf.Len() > 0 {
			written, _ := c.ResponseWriter.Write(c.buf.Bytes())
			c.streamedLen += written
			c.buf.Reset()
		}
		n, err := c.ResponseWriter.Write(p)
		c.streamedLen += n
		return n, err
	}
	return c.buf.Write(p)
}

func (c *spaCaptureWriter) Flush() {
	if !c.streaming && c.buf.Len() > 0 {
		// Handler explicitly flushed (e.g. streaming chunked HTML or SSE) -> switch to pass-through streaming
		c.streaming = true
		c.engine.applyBaseHeaders(c.ResponseWriter, c.req, "", CacheNoStore)
		c.ResponseWriter.WriteHeader(c.status)
		written, _ := c.ResponseWriter.Write(c.buf.Bytes())
		c.streamedLen += written
		c.buf.Reset()
	}
	if err := http.NewResponseController(c.ResponseWriter).Flush(); err != nil {
		if f, ok := c.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (c *spaCaptureWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if conn, rw, err := http.NewResponseController(c.ResponseWriter).Hijack(); err == nil {
		return conn, rw, nil
	}
	if hj, ok := c.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errors.New("sdspa: underlying ResponseWriter does not implement http.Hijacker")
}

func (c *spaCaptureWriter) finalize() (fullBytes int, wireBytes int, reduced bool) {
	if c.streaming {
		return c.streamedLen, c.streamedLen, false
	}
	rawHTML := c.buf.String()
	fullBytes = len(rawHTML)

	// Already extracted by RenderPage?
	if c.Header().Get(HeaderExtracted) == "1" {
		c.engine.applyBaseHeaders(c.ResponseWriter, c.req, "", CacheAuto)
		c.ResponseWriter.WriteHeader(c.status)
		n, _ := c.ResponseWriter.Write(c.buf.Bytes())
		return fullBytes, n, true
	}

	doc := AnalyzeHTML(rawHTML)
	c.engine.applyBaseHeaders(c.ResponseWriter, c.req, doc.Title, CacheAuto)

	// Perform automatic fragment reduction when:
	// 1) Auto-extraction is enabled,
	// 2) No full-reload header was triggered (e.g. version skew),
	// 3) Client layout matches document layout (or client didn't enforce a mismatched layout),
	// 4) Document is a full HTML page containing at least one SDSPA outlet.
	clientLayout := ActiveLayout(c.req)
	reqOutlets := RequestedOutlets(c.req)
	layoutCompatible := clientLayout == "" || doc.Layout == "" || clientLayout == doc.Layout
	if !c.engine.cfg.DisableAutoExtract &&
		len(reqOutlets) > 0 &&
		c.Header().Get(HeaderReload) == "" &&
		(c.status == http.StatusOK || c.status == http.StatusUnprocessableEntity) &&
		layoutCompatible &&
		doc.IsFullDocument &&
		len(doc.Outlets) > 0 {
		if partial, ok := BuildPartialHTML(doc, reqOutlets); ok && len(partial) < fullBytes {
			c.Header().Set(HeaderExtracted, "1")
			c.ResponseWriter.WriteHeader(c.status)
			n, _ := c.ResponseWriter.Write([]byte(partial))
			c.engine.stats.fragmentExtractions.Add(1)
			c.engine.stats.bytesSavedByFragments.Add(uint64(fullBytes - len(partial)))
			return fullBytes, n, true
		}
	}

	c.ResponseWriter.WriteHeader(c.status)
	n, _ := c.ResponseWriter.Write(c.buf.Bytes())
	return fullBytes, n, false
}
