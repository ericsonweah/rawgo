package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// BehavioralSandboxProfile defines eBPF/seccomp-style per-service filesystem, network port,
// binary execution, and syscall capability bounds with optional automatic workload quarantine.
type BehavioralSandboxProfile struct {
	ScopeID                  string   `json:"scope_id"`
	Enabled                  bool     `json:"enabled"`
	Mode                     string   `json:"mode"` // "enforce" or "audit_only"
	AllowedExecPaths         []string `json:"allowed_exec_paths,omitempty"`
	AllowedWritePrefixes     []string `json:"allowed_write_prefixes,omitempty"`
	AllowedNetPorts          []int    `json:"allowed_net_ports,omitempty"`
	DeniedSyscalls           []string `json:"denied_syscalls,omitempty"`
	AutoQuarantineOnCritical bool     `json:"auto_quarantine_on_critical"`
}

// BehavioralEvent describes an observed or candidate process/kernel operation evaluated against a sandbox profile.
type BehavioralEvent struct {
	WorkloadID string `json:"workload_id"`
	Category   string `json:"category"` // "syscall", "exec", "file_write", "net_connect"
	Syscall    string `json:"syscall,omitempty"`
	TargetPath string `json:"target_path,omitempty"`
	TargetPort int    `json:"target_port,omitempty"`
	PID        int    `json:"pid,omitempty"`
}

// BehavioralVerdict records the capability/syscall verdict, severity, quarantine transition, and HMAC receipt.
type BehavioralVerdict struct {
	Allowed     bool      `json:"allowed"`
	Action      string    `json:"action"`   // "allowed", "blocked", "quarantined", "audited_would_block"
	Severity    string    `json:"severity"` // "info", "high", "critical"
	Category    string    `json:"category"`
	Subject     string    `json:"subject"`
	WorkloadID  string    `json:"workload_id"`
	MatchedRule string    `json:"matched_rule"`
	Reason      string    `json:"reason"`
	Quarantined bool      `json:"quarantined"`
	EvaluatedAt time.Time `json:"evaluated_at"`
	ReceiptHMAC string    `json:"receipt_hmac"`
}

// BehavioralSandboxMetrics reports live eBPF/seccomp capability enforcement counters and quarantine status.
type BehavioralSandboxMetrics struct {
	ScopeID                  string              `json:"scope_id"`
	Enabled                  bool                `json:"enabled"`
	Mode                     string              `json:"mode"`
	AutoQuarantineOnCritical bool                `json:"auto_quarantine_on_critical"`
	Quarantined              bool                `json:"quarantined"`
	QuarantinedWorkloads     []string            `json:"quarantined_workloads,omitempty"`
	EvaluatedCount           int64               `json:"evaluated_count"`
	AllowedCount             int64               `json:"allowed_count"`
	BlockedCount             int64               `json:"blocked_count"`
	CriticalViolationCount   int64               `json:"critical_violation_count"`
	AuditedCount             int64               `json:"audited_count"`
	RecentEvents             []BehavioralVerdict `json:"recent_events,omitempty"`
}

type sandboxScopeSlot struct {
	profile              BehavioralSandboxProfile
	allowedExec          map[string]struct{}
	allowedWritePrefixes []string
	allowedPorts         map[int]struct{}
	deniedSyscalls       map[string]struct{}
	evaluated            atomic.Int64
	allowed              atomic.Int64
	blocked              atomic.Int64
	critical             atomic.Int64
	audited              atomic.Int64
	qMu                  sync.RWMutex
	quarantinedScope     bool
	quarantinedWorkloads map[string]time.Time
	evMu                 sync.Mutex
	events               []BehavioralVerdict
}

// BehavioralSandboxRegistry manages eBPF/seccomp-style behavioral sandboxing profiles,
// violation telemetry, and automatic workload quarantine across host/service scopes.
type BehavioralSandboxRegistry struct {
	mu     sync.RWMutex
	scopes map[string]*sandboxScopeSlot
	secret []byte
}

