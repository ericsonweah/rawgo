package proxy

import (
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EdgeShieldPolicy configures per-host or global HTTP edge protection:
// token-bucket per-IP rate limiting, CIDR allow/deny filtering, request body size caps,
// and lightweight lexical SQLi/XSS/traversal request inspection.
type EdgeShieldPolicy struct {
	Enabled                  bool     `json:"enabled"`
	RequestsPerSec           float64  `json:"requests_per_sec"`
	Burst                    int      `json:"burst"`
	AllowedCIDRs             []string `json:"allowed_cidrs,omitempty"`
	DeniedCIDRs              []string `json:"denied_cidrs,omitempty"`
	MaxBodyBytes             int64    `json:"max_body_bytes,omitempty"`
	BlockSQLiXSS             bool     `json:"block_sqli_xss,omitempty"`
	BypassPaths              []string `json:"bypass_paths,omitempty"`
	MaintenanceMode          bool     `json:"maintenance_mode,omitempty"`
	MaintenanceTitle         string   `json:"maintenance_title,omitempty"`
	MaintenanceMessage       string   `json:"maintenance_message,omitempty"`
	MaintenanceRetryAfterSec int      `json:"maintenance_retry_after_sec,omitempty"`
	MaintenanceBypassCIDRs   []string `json:"maintenance_bypass_cidrs,omitempty"`
	MaintenanceStatusURL     string   `json:"maintenance_status_url,omitempty"`
}

// EdgeShieldMetrics summarizes cumulative admission and rejection counts for an EdgeShield policy.
type EdgeShieldMetrics struct {
	AllowedTotal             uint64 `json:"allowed_total"`
	RateLimitedTotal         uint64 `json:"rate_limited_total"`
	CIDRBlockedTotal         uint64 `json:"cidr_blocked_total"`
	OversizedBodyTotal       uint64 `json:"oversized_body_total"`
	WAFBlockedTotal          uint64 `json:"waf_blocked_total"`
	MaintenanceServedTotal   uint64 `json:"maintenance_served_total"`
	MaintenanceBypassedTotal uint64 `json:"maintenance_bypassed_total"`
}

type ipBucket struct {
	tokens   float64
	lastNano int64
}

const (
	edgeShieldShardCount     = 16
	maxBucketsPerShieldShard = 1024
)

type ipLimiterShard struct {
	mu      sync.Mutex
	buckets map[string]*ipBucket
}

type compiledShieldPolicy struct {
	raw              EdgeShieldPolicy
	allowCIDRs       []netip.Prefix
	denyCIDRs        []netip.Prefix
	maintBypassCIDRs []netip.Prefix
	bypassPaths      []string
	shards           [edgeShieldShardCount]ipLimiterShard
	allowed          atomic.Uint64
	rateLimited      atomic.Uint64
	cidrBlocked      atomic.Uint64
	oversized        atomic.Uint64
	wafBlocked       atomic.Uint64
	maintServed      atomic.Uint64
	maintBypassed    atomic.Uint64
}

// EdgeShield wraps an http.Handler with hot-reloadable per-host and default HTTP protection rules.
type EdgeShield struct {
	mu          sync.RWMutex
	byHost      map[string]*compiledShieldPolicy
	defaultPol  *compiledShieldPolicy
}

// NewEdgeShield creates a concurrency-safe EdgeShield with zero background goroutines.
func NewEdgeShield() *EdgeShield {
	return &EdgeShield{
		byHost: make(map[string]*compiledShieldPolicy),
	}
}

func compileEdgeShieldPolicy(pol EdgeShieldPolicy) (*compiledShieldPolicy, error) {
	if pol.RequestsPerSec < 0 || math.IsNaN(pol.RequestsPerSec) || math.IsInf(pol.RequestsPerSec, 0) {
		return nil, fmt.Errorf("proxy: invalid requests_per_sec %v", pol.RequestsPerSec)
	}
	if pol.Burst < 0 {
		return nil, fmt.Errorf("proxy: invalid burst %d", pol.Burst)
	}
	if pol.RequestsPerSec > 0 && pol.Burst == 0 {
		pol.Burst = max(1, int(math.Ceil(pol.RequestsPerSec)))
	}
	var allowPrefixes []netip.Prefix
	for _, raw := range pol.AllowedCIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pfx, err := parseCIDROrIP(raw)
		if err != nil {
			return nil, fmt.Errorf("proxy: invalid allowed CIDR %q: %w", raw, err)
		}
		allowPrefixes = append(allowPrefixes, pfx)
	}
	var denyPrefixes []netip.Prefix
	for _, raw := range pol.DeniedCIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pfx, err := parseCIDROrIP(raw)
		if err != nil {
			return nil, fmt.Errorf("proxy: invalid denied CIDR %q: %w", raw, err)
		}
		denyPrefixes = append(denyPrefixes, pfx)
	}
	if pol.MaintenanceRetryAfterSec < 0 {
		return nil, fmt.Errorf("proxy: invalid maintenance_retry_after_sec %d", pol.MaintenanceRetryAfterSec)
	}
	var maintBypassPrefixes []netip.Prefix
	for _, raw := range pol.MaintenanceBypassCIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pfx, err := parseCIDROrIP(raw)
		if err != nil {
			return nil, fmt.Errorf("proxy: invalid maintenance bypass CIDR %q: %w", raw, err)
		}
		maintBypassPrefixes = append(maintBypassPrefixes, pfx)
	}
	bypasses := pol.BypassPaths
	if len(bypasses) == 0 {
		bypasses = []string{"/.well-known/acme-challenge/"}
	}
	cp := &compiledShieldPolicy{
		raw:              pol,
		allowCIDRs:       allowPrefixes,
		denyCIDRs:        denyPrefixes,
		maintBypassCIDRs: maintBypassPrefixes,
		bypassPaths:      bypasses,
	}
	for i := range cp.shards {
		cp.shards[i].buckets = make(map[string]*ipBucket)
	}
	return cp, nil
}

