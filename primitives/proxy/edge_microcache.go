package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EdgeCachePolicy configures per-host HTTP edge microcaching, singleflight stampede coalescing,
// Stale-While-Revalidate, and Stale-If-Error origin shielding.
type EdgeCachePolicy struct {
	Enabled                 bool     `json:"enabled"`
	FreshTTLSec             int      `json:"fresh_ttl_sec"`
	StaleWhileRevalidateSec int      `json:"stale_while_revalidate_sec,omitempty"`
	StaleIfErrorSec         int      `json:"stale_if_error_sec,omitempty"`
	PathPrefixes            []string `json:"path_prefixes,omitempty"`
	BypassPrefixes          []string `json:"bypass_prefixes,omitempty"`
	MaxBodyBytes            int64    `json:"max_body_bytes,omitempty"`
	MaxEntries              int      `json:"max_entries,omitempty"`
	DisableCoalescing       bool     `json:"disable_coalescing,omitempty"`
}

// EdgeCacheMetrics reports cumulative cache and singleflight stampede telemetry for a host.
type EdgeCacheMetrics struct {
	HitsTotal        uint64 `json:"hits_total"`
	CoalescedTotal   uint64 `json:"coalesced_total"`
	MissesTotal      uint64 `json:"misses_total"`
	StaleServedTotal uint64 `json:"stale_served_total"`
	BypassedTotal    uint64 `json:"bypassed_total"`
	PurgedTotal      uint64 `json:"purged_total"`
	EntriesCurrent   int    `json:"entries_current"`
}

type edgeCacheEntry struct {
	reqURI         string
	statusCode     int
	headers        http.Header
	body           []byte
	etag           string
	freshUntilNano int64
	swrUntilNano   int64
	sieUntilNano   int64
	revalidating   atomic.Bool
}

type edgeCacheFlight struct {
	done        chan struct{}
	stored      *edgeCacheEntry
	staleShield *edgeCacheEntry
}

type compiledEdgeCache struct {
	raw            EdgeCachePolicy
	pathPrefixes   []string
	bypassPrefixes []string
	maxBodyBytes   int64
	maxEntries     int

	mu      sync.RWMutex
	entries map[string]*edgeCacheEntry

	flightMu sync.Mutex
	flights  map[string]*edgeCacheFlight

	hits        atomic.Uint64
	coalesced   atomic.Uint64
	misses      atomic.Uint64
	staleServed atomic.Uint64
	bypassed    atomic.Uint64
	purged      atomic.Uint64
}

// EdgeMicrocache wraps an http.Handler with lock-free per-host HTTP microcaching,
// singleflight origin-miss coalescing, ETag conditional requests, Stale-While-Revalidate,
// Stale-If-Error origin shielding, and instant purge.
type EdgeMicrocache struct {
	mu      sync.Mutex
	byHost  atomic.Pointer[map[string]*compiledEdgeCache]
	revalWG sync.WaitGroup
}

// NewEdgeMicrocache constructs a concurrency-safe EdgeMicrocache with zero background goroutines.
func NewEdgeMicrocache() *EdgeMicrocache {
	m := &EdgeMicrocache{}
	empty := make(map[string]*compiledEdgeCache)
	m.byHost.Store(&empty)
	return m
}

// WaitBackgroundRevalidations waits for any in-flight Stale-While-Revalidate refreshes to finish.
func (m *EdgeMicrocache) WaitBackgroundRevalidations() {
	if m != nil {
		m.revalWG.Wait()
	}
}