// NewBehavioralSandboxRegistry creates a BehavioralSandboxRegistry with an HMAC receipt signing secret.
func NewBehavioralSandboxRegistry(secret []byte) *BehavioralSandboxRegistry {
	key := make([]byte, len(secret))
	copy(key, secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			key = []byte("rawgo-security-sandbox-default-hmac")
		}
	}
	return &BehavioralSandboxRegistry{
		scopes: make(map[string]*sandboxScopeSlot),
		secret: key,
	}
}

// DefaultBehavioralSandboxProfile returns hardened capability & syscall defaults for a service scope.
func DefaultBehavioralSandboxProfile(scopeID string) BehavioralSandboxProfile {
	return BehavioralSandboxProfile{
		ScopeID:                  strings.TrimSpace(scopeID),
		Enabled:                  true,
		Mode:                     "enforce",
		AllowedExecPaths:         []string{"/usr/local/bin/app", "/usr/bin/env", "/bin/sh"},
		AllowedWritePrefixes:     []string{"/var/lib/rawxforge/workloads", "/tmp", "/var/tmp"},
		AllowedNetPorts:          []int{80, 443, 5432, 6379, 8080},
		DeniedSyscalls:           []string{"ptrace", "mount", "umount2", "bpf", "kexec_load", "init_module", "finit_module", "unshare", "setns", "chroot", "process_vm_writev"},
		AutoQuarantineOnCritical: true,
	}
}

// SetProfile validates and installs or updates a BehavioralSandboxProfile for p.ScopeID.
func (r *BehavioralSandboxRegistry) SetProfile(p BehavioralSandboxProfile) (BehavioralSandboxMetrics, error) {
	scope := strings.TrimSpace(p.ScopeID)
	if r == nil || scope == "" {
		return BehavioralSandboxMetrics{}, fmt.Errorf("%w: missing sandbox scope_id", ErrInvalidConfiguration)
	}
	if !p.Enabled {
		r.mu.Lock()
		delete(r.scopes, scope)
		r.mu.Unlock()
		return BehavioralSandboxMetrics{ScopeID: scope, Enabled: false}, nil
	}

	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode != "audit_only" {
		mode = "enforce"
	}
	p.Mode = mode
	p.ScopeID = scope

	def := DefaultBehavioralSandboxProfile(scope)
	if len(p.AllowedExecPaths) == 0 {
		p.AllowedExecPaths = def.AllowedExecPaths
	}
	if len(p.AllowedWritePrefixes) == 0 {
		p.AllowedWritePrefixes = def.AllowedWritePrefixes
	}
	if len(p.AllowedNetPorts) == 0 {
		p.AllowedNetPorts = def.AllowedNetPorts
	}
	if len(p.DeniedSyscalls) == 0 {
		p.DeniedSyscalls = def.DeniedSyscalls
	}

	execSet := make(map[string]struct{}, len(p.AllowedExecPaths))
	for _, raw := range p.AllowedExecPaths {
		for _, tok := range strings.Split(raw, ",") {
			clean := cleanUnixPath(tok)
			if clean != "" {
				execSet[clean] = struct{}{}
			}
		}
	}

	var writePrefixes []string
	for _, raw := range p.AllowedWritePrefixes {
		for _, tok := range strings.Split(raw, ",") {
			clean := cleanUnixPath(tok)
			if clean != "" {
				writePrefixes = append(writePrefixes, clean)
			}
		}
	}

	portMap := make(map[int]struct{}, len(p.AllowedNetPorts))
	for _, port := range p.AllowedNetPorts {
		if port < 1 || port > 65535 {
			return BehavioralSandboxMetrics{}, fmt.Errorf("%w: invalid sandbox port %d", ErrInvalidConfiguration, port)
		}
		portMap[port] = struct{}{}
	}

	syscallSet := make(map[string]struct{}, len(p.DeniedSyscalls))
	for _, raw := range p.DeniedSyscalls {
		for _, tok := range strings.Split(raw, ",") {
			sc := strings.ToLower(strings.TrimSpace(tok))
			if sc != "" {
				syscallSet[sc] = struct{}{}
			}
		}
	}

	slot := &sandboxScopeSlot{
		profile:              p,
		allowedExec:          execSet,
		allowedWritePrefixes: writePrefixes,
		allowedPorts:         portMap,
		deniedSyscalls:       syscallSet,
		quarantinedWorkloads: make(map[string]time.Time),
	}

	r.mu.Lock()
	if prev, ok := r.scopes[scope]; ok {
		slot.evaluated.Store(prev.evaluated.Load())
		slot.allowed.Store(prev.allowed.Load())
		slot.blocked.Store(prev.blocked.Load())
		slot.critical.Store(prev.critical.Load())
		slot.audited.Store(prev.audited.Load())
		prev.evMu.Lock()
		slot.events = append([]BehavioralVerdict(nil), prev.events...)
		prev.evMu.Unlock()
	}
	r.scopes[scope] = slot
	r.mu.Unlock()

	return r.Metrics(scope), nil
}

