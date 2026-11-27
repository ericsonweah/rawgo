package unified

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified/uhttp"
	"github.com/ericsonweah/rawgo/primitives/unified/utcp"
	"github.com/ericsonweah/rawgo/primitives/unified/uudp"
	"github.com/ericsonweah/rawgo/primitives/unified/uws"
)

// Version is the semantic version of the standalone rawgo-unified primitive.
const Version = "0.12.0"

// ErrorCode classifies unified server startup, binding, classification, security, and lifecycle errors.
type ErrorCode string

const (
	ErrCodeOK                           ErrorCode = ""
	ErrCodeInvalidConfig                ErrorCode = "INVALID_CONFIG"
	ErrCodeServerClosed                 ErrorCode = "SERVER_CLOSED"
	ErrCodeAlreadyRunning               ErrorCode = "ALREADY_RUNNING"
	ErrCodeShutdownTimeout              ErrorCode = "SHUTDOWN_TIMEOUT"
	ErrCodeBindFailed                   ErrorCode = "BIND_FAILED"
	ErrCodeTCPPortOccupied              ErrorCode = "TCP_PORT_OCCUPIED"
	ErrCodeUDPPortOccupied              ErrorCode = "UDP_PORT_OCCUPIED"
	ErrCodePortMismatch                 ErrorCode = "PORT_MISMATCH"
	ErrCodePortZeroExhausted            ErrorCode = "PORT_ZERO_EXHAUSTED"
	ErrCodeConflictingProtocolSelector  ErrorCode = "CONFLICTING_PROTOCOL_SELECTOR"
	ErrCodeUnknownProtocol              ErrorCode = "UNKNOWN_PROTOCOL"
	ErrCodeAmbiguousProtocol            ErrorCode = "AMBIGUOUS_PROTOCOL"
	ErrCodeClassificationTimeout        ErrorCode = "CLASSIFICATION_TIMEOUT"
	ErrCodeSilentClient                 ErrorCode = "SILENT_CLIENT"
	ErrCodeTruncatedHandshake           ErrorCode = "TRUNCATED_HANDSHAKE"
	ErrCodePlaintextRejectedOnTLSPort   ErrorCode = "PLAINTEXT_REJECTED_ON_TLS_PORT"
	ErrCodeUnexpectedTLSOnPlaintextPort ErrorCode = "UNEXPECTED_TLS_ON_PLAINTEXT_PORT"
	ErrCodeTLSHandshakeFailed           ErrorCode = "TLS_HANDSHAKE_FAILED"
	ErrCodeClientIdentityRejected       ErrorCode = "CLIENT_IDENTITY_REJECTED"
	ErrCodeOverloaded                   ErrorCode = "OVERLOADED"
	ErrCodeCPUExecutionOverloaded       ErrorCode = "CPU_EXECUTION_OVERLOADED"
	ErrCodeRateLimited                  ErrorCode = "RATE_LIMITED"
	ErrCodeServiceNotFound              ErrorCode = "SERVICE_NOT_FOUND"
	ErrCodeDiagnosticsDisabled          ErrorCode = "DIAGNOSTICS_DISABLED"
	ErrCodeDiagnosticsUnauthorized      ErrorCode = "DIAGNOSTICS_UNAUTHORIZED"
	ErrCodeTruncatedDatagram            ErrorCode = "TRUNCATED_DATAGRAM"
	ErrCodeAmplificationExceeded        ErrorCode = "AMPLIFICATION_EXCEEDED"
	ErrCodeUntrustedProxyProtocol        ErrorCode = "UNTRUSTED_PROXY_PROTOCOL"
	ErrCodeMalformedProxyProtocol        ErrorCode = "MALFORMED_PROXY_PROTOCOL"
	ErrCodeAdaptiveConcurrencyOverloaded ErrorCode = "ADAPTIVE_CONCURRENCY_OVERLOADED"
	ErrCodeCgroupV2Unavailable           ErrorCode = "CGROUP_V2_UNAVAILABLE"
	ErrCodeHandoffAuthFailed             ErrorCode = "HANDOFF_AUTH_FAILED"
	ErrCodeTenantFairQueueOverloaded     ErrorCode = "TENANT_FAIR_QUEUE_OVERLOADED"
	ErrCodeDeadlineBudgetExceeded        ErrorCode = "DEADLINE_BUDGET_EXCEEDED"
	ErrCodeCircuitOpen                   ErrorCode = "CIRCUIT_OPEN"
	ErrCodeCoDelQueueShed                ErrorCode = "CODEL_QUEUE_SHED"
	ErrCodeCoDelQueueFull                ErrorCode = "CODEL_QUEUE_FULL"
	ErrCodeCostLimitExceeded             ErrorCode = "COST_LIMIT_EXCEEDED"
)

// UnifiedError is an inspectable, structured error returned by rawgo-unified.
type UnifiedError struct {
	Code      ErrorCode
	Transport string
	Addr      string
	Message   string
	Cause     error
	Temporary bool
	Timeout   bool
}

func (e *UnifiedError) Error() string {
	if e == nil {
		return "<nil>"
	}
	var b strings.Builder
	b.WriteString("unified")
	if e.Transport != "" {
		b.WriteString("(")
		b.WriteString(e.Transport)
		if e.Addr != "" {
			b.WriteString("@")
			b.WriteString(e.Addr)
		}
		b.WriteString(")")
	}
	if e.Code != "" {
		b.WriteString(" [")
		b.WriteString(string(e.Code))
		b.WriteString("]")
	}
	b.WriteString(": ")
	b.WriteString(e.Message)
	if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(e.Cause.Error())
	}
	return b.String()
}

func (e *UnifiedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *UnifiedError) Is(target error) bool {
	if e == nil || target == nil {
		return e == target
	}
	if t, ok := target.(*UnifiedError); ok {
		if t.Code != "" && e.Code == t.Code {
			return true
		}
		if t.Code == ErrCodeOverloaded && (e.Code == ErrCodeCPUExecutionOverloaded || e.Code == ErrCodeSubprocessOverloaded || e.Code == ErrCodeAdaptiveConcurrencyOverloaded || e.Code == ErrCodeTenantFairQueueOverloaded || e.Code == ErrCodeCircuitOpen || e.Code == ErrCodeCoDelQueueShed || e.Code == ErrCodeCoDelQueueFull || e.Code == ErrCodeCostLimitExceeded) {
			return true
		}
	}
	return false
}