func normalizeShieldHost(host string) string {
	h := strings.TrimSpace(strings.ToLower(host))
	if sh, _, err := net.SplitHostPort(h); err == nil {
		h = sh
	}
	return strings.TrimSuffix(h, ".")
}

// SetHostPolicy atomically installs or updates the EdgeShieldPolicy for one or more hostnames.
func (s *EdgeShield) SetHostPolicy(pol EdgeShieldPolicy, hosts ...string) error {
	cp, err := compileEdgeShieldPolicy(pol)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hosts {
		nh := normalizeShieldHost(h)
		if nh != "" {
			s.byHost[nh] = cp
		}
	}
	return nil
}

// RemoveHostPolicy removes any host-specific EdgeShieldPolicy for hosts.
func (s *EdgeShield) RemoveHostPolicy(hosts ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hosts {
		delete(s.byHost, normalizeShieldHost(h))
	}
}

// SetDefaultPolicy installs or clears the fallback policy used when no host-specific policy matches.
func (s *EdgeShield) SetDefaultPolicy(pol *EdgeShieldPolicy) error {
	if pol == nil {
		s.mu.Lock()
		s.defaultPol = nil
		s.mu.Unlock()
		return nil
	}
	cp, err := compileEdgeShieldPolicy(*pol)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.defaultPol = cp
	s.mu.Unlock()
	return nil
}

// Metrics returns the cumulative counters for host (or default policy if host is empty).
func (s *EdgeShield) Metrics(host string) EdgeShieldMetrics {
	s.mu.RLock()
	cp := s.byHost[normalizeShieldHost(host)]
	if cp == nil {
		cp = s.defaultPol
	}
	s.mu.RUnlock()
	if cp == nil {
		return EdgeShieldMetrics{}
	}
	return EdgeShieldMetrics{
		AllowedTotal:             cp.allowed.Load(),
		RateLimitedTotal:         cp.rateLimited.Load(),
		CIDRBlockedTotal:         cp.cidrBlocked.Load(),
		OversizedBodyTotal:       cp.oversized.Load(),
		WAFBlockedTotal:          cp.wafBlocked.Load(),
		MaintenanceServedTotal:   cp.maintServed.Load(),
		MaintenanceBypassedTotal: cp.maintBypassed.Load(),
	}
}

func (cp *compiledShieldPolicy) allowToken(ipKey string, nowNano int64) (bool, int) {
	if cp.raw.RequestsPerSec <= 0 || cp.raw.Burst <= 0 {
		return true, 0
	}
	var fnv uint32 = 2166136261
	for i := 0; i < len(ipKey); i++ {
		fnv ^= uint32(ipKey[i])
		fnv *= 16777619
	}
	shard := &cp.shards[fnv%edgeShieldShardCount]
	shard.mu.Lock()
	defer shard.mu.Unlock()

	b, ok := shard.buckets[ipKey]
	if !ok {
		if len(shard.buckets) >= maxBucketsPerShieldShard {
			// Evict one arbitrary stale entry to bound memory under spoofed IP floods.
			for k := range shard.buckets {
				delete(shard.buckets, k)
				break
			}
		}
		b = &ipBucket{
			tokens:   float64(cp.raw.Burst - 1),
			lastNano: nowNano,
		}
		shard.buckets[ipKey] = b
		return true, int(b.tokens)
	}

	elapsedSec := float64(max(int64(0), nowNano-b.lastNano)) / float64(time.Second)
	b.lastNano = nowNano
	b.tokens = min(float64(cp.raw.Burst), b.tokens+elapsedSec*cp.raw.RequestsPerSec)
	if b.tokens < 1.0 {
		return false, 0
	}
	b.tokens -= 1.0
	return true, int(b.tokens)
}

