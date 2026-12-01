package waf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HostWAFPolicy configures OWASP-core lexical, taint, and cost-weighted admission WAF rules for an HTTP host.
type HostWAFPolicy struct {
	Host                   string             `json:"host"`
	Enabled                bool               `json:"enabled"`
	Mode                   string             `json:"mode"` // "monitor" or "enforce"
	ParanoiaScoreThreshold int                `json:"paranoia_score_threshold"`
	MaxInspectBodyBytes    int                `json:"max_inspect_body_bytes"`
	BlockCloudMetadataSSRF bool               `json:"block_cloud_metadata_ssrf"`
	ExcludedCategories     []string           `json:"excluded_categories,omitempty"`
	AllowlistIPs           []string           `json:"allowlist_ips,omitempty"`
	BypassPathPrefixes     []string           `json:"bypass_path_prefixes,omitempty"`
	CostCapacityPerIP      float64            `json:"cost_capacity_per_ip,omitempty"` // > 0 enables sharded cost-weighted 429 admission.
	CostRefillPerSec       float64            `json:"cost_refill_per_sec,omitempty"`
	CostRules              []EndpointCostRule `json:"cost_rules,omitempty"`
}

// HostWAFForensicEvent records a single blocked, rate-limited, or monitored WAF threat match on a host.
type HostWAFForensicEvent struct {
	EventID           string    `json:"event_id"`
	Host              string    `json:"host"`
	ClientIP          string    `json:"client_ip"`
	Method            string    `json:"method"`
	Path              string    `json:"path"`
	Action            string    `json:"action"` // "blocked", "rate_limited", or "monitored"
	Score             int       `json:"score"`
	MatchedCategories []string  `json:"matched_categories"`
	MatchedSummary    string    `json:"matched_summary"`
	RecordedAt        time.Time `json:"recorded_at"`
}

// HostWAFMetrics reports point-in-time counters and bounded attack forensics for a host.
type HostWAFMetrics struct {
	Host                string                 `json:"host"`
	Enabled             bool                   `json:"enabled"`
	Mode                string                 `json:"mode"`
	InspectedRequests   int64                  `json:"inspected_requests"`
	AllowedRequests     int64                  `json:"allowed_requests"`
	BlockedRequests     int64                  `json:"blocked_requests"`
	RateLimitedRequests int64                  `json:"rate_limited_requests"`
	MonitoredHits       int64                  `json:"monitored_hits"`
	SQLiHits            int64                  `json:"sqli_hits"`
	XSSHits             int64                  `json:"xss_hits"`
	SSRFHits            int64                  `json:"ssrf_hits"`
	TraversalHits       int64                  `json:"traversal_hits"`
	RecentEvents        []HostWAFForensicEvent `json:"recent_events,omitempty"`
}

type hostWAFConfig struct {
	policy        HostWAFPolicy
	excludedUpper map[string]bool
	allowNets     []*net.IPNet
	allowIPs      map[string]bool
	costPool      *shardedIPBucketPool
}

type hostWAFSlot struct {
	cfgSnap atomic.Pointer[hostWAFConfig]

	inspected   atomic.Int64
	allowed     atomic.Int64
	blocked     atomic.Int64
	rateLimited atomic.Int64
	monitored   atomic.Int64
	sqliHits    atomic.Int64
	xssHits     atomic.Int64
	ssrfHits    atomic.Int64
	travHits    atomic.Int64

	evMu   sync.Mutex
	events []HostWAFForensicEvent
}

// HostWAFRegistry provides lock-free read-path per-host OWASP-core WAF enforcement, cost admission, and shadow monitoring.
type HostWAFRegistry struct {
	mu       sync.Mutex
	hostsMap atomic.Pointer[map[string]*hostWAFSlot]
	seq      atomic.Uint64
}

// NewHostWAFRegistry creates an empty multi-host WAF registry with lock-free atomic snapshot lookup.
func NewHostWAFRegistry() *HostWAFRegistry {
	r := &HostWAFRegistry{}
	empty := make(map[string]*hostWAFSlot)
	r.hostsMap.Store(&empty)
	return r
}

func normalizeWAFHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil && hostOnly != "" {
		h = hostOnly
	}
	return strings.TrimSuffix(h, ".")
}