// Sentinel errors for errors.Is classification.
var (
	ErrInvalidConfig                = &UnifiedError{Code: ErrCodeInvalidConfig, Message: "invalid server configuration"}
	ErrServerClosed                 = &UnifiedError{Code: ErrCodeServerClosed, Message: "server is closed or shutting down"}
	ErrAlreadyRunning               = &UnifiedError{Code: ErrCodeAlreadyRunning, Message: "server is already running"}
	ErrShutdownTimeout              = &UnifiedError{Code: ErrCodeShutdownTimeout, Message: "graceful shutdown deadline exceeded", Timeout: true}
	ErrBindFailed                   = &UnifiedError{Code: ErrCodeBindFailed, Message: "failed to bind coordinated transport endpoint"}
	ErrTCPPortOccupied              = &UnifiedError{Code: ErrCodeTCPPortOccupied, Transport: "tcp", Message: "TCP port is already occupied or unavailable"}
	ErrUDPPortOccupied              = &UnifiedError{Code: ErrCodeUDPPortOccupied, Transport: "udp", Message: "UDP port is already occupied or unavailable; TCP listener rolled back"}
	ErrPortMismatch                 = &UnifiedError{Code: ErrCodePortMismatch, Message: "TCP listener and UDP packet connection do not share the same numeric port"}
	ErrPortZeroExhausted            = &UnifiedError{Code: ErrCodePortZeroExhausted, Message: "exhausted retries attempting to allocate a matching port-zero TCP+UDP pair"}
	ErrConflictingProtocolSelector  = &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Message: "conflicting or ambiguous protocol selector registration"}
	ErrUnknownProtocol              = &UnifiedError{Code: ErrCodeUnknownProtocol, Transport: "tcp", Message: "incoming bytes do not match any enabled protocol signature"}
	ErrAmbiguousProtocol            = &UnifiedError{Code: ErrCodeAmbiguousProtocol, Transport: "tcp", Message: "incoming bytes remain ambiguous across multiple protocol matchers at classification byte limit"}
	ErrClassificationTimeout        = &UnifiedError{Code: ErrCodeClassificationTimeout, Transport: "tcp", Message: "protocol classification timed out waiting for decisive bytes", Timeout: true, Temporary: true}
	ErrSilentClient                 = &UnifiedError{Code: ErrCodeSilentClient, Transport: "tcp", Message: "client sent zero bytes before classification deadline and no server-first service is enabled", Timeout: true}
	ErrTruncatedHandshake           = &UnifiedError{Code: ErrCodeTruncatedHandshake, Transport: "tcp", Message: "client closed connection before sending a complete protocol prefix"}
	ErrPlaintextRejectedOnTLSPort   = &UnifiedError{Code: ErrCodePlaintextRejectedOnTLSPort, Transport: "tls", Message: "plaintext traffic rejected on TLS-required endpoint"}
	ErrUnexpectedTLSOnPlaintextPort = &UnifiedError{Code: ErrCodeUnexpectedTLSOnPlaintextPort, Transport: "tcp", Message: "TLS ClientHello received on plaintext-only endpoint"}
	ErrTLSHandshakeFailed           = &UnifiedError{Code: ErrCodeTLSHandshakeFailed, Transport: "tls", Message: "TLS handshake failed"}
	ErrClientIdentityRejected       = &UnifiedError{Code: ErrCodeClientIdentityRejected, Transport: "tls", Message: "TLS client certificate identity rejected"}
	ErrOverloaded                   = &UnifiedError{Code: ErrCodeOverloaded, Message: "server concurrency or connection capacity exceeded", Temporary: true}
	ErrCPUExecutionOverloaded       = &UnifiedError{Code: ErrCodeCPUExecutionOverloaded, Message: "CPU execution budget concurrency or queue limit exceeded", Temporary: true}
	ErrRateLimited                  = &UnifiedError{Code: ErrCodeRateLimited, Message: "client rate or per-IP connection limit exceeded", Temporary: true}
	ErrServiceNotFound              = &UnifiedError{Code: ErrCodeServiceNotFound, Message: "registered protocol service not found"}
	ErrDiagnosticsDisabled          = &UnifiedError{Code: ErrCodeDiagnosticsDisabled, Transport: "http", Message: "administrative diagnostics are opt-in and currently disabled"}
	ErrDiagnosticsUnauthorized      = &UnifiedError{Code: ErrCodeDiagnosticsUnauthorized, Transport: "http", Message: "diagnostic request lacks valid authorization"}
	ErrTruncatedDatagram            = &UnifiedError{Code: ErrCodeTruncatedDatagram, Transport: "udp", Message: "UDP datagram exceeded buffer/limit and was truncated"}
	ErrAmplificationExceeded        = &UnifiedError{Code: ErrCodeAmplificationExceeded, Transport: "udp", Message: "UDP response exceeds configured anti-amplification budget"}
	ErrUntrustedProxyProtocol        = &UnifiedError{Code: ErrCodeUntrustedProxyProtocol, Transport: "tcp", Message: "PROXY protocol header rejected from untrusted peer address"}
	ErrMalformedProxyProtocol        = &UnifiedError{Code: ErrCodeMalformedProxyProtocol, Transport: "tcp", Message: "malformed or truncated PROXY protocol header"}
	ErrAdaptiveConcurrencyOverloaded = errors.New("unified: adaptive concurrency limit exceeded")
	ErrCgroupV2Unavailable           = errors.New("unified: linux cgroup v2 hierarchy unavailable")
	ErrCircuitOpen                   = &UnifiedError{Code: ErrCodeCircuitOpen, Transport: "http", Message: "circuit breaker is open; fast-failing request", Temporary: true}
	ErrHandoffAuthFailed             = &UnifiedError{Code: ErrCodeHandoffAuthFailed, Transport: "unix", Message: "hitless handoff HMAC-SHA256 authentication failed"}
	ErrTenantFairQueueOverloaded     = &UnifiedError{Code: ErrCodeTenantFairQueueOverloaded, Transport: "http", Message: "tenant weighted fair-queue capacity or timeout exceeded", Temporary: true}
	ErrDeadlineBudgetExceeded        = &UnifiedError{Code: ErrCodeDeadlineBudgetExceeded, Transport: "http", Message: "inbound request deadline budget expired or below minimum execution budget", Timeout: true, Temporary: true}
)

// TLSMode defines the plaintext vs TLS security policy for the TCP listener.
type TLSMode uint8

const (
	// TLSModeDisabled accepts only plaintext TCP/HTTP/WS connections and deterministically
	// rejects accidental TLS ClientHello records with ErrUnexpectedTLSOnPlaintextPort.
	TLSModeDisabled TLSMode = iota

	// TLSModeRequired requires TLS 1.2+ on every TCP connection and deterministically
	// rejects plaintext connections with ErrPlaintextRejectedOnTLSPort. Never downgrades.
	TLSModeRequired

	// TLSModeMixedOptional explicitly allows both TLS and plaintext TCP connections on the
	// same port by inspecting the initial TLS record header (0x16 0x03 0x00..0x04).
	// A failed TLS handshake is always aborted and never falls back to plaintext.
	TLSModeMixedOptional
)

func (m TLSMode) String() string {
	switch m {
	case TLSModeDisabled:
		return "DISABLED"
	case TLSModeRequired:
		return "REQUIRED"
	case TLSModeMixedOptional:
		return "MIXED_OPTIONAL"
	default:
		return fmt.Sprintf("TLSMode(%d)", uint8(m))
	}
}