func compileEdgeCachePolicy(pol EdgeCachePolicy) (*compiledEdgeCache, error) {
	if pol.FreshTTLSec < 0 || pol.StaleWhileRevalidateSec < 0 || pol.StaleIfErrorSec < 0 {
		return nil, fmt.Errorf("proxy: negative TTL in EdgeCachePolicy")
	}
	if pol.Enabled && pol.FreshTTLSec == 0 {
		pol.FreshTTLSec = 30
	}
	var prefixes []string
	for _, p := range pol.PathPrefixes {
		if clean := strings.TrimSpace(p); clean != "" {
			prefixes = append(prefixes, clean)
		}
	}
	if len(prefixes) == 0 {
		prefixes = []string{"/"}
	}
	var bypasses []string
	for _, b := range pol.BypassPrefixes {
		if clean := strings.TrimSpace(b); clean != "" {
			bypasses = append(bypasses, clean)
		}
	}
	if len(bypasses) == 0 {
		bypasses = []string{"/.well-known/acme-challenge/"}
	}
	maxBody := pol.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 2 << 20 // 2 MiB default cap
	}
	maxEnt := pol.MaxEntries
	if maxEnt <= 0 {
		maxEnt = 512
	}
	return &compiledEdgeCache{
		raw:            pol,
		pathPrefixes:   prefixes,
		bypassPrefixes: bypasses,
		maxBodyBytes:   maxBody,
		maxEntries:     maxEnt,
		entries:        make(map[string]*edgeCacheEntry),
		flights:        make(map[string]*edgeCacheFlight),
	}, nil
}

// SetHostPolicy atomically installs or updates the EdgeCachePolicy for hosts.
func (m *EdgeMicrocache) SetHostPolicy(pol EdgeCachePolicy, hosts ...string) error {
	cc, err := compileEdgeCachePolicy(pol)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	curMap := m.byHost.Load()
	nextMap := make(map[string]*compiledEdgeCache, len(*curMap)+len(hosts))
	maps.Copy(nextMap, *curMap)
	carried := false
	for _, h := range hosts {
		nh := normalizeShieldHost(h)
		if nh != "" {
			if prev := nextMap[nh]; prev != nil && !carried {
				carried = true
				cc.hits.Store(prev.hits.Load())
				cc.coalesced.Store(prev.coalesced.Load())
				cc.misses.Store(prev.misses.Load())
				cc.staleServed.Store(prev.staleServed.Load())
				cc.bypassed.Store(prev.bypassed.Load())
				cc.purged.Store(prev.purged.Load())
			}
			nextMap[nh] = cc
		}
	}
	m.byHost.Store(&nextMap)
	return nil
}

func (m *EdgeMicrocache) lookupHost(host string) *compiledEdgeCache {
	if m == nil {
		return nil
	}
	curMap := m.byHost.Load()
	if curMap == nil || len(*curMap) == 0 {
		return nil
	}
	return (*curMap)[normalizeShieldHost(host)]
}

// Purge evicts cached entries for host matching pathPrefix (or all entries for host when pathPrefix is empty or "/").
func (m *EdgeMicrocache) Purge(host, pathPrefix string) int {
	cc := m.lookupHost(host)
	if cc == nil {
		return 0
	}
	cleanPrefix := strings.TrimSpace(pathPrefix)
	evicted := 0
	cc.mu.Lock()
	if cleanPrefix == "" || cleanPrefix == "/" {
		evicted = len(cc.entries)
		cc.entries = make(map[string]*edgeCacheEntry)
	} else {
		for k, ent := range cc.entries {
			if strings.HasPrefix(ent.reqURI, cleanPrefix) {
				delete(cc.entries, k)
				evicted++
			}
		}
	}
	cc.mu.Unlock()
	if evicted > 0 {
		cc.purged.Add(uint64(evicted))
	}
	return evicted
}

// Metrics returns cumulative EdgeCacheMetrics for host.
func (m *EdgeMicrocache) Metrics(host string) EdgeCacheMetrics {
	cc := m.lookupHost(host)
	if cc == nil {
		return EdgeCacheMetrics{}
	}
	cc.mu.RLock()
	cur := len(cc.entries)
	cc.mu.RUnlock()
	return EdgeCacheMetrics{
		HitsTotal:        cc.hits.Load(),
		CoalescedTotal:   cc.coalesced.Load(),
		MissesTotal:      cc.misses.Load(),
		StaleServedTotal: cc.staleServed.Load(),
		BypassedTotal:    cc.bypassed.Load(),
		PurgedTotal:      cc.purged.Load(),
		EntriesCurrent:   cur,
	}
}

