package waf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HostWAFPolicy configures OWASP-core lexical & taint WAF inspection for an HTTP host.
type HostWAFPolicy struct {
	Host                   string   `json:"host"`
	Enabled                bool     `json:"enabled"`
	Mode                   string   `json:"mode"` // "monitor" or "enforce"
	ParanoiaScoreThreshold int      `json:"paranoia_score_threshold"`
	MaxInspectBodyBytes    int      `json:"max_inspect_body_bytes"`
	BlockCloudMetadataSSRF bool     `json:"block_cloud_metadata_ssrf"`
	ExcludedCategories     []string `json:"excluded_categories,omitempty"`
	AllowlistIPs           []string `json:"allowlist_ips,omitempty"`
	BypassPathPrefixes     []string `json:"bypass_path_prefixes,omitempty"`
}

// HostWAFForensicEvent records a single blocked or monitored WAF threat match on a host.
type HostWAFForensicEvent struct {
	EventID           string    `json:"event_id"`
	Host              string    `json:"host"`
	ClientIP          string    `json:"client_ip"`
	Method            string    `json:"method"`
	Path              string    `json:"path"`
	Action            string    `json:"action"` // "blocked" or "monitored"
	Score             int       `json:"score"`
	MatchedCategories []string  `json:"matched_categories"`
	MatchedSummary    string    `json:"matched_summary"`
	RecordedAt        time.Time `json:"recorded_at"`
}

// HostWAFMetrics reports point-in-time counters and bounded attack forensics for a host.
type HostWAFMetrics struct {
	Host              string                 `json:"host"`
	Enabled           bool                   `json:"enabled"`
	Mode              string                 `json:"mode"`
	InspectedRequests int64                  `json:"inspected_requests"`
	AllowedRequests   int64                  `json:"allowed_requests"`
	BlockedRequests   int64                  `json:"blocked_requests"`
	MonitoredHits     int64                  `json:"monitored_hits"`
	SQLiHits          int64                  `json:"sqli_hits"`
	XSSHits           int64                  `json:"xss_hits"`
	SSRFHits          int64                  `json:"ssrf_hits"`
	TraversalHits     int64                  `json:"traversal_hits"`
	RecentEvents      []HostWAFForensicEvent `json:"recent_events,omitempty"`
}

type hostWAFSlot struct {
	policy        HostWAFPolicy
	excludedUpper map[string]bool
	allowNets     []*net.IPNet
	allowIPs      map[string]bool

	inspected atomic.Int64
	allowed   atomic.Int64
	blocked   atomic.Int64
	monitored atomic.Int64
	sqliHits  atomic.Int64
	xssHits   atomic.Int64
	ssrfHits  atomic.Int64
	travHits  atomic.Int64

	evMu   sync.Mutex
	events []HostWAFForensicEvent
}

// HostWAFRegistry provides concurrency-safe per-host OWASP-core WAF enforcement and shadow monitoring.
type HostWAFRegistry struct {
	mu    sync.RWMutex
	hosts map[string]*hostWAFSlot
	seq   atomic.Uint64
}

// NewHostWAFRegistry creates an empty multi-host WAF registry.
func NewHostWAFRegistry() *HostWAFRegistry {
	return &HostWAFRegistry{
		hosts: make(map[string]*hostWAFSlot),
	}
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

	r.mu.Lock()
	existing := r.hosts[host]
	if existing == nil {
		existing = &hostWAFSlot{}
		r.hosts[host] = existing
	}
	existing.policy = p
	existing.excludedUpper = excl
	existing.allowNets = allowNets
	existing.allowIPs = allowIPs
	r.mu.Unlock()
}

// ClearPolicy removes WAF inspection for host.
func (r *HostWAFRegistry) ClearPolicy(host string) {
	if r == nil {
		return
	}
	h := normalizeWAFHost(host)
	r.mu.Lock()
	delete(r.hosts, h)
	r.mu.Unlock()
}

// HostMetrics returns point-in-time WAF counters and recent forensic events for host.
func (r *HostWAFRegistry) HostMetrics(host string) HostWAFMetrics {
	h := normalizeWAFHost(host)
	if r == nil || h == "" {
		return HostWAFMetrics{Host: h}
	}
	r.mu.RLock()
	slot := r.hosts[h]
	if slot == nil {
		r.mu.RUnlock()
		return HostWAFMetrics{Host: h}
	}
	pol := slot.policy
	r.mu.RUnlock()

	slot.evMu.Lock()
	evs := slices.Clone(slot.events)
	slot.evMu.Unlock()

	return HostWAFMetrics{
		Host:              h,
		Enabled:           pol.Enabled,
		Mode:              pol.Mode,
		InspectedRequests: slot.inspected.Load(),
		AllowedRequests:   slot.allowed.Load(),
		BlockedRequests:   slot.blocked.Load(),
		MonitoredHits:     slot.monitored.Load(),
		SQLiHits:          slot.sqliHits.Load(),
		XSSHits:           slot.xssHits.Load(),
		SSRFHits:          slot.ssrfHits.Load(),
		TraversalHits:     slot.travHits.Load(),
		RecentEvents:      evs,
	}
}

func (s *hostWAFSlot) isAllowlisted(clientIP, reqPath string, pol HostWAFPolicy) bool {
	for _, pfx := range pol.BypassPathPrefixes {
		clean := strings.TrimSpace(pfx)
		if clean != "" && strings.HasPrefix(reqPath, clean) {
			return true
		}
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return false
	}
	if s.allowIPs[ip.String()] {
		return true
	}
	for _, n := range s.allowNets {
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

// Middleware wraps an http.Handler with per-host OWASP-core WAF inspection.
func (r *HostWAFRegistry) Middleware(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := normalizeWAFHost(req.Host)
		r.mu.RLock()
		slot := r.hosts[host]
		var pol HostWAFPolicy
		var excl map[string]bool
		if slot != nil {
			pol = slot.policy
			excl = slot.excludedUpper
		}
		r.mu.RUnlock()

		if slot == nil || !pol.Enabled {
			next.ServeHTTP(w, req)
			return
		}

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

		if slot.isAllowlisted(clientIP, req.URL.Path, pol) {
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

		// Zero-ReDoS O(n) lexical SQLi & XSS analysis across query values and body sample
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

		// Canonical multi-pass path traversal check on raw request URI
		rawURI := req.URL.RequestURI()
		if _, trav := CanonicalizeAndCheckPathTraversal(rawURI); trav && !catSeen[string(CategoryPathTraversal)] {
			addHit(string(CategoryPathTraversal), 50, "CRS-930110-URI-TRAVERSAL")
		}

		// Explicit IPv6/AWS/GCP cloud-metadata SSRF check across headers, query, and body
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