// TLSConfig configures server-side TLS 1.2/1.3, dynamic certificate rotation, mTLS client
// verification, and ALPN protocol negotiation for all TCP-based protocols (HTTPS, WSS, TLS TCP).
// Note: TCP TLS does NOT encrypt or authenticate the companion UDP endpoint.
type TLSConfig struct {
	CertFile     string
	KeyFile      string
	CertPEM        []byte
	KeyPEM         []byte
	Certificates   []tls.Certificate
	Reloader       *uhttp.DynamicCertReloader
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)

	MinVersion uint16
	MaxVersion uint16

	ClientAuth   tls.ClientAuthType
	ClientCAs    *x509.CertPool
	ClientCAPEM  []byte
	ClientCAFile string

	// NextProtos overrides the default ALPN protocol list if non-empty.
	// By default, unified automatically populates ["h2", "http/1.1", "rawgo-tcp-v1", ...custom service ALPNs].
	NextProtos []string

	// RequireALPNForCustomTCP, when true, requires TLS custom TCP services to be negotiated via ALPN
	// rather than post-handshake byte peeking.
	RequireALPNForCustomTCP bool

	// Optional mTLS peer certificate identity allowlists enforced immediately upon handshake completion
	// across all TLS-secured TCP paths (HTTPS, WSS, RawGo TCP Envelope v1, and custom TCP services).
	AllowedClientCNs      []string
	AllowedClientDNSNames []string
	AllowedClientURIs     []string

	// VerifyPeerIdentity is an optional callback invoked after TLS handshake completion to inspect
	// verified peer certificates or negotiated TLS parameters. Returning a non-nil error rejects
	// the connection with ErrClientIdentityRejected without ever downgrading to plaintext.
	VerifyPeerIdentity func(cs tls.ConnectionState) error
}

// VerifyConnectionIdentity validates peer certificate identity constraints configured on TLSConfig.
func (tc *TLSConfig) VerifyConnectionIdentity(cs tls.ConnectionState) error {
	if tc == nil {
		return nil
	}
	needAllowlist := len(tc.AllowedClientCNs) > 0 || len(tc.AllowedClientDNSNames) > 0 || len(tc.AllowedClientURIs) > 0
	if needAllowlist {
		if len(cs.PeerCertificates) == 0 {
			return &UnifiedError{
				Code:      ErrCodeClientIdentityRejected,
				Transport: "tls",
				Message:   "peer did not present a client certificate required by identity allowlist",
			}
		}
		leaf := cs.PeerCertificates[0]
		matched := false
		for _, cn := range tc.AllowedClientCNs {
			if strings.TrimSpace(cn) != "" && leaf.Subject.CommonName == strings.TrimSpace(cn) {
				matched = true
				break
			}
		}
		if !matched && len(tc.AllowedClientDNSNames) > 0 {
			for _, allowedDNS := range tc.AllowedClientDNSNames {
				allowedDNS = strings.TrimSpace(allowedDNS)
				for _, peerDNS := range leaf.DNSNames {
					if allowedDNS != "" && strings.EqualFold(peerDNS, allowedDNS) {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
		}
		if !matched && len(tc.AllowedClientURIs) > 0 {
			for _, allowedURI := range tc.AllowedClientURIs {
				allowedURI = strings.TrimSpace(allowedURI)
				for _, u := range leaf.URIs {
					if u != nil && u.String() == allowedURI {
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
			return &UnifiedError{
				Code:      ErrCodeClientIdentityRejected,
				Transport: "tls",
				Message:   fmt.Sprintf("client certificate CN=%q SANs=%v not in allowed identity list", leaf.Subject.CommonName, leaf.DNSNames),
			}
		}
	}
	if tc.VerifyPeerIdentity != nil {
		if err := tc.VerifyPeerIdentity(cs); err != nil {
			return &UnifiedError{
				Code:      ErrCodeClientIdentityRejected,
				Transport: "tls",
				Message:   "VerifyPeerIdentity rejected TLS peer",
				Cause:     err,
			}
		}
	}
	return nil
}

// BuildStdTLS constructs a validated *tls.Config enforcing TLS 1.2+ and secure AEAD cipher suites.
func (tc *TLSConfig) BuildStdTLS(extraALPN []string, enableH2, enableHTTP1 bool) (*tls.Config, error) {
	if tc == nil {
		return nil, nil
	}
	minVer := tc.MinVersion
	if minVer == 0 {
		minVer = tls.VersionTLS12
	}
	if minVer < tls.VersionTLS12 {
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tls",
			Message:   "TLS MinVersion below TLS 1.2 is insecure and forbidden",
		}
	}
	if tc.MaxVersion != 0 && tc.MaxVersion < minVer {
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tls",
			Message:   "TLS MaxVersion cannot be lower than MinVersion",
		}
	}

	out := &tls.Config{
		MinVersion: minVer,
		MaxVersion: tc.MaxVersion,
		ClientAuth: tc.ClientAuth,
		ClientCAs:  tc.ClientCAs,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
			tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		},
	}

	if len(tc.ClientCAPEM) > 0 || tc.ClientCAFile != "" {
		pool := out.ClientCAs
		if pool == nil {
			pool = x509.NewCertPool()
		}
		if len(tc.ClientCAPEM) > 0 {
			if !pool.AppendCertsFromPEM(tc.ClientCAPEM) {
				return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tls", Message: "failed to parse ClientCAPEM"}
			}
		}
		if tc.ClientCAFile != "" {
			pemBytes, err := os.ReadFile(tc.ClientCAFile)
			if err != nil {
				return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tls", Message: "failed to read ClientCAFile", Cause: err}
			}
			if !pool.AppendCertsFromPEM(pemBytes) {
				return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tls", Message: "failed to parse certificates in ClientCAFile"}
			}
		}
		out.ClientCAs = pool
	}
	if out.ClientAuth >= tls.VerifyClientCertIfGiven && out.ClientCAs == nil {
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tls",
			Message:   "ClientAuth requires ClientCAs, ClientCAPEM, or ClientCAFile",
		}
	}

	switch {
	case tc.GetCertificate != nil:
		out.GetCertificate = tc.GetCertificate
	case tc.Reloader != nil:
		out.GetCertificate = tc.Reloader.GetCertificate
	case len(tc.Certificates) > 0:
		out.Certificates = tc.Certificates
	case len(tc.CertPEM) > 0 || len(tc.KeyPEM) > 0:
		cert, err := tls.X509KeyPair(tc.CertPEM, tc.KeyPEM)
		if err != nil {
			return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tls", Message: "invalid CertPEM/KeyPEM keypair", Cause: err}
		}
		out.Certificates = []tls.Certificate{cert}
	case tc.CertFile != "" || tc.KeyFile != "":
		reloader, err := uhttp.NewDynamicCertReloader(tc.CertFile, tc.KeyFile)
		if err != nil {
			return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tls", Message: "failed loading CertFile/KeyFile", Cause: err}
		}
		out.GetCertificate = reloader.GetCertificate
	default:
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tls",
			Message:   "TLSConfig requires Certificates, CertPEM/KeyPEM, CertFile/KeyFile, or Reloader",
		}
	}

	seen := make(map[string]struct{})
	addProto := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out.NextProtos = append(out.NextProtos, p)
		}
	}
	if len(tc.NextProtos) > 0 {
		for _, p := range tc.NextProtos {
			addProto(p)
		}
	} else {
		for _, p := range extraALPN {
			addProto(p)
		}
		addProto("rawgo-tcp-v1")
		if enableH2 {
			addProto("h2")
		}
		if enableHTTP1 {
			addProto("http/1.1")
		}
	}
	return out, nil
}