// SetPolicy installs or updates the WAF policy for a host, preserving existing counters when reconfigured.
func (r *HostWAFRegistry) SetPolicy(p HostWAFPolicy) {
	if r == nil {
		return
	}
	host := normalizeWAFHost(p.Host)
	if host == "" {
		return
	}
	p.Host = host
	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode != "monitor" && mode != "enforce" {
		mode = "enforce"
	}
	p.Mode = mode
	if p.ParanoiaScoreThreshold <= 0 {
		p.ParanoiaScoreThreshold = 40
	}
	if p.MaxInspectBodyBytes <= 0 {
		p.MaxInspectBodyBytes = 64 * 1024
	}
	if p.MaxInspectBodyBytes < 1024 {
		p.MaxInspectBodyBytes = 1024
	}
	if p.MaxInspectBodyBytes > 1024*1024 {
		p.MaxInspectBodyBytes = 1024 * 1024
	}

	excl := make(map[string]bool, len(p.ExcludedCategories))
	var cleanExcl []string
	for _, c := range p.ExcludedCategories {
		u := strings.ToUpper(strings.TrimSpace(c))
		if u != "" && !excl[u] {
			excl[u] = true
			cleanExcl = append(cleanExcl, u)
		}
	}
	p.ExcludedCategories = cleanExcl

	allowIPs := make(map[string]bool)
	var allowNets []*net.IPNet
	for _, entry := range p.AllowlistIPs {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if _, cidr, err := net.ParseCIDR(trimmed); err == nil && cidr != nil {
			allowNets = append(allowNets, cidr)
			continue
		}
		if ip := net.ParseIP(trimmed); ip != nil {
			allowIPs[ip.String()] = true
		}
	}

	var costPool *shardedIPBucketPool
	if p.CostCapacityPerIP > 0 {
		refill := p.CostRefillPerSec
		if refill <= 0 {
			refill = p.CostCapacityPerIP / 2.0
		}
		costPool = newShardedIPBucketPool(p.CostCapacityPerIP, refill, defaultMaxTrackedWAFIPs)
	}

	newCfg := &hostWAFConfig{
		policy:        p,
		excludedUpper: excl,
		allowNets:     allowNets,
		allowIPs:      allowIPs,
		costPool:      costPool,
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	curMap := r.hostsMap.Load()
	nextMap := make(map[string]*hostWAFSlot, len(*curMap)+1)
	maps.Copy(nextMap, *curMap)
	slot := nextMap[host]
	if slot == nil {
		slot = &hostWAFSlot{}
		nextMap[host] = slot
	}
	slot.cfgSnap.Store(newCfg)
	r.hostsMap.Store(&nextMap)
}

// ClearPolicy removes WAF inspection for host.
func (r *HostWAFRegistry) ClearPolicy(host string) {
	if r == nil {
		return
	}
	h := normalizeWAFHost(host)
	r.mu.Lock()
	defer r.mu.Unlock()
	curMap := r.hostsMap.Load()
	if _, exists := (*curMap)[h]; !exists {
		return
	}
	nextMap := make(map[string]*hostWAFSlot, len(*curMap))
	for k, v := range *curMap {
		if k != h {
			nextMap[k] = v
		}
	}
	r.hostsMap.Store(&nextMap)
}

// HostMetrics returns point-in-time WAF counters and recent forensic events for host.
func (r *HostWAFRegistry) HostMetrics(host string) HostWAFMetrics {
	h := normalizeWAFHost(host)
	if r == nil || h == "" {
		return HostWAFMetrics{Host: h}
	}
	curMap := r.hostsMap.Load()
	if curMap == nil {
		return HostWAFMetrics{Host: h}
	}
	slot := (*curMap)[h]
	if slot == nil {
		return HostWAFMetrics{Host: h}
	}
	cfg := slot.cfgSnap.Load()
	if cfg == nil {
		return HostWAFMetrics{Host: h}
	}
	pol := cfg.policy

	slot.evMu.Lock()
	evs := slices.Clone(slot.events)
	slot.evMu.Unlock()

	return HostWAFMetrics{
		Host:                h,
		Enabled:             pol.Enabled,
		Mode:                pol.Mode,
		InspectedRequests:   slot.inspected.Load(),
		AllowedRequests:     slot.allowed.Load(),
		BlockedRequests:     slot.blocked.Load(),
		RateLimitedRequests: slot.rateLimited.Load(),
		MonitoredHits:       slot.monitored.Load(),
		SQLiHits:            slot.sqliHits.Load(),
		XSSHits:             slot.xssHits.Load(),
		SSRFHits:            slot.ssrfHits.Load(),
		TraversalHits:       slot.travHits.Load(),
		RecentEvents:        evs,
	}
}

func (c *hostWAFConfig) isAllowlisted(clientIP, reqPath string) bool {
	for _, pfx := range c.policy.BypassPathPrefixes {
		clean := strings.TrimSpace(pfx)
		if clean != "" && strings.HasPrefix(reqPath, clean) {
			return true
		}
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return false
	}
	if c.allowIPs[ip.String()] {
		return true
	}
	for _, n := range c.allowNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

type wafPeekReadCloser struct {
	io.Reader
	orig io.Closer
}

func (c wafPeekReadCloser) Close() error {
	if c.orig != nil {
		return c.orig.Close()
	}
	return nil
}

// Middleware wraps an http.Handler with lock-free per-host OWASP-core WAF inspection and cost admission.
func (r *HostWAFRegistry) Middleware(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		curMap := r.hostsMap.Load()
		if curMap == nil || len(*curMap) == 0 {
			next.ServeHTTP(w, req)
			return
		}
		host := normalizeWAFHost(req.Host)
		slot := (*curMap)[host]
		if slot == nil {
			next.ServeHTTP(w, req)
			return
		}
		cfg := slot.cfgSnap.Load()
		if cfg == nil || !cfg.policy.Enabled {
			next.ServeHTTP(w, req)
			return
		}
		pol := cfg.policy
		excl := cfg.excludedUpper

		clientIP := req.RemoteAddr
		if h, _, err := net.SplitHostPort(req.RemoteAddr); err == nil && h != "" {
			clientIP = h
		}
		if xff := strings.TrimSpace(req.Header.Get("X-Forwarded-For")); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if parsed := net.ParseIP(strings.TrimSpace(first)); parsed != nil {
				clientIP = parsed.String()
			}
		}

		if cfg.isAllowlisted(clientIP, req.URL.Path) {
			slot.allowed.Add(1)
			w.Header().Set("X-RawGo-WAF-Mode", pol.Mode)
			w.Header().Set("X-RawGo-WAF-Action", "bypass")
			next.ServeHTTP(w, req)
			return
		}

		slot.inspected.Add(1)

		var bodySample string
		if req.Body != nil && req.ContentLength != 0 {
			peek, _ := io.ReadAll(io.LimitReader(req.Body, int64(pol.MaxInspectBodyBytes)))
			bodySample = string(peek)
			req.Body = wafPeekReadCloser{
				Reader: io.MultiReader(bytes.NewReader(peek), req.Body),
				orig:   req.Body,
			}
		}

		pkt := RequestPacket{
			ClientIP: clientIP,
			Method:   req.Method,
			Path:     req.URL.Path,
			RawQuery: req.URL.RawQuery,
			Headers:  req.Header,
			Body:     bodySample,
		}

		// Per-host sharded cost-weighted admission before expensive downstream work!
		if cfg.costPool != nil {
			cost := EstimatePacketCost(pkt, pol.CostRules)
			ok, _, retryAfter := cfg.costPool.consume(clientIP, cost, time.Now().UTC(), false)
			if !ok {
				ev := HostWAFForensicEvent{
					EventID:           fmt.Sprintf("wafev-%d", r.seq.Add(1)),
					Host:              host,
					ClientIP:          clientIP,
					Method:            req.Method,
					Path:              req.URL.Path,
					Action:            "rate_limited",
					Score:             pol.ParanoiaScoreThreshold,
					MatchedCategories: []string{string(CategoryCostAdmission)},
					MatchedSummary:    fmt.Sprintf("cost=%.2f exceeded host budget", cost),
					RecordedAt:        time.Now().UTC(),
				}
				slot.evMu.Lock()
				slot.events = append([]HostWAFForensicEvent{ev}, slot.events...)
				if len(slot.events) > 32 {
					slot.events = slot.events[:32]
				}
				slot.evMu.Unlock()

				if pol.Mode == "enforce" {
					slot.rateLimited.Add(1)
					w.Header().Set("X-RawGo-WAF-Mode", pol.Mode)
					w.Header().Set("X-RawGo-WAF-Action", "rate_limited")
					w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusTooManyRequests)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error":           "request cost budget exceeded",
						"event_id":        ev.EventID,
						"cost":            cost,
						"retry_after_sec": retryAfter,
					})
					return
				}
				slot.monitored.Add(1)
			}
		}

		score := 0
		catSeen := make(map[string]bool)
		var categories []string
		var summaries []string
		addHit := func(cat string, pts int, detail string) {
			u := strings.ToUpper(strings.TrimSpace(cat))
			if excl[u] {
				return
			}
			if u == string(CategorySSRF) && !pol.BlockCloudMetadataSSRF {
				return
			}
			score += pts
			if !catSeen[u] {
				catSeen[u] = true
				categories = append(categories, u)
			}
			if len(summaries) < 4 && detail != "" {
				summaries = append(summaries, detail)
			}
		}

		for _, f := range AnalyzeTaint(pkt) {
			addHit(string(f.Category), f.Score, fmt.Sprintf("%s in %s (%s)", f.RuleID, f.Location, f.MatchedText))
		}

		for _, candidate := range append(extractQueryValuesLexical(req.URL.RawQuery), bodySample) {
			if strings.TrimSpace(candidate) == "" {
				continue
			}
			if sqli := AnalyzeSQLiLexical(candidate); sqli.Detected && !catSeen[string(CategorySQLi)] {
				addHit(string(CategorySQLi), max(45, sqli.Score), fmt.Sprintf("LEX-SQLI-%s (%s)", sqli.Family, sqli.Fingerprint))
			}
			if xss := AnalyzeXSSLexical(candidate); xss.Detected && !catSeen[string(CategoryXSS)] {
				addHit(string(CategoryXSS), max(45, xss.Score), "LEX-XSS-HTML-TOKEN")
			}
		}

		rawURI := req.URL.RequestURI()
		if _, trav := CanonicalizeAndCheckPathTraversal(rawURI); trav && !catSeen[string(CategoryPathTraversal)] {
			addHit(string(CategoryPathTraversal), 50, "CRS-930110-URI-TRAVERSAL")
		}

		if pol.BlockCloudMetadataSSRF && !catSeen[string(CategorySSRF)] {
			combinedLower := strings.ToLower(NormalizePayload(req.URL.RawQuery + " " + bodySample + " " + req.Header.Get("X-Forwarded-Host") + " " + req.Header.Get("Destination")))
			for _, metaMarker := range []string{"169.254.169.254", "fd00:ec2::254", "metadata.google.internal", "100.100.100.200"} {
				if strings.Contains(combinedLower, metaMarker) {
					addHit(string(CategorySSRF), 60, "CLOUD-METADATA-SSRF ("+metaMarker+")")
					break
				}
			}
		}

		w.Header().Set("X-RawGo-WAF-Mode", pol.Mode)
		w.Header().Set("X-RawGo-WAF-Score", strconv.Itoa(score))

		if score < pol.ParanoiaScoreThreshold || len(categories) == 0 {
			slot.allowed.Add(1)
			w.Header().Set("X-RawGo-WAF-Action", "allow")
			next.ServeHTTP(w, req)
			return
		}

		for _, c := range categories {
			switch c {
			case string(CategorySQLi):
				slot.sqliHits.Add(1)
			case string(CategoryXSS):
				slot.xssHits.Add(1)
			case string(CategorySSRF):
				slot.ssrfHits.Add(1)
			case string(CategoryPathTraversal):
				slot.travHits.Add(1)
			}
		}

		action := "monitored"
		if pol.Mode == "enforce" {
			action = "blocked"
			slot.blocked.Add(1)
		} else {
			slot.monitored.Add(1)
		}

		ev := HostWAFForensicEvent{
			EventID:           fmt.Sprintf("wafev-%d", r.seq.Add(1)),
			Host:              host,
			ClientIP:          clientIP,
			Method:            req.Method,
			Path:              req.URL.Path,
			Action:            action,
			Score:             score,
			MatchedCategories: categories,
			MatchedSummary:    strings.Join(summaries, "; "),
			RecordedAt:        time.Now().UTC(),
		}
		slot.evMu.Lock()
		slot.events = append([]HostWAFForensicEvent{ev}, slot.events...)
		if len(slot.events) > 32 {
			slot.events = slot.events[:32]
		}
		slot.evMu.Unlock()

		w.Header().Set("X-RawGo-WAF-Action", action)
		if action == "blocked" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":      "request blocked by RawGo Edge WAF",
				"event_id":   ev.EventID,
				"score":      ev.Score,
				"categories": ev.MatchedCategories,
			})
			return
		}
		next.ServeHTTP(w, req)
	})
}
