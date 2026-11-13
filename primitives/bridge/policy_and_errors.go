package bridge

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/bridge.
const Version = "0.2.0"

// ErrorCategory attributes bridge failures cleanly across selection, policy, transport,
// contract compatibility, local capacity, cancellation, and post-dispatch uncertainty.
type ErrorCategory string

const (
	CategorySelectionRejected     ErrorCategory = "SELECTION_REJECTED"
	CategoryPolicyRejected        ErrorCategory = "POLICY_REJECTED"
	CategoryDownstreamCancelled   ErrorCategory = "DOWNSTREAM_CANCELLED"
	CategoryUpstreamUnavailable   ErrorCategory = "UPSTREAM_UNAVAILABLE"
	CategoryUpstreamProtocolError ErrorCategory = "UPSTREAM_PROTOCOL_ERROR"
	CategoryIncompatibleContract  ErrorCategory = "INCOMPATIBLE_CONTRACT"
	CategoryLocalOverload         ErrorCategory = "LOCAL_OVERLOAD"
	CategoryTimeout               ErrorCategory = "TIMEOUT"
	CategoryUncertainOutcome      ErrorCategory = "UNCERTAIN_OUTCOME"
)

// DeliveryStage records how far an operation progressed across the bridge boundary
// when an outcome or error occurred.
type DeliveryStage string

const (
	// StageBeforeWrite means zero payload/frame bytes were transmitted to the upstream peer.
	StageBeforeWrite DeliveryStage = "BEFORE_WRITE"
	// StageDispatchedUncertain means >=1 request/frame byte was written to the upstream peer,
	// and the connection failed or timed out before an explicit upstream acknowledgement or
	// complete response arrived. Bridge relays and clients NEVER silently replay work in this stage.
	StageDispatchedUncertain DeliveryStage = "DISPATCHED_UNCERTAIN"
	// StageConfirmed means the upstream peer explicitly acknowledged or completed the operation.
	StageConfirmed DeliveryStage = "CONFIRMED"
)

// Sentinel errors for errors.Is inspection.
var (
	ErrBridgeClosed         = errors.New("bridge: relay or client closed")
	ErrOverloaded           = errors.New("bridge: concurrency or session limit exceeded")
	ErrDestinationForbidden = errors.New("bridge: destination rejected by security policy")
	ErrIncompatiblePeer     = errors.New("bridge: incompatible peer protocol or contract version")
	ErrUncertainOutcome     = errors.New("bridge: upstream failed after dispatch; outcome is uncertain and was not replayed")
	ErrPeerIdentityRejected = errors.New("bridge: upstream TLS peer identity rejected")
	ErrOversizedDatagram    = errors.New("bridge: UDP datagram exceeds configured maximum bytes")
	ErrAmplificationBlocked = errors.New("bridge: upstream UDP response exceeds amplification cap")
	ErrFrameTooLarge        = errors.New("bridge: wire frame exceeds configured bounds")
	ErrMalformedFrame       = errors.New("bridge: malformed wire frame")
)

// BridgeError is a structured, attributable error returned across all bridge components.
type BridgeError struct {
	Category      ErrorCategory `json:"category"`
	Code          string        `json:"code"`
	Stage         DeliveryStage `json:"stage"`
	Uncertain     bool          `json:"uncertain"`
	Target        string        `json:"target,omitempty"`
	CorrelationID uint64        `json:"correlation_id,omitempty"`
	Message       string        `json:"message"`
	Cause         error         `json:"-"`
}

func (e *BridgeError) Error() string {
	if e == nil {
		return "<nil>"
	}
	unc := ""
	if e.Uncertain {
		unc = " [uncertain_outcome=true]"
	}
	if e.Cause != nil {
		return fmt.Sprintf("bridge [%s/%s stage=%s%s target=%s]: %s: %v",
			e.Category, e.Code, e.Stage, unc, e.Target, e.Message, e.Cause)
	}
	return fmt.Sprintf("bridge [%s/%s stage=%s%s target=%s]: %s",
		e.Category, e.Code, e.Stage, unc, e.Target, e.Message)
}