// ProtocolSupportEntry describes a transport or application protocol's support status in rawgo-unified.
type ProtocolSupportEntry struct {
	Protocol   string `json:"protocol"`
	Transport  string `json:"transport"`
	Supported  bool   `json:"supported"`
	Selection  string `json:"selection_mechanism"`
	Security   string `json:"security_model"`
	Notes      string `json:"notes"`
}

// ProtocolSupportMatrix returns the explicit, verifiable support matrix for rawgo-unified.
func ProtocolSupportMatrix() []ProtocolSupportEntry {
	return []ProtocolSupportEntry{
		{
			Protocol:  "HTTP/1.1",
			Transport: "tcp",
			Supported: true,
			Selection: "ALPN 'http/1.1' or HTTP/1.x request-line method prefix classification",
			Security:  "Plaintext or TLS 1.2/1.3 (HTTPS / mTLS)",
			Notes:     "Keep-alive, chunked transfer, SSE, multipart uploads, RFC 9457 Problem Details, and 101 Switching Protocols upgrades.",
		},
		{
			Protocol:  "HTTP/2 over TLS (h2)",
			Transport: "tcp",
			Supported: true,
			Selection: "TLS ALPN 'h2'",
			Security:  "TLS 1.2/1.3 required",
			Notes:     "Handed directly to net/http HTTP/2 engine without post-handshake byte peeking so *tls.Conn state and stream multiplexing remain native.",
		},
		{
			Protocol:  "HTTP/2 Cleartext (h2c)",
			Transport: "tcp",
			Supported: true,
			Selection: "24-byte RFC 9113 client preface ('PRI * HTTP/2.0\\r\\n\\r\\nSM\\r\\n\\r\\n')",
			Security:  "Plaintext (opt-in via EnableUnencryptedHTTP2)",
			Notes:     "Preserves all 24 preface bytes via PrebufferedConn for net/http unencrypted HTTP/2 handling.",
		},
		{
			Protocol:  "WebSocket over HTTP/1.1 (RFC 6455 & RFC 7692)",
			Transport: "tcp",
			Supported: true,
			Selection: "HTTP/1.1 GET with Upgrade: websocket, Sec-WebSocket-Version: 13, Sec-WebSocket-Key",
			Security:  "ws:// or wss:// (TLS 1.2/1.3) + OriginPolicy CSWSH validation + ConnectionAuthenticator",
			Notes:     "Preserves buffered post-upgrade bytes from bufio.ReadWriter; supports permessage-deflate with zip-bomb cap, Envelope v1 RPC, and rooms/presence.",
		},
		{
			Protocol:  "WebSocket over HTTP/2 Extended CONNECT (RFC 8441)",
			Transport: "tcp",
			Supported: false,
			Selection: "Requires HTTP/2 SETTINGS_ENABLE_CONNECT_PROTOCOL (0x8) advertisement",
			Security:  "TLS 1.2/1.3",
			Notes:     "Not enabled: Go's standard library net/http HTTP/2 implementation does not advertise SETTINGS_ENABLE_CONNECT_PROTOCOL or expose raw connection hijacking on h2 streams. WebSocket clients negotiate HTTP/1.1 Upgrade (RFC 6455).",
		},
		{
			Protocol:  "Custom TCP — RawGo Envelope v1 ('RT\\x01')",
			Transport: "tcp",
			Supported: true,
			Selection: "TLS ALPN 'rawgo-tcp-v1' or deterministic 3-byte magic signature 0x52 0x54 0x01 ('RT\\x01')",
			Security:  "Plaintext or TLS 1.2/1.3 + mTLS identity extraction + AuthMiddleware",
			Notes:     "28-byte binary header, multiplexed RPC, wire MsgCancel, multi-chunk streaming, connection pooling, and idempotency deduplication.",
		},
		{
			Protocol:  "Custom TCP — Framed & Raw Byte-Stream Services",
			Transport: "tcp",
			Supported: true,
			Selection: "Registered non-overlapping byte prefix, custom ProtocolMatcher, TLS ALPN, or explicit ServerFirst policy",
			Security:  "Plaintext or TLS 1.2/1.3 + per-IP & per-service connection limits + IdleTimeout",
			Notes:     "Supports LineFramer, LengthPrefixedFramer (1/2/4-byte), FixedLengthFramer, and raw byte streams with half-close (CloseWrite/CloseRead).",
		},
		{
			Protocol:  "UDP — RawGo Envelope v1 ('RU\\x01') & Custom Datagrams",
			Transport: "udp",
			Supported: true,
			Selection: "Bound to the exact same local IP and numeric port on an independent net.PacketConn; 'RU\\x01' magic or custom datagram selectors",
			Security:  "Stateless HMAC-SHA256 source-address cookies (CookieProtector), 3x MaxAmplificationFactor, and AES-256-GCM / HMAC-SHA256 PacketProtector with ReplayProtector",
			Notes:     "TCP TLS does NOT secure UDP. Preserves datagram boundaries, detects MSG_TRUNC/oversize truncation, and supports multi-datagram fragmentation/reassembly.",
		},
		{
			Protocol:  "PROXY Protocol v1 & v2 (L4 Load-Balancer Ingress)",
			Transport: "tcp",
			Supported: true,
			Selection: "Pre-TLS / pre-classification PROXY v1 ASCII or v2 12-byte binary header on TrustedCIDRs",
			Security:  "Fail-closed TrustedCIDRs enforcement; forged PROXY headers from untrusted peers rejected with ErrUntrustedProxyProtocol",
			Notes:     "Preserves authentic client IP/port across HTTP, WebSocket, TLS/ACME, RawGo TCP Envelope v1, and custom TCP services.",
		},
		{
			Protocol:  "ACME TLS-ALPN-01 ('acme-tls/1', RFC 8737)",
			Transport: "tcp",
			Supported: true,
			Selection: "TLS ALPN 'acme-tls/1' + TLSConfig.GetCertificate hook",
			Security:  "TLS 1.2/1.3 with critical id-pe-acmeIdentifier (1.3.6.1.5.5.7.1.31) validation certificate",
			Notes:     "Automates zero-downtime certificate issuance and renewal on the shared unified TLS port via github.com/ericsonweah/rawgo/primitives/acme.",
		},
		{
			Protocol:  "Shared-Port QUIC Datagrams (RawGo-QUIC & RFC 9000 Long Header)",
			Transport: "udp",
			Supported: true,
			Selection: "RegisterQUICService / QUICPacketMatcher (0x01..0x04 >=42B RawGo-QUIC or 0xC0..0xFF >=20B RFC 9000 Long Header)",
			Security:  "AEAD packet encryption & anti-replay delegated to QUIC handler (e.g. github.com/ericsonweah/rawgo/primitives/quic)",
			Notes:     "Coexists cleanly on the shared UDP socket alongside RawGo UDP Envelope v1 ('RU\\x01') and ASCII/binary custom UDP services.",
		},
		{
			Protocol:  "HTTP/3 / DTLS / Browser Raw TCP-UDP",
			Transport: "udp",
			Supported: false,
			Selection: "N/A",
			Security:  "N/A",
			Notes:     "Omitted by design: browser HTTP/3 and DTLS are not in the Go 1.27 standard library (preserving 100% zero third-party dependencies), and browser sandboxes restrict web pages to HTTP/HTTPS and WebSocket.",
		},
	}
}

