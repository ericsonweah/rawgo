package discovery

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// DefaultNamespace is the default scope used when Namespace is omitted.
const DefaultNamespace = "default"

// LifecycleState represents the administrative lifecycle state of a registered instance.
// It is orthogonal to lease expiration, liveness, and readiness.
type LifecycleState string

const (
	// LifecycleActive indicates the instance is administratively active in discovery.
	LifecycleActive LifecycleState = "active"
	// LifecycleDraining indicates the instance is gracefully draining: it is excluded
	// from normal discovery resolution for new work while remaining visible to watchers
	// and diagnostics so existing in-flight work can finish.
	LifecycleDraining LifecycleState = "draining"
	// LifecycleWithdrawn indicates the instance has been intentionally withdrawn from
	// discovery (e.g. maintenance or quarantine) while keeping its registration record.
	LifecycleWithdrawn LifecycleState = "withdrawn"
)

// Valid reports whether s is a defined LifecycleState.
func (s LifecycleState) Valid() bool {
	switch s {
	case LifecycleActive, LifecycleDraining, LifecycleWithdrawn:
		return true
	default:
		return false
	}
}

// ReadinessStatus represents whether an instance is ready to serve business requests.
// A valid lease or TCP liveness never automatically implies ReadinessReady if the
// instance reported ReadinessUnready or ReadinessUnknown.
type ReadinessStatus string

const (
	ReadinessReady   ReadinessStatus = "ready"
	ReadinessUnready ReadinessStatus = "unready"
	ReadinessUnknown ReadinessStatus = "unknown"
)

// Valid reports whether s is a defined ReadinessStatus.
func (s ReadinessStatus) Valid() bool {
	switch s {
	case ReadinessReady, ReadinessUnready, ReadinessUnknown:
		return true
	default:
		return false
	}
}

// LivenessStatus represents whether the instance process/container is alive.
type LivenessStatus string

const (
	LivenessHealthy   LivenessStatus = "healthy"
	LivenessUnhealthy LivenessStatus = "unhealthy"
	LivenessUnknown   LivenessStatus = "unknown"
)

// Valid reports whether s is a defined LivenessStatus.
func (s LivenessStatus) Valid() bool {
	switch s {
	case LivenessHealthy, LivenessUnhealthy, LivenessUnknown:
		return true
	default:
		return false
	}
}

// ConflictPolicy controls behavior when Register targets an existing active registration.
type ConflictPolicy string

const (
	// ConflictIdempotentOrReplace allows idempotent retries from the same owner and generation,
	// or replacement from the same owner with a strictly higher generation, or replacement of
	// an expired registration. This is the default safe policy.
	ConflictIdempotentOrReplace ConflictPolicy = "idempotent_or_replace"
	// ConflictFail rejects registration with ErrAlreadyRegistered if an active non-expired
	// registration exists (unless the request matches the same OwnerID, Generation, and IdempotencyKey).
	ConflictFail ConflictPolicy = "fail"
	// ConflictForceReplace replaces an existing registration by incrementing the generation
	// and issuing a new LeaseID (requires same owner or admin override authorization).
	ConflictForceReplace ConflictPolicy = "force_replace"
)

// Limits defines resource, input size, and lease duration bounds enforced by a Registry.
type Limits struct {
	MaxServices             int           `json:"max_services"`
	MaxInstancesPerService  int           `json:"max_instances_per_service"`
	MaxTotalInstances       int           `json:"max_total_instances"`
	MaxEndpointsPerInstance int           `json:"max_endpoints_per_instance"`
	MaxMetadataKeys         int           `json:"max_metadata_keys"`
	MaxMetadataKeyBytes     int           `json:"max_metadata_key_bytes"`
	MaxMetadataValueBytes   int           `json:"max_metadata_value_bytes"`
	MaxMetadataTotalBytes   int           `json:"max_metadata_total_bytes"`
	MinTTL                  time.Duration `json:"min_ttl"`
	MaxTTL                  time.Duration `json:"max_ttl"`
	DefaultTTL              time.Duration `json:"default_ttl"`
	MaxWatchers             int           `json:"max_watchers"`
	WatcherBufferSize       int           `json:"watcher_buffer_size"`
	MaxWatchHistory         int           `json:"max_watch_history"`
	MaxPageSize             int           `json:"max_page_size"`
	MaxRequestBodyBytes     int64         `json:"max_request_body_bytes"`
	MaxConcurrentRequests   int           `json:"max_concurrent_requests"`
	RejectSensitiveMetadata bool          `json:"reject_sensitive_metadata"`
	AllowSensitiveMetadata  bool          `json:"allow_sensitive_metadata,omitempty"`
	AllowUnspecifiedAddr    bool          `json:"allow_unspecified_addr"`
}

