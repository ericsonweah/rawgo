package security

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HostEgressFirewallPolicy configures Zero-Trust Outbound Egress & DNS Allowlisting for an environment scope.
type HostEgressFirewallPolicy struct {
	ScopeID              string   `json:"scope_id"`
	Enabled              bool     `json:"enabled"`
	Mode                 string   `json:"mode"` // "enforce" or "audit_only"
	AllowedDomains       []string `json:"allowed_domains,omitempty"`
	AllowedPorts         []int    `json:"allowed_ports,omitempty"`
	AllowedCIDRs         []string `json:"allowed_cidrs,omitempty"`
	DeniedCIDRs          []string `json:"denied_cidrs,omitempty"`
	BlockPrivateMetadata bool     `json:"block_private_metadata"`
}

// EgressDecision captures the verdict and DNS/IP forensic details of an outbound connection evaluation.
type EgressDecision struct {
	Allowed     bool      `json:"allowed"`
	Action      string    `json:"action"` // "allowed", "blocked", "audited_would_block"
	TargetURL   string    `json:"target_url"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	ResolvedIPs []string  `json:"resolved_ips,omitempty"`
	MatchedRule string    `json:"matched_rule"`
	Reason      string    `json:"reason"`
	EvaluatedAt time.Time `json:"evaluated_at"`
}

// HostEgressMetrics reports live outbound inspection counters and recent forensic audit decisions.
type HostEgressMetrics struct {
	ScopeID              string           `json:"scope_id"`
	Enabled              bool             `json:"enabled"`
	Mode                 string           `json:"mode"`
	EvaluatedCount       int64            `json:"evaluated_count"`
	AllowedCount         int64            `json:"allowed_count"`
	BlockedCount         int64            `json:"blocked_count"`
	AuditedCount         int64            `json:"audited_count"`
	MetadataBlockedCount int64            `json:"metadata_blocked_count"`
	RecentEvents         []EgressDecision `json:"recent_events,omitempty"`
}

type egressScopeSlot struct {
	policy          HostEgressFirewallPolicy
	allowedDomains  []string
	allowedPorts    map[int]struct{}
	allowedPrefixes []netip.Prefix
	deniedPrefixes  []netip.Prefix
	evaluated       atomic.Int64
	allowed         atomic.Int64
	blocked         atomic.Int64
	audited         atomic.Int64
	metadataBlocked atomic.Int64
	evMu            sync.Mutex
	events          []EgressDecision
}

// ZeroTrustEgressRegistry enforces DNS domain allowlists, CIDR policies, and cloud-metadata/RFC1918
// SSRF egress guards across customer host environments.
type ZeroTrustEgressRegistry struct {
	mu     sync.RWMutex
	scopes map[string]*egressScopeSlot
}

// NewZeroTrustEgressRegistry constructs an empty Zero-Trust outbound egress firewall registry.
func NewZeroTrustEgressRegistry() *ZeroTrustEgressRegistry {
	return &ZeroTrustEgressRegistry{
		scopes: make(map[string]*egressScopeSlot),
	}
}

// SetPolicy validates and installs or updates an outbound egress firewall policy for p.ScopeID.
func (r *ZeroTrustEgressRegistry) SetPolicy(p HostEgressFirewallPolicy) (HostEgressMetrics, error) {
	scope := strings.TrimSpace(p.ScopeID)
	if r == nil || scope == "" {
		return HostEgressMetrics{}, fmt.Errorf("%w: missing egress scope_id", ErrInvalidConfiguration)
	}
	if !p.Enabled {
		r.ClearPolicy(scope)
		return HostEgressMetrics{ScopeID: scope, Enabled: false}, nil
	}

	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode != "audit_only" {
		mode = "enforce"
	}
	p.Mode = mode
	p.ScopeID = scope

	ports := p.AllowedPorts
	if len(ports) == 0 {
		ports = []int{80, 443}
	}
	portMap := make(map[int]struct{}, len(ports))
	for _, port := range ports {
		if port < 1 || port > 65535 {
			return HostEgressMetrics{}, fmt.Errorf("%w: invalid egress port %d", ErrInvalidConfiguration, port)
		}
		portMap[port] = struct{}{}
	}

	var allowPref []netip.Prefix
	for _, raw := range p.AllowedCIDRs {
		for _, tok := range strings.Split(raw, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			pref, err := parseCIDROrIP(tok)
			if err != nil {
				return HostEgressMetrics{}, fmt.Errorf("%w: invalid allowed CIDR %q: %v", ErrInvalidConfiguration, tok, err)
			}
			allowPref = append(allowPref, pref)
		}
	}

	var denyPref []netip.Prefix
	for _, raw := range p.DeniedCIDRs {
		for _, tok := range strings.Split(raw, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			pref, err := parseCIDROrIP(tok)
			if err != nil {
				return HostEgressMetrics{}, fmt.Errorf("%w: invalid denied CIDR %q: %v", ErrInvalidConfiguration, tok, err)
			}
			denyPref = append(denyPref, pref)
		}
	}

	var doms []string
	for _, raw := range p.AllowedDomains {
		for _, tok := range strings.Split(raw, ",") {
			d := strings.ToLower(strings.TrimSpace(tok))
			d = strings.TrimSuffix(d, ".")
			if d != "" && !slices.Contains(doms, d) {
				doms = append(doms, d)
			}
		}
	}
	p.AllowedDomains = doms
	p.AllowedPorts = ports

	r.mu.Lock()
	slot := r.scopes[scope]
	if slot == nil {
		slot = &egressScopeSlot{}
		r.scopes[scope] = slot
	}
	slot.policy = p
	slot.allowedDomains = doms
	slot.allowedPorts = portMap
	slot.allowedPrefixes = allowPref
	slot.deniedPrefixes = denyPref
	r.mu.Unlock()

	return r.ScopeMetrics(scope), nil
}

// ClearPolicy removes the outbound egress policy for scopeID.
func (r *ZeroTrustEgressRegistry) ClearPolicy(scopeID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.scopes, strings.TrimSpace(scopeID))
	r.mu.Unlock()
}

// ScopeMetrics returns current outbound inspection counters and recent audit events for scopeID.
func (r *ZeroTrustEgressRegistry) ScopeMetrics(scopeID string) HostEgressMetrics {
	scope := strings.TrimSpace(scopeID)
	if r == nil || scope == "" {
		return HostEgressMetrics{ScopeID: scope}
	}
	r.mu.RLock()
	slot := r.scopes[scope]
	if slot == nil {
		r.mu.RUnlock()
		return HostEgressMetrics{ScopeID: scope}
	}
	pol := slot.policy
	r.mu.RUnlock()

	slot.evMu.Lock()
	evs := slices.Clone(slot.events)
	slot.evMu.Unlock()

	return HostEgressMetrics{
		ScopeID:              scope,
		Enabled:              pol.Enabled,
		Mode:                 pol.Mode,
		EvaluatedCount:       slot.evaluated.Load(),
		AllowedCount:         slot.allowed.Load(),
		BlockedCount:         slot.blocked.Load(),
		AuditedCount:         slot.audited.Load(),
		MetadataBlockedCount: slot.metadataBlocked.Load(),
		RecentEvents:         evs,
	}
}

// EvaluateDestination checks an outbound URL or host:port against the scope's DNS allowlist, port allowlist,
// CIDR rules, and cloud-metadata/RFC1918 protections.
func (r *ZeroTrustEgressRegistry) EvaluateDestination(
	ctx context.Context,
	scopeID string,
	target string,
	resolveDNS bool,
) EgressDecision {
	now := time.Now().UTC()
	scope := strings.TrimSpace(scopeID)
	cleanTarget := strings.TrimSpace(target)
	if !strings.Contains(cleanTarget, "://") {
		cleanTarget = "https://" + cleanTarget
	}

	r.mu.RLock()
	slot := r.scopes[scope]
	if slot == nil || !slot.policy.Enabled {
		r.mu.RUnlock()
		return EgressDecision{
			Allowed:     true,
			Action:      "allowed",
			TargetURL:   cleanTarget,
			MatchedRule: "no_policy",
			Reason:      "egress firewall not enabled for scope",
			EvaluatedAt: now,
		}
	}
	pol := slot.policy
	allowedDoms := slices.Clone(slot.allowedDomains)
	allowedPorts := slot.allowedPorts
	allowedPrefixes := slices.Clone(slot.allowedPrefixes)
	deniedPrefixes := slices.Clone(slot.deniedPrefixes)
	r.mu.RUnlock()

	slot.evaluated.Add(1)

	recordOutcome := func(violated bool, isMetadata bool, host string, port int, ips []string, rule, reason string) EgressDecision {
		dec := EgressDecision{
			Allowed:     !violated,
			Action:      "allowed",
			TargetURL:   cleanTarget,
			Host:        host,
			Port:        port,
			ResolvedIPs: ips,
			MatchedRule: rule,
			Reason:      reason,
			EvaluatedAt: now,
		}
		if violated {
			if isMetadata {
				slot.metadataBlocked.Add(1)
			}
			if pol.Mode == "audit_only" {
				dec.Allowed = true
				dec.Action = "audited_would_block"
				slot.audited.Add(1)
			} else {
				dec.Allowed = false
				dec.Action = "blocked"
				slot.blocked.Add(1)
			}
		} else {
			slot.allowed.Add(1)
		}
		slot.evMu.Lock()
		slot.events = append([]EgressDecision{dec}, slot.events...)
		if len(slot.events) > 24 {
			slot.events = slot.events[:24]
		}
		slot.evMu.Unlock()
		return dec
	}

	u, err := url.Parse(cleanTarget)
	if err != nil || u == nil || u.Hostname() == "" {
		return recordOutcome(true, false, "", 0, nil, "malformed_url", "malformed outbound URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return recordOutcome(true, false, u.Hostname(), 0, nil, "disallowed_scheme", fmt.Sprintf("scheme %q is forbidden", u.Scheme))
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	port := 80
	if scheme == "https" {
		port = 443
	}
	if pStr := u.Port(); pStr != "" {
		parsedPort, pErr := strconv.Atoi(pStr)
		if pErr != nil || parsedPort < 1 || parsedPort > 65535 {
			return recordOutcome(true, false, host, 0, nil, "invalid_port", "invalid outbound destination port")
		}
		port = parsedPort
	}
	if _, ok := allowedPorts[port]; !ok {
		return recordOutcome(true, false, host, port, nil, "port_not_allowed", fmt.Sprintf("egress port %d not in allowlist", port))
	}

	checkAddr := func(addr netip.Addr) (violated bool, isMeta bool, rule, reason string) {
		unmapped := addr.Unmap()
		for _, den := range deniedPrefixes {
			if den.Contains(unmapped) {
				return true, false, "denied_cidr", fmt.Sprintf("IP %s matched denied CIDR %s", unmapped, den)
			}
		}
		for _, alw := range allowedPrefixes {
			if alw.Contains(unmapped) {
				return false, false, "allowed_cidr", fmt.Sprintf("IP %s matched allowed CIDR %s", unmapped, alw)
			}
		}
		if pol.BlockPrivateMetadata {
			if unmapped.IsLinkLocalUnicast() || unmapped.String() == "169.254.169.254" {
				return true, true, "cloud_metadata_ssrf", fmt.Sprintf("cloud metadata link-local IP %s blocked", unmapped)
			}
			if unmapped.IsLoopback() || unmapped.IsPrivate() || unmapped.IsUnspecified() || unmapped.IsMulticast() {
				return true, true, "private_rfc1918_loopback", fmt.Sprintf("private/loopback IP %s blocked by zero-trust egress guard", unmapped)
			}
			for _, reserved := range blockedReservedPrefixes {
				if reserved.Contains(unmapped) {
					return true, true, "reserved_range", fmt.Sprintf("reserved IP %s (%s) blocked", unmapped, reserved)
				}
			}
		}
		return false, false, "", ""
	}

	if litAddr, ipErr := netip.ParseAddr(host); ipErr == nil {
		if v, meta, rule, rsn := checkAddr(litAddr); v {
			return recordOutcome(true, meta, host, port, []string{litAddr.Unmap().String()}, rule, rsn)
		}
		if len(allowedPrefixes) == 0 && len(allowedDoms) > 0 {
			return recordOutcome(true, false, host, port, []string{litAddr.Unmap().String()}, "raw_ip_denied", "direct IP literal egress denied when DNS allowlist is active")
		}
		return recordOutcome(false, false, host, port, []string{litAddr.Unmap().String()}, "allowed_cidr", "literal IP permitted by CIDR policy")
	}

	if pol.BlockPrivateMetadata && (host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "metadata.google.internal") {
		return recordOutcome(true, true, host, port, nil, "cloud_metadata_hostname", fmt.Sprintf("internal/metadata hostname %q blocked", host))
	}

	if len(allowedDoms) > 0 && !matchesEgressDomainAllowlist(host, allowedDoms) {
		return recordOutcome(true, false, host, port, nil, "dns_allowlist_miss", fmt.Sprintf("domain %q is not in egress DNS allowlist", host))
	}

	var resolved []string
	if resolveDNS {
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addrs, lErr := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", host)
		cancel()
		if lErr == nil {
			for _, a := range addrs {
				resolved = append(resolved, a.Unmap().String())
				if v, meta, rule, rsn := checkAddr(a); v {
					return recordOutcome(true, meta, host, port, resolved, rule, rsn)
				}
			}
		}
	}

	return recordOutcome(false, false, host, port, resolved, "dns_allowlist_match", fmt.Sprintf("domain %q permitted on port %d", host, port))
}

func matchesEgressDomainAllowlist(host string, patterns []string) bool {
	for _, pat := range patterns {
		if pat == "*" || host == pat {
			return true
		}
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".stripe.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		} else if strings.HasPrefix(pat, ".") {
			if strings.HasSuffix(host, pat) && len(host) > len(pat) {
				return true
			}
		}
	}
	return false
}

// ForwardCheckHandler exposes an HTTP endpoint (`GET/POST ?scope=...&target=...`) for sidecar/proxy egress checks.
func (r *ZeroTrustEgressRegistry) ForwardCheckHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		scope := strings.TrimSpace(req.URL.Query().Get("scope"))
		target := strings.TrimSpace(req.URL.Query().Get("target"))
		dec := r.EvaluateDestination(req.Context(), scope, target, false)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if !dec.Allowed {
			w.WriteHeader(http.StatusForbidden)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		_ = json.NewEncoder(w).Encode(dec)
	})
}