type edgeCacheRecorder struct {
	hdr        http.Header
	statusCode int
	body       bytes.Buffer
	maxBytes   int64
	overflowed bool
	wroteHdr   bool
}

func newEdgeCacheRecorder(maxBytes int64) *edgeCacheRecorder {
	return &edgeCacheRecorder{
		hdr:        make(http.Header),
		statusCode: http.StatusOK,
		maxBytes:   maxBytes,
	}
}

func (r *edgeCacheRecorder) Header() http.Header { return r.hdr }

func (r *edgeCacheRecorder) WriteHeader(code int) {
	if !r.wroteHdr {
		r.statusCode = code
		r.wroteHdr = true
	}
}

func (r *edgeCacheRecorder) Write(b []byte) (int, error) {
	if !r.wroteHdr {
		r.statusCode = http.StatusOK
		r.wroteHdr = true
	}
	if r.maxBytes > 0 && int64(r.body.Len()+len(b)) > r.maxBytes {
		r.overflowed = true
	}
	return r.body.Write(b)
}

func cloneHeader(src http.Header) http.Header {
	dst := make(http.Header, len(src))
	for k, vals := range src {
		cp := make([]string, len(vals))
		copy(cp, vals)
		dst[k] = cp
	}
	return dst
}

func isEdgeUncacheableHeader(h http.Header) bool {
	if len(h.Values("Set-Cookie")) > 0 {
		return true
	}
	if strings.TrimSpace(h.Get("Vary")) == "*" {
		return true
	}
	cc := strings.ToLower(h.Get("Cache-Control"))
	return strings.Contains(cc, "private") || strings.Contains(cc, "no-store") || strings.Contains(cc, "no-cache")
}

func edgeETagMatches(inm, etag string) bool {
	inm = strings.TrimSpace(inm)
	if inm == "" || etag == "" {
		return false
	}
	if inm == "*" {
		return true
	}
	target := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(inm, ",") {
		cand := strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if cand == target {
			return true
		}
	}
	return false
}