// DefaultLimits returns conservative, production-safe resource and validation bounds.
func DefaultLimits() Limits {
	return Limits{
		MaxServices:             1024,
		MaxInstancesPerService:  256,
		MaxTotalInstances:       10000,
		MaxEndpointsPerInstance: 16,
		MaxMetadataKeys:         32,
		MaxMetadataKeyBytes:     64,
		MaxMetadataValueBytes:   512,
		MaxMetadataTotalBytes:   4096,
		MinTTL:                  1 * time.Second,
		MaxTTL:                  24 * time.Hour,
		DefaultTTL:              30 * time.Second,
		MaxWatchers:             256,
		WatcherBufferSize:       64,
		MaxWatchHistory:         2048,
		MaxPageSize:             250,
		MaxRequestBodyBytes:     64 << 10, // 64 KiB
		MaxConcurrentRequests:   512,
		RejectSensitiveMetadata: true,
		AllowUnspecifiedAddr:    false,
	}
}

func (l Limits) withDefaults() Limits {
	def := DefaultLimits()
	if !l.AllowSensitiveMetadata {
		l.RejectSensitiveMetadata = true
	}
	if l.MaxServices <= 0 {
		l.MaxServices = def.MaxServices
	}
	if l.MaxInstancesPerService <= 0 {
		l.MaxInstancesPerService = def.MaxInstancesPerService
	}
	if l.MaxTotalInstances <= 0 {
		l.MaxTotalInstances = def.MaxTotalInstances
	}
	if l.MaxEndpointsPerInstance <= 0 {
		l.MaxEndpointsPerInstance = def.MaxEndpointsPerInstance
	}
	if l.MaxMetadataKeys <= 0 {
		l.MaxMetadataKeys = def.MaxMetadataKeys
	}
	if l.MaxMetadataKeyBytes <= 0 {
		l.MaxMetadataKeyBytes = def.MaxMetadataKeyBytes
	}
	if l.MaxMetadataValueBytes <= 0 {
		l.MaxMetadataValueBytes = def.MaxMetadataValueBytes
	}
	if l.MaxMetadataTotalBytes <= 0 {
		l.MaxMetadataTotalBytes = def.MaxMetadataTotalBytes
	}
	if l.MinTTL <= 0 {
		l.MinTTL = def.MinTTL
	}
	if l.MaxTTL <= 0 {
		l.MaxTTL = def.MaxTTL
	}
	if l.MaxTTL < l.MinTTL {
		l.MaxTTL = l.MinTTL * 60
	}
	if l.DefaultTTL <= 0 {
		l.DefaultTTL = def.DefaultTTL
	}
	if l.DefaultTTL < l.MinTTL {
		l.DefaultTTL = l.MinTTL
	}
	if l.DefaultTTL > l.MaxTTL {
		l.DefaultTTL = l.MaxTTL
	}
	if l.MaxWatchers <= 0 {
		l.MaxWatchers = def.MaxWatchers
	}
	if l.WatcherBufferSize <= 0 {
		l.WatcherBufferSize = def.WatcherBufferSize
	}
	if l.MaxWatchHistory <= 0 {
		l.MaxWatchHistory = def.MaxWatchHistory
	}
	if l.MaxPageSize <= 0 {
		l.MaxPageSize = def.MaxPageSize
	}
	if l.MaxRequestBodyBytes <= 0 {
		l.MaxRequestBodyBytes = def.MaxRequestBodyBytes
	}
	if l.MaxConcurrentRequests <= 0 {
		l.MaxConcurrentRequests = def.MaxConcurrentRequests
	}
	return l
}