func (e *BridgeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is allows errors.Is matching against standard sentinel errors.
func (e *BridgeError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case ErrUncertainOutcome:
		return e.Uncertain || e.Category == CategoryUncertainOutcome
	case ErrDestinationForbidden:
		return e.Category == CategoryPolicyRejected
	case ErrIncompatiblePeer:
		return e.Category == CategoryIncompatibleContract
	case ErrOverloaded:
		return e.Category == CategoryLocalOverload
	}
	return false
}

// IsUncertainOutcome reports whether err represents a failure after bytes were dispatched
// to an upstream worker where the side effect may or may not have executed.
func IsUncertainOutcome(err error) bool {
	var be *BridgeError
	if errors.As(err, &be) {
		return be.Uncertain || be.Category == CategoryUncertainOutcome || be.Stage == StageDispatchedUncertain
	}
	return errors.Is(err, ErrUncertainOutcome)
}

// CategoryOf extracts the attributable ErrorCategory of err, or empty string if err == nil.
func CategoryOf(err error) ErrorCategory {
	if err == nil {
		return ""
	}
	var be *BridgeError
	if errors.As(err, &be) {
		return be.Category
	}
	if errors.Is(err, context.Canceled) {
		return CategoryDownstreamCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return CategoryTimeout
	}
	return CategoryUpstreamProtocolError
}

// StageOf extracts the DeliveryStage of err (defaults to StageBeforeWrite if unspecified).
func StageOf(err error) DeliveryStage {
	var be *BridgeError
	if errors.As(err, &be) && be.Stage != "" {
		return be.Stage
	}
	return StageBeforeWrite
}

// =============================================================================
// DestinationPolicy — SSRF, Open-Proxy, Unix Path & Upstream TLS Guard
// =============================================================================

// TargetEndpoint identifies an explicit upstream TCP, UDP, HTTP(S), or Unix domain socket peer.
type TargetEndpoint struct {
	// Network is "tcp", "tcp4", "tcp6", "udp", "udp4", "udp6", or "unix".
	Network string
	// Address is "host:port" for IP transports or filesystem socket path for "unix".
	Address string
	// TLSConfig enables upstream TLS/mTLS termination when non-nil (for TCP/HTTPS targets).
	TLSConfig *tls.Config
	// ServerName sets the expected TLS SNI and hostname verification target when TLSConfig != nil.
	ServerName string
	// AllowedPeerCNs optionally restricts upstream TLS leaf certificate CommonName values.
	AllowedPeerCNs []string
	// AllowedPeerDNSNames optionally restricts upstream TLS leaf certificate SAN DNS names.
	AllowedPeerDNSNames []string
}

func (t TargetEndpoint) String() string {
	return t.Network + "://" + t.Address
}

// DestinationPolicy enforces strict outbound target validation to prevent SSRF, open-proxy
// abuse, metadata-endpoint probing, and unauthorized filesystem socket access.
type DestinationPolicy struct {
	// AllowLoopback permits 127.0.0.0/8 and ::1 local worker targets (default true for local runtime IPC).
	AllowLoopback bool
	// AllowPrivateNetworks permits RFC1918 (10/8, 172.16/12, 192.168/16), RFC6598 (100.64/10),
	// and IPv6 ULA (fc00::/7) targets (default false).
	AllowPrivateNetworks bool
	// AllowPublicNetworks permits routable public IP addresses when matching AllowedHosts/AllowedPorts (default false).
	AllowPublicNetworks bool
	// AllowUnixSockets permits "unix" domain socket targets under AllowedUnixSocketPrefixes (default true).
	AllowUnixSockets bool
	// AllowedUnixSocketPrefixes restricts "unix" targets to canonicalized directory prefixes when non-empty.
	AllowedUnixSocketPrefixes []string
	// AllowedHosts, when non-empty, restricts TCP/UDP/HTTP targets to exact case-insensitive host/IP matches.
	AllowedHosts []string
	// AllowedPorts, when non-empty, restricts TCP/UDP/HTTP targets to explicit numeric ports.
	AllowedPorts []int
}

// DefaultLocalWorkerPolicy returns a locked-down DestinationPolicy permitting only explicit
// loopback (127.0.0.1 / ::1) and Unix domain socket workers, blocking all private LAN,
// cloud link-local metadata (169.254.169.254 / fe80::/10), unspecified, multicast, and public internet targets.
func DefaultLocalWorkerPolicy() DestinationPolicy {
	return DestinationPolicy{
		AllowLoopback:        true,
		AllowPrivateNetworks: false,
		AllowPublicNetworks:  false,
		AllowUnixSockets:     true,
	}
}