func extractClientAddr(r *http.Request) (netip.Addr, string) {
	host := strings.TrimSpace(r.RemoteAddr)
	if sh, _, err := net.SplitHostPort(host); err == nil {
		host = sh
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		u := addr.Unmap()
		return u, u.String()
	}
	return netip.Addr{}, host
}

func hasLexicalAttackPayload(r *http.Request) bool {
	rawTarget := r.URL.RawPath
	if rawTarget == "" {
		rawTarget = r.URL.Path
	}
	decodedPath, _ := url.PathUnescape(rawTarget)
	decodedQuery, _ := url.QueryUnescape(r.URL.RawQuery)
	combined := strings.ToLower(decodedPath + "?" + decodedQuery)
	patterns := []string{
		"../", "..\\", "\x00", "%00",
		"<script", "javascript:", "onerror=", "onload=",
		"union select", "' or '1'='1", "\" or \"1\"=\"1", "sleep(", "benchmark(",
	}
	for _, pat := range patterns {
		if strings.Contains(combined, pat) {
			return true
		}
	}
	return false
}

// Wrap returns an http.Handler that enforces EdgeShield policies before forwarding to next.
func (s *EdgeShield) Wrap(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			next.ServeHTTP(w, r)
			return
		}
		reqHost := normalizeShieldHost(r.Host)
		s.mu.RLock()
		cp := s.byHost[reqHost]
		if cp == nil {
			cp = s.defaultPol
		}
		s.mu.RUnlock()

		if cp == nil || (!cp.raw.Enabled && !cp.raw.MaintenanceMode) {
			next.ServeHTTP(w, r)
			return
		}

		for _, bp := range cp.bypassPaths {
			if bp != "" && strings.HasPrefix(r.URL.Path, bp) {
				next.ServeHTTP(w, r)
				return
			}
		}

		addr, ipKey := extractClientAddr(r)
		if cp.raw.MaintenanceMode {
			if cp.matchesMaintenanceBypass(addr) {
				cp.maintBypassed.Add(1)
			} else {
				cp.maintServed.Add(1)
				serveMaintenanceCurtain(w, r, cp.raw)
				return
			}
		}

		if !cp.raw.Enabled {
			next.ServeHTTP(w, r)
			return
		}
		if addr.IsValid() {
			for _, deny := range cp.denyCIDRs {
				if deny.Contains(addr) {
					cp.cidrBlocked.Add(1)
					http.Error(w, "edge shield: client IP denied", http.StatusForbidden)
					return
				}
			}
			if len(cp.allowCIDRs) > 0 {
				permitted := false
				for _, allow := range cp.allowCIDRs {
					if allow.Contains(addr) {
						permitted = true
						break
					}
				}
				if !permitted {
					cp.cidrBlocked.Add(1)
					http.Error(w, "edge shield: client IP not in allowlist", http.StatusForbidden)
					return
				}
			}
		} else if len(cp.allowCIDRs) > 0 {
			cp.cidrBlocked.Add(1)
			http.Error(w, "edge shield: unparseable client IP", http.StatusForbidden)
			return
		}

		if cp.raw.BlockSQLiXSS && hasLexicalAttackPayload(r) {
			cp.wafBlocked.Add(1)
			http.Error(w, "edge shield: request blocked by lexical WAF policy", http.StatusForbidden)
			return
		}

		if cp.raw.MaxBodyBytes > 0 {
			if r.ContentLength > cp.raw.MaxBodyBytes {
				cp.oversized.Add(1)
				http.Error(w, "edge shield: request body exceeds maximum size", http.StatusRequestEntityTooLarge)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, cp.raw.MaxBodyBytes)
			}
		}

		if cp.raw.RequestsPerSec > 0 {
			ok, remaining := cp.allowToken(ipKey, time.Now().UnixNano())
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(cp.raw.Burst))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			if !ok {
				cp.rateLimited.Add(1)
				w.Header().Set("Retry-After", "1")
				http.Error(w, "edge shield: rate limit exceeded", http.StatusTooManyRequests)
				return
			}
		}

		cp.allowed.Add(1)
		next.ServeHTTP(w, r)
	})
}