// Endpoint describes a single network transport endpoint exposed by a service instance.
type Endpoint struct {
	Name     string            `json:"name"`
	Protocol string            `json:"protocol"` // e.g. "http", "https", "tcp", "tls", "udp", "ws", "wss", "grpc"
	Address  string            `json:"address"`  // e.g. "http://10.0.1.12:8080" or "10.0.1.12:9000"
	Host     string            `json:"host,omitempty"`
	Port     int               `json:"port,omitempty"`
	Path     string            `json:"path,omitempty"`
	Weight   int               `json:"weight,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// Clone returns a deep copy of Endpoint so callers cannot mutate shared metadata maps.
func (e Endpoint) Clone() Endpoint {
	cp := e
	if e.Metadata != nil {
		cp.Metadata = cloneMap(e.Metadata)
	}
	return cp
}

// RedactedClone returns a deep copy of Endpoint with sensitive metadata values redacted.
func (e Endpoint) RedactedClone() Endpoint {
	cp := e
	if e.Metadata != nil {
		cp.Metadata = redactMap(e.Metadata)
	}
	return cp
}

// ProbeTarget configures optional per-instance active health/readiness check parameters.
type ProbeTarget struct {
	Type         string `json:"type"`                    // "http" or "tcp"
	EndpointName string `json:"endpoint_name,omitempty"` // defaults to primary endpoint
	HTTPPath     string `json:"http_path,omitempty"`     // e.g. "/readyz"
	TargetStatus string `json:"target_status,omitempty"` // "readiness" (default) or "liveness"
}

// Clone returns a copy of ProbeTarget.
func (p *ProbeTarget) Clone() *ProbeTarget {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// Instance represents a single registered instance of a service in the discovery catalog.
type Instance struct {
	Namespace      string            `json:"namespace"`
	Service        string            `json:"service"`
	InstanceID     string            `json:"instance_id"`
	Version        string            `json:"version,omitempty"`
	Zone           string            `json:"zone,omitempty"`
	Region         string            `json:"region,omitempty"`
	Weight         int               `json:"weight"`
	Endpoints      []Endpoint        `json:"endpoints"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Probe          *ProbeTarget      `json:"probe,omitempty"`
	OwnerID        string            `json:"owner_id,omitempty"`
	LeaseID        string            `json:"lease_id,omitempty"`
	Generation     uint64            `json:"generation"`
	Revision       uint64            `json:"revision"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`

	// Orthogonal lifecycle, readiness, liveness, and lease validity fields:
	Lifecycle LifecycleState  `json:"lifecycle"`
	Readiness ReadinessStatus `json:"readiness"`
	Liveness  LivenessStatus  `json:"liveness"`
	TTL       time.Duration   `json:"ttl"`

	RegisteredAt time.Time `json:"registered_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	RenewedAt    time.Time `json:"renewed_at"`
	ExpiresAt    time.Time `json:"expires_at"`

	Expired  bool `json:"expired"`
	Eligible bool `json:"eligible"`
}

// IsEligible reports whether the instance satisfies the standard eligibility policy:
// non-expired lease, LifecycleActive, ReadinessReady, and LivenessHealthy.
func (inst Instance) IsEligible() bool {
	return !inst.Expired &&
		inst.Lifecycle == LifecycleActive &&
		inst.Readiness == ReadinessReady &&
		inst.Liveness == LivenessHealthy
}

// PrimaryEndpoint returns the first endpoint or the endpoint named "default" / "primary", if any.
func (inst Instance) PrimaryEndpoint() (Endpoint, bool) {
	if len(inst.Endpoints) == 0 {
		return Endpoint{}, false
	}
	for _, ep := range inst.Endpoints {
		if ep.Name == "default" || ep.Name == "primary" {
			return ep.Clone(), true
		}
	}
	return inst.Endpoints[0].Clone(), true
}

// EndpointByName looks up a named endpoint on the instance.
func (inst Instance) EndpointByName(name string) (Endpoint, bool) {
	target := strings.ToLower(strings.TrimSpace(name))
	for _, ep := range inst.Endpoints {
		if strings.ToLower(ep.Name) == target {
			return ep.Clone(), true
		}
	}
	return Endpoint{}, false
}

// Addr returns the primary endpoint's Address string, or "" if no endpoints exist.
func (inst Instance) Addr() string {
	if ep, ok := inst.PrimaryEndpoint(); ok {
		return ep.Address
	}
	return ""
}

// Clone returns a caller-safe deep copy of Instance. Modifying the returned
// struct, its Endpoints slice, or its Metadata maps will never affect the Registry.
func (inst Instance) Clone() Instance {
	cp := inst
	if len(inst.Endpoints) > 0 {
		cp.Endpoints = make([]Endpoint, len(inst.Endpoints))
		for i, ep := range inst.Endpoints {
			cp.Endpoints[i] = ep.Clone()
		}
	} else {
		cp.Endpoints = nil
	}
	if inst.Metadata != nil {
		cp.Metadata = cloneMap(inst.Metadata)
	}
	if inst.Probe != nil {
		cp.Probe = inst.Probe.Clone()
	}
	return cp
}

// RedactedClone returns a deep copy of Instance with sensitive metadata values redacted.
func (inst Instance) RedactedClone() Instance {
	cp := inst.Clone()
	if cp.Metadata != nil {
		cp.Metadata = redactMap(cp.Metadata)
	}
	for i := range cp.Endpoints {
		if cp.Endpoints[i].Metadata != nil {
			cp.Endpoints[i].Metadata = redactMap(cp.Endpoints[i].Metadata)
		}
	}
	return cp
}

func cloneMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func redactMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if IsSensitiveMetadataKey(k) {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// IsSensitiveMetadataKey reports whether key matches sensitive credential/secret naming patterns.
func IsSensitiveMetadataKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, pat := range []string{
		"secret", "password", "passwd", "token", "apikey", "api_key", "api-key",
		"private_key", "private-key", "credential", "authorization", "cookie", "bearer",
	} {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// ValidateIdentifier validates a namespace, service name, or endpoint name.
func ValidateIdentifier(kind, val string, maxLen int) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(val))
	if clean == "" {
		return "", newError(CodeInvalidInput, fmt.Sprintf("%s is required", kind), ErrInvalidInput)
	}
	if len(clean) > maxLen {
		return "", newError(CodeInvalidInput, fmt.Sprintf("%s exceeds maximum length of %d bytes", kind, maxLen), ErrInvalidInput)
	}
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
				return "", newError(CodeInvalidInput, fmt.Sprintf("%s %q must start with lowercase alphanumeric", kind, val), ErrInvalidInput)
			}
			continue
		}
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return "", newError(CodeInvalidInput, fmt.Sprintf("%s %q contains invalid character %q", kind, val, c), ErrInvalidInput)
		}
	}
	return clean, nil
}

// ValidateInstanceID validates an instance identifier (preserving case for host/UUID compatibility).
func ValidateInstanceID(val string) (string, error) {
	clean := strings.TrimSpace(val)
	if clean == "" {
		return "", newError(CodeInvalidInput, "instance_id is required", ErrInvalidInput)
	}
	if len(clean) > 128 {
		return "", newError(CodeInvalidInput, "instance_id exceeds maximum length of 128 bytes", ErrInvalidInput)
	}
	if strings.Contains(clean, "..") || strings.ContainsAny(clean, "/\\?# \t\r\n") {
		return "", newError(CodeInvalidInput, fmt.Sprintf("instance_id %q contains forbidden characters", val), ErrInvalidInput)
	}
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == ':') {
			return "", newError(CodeInvalidInput, fmt.Sprintf("instance_id %q contains invalid character %q", val, c), ErrInvalidInput)
		}
	}
	return clean, nil
}

// ValidateAndNormalizeEndpoint validates an Endpoint and normalizes its protocol, host, port, and address.
// It distinguishes advertised addresses from wildcard listener bindings (rejecting 0.0.0.0 and :: unless allowed).
func ValidateAndNormalizeEndpoint(ep Endpoint, index int, limits Limits) (Endpoint, error) {
	out := ep.Clone()
	if strings.TrimSpace(out.Name) == "" {
		if index == 0 {
			out.Name = "default"
		} else {
			out.Name = fmt.Sprintf("ep-%d", index+1)
		}
	}
	name, err := ValidateIdentifier("endpoint.name", out.Name, 64)
	if err != nil {
		return Endpoint{}, err
	}
	out.Name = name

	rawAddr := strings.TrimSpace(out.Address)
	if rawAddr == "" && out.Host != "" && out.Port > 0 {
		hostPort := net.JoinHostPort(strings.TrimSpace(out.Host), strconv.Itoa(out.Port))
		if strings.TrimSpace(out.Protocol) != "" {
			rawAddr = strings.ToLower(strings.TrimSpace(out.Protocol)) + "://" + hostPort
		} else {
			rawAddr = hostPort
		}
	}
	if rawAddr == "" {
		return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q address is required", out.Name), ErrInvalidInput)
	}
	if len(rawAddr) > 512 || hasControlChars(rawAddr) {
		return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q address is malformed or exceeds 512 bytes", out.Name), ErrInvalidInput)
	}

	proto := strings.ToLower(strings.TrimSpace(out.Protocol))
	var host string
	var port int
	var pathPart string

	if strings.Contains(rawAddr, "://") {
		u, err := url.Parse(rawAddr)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q has invalid URL %q", out.Name, rawAddr), ErrInvalidInput)
		}
		if u.User != nil {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q URL must not embed userinfo credentials", out.Name), ErrInvalidInput)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q URL must not contain query or fragment", out.Name), ErrInvalidInput)
		}
		scheme := strings.ToLower(u.Scheme)
		if proto == "" {
			proto = scheme
		}
		h, pStr, splitErr := net.SplitHostPort(u.Host)
		if splitErr != nil {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q URL %q must include explicit host:port", out.Name, rawAddr), ErrInvalidInput)
		}
		p, pErr := strconv.Atoi(pStr)
		if pErr != nil || p < 1 || p > 65535 {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q has invalid port %q", out.Name, pStr), ErrInvalidInput)
		}
		host = h
		port = p
		pathPart = strings.TrimRight(u.Path, "/")
		out.Address = scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port)) + pathPart
	} else {
		h, pStr, splitErr := net.SplitHostPort(rawAddr)
		if splitErr != nil {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q address %q must be URL or host:port", out.Name, rawAddr), ErrInvalidInput)
		}
		p, pErr := strconv.Atoi(pStr)
		if pErr != nil || p < 1 || p > 65535 {
			return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q has invalid port %q", out.Name, pStr), ErrInvalidInput)
		}
		host = h
		port = p
		if proto == "" {
			proto = "tcp"
		}
		out.Address = net.JoinHostPort(host, strconv.Itoa(port))
	}

	switch proto {
	case "http", "https", "tcp", "tls", "udp", "ws", "wss", "grpc", "grpcs":
	default:
		return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q has unsupported protocol %q", out.Name, proto), ErrInvalidInput)
	}

	if strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \t\r\n/\\?#@") {
		return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q has invalid host %q", out.Name, host), ErrInvalidInput)
	}

	// Distinguish advertised dial addresses from wildcard listener bindings (0.0.0.0 / ::)
	if !limits.AllowUnspecifiedAddr {
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			return Endpoint{}, newError(CodeInvalidInput,
				fmt.Sprintf("endpoint %q advertises unspecified wildcard listener address %q; advertise a routable or loopback IP/hostname instead", out.Name, host),
				ErrInvalidInput)
		}
	}

	out.Protocol = proto
	out.Host = host
	out.Port = port
	if pathPart != "" {
		out.Path = pathPart
	}
	if out.Weight <= 0 {
		out.Weight = 1
	}
	if out.Weight > 10000 {
		return Endpoint{}, newError(CodeInvalidInput, fmt.Sprintf("endpoint %q weight %d exceeds maximum 10000", out.Name, out.Weight), ErrInvalidInput)
	}

	if len(out.Metadata) > 0 {
		cleanMeta, err := ValidateMetadata(out.Metadata, limits)
		if err != nil {
			return Endpoint{}, err
		}
		out.Metadata = cleanMeta
	}
	return out, nil
}

// ValidateMetadata checks key/value count, byte bounds, control characters, and sensitive-key policy.
func ValidateMetadata(meta map[string]string, limits Limits) (map[string]string, error) {
	if len(meta) == 0 {
		return nil, nil
	}
	if len(meta) > limits.MaxMetadataKeys {
		return nil, newError(CodeInvalidInput,
			fmt.Sprintf("metadata has %d keys, exceeding limit of %d", len(meta), limits.MaxMetadataKeys),
			ErrInvalidInput)
	}
	out := make(map[string]string, len(meta))
	totalBytes := 0
	for k, v := range meta {
		ck := strings.TrimSpace(k)
		if ck == "" {
			return nil, newError(CodeInvalidInput, "metadata key cannot be empty", ErrInvalidInput)
		}
		if len(ck) > limits.MaxMetadataKeyBytes {
			return nil, newError(CodeInvalidInput,
				fmt.Sprintf("metadata key %q exceeds %d bytes", ck, limits.MaxMetadataKeyBytes),
				ErrInvalidInput)
		}
		if len(v) > limits.MaxMetadataValueBytes {
			return nil, newError(CodeInvalidInput,
				fmt.Sprintf("metadata value for key %q exceeds %d bytes", ck, limits.MaxMetadataValueBytes),
				ErrInvalidInput)
		}
		if hasControlChars(ck) || hasControlChars(v) {
			return nil, newError(CodeInvalidInput,
				fmt.Sprintf("metadata key %q or value contains control characters", ck),
				ErrInvalidInput)
		}
		if limits.RejectSensitiveMetadata && IsSensitiveMetadataKey(ck) {
			return nil, newError(CodeInvalidInput,
				fmt.Sprintf("metadata key %q rejected by sensitive-key security policy; do not store secrets or tokens in discovery metadata", ck),
				ErrInvalidInput)
		}
		if _, dup := out[ck]; dup {
			return nil, newError(CodeInvalidInput,
				fmt.Sprintf("duplicate normalized metadata key %q", ck),
				ErrInvalidInput)
		}
		totalBytes += len(ck) + len(v)
		if totalBytes > limits.MaxMetadataTotalBytes {
			return nil, newError(CodeInvalidInput,
				fmt.Sprintf("metadata total size %d exceeds limit of %d bytes", totalBytes, limits.MaxMetadataTotalBytes),
				ErrInvalidInput)
		}
		out[ck] = v
	}
	return out, nil
}

// ValidateAndNormalizeInstance validates and normalizes an Instance against Limits.
func ValidateAndNormalizeInstance(inst Instance, limits Limits) (Instance, error) {
	out := inst.Clone()
	ns := strings.TrimSpace(out.Namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	var err error
	out.Namespace, err = ValidateIdentifier("namespace", ns, 63)
	if err != nil {
		return Instance{}, err
	}
	out.Service, err = ValidateIdentifier("service", out.Service, 127)
	if err != nil {
		return Instance{}, err
	}
	out.InstanceID, err = ValidateInstanceID(out.InstanceID)
	if err != nil {
		return Instance{}, err
	}

	out.Version = strings.TrimSpace(out.Version)
	if len(out.Version) > 64 || hasControlChars(out.Version) {
		return Instance{}, newError(CodeInvalidInput, "version exceeds 64 bytes or contains control characters", ErrInvalidInput)
	}
	out.Zone = strings.TrimSpace(out.Zone)
	if len(out.Zone) > 64 || hasControlChars(out.Zone) {
		return Instance{}, newError(CodeInvalidInput, "zone exceeds 64 bytes or contains control characters", ErrInvalidInput)
	}
	out.Region = strings.TrimSpace(out.Region)
	if len(out.Region) > 64 || hasControlChars(out.Region) {
		return Instance{}, newError(CodeInvalidInput, "region exceeds 64 bytes or contains control characters", ErrInvalidInput)
	}

	if out.Weight <= 0 {
		out.Weight = 1
	}
	if out.Weight > 10000 {
		return Instance{}, newError(CodeInvalidInput, fmt.Sprintf("instance weight %d exceeds maximum 10000", out.Weight), ErrInvalidInput)
	}

	if len(out.Endpoints) == 0 {
		return Instance{}, newError(CodeInvalidInput, "at least one endpoint is required", ErrInvalidInput)
	}
	if len(out.Endpoints) > limits.MaxEndpointsPerInstance {
		return Instance{}, newError(CodeInvalidInput,
			fmt.Sprintf("endpoints count %d exceeds limit of %d", len(out.Endpoints), limits.MaxEndpointsPerInstance),
			ErrInvalidInput)
	}
	seenNames := make(map[string]struct{}, len(out.Endpoints))
	seenAddrs := make(map[string]struct{}, len(out.Endpoints))
	normEps := make([]Endpoint, len(out.Endpoints))
	for i, ep := range out.Endpoints {
		nep, err := ValidateAndNormalizeEndpoint(ep, i, limits)
		if err != nil {
			return Instance{}, err
		}
		if _, dup := seenNames[nep.Name]; dup {
			return Instance{}, newError(CodeInvalidInput, fmt.Sprintf("duplicate endpoint name %q", nep.Name), ErrInvalidInput)
		}
		seenNames[nep.Name] = struct{}{}
		addrKey := nep.Protocol + "|" + nep.Address
		if _, dup := seenAddrs[addrKey]; dup {
			return Instance{}, newError(CodeInvalidInput, fmt.Sprintf("duplicate endpoint protocol/address %q", nep.Address), ErrInvalidInput)
		}
		seenAddrs[addrKey] = struct{}{}
		normEps[i] = nep
	}
	out.Endpoints = normEps

	cleanMeta, err := ValidateMetadata(out.Metadata, limits)
	if err != nil {
		return Instance{}, err
	}
	out.Metadata = cleanMeta

	if out.Lifecycle == "" {
		out.Lifecycle = LifecycleActive
	}
	if !out.Lifecycle.Valid() {
		return Instance{}, newError(CodeInvalidInput, fmt.Sprintf("invalid lifecycle state %q", out.Lifecycle), ErrInvalidInput)
	}
	if out.Readiness == "" {
		out.Readiness = ReadinessReady
	}
	if !out.Readiness.Valid() {
		return Instance{}, newError(CodeInvalidInput, fmt.Sprintf("invalid readiness status %q", out.Readiness), ErrInvalidInput)
	}
	if out.Liveness == "" {
		out.Liveness = LivenessHealthy
	}
	if !out.Liveness.Valid() {
		return Instance{}, newError(CodeInvalidInput, fmt.Sprintf("invalid liveness status %q", out.Liveness), ErrInvalidInput)
	}

	if out.TTL == 0 {
		out.TTL = limits.DefaultTTL
	}
	if out.TTL < limits.MinTTL || out.TTL > limits.MaxTTL {
		return Instance{}, newError(CodeInvalidInput,
			fmt.Sprintf("ttl %s is outside allowed bounds [%s, %s]", out.TTL, limits.MinTTL, limits.MaxTTL),
			ErrInvalidInput)
	}

	out.OwnerID = strings.TrimSpace(out.OwnerID)
	if len(out.OwnerID) > 128 || hasControlChars(out.OwnerID) {
		return Instance{}, newError(CodeInvalidInput, "owner_id exceeds 128 bytes or contains control characters", ErrInvalidInput)
	}
	out.IdempotencyKey = strings.TrimSpace(out.IdempotencyKey)
	if len(out.IdempotencyKey) > 128 || hasControlChars(out.IdempotencyKey) {
		return Instance{}, newError(CodeInvalidInput, "idempotency_key exceeds 128 bytes or contains control characters", ErrInvalidInput)
	}

	return out, nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// ============================================================================
// Control-Plane Request & Response Contracts
// ============================================================================

// RegisterRequest submits an instance registration or replacement to a Registry.
type RegisterRequest struct {
	Instance       Instance       `json:"instance"`
	TTL            time.Duration  `json:"ttl,omitempty"`
	OwnerID        string         `json:"owner_id,omitempty"`
	Generation     uint64         `json:"generation,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	ConflictPolicy ConflictPolicy `json:"conflict_policy,omitempty"`
}

