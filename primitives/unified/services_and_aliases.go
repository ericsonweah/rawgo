package unified

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified/uhttp"
	"github.com/ericsonweah/rawgo/primitives/unified/utcp"
	"github.com/ericsonweah/rawgo/primitives/unified/uudp"
	"github.com/ericsonweah/rawgo/primitives/unified/uws"
)

// =============================================================================
// Custom Selectable TCP & UDP Service Definitions
// =============================================================================

// TCPService defines an independently selectable custom TCP service sharing the unified
// TCP listener alongside HTTP, WebSocket, and the default RawGo TCP Envelope v1 engine.
type TCPService struct {
	// Name is the unique identifier for this custom TCP service (e.g., "kv-line", "binary-rpc").
	Name string

	// Prefix is a single non-empty byte signature that uniquely selects this TCP service
	// (e.g., []byte("KV "), []byte{0xCA, 0xFE}).
	Prefix []byte

	// Prefixes allows registering multiple distinct byte signatures for this service.
	Prefixes [][]byte

	// ALPNProtos lists optional TLS ALPN protocol identifiers that route directly to this
	// service upon TLS handshake completion without post-handshake byte peeking.
	ALPNProtos []string

	// Matcher is an optional custom ProtocolMatcher. If nil, an ExactPrefixMatcher is built
	// from Prefix and Prefixes.
	Matcher ProtocolMatcher

	// ServerFirst marks this service as a server-speaks-first protocol (where the server
	// writes a greeting before the client sends any bytes). When ServerFirst is true on a
	// shared port without ALPN, ServerFirstWait must be > 0 so silent connections are handed
	// to this service after ServerFirstWait elapses. At most one plaintext ServerFirst service
	// may be registered on a shared listener.
	ServerFirst     bool
	ServerFirstWait time.Duration

	// RequireTLS rejects plaintext connections routed to this service when TLSModeMixedOptional is active.
	RequireTLS bool

	// Framer, Classifier, Codec, and Router configure framed/routed message handling via utcp.Server.
	Framer     utcp.Framer
	Classifier utcp.Classifier
	Codec      utcp.Codec
	Router     *utcp.Router

	// RawHandler, when non-nil, gives the service direct ownership of the managed *utcp.Conn.
	RawHandler func(ctx context.Context, conn *utcp.Conn) error

	// ConnHandler, when non-nil, gives the service direct ownership of the standard net.Conn
	// (wrapped in *PrebufferedConn so all classified prefix bytes are preserved).
	// This also serves as the zero-dependency extension point for connecting external or
	// standalone net.Conn handlers.
	ConnHandler func(ctx context.Context, conn net.Conn) error

	// MaxConcurrentConns optionally caps concurrent active connections routed to this service
	// (0 = inherit global ServerConfig.MaxTCPConnections). Exceeding this limit rejects new
	// connections to this service with RejectedCustomTCPServiceOverload without starving siblings.
	MaxConcurrentConns int

	// IdleTimeout optionally enforces a rolling per-read and per-write inactivity deadline on
	// connections handed to ConnHandler so stalled readers or silent peers are reclaimed automatically.
	IdleTimeout time.Duration

	// DrainTimeout optionally overrides the graceful drain deadline for this service during UnregisterTCPService.
	DrainTimeout time.Duration
}

func (svc *TCPService) effectiveMatcher() ProtocolMatcher {
	if svc.Matcher != nil {
		return svc.Matcher
	}
	var all [][]byte
	if len(svc.Prefix) > 0 {
		all = append(all, append([]byte(nil), svc.Prefix...))
	}
	for _, p := range svc.Prefixes {
		if len(p) > 0 {
			all = append(all, append([]byte(nil), p...))
		}
	}
	if len(all) == 0 {
		return nil
	}
	return NewPrefixMatcher(svc.Name, all...)
}