// ReleaseQuarantine clears active workload quarantine locks for scopeID (or a specific workloadID if non-empty).
func (r *BehavioralSandboxRegistry) ReleaseQuarantine(scopeID, workloadID string) BehavioralSandboxMetrics {
	scope := strings.TrimSpace(scopeID)
	if r == nil || scope == "" {
		return BehavioralSandboxMetrics{ScopeID: scope}
	}
	r.mu.RLock()
	slot, ok := r.scopes[scope]
	r.mu.RUnlock()
	if !ok {
		return BehavioralSandboxMetrics{ScopeID: scope, Enabled: false}
	}
	wl := strings.TrimSpace(workloadID)
	slot.qMu.Lock()
	if wl == "" {
		slot.quarantinedScope = false
		slot.quarantinedWorkloads = make(map[string]time.Time)
	} else {
		delete(slot.quarantinedWorkloads, wl)
		if len(slot.quarantinedWorkloads) == 0 {
			slot.quarantinedScope = false
		}
	}
	slot.qMu.Unlock()
	return r.Metrics(scope)
}

// Metrics returns live capability & syscall enforcement counters and quarantine status for scopeID.
func (r *BehavioralSandboxRegistry) Metrics(scopeID string) BehavioralSandboxMetrics {
	scope := strings.TrimSpace(scopeID)
	if r == nil || scope == "" {
		return BehavioralSandboxMetrics{ScopeID: scope}
	}
	r.mu.RLock()
	slot, ok := r.scopes[scope]
	r.mu.RUnlock()
	if !ok {
		return BehavioralSandboxMetrics{ScopeID: scope, Enabled: false}
	}

	slot.qMu.RLock()
	qScope := slot.quarantinedScope
	qWorkloads := make([]string, 0, len(slot.quarantinedWorkloads))
	for wl := range slot.quarantinedWorkloads {
		qWorkloads = append(qWorkloads, wl)
	}
	slot.qMu.RUnlock()
	sort.Strings(qWorkloads)

	slot.evMu.Lock()
	recent := make([]BehavioralVerdict, len(slot.events))
	copy(recent, slot.events)
	slot.evMu.Unlock()

	return BehavioralSandboxMetrics{
		ScopeID:                  scope,
		Enabled:                  true,
		Mode:                     slot.profile.Mode,
		AutoQuarantineOnCritical: slot.profile.AutoQuarantineOnCritical,
		Quarantined:              qScope || len(qWorkloads) > 0,
		QuarantinedWorkloads:     qWorkloads,
		EvaluatedCount:           slot.evaluated.Load(),
		AllowedCount:             slot.allowed.Load(),
		BlockedCount:             slot.blocked.Load(),
		CriticalViolationCount:   slot.critical.Load(),
		AuditedCount:             slot.audited.Load(),
		RecentEvents:             recent,
	}
}