// RegisterResult returns the committed registration, lease token, generation, and authority identity.
type RegisterResult struct {
	Instance         Instance `json:"instance"`
	LeaseID          string   `json:"lease_id"`
	Generation       uint64   `json:"generation"`
	Revision         uint64   `json:"revision"`
	RegistryID       string   `json:"registry_id"`
	Epoch            uint64   `json:"epoch"`
	IdempotentReplay bool     `json:"idempotent_replay,omitempty"`
	ReplacedPrevious bool     `json:"replaced_previous,omitempty"`
}

// RenewRequest renews an active lease for an owned registration.
type RenewRequest struct {
	Namespace  string        `json:"namespace,omitempty"`
	Service    string        `json:"service"`
	InstanceID string        `json:"instance_id"`
	LeaseID    string        `json:"lease_id"`
	OwnerID    string        `json:"owner_id,omitempty"`
	Generation uint64        `json:"generation,omitempty"`
	TTL        time.Duration `json:"ttl,omitempty"`
}

// RenewResult returns the updated lease timestamps and catalog revision.
type RenewResult struct {
	Instance   Instance `json:"instance"`
	LeaseID    string   `json:"lease_id"`
	Generation uint64   `json:"generation"`
	Revision   uint64   `json:"revision"`
	RegistryID string   `json:"registry_id"`
	Epoch      uint64   `json:"epoch"`
}