// UDPService defines an independently selectable UDP datagram handler sharing the unified
// UDP net.PacketConn alongside the built-in RawGo UDP Envelope v1 engine.
type UDPService struct {
	// Name is the unique identifier for this UDP datagram service.
	Name string

	// Prefix is a non-empty initial byte signature that selects this UDP service.
	Prefix []byte

	// Matcher is an optional custom predicate. If nil, bytes.HasPrefix(packet, Prefix) is used.
	Matcher func(packet []byte) bool

	// Handler processes matching datagrams with direct access to the shared net.PacketConn.
	Handler func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error

	// AllowTruncated controls whether truncated datagrams (MSG_TRUNC or > MaxPacketBytes)
	// are delivered to Handler (default false: truncated datagrams are dropped and counted
	// in CustomUDPTruncatedDropped).
	AllowTruncated bool

	// MaxPacketBytes optionally caps the maximum datagram payload size accepted by this service
	// (0 = inherit ServerConfig.UDPConfig.MaxPacketBytes). Larger datagrams are dropped and counted.
	MaxPacketBytes int

	// MaxInFlight optionally bounds concurrent Handler executions for this service (0 = unbounded
	// beyond global UDPConfig.MaxInFlight). Excess datagrams increment CustomUDPOverloadDropped.
	MaxInFlight int

	// MaxAmplificationFactor, when > 0, wraps pc so outgoing WriteTo replies cannot exceed
	// MaxAmplificationFactor * max(len(packet), 1) bytes, defending against UDP reflection abuse.
	MaxAmplificationFactor int
}

type serverDrainCtxKey struct{}

func withServerDrainChan(ctx context.Context, ch <-chan struct{}) context.Context {
	if ch == nil {
		return ctx
	}
	return context.WithValue(ctx, serverDrainCtxKey{}, ch)
}

// ServerDrainChanFromContext returns a channel that closes as soon as graceful Shutdown begins
// on the owning unified Server, allowing long-lived stream or custom TCP handlers to finish work
// cleanly before their deadline-bounded context is cancelled.
func ServerDrainChanFromContext(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	ch, _ := ctx.Value(serverDrainCtxKey{}).(<-chan struct{})
	return ch
}