// PlatformSupportEntry describes address-family, wildcard binding, and OS transport semantics.
type PlatformSupportEntry struct {
	Feature        string `json:"feature"`
	Supported      bool   `json:"supported"`
	CurrentOSArch  string `json:"current_os_arch"`
	SelectionRules string `json:"selection_rules"`
	Notes          string `json:"notes"`
}

// PlatformSupportMatrix publishes the verified platform, wildcard, IPv4, IPv6, and socket ownership matrix.
func PlatformSupportMatrix() []PlatformSupportEntry {
	osArch := runtime.GOOS + "/" + runtime.GOARCH
	return []PlatformSupportEntry{
		{
			Feature:        "IPv4 Explicit Binding (e.g. 127.0.0.1:port, 0.0.0.0:port)",
			Supported:      true,
			CurrentOSArch:  osArch,
			SelectionRules: "Network: 'ipv4' / 'tcp4' binds tcp4 + udp4 on identical resolved IPv4 and numeric port.",
			Notes:          "Dynamic port ':0' resolves TCP port first, then binds UDP to exact port with bounded retry & rollback.",
		},
		{
			Feature:        "IPv6 Explicit Binding (e.g. [::1]:port, [::]:port)",
			Supported:      true,
			CurrentOSArch:  osArch,
			SelectionRules: "Network: 'ipv6' / 'tcp6' binds tcp6 + udp6 on identical resolved IPv6 and numeric port.",
			Notes:          "Rejects IPv4 literals when Network is 'ipv6' and IPv6 literals when Network is 'ipv4'.",
		},
		{
			Feature:        "Wildcard / Dual-Stack Binding (e.g. :port, :0)",
			Supported:      true,
			CurrentOSArch:  osArch,
			SelectionRules: "Network: '' / 'dual' binds Go stdlib 'tcp' + 'udp', following host kernel net.ipv6.bindv6only / dual-stack policy.",
			Notes:          "Both TCP and UDP resolve to the exact same numeric port reported by Server.Port().",
		},
		{
			Feature:        "Caller-Supplied Listeners (ServeListeners)",
			Supported:      true,
			CurrentOSArch:  osArch,
			SelectionRules: "Enforces TCP port == UDP port when both provided; ownSockets=false leaves caller sockets open on Shutdown.",
			Notes:          "Supports pre-bound systemd/launchd/supervisor sockets and test harnesses.",
		},
		{
			Feature:        "Hitless Binary Upgrades & Socket Handoff (ExportListenerFiles / SCM_RIGHTS)",
			Supported:      true,
			CurrentOSArch:  osArch,
			SelectionRules: "Exports duplicated TCP/UDP *os.File descriptors or passes via Unix SCM_RIGHTS (SendListenersUnix / RecvListenersUnix).",
			Notes:          "Allows a new unified Server generation to accept on the exact same TCP+UDP port before the retiring Server drains in-flight work.",
		},
		{
			Feature:        "UDP Datagram Truncation & Boundary Preservation",
			Supported:      true,
			CurrentOSArch:  osArch,
			SelectionRules: "Uses *net.UDPConn.ReadMsgUDP MSG_TRUNC inspection + +1 sentinel byte buffer.",
			Notes:          "Drops truncated/oversized datagrams by default (AllowTruncated=false); never coalesces or fragments raw UDP datagrams.",
		},
	}
}

// UDPDeliverySemantics explicitly documents UDP transport and security properties independently of TCP.
type UDPDeliverySemantics struct {
	UnorderedAndUnreliableByDefault bool   `json:"unordered_and_unreliable_by_default"`
	DatagramBoundariesPreserved     bool   `json:"datagram_boundaries_preserved"`
	SecuredByTCPTLS                 bool   `json:"secured_by_tcp_tls"`
	TruncationPolicy                string `json:"truncation_policy"`
	SpoofingAndAmplificationDefense string `json:"spoofing_and_amplification_defense"`
	AuthenticatedEncryptionOption   string `json:"authenticated_encryption_option"`
}

// DefaultUDPDeliverySemantics returns the authoritative statement of UDP delivery and security behavior.
func DefaultUDPDeliverySemantics() UDPDeliverySemantics {
	return UDPDeliverySemantics{
		UnorderedAndUnreliableByDefault: true,
		DatagramBoundariesPreserved:     true,
		SecuredByTCPTLS:                 false,
		TruncationPolicy:                "Socket MSG_TRUNC and >MaxPacketBytes datagrams are detected via ReadMsgUDP/+1 sentinel byte and dropped + counted by default (AllowTruncated=false).",
		SpoofingAndAmplificationDefense: "Unverified peers are capped at MaxAmplificationFactor (default 3x request bytes); stateless HMAC-SHA256 CookieProtector verifies source IP before larger replies.",
		AuthenticatedEncryptionOption:   "Optional AES-256-GCM or HMAC-SHA256 PacketProtector with sliding-window ReplayProtector on RawGo UDP Envelope v1.",
	}
}

// DiagnosticsConfig configures opt-in, separately authorized administrative and diagnostic endpoints.
type DiagnosticsConfig struct {
	// Enabled must be true before MountAuthorizedDiagnostics exposes /metrics or /protocols (default false).
	Enabled bool

	// AllowPublicLiveness, when true, allows /healthz and /readyz without credentials while still
	// requiring authorization on /metrics and /protocols.
	AllowPublicLiveness bool

	// BearerToken, when non-empty, requires Authorization: Bearer <token> (or HeaderName: <token>)
	// verified in constant time.
	BearerToken string

	// HeaderName is an optional alternative header name for BearerToken (e.g., "X-Unified-Diag-Token").
	HeaderName string

	// AllowedCIDRs restricts diagnostic requests to specific client IP/CIDR ranges (e.g., "127.0.0.1/32", "::1/128").
	AllowedCIDRs []string

	// RequireMTLSClientCert requires a verified TLS client certificate on the connection.
	RequireMTLSClientCert bool

	// Authorizer is an optional custom authorization predicate evaluated in addition to configured checks.
	Authorizer func(r *http.Request) bool
}