// UpdateRequest updates health/readiness, lifecycle (e.g. draining/withdrawn), endpoints, or metadata
// of an existing owned registration without creating a new lease.
type UpdateRequest struct {
	Namespace  string             `json:"namespace,omitempty"`
	Service    string             `json:"service"`
	InstanceID string             `json:"instance_id"`
	LeaseID    string             `json:"lease_id,omitempty"`
	OwnerID    string             `json:"owner_id,omitempty"`
	Generation uint64             `json:"generation,omitempty"`
	Lifecycle  *LifecycleState    `json:"lifecycle,omitempty"`
	Readiness  *ReadinessStatus   `json:"readiness,omitempty"`
	Liveness   *LivenessStatus    `json:"liveness,omitempty"`
	Weight     *int               `json:"weight,omitempty"`
	Endpoints  []Endpoint         `json:"endpoints,omitempty"`
	Metadata   *map[string]string `json:"metadata,omitempty"`
}

// UpdateResult returns the committed Instance state and catalog revision.
type UpdateResult struct {
	Instance   Instance `json:"instance"`
	Revision   uint64   `json:"revision"`
	RegistryID string   `json:"registry_id"`
	Epoch      uint64   `json:"epoch"`
}

// DeregisterRequest removes an owned registration from the catalog.
type DeregisterRequest struct {
	Namespace  string `json:"namespace,omitempty"`
	Service    string `json:"service"`
	InstanceID string `json:"instance_id"`
	LeaseID    string `json:"lease_id,omitempty"`
	OwnerID    string `json:"owner_id,omitempty"`
	Generation uint64 `json:"generation,omitempty"`
}