// EvaluateEvent evaluates a BehavioralEvent against the active profile for scopeID,
// automatically quarantining the workload when AutoQuarantineOnCritical triggers in enforce mode.
func (r *BehavioralSandboxRegistry) EvaluateEvent(scopeID string, ev BehavioralEvent) BehavioralVerdict {
	now := time.Now().UTC().Truncate(time.Millisecond)
	scope := strings.TrimSpace(scopeID)
	wl := strings.TrimSpace(ev.WorkloadID)
	if wl == "" {
		wl = "default-workload"
	}
	cat := strings.ToLower(strings.TrimSpace(ev.Category))
	if cat == "" {
		cat = "syscall"
	}

	if r == nil || scope == "" {
		return BehavioralVerdict{
			Allowed:     true,
			Action:      "allowed",
			Severity:    "info",
			Category:    cat,
			WorkloadID:  wl,
			MatchedRule: "no_profile",
			Reason:      "behavioral sandbox inactive",
			EvaluatedAt: now,
		}
	}

	r.mu.RLock()
	slot, ok := r.scopes[scope]
	r.mu.RUnlock()
	if !ok {
		return BehavioralVerdict{
			Allowed:     true,
			Action:      "allowed",
			Severity:    "info",
			Category:    cat,
			WorkloadID:  wl,
			MatchedRule: "no_profile",
			Reason:      "behavioral sandbox inactive for scope",
			EvaluatedAt: now,
		}
	}

	slot.evaluated.Add(1)

	recordVerdict := func(violation bool, critical bool, subject, matchedRule, reason string) BehavioralVerdict {
		action := "allowed"
		allowed := true
		severity := "info"
		quarantinedNow := false

		if violation {
			if critical {
				severity = "critical"
				slot.critical.Add(1)
			} else {
				severity = "high"
			}
			if slot.profile.Mode == "audit_only" {
				action = "audited_would_block"
				allowed = true
				slot.audited.Add(1)
			} else {
				allowed = false
				slot.blocked.Add(1)
				if critical && slot.profile.AutoQuarantineOnCritical {
					action = "quarantined"
					quarantinedNow = true
					slot.qMu.Lock()
					slot.quarantinedScope = true
					slot.quarantinedWorkloads[wl] = now
					slot.qMu.Unlock()
				} else {
					action = "blocked"
				}
			}
		} else {
			slot.allowed.Add(1)
		}

		if !quarantinedNow {
			slot.qMu.RLock()
			_, wlQ := slot.quarantinedWorkloads[wl]
			quarantinedNow = slot.quarantinedScope || wlQ
			slot.qMu.RUnlock()
		}

		v := BehavioralVerdict{
			Allowed:     allowed,
			Action:      action,
			Severity:    severity,
			Category:    cat,
			Subject:     subject,
			WorkloadID:  wl,
			MatchedRule: matchedRule,
			Reason:      reason,
			Quarantined: quarantinedNow,
			EvaluatedAt: now,
		}
		mac := hmac.New(sha256.New, r.secret)
		_, _ = fmt.Fprintf(mac, "%s|%s|%s|%s|%t|%t|%d", scope, wl, cat, subject, v.Allowed, v.Quarantined, now.UnixMilli())
		v.ReceiptHMAC = hex.EncodeToString(mac.Sum(nil))

		slot.evMu.Lock()
		slot.events = append([]BehavioralVerdict{v}, slot.events...)
		if len(slot.events) > 25 {
			slot.events = slot.events[:25]
		}
		slot.evMu.Unlock()
		return v
	}

	// Check active quarantine lock first in enforce mode.
	if slot.profile.Mode == "enforce" {
		slot.qMu.RLock()
		_, wlQuarantined := slot.quarantinedWorkloads[wl]
		alreadyQuarantined := slot.quarantinedScope || wlQuarantined
		slot.qMu.RUnlock()
		if alreadyQuarantined {
			slot.blocked.Add(1)
			v := BehavioralVerdict{
				Allowed:     false,
				Action:      "quarantined",
				Severity:    "critical",
				Category:    cat,
				Subject:     describeEventSubject(cat, ev),
				WorkloadID:  wl,
				MatchedRule: "workload_quarantine_lock",
				Reason:      fmt.Sprintf("workload %q is quarantined after prior critical capability violation", wl),
				Quarantined: true,
				EvaluatedAt: now,
			}
			mac := hmac.New(sha256.New, r.secret)
			_, _ = fmt.Fprintf(mac, "%s|%s|%s|%s|%t|%t|%d", scope, wl, cat, v.Subject, v.Allowed, v.Quarantined, now.UnixMilli())
			v.ReceiptHMAC = hex.EncodeToString(mac.Sum(nil))
			slot.evMu.Lock()
			slot.events = append([]BehavioralVerdict{v}, slot.events...)
			if len(slot.events) > 25 {
				slot.events = slot.events[:25]
			}
			slot.evMu.Unlock()
			return v
		}
	}

	switch cat {
	case "syscall":
		sc := strings.ToLower(strings.TrimSpace(ev.Syscall))
		if sc == "" {
			return recordVerdict(true, false, "<empty>", "invalid_syscall", "empty syscall name")
		}
		if _, denied := slot.deniedSyscalls[sc]; denied {
			return recordVerdict(true, true, sc, "seccomp_denied_syscall", fmt.Sprintf("syscall %q is blocked by kernel seccomp/eBPF profile", sc))
		}
		return recordVerdict(false, false, sc, "seccomp_syscall_allowed", fmt.Sprintf("syscall %q permitted", sc))

	case "exec":
		clean := cleanUnixPath(ev.TargetPath)
		if clean == "" {
			return recordVerdict(true, true, "<empty>", "exec_allowlist", "empty binary execution target")
		}
		if _, ok := slot.allowedExec[clean]; !ok {
			return recordVerdict(true, true, clean, "exec_allowlist_violation", fmt.Sprintf("binary %q is not in AllowedExecPaths", clean))
		}
		return recordVerdict(false, false, clean, "exec_allowlist_match", fmt.Sprintf("binary %q permitted", clean))

	case "file_write":
		clean := cleanUnixPath(ev.TargetPath)
		if clean == "" {
			return recordVerdict(true, false, "<empty>", "fs_write_allowlist", "empty write path")
		}
		isCriticalSystemPath := strings.HasPrefix(clean, "/etc/") || clean == "/etc" ||
			strings.HasPrefix(clean, "/proc/") || strings.HasPrefix(clean, "/sys/") ||
			strings.HasPrefix(clean, "/boot/") || strings.HasPrefix(clean, "/root/")
		for _, pref := range slot.allowedWritePrefixes {
			if clean == pref || strings.HasPrefix(clean, pref+"/") {
				return recordVerdict(false, false, clean, "fs_write_prefix_match", fmt.Sprintf("write to %q permitted under %q", clean, pref))
			}
		}
		return recordVerdict(true, isCriticalSystemPath, clean, "fs_write_outside_sandbox", fmt.Sprintf("write to %q denied outside AllowedWritePrefixes", clean))

	case "net_connect":
		port := ev.TargetPort
		subj := fmt.Sprintf("tcp:%d", port)
		if _, ok := slot.allowedPorts[port]; !ok {
			return recordVerdict(true, false, subj, "net_port_allowlist_violation", fmt.Sprintf("socket connect on port %d denied by sandbox profile", port))
		}
		return recordVerdict(false, false, subj, "net_port_allowlist_match", fmt.Sprintf("socket connect on port %d permitted", port))

	default:
		return recordVerdict(true, false, cat, "unknown_behavioral_category", fmt.Sprintf("unsupported behavioral event category %q", cat))
	}
}

func cleanUnixPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	cleaned := filepath.Clean(p)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned
}

func describeEventSubject(cat string, ev BehavioralEvent) string {
	switch cat {
	case "syscall":
		return strings.ToLower(strings.TrimSpace(ev.Syscall))
	case "net_connect":
		return fmt.Sprintf("tcp:%d", ev.TargetPort)
	default:
		return cleanUnixPath(ev.TargetPath)
	}
}