// Validate ensures that when DiagnosticsConfig.Enabled is true, at least one explicit
// authorization control (BearerToken, AllowedCIDRs, RequireMTLSClientCert, or Authorizer)
// is configured and all AllowedCIDRs parse cleanly.
func (dc *DiagnosticsConfig) Validate() error {
	if dc == nil || !dc.Enabled {
		return nil
	}
	if strings.TrimSpace(dc.BearerToken) == "" && len(dc.AllowedCIDRs) == 0 && !dc.RequireMTLSClientCert && dc.Authorizer == nil {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "http",
			Message:   "DiagnosticsConfig.Enabled requires BearerToken, AllowedCIDRs, RequireMTLSClientCert, or Authorizer",
		}
	}
	for _, raw := range dc.AllowedCIDRs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: "DiagnosticsConfig.AllowedCIDRs contains empty entry"}
		}
		if strings.Contains(trimmed, "/") {
			if _, _, err := net.ParseCIDR(trimmed); err != nil {
				return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: fmt.Sprintf("invalid DiagnosticsConfig CIDR %q", raw), Cause: err}
			}
		} else if net.ParseIP(trimmed) == nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: fmt.Sprintf("invalid DiagnosticsConfig IP %q", raw)}
		}
	}
	return nil
}

// ServerConfig defines the complete configuration for a unified multiprotocol Server.
type ServerConfig struct {
	// Addr is the shared local IP and port (e.g., "127.0.0.1:8080", "[::1]:8443", "127.0.0.1:0").
	// Both the TCP listener and the UDP packet endpoint bind to this exact resolved address and port.
	Addr string

	// Network specifies the address family: "" / "dual" / "ip" (tcp + udp), "ipv4" / "tcp4" / "udp4" (tcp4 + udp4),
	// or "ipv6" / "tcp6" / "udp6" (tcp6 + udp6).
	Network string

	// EnableHTTP enables HTTP/1.1 (and optional HTTP/2) on the shared TCP listener (default: true).
	EnableHTTP bool
	// EnableWS enables RFC 6455 WebSocket upgrades on the HTTP router at WSPath (default: true).
	EnableWS bool
	// EnableTCP enables the built-in RawGo TCP Envelope v1 engine and any registered custom TCP services (default: true).
	EnableTCP bool
	// EnableUDP enables the coordinated UDP packet server on the exact same IP and numeric port (default: true).
	EnableUDP bool

	// WSPath is the HTTP path where the built-in WebSocket server is mounted (default: "/ws").
	WSPath string
	// WSBrowserClientPath is the HTTP path serving the vanilla JS RawGoWSClient (default: "/rawgo-ws.js").
	WSBrowserClientPath string

	// TLS & Plaintext Security Policy
	TLS                 *TLSConfig
	TLSMode             TLSMode
	AllowMixedPlaintext bool

	// TCP Classification & Handoff Bounds
	ClassificationTimeout     time.Duration
	MaxClassificationBytes    int
	MaxPendingClassifications int
	HandshakeTimeout          time.Duration

	// Coordinated Port-Zero Allocation
	MaxPortZeroBindRetries int

	// Global TCP Connection Admission Limits
	MaxTCPConnections   int
	MaxConnectionsPerIP int
	TCPNoDelay          bool
	TCPKeepAlive        bool
	TCPKeepAlivePeriod  time.Duration

	// Protocol-Specific Sub-Configurations
	HTTPConfig uhttp.ServerConfig
	WSConfig   uws.ServerConfig
	TCPConfig  utcp.ServerConfig
	UDPConfig  uudp.ServerConfig

	// Bounded CPU Execution Budget (separates compute-heavy work from interactive I/O loops)
	CPUBudget       *CPUExecutionBudget
	CPUBudgetConfig CPUExecutionConfig

	// Graceful Shutdown Deadline
	ShutdownTimeout time.Duration

	// Opt-in & separately authorized diagnostic/admin surface configuration
	Diagnostics DiagnosticsConfig

	// Optional L4 load-balancer PROXY protocol v1 & v2 ingress configuration
	ProxyProtocol ProxyProtocolConfig

	// Observability
	Logger    *slog.Logger
	EventHook func(DiagnosticEvent)
}

// DefaultServerConfig returns a validated, secure default ServerConfig with all four protocols
// enabled on "127.0.0.1:0" (coordinated port allocation).
func DefaultServerConfig() ServerConfig {
	httpCfg := uhttp.DefaultServerConfig()
	httpCfg.Addr = "127.0.0.1:0"
	httpCfg.MaxConcurrentRequests = 512
	httpCfg.MaxQueuedRequests = 256
	httpCfg.QueueTimeout = 2 * time.Second

	wsCfg := uws.DefaultServerConfig()
	wsCfg.Addr = "127.0.0.1:0"

	tcpCfg := utcp.DefaultServerConfig()
	tcpCfg.Addr = "127.0.0.1:0"

	udpCfg := uudp.DefaultServerConfig()
	udpCfg.Addr = "127.0.0.1:0"

	return ServerConfig{
		Addr:                      "127.0.0.1:0",
		Network:                   "tcp",
		EnableHTTP:                true,
		EnableWS:                  true,
		EnableTCP:                 true,
		EnableUDP:                 true,
		WSPath:                    "/ws",
		WSBrowserClientPath:       "/rawgo-ws.js",
		TLSMode:                   TLSModeDisabled,
		ClassificationTimeout:     3 * time.Second,
		MaxClassificationBytes:    64,
		MaxPendingClassifications: 256,
		HandshakeTimeout:          5 * time.Second,
		MaxPortZeroBindRetries:    16,
		MaxTCPConnections:         4096,
		MaxConnectionsPerIP:       256,
		TCPNoDelay:                true,
		TCPKeepAlive:              true,
		TCPKeepAlivePeriod:        30 * time.Second,
		HTTPConfig:                httpCfg,
		WSConfig:                  wsCfg,
		TCPConfig:                 tcpCfg,
		UDPConfig:                 udpCfg,
		CPUBudgetConfig:           DefaultCPUExecutionConfig(),
		ShutdownTimeout:           10 * time.Second,
	}
}

// resolveNetworks returns the matching (tcpNet, udpNet) pair for cfg.Network.
func (cfg *ServerConfig) resolveNetworks() (string, string, error) {
	n := strings.ToLower(strings.TrimSpace(cfg.Network))
	switch n {
	case "", "tcp", "udp", "dual", "any", "ip":
		return "tcp", "udp", nil
	case "tcp4", "udp4", "ipv4", "v4", "4":
		return "tcp4", "udp4", nil
	case "tcp6", "udp6", "ipv6", "v6", "6":
		return "tcp6", "udp6", nil
	default:
		return "", "", &UnifiedError{
			Code:    ErrCodeInvalidConfig,
			Message: fmt.Sprintf("unsupported Network %q (expected tcp/udp, tcp4/udp4/ipv4, or tcp6/udp6/ipv6)", cfg.Network),
		}
	}
}