var (
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// ValidateTarget checks ep against the policy, resolving hostnames via resolver (if needed)
// and rejecting any forbidden IP range, port, host, or non-canonical Unix socket path.
func (p DestinationPolicy) ValidateTarget(ctx context.Context, ep TargetEndpoint) error {
	netName := strings.ToLower(strings.TrimSpace(ep.Network))
	addr := strings.TrimSpace(ep.Address)
	if netName == "" || addr == "" {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "EMPTY_TARGET",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  "target network and address must not be empty",
		}
	}

	if netName == "unix" {
		if !p.AllowUnixSockets {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "UNIX_SOCKET_FORBIDDEN",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  "unix domain socket targets are disabled by DestinationPolicy",
			}
		}
		if strings.Contains(addr, "\x00") {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "INVALID_UNIX_PATH",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  "unix socket path contains NUL byte",
			}
		}
		for _, seg := range strings.Split(filepath.ToSlash(addr), "/") {
			if seg == ".." {
				return &BridgeError{
					Category: CategoryPolicyRejected,
					Code:     "UNIX_PATH_TRAVERSAL",
					Stage:    StageBeforeWrite,
					Target:   ep.String(),
					Message:  "unix socket path must not contain '..' traversal segments",
				}
			}
		}
		cleanPath := filepath.Clean(addr)
		if !filepath.IsAbs(cleanPath) {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "RELATIVE_UNIX_PATH",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  "unix socket path must be absolute",
			}
		}
		// Resolve parent directory symlinks if parent exists (e.g. /tmp -> /private/tmp on macOS).
		resolvedDir := filepath.Dir(cleanPath)
		if evalDir, err := filepath.EvalSymlinks(resolvedDir); err == nil {
			cleanPath = filepath.Join(evalDir, filepath.Base(cleanPath))
		}
		if len(p.AllowedUnixSocketPrefixes) > 0 {
			matched := false
			for _, rawPrefix := range p.AllowedUnixSocketPrefixes {
				cleanPrefix := filepath.Clean(rawPrefix)
				if evalPfx, err := filepath.EvalSymlinks(cleanPrefix); err == nil {
					cleanPrefix = evalPfx
				}
				if cleanPath == cleanPrefix || strings.HasPrefix(cleanPath, cleanPrefix+string(filepath.Separator)) {
					matched = true
					break
				}
			}
			if !matched {
				return &BridgeError{
					Category: CategoryPolicyRejected,
					Code:     "UNIX_PREFIX_FORBIDDEN",
					Stage:    StageBeforeWrite,
					Target:   ep.String(),
					Message:  fmt.Sprintf("canonical unix socket %q is outside AllowedUnixSocketPrefixes", cleanPath),
				}
			}
		}
		return nil
	}

	switch netName {
	case "tcp", "tcp4", "tcp6", "udp", "udp4", "udp6":
	default:
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "UNSUPPORTED_NETWORK",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  fmt.Sprintf("unsupported network %q", ep.Network),
		}
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "INVALID_HOST_PORT",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  "invalid host:port target",
			Cause:    err,
		}
	}
	port, err := net.LookupPort(netName, portStr)
	if err != nil || port <= 0 || port > 65535 {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "INVALID_PORT",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  fmt.Sprintf("invalid numeric port %q", portStr),
			Cause:    err,
		}
	}

	if len(p.AllowedPorts) > 0 {
		portAllowed := false
		for _, ap := range p.AllowedPorts {
			if ap == port {
				portAllowed = true
				break
			}
		}
		if !portAllowed {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "PORT_NOT_ALLOWED",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  fmt.Sprintf("port %d is not in AllowedPorts", port),
			}
		}
	}

	cleanHost := strings.Trim(host, "[]")
	if cleanHost == "" {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "WILDCARD_TARGET_FORBIDDEN",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  "empty/wildcard destination host is forbidden",
		}
	}

	if len(p.AllowedHosts) > 0 {
		hostAllowed := false
		for _, ah := range p.AllowedHosts {
			if strings.EqualFold(strings.TrimSpace(ah), cleanHost) {
				hostAllowed = true
				break
			}
		}
		if !hostAllowed {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "HOST_NOT_ALLOWED",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  fmt.Sprintf("host %q is not in AllowedHosts", cleanHost),
			}
		}
	}

	var ips []netip.Addr
	if parsedIP, parseErr := netip.ParseAddr(cleanHost); parseErr == nil {
		ips = []netip.Addr{parsedIP.Unmap()}
	} else {
		if ctx == nil {
			ctx = context.Background()
		}
		resolved, lookupErr := net.DefaultResolver.LookupNetIP(ctx, "ip", cleanHost)
		if lookupErr != nil || len(resolved) == 0 {
			return &BridgeError{
				Category: CategoryUpstreamUnavailable,
				Code:     "DNS_RESOLUTION_FAILED",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  fmt.Sprintf("failed resolving target host %q", cleanHost),
				Cause:    lookupErr,
			}
		}
		for _, r := range resolved {
			ips = append(ips, r.Unmap())
		}
	}

	for _, ip := range ips {
		if err := p.ValidateResolvedIP(ip, ep.String()); err != nil {
			return err
		}
	}
	return nil
}