func writeEdgeCacheEntry(w http.ResponseWriter, r *http.Request, ent *edgeCacheEntry, statusLabel string) {
	for k, vals := range ent.headers {
		w.Header().Del(k)
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if ent.etag != "" {
		w.Header().Set("ETag", ent.etag)
	}
	w.Header().Set("X-RawGo-Cache", statusLabel)
	if edgeETagMatches(r.Header.Get("If-None-Match"), ent.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(ent.statusCode)
	if r.Method != http.MethodHead {
		_, _ = w.Write(ent.body)
	}
}

func (cc *compiledEdgeCache) storeEntry(cacheKey, reqURI string, statusCode int, hdr http.Header, body []byte, nowNano int64) *edgeCacheEntry {
	etag := hdr.Get("ETag")
	if etag == "" {
		sum := sha256.Sum256(body)
		etag = `"sha256-` + hex.EncodeToString(sum[:16]) + `"`
	}
	freshDur := int64(time.Duration(cc.raw.FreshTTLSec) * time.Second)
	swrDur := int64(time.Duration(cc.raw.StaleWhileRevalidateSec) * time.Second)
	sieDur := int64(time.Duration(cc.raw.StaleIfErrorSec) * time.Second)

	ent := &edgeCacheEntry{
		reqURI:         reqURI,
		statusCode:     statusCode,
		headers:        cloneHeader(hdr),
		body:           append([]byte(nil), body...),
		etag:           etag,
		freshUntilNano: nowNano + freshDur,
		swrUntilNano:   nowNano + freshDur + swrDur,
		sieUntilNano:   nowNano + freshDur + max(swrDur, sieDur),
	}

	cc.mu.Lock()
	if _, exists := cc.entries[cacheKey]; !exists && len(cc.entries) >= cc.maxEntries {
		// Sweep fully expired entries first; otherwise evict earliest-expiring entry.
		var earliestKey string
		var earliestFresh int64
		swept := 0
		for k, cand := range cc.entries {
			if nowNano > cand.sieUntilNano {
				delete(cc.entries, k)
				swept++
				continue
			}
			if earliestKey == "" || cand.freshUntilNano < earliestFresh {
				earliestKey = k
				earliestFresh = cand.freshUntilNano
			}
		}
		if swept == 0 && earliestKey != "" && len(cc.entries) >= cc.maxEntries {
			delete(cc.entries, earliestKey)
		}
	}
	cc.entries[cacheKey] = ent
	cc.mu.Unlock()
	return ent
}

// Wrap returns an http.Handler enforcing per-host EdgeCachePolicy with singleflight stampede protection in front of next.
func (m *EdgeMicrocache) Wrap(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			next.ServeHTTP(w, r)
			return
		}
		cc := m.lookupHost(r.Host)
		if cc == nil || !cc.raw.Enabled {
			next.ServeHTTP(w, r)
			return
		}
		reqHost := normalizeShieldHost(r.Host)

		for _, bp := range cc.bypassPrefixes {
			if bp != "" && strings.HasPrefix(r.URL.Path, bp) {
				next.ServeHTTP(w, r)
				return
			}
		}

		matchedPrefix := false
		for _, pp := range cc.pathPrefixes {
			if pp != "" && strings.HasPrefix(r.URL.Path, pp) {
				matchedPrefix = true
				break
			}
		}
		if !matchedPrefix || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}

		reqCC := strings.ToLower(r.Header.Get("Cache-Control"))
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			strings.Contains(reqCC, "no-store") || strings.Contains(reqCC, "no-cache") {
			cc.bypassed.Add(1)
			w.Header().Set("X-RawGo-Cache", "BYPASS")
			next.ServeHTTP(w, r)
			return
		}

		cacheKey := reqHost + "|" + r.Method + "|" + r.URL.RequestURI() +
			"|acc=" + r.Header.Get("Accept") + "|enc=" + r.Header.Get("Accept-Encoding")

		nowNano := time.Now().UnixNano()
		cc.mu.RLock()
		ent := cc.entries[cacheKey]
		cc.mu.RUnlock()

		if ent != nil {
			if nowNano <= ent.freshUntilNano {
				cc.hits.Add(1)
				writeEdgeCacheEntry(w, r, ent, "HIT")
				return
			}
			if nowNano <= ent.swrUntilNano {
				cc.staleServed.Add(1)
				writeEdgeCacheEntry(w, r, ent, "STALE")
				if ent.revalidating.CompareAndSwap(false, true) {
					bgReq := r.Clone(context.Background())
					m.revalWG.Add(1)
					go func(entry *edgeCacheEntry, key string, reqCopy *http.Request) {
						defer m.revalWG.Done()
						defer entry.revalidating.Store(false)
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						rec := newEdgeCacheRecorder(cc.maxBodyBytes)
						next.ServeHTTP(rec, reqCopy.WithContext(ctx))
						if !rec.overflowed && rec.statusCode == http.StatusOK && !isEdgeUncacheableHeader(rec.hdr) {
							cc.storeEntry(key, reqCopy.URL.RequestURI(), rec.statusCode, rec.hdr, rec.body.Bytes(), time.Now().UnixNano())
						}
					}(ent, cacheKey, bgReq)
				}
				return
			}
		}

		if cc.raw.DisableCoalescing {
			m.serveOriginMissDirect(cc, next, w, r, cacheKey, ent, nowNano)
			return
		}

		// Singleflight stampede coalescing across concurrent cold/expired cache misses!
		cc.flightMu.Lock()
		// Re-check fresh entry in case a leader just completed right before we acquired flightMu.
		cc.mu.RLock()
		freshCheck := cc.entries[cacheKey]
		cc.mu.RUnlock()
		if freshCheck != nil && time.Now().UnixNano() <= freshCheck.freshUntilNano {
			cc.flightMu.Unlock()
			cc.hits.Add(1)
			writeEdgeCacheEntry(w, r, freshCheck, "HIT")
			return
		}

		if fl, inflight := cc.flights[cacheKey]; inflight {
			cc.flightMu.Unlock()
			select {
			case <-fl.done:
			case <-r.Context().Done():
				return
			}
			if fl.stored != nil {
				cc.coalesced.Add(1)
				cc.hits.Add(1)
				writeEdgeCacheEntry(w, r, fl.stored, "COALESCE-HIT")
				return
			}
			if fl.staleShield != nil {
				cc.coalesced.Add(1)
				cc.staleServed.Add(1)
				writeEdgeCacheEntry(w, r, fl.staleShield, "STALE-IF-ERROR")
				return
			}
			// Leader response was uncacheable (e.g. Set-Cookie / private / non-200): serve independently.
			m.serveOriginMissDirect(cc, next, w, r, cacheKey, ent, time.Now().UnixNano())
			return
		}

		fl := &edgeCacheFlight{done: make(chan struct{})}
		cc.flights[cacheKey] = fl
		cc.flightMu.Unlock()

		var flightClosed bool
		finishFlight := func() {
			if flightClosed {
				return
			}
			flightClosed = true
			cc.flightMu.Lock()
			delete(cc.flights, cacheKey)
			cc.flightMu.Unlock()
			close(fl.done)
		}
		defer finishFlight()

		// Detach from leader client cancellation so one disconnected browser cannot fail waiting followers.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
		defer cancel()
		rec := newEdgeCacheRecorder(cc.maxBodyBytes)
		next.ServeHTTP(rec, r.WithContext(fetchCtx))

		if (rec.statusCode == http.StatusBadGateway || rec.statusCode == http.StatusServiceUnavailable || rec.statusCode == http.StatusGatewayTimeout) &&
			ent != nil && nowNano <= ent.sieUntilNano {
			fl.staleShield = ent
			finishFlight()
			cc.staleServed.Add(1)
			writeEdgeCacheEntry(w, r, ent, "STALE-IF-ERROR")
			return
		}

		if !rec.overflowed && rec.statusCode == http.StatusOK && !isEdgeUncacheableHeader(rec.hdr) {
			stored := cc.storeEntry(cacheKey, r.URL.RequestURI(), rec.statusCode, rec.hdr, rec.body.Bytes(), time.Now().UnixNano())
			fl.stored = stored
			finishFlight()
			cc.misses.Add(1)
			writeEdgeCacheEntry(w, r, stored, "MISS")
			return
		}

		finishFlight()
		writeBypassedRecordedResponse(cc, w, r, rec)
	})
}