// Validate checks ServerConfig for invalid, insecure, or contradictory settings prior to startup.
func (cfg *ServerConfig) Validate() error {
	if cfg == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "nil ServerConfig"}
	}
	if !cfg.EnableHTTP && !cfg.EnableWS && !cfg.EnableTCP && !cfg.EnableUDP {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "at least one protocol (HTTP, WS, TCP, or UDP) must be enabled"}
	}
	if cfg.EnableWS && !cfg.EnableHTTP {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "EnableWS requires EnableHTTP=true because WebSocket connections enter via HTTP upgrade handshake"}
	}
	if strings.TrimSpace(cfg.Addr) == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Addr: cfg.Addr, Message: "Addr must be a valid host:port string", Cause: err}
	}
	tcpNet, udpNet, err := cfg.resolveNetworks()
	if err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(cfg.Addr)
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if tcpNet == "tcp4" && ip.To4() == nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Addr: cfg.Addr, Message: "IPv6 address cannot be used with IPv4-only network (tcp4/udp4)"}
		}
		if tcpNet == "tcp6" && ip.To4() != nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Addr: cfg.Addr, Message: "IPv4 address cannot be used with IPv6-only network (tcp6/udp6)"}
		}
	}

	if cfg.TLS != nil {
		if cfg.AllowMixedPlaintext {
			cfg.TLSMode = TLSModeMixedOptional
		} else if cfg.TLSMode == TLSModeDisabled {
			cfg.TLSMode = TLSModeRequired
		}
		if _, err := cfg.TLS.BuildStdTLS(nil, cfg.HTTPConfig.Protocols.EnableHTTP2, cfg.HTTPConfig.Protocols.EnableHTTP1); err != nil {
			return err
		}
	} else {
		if cfg.TLSMode == TLSModeRequired || cfg.TLSMode == TLSModeMixedOptional {
			return &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "tls",
				Message:   fmt.Sprintf("TLSMode %s requires a non-nil TLSConfig", cfg.TLSMode),
			}
		}
	}

	if cfg.ClassificationTimeout < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "ClassificationTimeout cannot be negative"}
	}
	if cfg.ClassificationTimeout == 0 {
		cfg.ClassificationTimeout = 3 * time.Second
	}
	if cfg.MaxClassificationBytes < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "MaxClassificationBytes cannot be negative"}
	}
	if cfg.MaxClassificationBytes == 0 {
		cfg.MaxClassificationBytes = 64
	}
	if cfg.MaxClassificationBytes < 24 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "MaxClassificationBytes must be at least 24 bytes to inspect HTTP/2 cleartext prefaces"}
	}
	if cfg.MaxPendingClassifications < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "MaxPendingClassifications cannot be negative"}
	}
	if cfg.MaxPendingClassifications == 0 {
		cfg.MaxPendingClassifications = 256
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = 5 * time.Second
	}
	if cfg.MaxPortZeroBindRetries <= 0 {
		cfg.MaxPortZeroBindRetries = 16
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}
	if cfg.WSPath == "" {
		cfg.WSPath = "/ws"
	}
	if !strings.HasPrefix(cfg.WSPath, "/") {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "WSPath must begin with '/'"}
	}
	if cfg.WSBrowserClientPath == "" {
		cfg.WSBrowserClientPath = "/rawgo-ws.js"
	}

	cfg.HTTPConfig.Addr = cfg.Addr
	if err := cfg.HTTPConfig.Validate(); err != nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: "invalid HTTPConfig", Cause: err}
	}

	cfg.TCPConfig.Addr = cfg.Addr
	cfg.TCPConfig.Network = tcpNet
	if err := cfg.TCPConfig.Validate(); err != nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: "invalid TCPConfig", Cause: err}
	}

	cfg.UDPConfig.Addr = cfg.Addr
	cfg.UDPConfig.Network = udpNet
	if cfg.UDPConfig.MaxPacketBytes <= 0 {
		cfg.UDPConfig.MaxPacketBytes = uudp.DefaultMaxPacketBytes
	}
	if cfg.UDPConfig.MaxPacketBytes > uudp.MaxUDPPayloadSize {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: "UDPConfig.MaxPacketBytes exceeds 65507"}
	}
	if cfg.CPUBudgetConfig.TaskTimeout < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "CPUBudgetConfig.TaskTimeout cannot be negative"}
	}

	if err := cfg.Diagnostics.Validate(); err != nil {
		return err
	}
	if err := cfg.ProxyProtocol.Validate(); err != nil {
		return err
	}

	return nil
}

// ProxyProtocolConfig configures trusted L4 load-balancer PROXY protocol v1 & v2 header parsing
// prior to TLS handshakes and protocol byte classification.
type ProxyProtocolConfig struct {
	// Enabled turns on PROXY protocol v1 and v2 inspection on accepted TCP connections.
	Enabled bool

	// TrustedCIDRs lists the load-balancer IP addresses or CIDR blocks authorized to supply
	// PROXY protocol v1/v2 headers (required when Enabled is true; fail-closed by default).
	TrustedCIDRs []string

	// AllowDirectUntrusted, when true, allows non-TrustedCIDRs clients to connect directly
	// using their authentic peer address while still rejecting any forged PROXY v1/v2 header
	// sent from an untrusted peer with ErrUntrustedProxyProtocol.
	AllowDirectUntrusted bool

	// HeaderTimeout bounds how long unified waits for a complete PROXY header (default 2s).
	HeaderTimeout time.Duration
}

// Validate checks that TrustedCIDRs is non-empty and syntactically valid when Enabled is true.
func (pp *ProxyProtocolConfig) Validate() error {
	if pp == nil || !pp.Enabled {
		return nil
	}
	if len(pp.TrustedCIDRs) == 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tcp",
			Message:   "ProxyProtocolConfig.Enabled requires at least one TrustedCIDRs entry (fail-closed)",
		}
	}
	for _, raw := range pp.TrustedCIDRs {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: "ProxyProtocolConfig.TrustedCIDRs contains empty entry"}
		}
		if strings.Contains(clean, "/") {
			if _, _, err := net.ParseCIDR(clean); err != nil {
				return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: fmt.Sprintf("invalid ProxyProtocolConfig CIDR %q", raw), Cause: err}
			}
		} else if net.ParseIP(clean) == nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: fmt.Sprintf("invalid ProxyProtocolConfig IP %q", raw)}
		}
	}
	if pp.HeaderTimeout < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: "ProxyProtocolConfig.HeaderTimeout cannot be negative"}
	}
	return nil
}

// WithProxyProtocol enables and configures trusted PROXY protocol v1 & v2 TCP ingress.
func WithProxyProtocol(pp ProxyProtocolConfig) ServerOption {
	return func(c *ServerConfig) { c.ProxyProtocol = pp }
}

// ServerOption mutates a ServerConfig before constructing a unified Server.
type ServerOption func(*ServerConfig)

// WithAddr sets the shared IP and port for both TCP and UDP endpoints.
func WithAddr(addr string) ServerOption {
	return func(c *ServerConfig) { c.Addr = addr }
}

// WithNetwork sets the address family ("tcp"/"udp" dual, "ipv4"/"tcp4", or "ipv6"/"tcp6").
func WithNetwork(network string) ServerOption {
	return func(c *ServerConfig) { c.Network = network }
}

// WithTLS configures TLS 1.2/1.3 for all TCP protocols (HTTPS, WSS, TLS TCP) and defaults TLSMode to TLSModeRequired.
func WithTLS(tlsCfg TLSConfig) ServerOption {
	return func(c *ServerConfig) {
		c.TLS = &tlsCfg
		if !c.AllowMixedPlaintext {
			c.TLSMode = TLSModeRequired
		}
	}
}