// ValidateResolvedIP verifies a resolved netip.Addr against SSRF and network-scope rules.
// Checking the resolved IP at dial time prevents DNS-rebinding TOCTOU attacks.
func (p DestinationPolicy) ValidateResolvedIP(ip netip.Addr, targetLabel string) error {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "FORBIDDEN_SPECIAL_IP",
			Stage:    StageBeforeWrite,
			Target:   targetLabel,
			Message:  fmt.Sprintf("unspecified or multicast destination IP %s is forbidden", ip),
		}
	}
	// Always block link-local / cloud metadata endpoints (169.254.0.0/16, fe80::/10).
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "METADATA_LINK_LOCAL_FORBIDDEN",
			Stage:    StageBeforeWrite,
			Target:   targetLabel,
			Message:  fmt.Sprintf("link-local / metadata IP %s is strictly forbidden (SSRF protection)", ip),
		}
	}
	// Block IPv4 limited broadcast 255.255.255.255.
	if ip.Is4() && ip.As4() == [4]byte{255, 255, 255, 255} {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "BROADCAST_IP_FORBIDDEN",
			Stage:    StageBeforeWrite,
			Target:   targetLabel,
			Message:  "IPv4 broadcast destination is forbidden",
		}
	}
	if ip.IsLoopback() {
		if !p.AllowLoopback {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "LOOPBACK_FORBIDDEN",
				Stage:    StageBeforeWrite,
				Target:   targetLabel,
				Message:  fmt.Sprintf("loopback destination %s is disabled by DestinationPolicy", ip),
			}
		}
		return nil
	}
	if ip.IsPrivate() || cgnatPrefix.Contains(ip) {
		if !p.AllowPrivateNetworks {
			return &BridgeError{
				Category: CategoryPolicyRejected,
				Code:     "PRIVATE_NETWORK_FORBIDDEN",
				Stage:    StageBeforeWrite,
				Target:   targetLabel,
				Message:  fmt.Sprintf("private/CGNAT network IP %s is disabled by DestinationPolicy", ip),
			}
		}
		return nil
	}
	if !p.AllowPublicNetworks {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "PUBLIC_NETWORK_FORBIDDEN",
			Stage:    StageBeforeWrite,
			Target:   targetLabel,
			Message:  fmt.Sprintf("public network IP %s is disabled by DestinationPolicy", ip),
		}
	}
	return nil
}