// DeregisterResult returns confirmation of removal and the resulting catalog revision.
type DeregisterResult struct {
	Removed    bool   `json:"removed"`
	Revision   uint64 `json:"revision"`
	RegistryID string `json:"registry_id"`
	Epoch      uint64 `json:"epoch"`
}

// FreshnessSource indicates how a ResolveResult was obtained.
type FreshnessSource string

const (
	SourceAuthoritative FreshnessSource = "authoritative"
	SourceCacheFresh    FreshnessSource = "cache_fresh"
	SourceCacheStale    FreshnessSource = "cache_stale"
)

// FreshnessInfo exposes cache and authority freshness metadata on every ResolveResult.
type FreshnessInfo struct {
	Source       FreshnessSource `json:"source"`
	ObservedAt   time.Time       `json:"observed_at"`
	CachedAt     time.Time       `json:"cached_at,omitempty"`
	ExpiresAt    time.Time       `json:"expires_at,omitempty"`
	Stale        bool            `json:"stale"`
	RefreshError string          `json:"refresh_error,omitempty"`
}

// ResolveQuery specifies filters and pagination for resolving service instances.
type ResolveQuery struct {
	Namespace         string            `json:"namespace,omitempty"`
	Service           string            `json:"service"`
	Version           string            `json:"version,omitempty"`
	Zone              string            `json:"zone,omitempty"`
	Region            string            `json:"region,omitempty"`
	Protocol          string            `json:"protocol,omitempty"`
	EndpointName      string            `json:"endpoint_name,omitempty"`
	Metadata          map[string]string `json:"metadata,omitempty"`
	RequiredMetaKeys  []string          `json:"required_meta_keys,omitempty"`
	IncludeIneligible bool              `json:"include_ineligible,omitempty"`
	Limit             int               `json:"limit,omitempty"`
	Cursor            string            `json:"cursor,omitempty"`
}