// WithTLSMode explicitly sets the TLS enforcement mode (TLSModeDisabled, TLSModeRequired, TLSModeMixedOptional).
func WithTLSMode(mode TLSMode) ServerOption {
	return func(c *ServerConfig) {
		c.TLSMode = mode
		if mode == TLSModeMixedOptional {
			c.AllowMixedPlaintext = true
		}
	}
}

// WithAllowMixedPlaintext explicitly opts into allowing both TLS and plaintext TCP connections on the same port.
func WithAllowMixedPlaintext(allow bool) ServerOption {
	return func(c *ServerConfig) {
		c.AllowMixedPlaintext = allow
		if allow && c.TLS != nil {
			c.TLSMode = TLSModeMixedOptional
		}
	}
}

// WithClassificationBounds configures the TCP protocol selection timeout, max inspected bytes, and pending handshake cap.
func WithClassificationBounds(timeout time.Duration, maxBytes, maxPending int) ServerOption {
	return func(c *ServerConfig) {
		if timeout > 0 {
			c.ClassificationTimeout = timeout
		}
		if maxBytes > 0 {
			c.MaxClassificationBytes = maxBytes
		}
		if maxPending > 0 {
			c.MaxPendingClassifications = maxPending
		}
	}
}

// WithWSPath sets the HTTP route path for the built-in WebSocket server (default "/ws").
func WithWSPath(path string) ServerOption {
	return func(c *ServerConfig) { c.WSPath = path }
}

// WithConnectionLimits sets global and per-IP active TCP connection limits.
func WithConnectionLimits(maxTotal, maxPerIP int) ServerOption {
	return func(c *ServerConfig) {
		c.MaxTCPConnections = maxTotal
		c.MaxConnectionsPerIP = maxPerIP
		c.TCPConfig.MaxConns = maxTotal
		c.TCPConfig.MaxConnsPerIP = maxPerIP
	}
}

// WithHTTPConcurrency sets the HTTP worker semaphore and queue limits.
func WithHTTPConcurrency(maxConcurrent, maxQueued int, queueTimeout time.Duration) ServerOption {
	return func(c *ServerConfig) {
		c.HTTPConfig.MaxConcurrentRequests = maxConcurrent
		c.HTTPConfig.MaxQueuedRequests = maxQueued
		c.HTTPConfig.QueueTimeout = queueTimeout
	}
}

// WithUDPConcurrency sets the UDP in-flight datagram worker limit and overload policy.
func WithUDPConcurrency(maxInFlight int, policy uudp.OverloadPolicy) ServerOption {
	return func(c *ServerConfig) {
		c.UDPConfig.MaxInFlight = maxInFlight
		c.UDPConfig.OverloadPolicy = policy
	}
}

// WithTrustedProxies configures trusted proxy CIDRs across HTTP and WebSocket handshakes.
func WithTrustedProxies(tp uhttp.TrustedProxyConfig) ServerOption {
	return func(c *ServerConfig) {
		c.HTTPConfig.TrustedProxies = tp
		uc := c.WSConfig.Upgrader.Config()
		var strs []string
		for _, pfx := range tp.TrustedCIDRs {
			strs = append(strs, pfx.String(), pfx.Addr().String())
		}
		if tp.TrustLoopback {
			strs = append(strs, "127.0.0.1", "::1")
		}
		uc.TrustedProxies = strs
		c.WSConfig.Upgrader.SetConfig(uc)
	}
}

// WithUnencryptedHTTP2 opts into HTTP/2 Cleartext (h2c) preface selection on the shared TCP listener.
func WithUnencryptedHTTP2(enable bool) ServerOption {
	return func(c *ServerConfig) {
		c.HTTPConfig.Protocols.EnableUnencryptedHTTP2 = enable
	}
}

// WithShutdownTimeout sets the coordinated graceful shutdown deadline across all four protocols.
func WithShutdownTimeout(d time.Duration) ServerOption {
	return func(c *ServerConfig) {
		c.ShutdownTimeout = d
		c.HTTPConfig.ShutdownTimeout = d
		c.WSConfig.ShutdownDrainTimeout = d
	}
}

// WithLogger attaches a structured *slog.Logger for server and protocol events.
func WithLogger(l *slog.Logger) ServerOption {
	return func(c *ServerConfig) { c.Logger = l }
}

// WithEventHook registers a structured diagnostic event callback across all protocols.
func WithEventHook(fn func(DiagnosticEvent)) ServerOption {
	return func(c *ServerConfig) { c.EventHook = fn }
}

// WithDiagnostics configures opt-in, separately authorized administrative/diagnostic endpoints.
func WithDiagnostics(diag DiagnosticsConfig) ServerOption {
	return func(c *ServerConfig) { c.Diagnostics = diag }
}

// WithCPUBudget attaches an explicit, reusable *CPUExecutionBudget to the Server.
func WithCPUBudget(budget *CPUExecutionBudget) ServerOption {
	return func(c *ServerConfig) { c.CPUBudget = budget }
}

// WithCPUExecutionConfig configures the Server's built-in CPUExecutionBudget limits.
func WithCPUExecutionConfig(cpuCfg CPUExecutionConfig) ServerOption {
	return func(c *ServerConfig) { c.CPUBudgetConfig = cpuCfg }
}

// WithUDPSocketBuffers sets the kernel SO_RCVBUF and SO_SNDBUF sizes for the UDP endpoint when > 0.
func WithUDPSocketBuffers(readBytes, writeBytes int) ServerOption {
	return func(c *ServerConfig) {
		if readBytes > 0 {
			c.UDPConfig.ReadBufferBytes = readBytes
		}
		if writeBytes > 0 {
			c.UDPConfig.WriteBufferBytes = writeBytes
		}
	}
}

// WithUDPPreSlotProtection configures early socket-reader per-IP rate limiting and stateless
// source-address cookie verification BEFORE worker slot acquisition, goroutine spawning, or decompression.
func WithUDPPreSlotProtection(limiter *uudp.PerIPRateLimiter, cookieProtector *uudp.CookieProtector) ServerOption {
	return func(c *ServerConfig) {
		c.UDPConfig.PreSlotRateLimiter = limiter
		c.UDPConfig.PreSlotCookieProtector = cookieProtector
	}
}

// WithWSInFlightLimits bounds global and per-session concurrent WebSocket message handlers.
func WithWSInFlightLimits(maxGlobal, maxPerSession int) ServerOption {
	return func(c *ServerConfig) {
		c.WSConfig.MaxGlobalInFlight = maxGlobal
		c.WSConfig.MaxInFlightPerSession = maxPerSession
	}
}

// WithTCPInFlightLimits bounds global and per-connection concurrent TCP frame handlers.
func WithTCPInFlightLimits(maxGlobal, maxPerConn int) ServerOption {
	return func(c *ServerConfig) {
		c.TCPConfig.MaxGlobalInFlight = maxGlobal
		c.TCPConfig.MaxInFlightPerConn = maxPerConn
	}
}
