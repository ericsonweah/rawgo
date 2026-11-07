package unified

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"rawgo.local/primitives/unified/uhttp"
	"rawgo.local/primitives/unified/utcp"
	"rawgo.local/primitives/unified/uudp"
	"rawgo.local/primitives/unified/uws"
)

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
	ErrCodeOverloaded                   ErrorCode = "OVERLOADED"
	ErrCodeRateLimited                  ErrorCode = "RATE_LIMITED"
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
	ErrOverloaded                   = &UnifiedError{Code: ErrCodeOverloaded, Message: "server concurrency or connection capacity exceeded", Temporary: true}
	ErrRateLimited                  = &UnifiedError{Code: ErrCodeRateLimited, Message: "client rate or per-IP connection limit exceeded", Temporary: true}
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
	CertPEM      []byte
	KeyPEM       []byte
	Certificates []tls.Certificate
	Reloader     *uhttp.DynamicCertReloader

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
			Security:  "Plaintext or TLS 1.2/1.3 + per-IP connection limits + non-resetting FrameReadTimeout",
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
			Protocol:  "QUIC / HTTP/3 / DTLS / Browser Raw TCP-UDP",
			Transport: "udp",
			Supported: false,
			Selection: "N/A",
			Security:  "N/A",
			Notes:     "Omitted by design: QUIC/HTTP/3 and DTLS are not in the Go 1.27 standard library (preserving 100% zero third-party dependencies), and browser sandboxes restrict web pages to HTTP/HTTPS and WebSocket (not arbitrary raw TCP/UDP sockets).",
		},
	}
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

	// Graceful Shutdown Deadline
	ShutdownTimeout time.Duration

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

	return nil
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