// ContextIsServerDraining reports whether the unified Server owning ctx has entered graceful drain.
func ContextIsServerDraining(ctx context.Context) bool {
	ch := ServerDrainChanFromContext(ctx)
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// =============================================================================
// Cohesive Top-Level Type Aliases & Helpers (Single-Import Ergonomics)
// =============================================================================

// --- HTTP Aliases & Helpers ---

type (
	Config              = ServerConfig
	HTTPRouter          = uhttp.Router
	HTTPRouteGroup      = uhttp.RouteGroup
	HTTPRoute           = uhttp.Route
	HTTPMiddleware      = uhttp.Middleware
	HTTPServer          = uhttp.Server
	HTTPServerConfig    = uhttp.ServerConfig
	HTTPProtocolConfig  = uhttp.ProtocolConfig
	CORSConfig          = uhttp.CORSConfig
	CORSPolicy          = uhttp.CORSPolicy
	TrustedProxyConfig  = uhttp.TrustedProxyConfig
	ClientIdentity      = uhttp.ClientIdentity
	ProblemDetails      = uhttp.ProblemDetails
	SSEConfig           = uhttp.SSEConfig
	SSEEvent            = uhttp.SSEEvent
	SSEStream           = uhttp.SSEStream
	UploadConfig        = uhttp.UploadConfig
	MultipartUpload     = uhttp.MultipartUpload
	UploadedFile        = uhttp.UploadedFile
	CSRFConfig          = uhttp.CSRFConfig
	CSRFProtector       = uhttp.CSRFProtector
	HTTPRateLimitConfig = uhttp.RateLimitConfig
	HTTPRateLimiter     = uhttp.RateLimiter
	DynamicCertReloader = uhttp.DynamicCertReloader
)

var (
	JSON                      = uhttp.JSON
	Text                      = uhttp.Text
	HTML                      = uhttp.HTML
	NoContent                 = uhttp.NoContent
	BindJSON                  = uhttp.BindJSON
	WriteProblem              = uhttp.WriteProblem
	WriteHTTPError            = uhttp.WriteError
	Param                     = uhttp.Param
	ParamOr                   = uhttp.ParamOr
	ParamInt                  = uhttp.ParamInt
	ParamInt64                = uhttp.ParamInt64
	ParamUUID                 = uhttp.ParamUUID
	NewCORSPolicy             = uhttp.NewCORSPolicy
	ResolveClientIdentity     = uhttp.ResolveClientIdentity
	RecoveryMiddleware        = uhttp.RecoveryMiddleware
	RequestIDMiddleware       = uhttp.RequestIDMiddleware
	SecurityHeadersMiddleware = uhttp.SecurityHeadersMiddleware
	CompressionMiddleware     = uhttp.CompressionMiddleware
	NewHTTPRateLimiter        = uhttp.NewRateLimiter
	NewCSRFProtector          = uhttp.NewCSRFProtector
	ServeSSE                  = uhttp.ServeSSE
	ReleaseHTTPUnarySlot      = uhttp.ReleaseUnarySlot
	NewStaticServer           = uhttp.NewStaticServer
	NewOSStaticServer         = uhttp.NewOSStaticServer
	ParseMultipartUpload      = uhttp.ParseMultipartUpload
	ServeDownload             = uhttp.ServeDownload
	SafeRedirect              = uhttp.SafeRedirect
	SetCookieSafe             = uhttp.SetCookieSafe
	NewDynamicCertReloader    = uhttp.NewDynamicCertReloader
)

// DecodeJSON decodes and validates a JSON HTTP request body into T.
func DecodeJSON[T any](w http.ResponseWriter, r *http.Request, opts ...uhttp.JSONDecodeOption) (T, error) {
	return uhttp.DecodeJSON[T](w, r, opts...)
}

// --- WebSocket Aliases & Helpers ---

type (
	WSServer           = uws.Server
	WSServerConfig     = uws.ServerConfig
	WSRouter           = uws.Router
	WSRouteGroup       = uws.RouteGroup
	WSContext          = uws.Context
	WSHandlerFunc      = uws.HandlerFunc
	WSMiddlewareFunc   = uws.MiddlewareFunc
	WSSession          = uws.Session
	WSConn             = uws.Conn
	WSHub              = uws.Hub
	WSEnvelope         = uws.Envelope
	WSClient           = uws.Client
	WSClientConfig     = uws.ClientConfig
	WSOriginPolicy     = uws.OriginPolicy
	WSOriginMode       = uws.OriginMode
	WSUpgrader         = uws.Upgrader
	WSUpgraderConfig   = uws.UpgraderConfig
	WSSlowConsumerMode = uws.SlowConsumerPolicy
	WSPresenceEntry    = uws.PresenceEntry
	WSOpcode           = uws.Opcode
)

const (
	WSOriginSameHost      = uws.OriginSameHost
	WSOriginAllowList     = uws.OriginAllowList
	WSOriginAllowAny      = uws.OriginAllowAny
	WSOpcodeText          = uws.OpcodeText
	WSOpcodeBinary        = uws.OpcodeBinary
	WSOpcodePing          = uws.OpcodePing
	WSOpcodePong          = uws.OpcodePong
	WSOpcodeClose         = uws.OpcodeClose
	CloseNormalClosure    = uws.CloseNormalClosure
	CloseGoingAway        = uws.CloseGoingAway
	CloseProtocolError    = uws.CloseProtocolError
	CloseUnsupportedData  = uws.CloseUnsupportedData
	CloseInvalidPayload   = uws.CloseInvalidFramePayloadData
	ClosePolicyViolation  = uws.ClosePolicyViolation
	CloseMessageTooBig    = uws.CloseMessageTooBig
	CloseInternalError    = uws.CloseInternalServerErr
	SlowConsumerDisconnect = uws.SlowConsumerDisconnect
	SlowConsumerDropNewest = uws.SlowConsumerDropNewest
	SlowConsumerDropOldest = uws.SlowConsumerDropOldest
	BrowserWSClientJS      = uws.BrowserClientJS
)

var (
	DefaultWSServerConfig   = uws.DefaultServerConfig
	DefaultWSClientConfig   = uws.DefaultClientConfig
	DefaultWSOriginPolicy   = uws.DefaultOriginPolicy
	DefaultWSUpgrader       = uws.DefaultUpgrader
	DefaultWSUpgraderConfig = uws.DefaultUpgraderConfig
	NewWSUpgrader          = uws.NewUpgrader
	NewWSRouter            = uws.NewRouter
	NewWSServer            = uws.NewServer
	DialWS                 = uws.Dial
	BrowserWSClientHandler = uws.BrowserClientHandler
	NewWSEventEnvelope     = uws.NewEventEnvelope
	NewWSRequestEnvelope   = uws.NewRequestEnvelope
	NewWSResponseEnvelope  = uws.NewResponseEnvelope
	NewWSErrorEnvelope     = uws.NewErrorEnvelope
)

// --- Custom TCP Aliases & Helpers ---

type (
	TCPServer          = utcp.Server
	TCPServerConfig    = utcp.ServerConfig
	TCPRouter          = utcp.Router
	TCPRouteGroup      = utcp.RouteGroup
	TCPContext         = utcp.Context
	TCPHandler         = utcp.HandlerFunc
	TCPMiddleware      = utcp.Middleware
	TCPConn            = utcp.Conn
	TCPEnvelope        = utcp.Envelope
	TCPRequest         = utcp.Request
	TCPResponse        = utcp.Response
	TCPClient          = utcp.Client
	TCPClientConfig    = utcp.ClientConfig
	TCPTLSConfig       = utcp.TLSConfig
	TCPFramer          = utcp.Framer
	TCPClassifier      = utcp.Classifier
	TCPCodec           = utcp.Codec
	TCPDeliveryStage   = utcp.DeliveryStage
	TCPError           = utcp.TCPError
	TCPStreamAssembler = utcp.StreamAssembler
	TCPIdempotencyStore = utcp.IdempotencyStore
	TCPCommandLineClassifier = utcp.CommandLineClassifier
	TCPOpcodeClassifier      = utcp.OpcodeClassifier
	TCPJSONFieldClassifier   = utcp.JSONFieldClassifier
)

const (
	TCPStageNotSent              = utcp.StageNotSent
	TCPStageWriteInProgress      = utcp.StageWriteInProgress
	TCPStageWriteCommitted       = utcp.StageWriteCommitted
	TCPStageRemoteAcknowledged   = utcp.StageRemoteAcknowledged
	TCPStageApplicationProcessed = utcp.StageApplicationProcessed
)

var (
	DefaultTCPServerConfig       = utcp.DefaultServerConfig
	DefaultTCPClientConfig       = utcp.DefaultClientConfig
	NewTCPClient                 = utcp.NewClient
	NewTCPRouter                 = utcp.NewRouter
	NewTCPEnvelopeFramer         = utcp.NewEnvelopeFramer
	NewTCPLineFramer             = utcp.NewLineFramer
	NewTCPLengthPrefixedFramer   = utcp.NewLengthPrefixedFramer
	NewTCPFixedLengthFramer      = utcp.NewFixedLengthFramer
	NewTCPStreamAssembler        = utcp.NewStreamAssembler
	TCPStreamAssemblerMiddleware = utcp.StreamAssemblerMiddleware
	NewTCPIdempotencyStore       = utcp.NewIdempotencyStore
	TCPIdempotencyMiddleware     = utcp.IdempotencyMiddleware
)

// --- UDP Aliases & Helpers ---

type (
	UDPServer                  = uudp.Server
	UDPServerConfig            = uudp.ServerConfig
	UDPRouter                  = uudp.Router
	UDPRouteGroup              = uudp.RouteGroup
	UDPContext                 = uudp.Context
	UDPHandler                 = uudp.HandlerFunc
	UDPMiddleware              = uudp.Middleware
	UDPEnvelope                = uudp.Envelope
	UDPRequest                 = uudp.Request
	UDPResponse                = uudp.Response
	UDPClient                  = uudp.Client
	UDPClientConfig            = uudp.ClientConfig
	UDPDeliveryStage           = uudp.DeliveryStage
	UDPDeliveryError           = uudp.DeliveryError
	UDPOverloadPolicy          = uudp.OverloadPolicy
	UDPCookieProtector         = uudp.CookieProtector
	UDPPacketProtector         = uudp.PacketProtector
	UDPFragmentAssembler       = uudp.FragmentAssembler
	UDPFragmentAssemblerConfig = uudp.FragmentAssemblerConfig
	UDPPerIPRateLimiter        = uudp.PerIPRateLimiter
	UDPIdempotencyStore        = uudp.IdempotencyStore
)

const (
	UDPMsgDatagram             = uudp.MsgDatagram
	UDPMsgRequest              = uudp.MsgRequest
	UDPMsgResponse             = uudp.MsgResponse
	UDPStatusOK                = uudp.StatusOK
	UDPErrCodeBadRequest       = uudp.ErrCodeBadRequest
	UDPErrCodeUnauthorized     = uudp.ErrCodeUnauthorized
	UDPErrCodeCookieRequired   = uudp.ErrCodeCookieRequired
	UDPErrCodeForbidden        = uudp.ErrCodeForbidden
	UDPErrCodeNotFound         = uudp.ErrCodeNotFound
	UDPErrCodeRateLimited      = uudp.ErrCodeRateLimited
	UDPErrCodeServerOverloaded = uudp.ErrCodeServerOverloaded
	MaxSafeInternetUDPSize     = uudp.MaxSafeInternetUDPSize
	MaxIPv6SafeUDPSize         = uudp.MaxIPv6SafeUDPSize
	MaxIPv4SafeUDPSize         = uudp.MaxIPv4SafeUDPSize
	DefaultMaxUDPPacketBytes   = uudp.DefaultMaxPacketBytes
	OverloadDrop               = uudp.OverloadDrop
	OverloadReject             = uudp.OverloadReject
	OverloadBlock              = uudp.OverloadBlock
	UDPSecurityModeHMAC        = uudp.SecurityModeHMAC
	UDPSecurityModeAESGCM      = uudp.SecurityModeAESGCM
)

var (
	DefaultUDPServerConfig            = uudp.DefaultServerConfig
	DefaultUDPClientConfig            = uudp.DefaultClientConfig
	NewUDPClient                      = uudp.NewClient
	NewUDPRouter                      = uudp.NewRouter
	NewUDPCookieProtector             = uudp.NewCookieProtector
	UDPCookieChallengeMiddleware      = uudp.CookieChallengeMiddleware
	NewUDPPacketProtector             = uudp.NewPacketProtector
	UDPAuthMiddleware                 = uudp.AuthMiddleware
	NewUDPFragmentAssembler           = uudp.NewFragmentAssembler
	DefaultUDPFragmentAssemblerConfig = uudp.DefaultFragmentAssemblerConfig
	UDPFragmentAssemblerMiddleware    = uudp.FragmentAssemblerMiddleware
	NewUDPPerIPRateLimiter            = uudp.NewPerIPRateLimiter
	UDPRateLimitMiddleware            = uudp.RateLimitMiddleware
	NewUDPIdempotencyStore            = uudp.NewIdempotencyStore
	UDPIdempotencyMiddleware          = uudp.IdempotencyMiddleware
	EncodeUDPEnvelope                 = uudp.EncodeEnvelope
	DecodeUDPEnvelope                 = uudp.DecodeEnvelope
	InspectUDPEnvelopeHeaderAndCookie = uudp.InspectEnvelopeHeaderAndCookie
)

// ClientTraceHook is an optional hook invoked on outbound Client.Call requests across
// TCP, UDP, and WebSocket to inject W3C traceparent/tracestate into Envelope v1 metadata
// and record distributed client RPC spans.
type ClientTraceHook func(ctx context.Context, transport, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error))

// SetClientTraceHook installs or clears the default outbound client trace hook for
// TCP, UDP, and WebSocket Envelope v1 clients.
func SetClientTraceHook(fn ClientTraceHook) {
	if fn == nil {
		utcp.SetDefaultClientTraceHook(nil)
		uudp.SetDefaultClientTraceHook(nil)
		uws.SetDefaultClientTraceHook(nil)
		return
	}
	utcp.SetDefaultClientTraceHook(func(ctx context.Context, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error)) {
		return fn(ctx, "tcp", route, peerAddr, meta)
	})
	uudp.SetDefaultClientTraceHook(func(ctx context.Context, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error)) {
		return fn(ctx, "udp", route, peerAddr, meta)
	})
	uws.SetDefaultClientTraceHook(func(ctx context.Context, route, peerAddr string, meta map[string]string) (context.Context, map[string]string, func(status int, err error)) {
		return fn(ctx, "ws", route, peerAddr, meta)
	})
}