// ResolveResult contains a consistent snapshot of resolved instances and freshness metadata.
type ResolveResult struct {
	Namespace     string        `json:"namespace"`
	Service       string        `json:"service"`
	Instances     []Instance    `json:"instances"`
	TotalMatching int           `json:"total_matching"`
	TotalEligible int           `json:"total_eligible"`
	NextCursor    string        `json:"next_cursor,omitempty"`
	HasMore       bool          `json:"has_more,omitempty"`
	Revision      uint64        `json:"revision"`
	RegistryID    string        `json:"registry_id"`
	Epoch         uint64        `json:"epoch"`
	Freshness     FreshnessInfo `json:"freshness"`
}

// ListServicesQuery specifies pagination and namespace filtering for listing catalog services.
type ListServicesQuery struct {
	Namespace         string `json:"namespace,omitempty"`
	IncludeIneligible bool   `json:"include_ineligible,omitempty"`
	Limit             int    `json:"limit,omitempty"`
	Cursor            string `json:"cursor,omitempty"`
}

// ServiceSummary summarizes a registered service in the catalog.
type ServiceSummary struct {
	Namespace         string   `json:"namespace"`
	Service           string   `json:"service"`
	TotalInstances    int      `json:"total_instances"`
	EligibleInstances int      `json:"eligible_instances"`
	DrainingInstances int      `json:"draining_instances"`
	UnreadyInstances  int      `json:"unready_instances"`
	Versions          []string `json:"versions,omitempty"`
	Zones             []string `json:"zones,omitempty"`
}

// ListServicesResult returns a paginated summary of services in the catalog.
type ListServicesResult struct {
	Services   []ServiceSummary `json:"services"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more,omitempty"`
	Revision   uint64           `json:"revision"`
	RegistryID string           `json:"registry_id"`
	Epoch      uint64           `json:"epoch"`
}