func (m *EdgeMicrocache) serveOriginMissDirect(cc *compiledEdgeCache, next http.Handler, w http.ResponseWriter, r *http.Request, cacheKey string, ent *edgeCacheEntry, nowNano int64) {
	rec := newEdgeCacheRecorder(cc.maxBodyBytes)
	next.ServeHTTP(rec, r)

	if (rec.statusCode == http.StatusBadGateway || rec.statusCode == http.StatusServiceUnavailable || rec.statusCode == http.StatusGatewayTimeout) &&
		ent != nil && nowNano <= ent.sieUntilNano {
		cc.staleServed.Add(1)
		writeEdgeCacheEntry(w, r, ent, "STALE-IF-ERROR")
		return
	}

	if !rec.overflowed && rec.statusCode == http.StatusOK && !isEdgeUncacheableHeader(rec.hdr) {
		stored := cc.storeEntry(cacheKey, r.URL.RequestURI(), rec.statusCode, rec.hdr, rec.body.Bytes(), time.Now().UnixNano())
		cc.misses.Add(1)
		writeEdgeCacheEntry(w, r, stored, "MISS")
		return
	}

	writeBypassedRecordedResponse(cc, w, r, rec)
}

func writeBypassedRecordedResponse(cc *compiledEdgeCache, w http.ResponseWriter, r *http.Request, rec *edgeCacheRecorder) {
	cc.bypassed.Add(1)
	for k, vals := range rec.hdr {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.Header().Set("X-RawGo-Cache", "BYPASS")
	w.WriteHeader(rec.statusCode)
	if r.Method != http.MethodHead {
		_, _ = w.Write(rec.body.Bytes())
	}
}