// VerifyUpstreamTLSIdentity validates the upstream peer certificate after TLS handshake completion.
func VerifyUpstreamTLSIdentity(ep TargetEndpoint, cs tls.ConnectionState) error {
	if len(ep.AllowedPeerCNs) == 0 && len(ep.AllowedPeerDNSNames) == 0 {
		return nil
	}
	if len(cs.PeerCertificates) == 0 {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "MISSING_UPSTREAM_PEER_CERT",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  "upstream peer did not present a TLS certificate required by AllowedPeerCNs/AllowedPeerDNSNames",
			Cause:    ErrPeerIdentityRejected,
		}
	}
	leaf := cs.PeerCertificates[0]
	matched := false
	for _, cn := range ep.AllowedPeerCNs {
		if strings.TrimSpace(cn) != "" && leaf.Subject.CommonName == strings.TrimSpace(cn) {
			matched = true
			break
		}
	}
	if !matched {
		for _, wantDNS := range ep.AllowedPeerDNSNames {
			wantDNS = strings.TrimSpace(wantDNS)
			for _, gotDNS := range leaf.DNSNames {
				if wantDNS != "" && strings.EqualFold(gotDNS, wantDNS) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
	}
	if !matched {
		return &BridgeError{
			Category: CategoryPolicyRejected,
			Code:     "UPSTREAM_PEER_IDENTITY_MISMATCH",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  fmt.Sprintf("upstream peer cert CN=%q SANs=%v not in allowed list", leaf.Subject.CommonName, leaf.DNSNames),
			Cause:    ErrPeerIdentityRejected,
		}
	}
	return nil
}

// DialValidatedStream dials a validated TCP or Unix upstream endpoint, enforcing DNS-rebinding-safe
// IP verification on the dialed address and optional TLS handshake + peer identity verification.
func DialValidatedStream(ctx context.Context, ep TargetEndpoint, policy DestinationPolicy, timeout time.Duration) (net.Conn, error) {
	if err := policy.ValidateTarget(ctx, ep); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var dialer net.Dialer
	netName := strings.ToLower(strings.TrimSpace(ep.Network))
	targetAddr := strings.TrimSpace(ep.Address)

	if netName != "unix" {
		host, portStr, _ := net.SplitHostPort(targetAddr)
		cleanHost := strings.Trim(host, "[]")
		if parsedIP, err := netip.ParseAddr(cleanHost); err == nil {
			if vErr := policy.ValidateResolvedIP(parsedIP, ep.String()); vErr != nil {
				return nil, vErr
			}
			targetAddr = net.JoinHostPort(parsedIP.Unmap().String(), portStr)
		} else {
			ips, lookupErr := net.DefaultResolver.LookupNetIP(dialCtx, "ip", cleanHost)
			if lookupErr != nil || len(ips) == 0 {
				return nil, &BridgeError{
					Category: CategoryUpstreamUnavailable,
					Code:     "DNS_LOOKUP_FAILED",
					Stage:    StageBeforeWrite,
					Target:   ep.String(),
					Message:  "failed resolving upstream host",
					Cause:    lookupErr,
				}
			}
			chosen := ips[0].Unmap()
			for _, ip := range ips {
				if vErr := policy.ValidateResolvedIP(ip, ep.String()); vErr != nil {
					return nil, vErr
				}
			}
			targetAddr = net.JoinHostPort(chosen.String(), portStr)
		}
	}

	rawConn, err := dialer.DialContext(dialCtx, netName, targetAddr)
	if err != nil {
		cat := CategoryUpstreamUnavailable
		if errors.Is(ctx.Err(), context.Canceled) {
			cat = CategoryDownstreamCancelled
		} else if errors.Is(err, context.DeadlineExceeded) {
			cat = CategoryTimeout
		}
		return nil, &BridgeError{
			Category: cat,
			Code:     "UPSTREAM_DIAL_FAILED",
			Stage:    StageBeforeWrite,
			Target:   ep.String(),
			Message:  "failed dialing upstream endpoint",
			Cause:    err,
		}
	}

	if ep.TLSConfig != nil {
		tlsCfg := ep.TLSConfig.Clone()
		if tlsCfg.MinVersion == 0 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		if ep.ServerName != "" && tlsCfg.ServerName == "" {
			tlsCfg.ServerName = ep.ServerName
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		_ = tlsConn.SetDeadline(time.Now().Add(timeout))
		hsErr := tlsConn.HandshakeContext(dialCtx)
		_ = tlsConn.SetDeadline(time.Time{})
		if hsErr != nil {
			_ = rawConn.Close()
			return nil, &BridgeError{
				Category: CategoryUpstreamProtocolError,
				Code:     "UPSTREAM_TLS_HANDSHAKE_FAILED",
				Stage:    StageBeforeWrite,
				Target:   ep.String(),
				Message:  "upstream TLS handshake failed",
				Cause:    hsErr,
			}
		}
		if idErr := VerifyUpstreamTLSIdentity(ep, tlsConn.ConnectionState()); idErr != nil {
			_ = tlsConn.Close()
			return nil, idErr
		}
		return tlsConn, nil
	}

	return rawConn, nil
}

// =============================================================================
// Forwarded Header Sanitization & Secret Redaction
// =============================================================================

var hopByHopHeaders = []string{
	"Connection",
	"Proxy-Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

// ForwardedHeaderPolicy controls how HTTP headers are sanitized and enriched across bridge hops.
type ForwardedHeaderPolicy struct {
	// TrustDownstreamForwardedHeaders preserves incoming X-Forwarded-* headers ONLY when true
	// (default false: untrusted client X-Forwarded-*, Forwarded, and X-Real-IP headers are stripped).
	TrustDownstreamForwardedHeaders bool
	// StripHeaders lists inbound header names (or prefixes ending with "*") stripped from untrusted requests.
	// By default, "X-Raw-Secret" and "X-Rawgo-Internal-*" are always stripped before upstream injection.
	StripHeaders []string
	// InjectUpstreamHeaders sets trusted bridge-owned headers on the upstream request (e.g. X-Raw-Secret).
	InjectUpstreamHeaders map[string]string
	// StripUpstreamResponseHeaders strips internal backend headers before returning responses downstream.
	StripUpstreamResponseHeaders []string
	// AllowWebSocketUpgrade preserves Connection: Upgrade and Upgrade: websocket when valid.
	AllowWebSocketUpgrade bool
}

// DefaultForwardedHeaderPolicy returns secure header sanitization defaults that strip spoofed
// X-Forwarded-*, Forwarded, X-Real-IP, and X-Raw-Secret headers from untrusted downstream clients.
func DefaultForwardedHeaderPolicy() ForwardedHeaderPolicy {
	return ForwardedHeaderPolicy{
		TrustDownstreamForwardedHeaders: false,
		StripHeaders:                    []string{"X-Raw-Secret", "X-Rawgo-Internal-*"},
		StripUpstreamResponseHeaders:    []string{"X-Raw-Secret", "X-Powered-By"},
		AllowWebSocketUpgrade:           true,
	}
}

// SanitizeForwardedHeaders clones and sanitizes downstream HTTP headers for upstream forwarding.
func SanitizeForwardedHeaders(
	in http.Header,
	clientRemoteAddr string,
	inHost string,
	isTLS bool,
	isWSUpgrade bool,
	policy ForwardedHeaderPolicy,
) http.Header {
	out := make(http.Header, len(in)+4)
	for k, vals := range in {
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[http.CanonicalHeaderKey(k)] = cp
	}

	// Remove any connection-nominated hop-by-hop headers first.
	for _, connVal := range out.Values("Connection") {
		for _, tok := range strings.Split(connVal, ",") {
			tok = strings.TrimSpace(tok)
			if tok != "" && (!isWSUpgrade || !strings.EqualFold(tok, "upgrade")) {
				out.Del(tok)
			}
		}
	}
	for _, h := range hopByHopHeaders {
		if isWSUpgrade && (strings.EqualFold(h, "Connection") || strings.EqualFold(h, "Upgrade")) {
			continue
		}
		out.Del(h)
	}
	if isWSUpgrade {
		out.Set("Connection", "Upgrade")
		out.Set("Upgrade", "websocket")
	}

	// Always strip spoofed internal secrets from downstream callers before injecting configured secrets.
	out.Del("X-Raw-Secret")
	for k := range out {
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "x-rawgo-internal-") {
			out.Del(k)
		}
	}
	for _, pattern := range policy.StripHeaders {
		p := strings.TrimSpace(pattern)
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "*") {
			pfx := strings.ToLower(strings.TrimSuffix(p, "*"))
			for k := range out {
				if strings.HasPrefix(strings.ToLower(k), pfx) {
					out.Del(k)
				}
			}
		} else {
			out.Del(p)
		}
	}

	// Strip untrusted forwarding headers unless downstream proxy is explicitly trusted.
	if !policy.TrustDownstreamForwardedHeaders {
		out.Del("Forwarded")
		out.Del("X-Forwarded-For")
		out.Del("X-Forwarded-Proto")
		out.Del("X-Forwarded-Host")
		out.Del("X-Forwarded-Port")
		out.Del("X-Real-Ip")
	}

	clientIP := strings.TrimSpace(clientRemoteAddr)
	if host, _, err := net.SplitHostPort(clientIP); err == nil {
		clientIP = host
	}
	if clientIP != "" {
		if prior := out.Get("X-Forwarded-For"); prior != "" && policy.TrustDownstreamForwardedHeaders {
			out.Set("X-Forwarded-For", prior+", "+clientIP)
		} else {
			out.Set("X-Forwarded-For", clientIP)
		}
		out.Set("X-Real-Ip", clientIP)
	}

	proto := "http"
	if isTLS {
		proto = "https"
	}
	if !policy.TrustDownstreamForwardedHeaders || out.Get("X-Forwarded-Proto") == "" {
		out.Set("X-Forwarded-Proto", proto)
	}
	if inHost != "" && (!policy.TrustDownstreamForwardedHeaders || out.Get("X-Forwarded-Host") == "") {
		out.Set("X-Forwarded-Host", inHost)
	}

	for k, v := range policy.InjectUpstreamHeaders {
		if strings.TrimSpace(k) != "" {
			out.Set(k, v)
		}
	}
	return out
}

// SanitizeUpstreamResponseHeaders strips hop-by-hop and internal headers before writing downstream.
func SanitizeUpstreamResponseHeaders(dst, src http.Header, isWSUpgrade bool, stripExtra []string) {
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		skip := false
		for _, h := range hopByHopHeaders {
			if strings.EqualFold(ck, h) {
				if isWSUpgrade && (strings.EqualFold(h, "Connection") || strings.EqualFold(h, "Upgrade")) {
					continue
				}
				skip = true
				break
			}
		}
		if skip || strings.EqualFold(ck, "X-Raw-Secret") {
			continue
		}
		for _, ex := range stripExtra {
			if strings.EqualFold(ck, strings.TrimSpace(ex)) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

// RedactHeaders returns a diagnostic-safe map with credentials, cookies, tokens, and secrets redacted.
func RedactHeaders(h http.Header) map[string]string {
	safe := make(map[string]string, len(h))
	for k, vals := range h {
		lk := strings.ToLower(k)
		if lk == "authorization" || lk == "proxy-authorization" || lk == "cookie" || lk == "set-cookie" ||
			lk == "x-raw-secret" || strings.Contains(lk, "secret") || strings.Contains(lk, "token") ||
			strings.Contains(lk, "api-key") || strings.Contains(lk, "apikey") {
			safe[k] = "[REDACTED]"
			continue
		}
		safe[k] = strings.Join(vals, ", ")
	}
	return safe
}

// =============================================================================
// Bridge Telemetry & Redacted Diagnostics
// =============================================================================

// DiagnosticEvent records structured, secret-safe bridge lifecycle and failure telemetry.
type DiagnosticEvent struct {
	Timestamp     time.Time     `json:"timestamp"`
	Transport     string        `json:"transport"`
	Target        string        `json:"target,omitempty"`
	CorrelationID uint64        `json:"correlation_id,omitempty"`
	Category      ErrorCategory `json:"category,omitempty"`
	Stage         DeliveryStage `json:"stage,omitempty"`
	Uncertain     bool          `json:"uncertain,omitempty"`
	Duration      time.Duration `json:"duration_ns,omitempty"`
	BytesIn       int64         `json:"bytes_in,omitempty"`
	BytesOut      int64         `json:"bytes_out,omitempty"`
	Message       string        `json:"message"`
}

// BridgeMetrics tracks lock-free atomic counters across relays and wire clients/servers.
type BridgeMetrics struct {
	RequestsStarted       atomic.Uint64
	RequestsCompleted     atomic.Uint64
	ActiveInFlight        atomic.Int64
	BytesDownstreamToUp   atomic.Uint64
	BytesUpstreamToDown   atomic.Uint64
	PolicyRejections      atomic.Uint64
	OverloadRejections    atomic.Uint64
	UpstreamUnavailable   atomic.Uint64
	IncompatibleRejects   atomic.Uint64
	DownstreamCancels     atomic.Uint64
	Timeouts              atomic.Uint64
	UncertainOutcomes     atomic.Uint64
	WebSocketUpgrades     atomic.Uint64
	UDPActiveSessions     atomic.Int64
	UDPSessionsEvicted    atomic.Uint64
	UDPAmplificationDrops atomic.Uint64
	HostCallbacksHandled  atomic.Uint64
	FastCGIRequests       atomic.Uint64
	EventsSent            atomic.Uint64
	EventsReceived        atomic.Uint64
	EventsDropped         atomic.Uint64
}

// BridgeMetricsSnapshot is a JSON-serializable snapshot of BridgeMetrics.
type BridgeMetricsSnapshot struct {
	RequestsStarted       uint64 `json:"requests_started"`
	RequestsCompleted     uint64 `json:"requests_completed"`
	ActiveInFlight        int64  `json:"active_in_flight"`
	BytesDownstreamToUp   uint64 `json:"bytes_downstream_to_up"`
	BytesUpstreamToDown   uint64 `json:"bytes_upstream_to_down"`
	PolicyRejections      uint64 `json:"policy_rejections"`
	OverloadRejections    uint64 `json:"overload_rejections"`
	UpstreamUnavailable   uint64 `json:"upstream_unavailable"`
	IncompatibleRejects   uint64 `json:"incompatible_rejects"`
	DownstreamCancels     uint64 `json:"downstream_cancels"`
	Timeouts              uint64 `json:"timeouts"`
	UncertainOutcomes     uint64 `json:"uncertain_outcomes"`
	WebSocketUpgrades     uint64 `json:"websocket_upgrades"`
	UDPActiveSessions     int64  `json:"udp_active_sessions"`
	UDPSessionsEvicted    uint64 `json:"udp_sessions_evicted"`
	UDPAmplificationDrops uint64 `json:"udp_amplification_drops"`
	HostCallbacksHandled  uint64 `json:"host_callbacks_handled"`
	FastCGIRequests       uint64 `json:"fastcgi_requests"`
	EventsSent            uint64 `json:"events_sent"`
	EventsReceived        uint64 `json:"events_received"`
	EventsDropped         uint64 `json:"events_dropped"`
}

// Snapshot returns an atomic point-in-time copy of m.
func (m *BridgeMetrics) Snapshot() BridgeMetricsSnapshot {
	if m == nil {
		return BridgeMetricsSnapshot{}
	}
	return BridgeMetricsSnapshot{
		RequestsStarted:       m.RequestsStarted.Load(),
		RequestsCompleted:     m.RequestsCompleted.Load(),
		ActiveInFlight:        m.ActiveInFlight.Load(),
		BytesDownstreamToUp:   m.BytesDownstreamToUp.Load(),
		BytesUpstreamToDown:   m.BytesUpstreamToDown.Load(),
		PolicyRejections:      m.PolicyRejections.Load(),
		OverloadRejections:    m.OverloadRejections.Load(),
		UpstreamUnavailable:   m.UpstreamUnavailable.Load(),
		IncompatibleRejects:   m.IncompatibleRejects.Load(),
		DownstreamCancels:     m.DownstreamCancels.Load(),
		Timeouts:              m.Timeouts.Load(),
		UncertainOutcomes:     m.UncertainOutcomes.Load(),
		WebSocketUpgrades:     m.WebSocketUpgrades.Load(),
		UDPActiveSessions:     m.UDPActiveSessions.Load(),
		UDPSessionsEvicted:    m.UDPSessionsEvicted.Load(),
		UDPAmplificationDrops: m.UDPAmplificationDrops.Load(),
		HostCallbacksHandled:  m.HostCallbacksHandled.Load(),
		FastCGIRequests:       m.FastCGIRequests.Load(),
		EventsSent:            m.EventsSent.Load(),
		EventsReceived:        m.EventsReceived.Load(),
		EventsDropped:         m.EventsDropped.Load(),
	}
}

func (m *BridgeMetrics) recordError(err error) {
	if m == nil || err == nil {
		return
	}
	if IsUncertainOutcome(err) {
		m.UncertainOutcomes.Add(1)
		return
	}
	switch CategoryOf(err) {
	case CategoryPolicyRejected:
		m.PolicyRejections.Add(1)
	case CategoryLocalOverload:
		m.OverloadRejections.Add(1)
	case CategoryUpstreamUnavailable:
		m.UpstreamUnavailable.Add(1)
	case CategoryIncompatibleContract:
		m.IncompatibleRejects.Add(1)
	case CategoryDownstreamCancelled:
		m.DownstreamCancels.Add(1)
	case CategoryTimeout:
		m.Timeouts.Add(1)
	}
}
